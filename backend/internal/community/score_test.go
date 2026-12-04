package community

import (
	"fmt"
	"math"
	"math/rand"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

// testNode is a healthy, long-running data-center node in Germany.
func testNode(id string, mods ...func(*NodeFacts)) NodeFacts {
	n := NodeFacts{
		ID: id, OwnerID: "owner", Status: "online", TrustLevel: "trusted", TrustScore: 100, Role: "probe",
		Country: "DE", City: "Frankfurt", NetworkType: "DC", ASN: 24940, ASName: "Example Hosting",
		RegisteredAt: t0.AddDate(-2, 0, 0), LastHeartbeatAt: ptr(t0.Add(-time.Minute)),
		Uptime30d: ptr(1.0), Uptime90d: ptr(1.0), UptimeDays90: 90, HeartbeatStability: ptr(1.0), Interruptions30d: ptr(0),
		ClockOffsetMs: ptr(int64(0)), ValidatedAt: ptr(t0.AddDate(-2, 0, 0)),
		ContributingSince: ptr(t0.Add(-time.Duration(longevityFullDays * 24 * float64(time.Hour)))),
		TrustedSince:      ptr(t0.AddDate(-2, 0, 0)),
	}
	for _, m := range mods {
		m(&n)
	}
	return n
}

func score(nodes []NodeFacts, population []NodeFacts) OperatorScore {
	return ScoreOperator(nodes, BuildPopulation(population, t0), t0, ScoreParams{MinNodeAgeDays: 7})
}

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s = %.6f, want %.6f", what, got, want)
	}
}

func TestUptimeCurve(t *testing.T) {
	for _, c := range []struct{ in, want float64 }{
		{0.5, 0}, {0.90, 0}, {0.945, 0.35}, {0.99, 0.7}, {0.9945, 0.85}, {0.999, 1}, {1, 1},
	} {
		near(t, fmt.Sprintf("uptimeCurve(%v)", c.in), uptimeCurve(c.in), c.want)
	}
}

func TestScarcity(t *testing.T) {
	near(t, "only node", scarcity(1, 3), 1)
	near(t, "two nodes, k=3", scarcity(2, 3), 0.75)
	near(t, "four nodes, k=3", scarcity(4, 3), 0.5)
	near(t, "zero is treated as one", scarcity(0, 3), 1)
	// Smoothing: one more node never changes the value by more than 1/(k+1).
	for k := 1.0; k <= 40; k++ {
		for n := 1; n < 200; n++ {
			if step := scarcity(n, k) - scarcity(n+1, k); step < 0 || step > 1/(k+1)+1e-12 {
				t.Fatalf("scarcity step at n=%d k=%v is %v", n, k, step)
			}
		}
	}
}

func TestNodeReliabilityAndQualityByHand(t *testing.T) {
	n := testNode("a", func(n *NodeFacts) {
		n.Uptime30d, n.Uptime90d = ptr(0.995), ptr(0.97)
		n.HeartbeatStability, n.Interruptions30d = ptr(0.98), ptr(2)
		n.TrustScore, n.Agreement, n.ClockOffsetMs = 80, ptr(0.9), ptr(int64(-525))
	})
	// 0.45*(0.7+0.3*5/9) + 0.25*(0.7*7/9) + 0.20*0.98 + 0.10*0.8
	near(t, "reliability", reliabilityOf(&n), 0.45*(0.7+0.3*5.0/9)+0.25*(0.7*7.0/9)+0.196+0.08)
	near(t, "reliability literal", reliabilityOf(&n), 0.802111111)
	// 0.50*0.8 + 0.30*0.9 + 0.20*(1-(525-50)/950)
	near(t, "data quality", dataQualityOf(&n), 0.77)

	// Unknown parts are left out and the rest is renormalized.
	n.Agreement, n.ClockOffsetMs = nil, nil
	near(t, "data quality without agreement and clock", dataQualityOf(&n), 0.8)
	// No heartbeat history: reliability is zero, not a guess.
	n.Uptime30d = nil
	near(t, "reliability without history", reliabilityOf(&n), 0)
}

