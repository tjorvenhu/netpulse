package community

// Contribution score. Pure functions: no database, no clock of their own.
// The formula is documented in docs/community/contribution-score.md and must
// be changed there in the same commit.

import (
	"fmt"
	"math"
	"net/netip"
	"sort"
	"strings"
	"time"
)

// Component maximums. They add up to 1000.
const (
	MaxReliability = 300.0
	MaxDataQuality = 250.0
	MaxCoverage    = 200.0
	MaxDiversity   = 150.0
	MaxLongevity   = 100.0
)

const (
	// firstPerspectiveShare is the weight of the best perspective. The j-th
	// perspective weighs firstPerspectiveShare * perspectiveDecay^(j-1); the
	// weights of infinitely many perspectives add up to 1.
	firstPerspectiveShare = 0.6
	perspectiveDecay      = 0.4
	// A further node inside a perspective adds extraNodeShare of its own
	// value, the next one half of that, and so on: never more than 10 %.
	extraNodeShare = 0.05
	extraNodeDecay = 0.5
	// Weight of a node at trust level "reduced".
	reducedTrustWeight = 0.5
	// A node is active while its last heartbeat is younger than this. Only
	// active validated nodes form the population rarity is measured against.
	activeWindow = 7 * 24 * time.Hour
	// Full longevity value after this many days of unbroken contribution.
	longevityFullDays = 730.5
	// A closed need keeps its bonus for this long.
	needBonusWindow = 180 * 24 * time.Hour
	daysPerMonth    = 30.4375
)

// Reason is a machine code with its English text.
type Reason struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// NodeFacts is everything the score, the distinctions and the needs use
// about one node.
type NodeFacts struct {
	ID          string
	OwnerID     string // "" for platform nodes
	Status      string
	TrustLevel  string
	TrustScore  float64 // 0..100
	Hidden      bool    // public_visibility = hidden. Never an input to the score.
	Role        string
	Country     string
	RegionCode  string
	RegionName  string
	City        string
	NetworkType string
	ASN         int64 // 0: unknown
	ASName      string
	IPv4        netip.Addr
	IPv6        netip.Addr
	HasIPv6     bool

	CapabilitiesHash string
	ClockOffsetMs    *int64
	RegisteredAt     time.Time
	ApprovedAt       *time.Time
	LastHeartbeatAt  *time.Time

	// Measured values. nil means unknown.
	Uptime30d          *float64
	Uptime90d          *float64
	UptimeDays90       int      // days of heartbeat history inside the 90-day window
	HeartbeatStability *float64 // share of heartbeats on time, 30 days
	Interruptions30d   *int
	Agreement          *float64 // 0..1
	SuccessRate30d     *float64
	// Volume. Shown to the owner, never an input to the score.
	Measurements30d int64
	TrafficBytes30d int64

	// State kept between recomputations.
	ValidatedAt       *time.Time
	ContributingSince *time.Time
	LastCountedAt     *time.Time
	TrustedSince      *time.Time
	IPv6Since         *time.Time
	// Needs this node closed within needBonusWindow.
	ClosedNeedIDs []string
}

// Validated reports whether the node passed validation and may count: trust
// level trusted or reduced, a status that is not pending, quarantined,
// revoked or retired, and at least one heartbeat.
func (n *NodeFacts) Validated() bool {
	if n.TrustLevel != "trusted" && n.TrustLevel != "reduced" {
		return false
	}
	switch n.Status {
	case "pending", "quarantined", "revoked", "retired":
		return false
	}
	return n.LastHeartbeatAt != nil
}

// Active reports whether the node is validated and was heard within activeWindow.
func (n *NodeFacts) Active(now time.Time) bool {
	return n.Validated() && now.Sub(*n.LastHeartbeatAt) <= activeWindow
}

// Population counts the active validated nodes of all operators and of the
// platform. Rarity is measured against it.
type Population struct {
	Total       int
	Country     map[string]int
	CountryIPv6 map[string]int
	Region      map[string]int // "CC-RR"
	ASN         map[int64]int
}

