package trust

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestLatencyFloor(t *testing.T) {
	cfg := DefaultConfig()
	fra, nyc, ber := &Point{50.11, 8.68}, &Point{40.71, -74.01}, &Point{52.52, 13.40}
	if d := DistanceKm(*fra, *nyc); d < 6150 || d > 6250 {
		t.Fatalf("Frankfurt to New York = %.0f km, want about 6200", d)
	}
	tests := []struct {
		name         string
		node, target *Point
		anycast      bool
		ok           bool
		floor        float64 // approximate
	}{
		{"node location unknown", nil, nyc, false, false, 0},
		{"target location unknown", fra, nil, false, false, 0},
		{"anycast target", fra, nyc, true, false, 0},
		{"within the location error", fra, ber, false, false, 0}, // about 420 km
		{"transatlantic", fra, nyc, false, true, 0.7 * 6200 / 100},
	}
	for _, tc := range tests {
		floor, ok := LatencyFloorMs(tc.node, tc.target, tc.anycast, cfg)
		if ok != tc.ok || ok && math.Abs(floor-tc.floor) > 1 {
			t.Errorf("%s: floor %.1f ms (%v), want %.1f (%v)", tc.name, floor, ok, tc.floor, tc.ok)
		}
	}
}

func TestComponents(t *testing.T) {
	cfg := DefaultConfig()
	aged := Inputs{AgeHours: 48, Version: -1}
	tests := []struct {
		name string
		in   Inputs
		key  string
		want float64 // -1: unknown
	}{
		{"uptime unknown before 24 hours", Inputs{AgeHours: 23, UptimeSlots: 200, ExpectedSlots: 200, Version: -1}, CompUptime, -1},
		{"uptime 95 percent is full", with(aged, func(in *Inputs) { in.UptimeSlots, in.ExpectedSlots = 95, 100 }), CompUptime, 1},
		{"uptime 50 percent is zero", with(aged, func(in *Inputs) { in.UptimeSlots, in.ExpectedSlots = 50, 100 }), CompUptime, 0},
		{"uptime capped at 1", with(aged, func(in *Inputs) { in.UptimeSlots, in.ExpectedSlots = 120, 100 }), CompUptime, 1},
		{"agreement needs 50 windows", Inputs{UsableWindows: 49, AgreeingWindows: 49, Version: -1}, CompAgreement, -1},
		{"agreement 98 percent is full", Inputs{UsableWindows: 100, AgreeingWindows: 98, Version: -1}, CompAgreement, 1},
		{"agreement 89 percent", Inputs{UsableWindows: 100, AgreeingWindows: 89, Version: -1}, CompAgreement, 0.5},
		{"agreement 80 percent is zero", Inputs{UsableWindows: 100, AgreeingWindows: 80, Version: -1}, CompAgreement, 0},
		{"clock needs 10 heartbeats", Inputs{ClockSamples24h: 9, Version: -1}, CompClock, -1},
		{"clock 100 ms is full", Inputs{ClockSamples24h: 10, ClockMedian24h: 100, Version: -1}, CompClock, 1},
		{"clock 2 s is zero", Inputs{ClockSamples24h: 10, ClockMedian24h: 2000, Version: -1}, CompClock, 0},
		{"error rate needs 100 results", Inputs{ComparedResults: 99, Version: -1}, CompErrorRate, -1},
		{"error rate like the peers", Inputs{ComparedResults: 100, NodeFailShare: 0.3, PeerFailShare: 0.3, Version: -1}, CompErrorRate, 1},
		{"error rate better than peers", Inputs{ComparedResults: 100, NodeFailShare: 0.1, PeerFailShare: 0.3, Version: -1}, CompErrorRate, 1},
		{"error rate 10 points worse", Inputs{ComparedResults: 100, NodeFailShare: 0.15, PeerFailShare: 0.05, Version: -1}, CompErrorRate, 0.5},
		{"error rate 20 points worse", Inputs{ComparedResults: 100, NodeFailShare: 0.25, PeerFailShare: 0.05, Version: -1}, CompErrorRate, 0},
		{"stable network", aged, CompNetworkStability, 1},
		{"one ASN change", with(aged, func(in *Inputs) { in.ASNChanges7d = 1 }), CompNetworkStability, 0.7},
		{"daily address changes are free", with(aged, func(in *Inputs) { in.AddressChanges7d = 7 }), CompNetworkStability, 1},
		{"17 address changes", with(aged, func(in *Inputs) { in.AddressChanges7d = 17 }), CompNetworkStability, 0.7},
		{"mobile address changes are free", with(aged, func(in *Inputs) { in.AddressChanges7d, in.Mobile = 40, true }), CompNetworkStability, 1},
		{"own connectivity lost 10 percent", with(aged, func(in *Inputs) { in.LocalNetworkShare = 0.1 }), CompNetworkStability, 0.8},
		{"version unknown", Inputs{Version: -1}, CompVersion, -1},
		{"version old", Inputs{Version: 0.5}, CompVersion, 0.5},
		{"distribution needs 100 results", Inputs{Results24h: 99, Version: -1}, CompDistribution, -1},
		{"distribution clean", Inputs{Results24h: 100, Version: -1}, CompDistribution, 1},
		{"three impossible results", Inputs{Results24h: 100, ImpossibleResults24h: 3, Version: -1}, CompDistribution, 0.7},
		{"repeated values", Inputs{Results24h: 100, RepeatedValues: true, Version: -1}, CompDistribution, 0.5},
		{"repeated and no variance", Inputs{Results24h: 100, RepeatedValues: true, NoVariance: true, Version: -1}, CompDistribution, 0},
		{"perspective unknown ASN", Inputs{Version: -1}, CompPerspective, -1},
		{"only node of its network", Inputs{PerspectiveNodes: 1, Version: -1}, CompPerspective, 1},
		{"one of four", Inputs{PerspectiveNodes: 4, Version: -1}, CompPerspective, 0.5},
		{"one of a hundred", Inputs{PerspectiveNodes: 100, Version: -1}, CompPerspective, 0.1},
	}
	for _, tc := range tests {
		got, ok := Components(tc.in, cfg)[tc.key]
		switch {
		case tc.want < 0 && ok:
			t.Errorf("%s: %s = %v, want unknown", tc.name, tc.key, got)
		case tc.want >= 0 && (!ok || math.Abs(got-tc.want) > 1e-9):
			t.Errorf("%s: %s = %v (known %v), want %v", tc.name, tc.key, got, ok, tc.want)
		}
	}
}

