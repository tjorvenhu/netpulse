package community

// Distinctions. The catalog and the evaluation are pure functions. Criteria
// are documented in docs/community/achievements.md and must be changed there
// in the same commit.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AchievementDef defines one distinction.
type AchievementDef struct {
	Key         string
	Category    string
	Name        string
	Description string
	Criteria    string
	Grades      int       // 1 for a single-grade distinction, otherwise 2 or 3
	Limited     bool      // can no longer be earned after a cutoff
	Thresholds  []float64 // one per grade for graded distinctions
	Unit        string    // unit of the thresholds, as in AchievementProgress
}

// Graded reports whether the distinction has grades I, II, III.
func (d AchievementDef) Graded() bool { return d.Grades > 1 }

// ValidGrade reports whether grade can be stored for this distinction:
// 0 for single-grade ones, 1..Grades for graded ones.
func (d AchievementDef) ValidGrade(grade int) bool {
	if !d.Graded() {
		return grade == 0
	}
	return grade >= 1 && grade <= d.Grades
}

const (
	pioneerMinPrefixes     = 8    // a network of known size counts for Network Pioneer from this many announced prefixes
	ipv6RareShare          = 0.20 // IPv6 Pioneer: fewer than this share of the other nodes in the country had IPv6
	ipv6RareMinOthers      = 5    // and at least this many other nodes existed, so the share means something
	accessNodeDays         = 90
	highAvailabilityDays   = 90
	highAvailabilityMinDay = 85 // days of heartbeat history required inside the 90-day window
	shareMinContributors   = 20 // held_by_share is reported from this many eligible contributors
)

var (
	longTermDays      = []float64{183, 365, 730}
	availabilityMarks = []float64{99.5, 99.9}
	trustedDays       = []float64{90, 180, 365}
	multiMarks        = []float64{3, 5, 10}
	pioneerMarks      = []float64{1, 5, 15}
	gapMarks          = []float64{1, 3, 10}
)

