package traceroute

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

var testDst = netip.MustParseAddr("203.0.114.9")

// scripted is one reply the fake network produces for a probe.
type scripted struct {
	after time.Duration
	from  string
	kind  replyKind
	err   string
}

type sendRecord struct {
	ttl, seq int
	at       time.Time
}

type dueReply struct {
	due   time.Time
	reply probeReply
}

// fakeProber plays a network: respond says what comes back for a probe.
type fakeProber struct {
	sequential bool
	hideSeq    bool // replies carry seq -1, as with Paris UDP and TCP
	respond    func(ttl, seq int) []scripted
	failSendAt int // fail the n-th send (1-based), 0: never
	sendErr    error

	sends  []sendRecord
	queue  []dueReply
	closed bool
}

func (f *fakeProber) Sequential() bool { return f.sequential }
func (f *fakeProber) Close()           { f.closed = true }
func (f *fakeProber) Counters() (int64, int64) {
	return int64(len(f.sends)) * 60, 0
}

func (f *fakeProber) Send(ttl, seq int) (time.Time, error) {
	if f.failSendAt != 0 && len(f.sends)+1 == f.failSendAt {
		return time.Time{}, f.sendErr
	}
	now := time.Now()
	f.sends = append(f.sends, sendRecord{ttl, seq, now})
	for _, s := range f.respond(ttl, seq) {
		r := probeReply{seq: seq, from: netip.MustParseAddr(s.from), kind: s.kind, icmpErr: s.err}
		if f.hideSeq {
			r.seq = -1
		}
		f.queue = append(f.queue, dueReply{now.Add(s.after), r})
	}
	sort.SliceStable(f.queue, func(i, j int) bool { return f.queue[i].due.Before(f.queue[j].due) })
	return now, nil
}

func (f *fakeProber) Recv(ctx context.Context, deadline time.Time) (probeReply, bool) {
	wake := deadline
	if len(f.queue) > 0 && !f.queue[0].due.After(deadline) {
		wake = f.queue[0].due
	}
	if d := time.Until(wake); d > 0 {
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return probeReply{}, false
		case <-t.C:
		}
	}
	if len(f.queue) > 0 && !f.queue[0].due.After(deadline) && !f.queue[0].due.After(time.Now()) {
		r := f.queue[0].reply
		r.at = time.Now()
		f.queue = f.queue[1:]
		return r, true
	}
	return probeReply{}, false
}

// linearPath answers time exceeded from 198.18.0.<ttl> up to hop n-1 and
// from the destination at hop n.
func linearPath(n int) func(ttl, seq int) []scripted {
	return func(ttl, seq int) []scripted {
		if ttl >= n {
			return []scripted{{after: 2 * time.Millisecond, from: testDst.String(), kind: kindDestination}}
		}
		return []scripted{{after: time.Millisecond, from: netip.AddrFrom4([4]byte{198, 18, 0, byte(ttl)}).String()}}
	}
}

func testConfig() config {
	return config{method: methodICMP, maxTTL: 30, probes: 2, hopTimeout: 60 * time.Millisecond, maxSilent: 3, paris: true}
}

func hopAddrs(hops []protocol.TracerouteHop) []string {
	out := make([]string, len(hops))
	for i, h := range hops {
		out[i] = strings.Join(h.Addrs, ",")
		if len(h.Addrs) == 0 {
			out[i] = "*"
		}
	}
	return out
}

func TestTraceReachesDestination(t *testing.T) {
	for _, mode := range []struct {
		name                string
		sequential, hideSeq bool
	}{{"parallel", false, false}, {"sequential", true, false}, {"sequential without probe ids", true, true}} {
		t.Run(mode.name, func(t *testing.T) {
			p := &fakeProber{respond: linearPath(4), sequential: mode.sequential, hideSeq: mode.hideSeq}
			out := trace(context.Background(), p, testConfig(), testDst)
			if !out.reached || out.truncated || out.sendErr != nil {
				t.Fatalf("outcome %+v", out)
			}
			want := []string{"198.18.0.1", "198.18.0.2", "198.18.0.3", testDst.String()}
			if got := hopAddrs(out.hops); !slices.Equal(got, want) {
				t.Fatalf("hops %v, want %v", got, want)
			}
			for i, h := range out.hops {
				if h.TTL != i+1 || h.Replies != 2 || len(h.RTTsMs) != 2 || h.ICMPErr != "" {
					t.Errorf("hop %+v", h)
				}
				for _, rtt := range h.RTTsMs {
					if rtt < 0 || rtt > 50 {
						t.Errorf("hop %d: rtt %v ms", h.TTL, rtt)
					}
				}
			}
			if out.probes != 8 || len(p.sends) != 8 {
				t.Errorf("%d probes sent, want 8: the trace must stop at the destination", len(p.sends))
			}
			if hopCount(out.hops) != 4 {
				t.Errorf("hop count %d", hopCount(out.hops))
			}
		})
	}
}