func with(in Inputs, f func(*Inputs)) Inputs {
	f(&in)
	return in
}

func TestScore(t *testing.T) {
	cfg := DefaultConfig()
	// The example of docs/trust.md.
	example := map[string]float64{CompUptime: 0.97, CompAgreement: 1, CompClock: 1, CompErrorRate: 0.92,
		CompNetworkStability: 1, CompVersion: 1, CompDistribution: 1, CompPerspective: 0.71}
	half := cfg
	half.WeightUptime, half.WeightAgreement, half.WeightClock, half.WeightErrorRate = 7.5, 15, 5, 7.5
	half.WeightNetworkStability, half.WeightVersion, half.WeightDistribution, half.WeightPerspective = 5, 2.5, 5, 2.5
	tests := []struct {
		name string
		comp map[string]float64
		cfg  Config
		want float64
	}{
		{"documented example", example, cfg, 96.9},
		{"nothing known", map[string]float64{}, cfg, 50},
		{"all perfect", map[string]float64{CompUptime: 1, CompAgreement: 1, CompClock: 1, CompErrorRate: 1,
			CompNetworkStability: 1, CompVersion: 1, CompDistribution: 1, CompPerspective: 1}, cfg, 100},
		{"agreement zero, rest unknown", map[string]float64{CompAgreement: 0}, cfg, 35},
		{"weights scaled to 100", example, half, 96.9},
	}
	for _, tc := range tests {
		if got := Score(tc.comp, tc.cfg); !near(got, tc.want) {
			t.Errorf("%s: score %v, want %v", tc.name, got, tc.want)
		}
	}
	if w := Weakest(example); w != CompPerspective {
		t.Errorf("weakest = %q", w)
	}
}

func TestJudgeWindow(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name                      string
		c                         WindowClass
		usable, agree, impossible bool
	}{
		{"too few peers", WindowClass{Peers: 4, PeerASNs: 3, Expect: 1, Own: 1}, false, false, false},
		{"too few ASNs", WindowClass{Peers: 9, PeerASNs: 2, Expect: 1, Own: 1}, false, false, false},
		{"unclear target state", WindowClass{Peers: 5, PeerASNs: 3, Expect: 0, Own: 1}, false, false, false},
		{"agrees on success", WindowClass{Peers: 5, PeerASNs: 3, Expect: 1, Own: 1}, true, true, false},
		{"fails where peers succeed", WindowClass{Peers: 5, PeerASNs: 3, Expect: 1, Own: -1}, true, false, false},
		{"tie is no majority", WindowClass{Peers: 5, PeerASNs: 3, Expect: 1, Own: 0}, true, false, false},
		{"agrees on failure", WindowClass{Peers: 5, PeerASNs: 3, Expect: -1, Own: -1}, true, true, false},
		{"succeeds where peers fail", WindowClass{Peers: 5, PeerASNs: 3, Expect: -1, Own: 1}, true, false, false},
		{"impossible latency", WindowClass{Peers: 5, PeerASNs: 3, Expect: 1, Own: 1, Impossible: true}, true, false, true},
		{"impossible but failed anyway", WindowClass{Peers: 5, PeerASNs: 3, Expect: 1, Own: -1, Impossible: true}, true, false, false},
	}
	for _, tc := range tests {
		u, a, imp := JudgeWindow(tc.c, cfg)
		if u != tc.usable || a != tc.agree || imp != tc.impossible {
			t.Errorf("%s: usable %v agree %v impossible %v, want %v %v %v", tc.name, u, a, imp, tc.usable, tc.agree, tc.impossible)
		}
	}
	u, a, imp := Tally([]WindowClass{
		{Peers: 5, PeerASNs: 3, Expect: 1, Own: 1, Count: 90},
		{Peers: 5, PeerASNs: 3, Expect: 1, Own: 1, Impossible: true, Count: 4},
		{Peers: 5, PeerASNs: 3, Expect: -1, Own: 1, Count: 6},
		{Peers: 2, PeerASNs: 1, Expect: 1, Own: 1, Count: 1000},
	}, cfg)
	if u != 100 || a != 90 || imp != 4 {
		t.Errorf("tally = %d usable, %d agreeing, %d impossible", u, a, imp)
	}
}
