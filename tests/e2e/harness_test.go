package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stack is one compose project of the end-to-end environment.
type stack struct {
	t       *testing.T
	project string
	file    string
	env     []string // the same for every compose call, so nothing is recreated
	start   time.Time
	logf    func(format string, args ...any)
}

func newStack(t *testing.T) *stack {
	t.Helper()
	file, err := filepath.Abs("compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	pw := make([]byte, 12)
	_, _ = rand.Read(pw)
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	s := &stack{
		t: t, file: file, start: time.Now(),
		project: "np-e2e-" + hex.EncodeToString(suffix),
		env: append(os.Environ(),
			"E2E_SECRET_KEY="+base64.StdEncoding.EncodeToString(key),
			"E2E_DB_PASSWORD="+hex.EncodeToString(pw),
			"COMPOSE_PROGRESS=quiet",
		),
	}
	s.logf = func(format string, args ...any) {
		t.Logf("[%6.1fs] %s", time.Since(s.start).Seconds(), fmt.Sprintf(format, args...))
	}
	// The certificates of the webhook receiver (tls_test.go). The server
	// mounts the CA in both tests; only TestScenarios starts the receiver.
	tlsDir, err := filepath.Abs(filepath.Join("artifacts", s.project, "tls"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTLS(tlsDir); err != nil {
		t.Fatalf("tls: %v", err)
	}
	s.setEnv("E2E_TLS_DIR", tlsDir)
	return s
}

// setEnv adds or replaces a variable for all later compose calls.
func (s *stack) setEnv(key, value string) {
	prefix := key + "="
	for i, kv := range s.env {
		if strings.HasPrefix(kv, prefix) {
			s.env[i] = prefix + value
			return
		}
	}
	s.env = append(s.env, prefix+value)
}

// compose runs docker compose with the project and file of the stack.
func (s *stack) compose(ctx context.Context, args ...string) (string, error) {
	full := append([]string{"compose", "-p", s.project, "-f", s.file}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Env = s.env
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("docker %s: %w\n%s", strings.Join(args, " "), err, tail(out.String(), 40))
	}
	return out.String(), nil
}

func (s *stack) mustCompose(ctx context.Context, args ...string) string {
	s.t.Helper()
	out, err := s.compose(ctx, args...)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

// psql runs one statement in the server's PostgreSQL database and returns
// the rows, fields separated by "|".
func (s *stack) psql(ctx context.Context, sql string) ([][]string, error) {
	out, err := s.compose(ctx, "exec", "-T", "postgres", "psql", "-U", "netpulse", "-d", "netpulse",
		"-v", "ON_ERROR_STOP=1", "-At", "-F", "|", "-c", sql)
	if err != nil {
		return nil, err
	}
	return splitRows(out, "|"), nil
}

// clickhouse runs one query in the server's ClickHouse database and returns
// the rows, fields separated by tabs.
func (s *stack) clickhouse(ctx context.Context, query string) ([][]string, error) {
	out, err := s.compose(ctx, "exec", "-T", "clickhouse", "clickhouse-client", "--user", "netpulse",
		"--password", s.dbPassword(), "--database", "netpulse", "--format", "TabSeparated", "--query", query)
	if err != nil {
		return nil, err
	}
	return splitRows(out, "\t"), nil
}

func (s *stack) dbPassword() string {
	for _, kv := range s.env {
		if v, ok := strings.CutPrefix(kv, "E2E_DB_PASSWORD="); ok {
			return v
		}
	}
	return ""
}

func splitRows(out, sep string) [][]string {
	var rows [][]string
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		rows = append(rows, strings.Split(line, sep))
	}
	return rows
}

// serverLogLines returns the JSON log lines of the server.
func (s *stack) serverLogLines(ctx context.Context) ([]map[string]any, error) {
	out, err := s.compose(ctx, "logs", "--no-color", "--no-log-prefix", "server")
	if err != nil {
		return nil, err
	}
	var lines []map[string]any
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			lines = append(lines, m)
		}
	}
	return lines, nil
}

// dumpLogs writes the logs of every container to tests/e2e/artifacts.
func (s *stack) dumpLogs() string {
	dir := filepath.Join("artifacts", s.project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Logf("artifacts: %v", err)
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, svc := range []string{"server", "agent-a", "agent-b", "agent-c", "agent-d", "agent-e", "target", "control", "postgres", "clickhouse", "nats",
		"agent-f", "agent-claim", "mitm", "hooks"} {
		out, _ := s.compose(ctx, "logs", "--no-color", "--timestamps", svc)
		_ = os.WriteFile(filepath.Join(dir, svc+".log"), []byte(out), 0o644)
	}
	abs, _ := filepath.Abs(dir)
	return abs
}

// eventually calls check until it returns nil or the timeout passes. The
// last error is the failure message.
func eventually(ctx context.Context, timeout, every time.Duration, check func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := check()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not reached within %s: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
