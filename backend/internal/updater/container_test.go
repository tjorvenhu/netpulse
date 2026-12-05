package updater

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testImage has bash, git, flock and the core utilities of a Debian host.
const testImage = "buildpack-deps:bookworm-scm@sha256:c1074fbc2283024832adb97a9dab3f7717bbbb49e606cd00ccbfcdcb4ca92c8d"

// TestUpdaterInContainer runs infrastructure/updater/test/run.sh: the server
// installer and the host updater against a stubbed Docker and a local git
// origin, through every way an update can end. Then the state files the
// shell wrote are read back the way the server reads them. Runs only with
// NETPULSE_TEST_DOCKER=1.
func TestUpdaterInContainer(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_DOCKER") != "1" {
		t.Skip("set NETPULSE_TEST_DOCKER=1 to run the host updater in a container")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker not found")
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	cmd := exec.Command(docker, "run", "--rm", "-v", repo+":/repo:ro", "-v", out+":/out", testImage,
		"bash", "/repo/infrastructure/updater/test/run.sh")
	cmd.Env = append(os.Environ(), "MSYS_NO_PATHCONV=1")
	got, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(got), "UPDATER-TEST-OK") {
		t.Fatalf("container run: %v\n%s", err, got)
	}

	read := func(scenario string) *Service {
		t.Helper()
		dir := t.TempDir()
		state := filepath.Join(dir, StateDir)
		if err := os.MkdirAll(state, 0o755); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(out, scenario))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(out, scenario, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(state, e.Name()), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return New(Deps{Dir: dir, Version: "v1.3.0", Clock: time.Now})
	}
	ctx := context.Background()

	st, err := read("check").Status(ctx)
	if err != nil || !st.UpdaterInstalled || st.Available == nil || st.Available.Version != "1.4.0" || !st.UpdateAvailable ||
		st.HostVersion == nil || *st.HostVersion != "1.3.0" || st.CheckedAt == nil || st.CheckError != nil {
		t.Fatalf("after check: %+v, %v", st, err)
	}
	st, _ = read("invalid").Status(ctx)
	if st.Job == nil || st.Job.State != StateFailed || st.Job.Reason == nil || *st.Job.Reason != "invalid_request" {
		t.Fatalf("invalid request: %+v", st.Job)
	}
	st, _ = read("rollback").Status(ctx)
	if j := st.Job; j == nil || j.State != StateFailed || *j.Reason != "health" || !j.RolledBack || j.Backup == nil || len(j.LogTail) == 0 ||
		j.FromVersion == nil || *j.FromVersion != "1.3.0" {
		t.Fatalf("rollback: %+v", st.Job)
	}
	for _, l := range st.Job.LogTail {
		if strings.Contains(l, "hunter2") || strings.Contains(l, "c2VjcmV0") {
			t.Fatalf("secret in the log tail: %q", l)
		}
	}
	st, _ = read("done").Status(ctx)
	if j := st.Job; j == nil || j.State != StateDone || j.Version != "1.4.0" || j.FinishedAt == nil || j.RequestedAt == nil || len(j.LogTail) != 0 {
		t.Fatalf("done: %+v", st.Job)
	}
	if len(st.History) != 8 {
		t.Fatalf("history: %d entries", len(st.History))
	}
	for _, h := range st.History {
		if h.State != StateFailed || h.Reason == nil {
			t.Errorf("history entry %+v", h)
		}
	}
}