// One residential node, the only validated node in Mongolia and in its
// network, with IPv6, perfect uptime and full longevity.
func TestScoreSingleNodeByHand(t *testing.T) {
	n := testNode("a", func(n *NodeFacts) {
		n.Country, n.City, n.NetworkType, n.ASN, n.HasIPv6 = "MN", "Erdenet", "RES", 17882, true
	})
	if got := NodesWanted(3225167); got != 3 {
		t.Fatalf("NodesWanted(Mongolia) = %d, want 3", got)
	}
	s := score([]NodeFacts{n}, []NodeFacts{n})
	// reliability 1, data quality 1 (trust 100, clock 0, no agreement), longevity 1.
	// coverage  = 0.60*1 + 0.25*1 + 0.15*0 = 0.85
	// diversity = 0.45*1 + 0.30*1 + 0.25*(0.5+0.5*(1-1/2)) = 0.9375
	// One perspective weighs 0.6.
	want := []struct {
		key           string
		value, points float64
	}{
		{"reliability", 0.6, 180}, {"data_quality", 0.6, 150}, {"coverage", 0.51, 102},
		{"network_diversity", 0.5625, 84.4}, {"longevity", 0.6, 60},
	}
	for i, w := range want {
		c := s.Components[i]
		if c.Key != w.key {
			t.Fatalf("component %d is %s, want %s", i, c.Key, w.key)
		}
		near(t, w.key+" value", c.Value, w.value)
		near(t, w.key+" points", c.Points, w.points)
		if c.Explanation == "" || c.MaxPoints != componentMax[i] {
			t.Errorf("%s: explanation or max missing: %+v", w.key, c)
		}
	}
	near(t, "score", s.Score, 576.4)
	if s.Perspectives != 1 || s.NodesCounted != 1 || s.NodesTotal != 1 || s.Countries != 1 || s.ASNs != 1 || s.IPv6Nodes != 1 {
		t.Errorf("counts wrong: %+v", s)
	}
	r := s.Nodes["a"]
	near(t, "node rarity", r.Rarity, round4((200*0.85+150*0.9375)/350))
	near(t, "node points", r.NodePoints, 300+250+170+140.6+100)
	if !r.Counted || !r.IsRepresentative || r.PerspectiveKey == "" {
		t.Errorf("node result wrong: %+v", r)
	}
	codes := map[string]bool{}
	for _, rr := range r.RarityReasons {
		codes[rr.Code] = true
	}
	for _, c := range []string{"only_node_in_country", "only_node_in_asn", "residential_access"} {
		if !codes[c] {
			t.Errorf("rarity reason %s missing: %+v", c, r.RarityReasons)
		}
	}
}

func TestComponentMaximumsAddUp(t *testing.T) {
	var sum float64
	for _, m := range componentMax {
		sum += m
	}
	near(t, "sum of maximums", sum, 1000)
	// The weights of all perspectives add up to at most 1.
	near(t, "perspective weights", firstPerspectiveShare/(1-perspectiveDecay), 1)
}

func TestVolumeIsNotAnInput(t *testing.T) {
	base := []NodeFacts{
		testNode("a", func(n *NodeFacts) { n.Measurements30d, n.TrafficBytes30d = 1000, 1<<20 }),
		testNode("b", func(n *NodeFacts) { n.ASN, n.City, n.Measurements30d = 3320, "Berlin", 500 }),
	}
	want := score(base, base)
	for _, factor := range []int64{0, 10, 1000, 1_000_000} {
		more := append([]NodeFacts(nil), base...)
		for i := range more {
			more[i].Measurements30d *= factor
			more[i].TrafficBytes30d *= factor
		}
		if got := score(more, more); !reflect.DeepEqual(got, want) {
			t.Fatalf("score changed when the volume was multiplied by %d:\n got %+v\nwant %+v", factor, got, want)
		}
	}
}

// distinct builds n identical nodes that differ in what makes a perspective.
func distinct(n int, mod func(i int, node *NodeFacts)) []NodeFacts {
	out := make([]NodeFacts, n)
	for i := range out {
		out[i] = testNode(fmt.Sprintf("n%03d", i), func(node *NodeFacts) { mod(i, node) })
	}
	return out
}

