package traceroute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/protocol"
)

// probeGap is the minimum time between two probes. With at most
// TracerouteMaxTTL * TracerouteMaxProbes probes per run this bounds the rate
// at 50 packets per second.
const probeGap = 20 * time.Millisecond

// probeReply is one answer to a probe.
type probeReply struct {
	// seq is the probe the reply belongs to, or -1 if the reply does not
	// say (sequential probers; the engine then has only one probe out).
	seq  int
	from netip.Addr
	kind replyKind
	// icmpErr names a destination unreachable error, see classifyICMP.
	icmpErr string
	// at is when the reply was read.
	at time.Time
	// rtt is set by probers that measure the round trip themselves.
	rtt    time.Duration
	hasRTT bool
}

// prober sends probes of one method to one destination and collects the
// replies. Implementations are platform specific.
type prober interface {
	// Send sends probe seq with the given hop limit and returns when it
	// was handed to the network.
	Send(ttl, seq int) (time.Time, error)
	// Recv returns the next reply, or ok=false when nothing arrived before
	// the deadline or the context ended.
	Recv(ctx context.Context, deadline time.Time) (reply probeReply, ok bool)
	// Sequential reports that replies cannot be matched to probes, so only
	// one probe may be outstanding at a time.
	Sequential() bool
	// Counters returns the estimated bytes sent and received.
	Counters() (sent, received int64)
	Close()
}

// outcome is what a trace produced.
type outcome struct {
	hops      []protocol.TracerouteHop
	reached   bool
	truncated bool  // the deadline or a cancellation cut the trace short
	sendErr   error // a probe could not be sent
	probes    int
}

type sentProbe struct {
	index  int // position within the hop
	sentAt time.Time
	done   bool
}

type hopReply struct {
	index int
	rtt   time.Duration
}

// trace runs the hop loop. It never sends more than cfg.maxTTL*cfg.probes
// probes and never contacts anything but dst: hop addresses are recorded
// only.
func trace(ctx context.Context, p prober, cfg config, dst netip.Addr) outcome {
	var out outcome
	var lastSend time.Time
	seq := 0
	silent := 0

	// pace waits until the next probe may be sent. It keeps receiving
	// meanwhile, so replies are timestamped when they arrive and not when
	// the pause ends.
	pace := func(deliver func(probeReply)) bool {
		next := lastSend.Add(probeGap)
		for time.Now().Before(next) {
			if r, ok := p.Recv(ctx, next); ok {
				deliver(r)
				continue
			}
			if ctx.Err() != nil {
				return false
			}
			// Nothing to wait for (no probe out): just let the time pass.
			if wait := time.Until(next); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
				case <-timer.C:
				}
				timer.Stop()
			}
		}
		return ctx.Err() == nil
	}

	for ttl := 1; ttl <= cfg.maxTTL; ttl++ {
		hop := protocol.TracerouteHop{TTL: ttl}
		var (
			pending    = map[int]*sentProbe{}
			replies    []hopReply
			addrs      []netip.Addr
			errorsOnly = true // every reply was a destination unreachable
			fromDst    bool
			open       int
		)
		deliver := func(r probeReply) {
			var sp *sentProbe
			if r.seq < 0 {
				// Sequential prober: the reply can only belong to the
				// one probe that is out.
				for _, cand := range pending {
					if !cand.done {
						sp = cand
					}
				}
			} else {
				sp = pending[r.seq]
			}
			if sp == nil || sp.done || !r.from.IsValid() {
				return // late reply to an earlier hop, or nothing usable
			}
			sp.done = true
			open--
			rtt := r.rtt
			if !r.hasRTT {
				rtt = r.at.Sub(sp.sentAt)
			}
			replies = append(replies, hopReply{sp.index, max(rtt, 0)})
			from := r.from.Unmap().WithZone("")
			if !slices.Contains(addrs, from) {
				addrs = append(addrs, from)
			}
			switch r.kind {
			case kindDestination:
				fromDst = true
				errorsOnly = false
			case kindUnreachable:
				if hop.ICMPErr == "" {
					hop.ICMPErr = r.icmpErr
				}
				if from == dst {
					fromDst = true
				}
			default:
				errorsOnly = false
			}
		}
		send := func(index int) bool {
			if !pace(deliver) {
				out.truncated = true
				return false
			}
			seq++
			sentAt, err := p.Send(ttl, seq)
			if err != nil {
				out.sendErr = err
				return false
			}
			out.probes++
			lastSend = sentAt
			pending[seq] = &sentProbe{index: index, sentAt: sentAt}
			open++
			return true
		}
		collect := func(deadline time.Time) {
			for open > 0 {
				r, ok := p.Recv(ctx, deadline)
				if !ok {
					if ctx.Err() != nil {
						out.truncated = true
					}
					return
				}
				deliver(r)
			}
		}

		aborted := false
		if p.Sequential() {
			for i := 0; i < cfg.probes && !aborted; i++ {
				if !send(i) {
					aborted = true
					break
				}
				collect(lastSend.Add(cfg.hopTimeout))
				// A probe without reply stays unanswered; the next one
				// must not inherit a late reply.
				for _, sp := range pending {
					if !sp.done {
						sp.done = true
						open--
					}
				}
				aborted = out.truncated
			}
		} else {
			for i := 0; i < cfg.probes; i++ {
				if !send(i) {
					aborted = true
					break
				}
			}
			if !aborted {
				collect(lastSend.Add(cfg.hopTimeout))
				aborted = out.truncated
			}
		}

		if out.probes > 0 && (len(replies) > 0 || !aborted) {
			slices.SortFunc(replies, func(a, b hopReply) int { return a.index - b.index })
			for _, r := range replies {
				hop.RTTsMs = append(hop.RTTsMs, modutil.Ms(r.rtt))
			}
			hop.Replies = len(replies)
			slices.SortFunc(addrs, netip.Addr.Compare)
			for _, a := range addrs {
				hop.Addrs = append(hop.Addrs, a.String())
			}
			out.hops = append(out.hops, hop)
		}
		if fromDst {
			out.reached = true
			break
		}
		if aborted {
			break
		}
		if hop.Replies == 0 {
			silent++
			if silent >= cfg.maxSilent {
				break
			}
			continue
		}
		silent = 0
		if errorsOnly {
			// A router refused to forward. Nothing beyond it will answer.
			break
		}
	}
	return out
}

