package installer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

var testConfig = Config{
	Brand:     "NetPulse",
	PublicURL: "https://netpulse.example",
	AgentURL:  "https://agent.netpulse.example",
	APIURL:    "https://netpulse.example",
}

func TestNewRejectsBadConfig(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"relative agent URL": func(c *Config) { c.AgentURL = "agent.example" },
		"newline in brand":   func(c *Config) { c.Brand = "Net\nPulse" },
		"empty brand":        func(c *Config) { c.Brand = "" },
		"ftp public URL":     func(c *Config) { c.PublicURL = "ftp://x.example" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig
			mutate(&cfg)
			if _, err := New(cfg, Deps{}); err == nil {
				t.Fatal("New accepted the configuration")
			}
		})
	}
}

// The agent refuses a configuration with both NETPULSE_ENROLLMENT_TOKEN and
// NETPULSE_ENROLLMENT_TOKEN_FILE. The script hands the token over as a file
// only. TestInstallInContainer checks the written file, but it runs only with
// NETPULSE_TEST_DOCKER=1.
func TestScriptWritesTokenAsFileOnly(t *testing.T) {
	for name, script := range map[string]func(*Handler) string{
		"install.sh":  func(h *Handler) string { return string(h.script) },
		"install.ps1": func(h *Handler) string { return string(h.ps) },
	} {
		h, err := New(testConfig, Deps{})
		if err != nil {
			t.Fatal(err)
		}
		text := script(h)
		// Lines that remove the variable from older configurations start
		// with grep; a line that writes it would print it.
		if strings.Contains(text, "printf 'NETPULSE_ENROLLMENT_TOKEN=") || strings.Contains(text, `"NETPULSE_ENROLLMENT_TOKEN=$`) {
			t.Errorf("%s writes NETPULSE_ENROLLMENT_TOKEN into the configuration", name)
		}
		if !strings.Contains(text, "NETPULSE_ENROLLMENT_TOKEN_FILE=") {
			t.Errorf("%s does not write NETPULSE_ENROLLMENT_TOKEN_FILE", name)
		}
	}
}

func TestScriptQuotesConfiguration(t *testing.T) {
	cfg := testConfig
	cfg.Brand = `Net'Pulse $(id)`
	h, err := New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	script := string(h.script)
	if !strings.Contains(script, `BRAND='Net'\''Pulse $(id)'`) {
		t.Fatalf("brand is not single-quoted:\n%s", firstLines(script, 40))
	}
	for _, want := range []string{
		"CONTROLLER='https://agent.netpulse.example'",
		"MANIFEST_URL='https://netpulse.example/install/manifest.json'",
		"curl -fsSL https://agent.netpulse.example/install.sh -o netpulse-install.sh",
		"ExecStart=/usr/local/bin/netpulse-agent run",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}
}

func TestScriptSyntax(t *testing.T) {
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on this machine")
	}
	path := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(path, h.script, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(sh, "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v\n%s", err, out)
	}
}

// The unit in the script must be the one the agent ships.
func TestUnitMatchesPackaging(t *testing.T) {
	shipped, err := os.ReadFile(filepath.Join("..", "..", "..", "agent", "packaging", "netpulse-agent.service"))
	if os.IsNotExist(err) {
		t.Skip("agent/packaging/netpulse-agent.service is not in this checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	if normalize(string(shipped)) != normalize(unit) {
		t.Fatal("internal/installer/netpulse-agent.service differs from agent/packaging/netpulse-agent.service: copy it over")
	}
}

func TestServeScript(t *testing.T) {
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/install.sh", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "#!/bin/sh\n") {
		t.Fatalf("status %d, body starts %q", rec.Code, firstLines(rec.Body.String(), 1))
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/x-shellscript") {
		t.Fatalf("content type %q", ct)
	}
}

func TestManifest(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	sum := strings.Repeat("ab", 32)
	insert := func(version, channel, status string, at time.Time, artifacts string) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO agent_releases (id, version, channel, status, released_at, manifest, manifest_signature)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, 'c2ln')`, uuid.Must(uuid.NewV7()), version, channel, status, at, artifacts)
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	insert("1.0.0", "stable", "available", now.Add(-48*time.Hour),
		`{"artifacts":[{"os":"linux","arch":"amd64","url":"https://dl.example/1.0.0/a","sha256":"`+sum+`","size":10}]}`)
	insert("1.1.0", "stable", "available", now.Add(-time.Hour), `{"artifacts":[
		{"os":"linux","arch":"amd64","url":"https://dl.example/1.1.0/netpulse-agent-linux-amd64","sha256":"`+sum+`","size":11},
		{"os":"linux","arch":"arm64","url":"http://dl.example/plain","sha256":"`+sum+`","size":11},
		{"os":"linux","arch":"arm","url":"https://dl.example/x;rm -rf","sha256":"`+sum+`","size":11},
		{"os":"linux","arch":"riscv64","url":"https://dl.example/r","sha256":"short","size":11}]}`)
	insert("1.2.0", "stable", "withdrawn", now.Add(-time.Minute), `{"artifacts":[]}`)
	insert("2.0.0-beta.1", "beta", "available", now.Add(-time.Minute), `{"artifacts":[]}`)
	insert("9.9.9", "stable", "available", now.Add(time.Hour), `{"artifacts":[]}`)

	h, err := New(testConfig, Deps{Pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	get := func(target string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Code, rec.Body.String()
	}

	code, body := get("/install/manifest.json")
	if code != http.StatusOK {
		t.Fatalf("json: %d %s", code, body)
	}
	var m Manifest
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.1.0" || m.Signature != "c2ln" {
		t.Fatalf("latest stable = %q (signature %q), want 1.1.0: withdrawn and future releases must be skipped", m.Version, m.Signature)
	}
	if len(m.Artifacts) != 1 || m.Artifacts[0].Arch != "amd64" {
		t.Fatalf("artifacts %+v: only the https one with a valid checksum may pass", m.Artifacts)
	}

	tests := []struct {
		target   string
		wantCode int
		want     string
	}{
		{"/install/manifest.json?format=text&os=linux&arch=amd64", 200,
			"version=1.1.0\nurl=https://dl.example/1.1.0/netpulse-agent-linux-amd64\nsha256=" + sum + "\nsize=11\n"},
		{"/install/manifest.json?format=text&os=linux&arch=arm64", 404, `"no_release"`},
		{"/install/manifest.json?format=text&os=linux&arch=arm", 404, `"no_release"`},
		{"/install/manifest.json?format=text&os=linux", 400, `"invalid"`},
		{"/install/manifest.json?format=text&os=linux&arch=amd64%0Aurl=x", 400, `"invalid"`},
		{"/install/manifest.json?channel=beta", 200, `"version":"2.0.0-beta.1"`},
		{"/install/manifest.json?channel=canary", 404, `"no_release"`},
		{"/install/manifest.json?channel=nightly", 400, `"invalid"`},
	}
	for _, tc := range tests {
		code, body := get(tc.target)
		if code != tc.wantCode || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %d %q, want %d containing %q", tc.target, code, body, tc.wantCode, tc.want)
		}
	}
}

func TestManifestWithoutDatabase(t *testing.T) {
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/install/manifest.json", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
}

func normalize(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