func TestTraceSilentHops(t *testing.T) {
	// Hops 2 and 3 never answer, hop 5 is the destination.
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		if ttl == 2 || ttl == 3 {
			return nil
		}
		return linearPath(5)(ttl, seq)
	}}
	out := trace(context.Background(), p, testConfig(), testDst)
	want := []string{"198.18.0.1", "*", "*", "198.18.0.4", testDst.String()}
	if got := hopAddrs(out.hops); !slices.Equal(got, want) || !out.reached {
		t.Fatalf("hops %v reached=%v, want %v", got, out.reached, want)
	}
	if h := out.hops[1]; h.Replies != 0 || h.RTTsMs != nil || h.Addrs != nil {
		t.Errorf("silent hop %+v", h)
	}
}

func TestTraceStopsAfterSilentHops(t *testing.T) {
	// Nothing answers beyond hop 2.
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		if ttl > 2 {
			return nil
		}
		return linearPath(99)(ttl, seq)
	}}
	cfg := testConfig()
	out := trace(context.Background(), p, cfg, testDst)
	if out.reached || out.truncated {
		t.Fatalf("outcome %+v", out)
	}
	if len(out.hops) != 2+cfg.maxSilent {
		t.Fatalf("%d hops recorded, want %d (2 answering, %d silent)", len(out.hops), 2+cfg.maxSilent, cfg.maxSilent)
	}
	if hopCount(out.hops) != 2 {
		t.Errorf("hop count %d, want 2", hopCount(out.hops))
	}
	if len(p.sends) != (2+cfg.maxSilent)*cfg.probes {
		t.Errorf("%d probes", len(p.sends))
	}
}

func TestTraceSilentCounterResets(t *testing.T) {
	// Two silent hops, an answer, two silent hops, an answer: never three in a row.
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		if ttl%3 != 0 {
			return nil
		}
		return linearPath(9)(ttl, seq)
	}}
	out := trace(context.Background(), p, testConfig(), testDst)
	if !out.reached || len(out.hops) != 9 {
		t.Fatalf("reached=%v hops=%v", out.reached, hopAddrs(out.hops))
	}
}

func TestTraceMaxTTL(t *testing.T) {
	p := &fakeProber{respond: linearPath(99)}
	cfg := testConfig()
	cfg.maxTTL, cfg.probes = 7, 3
	out := trace(context.Background(), p, cfg, testDst)
	if out.reached || len(out.hops) != 7 || len(p.sends) != 21 {
		t.Fatalf("reached=%v hops=%d probes=%d", out.reached, len(out.hops), len(p.sends))
	}
	for _, s := range p.sends {
		if s.ttl < 1 || s.ttl > 7 {
			t.Fatalf("probe with hop limit %d", s.ttl)
		}
	}
}

func TestTraceProbeBoundAndPacing(t *testing.T) {
	// Worst case: nothing ever answers and every limit is at its maximum.
	p := &fakeProber{respond: func(int, int) []scripted { return nil }}
	cfg := config{method: methodICMP, maxTTL: protocol.TracerouteMaxTTL, probes: protocol.TracerouteMaxProbes,
		hopTimeout: time.Millisecond, maxSilent: protocol.TracerouteMaxTTL, paris: true}
	out := trace(context.Background(), p, cfg, testDst)
	if len(p.sends) != cfg.maxProbes() || out.probes != cfg.maxProbes() {
		t.Fatalf("%d probes sent, bound is %d", len(p.sends), cfg.maxProbes())
	}
	for i := 1; i < len(p.sends); i++ {
		if gap := p.sends[i].at.Sub(p.sends[i-1].at); gap < probeGap-5*time.Millisecond {
			t.Fatalf("probes %d and %d are %v apart, want at least %v", i-1, i, gap, probeGap)
		}
		if p.sends[i].seq != p.sends[i-1].seq+1 {
			t.Fatalf("sequence numbers are not consecutive")
		}
	}
}

