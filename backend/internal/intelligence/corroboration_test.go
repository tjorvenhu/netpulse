package intelligence

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func TestAssessPlatform(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name string
		in   PlatformInput
		want []string
	}{
		{"healthy", PlatformInput{LagKnown: true, LagSec: 30, NodesTotal: 40, VolumeRatio: ptr(1.0)}, nil},
		{"nothing known", PlatformInput{}, nil},
		{"lag at the limit", PlatformInput{LagKnown: true, LagSec: 300}, nil},
		{"lag above the limit", PlatformInput{LagKnown: true, LagSec: 301}, []string{"ingest_lag"}},
		{"lag unknown is not lag", PlatformInput{LagSec: 9999}, nil},
		{"no measurement at all", PlatformInput{Stalled: true}, []string{"ingest_stalled"}},
		{"stalled wins over lag", PlatformInput{Stalled: true, LagKnown: true, LagSec: 9999}, []string{"ingest_stalled"}},
		{"mass offline", PlatformInput{MassOffline: true, NodesOffline: 20, NodesTotal: 40}, []string{"mass_offline"}},
		{"half the volume is enough", PlatformInput{VolumeRatio: ptr(0.5)}, nil},
		{"volume collapsed", PlatformInput{VolumeRatio: ptr(0.49)}, []string{"volume_collapse"}},
		{"everything at once", PlatformInput{LagKnown: true, LagSec: 900, MassOffline: true, NodesOffline: 30, NodesTotal: 40, VolumeRatio: ptr(0.1)},
			[]string{"ingest_lag", "mass_offline", "volume_collapse"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Source = "derived"
			p := AssessPlatform(tc.in, cfg)
			if tc.want == nil {
				if p != nil {
					t.Fatalf("paused for %v, want a healthy platform", p.Reasons)
				}
				return
			}
			if p == nil || !reflect.DeepEqual(p.Reasons, tc.want) {
				t.Fatalf("got %+v, want reasons %v", p, tc.want)
			}
			if p.Source != "derived" || p.IngestLagSec != tc.in.LagSec || p.NodesOffline != tc.in.NodesOffline || p.NodesTotal != tc.in.NodesTotal || p.VolumeRatio != tc.in.VolumeRatio {
				t.Errorf("details do not carry the inputs: %+v", p)
			}
			if tc.in.NodesTotal > 0 && !near(p.OfflineShare, float64(tc.in.NodesOffline)/float64(tc.in.NodesTotal), 1e-9) {
				t.Errorf("offline share = %v", p.OfflineShare)
			}
		})
	}
}

// fleet describes groups of nodes: count, network, country, status and how
// long ago the status changed.
type fleet struct {
	n      int
	asn    uint32
	cc     string
	status string
	ago    time.Duration
}

func nodesOf(groups ...fleet) map[uuid.UUID]NodeInfo {
	out := map[uuid.UUID]NodeInfo{}
	i := 0
	for _, g := range groups {
		for k := 0; k < g.n; k++ {
			i++
			out[nodeID(i)] = NodeInfo{ID: nodeID(i), ASN: g.asn, Country: g.cc, Status: g.status, StatusChangedAt: testNow.Add(-g.ago)}
		}
	}
	return out
}

func TestMassOffline(t *testing.T) {
	cfg := DefaultConfig()
	day := 24 * time.Hour
	tests := []struct {
		name    string
		nodes   map[uuid.UUID]NodeInfo
		active  bool
		offline int
		total   int
	}{
		{"everybody online", nodesOf(fleet{20, 100, "DE", "online", day}), false, 0, 20},
		{"six of twenty just went offline", nodesOf(fleet{14, 100, "DE", "online", day}, fleet{6, 200, "FR", "offline", 5 * time.Minute}), true, 6, 20},
		{"five of twenty is below the share", nodesOf(fleet{15, 100, "DE", "online", day}, fleet{5, 200, "FR", "offline", 5 * time.Minute}), false, 5, 20},
		{"four of ten is below the minimum number", nodesOf(fleet{6, 100, "DE", "online", day}, fleet{4, 200, "FR", "offline", 5 * time.Minute}), false, 4, 10},
		{"five of ten", nodesOf(fleet{5, 100, "DE", "online", day}, fleet{5, 200, "FR", "offline", 5 * time.Minute}), true, 5, 10},
		// Nodes that have been offline for long are not part of the fleet that dropped.
		{"offline for twenty minutes", nodesOf(fleet{14, 100, "DE", "online", day}, fleet{6, 200, "FR", "offline", 20 * time.Minute}), false, 0, 14},
		{"exactly at the end of the window", nodesOf(fleet{14, 100, "DE", "online", day}, fleet{6, 200, "FR", "offline", 10 * time.Minute}), true, 6, 20},
		{"degraded and updating nodes are part of the fleet",
			nodesOf(fleet{7, 100, "DE", "degraded", day}, fleet{7, 100, "DE", "updating", day}, fleet{6, 200, "FR", "offline", time.Minute}), true, 6, 20},
		{"pending, quarantined and revoked nodes are not",
			nodesOf(fleet{5, 100, "DE", "online", day}, fleet{5, 100, "DE", "pending", day}, fleet{5, 100, "DE", "quarantined", day},
				fleet{5, 100, "DE", "revoked", day}, fleet{5, 200, "FR", "offline", time.Minute}), true, 5, 10},
		{"a status change in the future is ignored", nodesOf(fleet{14, 100, "DE", "online", day}, fleet{6, 200, "FR", "offline", -time.Minute}), false, 0, 14},
		{"no nodes", nil, false, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			active, offline, total := MassOffline(tc.nodes, testNow, cfg)
			if active != tc.active || offline != tc.offline || total != tc.total {
				t.Errorf("active %v offline %d total %d, want %v %d %d", active, offline, total, tc.active, tc.offline, tc.total)
			}
		})
	}
}

