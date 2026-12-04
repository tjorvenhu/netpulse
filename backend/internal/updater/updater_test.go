package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

var testNow = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

type fixture struct {
	t   *testing.T
	dir string
	now time.Time
	svc *Service
}

func newFixture(t *testing.T, version string) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), now: testNow}
	for _, d := range []string{StateDir, RequestDir} {
		if err := os.MkdirAll(filepath.Join(f.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.svc = New(Deps{Dir: f.dir, Version: version, Clock: func() time.Time { return f.now }})
	return f
}

func (f *fixture) write(dir, name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, dir, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) heartbeat(at time.Time) {
	f.write(StateDir, UpdaterFile, fmt.Sprintf(`{"updater_version":1,"heartbeat_at":%q,"host_version":"1.3.0","checked_at":%q,"check_error":""}`,
		at.Format(time.RFC3339), at.Format(time.RFC3339)))
}

func (f *fixture) available(version string) {
	f.write(StateDir, AvailableFile, fmt.Sprintf(`{"version":%q,"published_at":"2026-12-01T08:00:00Z","html_url":"https://github.com/o/r/releases/tag/v%s","notes":"Fixes.","notes_truncated":false,"verified":true}`,
		version, version))
}

func (f *fixture) status() contract.ServerUpdateStatus {
	f.t.Helper()
	st, err := f.svc.Status(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func hostJobJSON(id, version, state string, updated time.Time, extra string) string {
	return fmt.Sprintf(`{"id":%q,"version":%q,"from_version":"1.3.0","state":%q,"reason":"","message":"step","rolled_back":false,"backup":"","started_at":%q,"updated_at":%q,"finished_at":""%s,"log_tail":[]}`,
		id, version, state, updated.Format(time.RFC3339), updated.Format(time.RFC3339), extra)
}

func blocked(st contract.ServerUpdateStatus) string {
	if st.BlockedReason == nil {
		return ""
	}
	return *st.BlockedReason
}

func TestStatusDisabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		svc  *Service
	}{
		{"no directory configured", New(Deps{Version: "v1.3.0"})},
		{"directory not mounted", New(Deps{Dir: filepath.Join(t.TempDir(), "missing"), Version: "v1.3.0"})},
	} {
		st, err := tc.svc.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st.Enabled || st.CanRequest || blocked(st) != BlockDisabled || st.InstalledVersion != "1.3.0" || st.History == nil {
			t.Errorf("%s: %+v", tc.name, st)
		}
		if _, err := tc.svc.Request(context.Background(), "1.4.0", nil); !isConflict(err) {
			t.Errorf("%s: request answered %v, want a conflict", tc.name, err)
		}
	}
}

func TestStatusBlockedReasons(t *testing.T) {
	id := uuid.NewString()
	for _, tc := range []struct {
		name      string
		version   string
		heartbeat time.Duration // age; negative: none
		available string
		status    string
		want      string
	}{
		{"no heartbeat", "1.3.0", -1, "1.4.0", "", BlockNotInstalled},
		{"heartbeat too old", "1.3.0", 14 * time.Hour, "1.4.0", "", BlockNotInstalled},
		{"newer release", "1.3.0", time.Hour, "1.4.0", "", ""},
		{"same release", "v1.4.0", time.Hour, "1.4.0", "", BlockNoRelease},
		{"no release known", "1.3.0", time.Hour, "", "", BlockNoRelease},
		{"development build", "dev", time.Hour, "1.4.0", "", BlockNotARelease},
		{"update running", "1.3.0", time.Hour, "1.4.0", hostJobJSON(id, "1.4.0", StatePulling, testNow.Add(-time.Minute), ""), BlockRunning},
		{"update finished", "1.3.0", time.Hour, "1.4.0", hostJobJSON(id, "1.4.0", StateFailed, testNow.Add(-time.Minute), ""), ""},
		{"update stale", "1.3.0", time.Hour, "1.4.0", hostJobJSON(id, "1.4.0", StateBackup, testNow.Add(-4*time.Hour), ""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.version)
			if tc.heartbeat >= 0 {
				f.heartbeat(testNow.Add(-tc.heartbeat))
			}
			if tc.available != "" {
				f.available(tc.available)
			}
			if tc.status != "" {
				f.write(StateDir, StatusFile, tc.status)
			}
			st := f.status()
			if !st.Enabled || blocked(st) != tc.want || st.CanRequest != (tc.want == "") {
				t.Fatalf("blocked %q, can_request %v, want %q", blocked(st), st.CanRequest, tc.want)
			}
		})
	}
}

func TestStatusReadsHostFiles(t *testing.T) {
	f := newFixture(t, "v1.3.0")
	f.heartbeat(testNow.Add(-time.Hour))
	f.write(StateDir, AvailableFile, `{"version":"v1.4.0","published_at":"2026-12-01T08:00:00Z","html_url":"javascript:alert(1)","notes":"`+
		strings.Repeat("x", NotesMax+5)+`","notes_truncated":false,"verified":true}`)
	id := uuid.NewString()
	// A failed job with a reason that is not a code and a backup name
	// that is a path.
	raw := hostJobJSON(id, "1.4.0", StateFailed, testNow.Add(-time.Minute), "")
	raw = strings.Replace(raw, `"reason":""`, `"reason":"Rm -rf /"`, 1)
	raw = strings.Replace(raw, `"backup":""`, `"backup":"../../etc"`, 1)
	raw = strings.Replace(raw, `"log_tail":[]`, `"log_tail":["line \u001b[31mred","second"]`, 1)
	f.write(StateDir, StatusFile, raw)

	st := f.status()
	if st.Available == nil || st.Available.Version != "1.4.0" || st.Available.HTMLURL != "" || !st.Available.NotesTruncated ||
		len([]rune(st.Available.Notes)) != NotesMax || !st.UpdateAvailable {
		t.Fatalf("available: %+v", st.Available)
	}
	if st.HostVersion == nil || *st.HostVersion != "1.3.0" || st.CheckedAt == nil || st.CheckError != nil || st.UpdaterHeartbeatAt == nil {
		t.Fatalf("heartbeat fields: %+v", st)
	}
	j := st.Job
	if j == nil || j.State != StateFailed || j.Reason == nil || *j.Reason != "unknown" || j.Backup != nil ||
		len(j.LogTail) != 2 || j.LogTail[0] != "line [31mred" {
		t.Fatalf("job: %+v", j)
	}
}

func TestStatusIgnoresBadFiles(t *testing.T) {
	f := newFixture(t, "1.3.0")
	f.heartbeat(testNow)
	f.available("1.4.0")
	// Oversized, not JSON, unknown state, bad ID.
	f.write(StateDir, StatusFile, `{"id":"`+strings.Repeat("a", maxStatusFile)+`"}`)
	if st := f.status(); st.Job != nil {
		t.Fatalf("oversized status read: %+v", st.Job)
	}
	for _, raw := range []string{
		`not json`,
		hostJobJSON(uuid.NewString(), "1.4.0", "exploded", testNow, ""),
		hostJobJSON("not-an-id", "1.4.0", StateDone, testNow, ""),
		hostJobJSON(uuid.NewString(), "1.4.0; rm -rf /", StateDone, testNow, ""),
	} {
		f.write(StateDir, StatusFile, raw)
		if st := f.status(); st.Job != nil {
			t.Errorf("%s: job %+v", raw, st.Job)
		}
	}
	// A symbolic link is not followed.
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(hostJobJSON(uuid.NewString(), "1.4.0", StateDone, testNow, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(f.dir, StateDir, StatusFile))
	if err := os.Symlink(target, filepath.Join(f.dir, StateDir, StatusFile)); err != nil {
		t.Logf("symbolic links not available here: %v", err)
		return
	}
	if st := f.status(); st.Job != nil {
		t.Fatalf("followed a symbolic link: %+v", st.Job)
	}
}

func TestRequestLifecycle(t *testing.T) {
	f := newFixture(t, "v1.3.0")
	f.heartbeat(testNow.Add(-time.Hour))
	f.available("1.4.0")
	ctx := context.Background()

	for _, v := range []string{"", "v1.4.0", "1.4", "1.4.0-rc.1", "1.4.0;id", "1.4.0\nx", "01.4.0", "1.5.0", "1.2.0"} {
		if _, err := f.svc.Request(ctx, v, nil); !isValidation(err) {
			t.Errorf("version %q: %v, want a validation problem", v, err)
		}
	}

	// An audit that fails writes nothing.
	auditErr := errors.New("audit down")
	if _, err := f.svc.Request(ctx, "1.4.0", func(contract.ServerUpdateJob) error { return auditErr }); !errors.Is(err, auditErr) {
		t.Fatalf("audit failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, RequestDir, RequestFile)); err == nil {
		t.Fatal("request written although the audit failed")
	}

	var audited contract.ServerUpdateJob
	job, err := f.svc.Request(ctx, "1.4.0", func(j contract.ServerUpdateJob) error { audited = j; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if job.State != StateRequested || job.Version != "1.4.0" || audited.ID != job.ID || job.FromVersion == nil || *job.FromVersion != "1.3.0" {
		t.Fatalf("job %+v, audited %+v", job, audited)
	}
	raw, err := os.ReadFile(filepath.Join(f.dir, RequestDir, RequestFile))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(raw, &req); err != nil || req["id"] != job.ID || req["version"] != "1.4.0" || len(req) != 3 ||
		strings.Count(string(raw), "\n") != 1 {
		t.Fatalf("request file %s", raw)
	}
	entries, _ := os.ReadDir(filepath.Join(f.dir, RequestDir))
	if len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}

	st := f.status()
	if st.Job == nil || st.Job.ID != job.ID || st.Job.State != StateRequested || blocked(st) != BlockRunning {
		t.Fatalf("after the request: %+v", st)
	}
	if _, err := f.svc.Request(ctx, "1.4.0", nil); !isConflict(err) {
		t.Fatalf("second request: %v", err)
	}

	// The host updater picks the request up: it moves the file and
	// writes its own status.
	os.Remove(filepath.Join(f.dir, RequestDir, RequestFile))
	f.write(StateDir, StatusFile, hostJobJSON(job.ID, "1.4.0", StatePulling, testNow, ""))
	if st := f.status(); st.Job == nil || st.Job.State != StatePulling || blocked(st) != BlockRunning {
		t.Fatalf("while pulling: %+v", st.Job)
	}

	// Done: the server restarted with the new version.
	f.write(StateDir, StatusFile, hostJobJSON(job.ID, "1.4.0", StateDone, testNow, ""))
	f.write(StateDir, HistoryFile, hostJobJSON(job.ID, "1.4.0", StateDone, testNow, "")+"\n")
	f.svc.d.Version = "v1.4.0"
	st = f.status()
	if st.Job == nil || st.Job.State != StateDone || st.UpdateAvailable || blocked(st) != BlockNoRelease || len(st.History) != 0 {
		t.Fatalf("after the update: %+v", st)
	}

	// A repair of the running version is allowed.
	if _, err := f.svc.Request(ctx, "1.4.0", nil); err != nil {
		t.Fatalf("repair: %v", err)
	}
}

func TestRequestNotPickedUp(t *testing.T) {
	f := newFixture(t, "1.3.0")
	f.heartbeat(testNow)
	f.available("1.4.0")
	job, err := f.svc.Request(context.Background(), "1.4.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(RequestPickupTimeout + time.Minute)
	st := f.status()
	if st.Job == nil || st.Job.ID != job.ID || st.Job.State != StateRequested || !st.CanRequest ||
		!strings.Contains(st.Job.Message, "did not pick up") {
		t.Fatalf("%+v", st)
	}
	again, err := f.svc.Request(context.Background(), "1.4.0", nil)
	if err != nil || again.ID == job.ID {
		t.Fatalf("replacing a stale request: %+v, %v", again, err)
	}
}

func TestWithdraw(t *testing.T) {
	f := newFixture(t, "1.3.0")
	f.heartbeat(testNow)
	f.available("1.4.0")
	job, err := f.svc.Request(context.Background(), "1.4.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, RequestDir, RequestFile)
	f.svc.Withdraw(uuid.NewString())
	if _, err := os.Stat(path); err != nil {
		t.Fatal("withdrew a request with another ID")
	}
	f.svc.Withdraw(job.ID)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("request not withdrawn")
	}
}

func TestHistory(t *testing.T) {
	f := newFixture(t, "1.3.0")
	f.heartbeat(testNow)
	var lines []string
	ids := []string{}
	for i := range 14 {
		id := uuid.NewString()
		ids = append(ids, id)
		lines = append(lines, hostJobJSON(id, fmt.Sprintf("1.%d.0", i), StateDone, testNow.Add(time.Duration(i)*time.Hour), ""))
		if i == 5 {
			lines = append(lines, "{broken", "")
		}
	}
	f.write(StateDir, HistoryFile, strings.Join(lines, "\n")+"\n")
	f.write(StateDir, StatusFile, lines[len(lines)-1])
	st := f.status()
	if len(st.History) != HistoryMax {
		t.Fatalf("%d entries", len(st.History))
	}
	// Newest first, without the current job.
	if st.History[0].ID != ids[12] || st.History[HistoryMax-1].ID != ids[3] {
		t.Fatalf("order: %s ... %s", st.History[0].Version, st.History[HistoryMax-1].Version)
	}
}

func TestNormalizeVersion(t *testing.T) {
	for in, want := range map[string]string{"v1.2.3": "1.2.3", "1.2.3": "1.2.3", "dev": "dev", "vx": "vx", " v2.0.0 ": "2.0.0", "": ""} {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for v, ok := range map[string]bool{"1.2.3": true, "0.0.0": true, "1.2.3-rc.1": false, "v1.2.3": false, "1.2": false, "1.2.3+b": false, "1234567890.0.0": false} {
		if ValidReleaseVersion(v) != ok {
			t.Errorf("ValidReleaseVersion(%q) != %v", v, ok)
		}
	}
}

func isConflict(err error) bool {
	var he *httpx.Error
	return errors.As(err, &he) && he.Status == 409
}

func isValidation(err error) bool {
	var he *httpx.Error
	return errors.As(err, &he) && he.Code == "validation"
}