// Catalog returns all distinctions. The criteria of the limited ones state
// the cutoffs from the settings, because those cutoffs are public.
func Catalog(st Settings) []AchievementDef {
	day := func(t *time.Time) string { return t.UTC().Format("2 January 2006") }
	var founding []string
	if st.FoundingUntil != nil {
		founding = append(founding, "the first node of the account was validated before "+day(st.FoundingUntil))
	}
	if st.FoundingMaxNumber != nil {
		founding = append(founding, "the member number is at most "+strconv.Itoa(*st.FoundingMaxNumber))
	}
	foundingCriteria := "No cutoff is set at present, so it cannot be earned."
	if len(founding) > 0 {
		s := strings.Join(founding, ", or ")
		foundingCriteria = strings.ToUpper(s[:1]) + s[1:] + "."
	}
	earlyCriteria := "No cutoff is set at present, so it cannot be earned."
	if st.EarlyAdopterUntil != nil {
		earlyCriteria = "The first node of the account was validated before " + day(st.EarlyAdopterUntil) + "."
	}
	return []AchievementDef{
		{Key: "founding_contributor", Category: "founding", Name: "Founding Contributor", Limited: true, Grades: 1,
			Description: "Operated a validated node while the network was being founded. Carries the member number.",
			Criteria:    foundingCriteria},
		{Key: "early_adopter", Category: "founding", Name: "Early Adopter", Limited: true, Grades: 1,
			Description: "Joined with a validated node in the early phase of the network.",
			Criteria:    earlyCriteria},
		{Key: "network_pioneer", Category: "coverage", Name: "Network Pioneer", Grades: 3, Thresholds: pioneerMarks, Unit: "nodes",
			Description: "Operated the first validated node in a country or in a network.",
			Criteria: fmt.Sprintf("Grade I: 1 first, grade II: 5 firsts, grade III: 15 firsts. A first is the first validated node in a country, "+
				"or the first validated node in a network that announces at least %d prefixes. Where the size of a network is not known, any network not observed before counts.", pioneerMinPrefixes)},
		{Key: "ipv6_pioneer", Category: "network", Name: "IPv6 Pioneer", Grades: 1,
			Description: "Brought working IPv6 measurements to a country where they were missing or rare.",
			Criteria: fmt.Sprintf("Operated the first validated node with working IPv6 in a country, or a validated node with working IPv6 "+
				"at a time when fewer than %d %% of at least %d other validated nodes in the country had IPv6.", int(ipv6RareShare*100), ipv6RareMinOthers)},
		{Key: "gap_closer", Category: "coverage", Name: "Gap Closer", Grades: 3, Thresholds: gapMarks, Unit: "nodes",
			Description: "A node of the account closed an open coverage need.",
			Criteria:    "Grade I: 1 closed need, grade II: 3, grade III: 10. A need counts when it was open before the node was validated and its condition stayed away for the hysteresis period."},
		{Key: "long_term_operator", Category: "longevity", Name: "Long-term Operator", Grades: 3, Thresholds: longTermDays, Unit: "days",
			Description: "Kept one node contributing without a break.",
			Criteria:    "Grade I: 6 months (183 days), grade II: 12 months (365 days), grade III: 24 months (730 days) of unbroken contribution by one node. A break is a period of more than 7 days without a heartbeat, or losing validation."},
		{Key: "high_availability", Category: "reliability", Name: "High Availability", Grades: 2, Thresholds: availabilityMarks, Unit: "percent",
			Description: "Kept a counted node online almost without interruption for 90 days.",
			Criteria: fmt.Sprintf("Grade I: 99.5 %% uptime, grade II: 99.9 %% uptime over 90 days for one counted node with at least %d days of heartbeat history in that period. "+
				"Uptime is the share of 5-minute intervals with a heartbeat.", highAvailabilityMinDay)},
		{Key: "trusted_source", Category: "quality", Name: "Trusted Source", Grades: 3, Thresholds: trustedDays, Unit: "days",
			Description: "Held the trust level trusted with one node for a long time.",
			Criteria:    "Grade I: 90 days, grade II: 180 days, grade III: 365 days at trust level trusted without interruption and without quarantine, for one node."},
		{Key: "multi_network_operator", Category: "network", Name: "Multi-network Operator", Grades: 3, Thresholds: multiMarks, Unit: "networks",
			Description: "Operates counted nodes in several networks.",
			Criteria:    "Grade I: counted nodes in 3 distinct networks (ASNs), grade II: 5, grade III: 10."},
		{Key: "multi_region_operator", Category: "coverage", Name: "Multi-region Operator", Grades: 3, Thresholds: multiMarks, Unit: "countries",
			Description: "Operates counted nodes in several countries.",
			Criteria:    "Grade I: counted nodes in 3 distinct countries, grade II: 5, grade III: 10."},
		{Key: "access_network_contributor", Category: "network", Name: "Access Network Contributor", Grades: 1,
			Description: "Operates a node on a residential or mobile access network. These vantage points are scarce.",
			Criteria:    fmt.Sprintf("A counted node on a residential or mobile access network with %d days of unbroken contribution.", accessNodeDays)},
		{Key: "anchor_host", Category: "network", Name: "Anchor Host", Grades: 1,
			Description: "Operates an anchor: a node that other nodes measure against.",
			Criteria:    "A counted node with the role anchor."},
	}
}

func catalogIndex(st Settings) map[string]AchievementDef {
	m := map[string]AchievementDef{}
	for _, d := range Catalog(st) {
		m[d.Key] = d
	}
	return m
}

// First records who was first somewhere (table coverage_firsts).
type First struct {
	Kind     string // country, asn, ipv6, ipv6_early
	ScopeKey string
	NodeID   string
	UserID   string // "" for a platform node
	At       time.Time
	Context  map[string]any // country, asn, as_name, counts (bool)
}

func (f First) counts() bool {
	c, ok := f.Context["counts"].(bool)
	return !ok || c
}

// ASInfo is a row of autonomous_systems as far as this package needs it.
type ASInfo struct {
	ASN         int64
	Name        string
	Country     string
	NetworkType string
	Prefixes    *int // announced prefixes, IPv4 plus IPv6. nil: unknown
}