func TestTraceECMP(t *testing.T) {
	// Hop 2 answers from a different router per probe.
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		if ttl == 2 {
			return []scripted{{after: time.Millisecond, from: netip.AddrFrom4([4]byte{198, 18, 2, byte(9 - seq%3)}).String()}}
		}
		return linearPath(3)(ttl, seq)
	}}
	cfg := testConfig()
	cfg.probes = 3
	out := trace(context.Background(), p, cfg, testDst)
	h := out.hops[1]
	if h.Replies != 3 || len(h.Addrs) != 3 || !slices.IsSorted(h.Addrs) {
		t.Fatalf("hop 2: %+v, want three distinct sorted addresses", h)
	}
}

func TestTraceUnreachable(t *testing.T) {
	t.Run("router refuses", func(t *testing.T) {
		p := &fakeProber{respond: func(ttl, seq int) []scripted {
			if ttl == 3 {
				return []scripted{{after: time.Millisecond, from: "198.18.0.3", kind: kindUnreachable, err: "admin_prohibited"}}
			}
			return linearPath(9)(ttl, seq)
		}}
		out := trace(context.Background(), p, testConfig(), testDst)
		if out.reached || len(out.hops) != 3 || out.hops[2].ICMPErr != "admin_prohibited" {
			t.Fatalf("reached=%v hops=%+v", out.reached, out.hops)
		}
		if len(p.sends) != 6 {
			t.Errorf("%d probes: the trace went on behind a router that refused", len(p.sends))
		}
	})
	t.Run("destination answers with an error", func(t *testing.T) {
		p := &fakeProber{respond: func(ttl, seq int) []scripted {
			if ttl == 2 {
				return []scripted{{after: time.Millisecond, from: testDst.String(), kind: kindUnreachable, err: "protocol_unreachable"}}
			}
			return linearPath(9)(ttl, seq)
		}}
		out := trace(context.Background(), p, testConfig(), testDst)
		if !out.reached || len(out.hops) != 2 || out.hops[1].ICMPErr != "protocol_unreachable" {
			t.Fatalf("reached=%v hops=%+v", out.reached, out.hops)
		}
	})
	t.Run("one error among normal replies does not end the path", func(t *testing.T) {
		p := &fakeProber{respond: func(ttl, seq int) []scripted {
			if ttl == 2 && seq%2 == 0 {
				return []scripted{{after: time.Millisecond, from: "198.18.0.2", kind: kindUnreachable, err: "host_unreachable"}}
			}
			return linearPath(4)(ttl, seq)
		}}
		out := trace(context.Background(), p, testConfig(), testDst)
		if !out.reached || len(out.hops) != 4 || out.hops[1].ICMPErr != "host_unreachable" {
			t.Fatalf("reached=%v hops=%+v", out.reached, out.hops)
		}
	})
}

func TestTraceLateAndForeignReplies(t *testing.T) {
	cfg := testConfig()
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		switch ttl {
		case 1:
			// Arrives while hop 2 is being probed.
			return []scripted{{after: cfg.hopTimeout + 30*time.Millisecond, from: "198.18.0.1"}}
		case 2:
			// A duplicate must not count twice.
			return []scripted{{after: time.Millisecond, from: "198.18.0.2"}, {after: 2 * time.Millisecond, from: "198.18.0.2"}}
		}
		return linearPath(3)(ttl, seq)
	}}
	out := trace(context.Background(), p, cfg, testDst)
	want := []string{"*", "198.18.0.2", testDst.String()}
	if got := hopAddrs(out.hops); !slices.Equal(got, want) {
		t.Fatalf("hops %v, want %v: a late reply was credited to the wrong hop", got, want)
	}
	if out.hops[1].Replies != 2 {
		t.Errorf("hop 2 has %d replies for 2 probes", out.hops[1].Replies)
	}
}

func TestTraceSequentialDropsStaleReply(t *testing.T) {
	// A sequential prober that can read the probe number from the reply
	// (UDP, when the router quotes the payload): the answer to hop 1 comes
	// too late and must not be taken for hop 2.
	cfg := testConfig()
	cfg.probes = 1
	p := &fakeProber{sequential: true, respond: func(ttl, seq int) []scripted {
		if ttl == 1 {
			return []scripted{{after: cfg.hopTimeout + 2*probeGap, from: "198.18.0.1"}}
		}
		if ttl == 2 {
			return nil
		}
		return linearPath(3)(ttl, seq)
	}}
	out := trace(context.Background(), p, cfg, testDst)
	if got := hopAddrs(out.hops); got[0] != "*" || got[1] != "*" {
		t.Fatalf("hops %v: the stale reply was used", got)
	}
}