// BuildPopulation counts the active nodes.
func BuildPopulation(nodes []NodeFacts, now time.Time) *Population {
	p := &Population{Country: map[string]int{}, CountryIPv6: map[string]int{}, Region: map[string]int{}, ASN: map[int64]int{}}
	for i := range nodes {
		n := &nodes[i]
		if !n.Active(now) {
			continue
		}
		p.Total++
		if n.Country != "" {
			p.Country[n.Country]++
			if n.HasIPv6 {
				p.CountryIPv6[n.Country]++
			}
			if n.RegionCode != "" {
				p.Region[n.Country+"-"+n.RegionCode]++
			}
		}
		if n.ASN != 0 {
			p.ASN[n.ASN]++
		}
	}
	return p
}

// scarcity maps "n nodes share this scope, this one included" to 0..1. The
// only node scores 1. k is the smoothing: with k nodes too many the value is
// one half. Small absolute numbers therefore never produce extreme steps.
func scarcity(n int, k float64) float64 {
	if n < 1 {
		n = 1
	}
	return k / (k + float64(n-1))
}

var accessWeight = map[string]float64{"RES": 1, "MOB": 1, "ENT": 0.5, "EDU": 0.5, "DC": 0.15}

// rarityOf returns the coverage and the network diversity value of one node
// (each 0..1) with the reasons, computed against the population.
func rarityOf(n *NodeFacts, pop *Population, now time.Time) (coverage, diversity float64, reasons []Reason) {
	self := 0
	if !n.Active(now) {
		self = 1 // the node is not part of the population, count it in
	}
	nc := 0
	if n.Country != "" {
		nc = pop.Country[n.Country] + self
		wanted := 2
		if c, ok := countryByCode(n.Country); ok {
			wanted = NodesWanted(c.Population)
		}
		cs := scarcity(nc, float64(wanted))
		regionTerm := cs
		name := countryName(n.Country)
		switch {
		case nc == 1:
			reasons = append(reasons, Reason{"only_node_in_country", fmt.Sprintf("This is the only validated node in %s.", name)})
		case nc < wanted:
			reasons = append(reasons, Reason{"few_nodes_in_country", fmt.Sprintf("One of %d validated nodes in %s, where %d are wanted.", nc, name, wanted)})
		}
		if isLargeCountry(n.Country) && n.RegionCode != "" {
			nr := pop.Region[n.Country+"-"+n.RegionCode] + self
			regionTerm = scarcity(nr, 2)
			if nr == 1 && nc > 1 {
				reasons = append(reasons, Reason{"only_node_in_region", fmt.Sprintf("The only validated node in its region of %s.", name)})
			}
		}
		need := 0.0
		if len(n.ClosedNeedIDs) > 0 {
			need = 1
			reasons = append(reasons, Reason{"closed_need", fmt.Sprintf("Closed %d coverage %s in the last 180 days.", len(n.ClosedNeedIDs), plural(len(n.ClosedNeedIDs), "need", "needs"))})
		}
		coverage = 0.60*cs + 0.25*regionTerm + 0.15*need
	}

	asnTerm := 0.0
	if n.ASN != 0 {
		na := pop.ASN[n.ASN] + self
		asnTerm = scarcity(na, 2)
		switch {
		case na == 1:
			reasons = append(reasons, Reason{"only_node_in_asn", fmt.Sprintf("The only validated node in AS%d.", n.ASN)})
		case na <= 3:
			reasons = append(reasons, Reason{"few_nodes_in_asn", fmt.Sprintf("One of %d validated nodes in AS%d.", na, n.ASN)})
		}
	}
	access := accessWeight[n.NetworkType]
	switch n.NetworkType {
	case "RES":
		reasons = append(reasons, Reason{"residential_access", "Residential access network."})
	case "MOB":
		reasons = append(reasons, Reason{"mobile_access", "Mobile access network."})
	}
	v6 := 0.0
	if n.HasIPv6 {
		v6 = 0.5
		if n.Country != "" {
			others := nc - 1
			othersV6 := pop.CountryIPv6[n.Country]
			if self == 0 {
				othersV6--
			}
			share := float64(othersV6+1) / float64(others+2)
			v6 = 0.5 + 0.5*(1-share)
			if others > 0 && float64(othersV6)/float64(others) < 0.2 {
				reasons = append(reasons, Reason{"ipv6_rare_in_country", fmt.Sprintf("Working IPv6 where %d of %d other validated nodes in %s have it.", othersV6, others, countryName(n.Country))})
			}
		}
	}
	diversity = 0.45*asnTerm + 0.30*access + 0.25*v6
	return clamp01(coverage), clamp01(diversity), reasons
}

