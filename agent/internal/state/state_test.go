package state

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestIdentityIsCreatedOnceAndKept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "state")
	s := open(t, dir)
	id, created, _, err := s.LoadOrCreateIdentity()
	if err != nil || !created {
		t.Fatalf("first start: created=%v err=%v", created, err)
	}
	if len(id.Private) != ed25519.PrivateKeySize || len(id.Public) != ed25519.PublicKeySize {
		t.Fatalf("key sizes: %d %d", len(id.Private), len(id.Public))
	}
	msg := []byte("proof")
	if !ed25519.Verify(id.Public, msg, ed25519.Sign(id.Private, msg)) {
		t.Fatal("key pair does not verify")
	}
	path := filepath.Join(dir, identityFile)
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("key file mode = %v (%v), want 0600", st.Mode().Perm(), err)
		}
		if ds, _ := os.Stat(dir); ds.Mode().Perm() != 0o700 {
			t.Errorf("state dir mode = %v, want 0700", ds.Mode().Perm())
		}
	}
	before, _ := os.ReadFile(path)
	s.Close()

	// A restart loads the same key and does not touch the file.
	s2 := open(t, dir)
	id2, created, _, err := s2.LoadOrCreateIdentity()
	if err != nil || created {
		t.Fatalf("restart: created=%v err=%v", created, err)
	}
	if !id.Public.Equal(id2.Public) || !id.Private.Equal(id2.Private) {
		t.Fatal("a restart produced a different key: that would be a new node")
	}
	if id.PublicKeyB64() != id2.PublicKeyB64() || id.Fingerprint() != id2.Fingerprint() || len(id.Fingerprint()) != 16 {
		t.Errorf("wire forms differ or fingerprint malformed: %s", id.Fingerprint())
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("the key file was rewritten on restart")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestDamagedIdentityIsNeverReplaced(t *testing.T) {
	for name, content := range map[string]string{
		"garbage":       "not a key",
		"empty":         "",
		"truncated pem": "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2Vw\n",
		"other pem":     "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		"bad der":       "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, identityFile)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s := open(t, dir)
		if id, created, _, err := s.LoadOrCreateIdentity(); err == nil || created || id != nil {
			t.Errorf("%s: a damaged key file was accepted or replaced (created=%v)", name, created)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s: the damaged key file was overwritten", name)
		}
		s.Close()
	}
}

func TestIdentityPermissionsAreTightened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	dir := t.TempDir()
	s := open(t, dir)
	if _, _, _, err := s.LoadOrCreateIdentity(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, identityFile)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, fixed, err := s.LoadOrCreateIdentity()
	if err != nil || !fixed {
		t.Fatalf("fixed=%v err=%v", fixed, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode after load = %v, want 0600", st.Mode().Perm())
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	empty, err := s.LoadState()
	if err != nil || empty.NodeID != "" || empty.Version != stateVersion {
		t.Fatalf("empty state: %+v %v", empty, err)
	}
	notAfter := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	want := &State{
		Controller: "https://np.example.org", NodeID: "0190-node", Name: "DE-FRA-DC-001", PublicID: "pub-1",
		Status: protocol.NodeOnline, ClaimCode: "ABCD-1234", EnrolledAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		ControllerKeys:   []protocol.ControllerKey{{KeyID: "k1", PublicKey: "AAAA", NotAfter: &notAfter}},
		ClockOffsetMs:    -1234,
		ClockOffsetKnown: true,
		Traffic: Traffic{HourStart: time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC), HourBytes: 111,
			DayStart: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), DayBytes: 2222,
			MonthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), MonthBytes: 33333},
		RestartCount: 7,
		Mode:         ModeStopped,
		PendingAcks:  []string{"c1"},
		SeenCommands: []string{"c0", "c1"},
		PlanIssuedAt: time.Date(2026, 12, 3, 21, 0, 0, 0, time.UTC),
		DoneJobs:     map[string]time.Time{"job-1": time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)},
	}
	if err := s.SaveState(want); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(dir, stateFile)); st.Mode().Perm() != 0o600 {
			t.Errorf("state file mode = %v", st.Mode().Perm())
		}
	}
	got, err := s.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if got.NodeID != want.NodeID || got.Name != want.Name || got.Status != want.Status || got.ClockOffsetMs != -1234 ||
		!got.ClockOffsetKnown || got.RestartCount != 7 || got.Mode != ModeStopped || got.Traffic != want.Traffic ||
		!got.PlanIssuedAt.Equal(want.PlanIssuedAt) || !got.DoneJobs["job-1"].Equal(want.DoneJobs["job-1"]) ||
		len(got.ControllerKeys) != 1 || !got.ControllerKeys[0].NotAfter.Equal(notAfter) || got.PendingAcks[0] != "c1" {
		t.Errorf("round trip lost data:\n got %+v\nwant %+v", got, want)
	}

	// Clone is deep.
	c := got.Clone()
	c.DoneJobs["job-2"] = time.Now()
	c.PendingAcks[0] = "changed"
	c.ControllerKeys[0].KeyID = "changed"
	if len(got.DoneJobs) != 1 || got.PendingAcks[0] != "c1" || got.ControllerKeys[0].KeyID != "k1" {
		t.Error("Clone shares memory with the original")
	}
}