func TestTraceDeadline(t *testing.T) {
	p := &fakeProber{respond: func(ttl, seq int) []scripted {
		if ttl > 2 {
			return nil
		}
		return linearPath(99)(ttl, seq)
	}}
	cfg := testConfig()
	cfg.hopTimeout = 500 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	out := trace(ctx, p, cfg, testDst)
	if elapsed := time.Since(start); elapsed > 450*time.Millisecond {
		t.Fatalf("returned after %v, deadline was 300 ms", elapsed)
	}
	if !out.truncated || out.reached {
		t.Fatalf("outcome %+v", out)
	}
	if got := hopAddrs(out.hops); !slices.Equal(got, []string{"198.18.0.1", "198.18.0.2"}) {
		t.Errorf("hops %v: the hop that was cut off must not be recorded as silent", got)
	}
}

func TestTraceSendError(t *testing.T) {
	boom := errors.New("network is unreachable")
	p := &fakeProber{respond: linearPath(9), failSendAt: 4, sendErr: boom}
	out := trace(context.Background(), p, testConfig(), testDst)
	if !errors.Is(out.sendErr, boom) || len(p.sends) != 3 {
		t.Fatalf("send error %v after %d probes", out.sendErr, len(p.sends))
	}
	if len(out.hops) != 2 {
		t.Errorf("hops %v", hopAddrs(out.hops))
	}
}

// TestMaskHops: addresses that are not global leave the node as their class
// only. The replies stay, so the hop still counts as answered, and the path
// hash does not carry the address either.
func TestMaskHops(t *testing.T) {
	g := netguard.New(netguard.Options{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("10.9.0.0/16")}})
	classify := func(a netip.Addr) string { return string(g.DisclosedClass(a)) }
	hops := []protocol.TracerouteHop{
		{TTL: 1, Addrs: []string{"192.168.178.1"}, Replies: 3, RTTsMs: []float64{0.4, 0.5, 0.6}},
		{TTL: 2, Addrs: []string{"100.64.12.1", "fd00::1"}, Replies: 2, RTTsMs: []float64{8, 9}},
		{TTL: 3},
		{TTL: 4, Addrs: []string{"10.9.1.1", "198.51.100.7"}, Replies: 2, RTTsMs: []float64{11, 12}},
		{TTL: 5, Addrs: []string{"203.0.113.9"}, Replies: 1, RTTsMs: []float64{14}},
		{TTL: 6, Addrs: []string{"93.184.216.34"}, Replies: 1, RTTsMs: []float64{15}},
	}
	maskHops(hops, classify)
	want := []struct {
		addrs, masked []string
	}{
		{nil, []string{"private"}},
		{nil, []string{"cgnat", "unique_local"}},
		{nil, nil},
		// The operator's exemption is a private measurement network: it is
		// reported. Documentation ranges are not global addresses.
		{[]string{"10.9.1.1"}, []string{"documentation"}},
		{nil, []string{"documentation"}},
		{[]string{"93.184.216.34"}, nil},
	}
	for i, w := range want {
		h := hops[i]
		if !slices.Equal(h.Addrs, w.addrs) || !slices.Equal(h.Masked, w.masked) {
			t.Errorf("hop %d: addrs %v masked %v, want %v %v", h.TTL, h.Addrs, h.Masked, w.addrs, w.masked)
		}
	}
	if hops[0].Replies != 3 || len(hops[0].RTTsMs) != 3 || hopCount(hops) != 6 {
		t.Errorf("replies of a masked hop lost: %+v, hop count %d", hops[0], hopCount(hops))
	}

	// Two LANs with different router addresses give the same hash: the
	// hash is over the class. A masked hop is not a silent one.
	other := []protocol.TracerouteHop{{TTL: 1, Addrs: []string{"192.168.0.1"}, Replies: 1}, {TTL: 2, Addrs: []string{"93.184.216.34"}, Replies: 1}}
	mine := []protocol.TracerouteHop{{TTL: 1, Addrs: []string{"10.0.0.1"}, Replies: 1}, {TTL: 2, Addrs: []string{"93.184.216.34"}, Replies: 1}}
	silent := []protocol.TracerouteHop{{TTL: 1}, {TTL: 2, Addrs: []string{"93.184.216.34"}, Replies: 1}}
	maskHops(other, classify)
	maskHops(mine, classify)
	if pathHash(other) != pathHash(mine) || pathHash(mine) == pathHash(silent) {
		t.Errorf("hashes: %s %s %s", pathHash(other), pathHash(mine), pathHash(silent))
	}
	if onlyMasked := []protocol.TracerouteHop{{TTL: 1, Masked: []string{"private"}, Replies: 1}}; pathHash(onlyMasked) == "" {
		t.Error("a path of masked hops has no hash")
	}
}