// uptimeCurve maps an uptime ratio to 0..1: nothing below 90 %, 0.7 at 99 %,
// the full value from 99.9 %.
func uptimeCurve(u float64) float64 {
	switch {
	case u <= 0.90:
		return 0
	case u < 0.99:
		return 0.7 * (u - 0.90) / 0.09
	case u < 0.999:
		return 0.7 + 0.3*(u-0.99)/0.009
	default:
		return 1
	}
}

// weighted averages the known parts and renormalizes over their weights.
type part struct {
	weight float64
	value  float64
	known  bool
}

func weighted(parts ...part) float64 {
	var sum, w float64
	for _, p := range parts {
		if p.known {
			sum += p.weight * p.value
			w += p.weight
		}
	}
	if w == 0 {
		return 0
	}
	return clamp01(sum / w)
}

// reliabilityOf: 45 % uptime over 30 days, 25 % uptime over 90 days, 20 %
// heartbeats on time, 10 % few interruptions. Zero without heartbeat history.
func reliabilityOf(n *NodeFacts) float64 {
	if n.Uptime30d == nil {
		return 0
	}
	u90 := *n.Uptime30d
	if n.Uptime90d != nil {
		u90 = *n.Uptime90d
	}
	hb, intr := part{weight: 0.20}, part{weight: 0.10}
	if n.HeartbeatStability != nil {
		hb.value, hb.known = clamp01(*n.HeartbeatStability), true
	}
	if n.Interruptions30d != nil {
		intr.value, intr.known = 1-math.Min(float64(*n.Interruptions30d), 10)/10, true
	}
	return weighted(
		part{0.45, uptimeCurve(*n.Uptime30d), true},
		part{0.25, uptimeCurve(u90), true},
		hb, intr,
	)
}

// dataQualityOf: 50 % trust score, 30 % agreement with other nodes on the
// same targets, 20 % clock offset. Unknown parts are left out.
func dataQualityOf(n *NodeFacts) float64 {
	agree, clock := part{weight: 0.30}, part{weight: 0.20}
	if n.Agreement != nil {
		agree.value, agree.known = clamp01(*n.Agreement), true
	}
	if n.ClockOffsetMs != nil {
		off := math.Abs(float64(*n.ClockOffsetMs))
		clock.value, clock.known = clamp01(1-(off-50)/950), true
	}
	return weighted(part{0.50, clamp01(n.TrustScore / 100), true}, agree, clock)
}

func contributingDays(n *NodeFacts, now time.Time) float64 {
	if n.ContributingSince == nil || now.Before(*n.ContributingSince) {
		return 0
	}
	return now.Sub(*n.ContributingSince).Hours() / 24
}

func longevityOf(n *NodeFacts, now time.Time) float64 {
	return clamp01(contributingDays(n, now) / longevityFullDays)
}

// trustWeight multiplies everything a node contributes.
func trustWeight(level string) float64 {
	switch level {
	case "trusted":
		return 1
	case "reduced":
		return reducedTrustWeight
	}
	return 0
}

