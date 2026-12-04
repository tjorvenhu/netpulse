package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/limits"
	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/sysinfo"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	checkOK   = "ok"
	checkInfo = "info"
	checkWarn = "warn"
	checkFail = "fail"
)

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type selftestReport struct {
	Version      string                `json:"version"`
	Commit       string                `json:"commit,omitempty"`
	OK           bool                  `json:"ok"`
	Warnings     int                   `json:"warnings"`
	Checks       []check               `json:"checks"`
	Capabilities protocol.Capabilities `json:"capabilities"`
	Limits       protocol.LocalLimits  `json:"limits"`
}

func (r *selftestReport) add(name, status, detail string) {
	r.Checks = append(r.Checks, check{Name: name, Status: status, Detail: detail})
}

// Addresses the policy must refuse and must let through. Checking them sends
// nothing: it only asks the policy.
var (
	policyMustBlock = []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"224.0.0.1", "::1", "fe80::1", "fd00::1", "::ffff:10.0.0.1",
	}
	policyMustAllow = []string{"1.1.1.1", "2606:4700:4700::1111"}
)

func checkPolicy(cfg *config.Config, guard *netguard.Guard, rep *selftestReport) {
	var wrong []string
	for _, s := range policyMustBlock {
		addr := netip.MustParseAddr(s)
		exempt := slices.ContainsFunc(cfg.AllowPrivate, func(p netip.Prefix) bool { return p.Contains(addr.Unmap()) })
		if guard.CheckAddr(addr) == nil && !exempt {
			wrong = append(wrong, s+" is not refused")
		}
	}
	// No exemption opens the metadata services of cloud providers.
	for _, s := range []string{"169.254.169.254", "fd00:ec2::254", "100.100.100.200"} {
		if guard.CheckAddr(netip.MustParseAddr(s)) == nil {
			wrong = append(wrong, "the cloud metadata address "+s+" is reachable")
		}
	}
	for _, s := range policyMustAllow {
		if err := guard.CheckAddr(netip.MustParseAddr(s)); err != nil {
			wrong = append(wrong, s+" is refused: "+err.Error())
		}
	}
	switch {
	case len(wrong) > 0:
		rep.add("address_policy", checkFail, strings.Join(wrong, "; "))
	case len(cfg.AllowPrivate) > 0:
		loopback := ""
		if cfg.AllowLoopback {
			loopback = ", loopback included"
		}
		rep.add("address_policy", checkWarn, "exemptions are active for "+strings.Join(guard.PolicyOverrides(), ", ")+loopback+
			": for private measurement networks and tests only, the controller is told")
	default:
		rep.add("address_policy", checkOK, "private, loopback, link-local, multicast and metadata addresses are refused")
	}
}

func checkStateDir(cfg *config.Config, rep *selftestReport) {
	info, err := os.Stat(cfg.StateDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		rep.add("state_directory", checkWarn, cfg.StateDir+" does not exist yet, the first run creates it")
		rep.add("node_key", checkInfo, "not created yet")
		rep.add("enrollment", checkInfo, "not enrolled yet")
		return
	case err != nil:
		rep.add("state_directory", checkFail, err.Error())
		return
	case !info.IsDir():
		rep.add("state_directory", checkFail, cfg.StateDir+" is not a directory")
		return
	}
	probe, err := os.CreateTemp(cfg.StateDir, ".selftest-")
	if err != nil {
		rep.add("state_directory", checkFail, "not writable: "+err.Error())
	} else {
		probe.Close()
		os.Remove(probe.Name())
		rep.add("state_directory", checkOK, cfg.StateDir+" is writable")
	}
	if who, err := state.Exposed(cfg.StateDir); err == nil && len(who) > 0 {
		rep.add("state_permissions", checkWarn, "the node key is readable or changeable by "+strings.Join(who, ", ")+
			": run \"netpulse-agent service install\" as administrator, or restrict the directory to the agent's account, SYSTEM and Administrators")
	}
	store, err := state.OpenReadOnly(cfg.StateDir)
	if err != nil {
		rep.add("node_key", checkFail, err.Error())
		return
	}
	switch id, loose, err := store.LoadIdentity(); {
	case errors.Is(err, os.ErrNotExist):
		rep.add("node_key", checkInfo, "not created yet")
	case err != nil:
		rep.add("node_key", checkFail, err.Error())
	case loose:
		rep.add("node_key", checkWarn, "fingerprint "+id.Fingerprint()+", but the key file is readable by other users (the next run sets it to 0600)")
	default:
		rep.add("node_key", checkOK, "fingerprint "+id.Fingerprint())
	}
	st, err := store.LoadState()
	switch {
	case err != nil:
		rep.add("enrollment", checkFail, err.Error())
	case st.Revoked:
		rep.add("enrollment", checkFail, "this identity was revoked by the controller: "+st.RevokedReason)
	case st.NodeID == "":
		rep.add("enrollment", checkInfo, "not enrolled yet")
	case cfg.Controller != nil && st.Controller != cfg.Controller.String():
		rep.add("enrollment", checkWarn, "enrolled at "+st.Controller+" as "+st.Name+", the configuration names another controller: the next run enrolls again")
	default:
		rep.add("enrollment", checkOK, "enrolled as "+st.Name)
	}
}

