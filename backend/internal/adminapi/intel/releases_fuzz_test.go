package intel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

// FuzzCleanManifest feeds the artifact list of POST and PATCH /releases
// through cleanManifest. The release key signs whatever manifest the input
// carries, so the checks after the signature are reached. What is stored is
// what the agent's update check and the install script read. go test runs
// the seeds only; .github/workflows/fuzz.yml runs the fuzzer on a schedule.
func FuzzCleanManifest(f *testing.F) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	sum := strings.Repeat("ab", 32)
	man, _ := json.Marshal(protocol.ReleaseManifest{Version: "1.5.0", OS: "linux", Arch: "amd64", SHA256: sum, Size: 12_000_000})
	add := func(version, os, arch, u, sha string, size int64, m []byte, keyID string, sign bool) {
		f.Add(version, os, arch, u, sha, size, m, keyID, sign)
	}
	add("1.5.0", "linux", "amd64", "https://releases.example.org/v1.5.0/netpulse-agent-linux-amd64", sum, 12_000_000, man, "0f0f", true)
	add("1.5.0", "linux", "amd64", "https://releases.example.org/x", " "+strings.ToUpper(sum)+" ", 12_000_000, man, " 0F0F ", true)
	add("1.5.0", "linux", "amd64", "https://releases.example.org/x", sum, 12_000_000, man, "", false)
	add("1.5.0", "linux", "amd64", "http://releases.example.org/x", sum, 12_000_000, man, "", true)
	add("1.5.0", "linux", "amd64", "https://user@releases.example.org/x", sum, 12_000_000, man, "", true)
	add("1.5.0", "linux", "amd64", "https://releases.example.org/x\n", sum, 12_000_000, man, "", true)
	add("1.5.0", "linux", "arm64", "https://releases.example.org/x", sum, 12_000_000, man, "", true)
	add("1.5.1", "linux", "amd64", "https://releases.example.org/x", sum, 12_000_000, man, "", true)
	add("1.5.0", "Linux", "amd64", "https://releases.example.org/x", sum, 12_000_000, man, "", true)
	add("1.5.0", "linux", "amd64", "https://releases.example.org/x", sum, 0, man, "", true)
	add("v1.5", "linux", "amd64", "https://releases.example.org/x", sum, 12_000_000, man, "", true)

	pub := priv.Public().(ed25519.PublicKey)
	f.Fuzz(func(t *testing.T, version, osName, arch, rawURL, sha string, size int64, manifest []byte, keyID string, sign bool) {
		art := protocol.ReleaseArtifact{OS: osName, Arch: arch, URL: rawURL, SHA256: sha, Size: size, Manifest: manifest, KeyID: keyID}
		if sign {
			art.Signature = protocol.Sign(priv, protocol.ReleaseSigningMessage(manifest))
		}
		for _, keys := range [][]ed25519.PublicKey{nil, {pub}} {
			a := &API{d: core.Deps{Options: core.Options{ReleaseKeys: keys}}}
			var fields []contract.ProblemField
			stored := a.cleanManifest(version, &ReleaseManifest{Artifacts: []protocol.ReleaseArtifact{art, art}}, &fields)
			// The same platform twice is always refused.
			if len(fields) == 0 {
				t.Fatalf("two artifacts for %s/%s accepted", osName, arch)
			}
			fields = nil
			stored = a.cleanManifest(version, &ReleaseManifest{Artifacts: []protocol.ReleaseArtifact{art}}, &fields)
			if len(fields) > 0 {
				continue
			}
			var m ReleaseManifest
			if err := json.Unmarshal(stored, &m); err != nil || len(m.Artifacts) != 1 {
				t.Fatalf("stored manifest %s does not read back (%v)", stored, err)
			}
			got := m.Artifacts[0]
			u, err := url.Parse(got.URL)
			switch {
			case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(got.URL, "\r\n\t"):
				t.Fatalf("URL %q stored", got.URL)
			case !sha256re.MatchString(got.SHA256) || !platform.MatchString(got.OS) || !platform.MatchString(got.Arch):
				t.Fatalf("artifact %+v stored", got)
			case got.Size < 1 || got.Size > protocol.MaxReleaseBytes:
				t.Fatalf("size %d stored", got.Size)
			case len(got.Manifest) == 0 || !sign:
				t.Fatal("unsigned artifact stored")
			case strings.Trim(got.KeyID, "0123456789abcdef") != "":
				t.Fatalf("key ID %q stored", got.KeyID)
			}
			// A stored artifact of a valid version describes itself, and with
			// a key configured it verifies: the agent will accept it.
			if semver.MatchString(version) {
				if _, err := protocol.CheckReleaseManifest(version, got); err != nil {
					t.Fatalf("stored artifact does not match its manifest: %v", err)
				}
				if len(keys) > 0 {
					if _, err := protocol.VerifyReleaseArtifact(version, got, keys); err != nil {
						t.Fatalf("stored artifact does not verify: %v", err)
					}
				}
			}
		}
	})
}
