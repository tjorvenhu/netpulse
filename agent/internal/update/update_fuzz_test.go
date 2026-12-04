package update

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// FuzzCheck feeds release announcements, as the controller sends them in a
// heartbeat answer, through Updater.Check. The release key signs whatever
// manifest the input carries, so the checks after the signature are reached.
// go test runs the seeds only; .github/workflows/fuzz.yml runs the fuzzer on
// a schedule.
func FuzzCheck(f *testing.F) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, ed25519.SeedSize))
	sum := strings.Repeat("ab", 32)
	manifest, _ := json.Marshal(protocol.ReleaseManifest{Version: "1.5.0", OS: "linux", Arch: "amd64", SHA256: sum, Size: 12_000_000})
	f.Add("1.5.0", 1, "linux", "amd64", "https://releases.example.org/netpulse-agent-1.5.0-linux-amd64", sum, int64(12_000_000), manifest, true)
	f.Add("1.5.0", 1, "linux", "amd64", "http://releases.example.org/x", sum, int64(12_000_000), manifest, true)
	f.Add("1.5.0", 1, "linux", "amd64", "https://user:pw@releases.example.org/x", sum, int64(12_000_000), manifest, true)
	f.Add("1.5.0", 1, "linux", "amd64", "https://evil.example/x", sum, int64(12_000_000), manifest, true)
	f.Add("1.5.0", 1, "linux", "amd64", "https://RELEASES.example.org./x", sum, int64(12_000_000), manifest, true)
	f.Add("1.5.0", 1, "linux", "amd64", "https://releases.example.org/x", sum, int64(12_000_000), manifest, false)
	f.Add("1.3.9", 1, "linux", "amd64", "https://releases.example.org/x", sum, int64(1), manifest, true)
	f.Add("1.4.0", 9, "linux", "arm64", "https://releases.example.org/x", sum, int64(1), manifest, true)
	f.Add("v2", 1, "linux", "amd64", "https://releases.example.org/x", sum, int64(1), manifest, true)

	f.Fuzz(func(t *testing.T, version string, minProto int, osName, arch, rawURL, sha string, size int64, man []byte, signIt bool) {
		art := protocol.ReleaseArtifact{OS: osName, Arch: arch, URL: rawURL, SHA256: sha, Size: size, Manifest: man}
		if signIt {
			art.Signature = protocol.Sign(priv, protocol.ReleaseSigningMessage(man))
		}
		u := New(Options{Version: "1.4.0", Keys: []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)},
			Hosts: []string{"releases.example.org"}, GOOS: "linux", GOARCH: "amd64", MaxBytes: 64 << 20})
		c, err := u.Check(protocol.ReleaseInfo{Version: version, MinProtocol: minProto, Artifacts: []protocol.ReleaseArtifact{art}})
		if err != nil {
			return
		}
		switch {
		case !signIt:
			t.Fatal("unsigned release accepted")
		case c.Downgrade:
			t.Fatal("downgrade accepted without AllowDowngrade")
		case minProto > protocol.Version:
			t.Fatalf("release for protocol %d accepted", minProto)
		case c.Artifact.OS != "linux" || c.Artifact.Arch != "amd64":
			t.Fatalf("artifact for %s/%s accepted", c.Artifact.OS, c.Artifact.Arch)
		case c.Artifact.Size < 1 || c.Artifact.Size > 64<<20:
			t.Fatalf("size %d accepted", c.Artifact.Size)
		case c.Manifest.Version != version || c.Manifest.SHA256 != strings.ToLower(sha) || c.Manifest.Size != size:
			t.Fatalf("manifest %+v does not describe the artifact", c.Manifest)
		}
		if cmp, err := protocol.CompareVersions(version, "1.4.0"); err != nil || cmp <= 0 {
			t.Fatalf("version %q is not newer than 1.4.0", version)
		}
		v, perr := url.Parse(rawURL)
		if perr != nil || v.Scheme != "https" || v.User != nil || !u.HostAllowed(v.Hostname()) {
			t.Fatalf("URL %q accepted", rawURL)
		}
	})
}
