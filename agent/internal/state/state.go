// Package state persists what must survive a restart of the agent: the node
// key, the node's identity at the controller, the pinned controller keys,
// traffic counters and the plan cache. Every file is written atomically.
package state

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	identityFile = "identity.pem"
	// pendingFile holds the key a rotation is moving to until the
	// controller confirmed it (see Store.PendingIdentity).
	pendingFile = "identity.next.pem"
	stateFile   = "state.json"
	planFile    = "plan.json"
	lockName    = "agent.lock"
	queueDir    = "queue"

	// stateVersion is the schema version of state.json.
	stateVersion = 1
	maxFileBytes = 8 << 20
)

// ErrLocked is returned by Open when another agent process uses the
// directory.
var ErrLocked = errors.New("state: directory is in use by another agent process")

// Identity is the node key pair. The private key never leaves the host.
type Identity struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
}

// PublicKeyB64 returns the wire form of the public key.
func (i *Identity) PublicKeyB64() string { return protocol.EncodePublicKey(i.Public) }

// Fingerprint returns the short identifier of the public key.
func (i *Identity) Fingerprint() string { return protocol.KeyFingerprint(i.Public) }

// Traffic holds the traffic counters of the current hour, day and month
// (UTC). A counter is valid for the window that starts at its start time.
type Traffic struct {
	HourStart  time.Time `json:"hour_start"`
	DayStart   time.Time `json:"day_start"`
	MonthStart time.Time `json:"month_start"`
	HourBytes  int64     `json:"hour_bytes"`
	DayBytes   int64     `json:"day_bytes"`
	MonthBytes int64     `json:"month_bytes"`
}

// ThroughputCounters hold the throughput budget of the current UTC day and
// the backoff after failed tests. They survive a restart, so that a restart
// does not hand out a fresh budget.
type ThroughputCounters struct {
	DayStart  time.Time `json:"day_start,omitzero"`
	DayBytes  int64     `json:"day_bytes,omitempty"`
	DayTests  int       `json:"day_tests,omitempty"`
	LastStart time.Time `json:"last_start,omitzero"`
	// Failures counts failed tests in a row; BackoffUntil is the earliest
	// start of the next test after them.
	Failures     int       `json:"failures,omitempty"`
	BackoffUntil time.Time `json:"backoff_until,omitzero"`
}

// Remote modes the controller can put the agent in. They survive a restart.
const (
	ModeRunning      = ""
	ModePausedRemote = "paused_remote"
	ModeStopped      = "stopped" // emergency stop, until resume
)

// State is the content of state.json.
type State struct {
	Version int `json:"version"`

	// Controller is the base URL the node is enrolled at.
	Controller string              `json:"controller,omitempty"`
	NodeID     string              `json:"node_id,omitempty"`
	Name       string              `json:"name,omitempty"`
	PublicID   string              `json:"public_id,omitempty"`
	Status     protocol.NodeStatus `json:"status,omitempty"`
	ClaimCode  string              `json:"claim_code,omitempty"`
	ClaimURL   string              `json:"claim_url,omitempty"`
	EnrolledAt time.Time           `json:"enrolled_at,omitzero"`
	// KeySince is when the node key in use was adopted by a rotation. Zero
	// for the key the node enrolled with: its age counts from EnrolledAt.
	KeySince time.Time `json:"key_since,omitzero"`

	// ControllerKeys are the pinned plan signing keys. KeysFromConfig is
	// true when they came from the operator's configuration instead of the
	// first enrollment.
	ControllerKeys []protocol.ControllerKey `json:"controller_keys,omitempty"`
	KeysFromConfig bool                     `json:"keys_from_config,omitempty"`

	ClockOffsetMs    int64 `json:"clock_offset_ms"`
	ClockOffsetKnown bool  `json:"clock_offset_known"`

	Traffic Traffic `json:"traffic"`
	// Throughput is the budget of throughput tests (limits.ThroughputGate).
	Throughput ThroughputCounters `json:"throughput,omitzero"`
	// HasRun is set by the first "run". RestartCount counts every later one,
	// so that "enroll" followed by the first "run" is not a restart.
	HasRun       bool `json:"has_run,omitempty"`
	RestartCount int  `json:"restart_count"`

	Revoked       bool      `json:"revoked,omitempty"`
	RevokedReason string    `json:"revoked_reason,omitempty"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`

	Mode string `json:"mode,omitempty"`
	// PendingAcks are command IDs applied but not yet confirmed to the
	// controller. SeenCommands remembers recent IDs so that a command that
	// is delivered twice is acknowledged twice but applied once.
	PendingAcks  []string `json:"pending_acks,omitempty"`
	SeenCommands []string `json:"seen_commands,omitempty"`

	// PlanIssuedAt is the issue time of the newest plan ever accepted. An
	// older plan is a replay and is refused.
	PlanIssuedAt time.Time `json:"plan_issued_at,omitzero"`
	// DoneJobs maps finished one-off jobs to the time they can be
	// forgotten, so that a restart or a plan refresh does not run them
	// again.
	DoneJobs map[string]time.Time `json:"done_jobs,omitempty"`
}

