package community

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func daysAgo(d float64) *time.Time {
	t := t0.Add(-time.Duration(d * 24 * float64(time.Hour)))
	return &t
}

// plainNode is a counted node that earns nothing by itself: young, data
// center, no IPv6, short history.
func plainNode(id string, mods ...func(*NodeFacts)) NodeFacts {
	return testNode(id, append([]func(*NodeFacts){func(n *NodeFacts) {
		n.ContributingSince, n.TrustedSince, n.ValidatedAt = daysAgo(10), daysAgo(10), daysAgo(10)
		n.Uptime90d, n.UptimeDays90 = ptr(0.95), 10
	}}, mods...)...)
}

func factsOf(nodes ...NodeFacts) OperatorFacts {
	f := OperatorFacts{UserID: "u1", Nodes: nodes, Counted: map[string]bool{}}
	for _, n := range nodes {
		f.Counted[n.ID] = true
	}
	return f
}

// highest returns the highest grade per key; single-grade distinctions map to 0.
func highest(awards []Award) map[string]int {
	m := map[string]int{}
	for _, a := range awards {
		if g, ok := m[a.Key]; !ok || a.Grade > g {
			m[a.Key] = a.Grade
		}
	}
	return m
}

func wantGrade(t *testing.T, what string, awards []Award, key string, grade int) {
	t.Helper()
	g, ok := highest(awards)[key]
	if grade < 0 {
		if ok {
			t.Errorf("%s: %s awarded (grade %d), want none", what, key, g)
		}
		return
	}
	if !ok || g != grade {
		t.Errorf("%s: %s grade = %d (held %v), want %d", what, key, g, ok, grade)
	}
}

func TestCatalog(t *testing.T) {
	st := defaultSettings()
	until := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	st.FoundingUntil, st.EarlyAdopterUntil = &until, &until
	want := []string{"founding_contributor", "early_adopter", "network_pioneer", "ipv6_pioneer", "gap_closer",
		"long_term_operator", "high_availability", "trusted_source", "multi_network_operator",
		"multi_region_operator", "access_network_contributor", "anchor_host"}
	cat := Catalog(st)
	if len(cat) != len(want) {
		t.Fatalf("catalog has %d entries, want %d", len(cat), len(want))
	}
	categories := map[string]bool{"founding": true, "coverage": true, "network": true, "reliability": true, "quality": true, "longevity": true}
	for i, d := range cat {
		if d.Key != want[i] {
			t.Errorf("entry %d is %s, want %s", i, d.Key, want[i])
		}
		if d.Name == "" || d.Description == "" || d.Criteria == "" || !categories[d.Category] {
			t.Errorf("%s: incomplete: %+v", d.Key, d)
		}
		if d.Graded() != (len(d.Thresholds) > 0) || (d.Graded() && len(d.Thresholds) != d.Grades) || d.Grades < 1 || d.Grades > 3 {
			t.Errorf("%s: grades %d and thresholds %v do not fit", d.Key, d.Grades, d.Thresholds)
		}
		for _, text := range []string{d.Name, d.Description, d.Criteria} {
			if strings.ContainsAny(text, "!–—") || strings.Contains(text, " - ") {
				t.Errorf("%s: text breaks the writing rules: %q", d.Key, text)
			}
		}
		if d.Limited != (d.Key == "founding_contributor" || d.Key == "early_adopter") {
			t.Errorf("%s: limited = %v", d.Key, d.Limited)
		}
	}
	if !strings.Contains(cat[0].Criteria, "1 January 2027") || !strings.Contains(cat[0].Criteria, "100") {
		t.Errorf("founding criteria do not state the cutoffs: %q", cat[0].Criteria)
	}
	st.FoundingUntil, st.FoundingMaxNumber, st.EarlyAdopterUntil = nil, nil, nil
	for _, d := range Catalog(st)[:2] {
		if !strings.Contains(d.Criteria, "cannot be earned") {
			t.Errorf("%s without cutoff: %q", d.Key, d.Criteria)
		}
	}
}

