package config

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func validEnv() map[string]string {
	return map[string]string{
		"NETPULSE_PUBLIC_URL":     "https://netpulse.example",
		"NETPULSE_AGENT_URL":      "https://agents.netpulse.example",
		"NETPULSE_DATABASE_URL":   "postgres://u:p@db:5432/netpulse",
		"NETPULSE_CLICKHOUSE_URL": "clickhouse://u:p@ch:9000/netpulse",
		"NETPULSE_NATS_URL":       "nats://nats:4222",
		"NETPULSE_SECRET_KEY":     base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}
}

func getenv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(getenv(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || c.BrandName != "NetPulse" || c.PublicEnrollment || c.DemoMode {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	for _, r := range AllRoles {
		if !c.Has(r) {
			t.Errorf("role %s should be on by default", r)
		}
	}
	if c.APIURL.String() != "https://netpulse.example" {
		t.Errorf("API URL should default to the public URL, got %s", c.APIURL)
	}
	if c.AgentAudience() != "agents.netpulse.example" {
		t.Errorf("audience = %q", c.AgentAudience())
	}
	if c.Nodes.RenameDebounce != 6*time.Hour || c.Ingest.BatchSize != 5000 || c.Ingest.StreamMaxBytes != 2048<<20 {
		t.Errorf("unexpected tuning defaults: %+v %+v", c.Nodes, c.Ingest)
	}
}

func TestLoadReportsAllProblems(t *testing.T) {
	env := validEnv()
	delete(env, "NETPULSE_DATABASE_URL")
	env["NETPULSE_SECRET_KEY"] = "c2hvcnQ="
	env["NETPULSE_ROLES"] = "api,teleport"
	env["NETPULSE_TRUSTED_PROXIES"] = "10.0.0.0/8,nonsense"
	env["NETPULSE_PUBLIC_ENROLLMENT"] = "maybe"
	env["NETPULSE_LISTEN"] = "8080"
	env["NETPULSE_AGENT_URL"] = "ftp://agents.example"
	env["NETPULSE_INGEST_BATCH_SIZE"] = "0"
	env["NETPULSE_NODE_RENAME_DEBOUNCE"] = "six hours"
	env["NETPULSE_LOG_LEVEL"] = "loud"
	env["NETPULSE_RELEASE_KEY"] = "not-a-key"

	_, err := Load(getenv(env))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, name := range []string{
		"NETPULSE_DATABASE_URL", "NETPULSE_SECRET_KEY", "NETPULSE_ROLES", "NETPULSE_TRUSTED_PROXIES",
		"NETPULSE_PUBLIC_ENROLLMENT", "NETPULSE_LISTEN", "NETPULSE_AGENT_URL", "NETPULSE_INGEST_BATCH_SIZE",
		"NETPULSE_NODE_RENAME_DEBOUNCE", "NETPULSE_LOG_LEVEL", "NETPULSE_RELEASE_KEY",
	} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not mention %s:\n%v", name, err)
		}
	}
	if strings.Contains(err.Error(), "c2hvcnQ=") {
		t.Error("the error must not echo the secret key")
	}
}

func TestLoadMissingSecret(t *testing.T) {
	env := validEnv()
	delete(env, "NETPULSE_SECRET_KEY")
	_, err := Load(getenv(env))
	if err == nil || !strings.Contains(err.Error(), "openssl rand -base64 32") {
		t.Fatalf("expected a hint how to create the key, got %v", err)
	}
}

func TestSecretKeyPrevious(t *testing.T) {
	a := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	b := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	for _, tc := range []struct {
		value string
		keys  int
		ok    bool
	}{
		{"", 0, true},
		{a, 1, true},
		{a + ", " + b, 2, true},
		{a + ",c2hvcnQ=", 0, false},
	} {
		env := validEnv()
		env["NETPULSE_SECRET_KEY_PREVIOUS"] = tc.value
		c, err := Load(getenv(env))
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v", tc.value, err)
			continue
		}
		if err != nil && strings.Contains(err.Error(), a) {
			t.Errorf("%q: the error shows a key", tc.value)
		}
		if err == nil && len(c.SecretKeyPrevious) != tc.keys {
			t.Errorf("%q: %d keys, want %d", tc.value, len(c.SecretKeyPrevious), tc.keys)
		}
	}
}

func TestReleaseKeys(t *testing.T) {
	a := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	b := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	for _, tc := range []struct {
		value string
		keys  int
		ok    bool
	}{
		{"", 0, true},
		{a, 1, true},
		{a + ", " + b + "," + a, 2, true},
		{a + ",AAAA", 0, false},
	} {
		env := validEnv()
		env["NETPULSE_RELEASE_KEY"] = tc.value
		c, err := Load(getenv(env))
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v", tc.value, err)
			continue
		}
		if err == nil && len(c.ReleaseKeys) != tc.keys {
			t.Errorf("%q: %d keys, want %d", tc.value, len(c.ReleaseKeys), tc.keys)
		}
	}
}

