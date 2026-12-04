// Command netpulse-agent is the NetPulse measurement agent.
//
//	netpulse-agent [run]      operate the node (default)
//	netpulse-agent enroll     register the node and print the claim code
//	netpulse-agent claim-code ask for a fresh claim code
//	netpulse-agent rotate-key replace the node key
//	netpulse-agent status     print the local state
//	netpulse-agent selftest   check configuration, permissions and reachability
//	netpulse-agent version    print the build
//	netpulse-agent service    install, remove, start or stop the Windows service
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	_ "github.com/tjorvenhu/netpulse/agent/internal/modules/all"
	"github.com/tjorvenhu/netpulse/agent/internal/privs"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Set at build time: -ldflags "-X main.version=1.2.3 -X main.commit=abc1234".
var (
	version = "dev"
	commit  = ""
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

type app struct {
	stdout  io.Writer
	stderr  io.Writer
	environ []string
	// knobs shorten the timing in tests. Zero in the real binary.
	knobs engine.TestKnobs
	// argv are the arguments of the process, handed to a staged release.
	argv []string
	// exec starts a staged release (execRelease). On Linux it replaces the
	// process and returns only on failure; on Windows it runs the release
	// as a child process and returns its exit status when it ends.
	exec func(ctx context.Context, path string, args, env []string) (int, error)
	// service is set when the Windows service manager started the process.
	service bool

	netRawRaised bool
	netRawErr    error
}

type invocation struct {
	flags  map[string]string
	config string
	json   bool
}

func main() {
	a := &app{stdout: os.Stdout, stderr: os.Stderr, environ: os.Environ(), argv: os.Args[1:]}
	a.exec = a.execRelease
	a.knobs = buildKnobs(a.environ)
	a.netRawRaised, a.netRawErr = privs.RaiseNetRaw()
	ctx, stop := stopContext(a.environ)
	code := a.main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func (a *app) main(ctx context.Context, args []string) int {
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	} else if len(args) > 0 && (args[0] == "--version" || args[0] == "-version") {
		cmd, args = "version", args[1:]
	}
	switch cmd {
	case "run", "enroll", "claim-code", "rotate-key", "status", "selftest", "version":
	case "help":
		a.usage(a.stdout)
		return exitOK
	case "service":
		return a.serviceCommand(ctx, args)
	default:
		fmt.Fprintf(a.stderr, "netpulse-agent: unknown command %q\n\n", cmd)
		a.usage(a.stderr)
		return exitUsage
	}
	inv, err := parseFlags(cmd, args)
	if errors.Is(err, flag.ErrHelp) {
		a.usage(a.stdout)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\nRun \"netpulse-agent help\" for the list of commands and settings.\n", err)
		return exitUsage
	}
	if cmd == "version" {
		return a.version(inv)
	}
	cfg, err := config.Load(config.Input{Flags: inv.flags, Environ: a.environ, File: inv.config})
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: configuration: %v\n", err)
		return exitUsage
	}
	switch cmd {
	case "enroll":
		return a.enroll(ctx, cfg, inv, false)
	case "claim-code":
		return a.enroll(ctx, cfg, inv, true)
	case "rotate-key":
		return a.rotateKey(ctx, cfg, inv)
	case "status":
		return a.status(cfg, inv)
	case "selftest":
		return a.selftest(ctx, cfg, inv)
	}
	return a.run(ctx, cfg)
}

// parseFlags accepts one flag per configuration key plus --config and --json.
func parseFlags(cmd string, args []string) (*invocation, error) {
	fs := flag.NewFlagSet("netpulse-agent "+cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	names := map[string]string{}
	for _, k := range config.Keys {
		fs.String(k.Flag(), "", k.Help)
		names[k.Flag()] = k.Name
	}
	inv := &invocation{flags: map[string]string{}}
	fs.StringVar(&inv.config, "config", "", "configuration file")
	fs.BoolVar(&inv.json, "json", false, "machine readable output")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) {
		if name, ok := names[f.Name]; ok {
			inv.flags[name] = f.Value.String()
		}
	})
	return inv, nil
}

