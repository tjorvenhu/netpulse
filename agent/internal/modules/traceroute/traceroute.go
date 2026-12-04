// Package traceroute implements the path measurement module.
//
// Methods: ICMP echo, UDP and TCP, for IPv4 and IPv6. What is available
// depends on the operating system, see Capabilities:
//
//   - Linux: all three methods work without privileges. Probes are sent with a
//     limited hop limit on ordinary sockets, and the ICMP errors of the routers
//     are read from the socket error queue (IP_RECVERR, MSG_ERRQUEUE). ICMP
//     uses a datagram ICMP socket when net.ipv4.ping_group_range allows it and
//     a raw socket (CAP_NET_RAW) otherwise. TCP probes are ordinary connect()
//     calls; no packet is crafted.
//   - Windows: ICMP through the IP helper API (the mechanism tracert uses).
//     UDP and TCP are not available.
//   - Other systems: not available.
//
// # What is measured
//
// Per hop limit the module sends ProbesPerHop probes and records the distinct
// addresses that answered, the round trip times and the number of replies. A
// hop that stays silent is normal (routers rate-limit ICMP) and never a
// failure. The trace ends when the destination answers, when a router returns
// "destination unreachable", after MaxSilentHops silent hops in a row, or at
// MaxTTL.
//
// A run succeeds when the trace ran to one of these ends and at least one hop
// answered; Reached says whether the destination was among them. If the
// deadline cuts the trace short, the hops collected so far are reported with
// error class timeout, because a truncated path would otherwise look like a
// path change.
//
// # Paris traceroute
//
// With Paris set (the default) all probes of a run belong to one flow, so a
// per-flow load balancer sends them down one path: ICMP keeps identifier and
// checksum constant, UDP and TCP keep the five-tuple constant. Without it the
// flow varies per probe (ICMP checksum, UDP or TCP source port) and a hop may
// show several addresses. The destination port never varies.
//
// UDP and TCP in Paris mode probe one at a time, because with a constant
// five-tuple the kernel cannot tell which probe an ICMP error belongs to.
// For UDP this has a limit: an ICMP error that arrives after its own hop
// timeout is taken for the answer to the next probe, unless the router quoted
// the probe payload (then the sequence number in it is checked). TCP does not
// have that problem, every probe has its own socket.
//
// TCP probes wait at most 950 ms whatever HopTimeoutMs says: after a second
// the kernel would repeat the SYN, and the answer to the repetition would be
// taken for a slow answer to the probe.
//
// # Safety
//
// The destination passes the Guard before the first probe and again before
// every probe. Hop addresses are only recorded: nothing is ever sent to them,
// and the agent does no reverse lookups. At most MaxTTL times ProbesPerHop
// probes are sent, at least 20 ms apart.
package traceroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	methodICMP = "icmp"
	methodUDP  = "udp"
	methodTCP  = "tcp"

	defaultMaxTTL     = 30
	defaultProbes     = 2
	defaultHopTimeout = 1000 * time.Millisecond
	minHopTimeoutMs   = 50
	defaultMaxSilent  = 6
	defaultUDPPort    = 33434
	defaultTCPPort    = 80
	defaultTimeout    = 60 * time.Second
)

// Module is the traceroute measurement module.
type Module struct {
	// open replaces the platform prober. Tests only.
	open func(env *measure.Env, cfg config, dst netip.Addr) (prober, error)
}

func init() { measure.Register(&Module{}) }

// config is a validated task.
type config struct {
	method     string
	port       int // 0 for ICMP
	maxTTL     int
	probes     int
	hopTimeout time.Duration
	maxSilent  int
	paris      bool
	// icmpMode forces "datagram" or "raw" on Linux. Tests only.
	icmpMode string
}

