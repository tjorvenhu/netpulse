package intelligence

import (
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

var testNow = time.Date(2026, 11, 18, 12, 10, 0, 0, time.UTC)

func nodeID(i int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("018f0000-0000-7000-8000-%012d", i))
}

func tgtID(i int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("018f0000-0000-7000-9000-%012d", i))
}

// obs describes one node of a test: where it sits and what it saw.
type obs struct {
	asn       uint32
	cc        string
	prefix    string // empty: a /24 of its own
	trust     string // empty: trusted
	status    string // empty: online
	young     bool   // first result one hour ago
	unknown   bool   // not in the world
	total, ok uint64
	lq, lqOK  uint64
	latency   float64 // mean latency in the window, 0 for none
	ref       float64 // reference latency, 0 for unknown
	loss      float64 // mean loss in percent, negative for none
}

func build(nodes []obs) (Perspective, *World) {
	w := &World{Nodes: map[uuid.UUID]NodeInfo{}, Targets: map[uuid.UUID]TargetInfo{}, ASNames: map[uint32]string{}, Providers: map[string]string{}}
	p := Perspective{ByIPVersion: map[string]anomaly.Counts{}, Targets: map[uuid.UUID]anomaly.Counts{}}
	for i, o := range nodes {
		id := nodeID(i + 1)
		n := NodeObs{NodeID: id, ASN: o.asn, Country: o.cc, Total: o.total, OK: o.ok, LQTotal: o.lq, LQOK: o.lqOK, RefLatency: math.NaN()}
		if o.latency > 0 {
			n.LatencySum, n.LatencyCount = o.latency*10, 10
		}
		if o.ref > 0 {
			n.RefLatency = o.ref
		}
		if o.loss >= 0 {
			n.LossSum, n.LossCount = o.loss*10, 10
		}
		p.Nodes = append(p.Nodes, n)
		if o.unknown {
			continue
		}
		info := NodeInfo{ID: id, Name: fmt.Sprintf("node-%d", i+1), ASN: o.asn, Country: o.cc, Prefix24: o.prefix, Trust: "trusted", Status: "online",
			FirstResultAt: testNow.Add(-60 * 24 * time.Hour), RegisteredAt: testNow.Add(-61 * 24 * time.Hour)}
		if info.Prefix24 == "" {
			info.Prefix24 = fmt.Sprintf("198.51.%d.0", i+1)
		}
		if o.trust != "" {
			info.Trust = o.trust
		}
		if o.status != "" {
			info.Status = o.status
		}
		if o.young {
			info.FirstResultAt = testNow.Add(-time.Hour)
		}
		w.Nodes[id] = info
	}
	return p, w
}

// fine returns n healthy nodes, each in a network and country of its own.
func fine(n int, firstASN uint32) []obs {
	var out []obs
	for i := 0; i < n; i++ {
		out = append(out, obs{asn: firstASN + uint32(i), cc: fmt.Sprintf("C%d", i), total: 5, ok: 5, loss: -1})
	}
	return out
}

