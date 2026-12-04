package community

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func needsByKey(specs []NeedSpec) map[string]NeedSpec {
	m := map[string]NeedSpec{}
	for _, s := range specs {
		m[s.ScopeKey] = s
	}
	return m
}

func needsOfCountry(specs []NeedSpec, cc string) map[string]NeedSpec {
	m := map[string]NeedSpec{}
	for _, s := range specs {
		if s.Country == cc {
			m[s.ScopeKey] = s
		}
	}
	return m
}

// inCountry builds n active data-center nodes in one network of a country.
func inCountry(cc string, n int, mods ...func(i int, n *NodeFacts)) []NodeFacts {
	out := make([]NodeFacts, n)
	for i := range out {
		out[i] = testNode(fmt.Sprintf("%s-%02d", cc, i), func(node *NodeFacts) {
			node.OwnerID, node.Country, node.City, node.ASN = "op-"+cc, cc, fmt.Sprintf("%s city %d", cc, i), 64500
			for _, m := range mods {
				m(i, node)
			}
		})
	}
	return out
}

func TestNeedsForAnEmptyNetwork(t *testing.T) {
	needs := ComputeNeeds(nil, t0, nil, nil)
	if len(needs) != len(countryTable) {
		t.Fatalf("%d needs for %d countries", len(needs), len(countryTable))
	}
	for i, n := range needs {
		c, _ := countryByCode(n.Country)
		want := int(math.Round(100 * populationWeight(c.Population)))
		if n.ScopeType != "country" || n.ScopeKey != "country:"+n.Country || n.ReasonCode != "no_nodes" ||
			n.NodesCurrent != 0 || n.NodesWanted != NodesWanted(c.Population) || n.Priority != want ||
			n.Level != levelOf(want) || n.Origin != "computed" || n.Lat == nil || n.Lon == nil {
			t.Fatalf("need %d: %+v (want priority %d)", i, n, want)
		}
		if i > 0 && needs[i-1].Priority < n.Priority {
			t.Fatalf("not ordered by priority at %d", i)
		}
	}
	// The most populous countries lead, and a country with no node and many
	// people is critical.
	top := map[string]bool{needs[0].Country: true, needs[1].Country: true}
	if !top["IN"] || !top["CN"] || needs[0].Level != "critical" {
		t.Fatalf("top needs are %s and %s (%s)", needs[0].Country, needs[1].Country, needs[0].Level)
	}
	m := needsByKey(needs)
	// Hand-computed: Germany, 83.1 million. weight = 0.35+0.65*log10(84.13)/log10(1401) = 0.7477.
	if got := m["country:DE"]; got.Priority != 75 || got.NodesWanted != 14 || got.Level != "critical" {
		t.Errorf("Germany: %+v", got)
	}
	// Mongolia, 3.2 million. weight = 0.35+0.65*log10(4.225)/log10(1401) = 0.4793.
	if got := m["country:MN"]; got.Priority != 48 || got.NodesWanted != 3 || got.Level != "medium" {
		t.Errorf("Mongolia: %+v", got)
	}
}

func TestLevelOf(t *testing.T) {
	for _, c := range []struct {
		p    int
		want string
	}{{100, "critical"}, {75, "critical"}, {74, "high"}, {55, "high"}, {54, "medium"}, {35, "medium"}, {34, "low"}, {0, "low"}} {
		if got := levelOf(c.p); got != c.want {
			t.Errorf("levelOf(%d) = %s, want %s", c.p, got, c.want)
		}
	}
}