// countedReason decides whether a node counts toward the score and, if not,
// says why in words the owner can read.
func countedReason(n *NodeFacts, now time.Time, minAgeDays int) (bool, string, string) {
	switch n.Status {
	case "pending":
		return false, "node_pending", "The node is waiting for approval."
	case "quarantined":
		return false, "node_quarantined", "The node is quarantined."
	case "revoked":
		return false, "node_revoked", "The identity of the node was revoked."
	case "retired":
		return false, "node_retired", "The node was retired."
	}
	switch n.TrustLevel {
	case "pending":
		return false, "trust_pending", "The node is not validated yet. Validation needs consistent results over a few days."
	case "quarantined":
		return false, "node_quarantined", "The node is quarantined."
	case "revoked":
		return false, "node_revoked", "The identity of the node was revoked."
	}
	if n.LastHeartbeatAt == nil {
		return false, "never_online", "The node has not reported yet."
	}
	age := int(now.Sub(n.RegisteredAt).Hours() / 24)
	if age < minAgeDays {
		return false, "too_young", fmt.Sprintf("The node is %d %s old. Nodes count after %d days.", age, plural(age, "day", "days"), minAgeDays)
	}
	return true, "", ""
}

// ScoreParams are the settings the score depends on.
type ScoreParams struct {
	MinNodeAgeDays int
}

// ScoreComponent is one of the five parts of the score.
type ScoreComponent struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Value       float64 `json:"value"`
	Points      float64 `json:"points"`
	MaxPoints   float64 `json:"max_points"`
	Explanation string  `json:"explanation"`
}

// NodeResult is what the score says about one node of the operator.
type NodeResult struct {
	Counted          bool
	NotCountedCode   string
	NotCountedReason string
	Rarity           float64
	RarityReasons    []Reason
	PerspectiveKey   string
	IsRepresentative bool
	NodePoints       float64 // what the node would score as the only node
}

// OperatorScore is the result for one operator.
type OperatorScore struct {
	Score        float64
	Components   []ScoreComponent
	Perspectives int
	NodesCounted int
	NodesTotal   int
	Countries    int
	ASNs         int
	IPv6Nodes    int
	Uptime30d    *float64 // mean over counted nodes with data
	Nodes        map[string]NodeResult
}

var componentKeys = [5]string{"reliability", "data_quality", "coverage", "network_diversity", "longevity"}
var componentLabels = [5]string{"Reliability", "Data quality", "Coverage", "Network diversity", "Longevity"}
var componentMax = [5]float64{MaxReliability, MaxDataQuality, MaxCoverage, MaxDiversity, MaxLongevity}

type scoredNode struct {
	n        *NodeFacts
	v        [5]float64 // trust weight already applied
	strength float64    // points the node would score alone
	keys     []string
}

type perspective struct {
	key     string
	asn     int64
	x       [5]float64
	total   float64
	members []*scoredNode
}

// perspectiveKeys lists what makes two nodes the same vantage point: the same
// network in the same city, the same IPv4 /24, the same IPv6 /48.
func perspectiveKeys(n *NodeFacts) []string {
	var keys []string
	if n.ASN != 0 && strings.TrimSpace(n.City) != "" {
		keys = append(keys, fmt.Sprintf("as%d|%s|%s", n.ASN, n.Country, strings.ToLower(strings.TrimSpace(n.City))))
	}
	if n.IPv4.IsValid() {
		if p, err := n.IPv4.Unmap().Prefix(24); err == nil {
			keys = append(keys, "v4|"+p.String())
		}
	}
	if n.IPv6.IsValid() && n.IPv6.Is6() {
		if p, err := n.IPv6.Prefix(48); err == nil {
			keys = append(keys, "v6|"+p.String())
		}
	}
	if len(keys) == 0 {
		keys = append(keys, "node|"+n.ID)
	}
	return keys
}