func parse(target protocol.Target, raw []byte) (config, error) {
	var p protocol.TracerouteParams
	if err := modutil.DecodeParams(raw, &p); err != nil {
		return config{}, err
	}
	if err := modutil.CheckHostSyntax(target.Host); err != nil {
		return config{}, err
	}
	if err := modutil.CheckIPVersion(target.IPVersion); err != nil {
		return config{}, err
	}
	c := config{
		method:     p.Method,
		maxTTL:     p.MaxTTL,
		probes:     p.ProbesPerHop,
		hopTimeout: time.Duration(p.HopTimeoutMs) * time.Millisecond,
		maxSilent:  p.MaxSilentHops,
		paris:      true,
	}
	if p.Paris != nil {
		c.paris = *p.Paris
	}
	if c.method == "" {
		c.method = methodICMP
	}
	switch c.method {
	case methodICMP:
		// ICMP has no ports. A port on the target belongs to other
		// measurement types of the same registry entry and is ignored.
	case methodUDP, methodTCP:
		c.port = target.Port
		if c.port == 0 {
			c.port = defaultUDPPort
			if c.method == methodTCP {
				c.port = defaultTCPPort
			}
		}
		if c.port < 1 || c.port > 65535 {
			return config{}, fmt.Errorf("port %d out of range", c.port)
		}
		if !target.Anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeTraceroute], c.port) {
			return config{}, fmt.Errorf("port %d is not an allowed traceroute port", c.port)
		}
	default:
		return config{}, fmt.Errorf("method %q is not one of icmp, udp, tcp", p.Method)
	}

	if c.maxTTL == 0 {
		c.maxTTL = defaultMaxTTL
	}
	if c.maxTTL < 1 || c.maxTTL > protocol.TracerouteMaxTTL {
		return config{}, fmt.Errorf("max_ttl %d outside 1..%d", p.MaxTTL, protocol.TracerouteMaxTTL)
	}
	if c.probes == 0 {
		c.probes = defaultProbes
	}
	if c.probes < 1 || c.probes > protocol.TracerouteMaxProbes {
		return config{}, fmt.Errorf("probes_per_hop %d outside 1..%d", p.ProbesPerHop, protocol.TracerouteMaxProbes)
	}
	if p.HopTimeoutMs == 0 {
		c.hopTimeout = defaultHopTimeout
	} else if p.HopTimeoutMs < minHopTimeoutMs || p.HopTimeoutMs > protocol.TracerouteMaxHopMs {
		return config{}, fmt.Errorf("hop_timeout_ms %d outside %d..%d", p.HopTimeoutMs, minHopTimeoutMs, protocol.TracerouteMaxHopMs)
	}
	if c.maxSilent == 0 {
		c.maxSilent = defaultMaxSilent
	}
	if c.maxSilent < 1 || c.maxSilent > protocol.TracerouteMaxTTL {
		return config{}, fmt.Errorf("max_silent_hops %d outside 1..%d", p.MaxSilentHops, protocol.TracerouteMaxTTL)
	}
	return c, nil
}

// maxProbes is the hard bound on probes of one run.
func (c config) maxProbes() int { return c.maxTTL * c.probes }

// Type implements measure.Module.
func (*Module) Type() protocol.MeasurementType { return protocol.TypeTraceroute }

// Validate implements measure.Module.
func (*Module) Validate(target protocol.Target, params json.RawMessage) error {
	_, err := parse(target, params)
	return err
}

// Per-probe size estimates for Cost, IPv6 headers assumed.
const (
	costProbeBytes = 40 + 8 + echoPayloadLen // the largest probe: ICMPv6 echo
	costReplyBytes = 40 + 8 + 40 + 8 + echoPayloadLen
)

// Cost implements measure.Module. Packets is the hard upper bound of probes:
// MaxTTL times ProbesPerHop. Every probe is one packet.
func (*Module) Cost(target protocol.Target, params json.RawMessage) measure.Cost {
	c, err := parse(target, params)
	if err != nil {
		return measure.Cost{}
	}
	packets := c.maxProbes()
	return measure.Cost{Packets: packets, Bytes: int64(packets) * (costProbeBytes + costReplyBytes)}
}

// Caps describes which traceroute methods work on this host.
type Caps struct {
	ICMP, UDP, TCP bool
	// ICMPMode is how ICMP probes are sent: "datagram", "raw" or "iphlpapi".
	ICMPMode string
	// Missing maps each unavailable method ("icmp", "icmp_raw",
	// "icmp_datagram", "udp", "tcp") to the reason.
	Missing map[string]string
}

// Capabilities probes which methods work. It opens local sockets and sends
// nothing.
func Capabilities() Caps { return capabilities() }

// Available implements measure.Module. The module is available when at least
// one method works. The second value names the methods that do not and why;
// it is empty when everything works.
func (*Module) Available(context.Context, *measure.Env) (bool, string) {
	caps := Capabilities()
	var missing []string
	for _, method := range []string{methodICMP, methodUDP, methodTCP} {
		if reason, ok := caps.Missing[method]; ok {
			missing = append(missing, method+": "+reason)
		}
	}
	sort.Strings(missing)
	return caps.ICMP || caps.UDP || caps.TCP, strings.Join(missing, "; ")
}

