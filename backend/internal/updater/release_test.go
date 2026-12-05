package updater

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// fakeGitHub serves the releases API and the release downloads of o/r.
type fakeGitHub struct {
	releases  map[string]map[string]any // tag -> release object
	latest    string                    // tag of /releases/latest
	manifests map[string][]byte         // tag -> release-manifest.json
	status    int                       // forced status of every answer, 0: none
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if g.status != 0 {
		w.WriteHeader(g.status)
		return
	}
	if r.Header.Get("User-Agent") == "" {
		http.Error(w, "no user agent", http.StatusForbidden)
		return
	}
	switch p := r.URL.Path; {
	case p == "/api/repos/o/r/releases/latest":
		if rel, ok := g.releases[g.latest]; ok {
			_ = json.NewEncoder(w).Encode(rel)
			return
		}
	case strings.HasPrefix(p, "/api/repos/o/r/releases/tags/"):
		if rel, ok := g.releases[strings.TrimPrefix(p, "/api/repos/o/r/releases/tags/")]; ok {
			_ = json.NewEncoder(w).Encode(rel)
			return
		}
	case strings.HasPrefix(p, "/dl/o/r/releases/download/") && strings.HasSuffix(p, "/"+ManifestAsset):
		tag := strings.TrimSuffix(strings.TrimPrefix(p, "/dl/o/r/releases/download/"), "/"+ManifestAsset)
		if m, ok := g.manifests[tag]; ok {
			_, _ = w.Write(m)
			return
		}
	}
	http.NotFound(w, r)
}

func release(tag string, draft, pre bool) map[string]any {
	return map[string]any{"tag_name": tag, "draft": draft, "prerelease": pre, "published_at": "2026-12-01T08:00:00Z",
		"html_url": "https://github.com/o/r/releases/tag/" + tag, "body": "## Changes\r\n\r\n- Faster.", "assets": []any{}}
}

