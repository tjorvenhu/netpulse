package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type outcome struct {
	code   int
	stdout string
	stderr string
}

func testKnobs() engine.TestKnobs {
	return engine.TestKnobs{
		HeartbeatInterval: 40 * time.Millisecond, FlushInterval: 40 * time.Millisecond,
		BackoffBase: 20 * time.Millisecond, BackoffMax: 80 * time.Millisecond, BackoffMin: 10 * time.Millisecond,
		PlanRetry: 100 * time.Millisecond, SaveInterval: 50 * time.Millisecond, MinTaskIntervalSec: 1,
		HasRoute: func(v int) bool { return v == 4 }, AnchorAnyPort: true,
	}
}

// emptyConfig keeps a configuration file of the machine the tests run on out
// of the picture.
func emptyConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.conf")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func invoke(t *testing.T, ctx context.Context, environ []string, args ...string) outcome {
	t.Helper()
	var stdout, stderr syncBuffer
	a := &app{stdout: &stdout, stderr: &stderr, environ: environ, knobs: testKnobs()}
	code := a.main(ctx, args)
	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		out := invoke(t, t.Context(), nil, args...)
		if out.code != exitOK || !strings.HasPrefix(out.stdout, "netpulse-agent dev ") || !strings.Contains(out.stdout, "protocol 1") {
			t.Errorf("%v: code %d, output %q", args, out.code, out.stdout)
		}
	}
	out := invoke(t, t.Context(), nil, "version", "--json")
	var v struct {
		Version  string `json:"version"`
		Protocol int    `json:"protocol"`
	}
	if err := json.Unmarshal([]byte(out.stdout), &v); err != nil || v.Version != "dev" || v.Protocol != protocol.Version {
		t.Errorf("version --json = %q (%v)", out.stdout, err)
	}
}

func TestHelpListsEveryKey(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"run", "--help"}} {
		out := invoke(t, t.Context(), nil, args...)
		if out.code != exitOK {
			t.Errorf("%v: code %d, stderr %q", args, out.code, out.stderr)
		}
		for _, k := range config.Keys {
			if !strings.Contains(out.stdout, k.Env()) || !strings.Contains(out.stdout, "--"+k.Flag()) {
				t.Errorf("%v: help does not mention %s", args, k.Env())
			}
		}
	}
}

func TestUsageErrors(t *testing.T) {
	conf := emptyConfig(t)
	dir := t.TempDir()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown command", []string{"shell"}, "unknown command"},
		{"unknown flag", []string{"run", "--exec", "id"}, "flag provided but not defined"},
		{"stray argument", []string{"status", "now"}, "unexpected argument"},
		{"no controller", []string{"run", "--config", conf, "--state-dir", dir}, "NETPULSE_CONTROLLER is not set"},
		{"no controller for enroll", []string{"enroll", "--config", conf, "--state-dir", dir}, "NETPULSE_CONTROLLER is not set"},
		{"http controller", []string{"--config", conf, "--controller", "http://controller.example.org"}, "https is required"},
		{"bad profile", []string{"--config", conf, "--controller", "https://controller.example.org", "--profile", "turbo"}, "unknown profile"},
		{"bad exemption", []string{"--config", conf, "--controller", "https://controller.example.org", "--allow-private-cidrs", "0.0.0.0/0"}, "NETPULSE_ALLOW_PRIVATE_CIDRS"},
		{"missing config file", []string{"status", "--config", filepath.Join(dir, "absent.conf")}, "config file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := invoke(t, t.Context(), nil, tc.args...)
			if out.code != exitUsage || !strings.Contains(out.stderr, tc.want) {
				t.Errorf("code %d, stderr %q; want code %d and %q", out.code, out.stderr, exitUsage, tc.want)
			}
		})
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a refused invocation left files in the state directory: %v", entries)
	}
}

func TestFlagWinsOverEnvironmentWinsOverFile(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "agent.conf")
	content := "# test\nNETPULSE_PROFILE=minimal\nexport NETPULSE_MAX_RPS=\"1.5\"\nNETPULSE_STATE_DIR=" + filepath.ToSlash(filepath.Join(t.TempDir(), "absent")) + "\n"
	if err := os.WriteFile(conf, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		environ []string
		args    []string
		want    int
	}{
		{"file only", nil, nil, 4},
		{"environment over file", []string{"NETPULSE_PROFILE=anchor", "NETPULSE_UNRELATED=1"}, nil, 128},
		{"flag over environment", []string{"NETPULSE_PROFILE=anchor"}, []string{"--profile=high_performance"}, 64},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"selftest", "--json", "--config", conf}, tc.args...)
			out := invoke(t, t.Context(), tc.environ, args...)
			var rep selftestReport
			if err := json.Unmarshal([]byte(out.stdout), &rep); err != nil {
				t.Fatalf("output %q: %v", out.stdout, err)
			}
			if rep.Limits.MaxConcurrent != tc.want {
				t.Errorf("max_concurrent = %d, want %d", rep.Limits.MaxConcurrent, tc.want)
			}
			// The file sets a rate below every profile: it holds in all cases.
			if rep.Limits.MaxRequestsPerSec != 1.5 {
				t.Errorf("max_requests_per_sec = %v, want 1.5 from the file", rep.Limits.MaxRequestsPerSec)
			}
		})
	}
}

