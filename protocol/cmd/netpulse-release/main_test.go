package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestSignAndVerify(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.key")
	var out, errOut bytes.Buffer
	if code := run([]string{"keygen", "-out", keyFile}, os.Getenv, &out, &errOut); code != 0 {
		t.Fatalf("keygen: %d %s", code, errOut.String())
	}
	if code := run([]string{"keygen", "-out", keyFile}, os.Getenv, &out, &errOut); code == 0 {
		t.Fatal("keygen overwrote an existing key file")
	}
	seed, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(keyFile); st != nil && st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("key file mode %v", st.Mode().Perm())
	}
	env := func(k string) string {
		if k == EnvSigningKey {
			return strings.TrimSpace(string(seed))
		}
		return ""
	}
	out.Reset()
	if code := run([]string{"pubkey"}, env, &out, &errOut); code != 0 {
		t.Fatalf("pubkey: %s", errOut.String())
	}
	pub := strings.TrimSpace(out.String())
	if _, err := protocol.DecodePublicKey(pub); err != nil {
		t.Fatalf("pubkey printed %q", pub)
	}

	bins := filepath.Join(dir, "dist")
	if err := os.MkdirAll(bins, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"netpulse-agent-linux-arm64", "netpulse-agent-linux-amd64"} {
		if err := os.WriteFile(filepath.Join(bins, name), []byte("binary of "+name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	relFile := filepath.Join(dir, "release.json")
	args := []string{"sign", "-version", "v1.4.0", "-commit", "abc1234", "-url-base", "https://github.com/o/r/releases/download/v1.4.0/", "-out", relFile,
		filepath.Join(bins, "netpulse-agent-linux-arm64"), filepath.Join(bins, "netpulse-agent-linux-amd64")}
	if code := run(args, env, &out, &errOut); code != 0 {
		t.Fatalf("sign: %s", errOut.String())
	}
	data, err := os.ReadFile(relFile)
	if err != nil {
		t.Fatal(err)
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		t.Fatal(err)
	}
	if rel.Version != "1.4.0" || len(rel.Manifest.Artifacts) != 2 || rel.Manifest.Artifacts[0].Arch != "amd64" ||
		rel.Manifest.Artifacts[0].URL != "https://github.com/o/r/releases/download/v1.4.0/netpulse-agent-linux-amd64" {
		t.Fatalf("release = %s", data)
	}

	out.Reset()
	if code := run([]string{"verify", "-keys", pub, "-dir", bins, relFile}, os.Getenv, &out, &errOut); code != 0 {
		t.Fatalf("verify: %s", errOut.String())
	}
	if strings.Count(out.String(), "ok 1.4.0") != 2 {
		t.Fatalf("verify printed %q", out.String())
	}

	other, _, _ := ed25519.GenerateKey(nil)
	errOut.Reset()
	if code := run([]string{"verify", "-keys", protocol.EncodePublicKey(other), relFile}, os.Getenv, &out, &errOut); code == 0 {
		t.Fatal("verify accepted a release signed with another key")
	}
	if err := os.WriteFile(filepath.Join(bins, "netpulse-agent-linux-amd64"), []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"verify", "-keys", pub, "-dir", bins, relFile}, os.Getenv, &out, &errOut); code == 0 {
		t.Fatal("verify accepted a binary that was changed after signing")
	}
}

func TestSignRefuses(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "netpulse-agent-linux-amd64")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	seed := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	env := func(k string) string {
		if k == EnvSigningKey {
			return seed
		}
		return ""
	}
	tests := []struct {
		name string
		args []string
		env  func(string) string
	}{
		{"no key", []string{"sign", "-version", "1.0.0", "-url-base", "https://x.example", bin}, func(string) string { return "" }},
		{"short key", []string{"sign", "-version", "1.0.0", "-url-base", "https://x.example", bin}, func(string) string { return "AAAA" }},
		{"no semantic version", []string{"sign", "-version", "1.0", "-url-base", "https://x.example", bin}, env},
		{"http base", []string{"sign", "-version", "1.0.0", "-url-base", "http://x.example", bin}, env},
		{"badly named binary", []string{"sign", "-version", "1.0.0", "-url-base", "https://x.example", filepath.Join(dir, "agent")}, env},
		{"no binary", []string{"sign", "-version", "1.0.0", "-url-base", "https://x.example"}, env},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(tt.args, tt.env, &out, &errOut); code == 0 {
				t.Fatalf("accepted: %s", out.String())
			}
		})
	}
}
