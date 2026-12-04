//go:build windows

package traceroute

import (
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/agent/internal/winicmp"
)

// On Windows the IP helper API sends ICMP echo requests with a chosen hop
// limit and returns the address of the router that answered, without any
// privilege (package winicmp). It is what tracert uses. The API builds the
// ICMP header itself, so identifier, sequence number and checksum are not
// under the module's control: Paris mode cannot be honored here, and UDP and
// TCP probes have no equivalent.

type winProber struct {
	guard   *netguard.Guard
	dst     netip.Addr
	cfg     config
	payload []byte
	replies chan probeReply

	sent, received atomic.Int64
}

func openProber(env *measure.Env, cfg config, dst netip.Addr) (prober, error) {
	if cfg.method != methodICMP {
		return nil, &errUnsupported{cfg.method + ": " + noPortProbes}
	}
	if err := env.Guard.CheckAddr(dst); err != nil {
		return nil, err
	}
	if err := winicmp.Available(dst.Is6()); err != nil {
		return nil, &errUnsupported{"icmp: IP helper API not usable: " + err.Error()}
	}

	payload := make([]byte, echoPayloadLen)
	if _, err := rand.Read(payload[:4]); err != nil {
		return nil, errors.New("no random source")
	}
	copy(payload[4:], "netpulse traceroute")
	return &winProber{
		guard: env.Guard, dst: dst, cfg: cfg, payload: payload,
		// Room for every probe of the run: a sender never blocks, even if
		// nobody reads any more.
		replies: make(chan probeReply, cfg.maxProbes()),
	}, nil
}

const noPortProbes = "not available on Windows, which offers no unprivileged way to read the ICMP errors for UDP or TCP probes"

func (p *winProber) Sequential() bool { return false }

func (p *winProber) Counters() (int64, int64) { return p.sent.Load(), p.received.Load() }

// Close returns at once. Probes still waiting for a reply end on their own
// within the hop timeout and release their handles.
func (p *winProber) Close() {}

func (p *winProber) Send(ttl, seq int) (time.Time, error) {
	if err := p.guard.CheckAddr(p.dst); err != nil {
		return time.Time{}, err
	}
	ipHeader := int64(20)
	if p.dst.Is6() {
		ipHeader = 40
	}
	p.sent.Add(ipHeader + 8 + int64(len(p.payload)))
	sentAt := time.Now()
	go func() {
		if r, ok := p.echo(ttl, seq); ok {
			p.received.Add(ipHeader + 8 + ipHeader + 8)
			p.replies <- r
		}
	}()
	return sentAt, nil
}

func (p *winProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	wait := time.Until(deadline)
	if wait <= 0 {
		select {
		case r := <-p.replies:
			return r, true
		default:
			return probeReply{}, false
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-p.replies:
		return r, true
	case <-timer.C:
	case <-ctx.Done():
	}
	return probeReply{}, false
}

// echo sends one echo request and blocks until the reply, an ICMP error or
// the hop timeout.
func (p *winProber) echo(ttl, seq int) (probeReply, bool) {
	r, err := winicmp.Echo(p.dst, ttl, p.payload, p.cfg.hopTimeout)
	received := time.Now()
	if err != nil || !r.Answered() {
		return probeReply{}, false // timeout or local failure
	}
	v6 := p.dst.Is6()
	reply := probeReply{seq: seq, from: r.From, at: received, rtt: r.RTT, hasRTT: true}
	switch r.Status {
	case winicmp.StatusSuccess:
		reply.kind = kindDestination
	case winicmp.StatusTTLExpiredTransit:
		reply.kind = kindTimeExceeded
	case winicmp.StatusDestNetUnreachable:
		reply.kind, reply.icmpErr = kindUnreachable, "net_unreachable"
		if v6 {
			reply.icmpErr = "no_route"
		}
	case winicmp.StatusDestHostUnreachable:
		reply.kind, reply.icmpErr = kindUnreachable, "host_unreachable"
	case winicmp.StatusDestProtUnreachable:
		reply.kind, reply.icmpErr = kindUnreachable, "protocol_unreachable"
		if v6 {
			reply.icmpErr = "admin_prohibited"
		}
	case winicmp.StatusDestPortUnreachable:
		reply.kind, reply.icmpErr = kindUnreachable, "port_unreachable"
	default:
		return probeReply{}, false
	}
	return reply, true
}

func capabilities() Caps {
	caps := Caps{Missing: map[string]string{
		methodUDP:       noPortProbes,
		methodTCP:       noPortProbes,
		"icmp_raw":      "not used on Windows",
		"icmp_datagram": "not used on Windows",
	}}
	if err := winicmp.Available(false); err != nil {
		caps.Missing[methodICMP] = "IP helper API not usable: " + err.Error()
		return caps
	}
	caps.ICMP, caps.ICMPMode = true, "iphlpapi"
	return caps
}
