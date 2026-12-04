package releases

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestBucketIsStableAndSpread(t *testing.T) {
	rollout := uuid.Must(uuid.NewV7())
	other := uuid.Must(uuid.NewV7())
	const n = 4000
	in10, in50, differ := 0, 0, 0
	for i := 0; i < n; i++ {
		node := uuid.Must(uuid.NewRandom())
		b := Bucket(rollout, node)
		if b < 0 || b >= Buckets || b != Bucket(rollout, node) {
			t.Fatalf("bucket %d out of range or not stable", b)
		}
		if b != Bucket(other, node) {
			differ++
		}
		// Raising the share only adds nodes.
		if InShare(rollout, node, 10) {
			in10++
			if !InShare(rollout, node, 50) {
				t.Fatal("a node within 10 % is outside 50 %")
			}
		}
		if InShare(rollout, node, 50) {
			in50++
		}
		if InShare(rollout, node, 0) || !InShare(rollout, node, 100) {
			t.Fatal("0 % must reach nobody and 100 % everybody")
		}
	}
	// Binomial bounds far outside chance (more than 6 standard deviations).
	if in10 < 290 || in10 > 510 || in50 < 1800 || in50 > 2200 {
		t.Errorf("shares off: 10 %% -> %d, 50 %% -> %d of %d", in10, in50, n)
	}
	if differ < n*9/10 {
		t.Errorf("the bucket hardly depends on the rollout: %d of %d differ", differ, n)
	}
}

func TestAccepts(t *testing.T) {
	tests := []struct {
		node, release string
		want          bool
	}{
		{"stable", "stable", true},
		{"stable", "beta", false},
		{"stable", "canary", false},
		{"beta", "stable", true},
		{"beta", "beta", true},
		{"beta", "canary", false},
		{"canary", "stable", true},
		{"canary", "beta", true},
		{"canary", "canary", true},
		{"", "stable", true},
		{"", "beta", false},
		{"nightly", "beta", false},
		{"canary", "nightly", false},
	}
	for _, tc := range tests {
		if got := Accepts(tc.node, tc.release); got != tc.want {
			t.Errorf("Accepts(%q, %q) = %v, want %v", tc.node, tc.release, got, tc.want)
		}
	}
}

func TestShouldPause(t *testing.T) {
	tests := []struct {
		name string
		c    Counts
		max  int
		want bool
	}{
		{"no failure", Counts{Updated: 10}, 0, false},
		{"limit 0, first failure", Counts{Fetched: 50, Failed: 1}, 0, true},
		{"below the limit", Counts{Updated: 19, Failed: 1}, 10, false},
		{"exactly at the limit", Counts{Updated: 9, Failed: 1}, 10, false},
		{"above the limit with enough finished", Counts{Updated: 4, Failed: 1}, 10, true},
		{"above, too few finished, others still at work", Counts{Fetched: 20, Updated: 1, Failed: 1}, 10, false},
		{"above, too few finished, but certain", Counts{Fetched: 1, Updated: 1, Failed: 1}, 10, true},
		{"staged nodes are still at work", Counts{Staged: 20, Failed: 1}, 10, false},
		{"limit 100 never pauses", Counts{Failed: 50}, 100, false},
		{"limit 99, all failed", Counts{Failed: 5}, 99, true},
	}
	for _, tc := range tests {
		if got := ShouldPause(tc.c, tc.max); got != tc.want {
			t.Errorf("%s: ShouldPause(%+v, %d) = %v, want %v", tc.name, tc.c, tc.max, got, tc.want)
		}
	}
}

func TestFailurePct(t *testing.T) {
	if (Counts{Fetched: 3}).FailurePct() != nil {
		t.Fatal("no finished update: no share")
	}
	if p := (Counts{Updated: 2, Failed: 1}).FailurePct(); p == nil || *p != 33.3 {
		t.Fatalf("pct = %v", p)
	}
	s := (Counts{Fetched: 1, Updated: 2, Failed: 1, Errors: map[string]int{"sha256": 1}}).Stats(testTime)
	if s["nodes"] != 4 || s["finished"] != 3 || s["errors"].(map[string]int)["sha256"] != 1 {
		t.Fatalf("stats = %v", s)
	}
}

// signed returns an artifact of version for os/arch, signed with key.
func signed(t testing.TB, version, os, arch string, key ed25519.PrivateKey) protocol.ReleaseArtifact {
	t.Helper()
	sum := strings.Repeat("ab", 32)
	raw, err := json.Marshal(protocol.ReleaseManifest{Version: version, OS: os, Arch: arch, SHA256: sum, Size: 1000})
	if err != nil {
		t.Fatal(err)
	}
	a := protocol.ReleaseArtifact{OS: os, Arch: arch, URL: "https://dl.example/" + version + "/" + os + "-" + arch, SHA256: sum, Size: 1000, Manifest: raw}
	if key != nil {
		a.Signature = protocol.Sign(key, protocol.ReleaseSigningMessage(raw))
		a.KeyID = protocol.KeyFingerprint(key.Public().(ed25519.PublicKey))
	}
	return a
}

