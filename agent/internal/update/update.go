// Package update installs agent releases the controller offers, on Linux
// under systemd and on Windows as the service, when the operator allows it
// (NETPULSE_AUTO_UPDATE=1).
//
// What it trusts: only the release keys built into the binary or named in
// the operator's configuration. The controller decides which release is
// offered and when, but it cannot make the agent run anything the release
// key did not sign. Each release is checked in this order before a byte is
// downloaded: semantic version newer than the running one (unless the
// operator allows a downgrade), protocol version, an artifact for this
// platform, an https URL on a host of the operator's list, a declared size
// within the limit, and the Ed25519 signature of the release key over a
// manifest that names exactly this version, platform, checksum and size. The
// download is then cut at the signed size and its SHA-256 compared with the
// signed one.
//
// How it installs: the binary is written into the state directory
// (update/netpulse-agent-<version>), synced and renamed into place, and
// recorded as the current slot in update/status.json. The installed binary
// (/usr/local/bin/netpulse-agent, owned by root and read-only for the agent)
// is never touched. The agent exits with ExitRestart; systemd starts the
// installed binary again, which verifies the slot once more (checksum and
// signature, with its own keys) and replaces itself with it (Prepare,
// Exec). The new version confirms itself with the first heartbeat the
// controller answers. A slot that was started twice without that
// confirmation is abandoned: the previous confirmed slot, or the installed
// binary, runs again and the version is not tried again.
//
// On Windows the slot is netpulse-agent-<version>.exe and the installed
// binary is in Program Files. The service process cannot replace itself, so
// Exec runs the slot as its child and returns when it ends; see
// exec_windows.go.
//
// Nothing else is ever executed: no shell, no helper, no other program.
package update

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// ExitRestart is the exit status that asks the service manager to start the
// agent again because a new release is staged. The systemd unit lists it in
// SuccessExitStatus and RestartForceExitStatus.
const ExitRestart = 3

// Failure classes, reported in protocol.UpdateReport.Error.
const (
	ClassVersion   = "version"
	ClassDowngrade = "downgrade"
	ClassProtocol  = "protocol"
	ClassPlatform  = "platform"
	ClassURL       = "url"
	ClassSize      = "size"
	ClassSignature = "signature"
	ClassManifest  = "manifest"
	ClassDownload  = "download"
	ClassSHA256    = "sha256"
	ClassInstall   = "install"
	ClassExec      = "exec"
	ClassStart     = "start"
	ClassVerify    = "verify"
)

// ErrNotNewer is returned by Check for a release that is not newer than the
// running version. It is not a failure: there is nothing to do.
var ErrNotNewer = errors.New("update: the release is not newer than the running version")

// Failure is a refused or failed update. Class is one of the Class
// constants.
type Failure struct {
	Class string
	Err   error
}

func (f *Failure) Error() string { return "update: " + f.Class + ": " + f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

func fail(class string, format string, args ...any) *Failure {
	return &Failure{Class: class, Err: fmt.Errorf(format, args...)}
}

// ClassOf returns the failure class of err, or ClassInstall for an error
// that is not a Failure.
func ClassOf(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.Class
	}
	return ClassInstall
}

// Options configure an Updater.
type Options struct {
	// StateDir is the agent's state directory. Slots live in its
	// subdirectory "update".
	StateDir string
	// Version is the version of the running binary.
	Version string
	// Keys are the trusted release keys: built in plus configured.
	Keys []ed25519.PublicKey
	// Hosts are the host names downloads may come from, lower case.
	Hosts []string
	// ControllerHost is the controller's host name. Downloads from it are
	// not routed through the address guard, like every controller request.
	ControllerHost string
	// Guard checks the addresses of every other download host.
	Guard          *netguard.Guard
	AllowDowngrade bool
	// GOOS and GOARCH select the artifact. Default: the running platform.
	GOOS, GOARCH string
	// MaxBytes bounds a download. Default and ceiling:
	// protocol.MaxReleaseBytes.
	MaxBytes int64
	// Timeout bounds one download. Default 10 minutes.
	Timeout time.Duration
	Now     func() time.Time
	Logger  *slog.Logger

	// Dial and TLSRoots replace the network for tests.
	Dial     DialFunc
	TLSRoots TLSRootsFunc
}

