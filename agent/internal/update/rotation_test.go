package update

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestPrepareAcrossKeyRotation: the installed 1.4.0 knows only the old key.
// 1.5.0 is signed with the old key and carries both. 1.6.0 is signed with
// the new key only. The installed binary starts 1.5.0, which checks 1.6.0
// and hands over to it.
func TestPrepareAcrossKeyRotation(t *testing.T) {
	old, rotated, stranger := newRelease(t), newRelease(t), newRelease(t)
	s := newServer(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	both := []ed25519.PublicKey{old.pub, rotated.pub}
	installed := LaunchOptions{Version: "1.4.0", Keys: []ed25519.PublicKey{old.pub}, GOOS: "linux", GOARCH: "amd64", Now: func() time.Time { return now }}
	fromSlot := func(dir, v string) LaunchOptions {
		o := installed
		o.StateDir, o.Version, o.RunningSlot, o.Keys = dir, v, v, both
		return o
	}

	type step struct {
		o       func(dir string) LaunchOptions
		wantRun string
	}
	inst := func(dir string) LaunchOptions { o := installed; o.StateDir = dir; return o }
	slot := func(v string) func(string) LaunchOptions {
		return func(dir string) LaunchOptions { return fromSlot(dir, v) }
	}
	tests := []struct {
		name       string
		next       release // signs 1.6.0
		confirm15  bool
		steps      []step
		wantFailed string
	}{
		{"chain through the previous release", rotated, true,
			[]step{{inst, "1.5.0"}, {slot("1.5.0"), "1.6.0"}, {slot("1.6.0"), ""}}, ""},
		{"unconfirmed previous release is no bridge", rotated, false,
			[]step{{inst, ""}}, "1.6.0"},
		{"the bridge refuses a foreign key", stranger, true,
			[]step{{inst, "1.5.0"}, {slot("1.5.0"), ""}, {inst, "1.5.0"}}, "1.6.0"},
		{"a slot does not hand over to itself or older", rotated, true,
			[]step{{slot("1.7.0"), ""}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			u15 := testUpdater(t, old, s.options(Options{StateDir: dir, Version: "1.4.0"}))
			stage(t, old, s, u15, "1.5.0", []byte("binary 1.5.0"))
			if tt.confirm15 {
				if _, err := u15.Confirm("1.5.0"); err != nil {
					t.Fatal(err)
				}
			}
			// 1.5.0 knows both keys and stages 1.6.0.
			u16 := testUpdater(t, tt.next, s.options(Options{StateDir: dir, Version: "1.5.0", Keys: both}))
			s.files["/1.6.0"] = []byte("binary 1.6.0")
			c, err := u16.Check(protocol.ReleaseInfo{Version: "1.6.0", Artifacts: []protocol.ReleaseArtifact{
				tt.next.artifact(t, "1.6.0", "linux", "amd64", "https://example.com/1.6.0", []byte("binary 1.6.0"))}})
			if tt.next.pub.Equal(stranger.pub) {
				// The running 1.5.0 would refuse it; staged here to see that
				// the hand-over refuses it as well.
				c = Candidate{Version: "1.6.0", Artifact: tt.next.artifact(t, "1.6.0", "linux", "amd64", "https://example.com/1.6.0", []byte("binary 1.6.0"))}
				c.Manifest, _ = protocol.CheckReleaseManifest("1.6.0", c.Artifact)
			} else if err != nil {
				t.Fatal(err)
			}
			path, err := u16.Download(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if err := u16.Stage(c, path); err != nil {
				t.Fatal(err)
			}
			for i, st := range tt.steps {
				l, err := Prepare(st.o(dir))
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				if l.Version != st.wantRun {
					t.Fatalf("step %d: runs %q, want %q (notes %v)", i, l.Version, st.wantRun, l.Notes)
				}
				if l.Path != "" {
					if _, err := os.Stat(l.Path); err != nil || filepath.Base(l.Path) != "netpulse-agent-"+st.wantRun {
						t.Fatalf("step %d: path %s: %v", i, l.Path, err)
					}
				}
			}
			status, err := LoadStatus(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantFailed != "" && !status.IsFailed(tt.wantFailed) {
				t.Fatalf("failed = %v, want %s", status.Failed, tt.wantFailed)
			}
			if tt.wantFailed == "" && (status.Current == nil || status.Current.Version != "1.6.0") {
				t.Fatalf("current = %+v", status.Current)
			}
		})
	}
}