func TestPathHash(t *testing.T) {
	hop := func(ttl int, addrs ...string) protocol.TracerouteHop {
		return protocol.TracerouteHop{TTL: ttl, Addrs: addrs, Replies: len(addrs)}
	}
	base := []protocol.TracerouteHop{hop(1, "192.0.2.1"), hop(2), hop(3, "192.0.2.3", "192.0.2.4"), hop(4, "198.51.100.9")}
	h := pathHash(base)
	if len(h) != 32 || strings.Trim(h, "0123456789abcdef") != "" {
		t.Fatalf("hash %q is not 32 hex characters", h)
	}
	// The value is part of the stored data: it must never change.
	if h != "9bac77875e49ff0b3e424f1820a2d1ba" {
		t.Errorf("hash %q changed", h)
	}
	same := map[string][]protocol.TracerouteHop{
		"repeat":                       base,
		"ecmp order":                   {hop(1, "192.0.2.1"), hop(2), hop(3, "192.0.2.4", "192.0.2.3"), hop(4, "198.51.100.9")},
		"silent hops after the end":    append(slices.Clone(base), hop(5), hop(6), hop(7)),
		"rtts and reply counts differ": {{TTL: 1, Addrs: []string{"192.0.2.1"}, Replies: 3, RTTsMs: []float64{1, 2, 3}}, hop(2), hop(3, "192.0.2.3", "192.0.2.4"), hop(4, "198.51.100.9")},
	}
	for name, hops := range same {
		if got := pathHash(hops); got != h {
			t.Errorf("%s: hash %q, want %q", name, got, h)
		}
	}
	different := map[string][]protocol.TracerouteHop{
		"other router":                  {hop(1, "192.0.2.1"), hop(2), hop(3, "192.0.2.3", "192.0.2.4"), hop(4, "198.51.100.10")},
		"silent hop answers":            {hop(1, "192.0.2.1"), hop(2, "192.0.2.2"), hop(3, "192.0.2.3", "192.0.2.4"), hop(4, "198.51.100.9")},
		"silent hop missing":            {hop(1, "192.0.2.1"), hop(3, "192.0.2.3", "192.0.2.4"), hop(4, "198.51.100.9")},
		"hops swapped":                  {hop(1, "192.0.2.3", "192.0.2.4"), hop(2), hop(3, "192.0.2.1"), hop(4, "198.51.100.9")},
		"one ecmp responder less":       {hop(1, "192.0.2.1"), hop(2), hop(3, "192.0.2.3"), hop(4, "198.51.100.9")},
		"shorter":                       base[:3],
		"address moved to the next hop": {hop(1, "192.0.2.1"), hop(2), hop(3, "192.0.2.3"), hop(4, "192.0.2.4"), hop(5, "198.51.100.9")},
	}
	seen := map[string]string{h: "base"}
	for name, hops := range different {
		got := pathHash(hops)
		if prev, dup := seen[got]; dup {
			t.Errorf("%s: same hash as %s", name, prev)
		}
		seen[got] = name
	}
	if pathHash(nil) != "" || pathHash([]protocol.TracerouteHop{hop(1), hop(2)}) != "" {
		t.Error("a path without any responder must have no hash")
	}
}

// --- module level, with the fake prober ------------------------------------

func fakeModule(p *fakeProber, opened *int) *Module {
	return &Module{open: func(*measure.Env, config, netip.Addr) (prober, error) {
		if opened != nil {
			*opened++
		}
		return p, nil
	}}
}

func publicEnv() *measure.Env {
	return &measure.Env{Guard: netguard.New(netguard.Options{}), HasIPv4: true, HasIPv6: true, Now: time.Now}
}

func runModule(t *testing.T, m *Module, env *measure.Env, target protocol.Target, p protocol.TracerouteParams, timeout time.Duration) protocol.Result {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := m.Run(ctx, env, measure.Request{Target: target, Params: raw, Timeout: timeout})
	if res.Traceroute == nil || res.Traceroute.Hops == nil {
		t.Fatal("result without traceroute detail or with nil hops")
	}
	if res.Success != (res.ErrorClass == protocol.ErrNone) {
		t.Fatalf("success=%v with class %q", res.Success, res.ErrorClass)
	}
	if len(res.ErrorDetail) > 200 {
		t.Fatalf("error detail has %d characters", len(res.ErrorDetail))
	}
	return res
}