// signedManifest builds release-manifest.json for version with one build per
// commit (a single commit for a normal release).
func signedManifest(t *testing.T, priv ed25519.PrivateKey, version, fileVersion string, commits ...string) []byte {
	t.Helper()
	type file struct {
		Version  string `json:"version"`
		Manifest struct {
			Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
		} `json:"manifest"`
	}
	f := file{Version: fileVersion}
	pub := priv.Public().(ed25519.PublicKey)
	for i, c := range commits {
		arch := []string{"amd64", "arm64", "arm"}[i]
		raw, err := json.Marshal(protocol.ReleaseManifest{Version: version, Commit: c, OS: "linux", Arch: arch, SHA256: strings.Repeat("ab", 32), Size: 1000})
		if err != nil {
			t.Fatal(err)
		}
		f.Manifest.Artifacts = append(f.Manifest.Artifacts, protocol.ReleaseArtifact{OS: "linux", Arch: arch,
			URL: "https://github.com/o/r/releases/download/v" + version + "/netpulse-agent-linux-" + arch, SHA256: strings.Repeat("ab", 32), Size: 1000,
			Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw)), KeyID: protocol.KeyFingerprint(pub)})
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func TestReleaseCheck(t *testing.T) {
	priv, other := key(t), key(t)
	gh := &fakeGitHub{
		latest: "v1.4.0",
		releases: map[string]map[string]any{
			"v1.4.0": release("v1.4.0", false, false), "v1.3.0": release("v1.3.0", false, false),
			"v1.5.0": release("v1.5.0", true, false), "v1.6.0": release("v1.6.0", false, true),
			"v1.7.0": release("v1.7.0", false, false), "v1.8.0": release("v1.8.0", false, false),
			"v1.9.0": release("v1.9.0", false, false), "v2.0.0": release("v2.0.0", false, false),
			"v2.1.0": release("v2.1.0", false, false), "v2.2.0": release("v2.2.0", false, false),
			"v2.3.0": release("v1.4.0", false, false),
		},
		manifests: map[string][]byte{
			"v1.4.0": signedManifest(t, priv, "1.4.0", "1.4.0", "abc1234", "abc1234"),
			"v1.3.0": signedManifest(t, priv, "1.3.0", "1.3.0", "0123456"),
			"v1.7.0": signedManifest(t, other, "1.7.0", "1.7.0", "abc1234"),
			"v1.8.0": signedManifest(t, priv, "1.8.0", "1.4.0", "abc1234"),
			"v1.9.0": signedManifest(t, priv, "1.9.0", "1.9.0", "abc1234", "def5678"),
			"v2.0.0": signedManifest(t, priv, "2.0.0", "2.0.0", ""),
			"v2.2.0": signedManifest(t, priv, "1.4.0", "2.2.0", "abc1234"),
		},
	}
	srv := httptest.NewServer(gh)
	defer srv.Close()
	pub := priv.Public().(ed25519.PublicKey)
	src := ReleaseSource{APIBase: srv.URL + "/api", DownloadBase: srv.URL + "/dl", Keys: []ed25519.PublicKey{pub}}
	ctx := context.Background()

	got, err := src.Check(ctx, "o/r", "1.4.0", "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.4.0" || got.Tag != "v1.4.0" || got.Commit != "abc1234" || !got.Verified || got.PublishedAt == nil ||
		got.HTMLURL != "https://github.com/o/r/releases/tag/v1.4.0" || got.Notes != "## Changes\n\n- Faster." {
		t.Fatalf("%+v", got)
	}
	if _, err := src.Check(ctx, "o/r", "1.4.0", "1.4.0"); err != nil {
		t.Fatalf("repair of the installed version: %v", err)
	}

	for _, tc := range []struct {
		name, repo, version, installed, code string
		keys                                 []ed25519.PublicKey
	}{
		{"bad repository", "o/r/../x", "1.4.0", "1.3.0", ReasonInvalid, nil},
		{"repository with a query", "o/r?x=1", "1.4.0", "1.3.0", ReasonInvalid, nil},
		{"bad version", "o/r", "1.4.0-rc.1", "1.3.0", ReasonInvalid, nil},
		{"version with a v", "o/r", "v1.4.0", "1.3.0", ReasonInvalid, nil},
		{"installed is a local build", "o/r", "1.4.0", "local", ReasonInstalledUnknown, nil},
		{"downgrade", "o/r", "1.3.0", "1.4.0", ReasonDowngrade, nil},
		{"unknown release", "o/r", "9.9.9", "1.3.0", ReasonNotPublished, nil},
		{"draft", "o/r", "1.5.0", "1.3.0", ReasonNotPublished, nil},
		{"pre-release", "o/r", "1.6.0", "1.3.0", ReasonPrerelease, nil},
		{"no key", "o/r", "1.4.0", "1.3.0", ReasonNoKey, []ed25519.PublicKey{}},
		{"signed by another key", "o/r", "1.7.0", "1.3.0", ReasonSignature, nil},
		{"manifest of another version", "o/r", "1.8.0", "1.3.0", ReasonSignature, nil},
		{"builds of two commits", "o/r", "1.9.0", "1.3.0", ReasonSignature, nil},
		{"no commit signed", "o/r", "2.0.0", "1.3.0", ReasonSignature, nil},
		{"no manifest", "o/r", "2.1.0", "1.3.0", ReasonSignature, nil},
		{"signed manifests of another version", "o/r", "2.2.0", "1.3.0", ReasonSignature, nil},
		{"GitHub answers with another tag", "o/r", "2.3.0", "1.3.0", ReasonNotPublished, nil},
	} {
		s := src
		if tc.keys != nil {
			s.Keys = tc.keys
		}
		_, err := s.Check(ctx, tc.repo, tc.version, tc.installed)
		if ErrorCode(err) != tc.code {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.code)
		}
	}

	latest, err := src.Latest(ctx, "o/r")
	if err != nil || latest.Version != "1.4.0" || latest.Commit != "abc1234" {
		t.Fatalf("latest: %+v, %v", latest, err)
	}
	gh.latest = "v1.7.0"
	if _, err := src.Latest(ctx, "o/r"); ErrorCode(err) != ReasonSignature {
		t.Fatalf("latest with a foreign signature: %v", err)
	}
	gh.releases["v3.0.0-rc.1"], gh.latest = release("v3.0.0-rc.1", false, false), "v3.0.0-rc.1"
	if _, err := src.Latest(ctx, "o/r"); ErrorCode(err) != ReasonNotPublished {
		t.Fatalf("latest with a pre-release tag: %v", err)
	}
	gh.status = http.StatusForbidden
	if _, err := src.Latest(ctx, "o/r"); ErrorCode(err) != ReasonNetwork {
		t.Fatalf("rate limited: %v", err)
	}
}

func TestReleaseNotesAreCut(t *testing.T) {
	priv := key(t)
	rel := release("v1.4.0", false, false)
	rel["body"] = strings.Repeat("ä", NotesMax+10)
	gh := &fakeGitHub{latest: "v1.4.0", releases: map[string]map[string]any{"v1.4.0": rel},
		manifests: map[string][]byte{"v1.4.0": signedManifest(t, priv, "1.4.0", "1.4.0", "abc1234")}}
	srv := httptest.NewServer(gh)
	defer srv.Close()
	src := ReleaseSource{APIBase: srv.URL + "/api", DownloadBase: srv.URL + "/dl", Keys: []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}}
	got, err := src.Latest(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if !got.NotesTruncated || len([]rune(got.Notes)) != NotesMax {
		t.Fatalf("notes: %d characters, truncated %v", len([]rune(got.Notes)), got.NotesTruncated)
	}
}