func TestParseRoles(t *testing.T) {
	tests := []struct {
		in      string
		want    []Role
		wantErr bool
	}{
		{"", AllRoles, false},
		{"all", AllRoles, false},
		{"api", []Role{RoleAPI}, false},
		{" API , ingest ,", []Role{RoleAPI, RoleIngest}, false},
		{"throughput", []Role{RoleThroughput}, false},
		{"all,throughput", append(append([]Role{}, AllRoles...), RoleThroughput), false},
		{"ALL", AllRoles, false},
		{"api,unknown", nil, true},
		{",", nil, true},
	}
	for _, tc := range tests {
		got, err := ParseRoles(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseRoles(%q) error = %v", tc.in, err)
			continue
		}
		if err != nil {
			continue
		}
		if got[RoleThroughput] && !slices.Contains(tc.want, RoleThroughput) {
			t.Errorf("ParseRoles(%q) switched throughput on without naming it", tc.in)
		}
		if len(got) != len(tc.want) {
			t.Errorf("ParseRoles(%q) = %v", tc.in, got)
		}
		for _, r := range tc.want {
			if !got[r] {
				t.Errorf("ParseRoles(%q) misses %s", tc.in, r)
			}
		}
	}
}

func TestThroughputTokenKey(t *testing.T) {
	env := validEnv()
	derived, err := Load(getenv(env))
	if err != nil {
		t.Fatal(err)
	}
	if len(derived.Throughput.TokenKey) != 32 || bytes.Equal(derived.Throughput.TokenKey, derived.SecretKey) {
		t.Fatalf("derived token key = %x", derived.Throughput.TokenKey)
	}
	if derived.Throughput.MaxStreams != 16 || derived.Throughput.NodeMBDay != 1024 {
		t.Errorf("throughput defaults = %+v", derived.Throughput)
	}
	own := bytes.Repeat([]byte{7}, 32)
	env["NETPULSE_THROUGHPUT_TOKEN_KEY"] = base64.StdEncoding.EncodeToString(own)
	c, err := Load(getenv(env))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.Throughput.TokenKey, own) {
		t.Errorf("token key = %x, want the configured one", c.Throughput.TokenKey)
	}
	env["NETPULSE_THROUGHPUT_TOKEN_KEY"] = "short"
	if _, err := Load(getenv(env)); err == nil || !strings.Contains(err.Error(), "NETPULSE_THROUGHPUT_TOKEN_KEY") {
		t.Errorf("a bad token key was accepted: %v", err)
	}
}

func TestAudience(t *testing.T) {
	tests := map[string]string{
		"https://Agents.Example.org":       "agents.example.org",
		"https://agents.example.org:443":   "agents.example.org",
		"https://agents.example.org:8443/": "agents.example.org:8443",
		"http://agents.example.org:80":     "agents.example.org",
		"http://localhost:8080":            "localhost:8080",
		"https://[2001:db8::1]:9443":       "[2001:db8::1]:9443",
		"https://[2001:db8::1]":            "[2001:db8::1]",
	}
	for in, want := range tests {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := Audience(u); got != want {
			t.Errorf("Audience(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestBuiltInNodeSettings(t *testing.T) {
	c, err := Load(getenv(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.AgentInternalListen != "" || c.AgentInternalPublicIP.IsValid() || c.LocalNodeToken != "" {
		t.Errorf("built-in node settings must be off by default: %q %v %q", c.AgentInternalListen, c.AgentInternalPublicIP, c.LocalNodeToken)
	}

	env := validEnv()
	env["NETPULSE_AGENT_INTERNAL_LISTEN"] = ":8081"
	env["NETPULSE_AGENT_INTERNAL_PUBLIC_IP"] = " 1.2.3.4 "
	env["NETPULSE_LOCAL_NODE_TOKEN"] = strings.Repeat("f", 64)
	c, err = Load(getenv(env))
	if err != nil {
		t.Fatal(err)
	}
	if c.AgentInternalListen != ":8081" || c.AgentInternalPublicIP.String() != "1.2.3.4" || len(c.LocalNodeToken) != 64 {
		t.Errorf("parsed: %q %v %d", c.AgentInternalListen, c.AgentInternalPublicIP, len(c.LocalNodeToken))
	}

	for name, bad := range map[string]map[string]string{
		"listen without port": {"NETPULSE_AGENT_INTERNAL_LISTEN": "8081"},
		"same port":           {"NETPULSE_AGENT_INTERNAL_LISTEN": "127.0.0.1:8080"},
		"private address":     {"NETPULSE_AGENT_INTERNAL_PUBLIC_IP": "172.18.0.1"},
		"short token":         {"NETPULSE_LOCAL_NODE_TOKEN": "too-short"},
	} {
		env := validEnv()
		for k, v := range bad {
			env[k] = v
		}
		if _, err := Load(getenv(env)); err == nil {
			t.Errorf("%s: accepted %v", name, bad)
		}
	}
}