// CapabilityDetails implements measure.CapabilityDetailer: which traceroute
// methods work on this host, so the controller only assigns those.
func (*Module) CapabilityDetails(context.Context, *measure.Env) map[string]measure.CapabilityDetail {
	caps := Capabilities()
	detail := func(ok bool, method string) measure.CapabilityDetail {
		if ok {
			return measure.CapabilityDetail{OK: true}
		}
		return measure.CapabilityDetail{Reason: caps.Missing[method]}
	}
	return map[string]measure.CapabilityDetail{
		"traceroute_icmp": detail(caps.ICMP, methodICMP),
		"traceroute_udp":  detail(caps.UDP, methodUDP),
		"traceroute_tcp":  detail(caps.TCP, methodTCP),
	}
}

// errUnsupported marks a method that does not work on this host.
type errUnsupported struct{ reason string }

func (e *errUnsupported) Error() string { return e.reason }

// Run implements measure.Module.
func (m *Module) Run(ctx context.Context, env *measure.Env, req measure.Request) (res protocol.Result) {
	start := time.Now()
	detail := &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{}}
	res.Traceroute = detail
	defer func() {
		if r := recover(); r != nil {
			modutil.Fail(&res, protocol.ErrInternal, "panic in traceroute module")
		}
		res.DurationMs = modutil.Ms(time.Since(start))
	}()

	cfg, err := parse(req.Target, req.Params)
	if err != nil {
		modutil.Fail(&res, protocol.ErrInvalidParams, err.Error())
		return res
	}
	detail.Method = cfg.method
	detail.Port = cfg.port
	detail.MaxTTL = cfg.maxTTL
	detail.ProbesPer = cfg.probes

	if env == nil || env.Guard == nil {
		modutil.Fail(&res, protocol.ErrInternal, "no guard configured")
		return res
	}
	if cfg.port != 0 {
		if err := env.Guard.CheckPort(protocol.TypeTraceroute, cfg.port, req.Target.Anchor); err != nil {
			modutil.Fail(&res, protocol.ErrBlockedByPolicy, err.Error())
			return res
		}
	}

	deadline := modutil.Budget(ctx, req.Timeout, defaultTimeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	dst, class, err := modutil.PickAddr(ctx, env, req.Target)
	if err != nil {
		modutil.Fail(&res, class, "resolve target: "+err.Error())
		return res
	}
	res.IPVersion = modutil.IPVersion(dst)
	res.ResolvedIP = dst.String()

	open := m.open
	if open == nil {
		open = openProber
	}
	p, err := open(env, cfg, dst)
	if err != nil {
		var unsupported *errUnsupported
		switch {
		case errors.As(err, &unsupported):
			modutil.Fail(&res, protocol.ErrUnsupported, err.Error())
		case netguard.IsBlocked(err):
			modutil.Fail(&res, protocol.ErrBlockedByPolicy, err.Error())
		default:
			modutil.Fail(&res, modutil.Classify(err, protocol.ErrInternal), "open socket: "+err.Error())
		}
		return res
	}
	out := trace(ctx, p, cfg, dst)
	res.BytesSent, res.BytesReceived = p.Counters()
	p.Close()

	maskHops(out.hops, func(a netip.Addr) string { return string(env.Guard.DisclosedClass(a)) })
	detail.Hops = out.hops
	if detail.Hops == nil {
		detail.Hops = []protocol.TracerouteHop{}
	}
	detail.Reached = out.reached
	detail.HopCount = hopCount(out.hops)
	detail.PathHash = pathHash(out.hops)

	switch {
	case out.sendErr != nil && netguard.IsBlocked(out.sendErr):
		modutil.Fail(&res, protocol.ErrBlockedByPolicy, out.sendErr.Error())
	case out.sendErr != nil:
		modutil.Fail(&res, modutil.Classify(out.sendErr, protocol.ErrLocalNetwork), "send probe: "+out.sendErr.Error())
	case out.truncated && !out.reached:
		modutil.Fail(&res, protocol.ErrTimeout, fmt.Sprintf("deadline reached after %d hops, path incomplete", len(out.hops)))
	case detail.HopCount == 0:
		modutil.Fail(&res, protocol.ErrNoICMPReply, fmt.Sprintf("no hop answered %d probes", out.probes))
	default:
		res.Success = true
	}
	return res
}