func TestNeedsOfACountryWithNodes(t *testing.T) {
	de, _ := countryByCode("DE")
	w := populationWeight(de.Population)
	pr := func(sev float64) int { return int(math.Round(100 * w * sev)) }

	// Two data-center nodes in one network, no IPv6.
	needs := needsOfCountry(ComputeNeeds(inCountry("DE", 2), t0, nil, nil), "DE")
	want := map[string]struct {
		reason          string
		priority        int
		current, wanted int
	}{
		"country:DE:density":  {"too_few_nodes", pr(0.3 + 0.5*(1-2.0/14)), 2, 14},
		"country:DE:networks": {"single_network", pr(0.55), 2, 3},
		"access_type:DE:RES":  {"no_residential", pr(0.6), 0, 1},
		"access_type:DE:MOB":  {"no_mobile", pr(0.45), 0, 1},
		"ipv6:DE":             {"no_ipv6", pr(0.5), 0, 1},
	}
	if len(needs) != len(want) {
		t.Fatalf("needs = %v", keysOf(needs))
	}
	for k, e := range want {
		n := needs[k]
		if n.ReasonCode != e.reason || n.Priority != e.priority || n.NodesCurrent != e.current || n.NodesWanted != e.wanted {
			t.Errorf("%s: %+v, want %+v", k, n, e)
		}
	}
	// Hand-computed for the density need: 100*0.7477*(0.3+0.5*12/14) = 54.47.
	if needs["country:DE:density"].Priority != 54 {
		t.Errorf("density priority = %d, want 54", needs["country:DE:density"].Priority)
	}

	// One node: no "single network" need, that would be a statement about one node.
	one := needsOfCountry(ComputeNeeds(inCountry("DE", 1), t0, nil, nil), "DE")
	if _, ok := one["country:DE:networks"]; ok || len(one) != 4 {
		t.Errorf("one node: %v", keysOf(one))
	}

	// A country that has everything has no needs.
	full := inCountry("DE", 14, func(i int, n *NodeFacts) {
		n.ASN, n.HasIPv6 = int64(64500+i%3), true
		n.NetworkType = []string{"RES", "MOB", "DC"}[i%3]
	})
	if got := needsOfCountry(ComputeNeeds(full, t0, nil, nil), "DE"); len(got) != 0 {
		t.Errorf("a well-covered country has needs: %v", keysOf(got))
	}

	// Nodes that are not active do not cover anything.
	stale := inCountry("DE", 14, func(i int, n *NodeFacts) { n.LastHeartbeatAt = ptr(t0.Add(-8 * 24 * time.Hour)) })
	if got := needsOfCountry(ComputeNeeds(stale, t0, nil, nil), "DE"); len(got) != 1 || got["country:DE"].ReasonCode != "no_nodes" {
		t.Errorf("stale nodes: %v", keysOf(got))
	}
	quarantined := inCountry("DE", 3, func(i int, n *NodeFacts) { n.Status = "quarantined" })
	if got := needsOfCountry(ComputeNeeds(quarantined, t0, nil, nil), "DE"); got["country:DE"].ReasonCode != "no_nodes" {
		t.Errorf("quarantined nodes: %v", keysOf(got))
	}
	// Hidden nodes cover like any other node.
	hidden := inCountry("DE", 14, func(i int, n *NodeFacts) {
		n.Hidden, n.ASN, n.HasIPv6 = true, int64(64500+i%3), true
		n.NetworkType = []string{"RES", "MOB", "DC"}[i%3]
	})
	if got := needsOfCountry(ComputeNeeds(hidden, t0, nil, nil), "DE"); len(got) != 0 {
		t.Errorf("hidden nodes do not cover: %v", keysOf(got))
	}
}

