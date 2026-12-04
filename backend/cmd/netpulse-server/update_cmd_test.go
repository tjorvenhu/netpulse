package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// TestUpdateCommands runs update-latest and update-check against a fake
// GitHub and checks the output the host updater parses.
func TestUpdateCommands(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(protocol.ReleaseManifest{Version: "1.4.0", Commit: "abc1234", OS: "linux", Arch: "amd64", SHA256: strings.Repeat("cd", 32), Size: 10})
	manifest, _ := json.Marshal(map[string]any{"version": "1.4.0", "manifest": map[string]any{"artifacts": []protocol.ReleaseArtifact{{
		OS: "linux", Arch: "amd64", URL: "https://github.com/o/r/releases/download/v1.4.0/netpulse-agent-linux-amd64", SHA256: strings.Repeat("cd", 32), Size: 10,
		Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw)), KeyID: protocol.KeyFingerprint(pub)}}}})
	rel := `{"tag_name":"v1.4.0","draft":false,"prerelease":false,"published_at":"2026-12-01T08:00:00Z","html_url":"https://github.com/o/r/releases/tag/v1.4.0","body":"Notes"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest", "/repos/o/r/releases/tags/v1.4.0":
			_, _ = w.Write([]byte(rel))
		case "/o/r/releases/download/v1.4.0/release-manifest.json":
			_, _ = w.Write(manifest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	keys := protocol.EncodePublicKey(pub)
	run := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := runUpdate(context.Background(), args[0], append(args[1:], "-api-url", srv.URL, "-download-url", srv.URL), &out, &errOut)
		return code, out.String(), errOut.String()
	}

	code, out, _ := run("update-check", "-repo", "o/r", "-keys", keys, "-version", "1.4.0", "-installed", "1.3.0")
	if code != 0 || out != "version=1.4.0\ntag=v1.4.0\ncommit=abc1234\n" {
		t.Fatalf("update-check: %d %q", code, out)
	}
	code, out, _ = run("update-latest", "-repo", "o/r", "-keys", keys)
	var got map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got["version"] != "1.4.0" || got["verified"] != true ||
		got["html_url"] != "https://github.com/o/r/releases/tag/v1.4.0" || strings.Count(out, "\n") != 1 {
		t.Fatalf("update-latest: %d %q", code, out)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"update-check", "-repo", "o/r", "-keys", keys, "-version", "1.2.0", "-installed", "1.3.0"}, "update: downgrade: "},
		{[]string{"update-check", "-repo", "o/r", "-keys", keys, "-version", "1.5.0", "-installed", "1.3.0"}, "update: not_published: "},
		{[]string{"update-check", "-repo", "o/r", "-keys", "", "-version", "1.4.0", "-installed", "1.3.0"}, "update: no_key: "},
		{[]string{"update-check", "-repo", "o/r", "-keys", "not a key", "-version", "1.4.0", "-installed", "1.3.0"}, "update: no_key: "},
		{[]string{"update-check", "-unknown"}, "update: invalid_request: "},
	} {
		code, out, errOut := run(tc.args...)
		if code != 1 || out != "" || !strings.HasPrefix(errOut, tc.want) || strings.Count(errOut, "\n") != 1 {
			t.Errorf("%v: %d %q %q", tc.args, code, out, errOut)
		}
	}
}