func TestLimitedDistinctions(t *testing.T) {
	cutoff := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	before, at, after := cutoff.Add(-time.Second), cutoff, cutoff.Add(time.Second)
	cases := []struct {
		name            string
		foundingUntil   *time.Time
		foundingMax     *int
		earlyUntil      *time.Time
		firstNodeAt     *time.Time
		member          *int
		founding, early bool
	}{
		{"first node one second before both cutoffs", &cutoff, nil, &cutoff, &before, ptr(500), true, true},
		{"first node exactly at the cutoff", &cutoff, nil, &cutoff, &at, ptr(500), false, false},
		{"first node after the cutoff", &cutoff, nil, &cutoff, &after, ptr(500), false, false},
		{"late, but member number within the limit", &cutoff, ptr(100), &cutoff, &after, ptr(100), true, false},
		{"late, member number one above the limit", &cutoff, ptr(100), &cutoff, &after, ptr(101), false, false},
		{"number limit only, no time cutoff", nil, ptr(100), nil, &before, ptr(7), true, false},
		{"no cutoffs set", nil, nil, nil, &before, ptr(1), false, false},
		{"no validated node yet", &cutoff, ptr(100), &cutoff, nil, nil, false, false},
		{"early cutoff later than founding cutoff", &before, nil, &after, &at, ptr(900), false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := defaultSettings()
			st.FoundingUntil, st.FoundingMaxNumber, st.EarlyAdopterUntil = c.foundingUntil, c.foundingMax, c.earlyUntil
			f := factsOf(plainNode("a"))
			f.FirstNodeAt, f.MemberNumber = c.firstNodeAt, c.member
			awards := Evaluate(f, st, t0)
			_, founding := highest(awards)["founding_contributor"]
			_, early := highest(awards)["early_adopter"]
			if founding != c.founding || early != c.early {
				t.Fatalf("founding %v early %v, want %v %v", founding, early, c.founding, c.early)
			}
			for _, a := range awards {
				if a.Key == "founding_contributor" && a.Context["member_number"] != *c.member {
					t.Errorf("founding context = %v, want member number %d", a.Context, *c.member)
				}
			}
		})
	}
	// The limited ones depend on the first validated node only: a node that
	// joins today does not earn them, and neither does today's date matter.
	st := defaultSettings()
	st.FoundingUntil, st.FoundingMaxNumber, st.EarlyAdopterUntil = &cutoff, nil, &cutoff
	f := factsOf(plainNode("a"))
	f.FirstNodeAt = &before
	for _, now := range []time.Time{cutoff.Add(-time.Hour), t0, t0.AddDate(5, 0, 0)} {
		wantGrade(t, "evaluated at "+now.Format(time.DateOnly), Evaluate(f, st, now), "founding_contributor", 0)
		wantGrade(t, "evaluated at "+now.Format(time.DateOnly), Evaluate(f, st, now), "early_adopter", 0)
	}
}