func TestAssessIndependenceFailures(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name        string
		nodes       []obs
		pattern     string
		affected    int
		weak        int
		asns        []uint32
		countries   []string
		observing   int
		share       float64
		singleNode  int // index + 1 into nodes
		singleASN   uint32
		dominantASN uint32
	}{
		{name: "nobody fails", nodes: fine(10, 1000), pattern: anomaly.PatternNone, observing: 10},
		{name: "one node fails everything",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternSingleNode, affected: 1, asns: []uint32{100}, countries: []string{"DE"}, observing: 10, share: 0.1,
			singleNode: 1, singleASN: 100, dominantASN: 100},
		{name: "three nodes of one network",
			nodes: append([]obs{{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 100, cc: "DE", total: 5, ok: 1, loss: -1},
				{asn: 100, cc: "AT", total: 5, ok: 2, loss: -1}}, fine(7, 1000)...),
			pattern: anomaly.PatternSingleASN, affected: 3, asns: []uint32{100}, countries: []string{"AT", "DE"}, observing: 10, share: 0.3,
			singleASN: 100, dominantASN: 100},
		// Two machines in one /24 are one perspective.
		{name: "two nodes in one /24 count once",
			nodes: append([]obs{{asn: 100, cc: "DE", prefix: "203.0.113.0", total: 5, ok: 0, loss: -1},
				{asn: 100, cc: "DE", prefix: "203.0.113.0", total: 5, ok: 0, loss: -1}}, fine(8, 1000)...),
			pattern: anomaly.PatternSingleNode, affected: 2, asns: []uint32{100}, countries: []string{"DE"}, observing: 10, share: 0.2,
			singleNode: 1, singleASN: 100, dominantASN: 100},
		{name: "three networks",
			nodes: append([]obs{{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 200, cc: "FR", total: 5, ok: 0, loss: -1},
				{asn: 300, cc: "DE", total: 5, ok: 1, loss: -1}}, fine(7, 1000)...),
			pattern: anomaly.PatternDistributed, affected: 3, asns: []uint32{100, 200, 300}, countries: []string{"DE", "FR"}, observing: 10, share: 0.3,
			dominantASN: 100},
		// Low trust nodes weigh a quarter and prove nothing on their own.
		{name: "only low trust nodes fail",
			nodes: append([]obs{{asn: 100, cc: "DE", trust: "reduced", total: 5, ok: 0, loss: -1},
				{asn: 200, cc: "FR", trust: "untrusted", total: 5, ok: 0, loss: -1}}, fine(8, 1000)...),
			pattern: anomaly.PatternWeakOnly, affected: 2, weak: 2, observing: 10, share: 0.5 / 8.5},
		{name: "a node in warm-up is a weak perspective",
			nodes:   append([]obs{{asn: 100, cc: "DE", young: true, total: 5, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternWeakOnly, affected: 1, weak: 1, observing: 10, share: 0.25 / 9.25},
		{name: "a quarantined node is a weak perspective",
			nodes:   append([]obs{{asn: 100, cc: "DE", status: "quarantined", total: 5, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternWeakOnly, affected: 1, weak: 1, observing: 10, share: 0.25 / 9.25},
		{name: "a node the control plane does not know is a weak perspective",
			nodes:   append([]obs{{asn: 100, cc: "DE", unknown: true, total: 5, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternWeakOnly, affected: 1, weak: 1, observing: 10, share: 0.25 / 9.25},
		// Most of the node's data is of low quality: all of it counts, at low weight.
		{name: "mostly low quality data",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 1, ok: 1, lq: 4, lqOK: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternWeakOnly, affected: 1, weak: 1, observing: 10, share: 0.25 / 9.25},
		{name: "a little low quality data is ignored",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 4, ok: 4, lq: 4, lqOK: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternNone, observing: 10},
		{name: "weak nodes do not dilute a trusted finding",
			nodes: append([]obs{{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 200, cc: "FR", total: 5, ok: 0, loss: -1},
				{asn: 300, cc: "US", trust: "reduced", total: 5, ok: 0, loss: -1}}, fine(7, 1000)...),
			pattern: anomaly.PatternDistributed, affected: 3, weak: 1, asns: []uint32{100, 200}, countries: []string{"DE", "FR"}, observing: 10,
			share: 2.25 / 9.25, dominantASN: 100},
		// One failure of five is 20 %: below node_affected_fail_rate.
		{name: "one failure of five",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 5, ok: 4, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternNone, observing: 10},
		// One failure of three is 33 %, but a single failure is not enough.
		{name: "one failure of three",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 3, ok: 2, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternNone, observing: 10},
		{name: "two failures of five",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 5, ok: 3, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternSingleNode, affected: 1, asns: []uint32{100}, countries: []string{"DE"}, observing: 10, share: 0.1,
			singleNode: 1, singleASN: 100, dominantASN: 100},
		{name: "two failures of ten",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 10, ok: 8, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternNone, observing: 10},
		{name: "the only measurement failed",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 1, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternSingleNode, affected: 1, asns: []uint32{100}, countries: []string{"DE"}, observing: 10, share: 0.1,
			singleNode: 1, singleASN: 100, dominantASN: 100},
		{name: "nodes without data do not observe",
			nodes:   append([]obs{{asn: 100, cc: "DE", total: 0, ok: 0, loss: -1}}, fine(9, 1000)...),
			pattern: anomaly.PatternNone, observing: 9},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, w := build(tc.nodes)
			a := AssessIndependence(p, w, ModeFailures, math.NaN(), nil, cfg, testNow)
			if a.Pattern != tc.pattern {
				t.Fatalf("pattern = %s, want %s (%+v)", a.Pattern, tc.pattern, a)
			}
			if a.NodesAffected != tc.affected || a.WeakNodesAffected != tc.weak || a.NodesObserving != tc.observing {
				t.Errorf("affected %d weak %d observing %d, want %d %d %d", a.NodesAffected, a.WeakNodesAffected, a.NodesObserving, tc.affected, tc.weak, tc.observing)
			}
			if !reflect.DeepEqual(a.AffectedASNs, tc.asns) || a.ASNsAffected != len(tc.asns) {
				t.Errorf("affected networks %v (%d), want %v", a.AffectedASNs, a.ASNsAffected, tc.asns)
			}
			if !reflect.DeepEqual(a.AffectedCountries, tc.countries) || a.CountriesAffected != len(tc.countries) {
				t.Errorf("affected countries %v (%d), want %v", a.AffectedCountries, a.CountriesAffected, tc.countries)
			}
			if !near(a.AffectedShare, tc.share, 1e-9) {
				t.Errorf("affected share = %v, want %v", a.AffectedShare, tc.share)
			}
			var single uuid.UUID
			if tc.singleNode > 0 {
				single = nodeID(tc.singleNode)
			}
			if a.SingleNode != single || a.SingleASN != tc.singleASN || a.DominantASN != tc.dominantASN {
				t.Errorf("single node %s single network %d dominant %d, want %s %d %d", a.SingleNode, a.SingleASN, a.DominantASN, single, tc.singleASN, tc.dominantASN)
			}
		})
	}
}

func TestAssessIndependenceUsesControlPlaneLocation(t *testing.T) {
	// The measurement rows carry the network and country of the node at the
	// time of the measurement. The control plane is the authority.
	p, w := build(append([]obs{{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 200, cc: "FR", total: 5, ok: 0, loss: -1}}, fine(8, 1000)...))
	p.Nodes[1].ASN, p.Nodes[1].Country = 100, "DE"
	a := AssessIndependence(p, w, ModeFailures, math.NaN(), nil, DefaultConfig(), testNow)
	if a.Pattern != anomaly.PatternDistributed || !reflect.DeepEqual(a.AffectedASNs, []uint32{100, 200}) || !reflect.DeepEqual(a.AffectedCountries, []string{"DE", "FR"}) {
		t.Errorf("pattern %s networks %v countries %v", a.Pattern, a.AffectedASNs, a.AffectedCountries)
	}
}

func TestAssessIndependenceTargets(t *testing.T) {
	cfg := DefaultConfig()
	p, w := build(append([]obs{{asn: 100, cc: "DE", total: 20, ok: 4, loss: -1}, {asn: 100, cc: "DE", total: 20, ok: 4, loss: -1}}, fine(3, 1000)...))
	for i, asn := range []uint32{15169, 15169, 13335, 0, 0, 32934} {
		w.Targets[tgtID(i+1)] = TargetInfo{ID: tgtID(i + 1), ASN: asn}
	}
	p.Targets = map[uuid.UUID]anomaly.Counts{
		tgtID(1): {Total: 10, Failed: 8},
		tgtID(2): {Total: 10, Failed: 8}, // same network as the first
		tgtID(3): {Total: 10, Failed: 8},
		tgtID(4): {Total: 10, Failed: 8}, // no network known: counts on its own
		tgtID(5): {Total: 10, Failed: 1}, // a single failure
		tgtID(6): {Total: 10, Failed: 8}, // fails everywhere, excluded
		tgtID(7): {Total: 10, Failed: 2}, // 20 %: below the rate
		tgtID(8): {Total: 0, Failed: 0},
	}
	a := AssessIndependence(p, w, ModeFailures, math.NaN(), map[uuid.UUID]bool{tgtID(6): true}, cfg, testNow)
	want := []string{tgtID(1).String(), tgtID(2).String(), tgtID(3).String(), tgtID(4).String()}
	if a.TargetsObserved != 8 || a.TargetsAffected != 4 || !reflect.DeepEqual(a.AffectedTargets, want) {
		t.Errorf("targets observed %d affected %d %v, want 8 4 %v", a.TargetsObserved, a.TargetsAffected, a.AffectedTargets, want)
	}
	if a.TargetNetworks != 3 {
		t.Errorf("target networks = %d, want 3 (two targets share AS15169)", a.TargetNetworks)
	}
}

func TestAssessIndependenceLatencyAndLoss(t *testing.T) {
	cfg := DefaultConfig()
	nodes := []obs{
		{asn: 100, cc: "DE", total: 5, ok: 5, latency: 30, ref: 20, loss: 8},   // +50 %, +10 ms; loss +7
		{asn: 200, cc: "FR", total: 5, ok: 5, latency: 27, ref: 20, loss: 6.5}, // +35 %, +7 ms; loss +5.5
		{asn: 300, cc: "US", total: 5, ok: 5, latency: 25, ref: 20, loss: 5},   // +25 %: below latency_min_rel; loss +4
		{asn: 400, cc: "GB", total: 5, ok: 5, latency: 8, ref: 4, loss: 1},     // +100 %, but only 4 ms
		{asn: 500, cc: "NL", total: 5, ok: 5, latency: 90, loss: 1},            // no reference: observes, cannot be affected
		{asn: 600, cc: "SE", total: 5, ok: 5, ref: 20, loss: -1},               // no latency and no loss value in the window
	}
	p, w := build(nodes)

	lat := AssessIndependence(p, w, ModeLatency, math.NaN(), nil, cfg, testNow)
	if lat.Pattern != anomaly.PatternDistributed || lat.NodesAffected != 2 || lat.NodesObserving != 5 || !reflect.DeepEqual(lat.AffectedASNs, []uint32{100, 200}) {
		t.Errorf("latency: pattern %s affected %d observing %d networks %v", lat.Pattern, lat.NodesAffected, lat.NodesObserving, lat.AffectedASNs)
	}
	if lat.DominantASN != 0 || lat.RestTotal != 0 || lat.OutsideStrong {
		t.Errorf("latency: the dominant network fields belong to failures only: %+v", lat)
	}

	loss := AssessIndependence(p, w, ModeLoss, 1, nil, cfg, testNow)
	if loss.Pattern != anomaly.PatternDistributed || loss.NodesAffected != 2 || loss.NodesObserving != 5 || !reflect.DeepEqual(loss.AffectedASNs, []uint32{100, 200}) {
		t.Errorf("loss: pattern %s affected %d observing %d networks %v", loss.Pattern, loss.NodesAffected, loss.NodesObserving, loss.AffectedASNs)
	}
	unknown := AssessIndependence(p, w, ModeLoss, math.NaN(), nil, cfg, testNow)
	if unknown.Pattern != anomaly.PatternNone || unknown.NodesObserving != 5 {
		t.Errorf("loss without a baseline: pattern %s observing %d", unknown.Pattern, unknown.NodesObserving)
	}
}

func TestBeyondDominant(t *testing.T) {
	cfg := DefaultConfig()
	dominant := []obs{
		{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 100, cc: "DE", total: 5, ok: 0, loss: -1},
		{asn: 100, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 100, cc: "AT", total: 5, ok: 0, loss: -1},
	}
	with := func(extra ...obs) []obs {
		out := append([]obs{}, dominant...)
		out = append(out, extra...)
		return append(out, fine(10, 1000)...)
	}
	var mild []obs
	for i := 0; i < 10; i++ {
		mild = append(mild, obs{asn: 2000 + uint32(i), cc: "FR", total: 5, ok: 3, loss: -1})
	}

	tests := []struct {
		name          string
		nodes         []obs
		bound         float64
		before, after string
		asnsAfter     int
		affectedAfter int
		strong        bool
		restTotal     uint64
		restOK        uint64
	}{
		// Two failures of five from one node elsewhere are everyday noise.
		{name: "a noise node outside does not make it a target problem",
			nodes: with(obs{asn: 200, cc: "FR", total: 5, ok: 3, loss: -1}), bound: 0.94,
			before: anomaly.PatternDistributed, after: anomaly.PatternSingleASN, asnsAfter: 1, affectedAfter: 4, restTotal: 55, restOK: 53},
		{name: "a node outside that fails clearly proves a second network",
			nodes: with(obs{asn: 200, cc: "FR", total: 5, ok: 1, loss: -1}), bound: 0.94,
			before: anomaly.PatternDistributed, after: anomaly.PatternDistributed, asnsAfter: 2, affectedAfter: 5, strong: true, restTotal: 55, restOK: 51},
		{name: "three failures of five are clear",
			nodes: with(obs{asn: 200, cc: "FR", total: 5, ok: 2, loss: -1}), bound: 0.94,
			before: anomaly.PatternDistributed, after: anomaly.PatternDistributed, asnsAfter: 2, affectedAfter: 5, strong: true, restTotal: 55, restOK: 52},
		// Three failures of ten is 30 %: affected, but below node_strong_fail_rate.
		{name: "three failures of ten are not",
			nodes: with(obs{asn: 200, cc: "FR", total: 10, ok: 7, loss: -1}), bound: 0.94,
			before: anomaly.PatternDistributed, after: anomaly.PatternSingleASN, asnsAfter: 1, affectedAfter: 4, restTotal: 60, restOK: 57},
		// No node outside is strong, but together they are below the bound beyond doubt.
		{name: "many mildly failing networks hold together",
			nodes: append(append([]obs{}, dominant...), mild...), bound: 0.94,
			before: anomaly.PatternDistributed, after: anomaly.PatternDistributed, asnsAfter: 11, affectedAfter: 14, restTotal: 50, restOK: 30},
		{name: "without a bound only a strong node counts",
			nodes: append(append([]obs{}, dominant...), mild...), bound: math.NaN(),
			before: anomaly.PatternDistributed, after: anomaly.PatternSingleASN, asnsAfter: 1, affectedAfter: 4, restTotal: 50, restOK: 30},
		{name: "one network stays one network",
			nodes: with(), bound: 0.94,
			before: anomaly.PatternSingleASN, after: anomaly.PatternSingleASN, asnsAfter: 1, affectedAfter: 4, restTotal: 50, restOK: 50},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, w := build(tc.nodes)
			a := AssessIndependence(p, w, ModeFailures, math.NaN(), nil, cfg, testNow)
			if a.Pattern != tc.before || a.DominantASN != 100 || a.OutsideStrong != tc.strong || a.RestTotal != tc.restTotal || a.RestOK != tc.restOK {
				t.Fatalf("before: pattern %s dominant %d strong %v rest %d/%d, want %s 100 %v %d/%d",
					a.Pattern, a.DominantASN, a.OutsideStrong, a.RestOK, a.RestTotal, tc.before, tc.strong, tc.restOK, tc.restTotal)
			}
			b := BeyondDominant(a, p, w, tc.bound, nil, cfg, testNow)
			if b.Pattern != tc.after || b.ASNsAffected != tc.asnsAfter || b.NodesAffected != tc.affectedAfter {
				t.Fatalf("after: pattern %s networks %d nodes %d, want %s %d %d", b.Pattern, b.ASNsAffected, b.NodesAffected, tc.after, tc.asnsAfter, tc.affectedAfter)
			}
			if b.NodesObserving != a.NodesObserving || b.ASNsObserving != a.ASNsObserving {
				t.Errorf("the observers must not change: %d/%d before, %d/%d after", a.NodesObserving, a.ASNsObserving, b.NodesObserving, b.ASNsObserving)
			}
			if tc.after == anomaly.PatternSingleASN && (b.SingleASN != 100 || !reflect.DeepEqual(b.AffectedASNs, []uint32{100})) {
				t.Errorf("single network %d %v, want AS100", b.SingleASN, b.AffectedASNs)
			}
		})
	}
}

func TestDominantNetworkTie(t *testing.T) {
	p, w := build(append([]obs{{asn: 300, cc: "DE", total: 5, ok: 0, loss: -1}, {asn: 200, cc: "FR", total: 5, ok: 0, loss: -1}}, fine(5, 1000)...))
	for i := 0; i < 20; i++ {
		if a := AssessIndependence(p, w, ModeFailures, math.NaN(), nil, DefaultConfig(), testNow); a.DominantASN != 200 {
			t.Fatalf("dominant network = %d, want the lower number on a tie, every time", a.DominantASN)
		}
	}
}

func TestDecideTarget(t *testing.T) {
	cfg := DefaultConfig()
	ind := func(pattern string, asns int, share float64) Assessment {
		return Assessment{Independence: anomaly.Independence{Pattern: pattern, ASNsAffected: asns, AffectedShare: share}}
	}
	avail := Signal{Family: anomaly.FamilyAvailability, Kind: anomaly.KindDNSFailure}
	unreachable := Signal{Family: anomaly.FamilyAvailability, Kind: anomaly.KindUnreachable}
	hard := Signal{Family: anomaly.FamilyAvailability, Kind: anomaly.KindUnreachable, HardFailure: true}
	divergence := Signal{Family: anomaly.FamilyDivergence, Kind: anomaly.KindUnreachable}
	latency := Signal{Family: anomaly.FamilyLatency, Kind: anomaly.KindLatencyShift, Effect: 0.5}
	doubled := Signal{Family: anomaly.FamilyLatency, Kind: anomaly.KindLatencyShift, Effect: 1}

	tests := []struct {
		name string
		sig  Signal
		a    Assessment
		want Decision
	}{
		{"nobody affected", avail, ind(anomaly.PatternNone, 0, 0), Decision{Suppressed: "no_affected_nodes"}},
		{"only weak nodes", avail, ind(anomaly.PatternWeakOnly, 0, 0.1), Decision{Suppressed: "low_trust_only"}},
		{"one node can never blame a target", unreachable, ind(anomaly.PatternSingleNode, 1, 1), Decision{Redirect: anomaly.ScopeNode}},
		{"one network can never blame a target", unreachable, ind(anomaly.PatternSingleASN, 1, 1), Decision{Redirect: anomaly.ScopeASN}},
		{"two networks, small share", avail, ind(anomaly.PatternDistributed, 2, 0.2), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
		{"two networks, everything fails", unreachable, ind(anomaly.PatternDistributed, 2, 1), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
		{"three networks, a quarter", avail, ind(anomaly.PatternDistributed, 3, 0.25), Decision{Emit: true, Severity: anomaly.SeverityModerate}},
		{"three networks, half", avail, ind(anomaly.PatternDistributed, 3, 0.5), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"unreachable from four networks", unreachable, ind(anomaly.PatternDistributed, 4, 0.9), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"unreachable from five networks", unreachable, ind(anomaly.PatternDistributed, 5, 0.8), Decision{Emit: true, Severity: anomaly.SeverityCritical}},
		{"degraded from five networks is not critical", avail, ind(anomaly.PatternDistributed, 5, 0.9), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"one address family is never critical", divergence, ind(anomaly.PatternDistributed, 5, 0.9), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"warm-up needs three networks", hard, ind(anomaly.PatternDistributed, 2, 1), Decision{Suppressed: "warm_up"}},
		{"warm-up with three networks", hard, ind(anomaly.PatternDistributed, 3, 1), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"latency", latency, ind(anomaly.PatternDistributed, 5, 0.9), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
		{"latency doubled for most", doubled, ind(anomaly.PatternDistributed, 3, 0.5), Decision{Emit: true, Severity: anomaly.SeverityModerate}},
		{"latency doubled for few", doubled, ind(anomaly.PatternDistributed, 3, 0.4), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecideTarget(tc.sig, tc.a, cfg); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	strict := cfg
	strict.MinASNsTarget = 3
	if got := DecideTarget(avail, ind(anomaly.PatternDistributed, 2, 0.5), strict); got != (Decision{Redirect: anomaly.ScopeASN}) {
		t.Errorf("min_asns_target 3 with two networks: %+v, want a redirect to the network", got)
	}
}

func TestDecideObserver(t *testing.T) {
	cfg := DefaultConfig()
	ind := func(pattern string, nodes, targets, networks int, share float64) Assessment {
		return Assessment{Independence: anomaly.Independence{Pattern: pattern, NodesAffected: nodes, TargetsAffected: targets, TargetNetworks: networks, AffectedShare: share}}
	}
	sig := func(kind ScopeKind, anomalyKind string, hard bool) Signal {
		return Signal{Key: SeriesKey{Kind: kind}, Family: anomaly.FamilyAvailability, Kind: anomalyKind, HardFailure: hard}
	}
	drop, unreachable := anomaly.KindSuccessRateDrop, anomaly.KindUnreachable

	tests := []struct {
		name string
		sig  Signal
		a    Assessment
		want Decision
	}{
		{"nobody affected", sig(KindASN, drop, false), ind(anomaly.PatternNone, 0, 0, 0, 0), Decision{Suppressed: "no_affected_nodes"}},
		{"only weak nodes", sig(KindASN, drop, false), ind(anomaly.PatternWeakOnly, 1, 3, 3, 0.2), Decision{Suppressed: "low_trust_only"}},
		{"one node in a network", sig(KindASN, drop, false), ind(anomaly.PatternSingleNode, 1, 5, 5, 0.3), Decision{Redirect: anomaly.ScopeNode}},
		{"one node in a country", sig(KindCountry, drop, false), ind(anomaly.PatternSingleNode, 1, 5, 5, 0.3), Decision{Redirect: anomaly.ScopeNode}},
		{"a country that is one network", sig(KindCountry, drop, false), ind(anomaly.PatternSingleASN, 3, 5, 5, 0.6), Decision{Suppressed: "single_asn"}},
		{"a country and target seen from one network", sig(KindTargetCountry, drop, false), ind(anomaly.PatternSingleASN, 3, 1, 1, 0.6), Decision{Redirect: anomaly.ScopeASN}},
		{"a network is one network by definition", sig(KindASN, drop, false), ind(anomaly.PatternSingleASN, 3, 5, 2, 0.6), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
		{"a network and one target is context", sig(KindTargetASN, unreachable, false), ind(anomaly.PatternSingleASN, 3, 1, 1, 1), Decision{Emit: true, Severity: anomaly.SeverityInformational}},
		{"a country and one target is context", sig(KindTargetCountry, unreachable, false), ind(anomaly.PatternDistributed, 3, 1, 1, 1), Decision{Emit: true, Severity: anomaly.SeverityInformational}},
		{"all failing targets fail everywhere", sig(KindASN, drop, false), ind(anomaly.PatternSingleASN, 3, 0, 0, 0.6), Decision{Suppressed: "targets_fail_everywhere"}},
		{"warm-up needs three nodes", sig(KindASN, unreachable, true), ind(anomaly.PatternSingleASN, 2, 5, 5, 1), Decision{Suppressed: "warm_up"}},
		{"warm-up with three nodes", sig(KindASN, unreachable, true), ind(anomaly.PatternSingleASN, 3, 5, 5, 1), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"half the nodes, three target networks", sig(KindASN, drop, false), ind(anomaly.PatternSingleASN, 3, 5, 3, 0.5), Decision{Emit: true, Severity: anomaly.SeverityModerate}},
		{"half the nodes, two target networks", sig(KindASN, drop, false), ind(anomaly.PatternSingleASN, 3, 5, 2, 0.9), Decision{Emit: true, Severity: anomaly.SeverityMinor}},
		{"nothing reachable from most nodes", sig(KindCountry, unreachable, false), ind(anomaly.PatternDistributed, 5, 9, 4, 0.8), Decision{Emit: true, Severity: anomaly.SeverityMajor}},
		{"nothing reachable from some nodes", sig(KindCountry, unreachable, false), ind(anomaly.PatternDistributed, 5, 9, 4, 0.6), Decision{Emit: true, Severity: anomaly.SeverityModerate}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecideObserver(tc.sig, tc.a, cfg); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestBuildPerspective(t *testing.T) {
	m0 := testNow.Add(-5 * time.Minute)
	rows := []PerspectiveRow{
		{TargetID: tgtID(1), Type: "dns", IPVersion: 4, NodeID: nodeID(2), Country: "DE", ASN: 100, Minute: m0, Total: 2, OK: 1, LatencySum: 30, LatencyCount: 1, LossSum: 4, LossCount: 2},
		{TargetID: tgtID(1), Type: "dns", IPVersion: 6, NodeID: nodeID(2), Country: "DE", ASN: 100, Minute: m0.Add(time.Minute), Total: 2, OK: 0, LQTotal: 1, LQOK: 1},
		{TargetID: tgtID(2), Type: "dns", IPVersion: 4, NodeID: nodeID(1), Country: "FR", ASN: 200, Minute: m0, Total: 3, OK: 3, LatencySum: 60, LatencyCount: 3},
		{TargetID: tgtID(3), Type: "http", IPVersion: 4, NodeID: nodeID(1), Country: "FR", ASN: 200, Minute: m0, Total: 9, OK: 0},
	}
	p := BuildPerspective(rows, func(r *PerspectiveRow) bool { return r.Type == "dns" })
	if len(p.Nodes) != 2 || p.Nodes[0].NodeID != nodeID(1) || p.Nodes[1].NodeID != nodeID(2) {
		t.Fatalf("nodes: %+v", p.Nodes)
	}
	n := p.Nodes[1]
	if n.Total != 4 || n.OK != 1 || n.LQTotal != 1 || n.LQOK != 1 || n.LatencySum != 30 || n.LatencyCount != 1 || n.LossSum != 4 || n.LossCount != 2 || !math.IsNaN(n.RefLatency) {
		t.Errorf("node 2: %+v", n)
	}
	if len(p.Minutes) != 2 || !p.Minutes[0].At.Equal(m0) || p.Minutes[0].Total != 5 || p.Minutes[0].Failed != 1 || p.Minutes[0].LatencyCount != 4 ||
		p.Minutes[1].Total != 2 || p.Minutes[1].Failed != 2 {
		t.Errorf("minutes: %+v", p.Minutes)
	}
	if p.ByIPVersion["4"] != (anomaly.Counts{Total: 5, Failed: 1}) || p.ByIPVersion["6"] != (anomaly.Counts{Total: 2, Failed: 2}) {
		t.Errorf("by ip version: %+v", p.ByIPVersion)
	}
	if len(p.Targets) != 2 || p.Targets[tgtID(1)] != (anomaly.Counts{Total: 4, Failed: 3}) || p.Targets[tgtID(2)] != (anomaly.Counts{Total: 3, Failed: 0}) {
		t.Errorf("targets: %+v", p.Targets)
	}
	if all := BuildPerspective(rows, nil); len(all.Targets) != 3 {
		t.Errorf("without a filter: %d targets, want 3", len(all.Targets))
	}
}

func TestEvaluateNodes(t *testing.T) {
	cfg := DefaultConfig()
	healthy := func(from, n int) []NodeTotals {
		var out []NodeTotals
		for i := 0; i < n; i++ {
			out = append(out, NodeTotals{NodeID: nodeID(from + i), Total: 50, OK: 49, Targets: 10})
		}
		return out
	}

	t.Run("one node fails most of its measurements", func(t *testing.T) {
		nodes := append([]NodeTotals{{NodeID: nodeID(1), ASN: 100, Total: 50, OK: 5, Targets: 10, TargetsFailing: 9}}, healthy(2, 9)...)
		failing, evaluated := EvaluateNodes(nodes, cfg)
		if len(failing) != 1 || failing[0].Node.NodeID != nodeID(1) || len(evaluated) != 10 {
			t.Fatalf("failing %+v evaluated %d", failing, len(evaluated))
		}
		f := failing[0]
		if !near(f.FailRate, 0.9, 1e-9) || !near(f.RestRate, 9.0/450, 1e-9) || f.Z < cfg.NodeFailZ {
			t.Errorf("fail rate %v rest %v z %v", f.FailRate, f.RestRate, f.Z)
		}
	})
	t.Run("everybody fails alike", func(t *testing.T) {
		var nodes []NodeTotals
		for i := 1; i <= 10; i++ {
			nodes = append(nodes, NodeTotals{NodeID: nodeID(i), Total: 50, OK: 20, Targets: 10})
		}
		failing, evaluated := EvaluateNodes(nodes, cfg)
		if len(failing) != 0 || len(evaluated) != 10 {
			t.Errorf("failing %+v evaluated %d: a failure of everything is not a failure of a node", failing, len(evaluated))
		}
	})
	t.Run("below half is not a node failure", func(t *testing.T) {
		nodes := append([]NodeTotals{{NodeID: nodeID(1), Total: 50, OK: 26, Targets: 10}}, healthy(2, 9)...)
		if failing, _ := EvaluateNodes(nodes, cfg); len(failing) != 0 {
			t.Errorf("failing %+v", failing)
		}
	})
	t.Run("too little data", func(t *testing.T) {
		nodes := append([]NodeTotals{
			{NodeID: nodeID(1), Total: 9, OK: 0, Targets: 9},  // below node_min_samples
			{NodeID: nodeID(2), Total: 50, OK: 0, Targets: 2}, // below node_min_targets
		}, healthy(3, 8)...)
		failing, evaluated := EvaluateNodes(nodes, cfg)
		if len(failing) != 0 || evaluated[nodeID(1)] || evaluated[nodeID(2)] || len(evaluated) != 8 {
			t.Errorf("failing %+v evaluated %v", failing, evaluated)
		}
	})
	t.Run("a single node has nobody to compare with", func(t *testing.T) {
		failing, evaluated := EvaluateNodes([]NodeTotals{{NodeID: nodeID(1), Total: 50, OK: 0, Targets: 10}}, cfg)
		if len(failing) != 0 || !evaluated[nodeID(1)] {
			t.Errorf("failing %+v evaluated %v", failing, evaluated)
		}
	})
}

func TestRefLatency(t *testing.T) {
	if got := RefLatency(nil); !math.IsNaN(got) {
		t.Errorf("no history: %v, want NaN", got)
	}
	// Eight hours at 60 ms out of 24 do not move the reference.
	var hours []float64
	for i := 0; i < 16; i++ {
		hours = append(hours, 20)
	}
	for i := 0; i < 8; i++ {
		hours = append(hours, 60)
	}
	if got := RefLatency(hours); got != 20 {
		t.Errorf("reference = %v, want 20", got)
	}
}