func TestConcaveInNodeCount(t *testing.T) {
	// A fixed population, so that rarity does not move with the test size.
	population := distinct(60, func(i int, n *NodeFacts) { n.OwnerID, n.ASN, n.City = "other", int64(1000+i%5), fmt.Sprintf("p%d", i) })
	cases := map[string]func(i int, n *NodeFacts){
		"distinct networks":            func(i int, n *NodeFacts) { n.ASN, n.City = int64(50000+i), fmt.Sprintf("c%d", i) },
		"one network, distinct cities": func(i int, n *NodeFacts) { n.City = fmt.Sprintf("c%d", i) },
		"one network, one city":        func(i int, n *NodeFacts) {},
		"one /24, different everything": func(i int, n *NodeFacts) {
			n.ASN, n.City, n.IPv4 = int64(50000+i), fmt.Sprintf("c%d", i), netip.MustParseAddr(fmt.Sprintf("192.0.2.%d", i+1))
		},
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			var prev, prevGain float64
			for n := 1; n <= 12; n++ {
				nodes := distinct(n, mod)
				// Rarity is held constant: the population does not include the nodes under test.
				s := score(nodes, population).Score
				gain := s - prev
				if gain < -1e-9 {
					t.Fatalf("score fell from %v to %v at %d nodes", prev, s, n)
				}
				if n > 1 && gain > prevGain+0.11 { // 0.1 is the rounding step of points
					t.Fatalf("gain of node %d (%.2f) is larger than the gain of node %d (%.2f)", n, gain, n-1, prevGain)
				}
				prev, prevGain = s, gain
			}
			one := score(distinct(1, mod), population).Score
			if prev > 1000 || prev < one {
				t.Fatalf("twelve nodes score %v, one scores %v", prev, one)
			}
			if name == "one network, one city" && prev > one*1.11 {
				t.Fatalf("twelve nodes at one vantage point score %v, more than 10 %% above one node (%v)", prev, one)
			}
		})
	}
}

// The worked example of docs/community/contribution-score.md.
func TestTenDataCenterNodesBelowThreeResidentialNodes(t *testing.T) {
	// Operator A: ten data-center nodes at one provider in Germany, in ten
	// cities, excellent uptime. Germany holds 40 other data-center nodes.
	dc := distinct(10, func(i int, n *NodeFacts) {
		n.OwnerID, n.City = "A", fmt.Sprintf("dc-city-%d", i)
		n.Uptime30d, n.Uptime90d, n.TrustScore, n.HasIPv6 = ptr(0.9995), ptr(0.9995), 95, true
	})
	// Operator B: three residential nodes in three countries with few nodes,
	// each the only node of its network, good but not perfect uptime.
	res := []NodeFacts{}
	for i, c := range []struct {
		cc  string
		asn int64
	}{{"MN", 17882}, {"KG", 8449}, {"TJ", 24722}} {
		res = append(res, testNode(fmt.Sprintf("r%d", i), func(n *NodeFacts) {
			n.OwnerID, n.Country, n.City, n.NetworkType, n.ASN, n.HasIPv6 = "B", c.cc, "city-"+c.cc, "RES", c.asn, true
			n.Uptime30d, n.Uptime90d, n.TrustScore, n.Interruptions30d = ptr(0.995), ptr(0.993), 90, ptr(2)
		}))
	}
	others := distinct(40, func(i int, n *NodeFacts) {
		n.ID, n.OwnerID, n.ASN, n.City, n.HasIPv6 = fmt.Sprintf("o%03d", i), "other", int64(60000+i%8), fmt.Sprintf("o%d", i), i%2 == 0
	})
	population := append(append(append([]NodeFacts{}, dc...), res...), others...)
	a, b := score(dc, population), score(res, population)
	for _, s := range []struct {
		name string
		s    OperatorScore
	}{{"A: ten data-center nodes", a}, {"B: three residential nodes", b}} {
		t.Logf("%s: score %.1f, perspectives %d", s.name, s.s.Score, s.s.Perspectives)
		for _, c := range s.s.Components {
			t.Logf("  %-18s value %.4f points %6.1f of %.0f", c.Key, c.Value, c.Points, c.MaxPoints)
		}
	}
	if !(a.Score < 0.8*b.Score) {
		t.Fatalf("ten data-center nodes at one provider score %.1f, three residential nodes %.1f: not clearly below", a.Score, b.Score)
	}
	// The same ten nodes in one city are one perspective and score less still.
	oneCity := distinct(10, func(i int, n *NodeFacts) {
		n.OwnerID = "A"
		n.Uptime30d, n.Uptime90d, n.TrustScore, n.HasIPv6 = ptr(0.9995), ptr(0.9995), 95, true
	})
	c := score(oneCity, population)
	t.Logf("A in one city: score %.1f, perspectives %d", c.Score, c.Perspectives)
	if c.Perspectives != 1 || !(c.Score < a.Score) {
		t.Fatalf("ten nodes in one city: %d perspectives, score %.1f (ten cities: %.1f)", c.Perspectives, c.Score, a.Score)
	}
}