func TestEvaluateDropout(t *testing.T) {
	cfg := DefaultConfig()
	day := 24 * time.Hour
	asnGroup := func(asn string, offline, total int, since time.Time) DropoutGroup {
		return DropoutGroup{ScopeType: anomaly.ScopeASN, ScopeID: asn, Offline: offline, Total: total, Since: since}
	}
	tests := []struct {
		name  string
		nodes map[uuid.UUID]NodeInfo
		want  []DropoutGroup
	}{
		{"nobody offline", nodesOf(fleet{10, 100, "DE", "online", day}), nil},
		// Three of four nodes of AS100, which are also half of the nodes in DE.
		// The country is not reported: all its offline nodes sit in one network.
		{"one network drops out",
			nodesOf(fleet{1, 100, "DE", "online", day}, fleet{2, 100, "DE", "offline", 3 * time.Minute}, fleet{1, 100, "DE", "offline", 7 * time.Minute},
				fleet{2, 200, "DE", "online", day}),
			[]DropoutGroup{asnGroup("100", 3, 4, testNow.Add(-7*time.Minute))}},
		// Two networks of two nodes each: too small on their own, the country is what they share.
		{"a country drops out across networks",
			nodesOf(fleet{2, 300, "FR", "offline", 2 * time.Minute}, fleet{2, 400, "FR", "offline", 4 * time.Minute}, fleet{3, 500, "FR", "online", day}),
			[]DropoutGroup{{ScopeType: anomaly.ScopeCountry, ScopeID: "FR", Offline: 4, Total: 7, Since: testNow.Add(-4 * time.Minute)}}},
		{"network and country together",
			nodesOf(fleet{3, 300, "FR", "offline", 2 * time.Minute}, fleet{3, 400, "FR", "offline", 4 * time.Minute}, fleet{1, 500, "FR", "online", day}),
			[]DropoutGroup{asnGroup("300", 3, 3, testNow.Add(-2*time.Minute)), asnGroup("400", 3, 3, testNow.Add(-4*time.Minute)),
				{ScopeType: anomaly.ScopeCountry, ScopeID: "FR", Offline: 6, Total: 7, Since: testNow.Add(-4 * time.Minute)}}},
		{"two nodes are not a dropout", nodesOf(fleet{2, 100, "DE", "offline", time.Minute}), nil},
		{"three of seven is below the share", nodesOf(fleet{3, 100, "DE", "offline", time.Minute}, fleet{4, 100, "DE", "online", day}), nil},
		{"three of six", nodesOf(fleet{3, 100, "DE", "offline", time.Minute}, fleet{3, 100, "DE", "online", day}),
			[]DropoutGroup{asnGroup("100", 3, 6, testNow.Add(-time.Minute))}},
		{"offline for long", nodesOf(fleet{3, 100, "DE", "offline", 11 * time.Minute}, fleet{1, 100, "DE", "online", day}), nil},
		// Nodes that left earlier do not count for the size of the group.
		{"old and new offline nodes",
			nodesOf(fleet{3, 100, "DE", "offline", time.Minute}, fleet{5, 100, "DE", "offline", day}, fleet{1, 100, "DE", "online", day}),
			[]DropoutGroup{asnGroup("100", 3, 4, testNow.Add(-time.Minute))}},
		{"nodes without a network are grouped by country only",
			nodesOf(fleet{2, 0, "SE", "offline", time.Minute}, fleet{2, 600, "SE", "offline", time.Minute}),
			[]DropoutGroup{{ScopeType: anomaly.ScopeCountry, ScopeID: "SE", Offline: 4, Total: 4, Since: testNow.Add(-time.Minute)}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateDropout(tc.nodes, testNow, cfg)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestPathPairChanged(t *testing.T) {
	tests := []struct {
		name           string
		current, known []string
		want           bool
	}{
		{"same path", []string{"a"}, []string{"a"}, false},
		{"flapping between known paths", []string{"a", "b"}, []string{"a", "b", "c"}, false},
		{"back to an old path", []string{"c"}, []string{"a", "b", "c"}, false},
		{"a new path", []string{"x"}, []string{"a", "b"}, true},
		{"a new path next to a known one", []string{"a", "x"}, []string{"a", "b"}, true},
		{"no baseline cannot be judged", []string{"x"}, nil, false},
		{"no traceroute in the window", nil, []string{"a"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := (PathPair{Current: tc.current, Known: tc.known}).Changed(); got != tc.want {
				t.Errorf("changed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEvaluatePathChanges(t *testing.T) {
	cfg := DefaultConfig()
	pair := func(target, node int, asn uint32, cc string, changed bool) PathPair {
		p := PathPair{TargetID: tgtID(target), NodeID: nodeID(node), IPVersion: 4, ASN: asn, Country: cc, Current: []string{"a"}, Known: []string{"a", "b"}}
		if changed {
			p.Current = []string{"x"}
		}
		return p
	}

	t.Run("a target seen over new paths from several networks", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 10; i++ {
			pairs = append(pairs, pair(1, i, 100+uint32(i%5), []string{"DE", "FR"}[i%2], i <= 6))
		}
		got := EvaluatePathChanges(pairs, cfg)
		// The observer networks have one or two changed pairs each, and all to the same target.
		want := []PathBurst{{ScopeType: anomaly.ScopeTarget, ScopeID: tgtID(1).String(), Observed: 10, Changed: 6,
			ASNs: []uint32{100, 101, 102, 103, 104}, Countries: []string{"DE", "FR"}, Nodes: 6}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v\nwant %+v", got, want)
		}
	})
	t.Run("ecmp flapping between known paths", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 10; i++ {
			p := pair(1, i, 100+uint32(i%5), "DE", false)
			p.Current, p.Known = []string{"a", "b"}, []string{"a", "b", "c"}
			pairs = append(pairs, p)
		}
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 0 {
			t.Errorf("got %+v, want nothing", got)
		}
	})
	t.Run("a network that reroutes to many targets", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 6; i++ {
			pairs = append(pairs, pair(i, i%2+1, 100, "DE", true))
		}
		for i := 1; i <= 6; i++ {
			pairs = append(pairs, pair(i, 10+i, 200, "FR", false))
		}
		got := EvaluatePathChanges(pairs, cfg)
		want := []PathBurst{{ScopeType: anomaly.ScopeASN, ScopeID: "100", Observed: 6, Changed: 6, ASNs: []uint32{100}, Countries: []string{"DE"}, Nodes: 2}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v\nwant %+v", got, want)
		}
	})
	t.Run("a target whose new paths all come from one network", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 6; i++ {
			pairs = append(pairs, pair(1, i, 100, "DE", true))
		}
		// AS100 changed to one target only, the target is seen changed from one network only.
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 0 {
			t.Errorf("got %+v, want nothing", got)
		}
	})
	t.Run("four changed pairs are not a burst", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 4; i++ {
			pairs = append(pairs, pair(1, i, 100+uint32(i), "DE", true))
		}
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 0 {
			t.Errorf("got %+v, want nothing", got)
		}
	})
	t.Run("five of twenty is below the share", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 20; i++ {
			pairs = append(pairs, pair(1, i, 100+uint32(i), "DE", i <= 5))
		}
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 0 {
			t.Errorf("got %+v, want nothing", got)
		}
		pairs = pairs[:16] // five of sixteen is above 30 %
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 1 || got[0].Changed != 5 || got[0].Observed != 16 {
			t.Errorf("five of sixteen: got %+v", got)
		}
	})
	t.Run("pairs without a baseline are not observed", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 10; i++ {
			p := pair(1, i, 100+uint32(i), "DE", true)
			if i > 5 {
				p.Known = nil
			}
			pairs = append(pairs, p)
		}
		got := EvaluatePathChanges(pairs, cfg)
		if len(got) != 1 || got[0].Observed != 5 || got[0].Changed != 5 {
			t.Errorf("got %+v, want five of five", got)
		}
	})
	t.Run("nodes without a network do not form a network burst", func(t *testing.T) {
		var pairs []PathPair
		for i := 1; i <= 6; i++ {
			pairs = append(pairs, pair(i, 1, 0, "DE", true))
		}
		if got := EvaluatePathChanges(pairs, cfg); len(got) != 0 {
			t.Errorf("got %+v, want nothing", got)
		}
	})
}

func TestRoutingKind(t *testing.T) {
	for in, want := range map[string]string{
		"origin_change":   anomaly.KindBGPOriginChange,
		"mass_withdrawal": anomaly.KindBGPMassWithdrawal,
		"leak_suspected":  anomaly.KindBGPLeakSuspected,
		"rpki_invalid":    anomaly.KindRPKIInvalid,
		"something_new":   anomaly.KindBGPEvent,
		"":                anomaly.KindBGPEvent,
	} {
		if got := RoutingKind(in); got != want {
			t.Errorf("RoutingKind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchRoutingEvents(t *testing.T) {
	m := Monitored{
		TargetASNs: map[uint32][]uuid.UUID{13335: {tgtID(1), tgtID(2)}, 15169: {tgtID(3)}},
		NodeASNs:   map[uint32]bool{3320: true},
		Prefixes:   []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8:40::/48")},
	}
	at := func(min int) time.Time { return testNow.Add(time.Duration(min) * time.Minute) }
	events := []RoutingEvent{
		{At: at(-20), Kind: "origin_change", Prefix: "1.1.1.0/24", OriginASN: 64500, PreviousOriginASN: 13335, Summary: "first"},
		{At: at(-5), Kind: "origin_change", Prefix: "1.1.1.0/24", OriginASN: 64501, PreviousOriginASN: 13335, Summary: "latest"},
		{At: at(-10), Kind: "origin_change", Prefix: "1.1.1.0/24", OriginASN: 64502, PreviousOriginASN: 64500, Summary: "unrelated origins"},
		{At: at(-9), Kind: "rpki_invalid", Prefix: "1.1.1.0/24", OriginASN: 13335, Summary: "other kind, same prefix"},
		{At: at(-8), Kind: "mass_withdrawal", Prefix: "198.51.100.0/24", OriginASN: 3320, Summary: "node network"},
		{At: at(-7), Kind: "leak_suspected", Prefix: "203.0.112.0/23", OriginASN: 64510, Summary: "covers a watched prefix"},
		{At: at(-6), Kind: "leak_suspected", Prefix: "2001:db8:40:1::/64", OriginASN: 64510, Summary: "inside a watched prefix"},
		{At: at(-4), Kind: "origin_change", Prefix: "192.0.2.0/24", OriginASN: 64511, PreviousOriginASN: 64512, Summary: "nothing we watch"},
		{At: at(-3), Kind: "origin_change", Prefix: "not a prefix", OriginASN: 64511, Summary: "broken"},
		{At: at(-2), Kind: "origin_change", Prefix: "not a prefix", OriginASN: 15169, Summary: "broken prefix, monitored origin"},
	}
	got := MatchRoutingEvents(events, m)

	type row struct {
		kind, prefix, summary string
		events                int
		targets               []string
		asns                  []uint32
	}
	var rows []row
	for _, g := range got {
		rows = append(rows, row{g.Kind, g.Prefix, g.Latest.Summary, g.Events, g.Targets, g.ASNs})
	}
	want := []row{
		{anomaly.KindBGPLeakSuspected, "2001:db8:40:1::/64", "inside a watched prefix", 1, nil, nil},
		{anomaly.KindBGPLeakSuspected, "203.0.112.0/23", "covers a watched prefix", 1, nil, nil},
		{anomaly.KindBGPMassWithdrawal, "198.51.100.0/24", "node network", 1, nil, []uint32{3320}},
		{anomaly.KindBGPOriginChange, "1.1.1.0/24", "latest", 2, []string{tgtID(1).String(), tgtID(2).String()}, []uint32{13335}},
		{anomaly.KindBGPOriginChange, "not a prefix", "broken prefix, monitored origin", 1, []string{tgtID(3).String()}, []uint32{15169}},
		{anomaly.KindRPKIInvalid, "1.1.1.0/24", "other kind, same prefix", 1, []string{tgtID(1).String(), tgtID(2).String()}, []uint32{13335}},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("got\n%+v\nwant\n%+v", rows, want)
	}
	if out := MatchRoutingEvents(nil, m); len(out) != 0 {
		t.Errorf("no events: %+v", out)
	}
}