// Clone returns a deep copy.
func (s *State) Clone() *State {
	c := *s
	c.ControllerKeys = append([]protocol.ControllerKey(nil), s.ControllerKeys...)
	c.PendingAcks = append([]string(nil), s.PendingAcks...)
	c.SeenCommands = append([]string(nil), s.SeenCommands...)
	if s.DoneJobs != nil {
		c.DoneJobs = make(map[string]time.Time, len(s.DoneJobs))
		for k, v := range s.DoneJobs {
			c.DoneJobs[k] = v
		}
	}
	return &c
}

// Store is the state directory.
type Store struct {
	dir  string
	lock *lockFile
}

// Open creates the directory if needed (mode 0700, on Windows a protected
// access list) and takes the exclusive lock that keeps a second agent from
// using the same identity.
func Open(dir string) (*Store, error) {
	if err := mkdirPrivate(dir); err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}
	lock, err := acquireLock(filepath.Join(dir, lockName))
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, lock: lock}, nil
}

// OpenReadOnly opens the directory without locking it, for commands that only
// print local state while the agent may be running.
func OpenReadOnly(dir string) (*Store, error) {
	if st, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("state: %w", err)
	} else if !st.IsDir() {
		return nil, fmt.Errorf("state: %s is not a directory", dir)
	}
	return &Store{dir: dir}, nil
}

// Close releases the lock.
func (s *Store) Close() error {
	if s.lock == nil {
		return nil
	}
	err := s.lock.release()
	s.lock = nil
	return err
}

// Dir returns the state directory.
func (s *Store) Dir() string { return s.dir }

// QueueDir returns the directory of the result queue.
func (s *Store) QueueDir() string { return filepath.Join(s.dir, queueDir) }

// WriteFileAtomic writes data to a temporary file in the same directory,
// syncs it, renames it over path and syncs the directory. A crash leaves
// either the old or the new content, never a partial file.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir makes a rename durable. Not every platform can sync a directory;
// the rename itself is atomic either way.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func readLimited(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxFileBytes {
		return nil, fmt.Errorf("state: %s is larger than %d bytes", filepath.Base(path), maxFileBytes)
	}
	return os.ReadFile(path)
}

// LoadIdentity reads the node key. It returns an error that wraps
// os.ErrNotExist when there is none. The second result reports that the file
// was readable by others and its mode was tightened to 0600.
func (s *Store) LoadIdentity() (*Identity, bool, error) {
	return s.loadKey(identityFile)
}

func (s *Store) loadKey(name string) (*Identity, bool, error) {
	path := filepath.Join(s.dir, name)
	data, err := readLimited(path)
	if err != nil {
		return nil, false, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, false, fmt.Errorf("state: %s is not a PEM private key", name)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, false, fmt.Errorf("state: %s: %w", name, err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, false, fmt.Errorf("state: %s does not hold an Ed25519 key", name)
	}
	fixed := false
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
			if s.lock != nil {
				_ = os.Chmod(path, 0o600)
			}
			fixed = true
		}
	}
	return &Identity{Private: priv, Public: priv.Public().(ed25519.PublicKey)}, fixed, nil
}