func TestHiddenNodesScoreTheSame(t *testing.T) {
	nodes := []NodeFacts{testNode("a"), testNode("b", func(n *NodeFacts) { n.Country, n.City, n.ASN, n.NetworkType = "MN", "Darkhan", 17882, "RES" })}
	want := score(nodes, nodes)
	hidden := append([]NodeFacts(nil), nodes...)
	for i := range hidden {
		hidden[i].Hidden = true
	}
	if got := score(hidden, hidden); !reflect.DeepEqual(got, want) {
		t.Fatalf("hiding nodes changed the score:\n got %+v\nwant %+v", got, want)
	}
}

func TestNodesThatDoNotCount(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*NodeFacts)
		code string
	}{
		{"pending status", func(n *NodeFacts) { n.Status = "pending" }, "node_pending"},
		{"quarantined status", func(n *NodeFacts) { n.Status = "quarantined" }, "node_quarantined"},
		{"revoked status", func(n *NodeFacts) { n.Status = "revoked" }, "node_revoked"},
		{"retired status", func(n *NodeFacts) { n.Status = "retired" }, "node_retired"},
		{"trust pending", func(n *NodeFacts) { n.TrustLevel = "pending" }, "trust_pending"},
		{"trust quarantined", func(n *NodeFacts) { n.TrustLevel = "quarantined" }, "node_quarantined"},
		{"trust revoked", func(n *NodeFacts) { n.TrustLevel = "revoked" }, "node_revoked"},
		{"never online", func(n *NodeFacts) { n.LastHeartbeatAt = nil }, "never_online"},
		{"younger than the minimum age", func(n *NodeFacts) { n.RegisteredAt = t0.Add(-6 * 24 * time.Hour) }, "too_young"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := testNode("a", c.mod)
			s := score([]NodeFacts{n}, []NodeFacts{n})
			r := s.Nodes["a"]
			if s.Score != 0 || s.NodesCounted != 0 || s.Perspectives != 0 || r.Counted {
				t.Fatalf("node counted: score %v, %+v", s.Score, r)
			}
			if r.NotCountedCode != c.code || r.NotCountedReason == "" {
				t.Fatalf("reason = %q %q, want code %s", r.NotCountedCode, r.NotCountedReason, c.code)
			}
			// It also adds nothing next to a node that counts.
			good := testNode("b", func(n *NodeFacts) { n.ASN, n.City = 3320, "Berlin" })
			alone, both := score([]NodeFacts{good}, []NodeFacts{good}), score([]NodeFacts{good, n}, []NodeFacts{good})
			if both.Score != alone.Score {
				t.Fatalf("a node that does not count changed the score from %v to %v", alone.Score, both.Score)
			}
		})
	}
	// Exactly at the minimum age the node counts.
	n := testNode("a", func(n *NodeFacts) { n.RegisteredAt = t0.Add(-7 * 24 * time.Hour) })
	if s := score([]NodeFacts{n}, []NodeFacts{n}); s.NodesCounted != 1 {
		t.Fatalf("a node of exactly 7 days does not count")
	}
}

func TestReducedTrustCountsHalf(t *testing.T) {
	full := testNode("a")
	reduced := testNode("a", func(n *NodeFacts) { n.TrustLevel = "reduced" })
	a, b := score([]NodeFacts{full}, []NodeFacts{full}), score([]NodeFacts{reduced}, []NodeFacts{reduced})
	for i := range a.Components {
		near(t, a.Components[i].Key+" at reduced trust", b.Components[i].Value, round4(a.Components[i].Value*reducedTrustWeight))
	}
	if !(b.Score < a.Score) || b.NodesCounted != 1 {
		t.Fatalf("reduced trust: score %v, full trust %v", b.Score, a.Score)
	}
}