// silentHop stands for a hop without reply in the path hash.
const silentHop = "*"

// maskHops removes the addresses that must not leave the node: the first
// hops of a trace are the operator's own network and the provider's
// access network, and their private addresses map the operator's LAN.
// classify returns "" for an address that may be reported and its class
// otherwise. A masked responder keeps its replies and round trip times and
// is named by its class in Masked.
func maskHops(hops []protocol.TracerouteHop, classify func(netip.Addr) string) {
	for i := range hops {
		h := &hops[i]
		kept := h.Addrs[:0]
		var masked []string
		for _, s := range h.Addrs {
			a, err := netip.ParseAddr(s)
			if err != nil {
				continue
			}
			if class := classify(a); class != "" {
				masked = append(masked, class)
				continue
			}
			kept = append(kept, s)
		}
		if len(kept) == 0 {
			kept = nil
		}
		h.Addrs = kept
		if len(masked) > 0 {
			slices.Sort(masked)
			h.Masked = masked
		}
	}
}

// pathHash is a stable hash over the responding addresses in hop order.
// Silent hops inside the path count as a placeholder, silent hops at the end
// do not count at all: how many of them a trace collects depends on
// MaxSilentHops and on where it was cut off, not on the path. Several
// responders at one hop (ECMP) are hashed in sorted order. A masked
// responder counts by its class, so the hash does not carry its address.
//
// The result is the first 16 bytes of SHA-256 in hex, or "" if no hop
// answered.
func pathHash(hops []protocol.TracerouteHop) string {
	last := -1
	for i, h := range hops {
		if len(h.Addrs) > 0 || len(h.Masked) > 0 {
			last = i
		}
	}
	if last < 0 {
		return ""
	}
	parts := make([]string, 0, last+1)
	for _, h := range hops[:last+1] {
		if len(h.Addrs) == 0 && len(h.Masked) == 0 {
			parts = append(parts, silentHop)
			continue
		}
		addrs := slices.Clone(h.Addrs)
		for _, class := range h.Masked {
			addrs = append(addrs, "~"+class)
		}
		slices.Sort(addrs)
		parts = append(parts, strings.Join(addrs, ","))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:16])
}

// hopCount is the hop limit of the last hop that answered.
func hopCount(hops []protocol.TracerouteHop) int {
	n := 0
	for _, h := range hops {
		if h.Replies > 0 {
			n = h.TTL
		}
	}
	return n
}