// ScoreOperator computes the score of one operator from all of the
// operator's nodes that are not retired.
func ScoreOperator(nodes []NodeFacts, pop *Population, now time.Time, p ScoreParams) OperatorScore {
	sorted := make([]*NodeFacts, len(nodes))
	for i := range nodes {
		sorted[i] = &nodes[i]
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	out := OperatorScore{NodesTotal: len(nodes), Nodes: make(map[string]NodeResult, len(nodes))}
	var counted []*scoredNode
	for _, n := range sorted {
		cov, div, reasons := rarityOf(n, pop, now)
		res := NodeResult{
			Rarity:        round4((MaxCoverage*cov + MaxDiversity*div) / (MaxCoverage + MaxDiversity)),
			RarityReasons: reasons,
		}
		ok, code, text := countedReason(n, now, p.MinNodeAgeDays)
		res.Counted, res.NotCountedCode, res.NotCountedReason = ok, code, text
		if ok {
			w := trustWeight(n.TrustLevel)
			sn := &scoredNode{n: n, keys: perspectiveKeys(n)}
			sn.v = [5]float64{w * reliabilityOf(n), w * dataQualityOf(n), w * cov, w * div, w * longevityOf(n, now)}
			for k := range sn.v {
				sn.strength += componentMax[k] * sn.v[k]
			}
			res.NodePoints = round1(sn.strength)
			counted = append(counted, sn)
		}
		out.Nodes[n.ID] = res
	}
	out.NodesCounted = len(counted)

	persp := groupPerspectives(counted)
	out.Perspectives = len(persp)
	for _, ps := range persp {
		for i, m := range ps.members {
			r := out.Nodes[m.n.ID]
			r.PerspectiveKey = ps.key
			r.IsRepresentative = i == 0
			out.Nodes[m.n.ID] = r
		}
	}

	values := aggregate(persp)
	var total float64
	texts := explanations(counted, pop, now)
	for k := range values {
		pts := round1(componentMax[k] * values[k])
		total += pts
		out.Components = append(out.Components, ScoreComponent{
			Key: componentKeys[k], Label: componentLabels[k], Value: round4(values[k]),
			Points: pts, MaxPoints: componentMax[k], Explanation: texts[k],
		})
	}
	out.Score = round1(total)

	countries, asns := map[string]bool{}, map[int64]bool{}
	var upSum float64
	var upN int
	for _, c := range counted {
		if c.n.Country != "" {
			countries[c.n.Country] = true
		}
		if c.n.ASN != 0 {
			asns[c.n.ASN] = true
		}
		if c.n.HasIPv6 {
			out.IPv6Nodes++
		}
		if c.n.Uptime30d != nil {
			upSum += *c.n.Uptime30d
			upN++
		}
	}
	out.Countries, out.ASNs = len(countries), len(asns)
	if upN > 0 {
		m := round4(upSum / float64(upN))
		out.Uptime30d = &m
	}
	return out
}

// groupPerspectives merges nodes that share a perspective key (union-find)
// and computes the value of each perspective: the best node in full, every
// further node with a small, halving share of its own value.
func groupPerspectives(nodes []*scoredNode) []*perspective {
	parent := make([]int, len(nodes))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	byKey := map[string]int{}
	for i, n := range nodes {
		for _, k := range n.keys {
			if j, ok := byKey[k]; ok {
				parent[find(i)] = find(j)
			} else {
				byKey[k] = i
			}
		}
	}
	groups := map[int]*perspective{}
	var out []*perspective
	for i, n := range nodes { // nodes are sorted by id, so the order is stable
		root := find(i)
		g := groups[root]
		if g == nil {
			g = &perspective{}
			groups[root] = g
			out = append(out, g)
		}
		g.members = append(g.members, n)
	}
	for _, g := range out {
		sort.SliceStable(g.members, func(i, j int) bool {
			a, b := g.members[i], g.members[j]
			if a.strength != b.strength {
				return a.strength > b.strength
			}
			if !a.n.RegisteredAt.Equal(b.n.RegisteredAt) {
				return a.n.RegisteredAt.Before(b.n.RegisteredAt)
			}
			return a.n.ID < b.n.ID
		})
		g.asn = g.members[0].n.ASN
		g.x = g.members[0].v
		share := extraNodeShare
		for _, m := range g.members[1:] {
			for k := range g.x {
				g.x[k] = math.Min(1, g.x[k]+share*m.v[k])
			}
			share *= extraNodeDecay
		}
		for _, m := range g.members {
			for _, k := range m.keys {
				if g.key == "" || k < g.key {
					g.key = k
				}
			}
		}
		for k := range g.x {
			g.total += componentMax[k] * g.x[k]
		}
	}
	return out
}

// aggregate turns perspectives into the five component values. Perspectives
// in the same network are not independent views: the r-th perspective inside
// one network is divided by r. Then all perspectives are ordered by what they
// are worth and weighted 0.6, 0.24, 0.096 and so on.
func aggregate(persp []*perspective) [5]float64 {
	type eff struct {
		x     [5]float64
		total float64
		key   string
	}
	byASN := map[int64][]*perspective{}
	var asns []int64
	for _, p := range persp {
		if _, ok := byASN[p.asn]; !ok {
			asns = append(asns, p.asn)
		}
		byASN[p.asn] = append(byASN[p.asn], p)
	}
	sort.Slice(asns, func(i, j int) bool { return asns[i] < asns[j] })
	var all []eff
	for _, asn := range asns {
		group := byASN[asn]
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].total != group[j].total {
				return group[i].total > group[j].total
			}
			return group[i].key < group[j].key
		})
		for r, p := range group {
			e := eff{key: p.key}
			for k := range p.x {
				e.x[k] = p.x[k] / float64(r+1)
			}
			e.total = p.total / float64(r+1)
			all = append(all, e)
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].total != all[j].total {
			return all[i].total > all[j].total
		}
		return all[i].key < all[j].key
	})
	var values [5]float64
	c := firstPerspectiveShare
	for _, e := range all {
		for k := range values {
			values[k] += c * e.x[k]
		}
		c *= perspectiveDecay
	}
	for k := range values {
		values[k] = clamp01(values[k])
	}
	return values
}