func TestRunResult(t *testing.T) {
	// 203.0.114.9 is ordinary public space, so the unmodified Guard accepts it.
	target := protocol.Target{ID: "tr1", Host: testDst.String()}
	fast := protocol.TracerouteParams{HopTimeoutMs: 60, MaxSilentHops: 2}

	t.Run("reached", func(t *testing.T) {
		p := &fakeProber{respond: linearPath(5)}
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, fast, 10*time.Second)
		if !res.Success {
			t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
		}
		d := res.Traceroute
		if !d.Reached || d.HopCount != 5 || len(d.Hops) != 5 || d.Method != "icmp" || d.Port != 0 ||
			d.MaxTTL != defaultMaxTTL || d.ProbesPer != defaultProbes || len(d.PathHash) != 32 {
			t.Errorf("detail %+v", d)
		}
		if res.IPVersion != 4 || res.ResolvedIP != testDst.String() || res.BytesSent != 600 {
			t.Errorf("ip version %d resolved %q bytes sent %d", res.IPVersion, res.ResolvedIP, res.BytesSent)
		}
		if !p.closed {
			t.Error("prober not closed")
		}
	})

	t.Run("destination silent is still a result", func(t *testing.T) {
		p := &fakeProber{respond: func(ttl, seq int) []scripted {
			if ttl > 3 {
				return nil
			}
			return linearPath(99)(ttl, seq)
		}}
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, fast, 10*time.Second)
		d := res.Traceroute
		if !res.Success || d.Reached || d.HopCount != 3 || len(d.Hops) != 5 {
			t.Fatalf("success=%v reached=%v hop count %d hops %d (%s)", res.Success, d.Reached, d.HopCount, len(d.Hops), res.ErrorDetail)
		}
	})

	t.Run("nothing answers", func(t *testing.T) {
		p := &fakeProber{respond: func(int, int) []scripted { return nil }}
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, fast, 10*time.Second)
		if res.ErrorClass != protocol.ErrNoICMPReply || res.Traceroute.PathHash != "" || res.Traceroute.HopCount != 0 {
			t.Fatalf("class %q hash %q", res.ErrorClass, res.Traceroute.PathHash)
		}
		if len(res.Traceroute.Hops) != 2 {
			t.Errorf("%d hops recorded, want the 2 silent ones", len(res.Traceroute.Hops))
		}
	})

	t.Run("deadline", func(t *testing.T) {
		p := &fakeProber{respond: func(ttl, seq int) []scripted {
			if ttl > 2 {
				return nil
			}
			return linearPath(99)(ttl, seq)
		}}
		start := time.Now()
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, protocol.TracerouteParams{HopTimeoutMs: 3000}, 400*time.Millisecond)
		if res.ErrorClass != protocol.ErrTimeout {
			t.Fatalf("class %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
		}
		if time.Since(start) > time.Second {
			t.Errorf("deadline not honored: %v", time.Since(start))
		}
		// The partial path is reported with the failure.
		if res.Traceroute.HopCount != 2 || len(res.Traceroute.Hops) != 2 {
			t.Errorf("partial path lost: %+v", res.Traceroute)
		}
	})

	t.Run("send error", func(t *testing.T) {
		p := &fakeProber{respond: linearPath(9), failSendAt: 1, sendErr: errors.New("sendto: operation not permitted")}
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, fast, 10*time.Second)
		if res.ErrorClass != protocol.ErrLocalNetwork || !strings.Contains(res.ErrorDetail, "send probe") {
			t.Fatalf("class %q (%s)", res.ErrorClass, res.ErrorDetail)
		}
	})

	t.Run("guard refuses in the middle of a run", func(t *testing.T) {
		p := &fakeProber{respond: linearPath(9), failSendAt: 3,
			sendErr: &netguard.BlockedError{Addr: testDst.String(), Reason: netguard.ReasonBlocklist}}
		res := runModule(t, fakeModule(p, nil), publicEnv(), target, fast, 10*time.Second)
		if res.ErrorClass != protocol.ErrBlockedByPolicy || len(p.sends) != 2 {
			t.Fatalf("class %q after %d probes", res.ErrorClass, len(p.sends))
		}
	})

	t.Run("method not available", func(t *testing.T) {
		m := &Module{open: func(*measure.Env, config, netip.Addr) (prober, error) {
			return nil, &errUnsupported{"tcp: not available here"}
		}}
		res := runModule(t, m, publicEnv(), target, protocol.TracerouteParams{Method: "tcp"}, time.Second)
		if res.ErrorClass != protocol.ErrUnsupported || !strings.Contains(res.ErrorDetail, "not available here") {
			t.Fatalf("class %q (%s)", res.ErrorClass, res.ErrorDetail)
		}
		if res.Traceroute.Method != "tcp" || res.Traceroute.Port != 80 {
			t.Errorf("detail %+v", res.Traceroute)
		}
	})

	t.Run("panic in a prober", func(t *testing.T) {
		m := &Module{open: func(*measure.Env, config, netip.Addr) (prober, error) { panic("boom") }}
		res := runModule(t, m, publicEnv(), target, fast, time.Second)
		if res.ErrorClass != protocol.ErrInternal {
			t.Fatalf("class %q", res.ErrorClass)
		}
	})
}