func (a *app) usage(w io.Writer) {
	fmt.Fprint(w, `NetPulse measurement agent

Usage: netpulse-agent [command] [flags]

Commands:
  run        operate the node: heartbeat, plan, measurements, uploads (default)
  enroll     register the node with the controller and print the claim code
  claim-code ask the controller for a fresh claim code (stop the agent first)
  rotate-key replace the node key with a new one (stop the agent first)
  status     print the local state: identity, node, plan, counters (--json)
  selftest   check configuration, permissions and reachability (--json)
  version    print the build (--json)
  service    install, uninstall, start or stop the Windows service
  help       print this text

Settings come from three places. A flag wins over the environment, the
environment wins over the file.

  --config FILE   env-style file with KEY=value lines (default `+config.DefaultFile+`, optional)

`)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  Environment\tFlag\t")
	for _, k := range config.Keys {
		fmt.Fprintf(tw, "  %s\t--%s\t%s\n", k.Env(), k.Flag(), k.Help)
	}
	tw.Flush()
	fmt.Fprint(w, `
Switches take a value: --paused=1. Keep the enrollment token out of the command
line where other users of the host can read it: use the file or the environment.
`)
}

func (a *app) printJSON(v any) int {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\n", err)
		return exitFailure
	}
	return exitOK
}

func (a *app) version(inv *invocation) int {
	keys, _ := protocol.ParseReleaseKeys(releaseKeys)
	keyIDs := make([]string, 0, len(keys))
	for _, k := range keys {
		keyIDs = append(keyIDs, protocol.KeyFingerprint(k))
	}
	if inv.json {
		return a.printJSON(map[string]any{
			"version": version, "commit": commit, "protocol": protocol.Version,
			"go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH,
			"release_keys": keyIDs,
		})
	}
	line := "netpulse-agent " + version
	if commit != "" {
		line += " (" + commit + ")"
	}
	fmt.Fprintf(a.stdout, "%s protocol %d %s %s/%s\n", line, protocol.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	return exitOK
}

func (a *app) logger(cfg *config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		// Nodes run in every time zone; their logs are read side by side.
		if a.Key == slog.TimeKey && len(groups) == 0 {
			a.Value = slog.TimeValue(a.Value.Time().UTC())
		}
		return a
	}}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(a.stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(a.stderr, opts))
}

func (a *app) openEngine(cfg *config.Config, log *slog.Logger, upd engine.UpdateOptions) (*engine.Engine, int) {
	if err := cfg.RequireController(); err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\n", err)
		return nil, exitUsage
	}
	eng, err := engine.New(engine.Options{Config: cfg, Version: version, Commit: commit, Logger: log, Test: a.knobs, Update: upd})
	if errors.Is(err, state.ErrLocked) {
		fmt.Fprintf(a.stderr, "netpulse-agent: the state directory %s is in use: another agent process is running on it\n", cfg.StateDir)
		return nil, exitFailure
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\n", err)
		return nil, exitFailure
	}
	return eng, exitOK
}

func (a *app) run(ctx context.Context, cfg *config.Config) int {
	log := a.logger(cfg)
	if err := cfg.RequireController(); err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: %v\n", err)
		return exitUsage
	}
	keys, err := releaseKeyset(cfg)
	if err != nil {
		log.Error("a release key built into this binary is broken", "error", err.Error())
	}
	reason := a.updateReason(cfg, keys)
	if reason == "" {
		if code, ran := a.handOver(ctx, cfg, keys, a.argv, log); ran {
			return code
		}
	}
	upd := a.updateOptions(cfg, keys, reason, log)
	eng, code := a.openEngine(cfg, log, upd)
	if eng == nil {
		return code
	}
	local := limits.Resolve(cfg.Profile, cfg.Limits).Report()
	log.Info("netpulse-agent starting", "version", version, "commit", commit, "protocol", protocol.Version,
		"go", runtime.Version(), "os", runtime.GOOS, "arch", runtime.GOARCH,
		"controller", cfg.Controller.String(), "state_dir", cfg.StateDir, "config_file", cfg.File,
		"profile", string(cfg.Profile), "max_concurrent", local.MaxConcurrent, "max_rps", local.MaxRequestsPerSec,
		"key_fingerprint", eng.Identity().Fingerprint(), "auto_update", reason == "", "running_release_slot", upd.RunningSlot)
	switch {
	case a.netRawErr != nil:
		log.Warn("CAP_NET_RAW is permitted but could not be made effective, raw ICMP sockets stay unavailable", "error", a.netRawErr.Error())
	case a.netRawRaised:
		log.Info("CAP_NET_RAW made effective for raw ICMP sockets")
	}
	a.hardenProcess(log)
	if who, err := state.Exposed(cfg.StateDir); err == nil && len(who) > 0 {
		log.Warn("the state directory with the node key is open to other accounts", "state_dir", cfg.StateDir, "accounts", who)
	}
	if cfg.AllowInsecureController && cfg.Controller.Scheme == "http" {
		log.Warn("the controller is reached without TLS: the enrollment token and every plan travel in the clear. " +
			"For local tests, and for the built-in node of the server stack, whose network joins it to the server alone.")
	}
	err = eng.Run(ctx)
	if cerr := eng.Close(); cerr != nil {
		log.Error("closing the state directory", "error", cerr.Error())
	}
	if errors.Is(err, engine.ErrRestart) {
		log.Info("netpulse-agent stopped to start the staged release", "exit_status", update.ExitRestart)
		return update.ExitRestart
	}
	if err != nil {
		log.Error("netpulse-agent stopped", "error", err.Error())
		return exitFailure
	}
	log.Info("netpulse-agent stopped")
	return exitOK
}