// explanations builds one sentence per component from real numbers.
func explanations(counted []*scoredNode, pop *Population, now time.Time) [5]string {
	if len(counted) == 0 {
		const none = "No node counts toward the score yet."
		return [5]string{none, none, none, none, none}
	}
	nNodes := len(counted)
	nodesWord := plural(nNodes, "node", "nodes")
	var out [5]string

	var u30, u90 float64
	var withUptime, above99, interruptions int
	for _, c := range counted {
		if c.n.Uptime30d == nil {
			continue
		}
		withUptime++
		u30 += *c.n.Uptime30d
		if c.n.Uptime90d != nil {
			u90 += *c.n.Uptime90d
		} else {
			u90 += *c.n.Uptime30d
		}
		if *c.n.Uptime30d > 0.99 {
			above99++
		}
		if c.n.Interruptions30d != nil {
			interruptions += *c.n.Interruptions30d
		}
	}
	if withUptime == 0 {
		out[0] = "No heartbeat history is available for the counted nodes yet."
	} else {
		out[0] = fmt.Sprintf("%d of %d counted %s were online more than 99 %% of the last 30 days, mean uptime was %s %% over 30 days and %s %% over 90 days with %d %s.",
			above99, nNodes, nodesWord, pct(u30/float64(withUptime)), pct(u90/float64(withUptime)),
			interruptions, plural(interruptions, "interruption", "interruptions"))
	}

	var trust float64
	var reduced, compared int
	for _, c := range counted {
		trust += c.n.TrustScore
		if c.n.TrustLevel == "reduced" {
			reduced++
		}
		if c.n.Agreement != nil {
			compared++
		}
	}
	out[1] = fmt.Sprintf("The mean trust score of %d counted %s is %.0f of 100, %d at reduced trust, and %d could be compared with other nodes on the same targets.",
		nNodes, nodesWord, trust/float64(nNodes), reduced, compared)

	var rarest *scoredNode
	for _, c := range counted {
		if c.n.Country != "" && (rarest == nil || c.v[2] > rarest.v[2]) {
			rarest = c
		}
	}
	if rarest == nil {
		out[2] = "No counted node has a known country yet."
	} else {
		nc := pop.Country[rarest.n.Country]
		if !rarest.n.Active(now) {
			nc++
		}
		wanted := 2
		if c, ok := countryByCode(rarest.n.Country); ok {
			wanted = NodesWanted(c.Population)
		}
		if nc <= 1 {
			out[2] = fmt.Sprintf("Your rarest vantage point is the only validated node in %s.", countryName(rarest.n.Country))
		} else {
			out[2] = fmt.Sprintf("Your rarest vantage point is one of %d validated nodes in %s, where %d are wanted.", nc, countryName(rarest.n.Country), wanted)
		}
	}

	asns := map[int64]bool{}
	var access, v6 int
	for _, c := range counted {
		if c.n.ASN != 0 {
			asns[c.n.ASN] = true
		}
		if c.n.NetworkType == "RES" || c.n.NetworkType == "MOB" {
			access++
		}
		if c.n.HasIPv6 {
			v6++
		}
	}
	out[3] = fmt.Sprintf("Your %d counted %s cover %d %s, %d on residential or mobile access and %d with working IPv6.",
		nNodes, nodesWord, len(asns), plural(len(asns), "network", "networks"), access, v6)

	var longest float64
	for _, c := range counted {
		longest = math.Max(longest, contributingDays(c.n, now))
	}
	months := int(longest / daysPerMonth)
	out[4] = fmt.Sprintf("Your longest unbroken contribution is %d %s, 24 months give the full value.", months, plural(months, "month", "months"))
	return out
}