func TestBlockedDestinationSendsNothing(t *testing.T) {
	cases := []protocol.Target{
		{Host: "127.0.0.1"},
		{Host: "10.0.0.1"},
		{Host: "172.31.255.1"},
		{Host: "192.168.1.1"},
		{Host: "100.64.1.1"},
		{Host: "169.254.169.254"},
		{Host: "224.0.0.1"},
		{Host: "255.255.255.255"},
		{Host: "0.0.0.0"},
		{Host: "::1"},
		{Host: "fe80::1"},
		{Host: "fc00::1"},
		{Host: "ff02::1"},
		{Host: "::ffff:10.0.0.1"},
		{Host: "2002:0a00:0001::1"},
		{Host: "router.lan"},
		{Host: "localhost"},
	}
	for _, method := range []string{"icmp", "udp", "tcp"} {
		for _, target := range cases {
			t.Run(method+"/"+target.Host, func(t *testing.T) {
				opened := 0
				p := &fakeProber{respond: linearPath(3)}
				res := runModule(t, fakeModule(p, &opened), publicEnv(), target, protocol.TracerouteParams{Method: method}, time.Second)
				if res.ErrorClass != protocol.ErrBlockedByPolicy {
					t.Fatalf("class %q (%s), want blocked_by_policy", res.ErrorClass, res.ErrorDetail)
				}
				if opened != 0 || len(p.sends) != 0 || res.BytesSent != 0 {
					t.Errorf("sockets opened %d, probes %d, bytes %d", opened, len(p.sends), res.BytesSent)
				}
			})
		}
	}

	// The platform prober refuses as well, independent of Run.
	t.Run("platform prober", func(t *testing.T) {
		for _, method := range []string{"icmp", "udp", "tcp"} {
			cfg := testConfig()
			cfg.method, cfg.port = method, 33434
			p, err := openProber(publicEnv(), cfg, netip.MustParseAddr("10.0.0.1"))
			if p != nil {
				p.Close()
			}
			var unsupported *errUnsupported
			if !netguard.IsBlocked(err) && !errors.As(err, &unsupported) {
				t.Errorf("%s: openProber to a private address: %v", method, err)
			}
		}
	})
}