// ComputeFirsts walks the validated nodes in the order they were validated
// and returns the firsts that are not recorded yet. existing holds the keys
// "kind|scope_key" already in the table.
func ComputeFirsts(nodes []NodeFacts, existing map[string]bool, ases map[int64]ASInfo) []First {
	type entry struct {
		n  *NodeFacts
		at time.Time
	}
	var validated []entry
	for i := range nodes {
		n := &nodes[i]
		if n.Validated() && n.ValidatedAt != nil {
			validated = append(validated, entry{n, *n.ValidatedAt})
		}
	}
	sort.Slice(validated, func(i, j int) bool {
		if !validated[i].at.Equal(validated[j].at) {
			return validated[i].at.Before(validated[j].at)
		}
		return validated[i].n.ID < validated[j].n.ID
	})
	seen := func(kind, key string) bool { return existing[kind+"|"+key] }
	var out []First
	add := func(f First) {
		existing[f.Kind+"|"+f.ScopeKey] = true
		out = append(out, f)
	}
	for _, e := range validated {
		n := e.n
		if n.Country != "" && !seen("country", n.Country) {
			add(First{"country", n.Country, n.ID, n.OwnerID, e.at, map[string]any{"country": n.Country}})
		}
		if n.ASN != 0 {
			key := strconv.FormatInt(n.ASN, 10)
			if !seen("asn", key) {
				counts := true
				if a, ok := ases[n.ASN]; ok && a.Prefixes != nil && *a.Prefixes < pioneerMinPrefixes {
					counts = false
				}
				ctx := map[string]any{"asn": n.ASN, "counts": counts}
				if n.ASName != "" {
					ctx["as_name"] = n.ASName
				}
				add(First{"asn", key, n.ID, n.OwnerID, e.at, ctx})
			}
		}
	}

	// IPv6, in the order IPv6 was first seen working.
	var v6 []entry
	for _, e := range validated {
		if e.n.HasIPv6 && e.n.Country != "" {
			at := e.at
			if e.n.IPv6Since != nil && e.n.IPv6Since.After(at) {
				at = *e.n.IPv6Since
			}
			v6 = append(v6, entry{e.n, at})
		}
	}
	sort.Slice(v6, func(i, j int) bool {
		if !v6[i].at.Equal(v6[j].at) {
			return v6[i].at.Before(v6[j].at)
		}
		return v6[i].n.ID < v6[j].n.ID
	})
	for _, e := range v6 {
		n := e.n
		if !seen("ipv6", n.Country) {
			add(First{"ipv6", n.Country, n.ID, n.OwnerID, e.at, map[string]any{"country": n.Country}})
			// Recorded so that the node is not evaluated a second time.
			add(First{"ipv6_early", n.ID, n.ID, n.OwnerID, e.at, map[string]any{"country": n.Country, "counts": false, "first": true}})
			continue
		}
		if seen("ipv6_early", n.ID) {
			continue
		}
		// The state of the country when this node brought IPv6.
		others, othersV6 := 0, 0
		for _, o := range validated {
			if o.n.ID == n.ID || o.n.Country != n.Country || o.at.After(e.at) {
				continue
			}
			others++
			if o.n.HasIPv6 && (o.n.IPv6Since == nil || !o.n.IPv6Since.After(e.at)) {
				othersV6++
			}
		}
		counts := others >= ipv6RareMinOthers && float64(othersV6)/float64(others) < ipv6RareShare
		add(First{"ipv6_early", n.ID, n.ID, n.OwnerID, e.at, map[string]any{
			"country": n.Country, "counts": counts, "others": others, "others_ipv6": othersV6,
		}})
	}
	return out
}

// NeedClosure is a coverage need that a node of the operator closed.
type NeedClosure struct {
	NeedID     string
	ScopeType  string
	Country    string
	ReasonCode string
	NodeID     string
	At         time.Time
}

// OperatorFacts is the input of the evaluation for one operator.
type OperatorFacts struct {
	UserID       string
	MemberNumber *int
	FirstNodeAt  *time.Time // when the first node of the account was validated
	Nodes        []NodeFacts
	Counted      map[string]bool // node id -> counts toward the score
	Firsts       []First         // firsts held by this operator
	Closures     []NeedClosure
}