// LoadOrCreateIdentity returns the node key and creates it on the very first
// start. A key that exists is never replaced: if the file is damaged the
// call fails, because a new key would be a new node.
func (s *Store) LoadOrCreateIdentity() (id *Identity, created, permsFixed bool, err error) {
	id, permsFixed, err = s.LoadIdentity()
	if err == nil {
		return id, false, permsFixed, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, false, err
	}
	id, err = s.createKey(identityFile)
	if err != nil {
		return nil, false, false, err
	}
	return id, true, false, nil
}

// createKey generates a key pair and writes it to the named file.
func (s *Store) createKey(name string) (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("state: generate key: %w", err)
	}
	if err := s.writeKey(name, priv); err != nil {
		return nil, err
	}
	return &Identity{Private: priv, Public: pub}, nil
}

func (s *Store) writeKey(name string, priv ed25519.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return fmt.Errorf("state: encode key: %w", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := WriteFileAtomic(filepath.Join(s.dir, name), data, 0o600); err != nil {
		return fmt.Errorf("state: write key: %w", err)
	}
	return nil
}

// Key rotation. The new key is written to its own file before the controller
// is asked, so that a crash or a lost answer never leaves the node with a key
// the controller has but the host has not. Only when the controller confirmed
// the new key does it replace identity.pem; the old private key is then gone.

// PendingIdentity returns the key a rotation moves to, or nil when no
// rotation is under way. A pending key that already is the node key is the
// trace of a promotion cut short and is removed.
func (s *Store) PendingIdentity() (*Identity, error) {
	id, _, err := s.loadKey(pendingFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cur, _, err := s.LoadIdentity(); err == nil && cur.Public.Equal(id.Public) {
		if s.lock != nil {
			if err := s.DiscardPendingIdentity(); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	return id, nil
}

// PendingOrNewIdentity returns the pending key and creates one when there is
// none. A pending key is reused: the controller may already hold it.
func (s *Store) PendingOrNewIdentity() (*Identity, error) {
	if id, err := s.PendingIdentity(); id != nil || err != nil {
		return id, err
	}
	return s.createKey(pendingFile)
}

// PromotePendingIdentity makes the pending key the node key. A crash between
// the two steps leaves both files with the new key, which PendingIdentity
// cleans up.
func (s *Store) PromotePendingIdentity() (*Identity, error) {
	id, err := s.PendingIdentity()
	if err != nil {
		return nil, err
	}
	if id == nil {
		return nil, errors.New("state: no pending key")
	}
	if err := s.writeKey(identityFile, id.Private); err != nil {
		return nil, err
	}
	if err := s.DiscardPendingIdentity(); err != nil {
		return nil, err
	}
	return id, nil
}

// DiscardPendingIdentity removes the pending key.
func (s *Store) DiscardPendingIdentity() error {
	err := os.Remove(filepath.Join(s.dir, pendingFile))
	if err == nil || errors.Is(err, os.ErrNotExist) {
		syncDir(s.dir)
		return nil
	}
	return fmt.Errorf("state: %w", err)
}

// LoadState reads state.json. A missing file yields an empty state.
func (s *Store) LoadState() (*State, error) {
	data, err := readLimited(filepath.Join(s.dir, stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return &State{Version: stateVersion}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("state: %s: %w", stateFile, err)
	}
	if st.Version > stateVersion {
		return nil, fmt.Errorf("state: %s was written by a newer agent (version %d)", stateFile, st.Version)
	}
	st.Version = stateVersion
	return &st, nil
}

// SaveState writes state.json.
func (s *Store) SaveState(st *State) error {
	st.Version = stateVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(s.dir, stateFile), data, 0o600)
}

// LoadPlan reads the cached plan as it came from the controller. The caller
// verifies the signature again: the cache is not trusted more than the
// network. A missing cache yields nil.
func (s *Store) LoadPlan() (*protocol.SignedPlan, error) {
	data, err := readLimited(filepath.Join(s.dir, planFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sp protocol.SignedPlan
	if err := json.Unmarshal(data, &sp); err != nil {
		return nil, fmt.Errorf("state: %s: %w", planFile, err)
	}
	return &sp, nil
}

// SavePlan writes the plan cache.
func (s *Store) SavePlan(sp *protocol.SignedPlan) error {
	data, err := json.Marshal(sp)
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(s.dir, planFile), data, 0o600)
}

// DeletePlan removes the plan cache.
func (s *Store) DeletePlan() error {
	err := os.Remove(filepath.Join(s.dir, planFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