func checkNamed(rep selftestReport, name string) check {
	for _, c := range rep.Checks {
		if c.Name == name {
			return c
		}
	}
	return check{Name: name, Status: "absent"}
}

func TestSelftest(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	conf := emptyConfig(t)

	t.Run("fresh host", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "state")
		out := invoke(t, t.Context(), nil, "selftest", "--json", "--config", conf, "--state-dir", dir,
			"--controller", ctl.URL, "--allow-insecure-controller=1")
		var rep selftestReport
		if err := json.Unmarshal([]byte(out.stdout), &rep); err != nil {
			t.Fatalf("output %q: %v", out.stdout, err)
		}
		if out.code != exitOK || !rep.OK {
			t.Errorf("code %d, report %+v", out.code, rep)
		}
		want := map[string]string{
			"configuration": checkOK, "state_directory": checkWarn, "node_key": checkInfo, "enrollment": checkInfo,
			"address_policy": checkOK, "ipv4": checkOK, "module_tcp": checkOK, "module_http": checkOK, "module_tls": checkOK,
			"module_throughput": checkInfo,
			// The test controller speaks plain http.
			"controller": checkWarn, "clock": checkOK,
		}
		for name, status := range want {
			if c := checkNamed(rep, name); c.Status != status {
				t.Errorf("check %s = %s (%s), want %s", name, c.Status, c.Detail, status)
			}
		}
		if !rep.Capabilities.TCP || !rep.Capabilities.IPv4 || rep.Capabilities.CPUCores < 1 {
			t.Errorf("capabilities = %+v", rep.Capabilities)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("the self-test created the state directory: %v", err)
		}
		if n := len(ctl.NodeIDs()); n != 0 {
			t.Errorf("the self-test enrolled %d nodes", n)
		}
	})
	t.Run("text output", func(t *testing.T) {
		out := invoke(t, t.Context(), nil, "selftest", "--config", conf, "--state-dir", t.TempDir(),
			"--controller", ctl.URL, "--allow-insecure-controller=1", "--allowed-types", "http,tls")
		if out.code != exitOK || !strings.Contains(out.stdout, "[ok  ] state_directory") ||
			!strings.Contains(out.stdout, "[info] module_tcp: available, switched off by NETPULSE_ALLOWED_TYPES") ||
			!strings.Contains(out.stdout, "Self-test passed with") {
			t.Errorf("code %d, output:\n%s", out.code, out.stdout)
		}
	})
	t.Run("exemptions are called out", func(t *testing.T) {
		out := invoke(t, t.Context(), nil, "selftest", "--json", "--config", conf, "--state-dir", t.TempDir(),
			"--controller", ctl.URL, "--allow-insecure-controller=1", "--allow-private-cidrs", "10.0.0.0/8")
		var rep selftestReport
		if err := json.Unmarshal([]byte(out.stdout), &rep); err != nil {
			t.Fatal(err)
		}
		if c := checkNamed(rep, "address_policy"); c.Status != checkWarn || !strings.Contains(c.Detail, "10.0.0.0/8") {
			t.Errorf("address_policy = %+v", c)
		}
		if got := rep.Limits.PolicyOverrides; len(got) != 1 {
			t.Errorf("policy overrides = %v", got)
		}
	})
	t.Run("controller down", func(t *testing.T) {
		url := fmt.Sprintf("http://127.0.0.1:%d", modtest.ClosedPort(t))
		out := invoke(t, t.Context(), nil, "selftest", "--json", "--config", conf, "--state-dir", t.TempDir(),
			"--controller", url, "--allow-insecure-controller=1")
		var rep selftestReport
		if err := json.Unmarshal([]byte(out.stdout), &rep); err != nil {
			t.Fatal(err)
		}
		if out.code != exitFailure || rep.OK || checkNamed(rep, "controller").Status != checkFail {
			t.Errorf("code %d, report %+v", out.code, rep)
		}
	})
	t.Run("no controller configured", func(t *testing.T) {
		out := invoke(t, t.Context(), nil, "selftest", "--config", conf, "--state-dir", t.TempDir())
		if out.code != exitOK || !strings.Contains(out.stdout, "[warn] controller: NETPULSE_CONTROLLER is not set") {
			t.Errorf("code %d, output:\n%s", out.code, out.stdout)
		}
	})
}