func TestDeterministic(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	nodes := randomNodes(rng, 40)
	population := append(randomNodes(rng, 200), nodes...)
	want := score(nodes, population)
	for i := 0; i < 20; i++ {
		shuffled := append([]NodeFacts(nil), nodes...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		pop := append([]NodeFacts(nil), population...)
		rng.Shuffle(len(pop), func(a, b int) { pop[a], pop[b] = pop[b], pop[a] })
		if got := score(shuffled, pop); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d differs:\n got %+v\nwant %+v", i, got, want)
		}
	}
}

func randomNodes(rng *rand.Rand, n int) []NodeFacts {
	countries := []string{"DE", "US", "MN", "BR", "IN", "KG", "FR", "JP"}
	types := []string{"DC", "RES", "MOB", "ENT", "EDU", "UNK"}
	out := make([]NodeFacts, n)
	for i := range out {
		out[i] = testNode(fmt.Sprintf("x%05d", rng.Intn(1_000_000_000)), func(n *NodeFacts) {
			n.Country = countries[rng.Intn(len(countries))]
			n.City = fmt.Sprintf("city%d", rng.Intn(6))
			n.ASN = int64(64500 + rng.Intn(12))
			n.NetworkType = types[rng.Intn(len(types))]
			n.HasIPv6 = rng.Intn(2) == 0
			n.TrustScore = 50 + 50*rng.Float64()
			if rng.Intn(5) == 0 {
				n.TrustLevel = "reduced"
			}
			n.Uptime30d, n.Uptime90d = ptr(0.9+0.1*rng.Float64()), ptr(0.9+0.1*rng.Float64())
			n.Interruptions30d = ptr(rng.Intn(12))
			n.IPv4 = netip.AddrFrom4([4]byte{198, 51, byte(rng.Intn(20)), byte(1 + rng.Intn(250))})
			n.ContributingSince = ptr(t0.Add(-time.Duration(rng.Intn(900)) * 24 * time.Hour))
		})
	}
	return out
}

// Adding a node never lowers the score, whatever the node is.
func TestAddingANodeNeverLowersTheScore(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	population := randomNodes(rng, 300)
	pop := BuildPopulation(population, t0)
	for round := 0; round < 200; round++ {
		nodes := randomNodes(rng, 1+rng.Intn(8))
		before := ScoreOperator(nodes, pop, t0, ScoreParams{}).Score
		after := ScoreOperator(append(nodes, randomNodes(rng, 1)...), pop, t0, ScoreParams{}).Score
		if after < before-0.31 { // five components, each rounded to 0.1
			t.Fatalf("round %d: score fell from %v to %v", round, before, after)
		}
	}
}

func TestRarityFallsWhenARegionFillsUp(t *testing.T) {
	mine := testNode("mine", func(n *NodeFacts) { n.Country, n.City, n.ASN = "MN", "Erdenet", 17882 })
	var prev float64 = 2
	for others := 0; others <= 12; others += 3 {
		pop := []NodeFacts{mine}
		for i := 0; i < others; i++ {
			pop = append(pop, testNode(fmt.Sprintf("o%d", i), func(n *NodeFacts) {
				n.OwnerID, n.Country, n.City, n.ASN = "x", "MN", fmt.Sprintf("c%d", i), int64(100+i)
			}))
		}
		r := score([]NodeFacts{mine}, pop).Nodes["mine"].Rarity
		if r >= prev {
			t.Fatalf("rarity with %d other nodes is %v, not below %v", others, r, prev)
		}
		prev = r
	}
}

func TestSubdivisionAndClosedNeedRaiseCoverage(t *testing.T) {
	// Brazil is a large country: a node alone in its state is rarer than one
	// that shares the state.
	alone := testNode("a", func(n *NodeFacts) { n.Country, n.RegionCode, n.City, n.ASN = "BR", "AM", "Manaus", 1 })
	var pop []NodeFacts
	for i := 0; i < 6; i++ {
		pop = append(pop, testNode(fmt.Sprintf("o%d", i), func(n *NodeFacts) {
			n.OwnerID, n.Country, n.RegionCode, n.City, n.ASN = "x", "BR", "SP", fmt.Sprintf("c%d", i), int64(10+i)
		}))
	}
	crowded := testNode("a", func(n *NodeFacts) { n.Country, n.RegionCode, n.City, n.ASN = "BR", "SP", "Campinas", 1 })
	p := BuildPopulation(append(pop, alone), t0)
	covAlone, _, reasons := rarityOf(&alone, p, t0)
	covCrowded, _, _ := rarityOf(&crowded, BuildPopulation(append(pop, crowded), t0), t0)
	if !(covAlone > covCrowded) {
		t.Fatalf("coverage alone in a state %v, in a crowded state %v", covAlone, covCrowded)
	}
	found := false
	for _, r := range reasons {
		found = found || r.Code == "only_node_in_region"
	}
	if !found {
		t.Fatalf("reason only_node_in_region missing: %+v", reasons)
	}
	withNeed := alone
	withNeed.ClosedNeedIDs = []string{"need-1"}
	covNeed, _, _ := rarityOf(&withNeed, p, t0)
	near(t, "bonus for a closed need", covNeed-covAlone, 0.15)
}

