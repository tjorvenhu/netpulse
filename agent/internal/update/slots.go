package update

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	dirName    = "update"
	statusFile = "status.json"
	// MaxStarts is how often a slot is started without confirming itself
	// before it is abandoned.
	MaxStarts = 2
	// maxStatusBytes bounds status.json.
	maxStatusBytes = 1 << 20
	maxFailed      = 32
	maxErrorLen    = 200
)

// Slot is a staged release binary in the state directory. It keeps the
// signed manifest so that the installed binary can verify the file again
// before it runs it.
type Slot struct {
	Version   string `json:"version"`
	File      string `json:"file"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Manifest  []byte `json:"manifest"`
	Signature string `json:"signature"`
	KeyID     string `json:"key_id,omitempty"`
	// Downgrade marks a slot that is older than the running version, staged
	// because the operator allows downgrades.
	Downgrade bool      `json:"downgrade,omitempty"`
	StagedAt  time.Time `json:"staged_at"`
	// Starts counts the starts that did not confirm yet.
	Starts      int       `json:"starts"`
	Confirmed   bool      `json:"confirmed"`
	ConfirmedAt time.Time `json:"confirmed_at,omitzero"`
}

// Status is update/status.json, the marker file of the update. It is
// written atomically.
type Status struct {
	// Current is the slot to run instead of the installed binary.
	Current *Slot `json:"current,omitempty"`
	// Previous is the last confirmed slot before Current. Nil: the
	// installed binary is the fallback.
	Previous *Slot `json:"previous,omitempty"`
	// Failed maps versions that were abandoned after they were started to
	// the reason. They are not installed again automatically.
	Failed map[string]string `json:"failed,omitempty"`
	// Report is the outcome of the latest attempt, sent with every
	// heartbeat until a newer attempt replaces it.
	Report *protocol.UpdateReport `json:"report,omitempty"`
}

// LoadStatus reads update/status.json of a state directory. A missing file
// yields an empty status.
func LoadStatus(stateDir string) (*Status, error) {
	path := filepath.Join(stateDir, dirName, statusFile)
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Status{}, nil
	}
	if err != nil {
		return nil, err
	}
	if st.Size() > maxStatusBytes {
		return nil, fmt.Errorf("update: %s is larger than %d bytes", statusFile, maxStatusBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("update: %s: %w", statusFile, err)
	}
	return &s, nil
}

// SaveStatus writes update/status.json atomically.
func SaveStatus(stateDir string, s *Status) error {
	dir := filepath.Join(stateDir, dirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(filepath.Join(dir, statusFile), data, 0o600)
}

func report(version, st, errText string, at time.Time) *protocol.UpdateReport {
	if len(errText) > maxErrorLen {
		errText = errText[:maxErrorLen]
	}
	return &protocol.UpdateReport{Version: version, State: st, Error: errText, At: at.UTC().Truncate(time.Millisecond)}
}

// Status returns the current update status.
func (u *Updater) Status() (*Status, error) { return LoadStatus(u.o.StateDir) }

// Stage makes the downloaded file of c the current slot. A confirmed current
// slot becomes the previous one; files of older slots are removed.
func (u *Updater) Stage(c Candidate, path string) error {
	s, err := LoadStatus(u.o.StateDir)
	if err != nil {
		return &Failure{Class: ClassInstall, Err: err}
	}
	now := u.o.Now()
	if s.Current != nil && s.Current.Confirmed {
		s.Previous = s.Current
	}
	s.Current = &Slot{
		Version: c.Version, File: filepath.Base(path), OS: c.Artifact.OS, Arch: c.Artifact.Arch,
		SHA256: c.Manifest.SHA256, Size: c.Manifest.Size, Manifest: c.Artifact.Manifest, Signature: c.Artifact.Signature,
		KeyID: c.Artifact.KeyID, Downgrade: c.Downgrade, StagedAt: now.UTC(),
	}
	s.Report = report(c.Version, protocol.UpdateStaged, "", now)
	if err := SaveStatus(u.o.StateDir, s); err != nil {
		return &Failure{Class: ClassInstall, Err: err}
	}
	prune(u.o.StateDir, s)
	return nil
}

// Fail records a refused or failed attempt as the report. The version may
// be offered and tried again later.
func (u *Updater) Fail(version string, err error) *protocol.UpdateReport {
	s, lerr := LoadStatus(u.o.StateDir)
	if lerr != nil {
		s = &Status{}
	}
	s.Report = report(version, protocol.UpdateFailed, ClassOf(err), u.o.Now())
	if serr := SaveStatus(u.o.StateDir, s); serr != nil {
		u.o.Logger.Warn("update status not written", "error", serr.Error())
	}
	return s.Report
}

// Confirm marks the current slot as working when it runs version. It
// reports whether the slot was confirmed now.
func (u *Updater) Confirm(version string) (bool, error) {
	s, err := LoadStatus(u.o.StateDir)
	if err != nil {
		return false, err
	}
	if s.Current == nil || s.Current.Version != version || s.Current.Confirmed {
		return false, nil
	}
	now := u.o.Now()
	s.Current.Confirmed, s.Current.ConfirmedAt, s.Current.Starts = true, now.UTC(), 0
	s.Report = report(version, protocol.UpdateUpdated, "", now)
	if err := SaveStatus(u.o.StateDir, s); err != nil {
		return false, err
	}
	prune(u.o.StateDir, s)
	return true, nil
}

// IsFailed reports whether version was abandoned before.
func (s *Status) IsFailed(version string) bool {
	_, ok := s.Failed[version]
	return ok
}

// prune removes slot binaries and unfinished downloads that status.json
// does not name.
func prune(stateDir string, s *Status) {
	dir := filepath.Join(stateDir, dirName)
	keep := map[string]bool{statusFile: true}
	for _, sl := range []*Slot{s.Current, s.Previous} {
		if sl != nil {
			keep[sl.File] = true
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if keep[name] || e.IsDir() {
			continue
		}
		if strings.HasPrefix(name, "netpulse-agent-") || strings.HasPrefix(name, ".download-") || strings.HasPrefix(name, "."+statusFile) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// LaunchOptions configure Prepare.
type LaunchOptions struct {
	StateDir string
	// Version is the version of the binary that runs Prepare.
	Version string
	// RunningSlot is the slot version when a slot binary runs Prepare (see
	// RunningSlot), empty for the installed binary.
	RunningSlot    string
	Keys           []ed25519.PublicKey
	AllowDowngrade bool
	GOOS, GOARCH   string
	Now            func() time.Time
}

// Launch is the decision of Prepare.
type Launch struct {
	// Path is the slot binary to run instead of the installed one, empty to
	// run the installed binary.
	Path    string
	Version string
	// Notes describe what Prepare changed, for the log.
	Notes []string
}

// Prepare decides, at the start of a binary, whether a staged release runs
// instead. It verifies the slot file again with the keys of the binary that
// runs Prepare, counts the start, and abandons a slot that was started
// MaxStarts times without confirming itself: the previous confirmed slot or
// the installed binary takes over and the abandoned version is recorded as
// rolled back. The caller holds the lock of the state directory.
//
// After a release key rotation the installed binary may not know the key of
// the current slot. When the previous slot is confirmed, verifies with the
// installed keys and is newer, it is started instead: it knows the newer
// keys (the rotation release carries both) and hands over to the current
// slot after verifying it itself. Every binary in that chain was verified by
// the one before it, starting with the installed binary.
func Prepare(o LaunchOptions) (Launch, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.GOOS == "" {
		o.GOOS, o.GOARCH = goos, goarch
	}
	var l Launch
	s, err := LoadStatus(o.StateDir)
	if err != nil {
		return l, err
	}
	changed := false
	defer func() {
		if changed {
			prune(o.StateDir, s)
		}
	}()
	for s.Current != nil {
		cur := s.Current
		cmp, cerr := protocol.CompareVersions(cur.Version, o.Version)
		if o.RunningSlot != "" && (cerr != nil || cmp <= 0) {
			// A slot binary hands over only to a newer release. It is the
			// current slot itself, or the previous one that was started
			// for a chain that is gone by now.
			break
		}
		if cerr != nil || cmp == 0 || (cmp < 0 && !(cur.Downgrade && o.AllowDowngrade)) {
			// The installed binary is as new or newer (the operator updated
			// it by hand), or it is a development build: it runs itself.
			l.Notes = append(l.Notes, fmt.Sprintf("staged release %s not used: the installed binary is %s", cur.Version, o.Version))
			s.Current, s.Previous = nil, nil
			changed = true
			break
		}
		if !cur.Confirmed && cur.Starts >= MaxStarts {
			l.Notes = append(l.Notes, fmt.Sprintf("release %s did not confirm itself after %d starts: rolled back", cur.Version, cur.Starts))
			abandon(s, cur.Version, ClassStart, o.Now())
			changed = true
			continue
		}
		if err := verifySlot(o, cur); err != nil {
			if prev := bridge(o, s, err); prev != nil {
				l.Notes = append(l.Notes, fmt.Sprintf("staged release %s is signed with a release key this binary does not know: starting %s, which checks it", cur.Version, prev.Version))
				l.Path, l.Version = filepath.Join(o.StateDir, dirName, prev.File), prev.Version
				break
			}
			l.Notes = append(l.Notes, fmt.Sprintf("staged release %s refused: %v", cur.Version, err))
			abandon(s, cur.Version, ClassVerify, o.Now())
			changed = true
			continue
		}
		if !cur.Confirmed {
			cur.Starts++
			changed = true
		}
		l.Path, l.Version = filepath.Join(o.StateDir, dirName, cur.File), cur.Version
		break
	}
	if changed {
		if err := SaveStatus(o.StateDir, s); err != nil {
			// Without a durable start count a crashing release could be
			// started forever: run the installed binary.
			return Launch{Notes: append(l.Notes, "update status not written: "+err.Error())}, err
		}
	}
	return l, nil
}

// bridge returns the previous slot when the installed binary should start it
// to reach a current slot it cannot verify itself (see Prepare).
func bridge(o LaunchOptions, s *Status, err error) *Slot {
	prev := s.Previous
	if o.RunningSlot != "" || !errors.Is(err, protocol.ErrReleaseSignature) || prev == nil || !prev.Confirmed {
		return nil
	}
	if c, cerr := protocol.CompareVersions(prev.Version, o.Version); cerr != nil || c <= 0 {
		return nil
	}
	if verifySlot(o, prev) != nil {
		return nil
	}
	return prev
}

// verifySlot checks the slot file against the signed manifest with the keys
// of the running binary.
func verifySlot(o LaunchOptions, sl *Slot) error {
	if sl.File != slotFile(sl.Version) {
		return errors.New("unexpected file name")
	}
	art := protocol.ReleaseArtifact{OS: o.GOOS, Arch: o.GOARCH, SHA256: sl.SHA256, Size: sl.Size, Manifest: sl.Manifest, Signature: sl.Signature}
	if _, err := protocol.VerifyReleaseArtifact(sl.Version, art, o.Keys); err != nil {
		return err
	}
	sum, n, err := hashFile(filepath.Join(o.StateDir, dirName, sl.File), sl.Size)
	if err != nil {
		return err
	}
	if n != sl.Size || sum != sl.SHA256 {
		return errors.New("the file does not match the signed checksum")
	}
	return nil
}

// abandon drops the current slot for good and falls back to the previous
// one.
func abandon(s *Status, version, class string, now time.Time) {
	if s.Failed == nil {
		s.Failed = map[string]string{}
	}
	if len(s.Failed) >= maxFailed {
		for k := range s.Failed {
			delete(s.Failed, k)
			break
		}
	}
	s.Failed[version] = class
	s.Report = report(version, protocol.UpdateRolledBack, class, now)
	s.Current, s.Previous = s.Previous, nil
}

// Abandon drops the current slot after it could not be executed.
func Abandon(stateDir, version, class string, now time.Time) error {
	s, err := LoadStatus(stateDir)
	if err != nil {
		return err
	}
	if s.Current == nil || s.Current.Version != version {
		return nil
	}
	abandon(s, version, class, now)
	if err := SaveStatus(stateDir, s); err != nil {
		return err
	}
	prune(stateDir, s)
	return nil
}

// RunningSlot returns the version of the slot the running binary was
// started from, or "" when it is not a slot binary.
func RunningSlot(stateDir string) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return slotOf(stateDir, exe)
}

func slotOf(stateDir, exe string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir, err := filepath.Abs(filepath.Join(stateDir, dirName))
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if d := filepath.Dir(exe); d != dir && !(runtime.GOOS == "windows" && strings.EqualFold(d, dir)) {
		return ""
	}
	v, ok := strings.CutPrefix(filepath.Base(exe), "netpulse-agent-")
	v, hasSuffix := strings.CutSuffix(v, exeSuffix)
	if !ok || !hasSuffix || !protocol.ValidVersion(v) {
		return ""
	}
	return v
}