func TestStateErrors(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadState(); err == nil {
		t.Error("damaged state.json accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(`{"version":99,"node_id":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadState(); err == nil {
		t.Error("state of a newer agent accepted")
	}
}

func TestPlanCache(t *testing.T) {
	s := open(t, t.TempDir())
	if sp, err := s.LoadPlan(); err != nil || sp != nil {
		t.Fatalf("empty cache: %v %v", sp, err)
	}
	want := &protocol.SignedPlan{KeyID: "k1", Signature: "c2ln", Plan: []byte(`{"version":"v1"}`)}
	if err := s.SavePlan(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadPlan()
	if err != nil || got.KeyID != "k1" || got.Signature != "c2ln" || !bytes.Equal(got.Plan, want.Plan) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if err := s.DeletePlan(); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePlan(); err != nil {
		t.Errorf("deleting a missing cache: %v", err)
	}
	if sp, _ := s.LoadPlan(); sp != nil {
		t.Error("plan cache survived DeletePlan")
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), planFile), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadPlan(); err == nil {
		t.Error("damaged plan cache accepted")
	}
}

func TestLockExcludesSecondProcess(t *testing.T) {
	dir := t.TempDir()
	first := open(t, dir)
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open = %v, want ErrLocked", err)
	}
	// Reading local state stays possible while the agent runs.
	ro, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	if _, err := ro.LoadState(); err != nil {
		t.Errorf("read-only LoadState: %v", err)
	}
	if err := ro.Close(); err != nil {
		t.Errorf("read-only Close: %v", err)
	}
	first.Close()
	again, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after release: %v", err)
	}
	again.Close()
	if _, err := OpenReadOnly(filepath.Join(dir, "missing")); err == nil {
		t.Error("OpenReadOnly on a missing directory succeeded")
	}
}

func TestWriteFileAtomicReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	for _, content := range []string{"first", "second, longer content", "3"} {
		if err := WriteFileAtomic(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != content {
			t.Fatalf("content = %q, want %q", got, content)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("%d entries in the directory, want only the file", len(entries))
	}
	if err := WriteFileAtomic(filepath.Join(dir, "missing-dir", "f"), []byte("x"), 0o600); err == nil {
		t.Error("write into a missing directory succeeded")
	}
}

func TestPendingIdentityRotation(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	cur, _, _, err := s.LoadOrCreateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.PendingIdentity(); p != nil || err != nil {
		t.Fatalf("pending before a rotation: %v %v", p, err)
	}
	next, err := s.PendingOrNewIdentity()
	if err != nil || next.Public.Equal(cur.Public) {
		t.Fatalf("new pending key: %v", err)
	}
	// Asked again, for instance after a lost answer: the same key.
	again, err := s.PendingOrNewIdentity()
	if err != nil || !again.Public.Equal(next.Public) {
		t.Fatal("a second call made another pending key")
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(dir, pendingFile)); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("pending key file mode = %v (%v)", st.Mode().Perm(), err)
		}
	}
	// Until it is promoted, the node key stays.
	if id, _, _ := s.LoadIdentity(); !id.Public.Equal(cur.Public) {
		t.Fatal("the node key changed before the promotion")
	}
	promoted, err := s.PromotePendingIdentity()
	if err != nil || !promoted.Public.Equal(next.Public) {
		t.Fatalf("promote: %v", err)
	}
	if id, _, _ := s.LoadIdentity(); !id.Public.Equal(next.Public) {
		t.Fatal("the node key is not the promoted one")
	}
	if _, err := os.Stat(filepath.Join(dir, pendingFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending file left behind: %v", err)
	}
	if _, err := s.PromotePendingIdentity(); err == nil {
		t.Fatal("promotion without a pending key")
	}

	// A promotion cut short between its two steps: both files hold the
	// new key. The leftover is recognized and removed.
	data, err := os.ReadFile(filepath.Join(dir, identityFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pendingFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PendingIdentity(); p != nil || err != nil {
		t.Fatalf("leftover reported as pending: %v %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(dir, pendingFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("leftover not removed")
	}

	// A discarded rotation leaves the node key alone.
	if _, err := s.PendingOrNewIdentity(); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardPendingIdentity(); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingIdentity(); p != nil {
		t.Fatal("pending key after discard")
	}
	if id, _, _ := s.LoadIdentity(); !id.Public.Equal(next.Public) {
		t.Fatal("discard touched the node key")
	}
}