func TestNetworkNeedsAndTheirPrivacyGate(t *testing.T) {
	ases := []ASInfo{
		{ASN: 1, Name: "Small Access", Country: "DE", NetworkType: "RES", Prefixes: ptr(10)},
		{ASN: 2, Name: "Big Access", Country: "DE", NetworkType: "RES", Prefixes: ptr(900)},
		{ASN: 3, Name: "Mobile", Country: "DE", NetworkType: "MOB", Prefixes: ptr(300)},
		{ASN: 4, Name: "Unknown Size", Country: "DE", NetworkType: "RES"},
		{ASN: 5, Name: "Hosting", Country: "DE", NetworkType: "DC", Prefixes: ptr(5000)},
		{ASN: 6, Name: "Elsewhere", Country: "FR", NetworkType: "RES", Prefixes: ptr(5000)},
		{ASN: 64500, Name: "Covered", Country: "DE", NetworkType: "RES", Prefixes: ptr(9999)},
	}
	// Two nodes: nothing that names a network.
	for k := range needsOfCountry(ComputeNeeds(inCountry("DE", 2), t0, ases, nil), "DE") {
		if len(k) > 4 && k[:4] == "asn:" {
			t.Fatalf("network need %s for a country with two nodes", k)
		}
	}
	// Three nodes: the three largest access networks without a node, largest first.
	needs := needsOfCountry(ComputeNeeds(inCountry("DE", 3), t0, ases, nil), "DE")
	de, _ := countryByCode("DE")
	w := populationWeight(de.Population)
	for i, asn := range []int64{2, 3, 1} {
		n, ok := needs[fmt.Sprintf("asn:DE:%d", asn)]
		want := int(math.Round(100 * w * (0.5 - 0.05*float64(i))))
		if !ok || n.ReasonCode != "major_network_missing" || n.ASN != asn || n.ASName == "" || n.Priority != want {
			t.Errorf("AS%d: %+v (present %v), want priority %d", asn, n, ok, want)
		}
	}
	for _, asn := range []int64{4, 5, 6, 64500} {
		if _, ok := needs[fmt.Sprintf("asn:DE:%d", asn)]; ok {
			t.Errorf("AS%d must not be a need", asn)
		}
	}
}

func TestRegionNeedsAndTheirPrivacyGate(t *testing.T) {
	inSP := func(i int, n *NodeFacts) { n.RegionCode = "SP" }
	regions := func(nodes []NodeFacts) []NeedSpec {
		var out []NeedSpec
		for _, n := range ComputeNeeds(nodes, t0, nil, nil) {
			if n.ScopeType == "region" {
				out = append(out, n)
			}
		}
		return out
	}
	// Three nodes, all in São Paulo: the populous states without a node are named.
	got := regions(inCountry("BR", 3, inSP))
	if len(got) != maxRegionNeeds {
		t.Fatalf("%d region needs, want %d", len(got), maxRegionNeeds)
	}
	for _, n := range got {
		if n.Country != "BR" || n.RegionCode == "SP" || n.RegionCode == "" || n.RegionName == "" || n.ReasonCode != "no_nodes" ||
			n.ScopeKey != "region:BR-"+n.RegionCode {
			t.Errorf("region need: %+v", n)
		}
	}
	// Two nodes: no region is named.
	if got := regions(inCountry("BR", 2, inSP)); len(got) != 0 {
		t.Errorf("region needs for two nodes: %+v", got)
	}
	// One node with an unknown region: we do not know that the others are empty.
	if got := regions(inCountry("BR", 3, func(i int, n *NodeFacts) {
		if i > 0 {
			n.RegionCode = "SP"
		}
	})); len(got) != 0 {
		t.Errorf("region needs with an unknown region: %+v", got)
	}
	// Nodes in two states: the country is not concentrated.
	if got := regions(inCountry("BR", 4, func(i int, n *NodeFacts) { n.RegionCode = []string{"SP", "RJ"}[i%2] })); len(got) != 0 {
		t.Errorf("region needs for a spread country: %+v", got)
	}
	// A country without subdivisions in the table never gets region needs.
	if got := regions(inCountry("MN", 5, func(i int, n *NodeFacts) { n.RegionCode = "1" })); len(got) != 0 {
		t.Errorf("region needs for Mongolia: %+v", got)
	}
}