// Award is a distinction the facts justify.
type Award struct {
	UserID  string
	Key     string
	Grade   int // 0 for single-grade distinctions
	NodeID  string
	Context map[string]any
}

type measured struct {
	value   float64
	nodeID  string
	context map[string]any
	ok      bool
}

// measure computes the current value of every distinction for the operator.
func measure(f OperatorFacts, st Settings, now time.Time) map[string]measured {
	m := map[string]measured{}
	nodes := make([]*NodeFacts, 0, len(f.Nodes))
	for i := range f.Nodes {
		if f.Counted[f.Nodes[i].ID] {
			nodes = append(nodes, &f.Nodes[i])
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	// Limited distinctions look only at the first validated node.
	if f.FirstNodeAt != nil {
		byTime := st.FoundingUntil != nil && f.FirstNodeAt.Before(*st.FoundingUntil)
		byNumber := st.FoundingMaxNumber != nil && f.MemberNumber != nil && *f.MemberNumber <= *st.FoundingMaxNumber
		if byTime || byNumber {
			ctx := map[string]any{}
			if f.MemberNumber != nil {
				ctx["member_number"] = *f.MemberNumber
			}
			m["founding_contributor"] = measured{value: 1, context: ctx, ok: true}
		}
		if st.EarlyAdopterUntil != nil && f.FirstNodeAt.Before(*st.EarlyAdopterUntil) {
			m["early_adopter"] = measured{value: 1, context: map[string]any{"since": f.FirstNodeAt.UTC().Format("2006-01")}, ok: true}
		}
	}

	var pioneer measured
	pioneer.context = map[string]any{}
	firsts := append([]First(nil), f.Firsts...)
	sort.Slice(firsts, func(i, j int) bool {
		if !firsts[i].At.Equal(firsts[j].At) {
			return firsts[i].At.Before(firsts[j].At)
		}
		return firsts[i].Kind+firsts[i].ScopeKey < firsts[j].Kind+firsts[j].ScopeKey
	})
	for _, fi := range firsts {
		switch fi.Kind {
		case "country", "asn":
			if !fi.counts() {
				continue
			}
			pioneer.value++
			if !pioneer.ok { // the context names the earliest first
				pioneer.ok, pioneer.nodeID = true, fi.NodeID
				if fi.Kind == "country" {
					pioneer.context["country"] = fi.ScopeKey
				} else {
					pioneer.context["asn"] = fi.Context["asn"]
				}
			}
		case "ipv6", "ipv6_early":
			if fi.counts() {
				if _, ok := m["ipv6_pioneer"]; !ok {
					m["ipv6_pioneer"] = measured{value: 1, nodeID: fi.NodeID, context: map[string]any{"country": fi.Context["country"]}, ok: true}
				}
			}
		}
	}
	if pioneer.ok {
		pioneer.context["firsts"] = int(pioneer.value)
		m["network_pioneer"] = pioneer
	}

	if len(f.Closures) > 0 {
		cl := append([]NeedClosure(nil), f.Closures...)
		sort.Slice(cl, func(i, j int) bool { return cl[i].At.Before(cl[j].At) })
		ctx := map[string]any{"need": cl[0].ReasonCode, "closed": len(cl)}
		if cl[0].Country != "" {
			ctx["country"] = cl[0].Country
		}
		m["gap_closer"] = measured{value: float64(len(cl)), nodeID: cl[0].NodeID, context: ctx, ok: true}
	}

	var long, avail, trusted measured
	asns, countries := map[int64]bool{}, map[string]bool{}
	for _, n := range nodes {
		days := contributingDays(n, now)
		if days > long.value {
			long = measured{value: days, nodeID: n.ID, ok: true}
		}
		if n.Uptime90d != nil && days >= highAvailabilityDays && n.UptimeDays90 >= highAvailabilityMinDay {
			if u := *n.Uptime90d * 100; u > avail.value {
				avail = measured{value: u, nodeID: n.ID, ok: true}
			}
		}
		if n.TrustLevel == "trusted" && n.TrustedSince != nil {
			if d := now.Sub(*n.TrustedSince).Hours() / 24; d > trusted.value {
				trusted = measured{value: d, nodeID: n.ID, ok: true}
			}
		}
		if n.ASN != 0 {
			asns[n.ASN] = true
		}
		if n.Country != "" {
			countries[n.Country] = true
		}
		if (n.NetworkType == "RES" || n.NetworkType == "MOB") && days >= accessNodeDays {
			if _, ok := m["access_network_contributor"]; !ok {
				m["access_network_contributor"] = measured{value: 1, nodeID: n.ID, context: map[string]any{"network_type": n.NetworkType}, ok: true}
			}
		}
		if n.Role == "anchor" {
			if _, ok := m["anchor_host"]; !ok {
				m["anchor_host"] = measured{value: 1, nodeID: n.ID, ok: true}
			}
		}
	}
	if long.ok {
		long.context = map[string]any{"days": int(long.value)}
		m["long_term_operator"] = long
	}
	if avail.ok {
		avail.context = map[string]any{"uptime_percent": round4(avail.value)}
		m["high_availability"] = avail
	}
	if trusted.ok {
		trusted.context = map[string]any{"days": int(trusted.value)}
		m["trusted_source"] = trusted
	}
	if len(asns) > 0 {
		m["multi_network_operator"] = measured{value: float64(len(asns)), context: map[string]any{"networks": len(asns)}, ok: true}
	}
	if len(countries) > 0 {
		m["multi_region_operator"] = measured{value: float64(len(countries)), context: map[string]any{"countries": len(countries)}, ok: true}
	}
	return m
}

// Evaluate returns every distinction and grade the facts justify today. It
// does not look at what is already awarded: awarding is idempotent, and
// nothing is taken away when a value falls later.
func Evaluate(f OperatorFacts, st Settings, now time.Time) []Award {
	values := measure(f, st, now)
	var out []Award
	for _, d := range Catalog(st) {
		v, ok := values[d.Key]
		if !ok || !v.ok {
			continue
		}
		if !d.Graded() {
			out = append(out, Award{f.UserID, d.Key, 0, v.nodeID, v.context})
			continue
		}
		for g, mark := range d.Thresholds {
			if v.value >= mark {
				out = append(out, Award{f.UserID, d.Key, g + 1, v.nodeID, v.context})
			}
		}
	}
	return out
}

// MissingAwards filters awards down to those not on record. existing holds
// "key|grade" for every row of the operator, revoked ones included: a revoked
// distinction is not awarded again automatically.
func MissingAwards(awards []Award, existing map[string]bool) []Award {
	var out []Award
	for _, a := range awards {
		if !existing[a.Key+"|"+strconv.Itoa(a.Grade)] {
			out = append(out, a)
		}
	}
	return out
}

// AchievementProgress is the way to the next grade of a graded distinction.
type AchievementProgress struct {
	Key       string  `json:"key"`
	NextGrade int     `json:"next_grade"`
	Current   float64 `json:"current"`
	Target    float64 `json:"target"`
	Unit      string  `json:"unit"`
}

// Progress lists, for every graded distinction, the next grade the operator
// does not hold yet. held maps a key to the highest grade on record.
func Progress(f OperatorFacts, st Settings, now time.Time, held map[string]int) []AchievementProgress {
	values := measure(f, st, now)
	// Not nil: the dashboard sends [] when every grade is held, not null.
	out := []AchievementProgress{}
	for _, d := range Catalog(st) {
		if !d.Graded() {
			continue
		}
		next := held[d.Key] + 1
		if next > d.Grades {
			continue
		}
		cur := values[d.Key].value
		if d.Unit != "percent" {
			cur = float64(int(cur))
		} else {
			cur = round4(cur)
		}
		out = append(out, AchievementProgress{Key: d.Key, NextGrade: next, Current: cur, Target: d.Thresholds[next-1], Unit: d.Unit})
	}
	return out
}

// milestoneReached returns the largest milestone at or below count: every 100
// up to 1,000, every 1,000 up to 10,000, every 10,000 beyond. 0 below 100.
func milestoneReached(count int) int {
	switch {
	case count >= 10000:
		return count / 10000 * 10000
	case count >= 1000:
		return count / 1000 * 1000
	case count >= 100:
		return count / 100 * 100
	}
	return 0
}
