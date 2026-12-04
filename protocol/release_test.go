package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.10.0", "1.9.9", 1},
		{"2.0.0", "10.0.0", -1},
		{"1.0.0-alpha", "1.0.0", -1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-alpha.beta", "1.0.0-beta", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"1.2.3-rc.1+abc", "1.2.3", -1},
	}
	for _, tt := range tests {
		got, err := CompareVersions(tt.a, tt.b)
		if err != nil || got != tt.want {
			t.Errorf("CompareVersions(%q, %q) = %d, %v; want %d", tt.a, tt.b, got, err, tt.want)
		}
		if back, _ := CompareVersions(tt.b, tt.a); back != -tt.want {
			t.Errorf("CompareVersions(%q, %q) = %d, not the opposite", tt.b, tt.a, back)
		}
	}
	for _, bad := range []string{"dev", "", "v1.0.0", "1.0", "01.0.0", "1.0.0-", "1.0.0-01", " 1.0.0"} {
		if _, err := CompareVersions(bad, "1.0.0"); err == nil {
			t.Errorf("CompareVersions(%q) accepted a version that is not semantic", bad)
		}
	}
}

func TestVerifyReleaseArtifact(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	sum := strings.Repeat("ab", 32)
	good := ReleaseManifest{Version: "1.4.0", Commit: "abc1234", OS: "linux", Arch: "amd64", SHA256: sum, Size: 4 << 20}
	signed := func(m ReleaseManifest, key ed25519.PrivateKey) ReleaseArtifact {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return ReleaseArtifact{
			OS: "linux", Arch: "amd64", URL: "https://releases.example.org/netpulse-agent-linux-amd64", SHA256: sum, Size: 4 << 20,
			Manifest: raw, Signature: Sign(key, ReleaseSigningMessage(raw)), KeyID: KeyFingerprint(key.Public().(ed25519.PublicKey)),
		}
	}
	keys := []ed25519.PublicKey{otherPub, pub}

	tests := []struct {
		name    string
		version string
		art     func() ReleaseArtifact
		keys    []ed25519.PublicKey
		want    error
	}{
		{"valid", "1.4.0", func() ReleaseArtifact { return signed(good, priv) }, keys, nil},
		{"second key of the list", "1.4.0", func() ReleaseArtifact { return signed(good, otherPriv) }, keys, nil},
		{"no keys", "1.4.0", func() ReleaseArtifact { return signed(good, priv) }, nil, ErrReleaseSignature},
		{"foreign key", "1.4.0", func() ReleaseArtifact { return signed(good, priv) }, []ed25519.PublicKey{otherPub}, ErrReleaseSignature},
		{"unsigned", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.Signature = ""
			return a
		}, keys, ErrReleaseUnsigned},
		{"manifest changed after signing", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.Manifest = []byte(strings.Replace(string(a.Manifest), "amd64", "arm64", 1))
			return a
		}, keys, ErrReleaseSignature},
		{"signature of a plan", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.Signature = Sign(priv, PlanSigningMessage(a.Manifest))
			return a
		}, keys, ErrReleaseSignature},
		{"other version", "1.5.0", func() ReleaseArtifact { return signed(good, priv) }, keys, ErrReleaseManifest},
		{"artifact for another platform", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.Arch = "arm64"
			return a
		}, keys, ErrReleaseManifest},
		{"wrong checksum in the entry", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.SHA256 = strings.Repeat("cd", 32)
			return a
		}, keys, ErrReleaseManifest},
		{"wrong size in the entry", "1.4.0", func() ReleaseArtifact {
			a := signed(good, priv)
			a.Size++
			return a
		}, keys, ErrReleaseManifest},
		{"signed size above the limit", "1.4.0", func() ReleaseArtifact {
			m := good
			m.Size = MaxReleaseBytes + 1
			a := signed(m, priv)
			a.Size = m.Size
			return a
		}, keys, ErrReleaseManifest},
		{"unknown field in the manifest", "1.4.0", func() ReleaseArtifact {
			raw := []byte(`{"version":"1.4.0","os":"linux","arch":"amd64","sha256":"` + sum + `","size":4194304,"url":"https://x"}`)
			return ReleaseArtifact{OS: "linux", Arch: "amd64", SHA256: sum, Size: 4 << 20, Manifest: raw, Signature: Sign(priv, ReleaseSigningMessage(raw))}
		}, keys, ErrReleaseManifest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := VerifyReleaseArtifact(tt.version, tt.art(), tt.keys)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if tt.want == nil && (m.SHA256 != sum || m.Version != "1.4.0") {
				t.Fatalf("manifest = %+v", m)
			}
		})
	}
}

func TestParseReleaseKeys(t *testing.T) {
	a, _, _ := ed25519.GenerateKey(rand.Reader)
	b, _, _ := ed25519.GenerateKey(rand.Reader)
	keys, err := ParseReleaseKeys(EncodePublicKey(a) + ", " + EncodePublicKey(b) + " " + EncodePublicKey(a))
	if err != nil || len(keys) != 2 || !keys[0].Equal(a) || !keys[1].Equal(b) {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	if keys, err := ParseReleaseKeys(" "); err != nil || len(keys) != 0 {
		t.Fatalf("empty list = %v, %v", keys, err)
	}
	if _, err := ParseReleaseKeys("not-a-key"); err == nil {
		t.Fatal("a broken key was accepted")
	}
}