// Updater checks, downloads and stages releases. Its methods are called by
// the engine, which holds the lock of the state directory.
type Updater struct {
	o Options
}

// New returns an Updater.
func New(o Options) *Updater {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.MaxBytes <= 0 || o.MaxBytes > protocol.MaxReleaseBytes {
		o.MaxBytes = protocol.MaxReleaseBytes
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Minute
	}
	if o.GOOS == "" {
		o.GOOS, o.GOARCH = goos, goarch
	}
	o.ControllerHost = strings.ToLower(o.ControllerHost)
	return &Updater{o: o}
}

// Candidate is a release that passed Check.
type Candidate struct {
	Version   string
	Artifact  protocol.ReleaseArtifact
	Manifest  protocol.ReleaseManifest
	Downgrade bool
}

// Check decides whether info may be installed, without touching the network
// or the disk. A release that is not newer yields ErrNotNewer; anything else
// that is refused yields a *Failure.
func (u *Updater) Check(info protocol.ReleaseInfo) (Candidate, error) {
	if !protocol.ValidVersion(info.Version) {
		return Candidate{}, fail(ClassVersion, "the release version %.64q is not a semantic version", info.Version)
	}
	cmp, err := protocol.CompareVersions(info.Version, u.o.Version)
	if err != nil {
		return Candidate{}, fail(ClassVersion, "this build has no release version: %v", err)
	}
	downgrade := cmp < 0
	switch {
	case cmp == 0:
		return Candidate{}, ErrNotNewer
	case downgrade && !u.o.AllowDowngrade:
		return Candidate{}, fail(ClassDowngrade, "release %s is older than the running %s", info.Version, u.o.Version)
	}
	if info.MinProtocol > protocol.Version {
		return Candidate{}, fail(ClassProtocol, "release %s needs protocol %d, this build speaks %d", info.Version, info.MinProtocol, protocol.Version)
	}
	i := slices.IndexFunc(info.Artifacts, func(a protocol.ReleaseArtifact) bool { return a.OS == u.o.GOOS && a.Arch == u.o.GOARCH })
	if i < 0 {
		return Candidate{}, fail(ClassPlatform, "release %s has no build for %s/%s", info.Version, u.o.GOOS, u.o.GOARCH)
	}
	art := info.Artifacts[i]
	if err := u.checkURL(art.URL); err != nil {
		return Candidate{}, err
	}
	if art.Size < 1 || art.Size > u.o.MaxBytes {
		return Candidate{}, fail(ClassSize, "release %s declares %d bytes, the limit is %d", info.Version, art.Size, u.o.MaxBytes)
	}
	if len(u.o.Keys) == 0 {
		return Candidate{}, fail(ClassSignature, "no release key is known to this agent")
	}
	m, err := protocol.VerifyReleaseArtifact(info.Version, art, u.o.Keys)
	switch {
	case errors.Is(err, protocol.ErrReleaseManifest):
		return Candidate{}, &Failure{Class: ClassManifest, Err: err}
	case err != nil:
		return Candidate{}, &Failure{Class: ClassSignature, Err: err}
	}
	return Candidate{Version: info.Version, Artifact: art, Manifest: m, Downgrade: downgrade}, nil
}

// checkURL admits https URLs without credentials on a host of the list.
func (u *Updater) checkURL(raw string) error {
	v, err := url.Parse(raw)
	if err != nil || len(raw) > 2000 {
		return fail(ClassURL, "the download address is not a URL")
	}
	if v.Scheme != "https" || v.User != nil || v.Host == "" {
		return fail(ClassURL, "the download address must be https without credentials")
	}
	if !u.HostAllowed(v.Hostname()) {
		return fail(ClassURL, "the host %.80q is not on the list of download hosts (NETPULSE_UPDATE_HOSTS)", v.Hostname())
	}
	return nil
}

// HostAllowed reports whether host is on the list of download hosts.
func (u *Updater) HostAllowed(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host != "" && slices.Contains(u.o.Hosts, host)
}

// Hosts returns the list of download hosts.
func (u *Updater) Hosts() []string { return slices.Clone(u.o.Hosts) }
