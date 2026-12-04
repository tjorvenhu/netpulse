package installer

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestScriptTestVector checks that the Ed25519 vector the script uses to
// probe OpenSSL is RFC 8032 test 2 and verifies.
func TestScriptTestVector(t *testing.T) {
	h, err := New(testConfig, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	key := regexp.MustCompile(`key_pem '([A-Za-z0-9+/=]+)' >"\$TMP/rfc8032.pem"`).FindSubmatch(h.script)
	sig := regexp.MustCompile(`printf '%s' '([A-Za-z0-9+/=]+)' \| openssl base64 -d -A >"\$TMP/rfc8032.sig"`).FindSubmatch(h.script)
	if key == nil || sig == nil {
		t.Fatal("test vector not found in the script")
	}
	pub, _ := base64.StdEncoding.DecodeString(string(key[1]))
	s, _ := base64.StdEncoding.DecodeString(string(sig[1]))
	wantPub, _ := hex.DecodeString("3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c")
	wantSig, _ := hex.DecodeString("92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00")
	if string(pub) != string(wantPub) || string(s) != string(wantSig) {
		t.Errorf("vector differs from RFC 8032 test 2:\nkey %s\nsig %s", base64.StdEncoding.EncodeToString(wantPub), base64.StdEncoding.EncodeToString(wantSig))
	}
	if !ed25519.Verify(wantPub, []byte("r"), wantSig) {
		t.Error("RFC 8032 test 2 does not verify")
	}
}

func TestManifestListsOnlyVerifiedArtifacts(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	sum := strings.Repeat("ab", 32)
	art := func(arch string, key ed25519.PrivateKey) protocol.ReleaseArtifact {
		a := protocol.ReleaseArtifact{OS: "linux", Arch: arch, URL: "https://dl.example/1.3.0/" + arch, SHA256: sum, Size: 11}
		if key != nil {
			a.Manifest, _ = json.Marshal(protocol.ReleaseManifest{Version: "1.3.0", OS: "linux", Arch: arch, SHA256: sum, Size: 11})
			a.Signature = protocol.Sign(key, protocol.ReleaseSigningMessage(a.Manifest))
			a.KeyID = protocol.KeyFingerprint(pub)
		}
		return a
	}
	manifest, _ := json.Marshal(map[string]any{"artifacts": []protocol.ReleaseArtifact{art("amd64", priv), art("arm64", stranger), art("arm", nil)}})
	if _, err := pool.Exec(ctx, `INSERT INTO agent_releases (id, version, channel, released_at, manifest) VALUES ($1, '1.3.0', 'stable', now() - interval '1 hour', $2)`,
		uuid.Must(uuid.NewV7()), manifest); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig
	cfg.ReleaseKeys = []ed25519.PublicKey{pub}
	h, err := New(cfg, Deps{Pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h.script), "RELEASE_KEYS='"+protocol.EncodePublicKey(pub)+"'") {
		t.Fatal("the script does not name the release key")
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	get := func(target string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Code, rec.Body.String()
	}
	code, body := get("/install/manifest.json?format=text&os=linux&arch=amd64")
	good := art("amd64", priv)
	want := "version=1.3.0\nurl=https://dl.example/1.3.0/amd64\nsha256=" + sum + "\nsize=11\nmanifest=" + base64.StdEncoding.EncodeToString(good.Manifest) +
		"\nsignature=" + good.Signature + "\nkey_id=" + good.KeyID + "\n"
	if code != http.StatusOK || body != want {
		t.Fatalf("amd64: %d\n%s\nwant\n%s", code, body, want)
	}
	for _, arch := range []string{"arm64", "arm"} {
		if code, body := get("/install/manifest.json?format=text&os=linux&arch=" + arch); code != http.StatusNotFound {
			t.Errorf("%s: %d %s, an artifact without a valid signature must not be listed", arch, code, body)
		}
	}
}