func TestCoverageEngineHints(t *testing.T) {
	nodes := append(inCountry("DE", 2), inCountry("FR", 3)...)
	base := needsByKey(ComputeNeeds(nodes, t0, nil, nil))
	hints := []GapHint{
		// Raises an existing need.
		{ScopeType: "ipv6", ScopeKey: "ipv6:DE", Country: "DE", ReasonCode: "no_ipv6", Priority: 99},
		// Never lowers one.
		{ScopeType: "country", ScopeKey: "country:MN", Country: "MN", ReasonCode: "no_nodes", Priority: 1},
		// A new region need in a country with three nodes is accepted.
		{ScopeType: "region", ScopeKey: "region:FR-BRE", Country: "FR", RegionCode: "BRE", RegionName: "Brittany", ReasonCode: "no_nodes", Priority: 60, NodesWanted: 2},
		// The same for a country with two nodes is dropped.
		{ScopeType: "region", ScopeKey: "region:DE-BY", Country: "DE", RegionCode: "BY", RegionName: "Bavaria", ReasonCode: "no_nodes", Priority: 60},
		{ScopeType: "asn", ScopeKey: "asn:DE:3320", Country: "DE", ASN: 3320, ReasonCode: "major_network_missing", Priority: 60},
		// Invalid hints are dropped.
		{ScopeType: "city", ScopeKey: "city:DE:Berlin", Country: "DE", ReasonCode: "no_nodes", Priority: 90},
		{ScopeType: "country", ScopeKey: "country:DE:x", Country: "DE", ReasonCode: "made_up", Priority: 90},
		{ScopeType: "country", ScopeKey: "country:XX:x", Country: "XX", ReasonCode: "no_nodes", Priority: 90},
		{ScopeType: "region", ScopeKey: "country:FR:y", Country: "FR", ReasonCode: "no_nodes", Priority: 90},
		// Priorities are clamped.
		{ScopeType: "country", ScopeKey: "country:FR:extra", Country: "FR", ReasonCode: "too_few_nodes", Priority: 400},
	}
	got := needsByKey(ComputeNeeds(nodes, t0, nil, hints))
	if n := got["ipv6:DE"]; n.Priority != 99 || n.Level != "critical" || n.Origin != "computed" {
		t.Errorf("raised need: %+v", n)
	}
	if got["country:MN"].Priority != base["country:MN"].Priority {
		t.Errorf("a hint lowered a priority: %+v", got["country:MN"])
	}
	if n, ok := got["region:FR-BRE"]; !ok || n.Origin != "coverage_engine" || n.RegionName != "Brittany" || n.NodesWanted != 2 || n.Level != "high" {
		t.Errorf("accepted hint: %+v (present %v)", n, ok)
	}
	if n := got["country:FR:extra"]; n.Priority != 100 {
		t.Errorf("clamped hint: %+v", n)
	}
	for _, k := range []string{"region:DE-BY", "asn:DE:3320", "city:DE:Berlin", "country:DE:x", "country:XX:x", "country:FR:y"} {
		if _, ok := got[k]; ok {
			t.Errorf("hint %s was accepted", k)
		}
	}
	if len(got) != len(base)+2 {
		t.Errorf("%d needs with hints, %d without", len(got), len(base))
	}
}

func idSource() func() string {
	i := 0
	return func() string { i++; return fmt.Sprintf("need-%04d", i) }
}

// apply stores the changes of a pass the way the database does.
func apply(store map[string]NeedRow, ch NeedChanges) {
	for _, r := range ch.Upsert {
		store[r.ScopeKey] = r
	}
}

func rowsOf(store map[string]NeedRow) []NeedRow {
	out := make([]NeedRow, 0, len(store))
	for _, r := range store {
		out = append(out, r)
	}
	return out
}