func TestStatusWithoutState(t *testing.T) {
	out := invoke(t, t.Context(), nil, "status", "--config", emptyConfig(t), "--state-dir", filepath.Join(t.TempDir(), "absent"))
	if out.code != exitOK || !strings.Contains(out.stdout, "not enrolled") || !strings.Contains(out.stdout, "not created yet") {
		t.Errorf("code %d, output:\n%s", out.code, out.stdout)
	}
}

func TestEnrollStatusRun(t *testing.T) {
	const token = "s3cret-enrollment-token"
	ctl := testcontroller.New()
	defer ctl.Close()
	ctl.RequireToken(token)
	target := modtest.Listen(t, nil)
	dir := t.TempDir()
	base := []string{"--config", emptyConfig(t), "--state-dir", dir, "--controller", ctl.URL, "--allow-insecure-controller=1",
		"--allow-private-cidrs", "127.0.0.0/8", "--allow-loopback=1", "--log-level", "debug"}
	// The token comes from the environment, as it would on a real host.
	environ := []string{"NETPULSE_ENROLLMENT_TOKEN=" + token, "PATH=/usr/bin"}
	var transcript syncBuffer
	call := func(ctx context.Context, env []string, args ...string) outcome {
		out := invoke(t, ctx, env, append(args, base...)...)
		transcript.Write([]byte(out.stdout + out.stderr))
		return out
	}

	out := call(t.Context(), nil, "enroll")
	if out.code != exitFailure || !strings.Contains(out.stderr, "enrollment failed") || len(ctl.NodeIDs()) != 0 {
		t.Fatalf("enrollment without the token: code %d, stderr %q", out.code, out.stderr)
	}

	out = call(t.Context(), environ, "enroll", "--json")
	var enrolled enrollReport
	if err := json.Unmarshal([]byte(out.stdout), &enrolled); err != nil || out.code != exitOK {
		t.Fatalf("enroll: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}
	ids := ctl.NodeIDs()
	if len(ids) != 1 || ids[0] != enrolled.NodeID || enrolled.Name == "" || enrolled.KeyFingerprint == "" {
		t.Fatalf("enroll reported %+v, controller knows %v", enrolled, ids)
	}
	id := ids[0]

	// A second enroll prints the same node and does not ask the controller.
	out = call(t.Context(), environ, "enroll")
	if out.code != exitOK || !strings.Contains(out.stdout, enrolled.NodeID) || ctl.Node(id).Enrollments != 1 {
		t.Errorf("second enroll: code %d, enrollments %d, output:\n%s", out.code, ctl.Node(id).Enrollments, out.stdout)
	}

	// claim-code enrolls again with the same key and prints the fresh code.
	out = call(t.Context(), nil, "claim-code", "--json")
	var renewed enrollReport
	if err := json.Unmarshal([]byte(out.stdout), &renewed); err != nil || out.code != exitOK {
		t.Fatalf("claim-code: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}
	if renewed.NodeID != id || renewed.ClaimCode == "" || ctl.Node(id).Enrollments != 2 || len(ctl.NodeIDs()) != 1 {
		t.Errorf("claim-code: %+v, enrollments %d, nodes %v", renewed, ctl.Node(id).Enrollments, ctl.NodeIDs())
	}

	// The default command is run.
	ctl.SetPlan(id, protocol.Plan{Version: "v1", Tasks: []protocol.Task{{
		ID: "a", Type: protocol.TypeTCP, ConfigVersion: 1, IntervalSec: 1, TimeoutMs: 2000,
		Target: protocol.Target{ID: "t-a", Host: "127.0.0.1", Port: target.Port(), Category: "anchor", Anchor: true},
	}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan outcome, 1)
	go func() { done <- call(ctx, environ) }()
	waitFor(t, "results from the running agent", func() bool { return len(ctl.Node(id).Results) >= 2 })

	// While it runs: status works, a second agent on the directory does not.
	out = call(t.Context(), nil, "status", "--json")
	var st statusReport
	if err := json.Unmarshal([]byte(out.stdout), &st); err != nil || out.code != exitOK {
		t.Fatalf("status: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}
	if !st.Enrolled || st.NodeID != id || st.KeyFingerprint != enrolled.KeyFingerprint || st.Mode != "running" ||
		st.Controller != ctl.URL || st.PinnedKeys != 1 || st.Plan == nil || !st.Plan.Valid || st.Plan.Version != "v1" || st.Plan.Tasks != 1 {
		t.Errorf("status = %+v, plan %+v", st, st.Plan)
	}
	out = call(t.Context(), environ, "run")
	if out.code != exitFailure || !strings.Contains(out.stderr, "another agent process") {
		t.Errorf("second agent on the same directory: code %d, stderr %q", out.code, out.stderr)
	}

	cancel()
	select {
	case out = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("run did not return after the context ended")
	}
	if out.code != exitOK || !strings.Contains(out.stderr, `"msg":"netpulse-agent starting"`) ||
		!strings.Contains(out.stderr, `"msg":"netpulse-agent stopped"`) || !strings.Contains(out.stderr, "ADDRESS POLICY EXEMPTIONS ARE ACTIVE") {
		t.Errorf("run: code %d, log:\n%s", out.code, out.stderr)
	}
	for _, line := range strings.Split(strings.TrimSpace(out.stderr), "\n") {
		if !json.Valid([]byte(line)) {
			t.Errorf("log line is not JSON: %q", line)
		}
	}
	// Two enrollments: enroll and claim-code. run itself does not enroll again.
	if n := ctl.Node(id); n.Enrollments != 2 || len(n.Heartbeats) == 0 || n.Heartbeats[len(n.Heartbeats)-1].Metrics.RestartCount != 0 {
		t.Errorf("after enroll and the first run: %d enrollments, %d heartbeats", n.Enrollments, len(n.Heartbeats))
	}

	out = call(t.Context(), nil, "status")
	for _, want := range []string{enrolled.Name, id, "v1, 1 tasks", "Mode", "running", "Restarts"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("status does not show %q:\n%s", want, out.stdout)
		}
	}
	if strings.Contains(transcript.String(), token) {
		t.Error("the enrollment token appears in the output or the log")
	}
}

func TestRotateKeyCommand(t *testing.T) {
	ctl := testcontroller.New()
	defer ctl.Close()
	dir := t.TempDir()
	base := []string{"--config", emptyConfig(t), "--state-dir", dir, "--controller", ctl.URL, "--allow-insecure-controller=1",
		"--allow-private-cidrs", "127.0.0.0/8", "--allow-loopback=1"}
	call := func(ctx context.Context, args ...string) outcome {
		return invoke(t, ctx, nil, append(args, base...)...)
	}

	out := call(t.Context(), "rotate-key")
	if out.code != exitFailure || !strings.Contains(out.stderr, "not enrolled") {
		t.Fatalf("rotate-key before enrolling: code %d, stderr %q", out.code, out.stderr)
	}
	out = call(t.Context(), "enroll", "--json")
	var enrolled enrollReport
	if err := json.Unmarshal([]byte(out.stdout), &enrolled); err != nil || out.code != exitOK {
		t.Fatalf("enroll: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}

	out = call(t.Context(), "rotate-key", "--json")
	var rotated rotateReport
	if err := json.Unmarshal([]byte(out.stdout), &rotated); err != nil || out.code != exitOK {
		t.Fatalf("rotate-key: code %d, stdout %q, stderr %q", out.code, out.stdout, out.stderr)
	}
	if rotated.NodeID != enrolled.NodeID || rotated.OldFingerprint != enrolled.KeyFingerprint ||
		rotated.KeyFingerprint == "" || rotated.KeyFingerprint == enrolled.KeyFingerprint || rotated.Controller != ctl.URL {
		t.Fatalf("rotate-key reported %+v after enrolling as %+v", rotated, enrolled)
	}
	if n := ctl.Node(enrolled.NodeID); len(n.OldKeys) != 1 || len(ctl.NodeIDs()) != 1 {
		t.Fatalf("controller: old keys %v, nodes %v", n.OldKeys, ctl.NodeIDs())
	}
	out = call(t.Context(), "status", "--json")
	var st statusReport
	if err := json.Unmarshal([]byte(out.stdout), &st); err != nil || st.KeyFingerprint != rotated.KeyFingerprint || st.NodeID != enrolled.NodeID {
		t.Fatalf("status after the rotation: %+v (%v)", st, err)
	}

	// The agent runs on with the new key, and the command waits for it.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan outcome, 1)
	go func() { done <- call(ctx, "run") }()
	waitFor(t, "heartbeats with the new key", func() bool { return len(ctl.Node(enrolled.NodeID).Heartbeats) >= 2 })
	out = call(t.Context(), "rotate-key")
	if out.code != exitFailure || !strings.Contains(out.stderr, "another agent process") {
		t.Errorf("rotate-key while running: code %d, stderr %q", out.code, out.stderr)
	}
	cancel()
	select {
	case out = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("run did not return after the context ended")
	}
	if out.code != exitOK || len(ctl.Node(enrolled.NodeID).OldKeys) != 1 {
		t.Errorf("run: code %d, log:\n%s", out.code, out.stderr)
	}

	out = call(t.Context(), "rotate-key")
	for _, want := range []string{enrolled.NodeID, rotated.KeyFingerprint, "no longer accepted"} {
		if out.code != exitOK || !strings.Contains(out.stdout, want) {
			t.Errorf("second rotate-key does not show %q: code %d\n%s%s", want, out.code, out.stdout, out.stderr)
		}
	}
}