func TestOperatorFlags(t *testing.T) {
	has := func(flags []Reason, code string) bool {
		for _, f := range flags {
			if f.Code == code {
				if f.Text == "" {
					return false
				}
				return true
			}
		}
		return false
	}
	// Honest operator: no flags.
	honest := distinct(3, func(i int, n *NodeFacts) {
		n.RegisteredAt = t0.Add(-time.Duration(i*40) * 24 * time.Hour)
		n.IPv4 = netip.AddrFrom4([4]byte{198, 51, byte(i), 7})
		n.CapabilitiesHash = fmt.Sprintf("h%d", i)
	})
	if f := OperatorFlags(honest, 500, ptr(480.0)); len(f) != 0 {
		t.Fatalf("flags for an honest operator: %+v", f)
	}
	cluster := distinct(4, func(i int, n *NodeFacts) {
		n.IPv4 = netip.AddrFrom4([4]byte{203, 0, 113, byte(10 + i)})
		n.RegisteredAt = t0.Add(-time.Duration(i) * time.Minute)
	})
	f := OperatorFlags(cluster, 100, nil)
	if !has(f, "prefix_cluster") || !has(f, "enrollment_burst") || has(f, "identical_capabilities") || has(f, "score_jump") {
		t.Fatalf("flags = %+v", f)
	}
	same := distinct(5, func(i int, n *NodeFacts) {
		n.CapabilitiesHash = "same"
		n.RegisteredAt = t0.Add(-time.Duration(i) * time.Hour)
	})
	if f := OperatorFlags(same, 100, nil); !has(f, "identical_capabilities") || has(f, "enrollment_burst") {
		t.Fatalf("flags = %+v", f)
	}
	if f := OperatorFlags(honest, 520, ptr(300.0)); !has(f, "score_jump") {
		t.Fatalf("score jump not flagged: %+v", f)
	}
	if f := OperatorFlags(honest, 520, nil); has(f, "score_jump") {
		t.Fatalf("a first score is not a jump: %+v", f)
	}
}

func TestNodesWantedAndPopulationWeight(t *testing.T) {
	for _, c := range []struct {
		pop  int64
		want int
	}{{30_000, 1}, {499_999, 1}, {500_000, 2}, {3_225_167, 3}, {83_132_799, 14}, {328_239_523, 28}, {1_400_000_000, 40}} {
		if got := NodesWanted(c.pop); got != c.want {
			t.Errorf("NodesWanted(%d) = %d, want %d", c.pop, got, c.want)
		}
	}
	near(t, "weight of an empty place", populationWeight(0), 0.35)
	near(t, "weight of the largest", populationWeight(1_400_000_000), 1)
	if !(populationWeight(3_000_000) < populationWeight(80_000_000)) {
		t.Error("population weight does not grow with the population")
	}
}

func TestCountryTable(t *testing.T) {
	if len(countryTable) < 200 {
		t.Fatalf("country table has %d rows", len(countryTable))
	}
	seen := map[string]bool{}
	for _, c := range countryTable {
		if len(c.Code) != 2 || seen[c.Code] || c.Name == "" || c.Population < 1000 || len(c.Continent) != 2 ||
			c.Lat < -90 || c.Lat > 90 || c.Lon < -180 || c.Lon > 180 {
			t.Errorf("bad row: %+v", c)
		}
		seen[c.Code] = true
	}
	for _, s := range subdivisionTable {
		if !seen[s.Country] || s.Code == "" || s.Name == "" {
			t.Errorf("bad subdivision: %+v", s)
		}
	}
	if !isLargeCountry("BR") || isLargeCountry("MN") {
		t.Error("large country detection is off")
	}
}