// Flag thresholds. Flags are signals for administrators. They never change a score.
const (
	flagClusterNodes      = 4   // nodes in one /24 or /48
	flagBurstNodes        = 4   // nodes registered within flagBurstWindow
	flagBurstWindow       = 10 * time.Minute
	flagSameCapabilities  = 5   // nodes with an identical capability set
	flagScoreJumpPoints   = 150 // points gained since the previous day
	flagScoreJumpMinScore = 200
)

// OperatorFlags lists what an administrator should look at for one operator.
func OperatorFlags(nodes []NodeFacts, score float64, previousScore *float64) []Reason {
	var flags []Reason
	prefixes := map[string]int{}
	caps := map[string]int{}
	var regs []time.Time
	for i := range nodes {
		n := &nodes[i]
		if n.IPv4.IsValid() {
			if p, err := n.IPv4.Unmap().Prefix(24); err == nil {
				prefixes[p.String()]++
			}
		}
		if n.IPv6.IsValid() && n.IPv6.Is6() {
			if p, err := n.IPv6.Prefix(48); err == nil {
				prefixes[p.String()]++
			}
		}
		if n.CapabilitiesHash != "" {
			caps[n.CapabilitiesHash]++
		}
		regs = append(regs, n.RegisteredAt)
	}
	maxCluster := 0
	for _, c := range prefixes {
		maxCluster = max(maxCluster, c)
	}
	if maxCluster >= flagClusterNodes {
		flags = append(flags, Reason{"prefix_cluster", fmt.Sprintf("%d nodes share one /24 or /48 network.", maxCluster)})
	}
	sort.Slice(regs, func(i, j int) bool { return regs[i].Before(regs[j]) })
	burst := 0
	for i, j := 0, 0; j < len(regs); j++ {
		for regs[j].Sub(regs[i]) > flagBurstWindow {
			i++
		}
		burst = max(burst, j-i+1)
	}
	if burst >= flagBurstNodes {
		flags = append(flags, Reason{"enrollment_burst", fmt.Sprintf("%d nodes were enrolled within 10 minutes.", burst)})
	}
	maxCaps := 0
	for _, c := range caps {
		maxCaps = max(maxCaps, c)
	}
	if maxCaps >= flagSameCapabilities {
		flags = append(flags, Reason{"identical_capabilities", fmt.Sprintf("%d nodes report an identical capability set.", maxCaps)})
	}
	if previousScore != nil && score >= flagScoreJumpMinScore && score-*previousScore >= flagScoreJumpPoints {
		flags = append(flags, Reason{"score_jump", fmt.Sprintf("The score rose from %.0f to %.0f since the previous day.", *previousScore, score)})
	}
	return flags
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }
func round1(v float64) float64  { return math.Round(v*10) / 10 }
func round4(v float64) float64  { return math.Round(v*1e4) / 1e4 }

// pct formats a ratio as a percentage with up to two decimals.
func pct(ratio float64) string {
	s := fmt.Sprintf("%.2f", ratio*100)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
