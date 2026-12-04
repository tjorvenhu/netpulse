package protocol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MaxReleaseBytes bounds the size of one agent binary. An artifact that
// declares more is refused before anything is downloaded.
const MaxReleaseBytes = 256 << 20

// States of UpdateReport.
const (
	// UpdateStaged: the new binary was downloaded and verified and the agent
	// restarts into it.
	UpdateStaged = "staged"
	// UpdateUpdated: the new version runs and has passed its self test
	// (a heartbeat the controller answered).
	UpdateUpdated = "updated"
	// UpdateFailed: the release was refused or the download failed. The old
	// version runs on.
	UpdateFailed = "failed"
	// UpdateRolledBack: the new version did not come up. The previous one
	// runs again and the new one is not tried again.
	UpdateRolledBack = "rolled_back"
)

// UpdateReport is the outcome of one self-update attempt, sent in
// HeartbeatRequest.Update.
type UpdateReport struct {
	Version string `json:"version"` // the release that was tried
	State   string `json:"state"`   // staged, updated, failed, rolled_back
	// Error is a short reason, at most 200 characters, without paths or
	// addresses: signature, sha256, size, downgrade, platform, url, download,
	// install, exec, start.
	Error string    `json:"error,omitempty"`
	At    time.Time `json:"at"`
}

// ReleaseManifest is what the release key signs for one build: the version
// and the platform it is for, and the checksum and size of the file. It is
// created when the release is built (protocol/cmd/netpulse-release) and
// travels as the exact signed bytes in ReleaseArtifact.Manifest.
type ReleaseManifest struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	SHA256  string `json:"sha256"` // lower case hex
	Size    int64  `json:"size"`
}

// Errors of VerifyReleaseArtifact. The text names the check that failed, so
// that it can be reported without further detail.
var (
	ErrReleaseUnsigned  = errors.New("release: artifact carries no signed manifest")
	ErrReleaseSignature = errors.New("release: signature does not verify with a release key")
	ErrReleaseManifest  = errors.New("release: signed manifest does not match the artifact")
)

var (
	sha256Hex   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	platformRe  = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	semverRe    = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?$`)
	errNoSemver = errors.New("not a semantic version")
)

// VerifyReleaseArtifact checks that art carries a manifest signed by one of
// the release keys and that the manifest describes exactly this artifact of
// this release: same version, platform, checksum and size. It returns the
// signed manifest. The URL is not part of the signature.
func VerifyReleaseArtifact(version string, art ReleaseArtifact, keys []ed25519.PublicKey) (ReleaseManifest, error) {
	if len(art.Manifest) == 0 || art.Signature == "" {
		return ReleaseManifest{}, ErrReleaseUnsigned
	}
	msg := ReleaseSigningMessage(art.Manifest)
	ok := false
	for _, k := range keys {
		if Verify(k, msg, art.Signature) == nil {
			ok = true
			break
		}
	}
	if !ok {
		return ReleaseManifest{}, ErrReleaseSignature
	}
	return CheckReleaseManifest(version, art)
}

// CheckReleaseManifest checks, without the signature, that art.Manifest
// describes exactly this artifact of this release. VerifyReleaseArtifact
// calls it after the signature verified.
func CheckReleaseManifest(version string, art ReleaseArtifact) (ReleaseManifest, error) {
	if len(art.Manifest) == 0 {
		return ReleaseManifest{}, ErrReleaseUnsigned
	}
	var m ReleaseManifest
	dec := json.NewDecoder(bytes.NewReader(art.Manifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return ReleaseManifest{}, fmt.Errorf("%w: %v", ErrReleaseManifest, err)
	}
	switch {
	case m.Version != version:
		return m, fmt.Errorf("%w: version %q, release %q", ErrReleaseManifest, m.Version, version)
	case !platformRe.MatchString(m.OS) || !platformRe.MatchString(m.Arch) || m.OS != art.OS || m.Arch != art.Arch:
		return m, fmt.Errorf("%w: platform %s/%s, artifact %s/%s", ErrReleaseManifest, m.OS, m.Arch, art.OS, art.Arch)
	case !sha256Hex.MatchString(m.SHA256) || m.SHA256 != strings.ToLower(art.SHA256):
		return m, fmt.Errorf("%w: checksum", ErrReleaseManifest)
	case m.Size < 1 || m.Size > MaxReleaseBytes || m.Size != art.Size:
		return m, fmt.Errorf("%w: size", ErrReleaseManifest)
	}
	return m, nil
}

// ParseReleaseKeys parses a comma or space separated list of base64 Ed25519
// public keys (the form of NETPULSE_RELEASE_KEY). Duplicates are dropped.
func ParseReleaseKeys(s string) ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		k, err := DecodePublicKey(f)
		if err != nil {
			return nil, fmt.Errorf("release key %q: %w", f, err)
		}
		dup := false
		for _, o := range out {
			if o.Equal(k) {
				dup = true
			}
		}
		if !dup {
			out = append(out, k)
		}
	}
	return out, nil
}

// ValidVersion reports whether v is a semantic version (2.0.0) without a
// leading "v".
func ValidVersion(v string) bool { return len(v) <= 64 && semverRe.MatchString(v) }

// CompareVersions compares two semantic versions by precedence (build
// metadata is ignored) and returns -1, 0 or +1. Anything that is not a
// semantic version, such as a development build "dev", is an error: such a
// version is neither older nor newer than a release.
func CompareVersions(a, b string) (int, error) {
	pa, err := parseVersion(a)
	if err != nil {
		return 0, fmt.Errorf("%q: %w", a, err)
	}
	pb, err := parseVersion(b)
	if err != nil {
		return 0, fmt.Errorf("%q: %w", b, err)
	}
	for i := range 3 {
		if c := cmpUint(pa.core[i], pb.core[i]); c != 0 {
			return c, nil
		}
	}
	switch {
	case len(pa.pre) == 0 && len(pb.pre) == 0:
		return 0, nil
	case len(pa.pre) == 0:
		return 1, nil
	case len(pb.pre) == 0:
		return -1, nil
	}
	for i := 0; i < len(pa.pre) && i < len(pb.pre); i++ {
		if c := cmpIdent(pa.pre[i], pb.pre[i]); c != 0 {
			return c, nil
		}
	}
	return cmpUint(uint64(len(pa.pre)), uint64(len(pb.pre))), nil
}

type version struct {
	core [3]uint64
	pre  []string
}

func parseVersion(s string) (version, error) {
	if !ValidVersion(s) {
		return version{}, errNoSemver
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var v version
	core, pre, hasPre := strings.Cut(s, "-")
	for i, part := range strings.Split(core, ".") {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return version{}, errNoSemver
		}
		v.core[i] = n
	}
	if hasPre {
		v.pre = strings.Split(pre, ".")
	}
	return v, nil
}

func cmpUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// cmpIdent compares pre-release identifiers: numeric ones numerically and
// below alphanumeric ones, alphanumeric ones in ASCII order.
func cmpIdent(a, b string) int {
	na, errA := strconv.ParseUint(a, 10, 64)
	nb, errB := strconv.ParseUint(b, 10, 64)
	switch {
	case errA == nil && errB == nil:
		return cmpUint(na, nb)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}
