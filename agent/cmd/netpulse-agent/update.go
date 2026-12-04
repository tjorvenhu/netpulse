package main

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/sysinfo"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Set at build time by the release workflow:
//
//	-X main.releaseKeys=<base64 public key>[,<base64 public key>]
//	-X main.updateHosts=github.com,release-assets.githubusercontent.com
//
// A build without release keys installs no release unless the operator
// names a key in NETPULSE_RELEASE_KEY.
var (
	releaseKeys = ""
	updateHosts = ""
)

// releaseKeyset returns the built-in and the configured release keys. A
// broken built-in key is a broken build and is skipped with the error.
func releaseKeyset(cfg *config.Config) ([]ed25519.PublicKey, error) {
	keys, err := protocol.ParseReleaseKeys(releaseKeys)
	for _, k := range cfg.ReleaseKeys {
		pub, perr := protocol.DecodePublicKey(k)
		if perr == nil && !slices.ContainsFunc(keys, func(k ed25519.PublicKey) bool { return k.Equal(pub) }) {
			keys = append(keys, pub)
		}
	}
	return keys, err
}

// downloadHosts returns NETPULSE_UPDATE_HOSTS, or the controller host and
// the hosts built in.
func downloadHosts(cfg *config.Config) []string {
	if len(cfg.UpdateHosts) > 0 {
		return cfg.UpdateHosts
	}
	var hosts []string
	if cfg.Controller != nil {
		hosts = append(hosts, strings.ToLower(cfg.Controller.Hostname()))
	}
	for _, h := range strings.Split(updateHosts, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

func (a *app) getenv(name string) string {
	for _, kv := range a.environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// updateReason says why this agent does not install releases itself, or ""
// when it does.
func (a *app) updateReason(cfg *config.Config, keys []ed25519.PublicKey) string {
	switch {
	case !cfg.AutoUpdate:
		return "automatic update is off (NETPULSE_AUTO_UPDATE)"
	case runtime.GOOS != "linux" && runtime.GOOS != "windows":
		return "automatic update is only available on Linux and Windows; install the new version by hand"
	case sysinfo.Runtime() != "native":
		return "the agent runs in a container; pull the new image"
	case !a.supervised():
		return notSupervised
	case !protocol.ValidVersion(version):
		return "this build has no release version"
	case len(keys) == 0:
		return "no release key is built in or configured (NETPULSE_RELEASE_KEY)"
	}
	return ""
}

// updateOptions prepares the self-update of a run. keys are the release
// keys, reason the result of updateReason.
func (a *app) updateOptions(cfg *config.Config, keys []ed25519.PublicKey, reason string, log *slog.Logger) engine.UpdateOptions {
	o := engine.UpdateOptions{Reason: reason}
	if reason != "" {
		return o
	}
	host := ""
	if cfg.Controller != nil {
		host = cfg.Controller.Hostname()
	}
	o.Updater = update.New(update.Options{
		StateDir: cfg.StateDir, Version: version, Keys: keys, Hosts: downloadHosts(cfg), ControllerHost: host,
		Guard:          netguard.New(netguard.Options{AllowPrivate: cfg.AllowPrivate, AllowLoopback: cfg.AllowLoopback}),
		AllowDowngrade: cfg.AllowDowngrade, Logger: log,
	})
	o.RunningSlot = update.RunningSlot(cfg.StateDir)
	return o
}

// execRelease starts a staged release with update.Exec.
func (a *app) execRelease(ctx context.Context, path string, args, env []string) (int, error) {
	return update.Exec(ctx, path, args, env, a.stdout, a.stderr)
}

// handOver runs at the start of the installed binary, and of a slot binary.
// When a verified newer release is staged it starts it: on Linux the release
// replaces the process and handOver does not return, on Windows it runs as a
// child process and handOver returns its exit status with ran set.
// Otherwise, and when the release cannot be started, ran is false and the
// running binary goes on.
func (a *app) handOver(ctx context.Context, cfg *config.Config, keys []ed25519.PublicKey, args []string, log *slog.Logger) (code int, ran bool) {
	store, err := state.Open(cfg.StateDir)
	if err != nil {
		// Another process holds the directory; the engine reports it.
		return 0, false
	}
	l, err := update.Prepare(update.LaunchOptions{StateDir: cfg.StateDir, Version: version, RunningSlot: update.RunningSlot(cfg.StateDir),
		Keys: keys, AllowDowngrade: cfg.AllowDowngrade})
	store.Close()
	for _, n := range l.Notes {
		log.Warn(n)
	}
	if err != nil {
		log.Error("update status not usable, the installed binary runs", "error", err.Error())
		return 0, false
	}
	if l.Path == "" {
		return 0, false
	}
	log.Info("starting the staged release", "version", l.Version, "installed", version)
	code, err = a.exec(ctx, l.Path, args, a.environ)
	if err == nil {
		log.Info("the staged release ended", "version", l.Version, "exit_status", code)
		return code, true
	}
	log.Error("the staged release could not be started, the installed binary runs", "version", l.Version, "error", err.Error())
	if store, err := state.Open(cfg.StateDir); err == nil {
		if err := update.Abandon(cfg.StateDir, l.Version, update.ClassExec, time.Now()); err != nil {
			log.Error("update status not written", "error", err.Error())
		}
		store.Close()
	}
	return 0, false
}