func TestComputeFirsts(t *testing.T) {
	at := func(d int) *time.Time { return daysAgo(float64(100 - d)) }
	nodes := []NodeFacts{
		// u1 is first in MN and in AS 100 (size unknown).
		plainNode("n1", func(n *NodeFacts) { n.OwnerID, n.Country, n.ASN, n.ValidatedAt = "u1", "MN", 100, at(1) }),
		// u2 comes second to MN, but is first in AS 200 (large) and brings the first IPv6.
		plainNode("n2", func(n *NodeFacts) {
			n.OwnerID, n.Country, n.ASN, n.ValidatedAt, n.HasIPv6 = "u2", "MN", 200, at(2), true
		}),
		// u3 is first in AS 300, which announces too few prefixes to count.
		plainNode("n3", func(n *NodeFacts) { n.OwnerID, n.Country, n.ASN, n.ValidatedAt = "u3", "MN", 300, at(3) }),
		// Not validated: no first.
		plainNode("n4", func(n *NodeFacts) {
			n.OwnerID, n.Country, n.ASN, n.ValidatedAt, n.TrustLevel = "u4", "KG", 400, at(0), "pending"
		}),
		// A platform node (no owner) can hold a first; nobody gets a distinction for it.
		plainNode("n5", func(n *NodeFacts) { n.OwnerID, n.Country, n.ASN, n.ValidatedAt = "", "TJ", 500, at(4) }),
	}
	ases := map[int64]ASInfo{200: {ASN: 200, Prefixes: ptr(8)}, 300: {ASN: 300, Prefixes: ptr(7)}}
	existing := map[string]bool{}
	firsts := ComputeFirsts(nodes, existing, ases)
	got := map[string]First{}
	for _, f := range firsts {
		got[f.Kind+"|"+f.ScopeKey] = f
	}
	expect := map[string]struct {
		node   string
		counts bool
	}{
		"country|MN": {"n1", true}, "asn|100": {"n1", true}, "asn|200": {"n2", true}, "asn|300": {"n3", false},
		"ipv6|MN": {"n2", true}, "ipv6_early|n2": {"n2", false}, "country|TJ": {"n5", true}, "asn|500": {"n5", true},
	}
	if len(got) != len(expect) {
		t.Fatalf("firsts = %v, want %d entries", keysOf(got), len(expect))
	}
	for k, e := range expect {
		f, ok := got[k]
		if !ok || f.NodeID != e.node || f.counts() != e.counts {
			t.Errorf("%s: got %+v (present %v), want node %s counts %v", k, f, ok, e.node, e.counts)
		}
	}
	// Idempotent: a second pass over the same world records nothing.
	if again := ComputeFirsts(nodes, existing, ases); len(again) != 0 {
		t.Fatalf("second pass recorded %+v", again)
	}
	// A first stays with its holder when an older node shows up later in the
	// input (for instance after a restore).
	nodes = append(nodes, plainNode("n0", func(n *NodeFacts) { n.OwnerID, n.Country, n.ASN, n.ValidatedAt = "u9", "MN", 100, at(0) }))
	if again := ComputeFirsts(nodes, existing, ases); len(again) != 0 {
		t.Fatalf("an existing first was taken over: %+v", again)
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestNetworkPioneerGrades(t *testing.T) {
	st := defaultSettings()
	mk := func(counting, notCounting int) OperatorFacts {
		f := factsOf(plainNode("a"))
		for i := 0; i < counting; i++ {
			kind, key, ctx := "asn", strconv.Itoa(1000+i), map[string]any{"asn": int64(1000 + i), "counts": true}
			if i == 0 {
				kind, key, ctx = "country", "MN", map[string]any{"country": "MN"}
			}
			f.Firsts = append(f.Firsts, First{Kind: kind, ScopeKey: key, NodeID: "a", UserID: "u1", At: t0.Add(time.Duration(i) * time.Hour), Context: ctx})
		}
		for i := 0; i < notCounting; i++ {
			f.Firsts = append(f.Firsts, First{Kind: "asn", ScopeKey: strconv.Itoa(9000 + i), NodeID: "a", UserID: "u1", At: t0.Add(-time.Hour), Context: map[string]any{"asn": int64(9000 + i), "counts": false}})
		}
		return f
	}
	for _, c := range []struct{ counting, small, grade int }{
		{0, 0, -1}, {0, 20, -1}, {1, 0, 1}, {4, 30, 1}, {5, 0, 2}, {14, 0, 2}, {15, 0, 3}, {40, 0, 3},
	} {
		wantGrade(t, fmt.Sprintf("%d firsts, %d in small networks", c.counting, c.small), Evaluate(mk(c.counting, c.small), st, t0), "network_pioneer", c.grade)
	}
	// Every reached grade is a row of its own, and the context names the earliest first.
	awards := Evaluate(mk(5, 0), st, t0)
	n := 0
	for _, a := range awards {
		if a.Key == "network_pioneer" {
			n++
			if a.Context["country"] != "MN" || a.Context["firsts"] != 5 || a.NodeID != "a" {
				t.Errorf("context = %v node %q", a.Context, a.NodeID)
			}
		}
	}
	if n != 2 {
		t.Fatalf("grade II reached, %d rows returned, want grades I and II", n)
	}
}

func TestIPv6Pioneer(t *testing.T) {
	st := defaultSettings()
	// country builds `others` validated nodes in KG, the first `v6` of them with IPv6, then the candidate.
	run := func(others, v6 int) (map[string]First, []Award) {
		var nodes []NodeFacts
		for i := 0; i < others; i++ {
			nodes = append(nodes, plainNode(fmt.Sprintf("o%02d", i), func(n *NodeFacts) {
				n.OwnerID, n.Country, n.ASN, n.ValidatedAt, n.HasIPv6 = "other", "KG", 1, daysAgo(float64(50-i)), i < v6
			}))
		}
		cand := plainNode("cand", func(n *NodeFacts) {
			n.OwnerID, n.Country, n.ASN, n.ValidatedAt, n.HasIPv6 = "u1", "KG", 1, daysAgo(20), true
			n.IPv6Since = daysAgo(5)
		})
		nodes = append(nodes, cand)
		got := map[string]First{}
		f := factsOf(cand)
		for _, fi := range ComputeFirsts(nodes, map[string]bool{}, nil) {
			got[fi.Kind+"|"+fi.ScopeKey] = fi
			if fi.UserID == "u1" {
				f.Firsts = append(f.Firsts, fi)
			}
		}
		return got, Evaluate(f, st, t0)
	}
	for _, c := range []struct {
		others, v6 int
		want       bool
		why        string
	}{
		{0, 0, true, "first IPv6 node of the country, no other nodes"},
		{9, 0, true, "first IPv6 node of the country among nine"},
		{6, 1, true, "1 of 6 others had IPv6 (16.7 %)"},
		{5, 1, false, "1 of 5 others had IPv6 (20 %, not below)"},
		{4, 1, false, "only 4 others: the share says nothing"},
		{10, 1, true, "1 of 10 others (10 %)"},
		{10, 2, false, "2 of 10 others (20 %)"},
		{10, 6, false, "IPv6 is common"},
	} {
		firsts, awards := run(c.others, c.v6)
		_, got := highest(awards)["ipv6_pioneer"]
		if got != c.want {
			t.Errorf("%s: awarded %v, want %v (firsts %v)", c.why, got, c.want, firsts["ipv6_early|cand"])
		}
		if f, ok := firsts["ipv6_early|cand"]; !ok || !f.At.Equal(*daysAgo(5)) {
			t.Errorf("%s: the IPv6 arrival of the candidate is %v, want the time IPv6 first worked", c.why, f.At)
		}
	}
}

func TestGapCloserGrades(t *testing.T) {
	st := defaultSettings()
	for _, c := range []struct{ closed, grade int }{{0, -1}, {1, 1}, {2, 1}, {3, 2}, {9, 2}, {10, 3}, {25, 3}} {
		f := factsOf(plainNode("a"))
		for i := 0; i < c.closed; i++ {
			f.Closures = append(f.Closures, NeedClosure{NeedID: fmt.Sprint("need", i), ScopeType: "country", Country: "MN", ReasonCode: "no_nodes", NodeID: "a", At: t0.Add(-time.Duration(i) * time.Hour)})
		}
		awards := Evaluate(f, st, t0)
		wantGrade(t, fmt.Sprintf("%d closed needs", c.closed), awards, "gap_closer", c.grade)
		for _, a := range awards {
			if a.Key == "gap_closer" && (a.Context["closed"] != c.closed || a.Context["need"] != "no_nodes" || a.Context["country"] != "MN") {
				t.Errorf("context = %v", a.Context)
			}
		}
	}
	// A closed need stays on record when the node is gone: the count comes from
	// the closures, not from the nodes.
	f := OperatorFacts{UserID: "u1", Counted: map[string]bool{}, Closures: []NeedClosure{{NeedID: "x", ReasonCode: "no_ipv6", NodeID: "gone", At: t0}}}
	wantGrade(t, "closure of a retired node", Evaluate(f, st, t0), "gap_closer", 1)
}

func TestLongTermOperatorGrades(t *testing.T) {
	st := defaultSettings()
	for _, c := range []struct {
		days  float64
		grade int
	}{{0, -1}, {182.9, -1}, {183, 1}, {364.9, 1}, {365, 2}, {729.9, 2}, {730, 3}, {2000, 3}} {
		f := factsOf(plainNode("a", func(n *NodeFacts) { n.ContributingSince = daysAgo(c.days) }))
		wantGrade(t, fmt.Sprintf("%.1f days", c.days), Evaluate(f, st, t0), "long_term_operator", c.grade)
	}
	// Two nodes of 100 days are not one node of 200 days.
	f := factsOf(plainNode("a", func(n *NodeFacts) { n.ContributingSince = daysAgo(100) }), plainNode("b", func(n *NodeFacts) { n.ContributingSince = daysAgo(100) }))
	wantGrade(t, "two nodes of 100 days", Evaluate(f, st, t0), "long_term_operator", -1)
	// A node without a start of contribution has no days.
	f = factsOf(plainNode("a", func(n *NodeFacts) { n.ContributingSince = nil }))
	wantGrade(t, "no contribution start", Evaluate(f, st, t0), "long_term_operator", -1)
}

func TestHighAvailabilityGrades(t *testing.T) {
	st := defaultSettings()
	for _, c := range []struct {
		uptime  *float64
		days    float64
		history int
		grade   int
	}{
		{ptr(0.9949), 120, 90, -1}, {ptr(0.995), 120, 90, 1}, {ptr(0.9989), 120, 90, 1}, {ptr(0.999), 120, 90, 2}, {ptr(1.0), 120, 90, 2},
		{ptr(1.0), 89, 89, -1},  // not contributing for 90 days yet
		{ptr(1.0), 120, 84, -1}, // too little heartbeat history in the window
		{ptr(1.0), 90, 85, 2},   // exactly at both limits
		{nil, 120, 90, -1},      // uptime unknown is not 100 %
	} {
		f := factsOf(plainNode("a", func(n *NodeFacts) {
			n.Uptime90d, n.ContributingSince, n.UptimeDays90 = c.uptime, daysAgo(c.days), c.history
		}))
		wantGrade(t, fmt.Sprintf("uptime %v, %.0f days, %d days of history", c.uptime, c.days, c.history), Evaluate(f, st, t0), "high_availability", c.grade)
	}
}

func TestTrustedSourceGrades(t *testing.T) {
	st := defaultSettings()
	for _, c := range []struct {
		days  float64
		level string
		grade int
	}{{89.9, "trusted", -1}, {90, "trusted", 1}, {180, "trusted", 2}, {364.9, "trusted", 2}, {365, "trusted", 3}, {400, "reduced", -1}} {
		f := factsOf(plainNode("a", func(n *NodeFacts) { n.TrustedSince, n.TrustLevel = daysAgo(c.days), c.level }))
		wantGrade(t, fmt.Sprintf("%.1f days at %s", c.days, c.level), Evaluate(f, st, t0), "trusted_source", c.grade)
	}
	f := factsOf(plainNode("a", func(n *NodeFacts) { n.TrustedSince = nil }))
	wantGrade(t, "trusted, start unknown", Evaluate(f, st, t0), "trusted_source", -1)
}

func TestMultiNetworkAndMultiRegionGrades(t *testing.T) {
	st := defaultSettings()
	countries := []string{"DE", "FR", "MN", "KG", "TJ", "BR", "US", "JP", "IN", "AU", "CA", "ZA"}
	for _, c := range []struct{ n, grade int }{{1, -1}, {2, -1}, {3, 1}, {4, 1}, {5, 2}, {9, 2}, {10, 3}, {12, 3}} {
		var byASN, byCountry, sameASN []NodeFacts
		for i := 0; i < c.n; i++ {
			byASN = append(byASN, plainNode(fmt.Sprint("a", i), func(n *NodeFacts) { n.ASN = int64(100 + i) }))
			byCountry = append(byCountry, plainNode(fmt.Sprint("c", i), func(n *NodeFacts) { n.Country = countries[i] }))
			sameASN = append(sameASN, plainNode(fmt.Sprint("s", i)))
		}
		what := fmt.Sprintf("%d nodes", c.n)
		a := Evaluate(factsOf(byASN...), st, t0)
		wantGrade(t, what+" in distinct networks", a, "multi_network_operator", c.grade)
		wantGrade(t, what+" in distinct networks, one country", a, "multi_region_operator", -1)
		b := Evaluate(factsOf(byCountry...), st, t0)
		wantGrade(t, what+" in distinct countries", b, "multi_region_operator", c.grade)
		wantGrade(t, what+" in distinct countries, one network", b, "multi_network_operator", -1)
		wantGrade(t, what+" in one network", Evaluate(factsOf(sameASN...), st, t0), "multi_network_operator", -1)
	}
}

func TestAccessNetworkContributorAndAnchorHost(t *testing.T) {
	st := defaultSettings()
	for _, c := range []struct {
		networkType string
		days        float64
		want        int
	}{{"RES", 90, 0}, {"MOB", 90, 0}, {"RES", 89.9, -1}, {"DC", 500, -1}, {"ENT", 500, -1}, {"UNK", 500, -1}} {
		f := factsOf(plainNode("a", func(n *NodeFacts) { n.NetworkType, n.ContributingSince = c.networkType, daysAgo(c.days) }))
		wantGrade(t, fmt.Sprintf("%s for %.1f days", c.networkType, c.days), Evaluate(f, st, t0), "access_network_contributor", c.want)
	}
	wantGrade(t, "anchor", Evaluate(factsOf(plainNode("a", func(n *NodeFacts) { n.Role = "anchor" })), st, t0), "anchor_host", 0)
	wantGrade(t, "probe", Evaluate(factsOf(plainNode("a")), st, t0), "anchor_host", -1)
}

func TestNodesThatDoNotCountEarnNothing(t *testing.T) {
	st := defaultSettings()
	strong := func(id string, i int) NodeFacts {
		return testNode(id, func(n *NodeFacts) {
			n.Role, n.NetworkType, n.ASN, n.Country = "anchor", "RES", int64(100+i), []string{"DE", "FR", "MN"}[i]
		})
	}
	f := factsOf(strong("a", 0), strong("b", 1), strong("c", 2))
	if got := highest(Evaluate(f, st, t0)); len(got) != 7 {
		t.Fatalf("counted nodes earn %v, want 7 distinctions", got)
	}
	f.Counted = map[string]bool{}
	if got := Evaluate(f, st, t0); len(got) != 0 {
		t.Fatalf("nodes that do not count earned %+v", got)
	}
}

func TestAwardingIsIdempotentAndNeverTakesAway(t *testing.T) {
	st := defaultSettings()
	f := factsOf(testNode("a", func(n *NodeFacts) { n.NetworkType = "RES" }))
	awards := Evaluate(f, st, t0)
	if len(awards) == 0 {
		t.Fatal("nothing awarded")
	}
	existing := map[string]bool{}
	first := MissingAwards(awards, existing)
	if len(first) != len(awards) {
		t.Fatalf("first pass awards %d of %d", len(first), len(awards))
	}
	for _, a := range first {
		key := a.Key + "|" + strconv.Itoa(a.Grade)
		if existing[key] {
			t.Fatalf("%s returned twice in one pass", key)
		}
		existing[key] = true
	}
	// Second pass, same facts: nothing new.
	if again := MissingAwards(Evaluate(f, st, t0), existing); len(again) != 0 {
		t.Fatalf("second pass awards %+v", again)
	}
	// The node goes away. The evaluation now justifies nothing, and the engine
	// has no way to express a removal: what is on record stays on record.
	f.Counted = map[string]bool{}
	if now := Evaluate(f, st, t0); len(now) != 0 {
		t.Fatalf("still justified: %+v", now)
	}
	if again := MissingAwards(Evaluate(f, st, t0), existing); len(again) != 0 {
		t.Fatalf("awards after the node left: %+v", again)
	}
	// A revoked row is on record too, so it is not awarded again.
	f = factsOf(testNode("a", func(n *NodeFacts) { n.NetworkType = "RES" }))
	revoked := map[string]bool{"access_network_contributor|0": true}
	for _, a := range MissingAwards(Evaluate(f, st, t0), revoked) {
		if a.Key == "access_network_contributor" {
			t.Fatal("a revoked distinction was awarded again")
		}
	}
}

func TestProgress(t *testing.T) {
	st := defaultSettings()
	f := factsOf(
		plainNode("a", func(n *NodeFacts) {
			n.ContributingSince, n.TrustedSince, n.Uptime90d, n.UptimeDays90 = daysAgo(200.7), daysAgo(100.2), ptr(0.99712), 90
		}),
		plainNode("b", func(n *NodeFacts) { n.ASN, n.Country = 3320, "FR" }),
	)
	f.Closures = []NeedClosure{{NeedID: "x", ReasonCode: "no_nodes", NodeID: "a", At: t0}}
	held := highest(Evaluate(f, st, t0))
	got := map[string]AchievementProgress{}
	for _, p := range Progress(f, st, t0, held) {
		got[p.Key] = p
	}
	want := map[string]AchievementProgress{
		"network_pioneer":        {"network_pioneer", 1, 0, 1, "nodes"},
		"gap_closer":             {"gap_closer", 2, 1, 3, "nodes"},
		"long_term_operator":     {"long_term_operator", 2, 200, 365, "days"},
		"high_availability":      {"high_availability", 2, 99.712, 99.9, "percent"},
		"trusted_source":         {"trusted_source", 2, 100, 180, "days"},
		"multi_network_operator": {"multi_network_operator", 1, 2, 3, "networks"},
		"multi_region_operator":  {"multi_region_operator", 1, 2, 3, "countries"},
	}
	if len(got) != len(want) {
		t.Fatalf("progress = %+v", got)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: got %+v, want %+v", k, got[k], w)
		}
	}
	// The highest grade has no next step.
	held["trusted_source"] = 3
	for _, p := range Progress(f, st, t0, held) {
		if p.Key == "trusted_source" {
			t.Fatalf("progress beyond the highest grade: %+v", p)
		}
	}
}

func TestMilestoneReached(t *testing.T) {
	for _, c := range []struct{ count, want int }{
		{0, 0}, {99, 0}, {100, 100}, {199, 100}, {250, 200}, {999, 900}, {1000, 1000}, {1999, 1000}, {2500, 2000},
		{9999, 9000}, {10000, 10000}, {19999, 10000}, {25000, 20000}, {123456, 120000},
	} {
		if got := milestoneReached(c.count); got != c.want {
			t.Errorf("milestoneReached(%d) = %d, want %d", c.count, got, c.want)
		}
	}
}

func TestValidGrade(t *testing.T) {
	idx := catalogIndex(defaultSettings())
	for _, c := range []struct {
		key   string
		grade int
		want  bool
	}{
		{"anchor_host", 0, true}, {"anchor_host", 1, false}, {"trusted_source", 0, false}, {"trusted_source", 1, true},
		{"trusted_source", 3, true}, {"trusted_source", 4, false}, {"high_availability", 2, true}, {"high_availability", 3, false},
	} {
		if got := idx[c.key].ValidGrade(c.grade); got != c.want {
			t.Errorf("%s grade %d valid = %v, want %v", c.key, c.grade, got, c.want)
		}
	}
}
