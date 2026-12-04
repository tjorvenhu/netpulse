package installer

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of what the install script receives. The script runs as root
// and reads the manifest line by line with sed, so nothing a stored release
// carries may add or change a line. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

// scriptField is the install script's field(): the value of the first line
// that starts with "name=".
func scriptField(text, name string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(line, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func FuzzManifest(f *testing.F) {
	sum := strings.Repeat("0f", 32)
	good, _ := json.Marshal(map[string]any{"artifacts": []protocol.ReleaseArtifact{{
		OS: "linux", Arch: "amd64", URL: "https://releases.example.org/v1.5.0/netpulse-agent-linux-amd64", SHA256: sum, Size: 12_000_000,
		Manifest: []byte(`{"version":"1.5.0"}`), Signature: "c2lnbmF0dXJl", KeyID: "0f0f",
	}}})
	f.Add(good, "1.5.0")
	for _, u := range []string{"http://releases.example.org/x", "https://releases.example.org/x\nurl=https://evil.example/x", "https://releases.example.org/x'; rm -rf /",
		"https://user@releases.example.org/x", "https://releases.example.org/x#frag", "https:///nohost", "https://releases.example.org/$(id)", "https://releases.example.org/\u2028x"} {
		raw, _ := json.Marshal(map[string]any{"artifacts": []protocol.ReleaseArtifact{{OS: "linux", Arch: "amd64", URL: u, SHA256: sum, Size: 1}}})
		f.Add(raw, "1.5.0")
	}
	f.Add([]byte(`{"artifacts":[{"os":"linux\n","arch":"amd64","url":"https://a.example/x","sha256":"`+sum+`","size":1,"signature":"a\nb"}]}`), "1.5.0")
	f.Add([]byte(`{"artifacts":null}`), "1.5.0\nurl=https://evil.example/")
	f.Add([]byte(`[]`), "")

	f.Fuzz(func(t *testing.T, raw []byte, version string) {
		// As in latest(): the stored manifest is decoded and every artifact
		// that is not well formed is left out.
		var stored struct {
			Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
		}
		if json.Unmarshal(raw, &stored) != nil || !versionPattern.MatchString(version) {
			return
		}
		for _, a := range stored.Artifacts {
			if !validArtifact(a) {
				continue
			}
			u, err := url.Parse(a.URL)
			if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
				t.Fatalf("URL %q admitted", a.URL)
			}
			if strings.ContainsAny(a.URL, " \t\r\n'\"`$\\;|<>(){}") || strings.ContainsAny(a.OS+a.Arch+a.SHA256+a.Signature+a.KeyID, "\r\n \t") {
				t.Fatalf("artifact with a line break or shell character admitted: %+v", a)
			}
			// The text form, exactly as serveManifest writes it.
			var b strings.Builder
			fmt.Fprintf(&b, "version=%s\nurl=%s\nsha256=%s\nsize=%d\n", version, a.URL, a.SHA256, a.Size)
			lines := 4
			if len(a.Manifest) > 0 && a.Signature != "" {
				fmt.Fprintf(&b, "manifest=%s\nsignature=%s\n", base64.StdEncoding.EncodeToString(a.Manifest), a.Signature)
				lines += 2
				if a.KeyID != "" {
					fmt.Fprintf(&b, "key_id=%s\n", a.KeyID)
					lines++
				}
			}
			text := b.String()
			if strings.Count(text, "\n") != lines {
				t.Fatalf("the text form has %d lines, want %d:\n%s", strings.Count(text, "\n"), lines, text)
			}
			for name, want := range map[string]string{"version": version, "url": a.URL, "sha256": a.SHA256} {
				if got, _ := scriptField(text, name); got != want {
					t.Fatalf("the script reads %s=%q, the release has %q", name, got, want)
				}
			}
			if !strings.HasPrefix(a.URL, "https://") {
				t.Fatalf("the script would refuse %q, the server should not offer it", a.URL)
			}
		}
	})
}

// unquotePOSIX reads one POSIX shell word made only of single-quoted parts
// and \' and reports whether s is exactly that word.
func unquotePOSIX(s string) (string, bool) {
	var out strings.Builder
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, `\'`):
			out.WriteByte('\'')
			s = s[2:]
		case s[0] == '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return "", false
			}
			out.WriteString(s[1 : 1+end])
			s = s[end+2:]
		default:
			return "", false
		}
	}
	return out.String(), true
}

func FuzzShellQuote(f *testing.F) {
	for _, s := range []string{"", "plain", "it's", "'", "''", `a\'b`, "$(id)", "`id`", "a b\nc", "\x00", "ä"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		q := shellQuote(s)
		got, ok := unquotePOSIX(q)
		if !ok || got != s {
			t.Fatalf("shellQuote(%q) = %s, reads back as %q (%v)", s, q, got, ok)
		}
		if !strings.HasPrefix(q, "'") || !strings.HasSuffix(q, "'") {
			t.Fatalf("shellQuote(%q) = %s is not quoted at both ends", s, q)
		}
	})
}