func checkCapabilities(local limits.Local, caps protocol.Capabilities, unavailable map[protocol.MeasurementType]string, rep *selftestReport) {
	family := func(name string, ok bool) {
		switch {
		case ok:
			rep.add(name, checkOK, "")
		case caps.Missing[name] != "":
			rep.add(name, checkWarn, caps.Missing[name])
		default:
			rep.add(name, checkWarn, "not available")
		}
	}
	family("ipv4", caps.IPv4)
	family("ipv6", caps.IPv6)
	if !caps.IPv4 && !caps.IPv6 {
		rep.add("network", checkFail, "neither IPv4 nor IPv6 is usable")
	}
	for _, t := range protocol.AllTypes {
		name := "module_" + string(t)
		_, builtIn := measure.Lookup(t)
		allowed := len(local.AllowedTypes) == 0 || slices.Contains(local.AllowedTypes, t)
		switch reason, missing := unavailable[t]; {
		case !builtIn:
			rep.add(name, checkInfo, "not part of this build")
		case missing:
			rep.add(name, checkWarn, reason)
		case !allowed:
			rep.add(name, checkInfo, "available, switched off by "+config.Prefix+"ALLOWED_TYPES")
		case t == protocol.TypeThroughput && !local.AllowThroughput:
			rep.add(name, checkInfo, "available, off until "+config.Prefix+"ALLOW_THROUGHPUT=1")
		case t == protocol.TypePing:
			switch {
			case runtime.GOOS == "windows":
				rep.add(name, checkOK, "IP helper API of Windows (IcmpSendEcho2), no privileges needed")
			case caps.ICMPRaw && caps.ICMPDatagram:
				rep.add(name, checkOK, "unprivileged datagram sockets and raw sockets")
			case caps.ICMPRaw:
				rep.add(name, checkOK, "raw sockets")
			case caps.Missing["icmp_raw"] != "":
				rep.add(name, checkOK, "unprivileged datagram sockets; raw sockets: "+caps.Missing["icmp_raw"])
			default:
				rep.add(name, checkOK, "unprivileged datagram sockets")
			}
		default:
			rep.add(name, checkOK, "")
		}
	}
	if caps.TimeSource == "" || caps.TimeSource == "unknown" {
		rep.add("time_source", checkInfo, "no time synchronisation service recognised; timestamps are corrected against the controller")
	} else {
		rep.add("time_source", checkOK, caps.TimeSource)
	}
}

func tlsName(v uint16) string {
	if v == 0 {
		return "no TLS"
	}
	return tls.VersionName(v)
}