func TestSignatureStatus(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	keys := []ed25519.PublicKey{pub}
	good := signed(t, "1.5.0", "linux", "amd64", priv)
	plain := good
	plain.URL = "http://dl.example/x"
	wrongSize := good
	wrongSize.Size = 999
	otherVersion := signed(t, "1.4.0", "linux", "amd64", priv)
	unsigned := good
	unsigned.Signature = ""

	tests := []struct {
		name string
		arts []protocol.ReleaseArtifact
		keys []ed25519.PublicKey
		want string
	}{
		{"verified", []protocol.ReleaseArtifact{good, signed(t, "1.5.0", "linux", "arm64", priv)}, keys, SignatureVerified},
		{"no artifacts", nil, keys, SignatureNoArtifacts},
		{"one unsigned", []protocol.ReleaseArtifact{good, unsigned}, keys, SignatureUnsigned},
		{"no key configured", []protocol.ReleaseArtifact{good}, nil, SignatureNoKey},
		{"foreign key", []protocol.ReleaseArtifact{signed(t, "1.5.0", "linux", "amd64", stranger)}, keys, SignatureInvalid},
		{"plain http", []protocol.ReleaseArtifact{plain}, keys, SignatureInvalid},
		{"size differs from the signed one", []protocol.ReleaseArtifact{wrongSize}, keys, SignatureInvalid},
		{"signed for another version", []protocol.ReleaseArtifact{otherVersion}, keys, SignatureInvalid},
	}
	for _, tc := range tests {
		if got := SignatureStatus("1.5.0", tc.arts, tc.keys); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestPick(t *testing.T) {
	node := Node{ID: uuid.Must(uuid.NewV7()), Version: "1.4.0", OS: "linux", Arch: "amd64", Channel: "beta", Status: "online"}
	group := uuid.Must(uuid.NewV7())
	mk := func(version, channel string, percent int, mut ...func(*rollout)) *rollout {
		o := &rollout{ID: uuid.Must(uuid.NewV7()), Version: version, Channel: channel, Percent: percent,
			Artifacts: map[string]protocol.ReleaseArtifact{"linux/amd64": {}}}
		for _, m := range mut {
			m(o)
		}
		return o
	}
	inGroup := func(g uuid.UUID) bool { return g == group }
	noGroup := func(uuid.UUID) bool { return false }

	tests := []struct {
		name    string
		node    func(Node) Node
		list    []*rollout
		inGroup func(uuid.UUID) bool
		want    string
	}{
		{"newer stable on a beta node", nil, []*rollout{mk("1.5.0", "stable", 100)}, noGroup, "1.5.0"},
		{"the highest wins", nil, []*rollout{mk("1.5.0", "stable", 100), mk("1.6.0-rc.1", "beta", 100), mk("1.5.1", "stable", 100)}, noGroup, "1.6.0-rc.1"},
		{"canary is not for beta", nil, []*rollout{mk("1.6.0", "canary", 100)}, noGroup, ""},
		{"not newer", nil, []*rollout{mk("1.4.0", "stable", 100), mk("1.3.9", "stable", 100)}, noGroup, ""},
		{"pre-release of the running version is older", nil, []*rollout{mk("1.4.0-rc.1", "beta", 100)}, noGroup, ""},
		{"share 0", nil, []*rollout{mk("1.5.0", "stable", 0)}, noGroup, ""},
		{"other platform only", nil, []*rollout{mk("1.5.0", "stable", 100, func(o *rollout) {
			o.Artifacts = map[string]protocol.ReleaseArtifact{"linux/arm64": {}}
		})}, noGroup, ""},
		{"group member", nil, []*rollout{mk("1.5.0", "stable", 100, func(o *rollout) { o.GroupID, o.GroupScoped = &group, true })}, inGroup, "1.5.0"},
		{"not a group member", nil, []*rollout{mk("1.5.0", "stable", 100, func(o *rollout) { o.GroupID, o.GroupScoped = &group, true })}, noGroup, ""},
		{"group deleted", nil, []*rollout{mk("1.5.0", "stable", 100, func(o *rollout) { o.GroupScoped = true })}, inGroup, ""},
		{"development build", func(n Node) Node { n.Version = "dev"; return n }, []*rollout{mk("1.5.0", "stable", 100)}, noGroup, ""},
		{"quarantined node", func(n Node) Node { n.Status = "quarantined"; return n }, []*rollout{mk("1.5.0", "stable", 100)}, noGroup, ""},
	}
	for _, tc := range tests {
		n := node
		if tc.node != nil {
			n = tc.node(n)
		}
		got := ""
		if o := pick(n, tc.list, tc.inGroup); o != nil {
			got = o.Version
		}
		if got != tc.want {
			t.Errorf("%s: picked %q, want %q", tc.name, got, tc.want)
		}
	}
}
