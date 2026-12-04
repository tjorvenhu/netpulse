package updater

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Reason codes of a failed release check. The host updater copies them into
// status.json, the operations center translates them.
const (
	ReasonNotPublished     = "not_published"
	ReasonPrerelease       = "prerelease"
	ReasonDowngrade        = "downgrade"
	ReasonInstalledUnknown = "installed_unknown"
	ReasonNoKey            = "no_key"
	ReasonSignature        = "signature"
	ReasonNetwork          = "network"
	ReasonInvalid          = "invalid_request"
)

// ManifestAsset is the release asset the release workflow signs.
const ManifestAsset = "release-manifest.json"

const (
	maxReleaseJSON  = 4 << 20
	maxManifestJSON = 1 << 20
)

var (
	repoName  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	commitHex = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// ValidRepo reports whether s is "owner/name" of a GitHub repository.
func ValidRepo(s string) bool {
	return repoName.MatchString(s) && !strings.Contains(s, "..")
}

// CheckError is a failed release check with a stable reason code.
type CheckError struct {
	Code string
	Msg  string
}

func (e *CheckError) Error() string { return e.Code + ": " + e.Msg }

func fail(code, format string, args ...any) error {
	return &CheckError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// ErrorCode returns the reason code of err, "network" for errors without one.
func ErrorCode(err error) string {
	var ce *CheckError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ReasonNetwork
}

// ReleaseSource asks GitHub about the releases of a repository and checks
// their signed manifests. The zero value talks to github.com.
type ReleaseSource struct {
	// APIBase is the REST API (https://api.github.com), DownloadBase the
	// host of release downloads (https://github.com). Tests point them at a
	// local server.
	APIBase      string
	DownloadBase string
	HTTP         *http.Client
	// Keys are the release keys (NETPULSE_RELEASE_KEY). Without a key
	// nothing verifies.
	Keys []ed25519.PublicKey
}

// CheckedRelease is a published release whose manifest verified.
type CheckedRelease struct {
	contract.ServerUpdateRelease
	Tag string
	// Commit is the source commit the release key signed, as the release
	// workflow wrote it (short hash).
	Commit string
}

// githubRelease is the part of a GitHub release object the updater reads.
type githubRelease struct {
	TagName     string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
}

// manifestFile is release-manifest.json.
type manifestFile struct {
	Version  string `json:"version"`
	Manifest struct {
		Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
	} `json:"manifest"`
}

// Latest returns the newest published release of repo (GitHub's "latest":
// no draft, no pre-release) after its manifest verified.
func (s ReleaseSource) Latest(ctx context.Context, repo string) (CheckedRelease, error) {
	if !ValidRepo(repo) {
		return CheckedRelease{}, fail(ReasonInvalid, "repository %q is not owner/name", repo)
	}
	var gr githubRelease
	if err := s.getJSON(ctx, s.api()+"/repos/"+repo+"/releases/latest", maxReleaseJSON, &gr); err != nil {
		return CheckedRelease{}, err
	}
	version := strings.TrimPrefix(gr.TagName, "v")
	if !strings.HasPrefix(gr.TagName, "v") || !ValidReleaseVersion(version) {
		return CheckedRelease{}, fail(ReasonNotPublished, "the newest release has the tag %q, not vX.Y.Z", clean(gr.TagName, 64))
	}
	return s.verify(ctx, repo, version, gr)
}

// Check verifies that version is a published release of repo that may
// replace installed: no draft, no pre-release, not older than installed, and
// its manifest is signed by a release key.
func (s ReleaseSource) Check(ctx context.Context, repo, version, installed string) (CheckedRelease, error) {
	if !ValidRepo(repo) {
		return CheckedRelease{}, fail(ReasonInvalid, "repository %q is not owner/name", repo)
	}
	if !ValidReleaseVersion(version) {
		return CheckedRelease{}, fail(ReasonInvalid, "version %q is not X.Y.Z", clean(version, 64))
	}
	installed = NormalizeVersion(installed)
	if !ValidReleaseVersion(installed) {
		return CheckedRelease{}, fail(ReasonInstalledUnknown, "the installed version %q is not a release; update by hand with install-server.sh", clean(installed, 64))
	}
	if c, err := protocol.CompareVersions(version, installed); err != nil || c < 0 {
		return CheckedRelease{}, fail(ReasonDowngrade, "%s is older than the installed %s; migrations only go forward", version, installed)
	}
	var gr githubRelease
	if err := s.getJSON(ctx, s.api()+"/repos/"+repo+"/releases/tags/v"+version, maxReleaseJSON, &gr); err != nil {
		return CheckedRelease{}, err
	}
	return s.verify(ctx, repo, version, gr)
}

func (s ReleaseSource) verify(ctx context.Context, repo, version string, gr githubRelease) (CheckedRelease, error) {
	switch {
	case gr.TagName != "v"+version:
		return CheckedRelease{}, fail(ReasonNotPublished, "GitHub answered with the tag %q", clean(gr.TagName, 64))
	case gr.Draft:
		return CheckedRelease{}, fail(ReasonNotPublished, "v%s is a draft", version)
	case gr.Prerelease:
		return CheckedRelease{}, fail(ReasonPrerelease, "v%s is a pre-release", version)
	}
	if len(s.Keys) == 0 {
		return CheckedRelease{}, fail(ReasonNoKey, "NETPULSE_RELEASE_KEY is empty: no release can be verified")
	}
	var mf manifestFile
	if err := s.getJSON(ctx, s.download()+"/"+repo+"/releases/download/v"+version+"/"+ManifestAsset, maxManifestJSON, &mf); err != nil {
		var ce *CheckError
		if errors.As(err, &ce) && ce.Code == ReasonNotPublished {
			return CheckedRelease{}, fail(ReasonSignature, "v%s has no %s", version, ManifestAsset)
		}
		return CheckedRelease{}, err
	}
	if mf.Version != version {
		return CheckedRelease{}, fail(ReasonSignature, "%s names version %q", ManifestAsset, clean(mf.Version, 64))
	}
	if len(mf.Manifest.Artifacts) == 0 {
		return CheckedRelease{}, fail(ReasonSignature, "%s lists no build", ManifestAsset)
	}
	commit := ""
	for _, a := range mf.Manifest.Artifacts {
		m, err := protocol.VerifyReleaseArtifact(version, a, s.Keys)
		if err != nil {
			return CheckedRelease{}, fail(ReasonSignature, "%s/%s: %v", clean(a.OS, 16), clean(a.Arch, 16), err)
		}
		switch {
		case !commitHex.MatchString(m.Commit):
			return CheckedRelease{}, fail(ReasonSignature, "the signed manifest names no source commit")
		case commit == "":
			commit = m.Commit
		case commit != m.Commit:
			return CheckedRelease{}, fail(ReasonSignature, "the builds name different source commits")
		}
	}
	out := CheckedRelease{Tag: "v" + version, Commit: commit}
	out.Version, out.Verified = version, true
	if t, ok := parseTime(gr.PublishedAt); ok {
		out.PublishedAt = &t
	}
	if strings.HasPrefix(gr.HTMLURL, "https://github.com/") {
		out.HTMLURL = gr.HTMLURL
	}
	out.Notes, out.NotesTruncated = truncate(strings.ReplaceAll(gr.Body, "\r\n", "\n"), NotesMax)
	return out, nil
}

func (s ReleaseSource) api() string {
	if s.APIBase != "" {
		return strings.TrimRight(s.APIBase, "/")
	}
	return "https://api.github.com"
}

func (s ReleaseSource) download() string {
	if s.DownloadBase != "" {
		return strings.TrimRight(s.DownloadBase, "/")
	}
	return "https://github.com"
}

func (s ReleaseSource) getJSON(ctx context.Context, url string, max int64, dst any) error {
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fail(ReasonInvalid, "%v", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "netpulse-updater")
	resp, err := client.Do(req)
	if err != nil {
		return fail(ReasonNetwork, "%v", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fail(ReasonNotPublished, "not found on GitHub")
	case resp.StatusCode != http.StatusOK:
		return fail(ReasonNetwork, "GitHub answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return fail(ReasonNetwork, "%v", err)
	}
	if int64(len(b)) > max {
		return fail(ReasonNetwork, "answer larger than %d bytes", max)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return fail(ReasonNetwork, "answer is not JSON: %v", err)
	}
	return nil
}