// checkController sends one unauthenticated HEAD request to the controller's
// base URL. Any HTTP answer proves name resolution, routing and TLS.
func checkController(ctx context.Context, cfg *config.Config, rep *selftestReport) {
	if cfg.Controller == nil {
		rep.add("controller", checkWarn, config.Prefix+"CONTROLLER is not set")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, cfg.Controller.String()+"/", nil)
	if err != nil {
		rep.add("controller", checkFail, err.Error())
		return
	}
	req.Header.Set("User-Agent", "netpulse-agent/"+version)
	hc := client.NewHTTPClient()
	defer hc.CloseIdleConnections()
	sent := time.Now()
	resp, err := hc.Do(req)
	received := time.Now()
	if err != nil {
		rep.add("controller", checkFail, "not reachable: "+err.Error())
		return
	}
	resp.Body.Close()
	var tlsVersion uint16
	if resp.TLS != nil {
		tlsVersion = resp.TLS.Version
	}
	detail := fmt.Sprintf("%s answered in %d ms (HTTP %d, %s)", cfg.Controller.Host, received.Sub(sent).Milliseconds(), resp.StatusCode, tlsName(tlsVersion))
	if cfg.Controller.Scheme == "http" {
		rep.add("controller", checkWarn, detail+": without TLS the enrollment token and every plan travel in the clear")
	} else {
		rep.add("controller", checkOK, detail)
	}
	date, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		rep.add("clock", checkInfo, "the controller sent no Date header to compare with")
		return
	}
	// The Date header has a resolution of one second.
	offset := date.Sub(sent.Add(received.Sub(sent) / 2)).Round(time.Second)
	switch {
	case offset.Abs() > protocol.MaxClockSkew:
		rep.add("clock", checkWarn, fmt.Sprintf("the host clock differs from the controller by %s. The agent corrects its timestamps, but the host clock should be synchronised", offset))
	default:
		rep.add("clock", checkOK, fmt.Sprintf("within %s of the controller", max(offset.Abs(), time.Second)))
	}
}

func (a *app) selftest(ctx context.Context, cfg *config.Config, inv *invocation) int {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rep := &selftestReport{Version: version, Commit: commit}
	local := limits.Resolve(cfg.Profile, cfg.Limits)
	rep.Limits = local.Report()

	source := "environment and flags"
	if cfg.File != "" {
		source = cfg.File + ", environment and flags"
	}
	rep.add("configuration", checkOK, "read from "+source+", profile "+string(local.Profile))
	checkStateDir(cfg, rep)

	guard := netguard.New(netguard.Options{AllowPrivate: cfg.AllowPrivate, AllowLoopback: cfg.AllowLoopback})
	checkPolicy(cfg, guard, rep)

	found := sysinfo.Discover(ctx, sysinfo.Deps{
		Env:     &measure.Env{Guard: guard, Logger: slog.New(slog.DiscardHandler), UserAgent: cfg.UserAgent(version), Now: time.Now, DNSReferenceZones: cfg.DNSReferenceZones},
		Modules: measure.All(), Controller: cfg.Controller, StateDir: cfg.StateDir, HasRoute: a.knobs.HasRoute,
	})
	rep.Capabilities = found.Capabilities
	checkCapabilities(local, found.Capabilities, found.Unavailable, rep)
	checkController(ctx, cfg, rep)

	rep.OK = true
	for _, c := range rep.Checks {
		switch c.Status {
		case checkFail:
			rep.OK = false
		case checkWarn:
			rep.Warnings++
		}
	}
	code := exitOK
	if !rep.OK {
		code = exitFailure
	}
	if inv.json {
		if c := a.printJSON(rep); c != exitOK {
			return c
		}
		return code
	}
	for _, c := range rep.Checks {
		line := fmt.Sprintf("[%-4s] %s", c.Status, c.Name)
		if c.Detail != "" {
			line += ": " + c.Detail
		}
		fmt.Fprintln(a.stdout, line)
	}
	switch {
	case !rep.OK:
		fmt.Fprintln(a.stdout, "Self-test failed.")
	case rep.Warnings > 0:
		fmt.Fprintf(a.stdout, "Self-test passed with %d warnings.\n", rep.Warnings)
	default:
		fmt.Fprintln(a.stdout, "Self-test passed.")
	}
	return code
}