type enrollReport struct {
	NodeID         string              `json:"node_id"`
	Name           string              `json:"name"`
	PublicID       string              `json:"public_id"`
	Status         protocol.NodeStatus `json:"status"`
	ClaimCode      string              `json:"claim_code,omitempty"`
	ClaimURL       string              `json:"claim_url,omitempty"`
	KeyFingerprint string              `json:"key_fingerprint"`
	Controller     string              `json:"controller"`
}

// enroll registers the node, or with renew asks the controller for a fresh
// claim code.
func (a *app) enroll(ctx context.Context, cfg *config.Config, inv *invocation, renew bool) int {
	eng, code := a.openEngine(cfg, a.logger(cfg), engine.UpdateOptions{})
	if eng == nil {
		return code
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	var st *state.State
	var err error
	if renew {
		st, err = eng.RenewClaimCode(ctx)
	} else {
		st, err = eng.Enroll(ctx)
	}
	cancel()
	if cerr := eng.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: enrollment failed: %v\n", err)
		return exitFailure
	}
	rep := enrollReport{
		NodeID: st.NodeID, Name: st.Name, PublicID: st.PublicID, Status: st.Status,
		ClaimCode: st.ClaimCode, ClaimURL: st.ClaimURL,
		KeyFingerprint: eng.Identity().Fingerprint(), Controller: st.Controller,
	}
	if inv.json {
		return a.printJSON(rep)
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Node\t%s\n", rep.Name)
	fmt.Fprintf(tw, "Node ID\t%s\n", rep.NodeID)
	fmt.Fprintf(tw, "Status\t%s\n", rep.Status)
	fmt.Fprintf(tw, "Key fingerprint\t%s\n", rep.KeyFingerprint)
	if rep.ClaimCode != "" {
		fmt.Fprintf(tw, "Claim code\t%s\n", rep.ClaimCode)
	}
	if rep.ClaimURL != "" {
		fmt.Fprintf(tw, "Claim URL\t%s\n", rep.ClaimURL)
	}
	if renew && rep.ClaimCode == "" {
		fmt.Fprintf(tw, "Claim code\tnone: the node already belongs to an account\n")
	}
	tw.Flush()
	return exitOK
}

type rotateReport struct {
	NodeID         string `json:"node_id"`
	OldFingerprint string `json:"old_key_fingerprint"`
	KeyFingerprint string `json:"key_fingerprint"`
	Controller     string `json:"controller"`
}

// rotateKey replaces the node key. The node keeps its ID, name and history;
// the old key is refused by the controller from then on.
func (a *app) rotateKey(ctx context.Context, cfg *config.Config, inv *invocation) int {
	eng, code := a.openEngine(cfg, a.logger(cfg), engine.UpdateOptions{})
	if eng == nil {
		return code
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	oldFP, newFP, err := eng.RotateKey(ctx)
	cancel()
	st := eng.Snapshot()
	if cerr := eng.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: key rotation failed, the node keeps its key: %v\n", err)
		return exitFailure
	}
	rep := rotateReport{NodeID: st.NodeID, OldFingerprint: oldFP, KeyFingerprint: newFP, Controller: st.Controller}
	if inv.json {
		return a.printJSON(rep)
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Node ID\t%s\n", rep.NodeID)
	fmt.Fprintf(tw, "Old key fingerprint\t%s (no longer accepted)\n", rep.OldFingerprint)
	fmt.Fprintf(tw, "Key fingerprint\t%s\n", rep.KeyFingerprint)
	tw.Flush()
	return exitOK
}