func TestNeedIDsAreStable(t *testing.T) {
	ids, store := idSource(), map[string]NeedRow{}
	nodes := inCountry("DE", 2)
	ch := ReconcileNeeds(nil, ComputeNeeds(nodes, t0, nil, nil), nodes, t0, 24*time.Hour, ids)
	if len(ch.Opened) == 0 || len(ch.Opened) != len(ch.Upsert) || len(ch.Closed)+len(ch.Reopened) != 0 {
		t.Fatalf("first pass: %d opened, %d upserts", len(ch.Opened), len(ch.Upsert))
	}
	apply(store, ch)
	first := map[string]string{}
	for k, r := range store {
		if r.ID == "" || r.Status != "open" || !r.OpenedAt.Equal(t0) {
			t.Fatalf("row %s: %+v", k, r)
		}
		first[k] = r.ID
	}
	// Same world, later: nothing is written.
	later := t0.Add(time.Hour)
	ch = ReconcileNeeds(rowsOf(store), ComputeNeeds(nodes, later, nil, nil), nodes, later, 24*time.Hour, ids)
	if len(ch.Upsert) != 0 {
		t.Fatalf("an unchanged world writes %d rows: %+v", len(ch.Upsert), ch.Upsert[0])
	}
	// A third node arrives: the density need changes in place and keeps its id.
	nodes = append(nodes, testNode("DE-new", func(n *NodeFacts) { n.Country, n.ASN, n.ValidatedAt = "DE", 64500, ptr(later) }))
	ch = ReconcileNeeds(rowsOf(store), ComputeNeeds(nodes, later, nil, nil), nodes, later, 24*time.Hour, ids)
	apply(store, ch)
	if len(ch.Opened) != 0 {
		t.Fatalf("an update opened new rows: %+v", ch.Opened)
	}
	if r := store["country:DE:density"]; r.ID != first["country:DE:density"] || r.NodesCurrent != 3 || !r.OpenedAt.Equal(t0) {
		t.Fatalf("density need after the update: %+v", r)
	}
	for k, r := range store {
		if r.ID != first[k] {
			t.Fatalf("id of %s changed from %s to %s", k, first[k], r.ID)
		}
	}
}