func TestValidate(t *testing.T) {
	m := &Module{}
	host := protocol.Target{Host: "one.one.one.one"}
	valid := []struct {
		name   string
		target protocol.Target
		params string
		want   config
	}{
		{"defaults", host, ``, config{method: "icmp", maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"icmp ignores the target port", protocol.Target{Host: "1.1.1.1", Port: 8443}, `{}`, config{method: "icmp", maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"udp default port", host, `{"method":"udp"}`, config{method: "udp", port: 33434, maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"tcp default port", host, `{"method":"tcp"}`, config{method: "tcp", port: 80, maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"tcp 443", protocol.Target{Host: "1.1.1.1", Port: 443}, `{"method":"tcp"}`, config{method: "tcp", port: 443, maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"udp 53", protocol.Target{Host: "1.1.1.1", Port: 53}, `{"method":"udp"}`, config{method: "udp", port: 53, maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
		{"maxima", host, `{"max_ttl":40,"probes_per_hop":3,"hop_timeout_ms":3000,"max_silent_hops":40,"paris":false}`, config{method: "icmp", maxTTL: 40, probes: 3, hopTimeout: 3 * time.Second, maxSilent: 40}},
		{"minima", host, `{"max_ttl":1,"probes_per_hop":1,"hop_timeout_ms":50,"max_silent_hops":1,"paris":true}`, config{method: "icmp", maxTTL: 1, probes: 1, hopTimeout: 50 * time.Millisecond, maxSilent: 1, paris: true}},
		{"anchor port", protocol.Target{Host: "198.51.100.1", Port: 4000, Anchor: true}, `{"method":"udp"}`, config{method: "udp", port: 4000, maxTTL: 30, probes: 2, hopTimeout: time.Second, maxSilent: 6, paris: true}},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err != nil {
				t.Fatalf("rejected: %v", err)
			}
			got, _ := parse(tc.target, []byte(tc.params))
			if got != tc.want {
				t.Errorf("config %+v, want %+v", got, tc.want)
			}
		})
	}
	invalid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"unknown method", host, `{"method":"sctp"}`},
		{"method upper case", host, `{"method":"ICMP"}`},
		{"max ttl too high", host, `{"max_ttl":41}`},
		{"max ttl negative", host, `{"max_ttl":-1}`},
		{"too many probes", host, `{"probes_per_hop":4}`},
		{"negative probes", host, `{"probes_per_hop":-2}`},
		{"hop timeout too long", host, `{"hop_timeout_ms":3001}`},
		{"hop timeout too short", host, `{"hop_timeout_ms":5}`},
		{"hop timeout negative", host, `{"hop_timeout_ms":-1}`},
		{"silent hops negative", host, `{"max_silent_hops":-1}`},
		{"silent hops too many", host, `{"max_silent_hops":41}`},
		{"unknown field", host, `{"first_ttl":5}`},
		{"source address", host, `{"source":"10.0.0.1"}`},
		{"wrong type", host, `{"max_ttl":"30"}`},
		{"paris as number", host, `{"paris":1}`},
		{"udp port not allowed", protocol.Target{Host: "1.1.1.1", Port: 161}, `{"method":"udp"}`},
		{"tcp port not allowed", protocol.Target{Host: "1.1.1.1", Port: 22}, `{"method":"tcp"}`},
		{"tcp port out of range", protocol.Target{Host: "1.1.1.1", Port: 65536, Anchor: true}, `{"method":"tcp"}`},
		{"empty host", protocol.Target{}, `{}`},
		{"host with slash", protocol.Target{Host: "1.1.1.0/24"}, `{}`},
		{"ip version", protocol.Target{Host: "1.1.1.1", IPVersion: 8}, `{}`},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err == nil {
				t.Fatal("accepted")
			}
			opened := 0
			res := fakeModule(&fakeProber{respond: linearPath(2)}, &opened).Run(context.Background(), publicEnv(),
				measure.Request{Target: tc.target, Params: json.RawMessage(tc.params), Timeout: time.Second})
			if res.ErrorClass != protocol.ErrInvalidParams || res.Traceroute == nil || opened != 0 {
				t.Errorf("run: class %q, sockets opened %d", res.ErrorClass, opened)
			}
		})
	}
}

func TestCost(t *testing.T) {
	m := &Module{}
	host := protocol.Target{Host: "one.one.one.one"}
	cases := []struct {
		params  string
		packets int
	}{
		{``, 60},
		{`{"max_ttl":40,"probes_per_hop":3}`, 120},
		{`{"max_ttl":10,"probes_per_hop":1}`, 10},
		{`{"method":"udp","max_ttl":40,"probes_per_hop":3}`, 120},
		{`{"method":"tcp","max_ttl":40,"probes_per_hop":3}`, 120},
		{`{"method":"tcp","max_ttl":40,"probes_per_hop":3,"hop_timeout_ms":3000}`, 120},
	}
	for _, tc := range cases {
		c := m.Cost(host, json.RawMessage(tc.params))
		if c.Packets != tc.packets || c.Bytes != int64(tc.packets)*(costProbeBytes+costReplyBytes) {
			t.Errorf("%s: cost %+v, want %d packets", tc.params, c, tc.packets)
		}
	}
	if c := m.Cost(host, json.RawMessage(`{"max_ttl":500}`)); c != (measure.Cost{}) {
		t.Errorf("cost of invalid params: %+v", c)
	}
}

func TestRegisteredAndAvailable(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeTraceroute)
	if !ok || m.Type() != protocol.TypeTraceroute {
		t.Fatal("traceroute module is not registered")
	}
	caps := Capabilities()
	available, reason := m.Available(context.Background(), publicEnv())
	t.Logf("capabilities: icmp=%v (%s) udp=%v tcp=%v missing=%v", caps.ICMP, caps.ICMPMode, caps.UDP, caps.TCP, caps.Missing)
	t.Logf("available=%v reason=%q", available, reason)
	if available != (caps.ICMP || caps.UDP || caps.TCP) {
		t.Errorf("available=%v does not follow the capabilities", available)
	}
	for method, works := range map[string]bool{"icmp": caps.ICMP, "udp": caps.UDP, "tcp": caps.TCP} {
		_, missing := caps.Missing[method]
		if works == missing {
			t.Errorf("%s: works=%v but listed as missing=%v", method, works, missing)
		}
		if !works && !strings.Contains(reason, method+": ") {
			t.Errorf("reason %q does not explain why %s is unavailable", reason, method)
		}
	}
	if caps.ICMP && caps.UDP && caps.TCP && reason != "" {
		t.Errorf("everything works but reason is %q", reason)
	}
}