func TestNeedHysteresisAttributionAndReopening(t *testing.T) {
	const hyst = 24 * time.Hour
	ids, store := idSource(), map[string]NeedRow{}
	var nodes []NodeFacts
	pass := func(now time.Time) NeedChanges {
		ch := ReconcileNeeds(rowsOf(store), ComputeNeeds(nodes, now, nil, nil), nodes, now, hyst, ids)
		apply(store, ch)
		return ch
	}
	const key = "country:MN"
	pass(t0)
	id := store[key].ID

	// A node arrives in Mongolia one hour later. The need is not closed yet.
	t1 := t0.Add(time.Hour)
	arrive := func(nid, owner string, at time.Time) NodeFacts {
		return testNode(nid, func(n *NodeFacts) {
			n.OwnerID, n.Country, n.ASN, n.ValidatedAt, n.LastHeartbeatAt = owner, "MN", 17882, ptr(at), ptr(at)
		})
	}
	nodes = []NodeFacts{arrive("mn-1", "u1", t1)}
	ch := pass(t1)
	if r := store[key]; r.Status != "open" || r.ClearedSince == nil || !r.ClearedSince.Equal(t1) || r.ClearedByNodeID != "mn-1" || len(ch.Closed) != 0 {
		t.Fatalf("after the arrival: %+v", r)
	}
	// 23 hours later: still open.
	nodes[0].LastHeartbeatAt = ptr(t1.Add(23 * time.Hour))
	pass(t1.Add(23 * time.Hour))
	if r := store[key]; r.Status != "open" || !r.ClearedSince.Equal(t1) {
		t.Fatalf("before the hysteresis ran out: %+v", r)
	}
	// The node disappears (quarantined): the condition is back, the clock is reset.
	nodes[0].Status = "quarantined"
	pass(t1.Add(23*time.Hour + 30*time.Minute))
	if r := store[key]; r.Status != "open" || r.ClearedSince != nil || r.ClearedByNodeID != "" || r.ID != id {
		t.Fatalf("after the condition returned: %+v", r)
	}
	// It comes back; the hysteresis starts again and then the need closes.
	t2 := t1.Add(30 * time.Hour)
	nodes[0].Status, nodes[0].LastHeartbeatAt = "online", ptr(t2)
	pass(t2)
	nodes[0].LastHeartbeatAt = ptr(t2.Add(hyst - time.Minute))
	if ch := pass(t2.Add(hyst - time.Minute)); len(ch.Closed) != 0 {
		t.Fatalf("closed one minute early: %+v", ch.Closed)
	}
	nodes[0].LastHeartbeatAt = ptr(t2.Add(hyst))
	ch = pass(t2.Add(hyst))
	r := store[key]
	if len(ch.Closed) != 1 || r.Status != "closed" || r.ClosedByNodeID != "mn-1" || r.ClosedAt == nil || !r.ClosedAt.Equal(t2.Add(hyst)) || r.ID != id {
		t.Fatalf("after the hysteresis: %+v (closed %d)", r, len(ch.Closed))
	}
	// A closed need stays closed while the condition stays away.
	nodes[0].LastHeartbeatAt = ptr(t2.Add(hyst + time.Hour))
	if ch := pass(t2.Add(hyst + time.Hour)); len(ch.Closed)+len(ch.Reopened) != 0 {
		t.Fatalf("a closed need changed: %+v", ch)
	}
	// The node is retired: the need opens again under the same id.
	t3 := t2.Add(hyst + 48*time.Hour)
	nodes[0].Status = "retired"
	ch = pass(t3)
	r = store[key]
	if len(ch.Reopened) != 1 || r.Status != "open" || r.ID != id || !r.OpenedAt.Equal(t3) || r.ClosedAt != nil || r.ClosedByNodeID != "" {
		t.Fatalf("after reopening: %+v", r)
	}

	// Attribution: with two arrivals after the opening, the latest one made the
	// condition go away. A node that is gone by the time of closing gets nothing.
	nodes = []NodeFacts{arrive("mn-2", "u2", t3.Add(time.Hour)), arrive("mn-3", "u3", t3.Add(2*time.Hour))}
	t4 := t3.Add(3 * time.Hour)
	for i := range nodes {
		nodes[i].LastHeartbeatAt = ptr(t4)
	}
	pass(t4)
	if r := store[key]; r.ClearedByNodeID != "mn-3" {
		t.Fatalf("attributed to %q, want mn-3", r.ClearedByNodeID)
	}
	nodes[1].Status = "revoked"
	nodes[0].LastHeartbeatAt = ptr(t4.Add(hyst))
	ch = pass(t4.Add(hyst))
	if r := store[key]; len(ch.Closed) != 1 || r.Status != "closed" || r.ClosedByNodeID != "" {
		t.Fatalf("closed by a node that is gone: %+v", r)
	}
}

func TestNeedIsNotAttributedToOlderNodes(t *testing.T) {
	// The IPv6 need of a country goes away when an existing node gains IPv6.
	old := testNode("old", func(n *NodeFacts) { n.Country, n.ValidatedAt = "MN", ptr(t0.AddDate(0, -6, 0)) })
	row := NeedRow{NeedSpec: NeedSpec{ScopeType: "ipv6", ScopeKey: "ipv6:MN", Country: "MN"}, ID: "x", Status: "open", OpenedAt: t0.AddDate(0, -1, 0)}
	if got := attribute(&row, []NodeFacts{old}, t0); got != "" {
		t.Fatalf("a node without IPv6 was credited: %q", got)
	}
	old.HasIPv6, old.IPv6Since = true, ptr(t0.Add(-time.Hour))
	if got := attribute(&row, []NodeFacts{old}, t0); got != "old" {
		t.Fatalf("the node that brought IPv6 was not credited: %q", got)
	}
	// A country need is never credited to a node validated before it was opened.
	row = NeedRow{NeedSpec: NeedSpec{ScopeType: "country", ScopeKey: "country:MN:density", Country: "MN"}, ID: "y", Status: "open", OpenedAt: t0.AddDate(0, -1, 0)}
	if got := attribute(&row, []NodeFacts{old}, t0); got != "" {
		t.Fatalf("an older node was credited: %q", got)
	}
}

func TestMatchesNeed(t *testing.T) {
	n := testNode("a", func(n *NodeFacts) {
		n.Country, n.RegionCode, n.ASN, n.NetworkType, n.HasIPv6 = "BR", "SP", 100, "RES", true
	})
	cases := []struct {
		need NeedSpec
		want bool
	}{
		{NeedSpec{ScopeType: "country", Country: "BR"}, true},
		{NeedSpec{ScopeType: "country", Country: "AR"}, false},
		{NeedSpec{ScopeType: "region", Country: "BR", RegionCode: "SP"}, true},
		{NeedSpec{ScopeType: "region", Country: "BR", RegionCode: "RJ"}, false},
		{NeedSpec{ScopeType: "asn", Country: "BR", ASN: 100}, true},
		{NeedSpec{ScopeType: "asn", Country: "BR", ASN: 101}, false},
		{NeedSpec{ScopeType: "asn", Country: "AR", ASN: 100}, false},
		{NeedSpec{ScopeType: "access_type", Country: "BR", NetworkType: "RES"}, true},
		{NeedSpec{ScopeType: "access_type", Country: "BR", NetworkType: "MOB"}, false},
		{NeedSpec{ScopeType: "ipv6", Country: "BR"}, true},
		{NeedSpec{ScopeType: "other", Country: "BR"}, false},
	}
	for _, c := range cases {
		if got := matchesNeed(&n, &c.need); got != c.want {
			t.Errorf("matchesNeed(%+v) = %v, want %v", c.need, got, c.want)
		}
	}
}

func TestPledgeLifecycle(t *testing.T) {
	pledgedAt := t0.Add(-10 * 24 * time.Hour)
	need := func(status, closedBy string) map[string]NeedRow {
		return map[string]NeedRow{"need-1": {
			NeedSpec: NeedSpec{ScopeType: "access_type", ScopeKey: "access_type:MN:RES", Country: "MN", NetworkType: "RES"},
			ID:       "need-1", Status: status, OpenedAt: t0.AddDate(0, -3, 0), ClosedByNodeID: closedBy,
		}}
	}
	node := func(id, owner, networkType string, validated time.Time) NodeFacts {
		return testNode(id, func(n *NodeFacts) {
			n.OwnerID, n.Country, n.NetworkType, n.ValidatedAt = owner, "MN", networkType, ptr(validated)
		})
	}
	pledge := func(created time.Time) []Pledge {
		return []Pledge{{ID: "p1", UserID: "u1", NeedID: "need-1", Status: "open", CreatedAt: created}}
	}
	cases := []struct {
		name    string
		pledges []Pledge
		needs   map[string]NeedRow
		nodes   []NodeFacts
		now     time.Time
		want    *PledgeChange
	}{
		{"open need, no node yet: stays open", pledge(pledgedAt), need("open", ""), nil, t0, nil},
		{"the pledger's node arrives in scope after the pledge", pledge(pledgedAt), need("open", ""),
			[]NodeFacts{node("mine", "u1", "RES", pledgedAt.Add(time.Hour))}, t0, &PledgeChange{"p1", "fulfilled", "mine"}},
		{"the pledger's node was there before the pledge", pledge(pledgedAt), need("open", ""),
			[]NodeFacts{node("mine", "u1", "RES", pledgedAt.Add(-time.Hour))}, t0, nil},
		{"the pledger's node is outside the scope", pledge(pledgedAt), need("open", ""),
			[]NodeFacts{node("mine", "u1", "DC", pledgedAt.Add(time.Hour))}, t0, nil},
		{"somebody else's node arrives: stays open", pledge(pledgedAt), need("open", ""),
			[]NodeFacts{node("theirs", "u2", "RES", pledgedAt.Add(time.Hour))}, t0, nil},
		{"the need is closed by the pledger's node", pledge(pledgedAt), need("closed", "mine"),
			[]NodeFacts{node("mine", "u1", "RES", pledgedAt.Add(-time.Hour))}, t0, &PledgeChange{"p1", "fulfilled", "mine"}},
		{"the need is closed by somebody else", pledge(pledgedAt), need("closed", "theirs"),
			[]NodeFacts{node("theirs", "u2", "RES", pledgedAt.Add(time.Hour))}, t0, &PledgeChange{"p1", "expired", ""}},
		{"the need is closed without attribution", pledge(pledgedAt), need("closed", ""), nil, t0, &PledgeChange{"p1", "expired", ""}},
		{"89 days old: stays open", pledge(t0.Add(-89 * 24 * time.Hour)), need("open", ""), nil, t0, nil},
		{"90 days old: expires", pledge(t0.Add(-90 * 24 * time.Hour)), need("open", ""), nil, t0, &PledgeChange{"p1", "expired", ""}},
		{"a withdrawn pledge is left alone", []Pledge{{ID: "p1", UserID: "u1", NeedID: "need-1", Status: "withdrawn", CreatedAt: t0.AddDate(-1, 0, 0)}}, need("open", ""), nil, t0, nil},
		{"a pledge for an unknown need is left alone", []Pledge{{ID: "p1", UserID: "u1", NeedID: "gone", Status: "open", CreatedAt: t0.AddDate(-1, 0, 0)}}, need("open", ""), nil, t0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolvePledges(c.pledges, c.needs, c.nodes, c.now)
			switch {
			case c.want == nil && len(got) != 0:
				t.Fatalf("changes = %+v, want none", got)
			case c.want != nil && (len(got) != 1 || got[0] != *c.want):
				t.Fatalf("changes = %+v, want %+v", got, *c.want)
			}
		})
	}
}

func TestSuggestNeeds(t *testing.T) {
	needs := ComputeNeeds(inCountry("DE", 2), t0, nil, nil)
	rows := make([]NeedRow, len(needs))
	for i, n := range needs {
		rows[i] = NeedRow{NeedSpec: n, ID: fmt.Sprint(i), Status: "open"}
	}
	got := SuggestNeeds(rows, []string{"DE"}, 8)
	if len(got) != 8 {
		t.Fatalf("%d suggestions, want 8", len(got))
	}
	de, _ := countryByCode("DE")
	ownCount := 0
	for i, r := range got {
		if r.Country == "DE" {
			if i != ownCount {
				t.Fatalf("a need of the own country is at place %d behind foreign ones", i)
			}
			ownCount++
			continue
		}
		c, _ := countryByCode(r.Country)
		if d := haversineKm(de.Lat, de.Lon, c.Lat, c.Lon); d > 3000 {
			t.Errorf("suggestion %d (%s) is %.0f km away while nearer needs exist", i, r.Country, d)
		}
	}
	if ownCount != 5 {
		t.Fatalf("%d needs of the own country suggested, want 5", ownCount)
	}
	// The first foreign suggestions are neighbours, not the largest countries.
	if c := got[5].Country; c == "IN" || c == "CN" {
		t.Errorf("first foreign suggestion is %s", c)
	}
	// Without own nodes the highest priorities are suggested.
	got = SuggestNeeds(rows, nil, 3)
	if len(got) != 3 || got[0].Priority < got[1].Priority || got[1].Priority < got[2].Priority || got[0].Priority != needs[0].Priority {
		t.Fatalf("suggestions without own nodes: %+v", got)
	}
	if got := SuggestNeeds(nil, []string{"DE"}, 8); len(got) != 0 {
		t.Fatalf("suggestions from nothing: %+v", got)
	}
}
