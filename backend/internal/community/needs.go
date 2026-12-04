package community

// Coverage needs: where the measurement network needs nodes. Pure functions.
// Rules are documented in docs/community/coverage-needs.md and must be changed
// there in the same commit.

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	// Needs that name a region or a network are only derived for countries
	// with at least this many active nodes. Below that, the list of what is
	// missing would tell where the one or two existing nodes are.
	fineScopeMinNodes = 3
	maxRegionNeeds    = 3 // per country
	maxNetworkNeeds   = 3 // per country
	pledgeLifetime    = 90 * 24 * time.Hour
	maxOpenPledges    = 20 // per account
)

// NeedSpec is a need as computed from the current population.
type NeedSpec struct {
	ScopeType    string // country, region, asn, access_type, ipv6
	ScopeKey     string
	Country      string
	RegionCode   string
	RegionName   string
	ASN          int64
	ASName       string
	NetworkType  string
	Priority     int
	Level        string
	NodesCurrent int
	NodesWanted  int
	ReasonCode   string
	Lat, Lon     *float64
	Origin       string // computed, coverage_engine
	Population   int64
}

// NeedRow is a row of coverage_needs.
type NeedRow struct {
	NeedSpec
	ID              string
	Status          string // open, closed
	OpenedAt        time.Time
	ClosedAt        *time.Time
	ClosedByNodeID  string
	ClearedSince    *time.Time
	ClearedByNodeID string
}

func levelOf(priority int) string {
	switch {
	case priority >= 75:
		return "critical"
	case priority >= 55:
		return "high"
	case priority >= 35:
		return "medium"
	}
	return "low"
}

var levelRank = map[string]int{"none": 0, "low": 1, "medium": 2, "high": 3, "critical": 4}

var validReasons = map[string]bool{
	"no_nodes": true, "too_few_nodes": true, "no_residential": true, "no_mobile": true,
	"no_ipv6": true, "major_network_missing": true, "single_network": true,
}

var validScopes = map[string]bool{"country": true, "region": true, "asn": true, "access_type": true, "ipv6": true}

type countryStats struct {
	nodes, res, mob, v6 int
	asns                map[int64]bool
	regions             map[string]int
	regionKnown         int
}

func statsByCountry(nodes []NodeFacts, now time.Time) map[string]*countryStats {
	m := map[string]*countryStats{}
	for i := range nodes {
		n := &nodes[i]
		if !n.Active(now) || n.Country == "" {
			continue
		}
		cs := m[n.Country]
		if cs == nil {
			cs = &countryStats{asns: map[int64]bool{}, regions: map[string]int{}}
			m[n.Country] = cs
		}
		cs.nodes++
		switch n.NetworkType {
		case "RES":
			cs.res++
		case "MOB":
			cs.mob++
		}
		if n.HasIPv6 {
			cs.v6++
		}
		if n.ASN != 0 {
			cs.asns[n.ASN] = true
		}
		if n.RegionCode != "" {
			cs.regions[n.RegionCode]++
			cs.regionKnown++
		}
	}
	return m
}

// ComputeNeeds derives the needs from the active validated nodes of all
// operators, the known access networks and optional hints of the coverage
// engine. The result is ordered by priority, highest first.
func ComputeNeeds(nodes []NodeFacts, now time.Time, ases []ASInfo, hints []GapHint) []NeedSpec {
	stats := statsByCountry(nodes, now)
	activeASN := map[int64]bool{}
	for i := range nodes {
		if nodes[i].Active(now) && nodes[i].ASN != 0 {
			activeASN[nodes[i].ASN] = true
		}
	}
	asByCountry := map[string][]ASInfo{}
	for _, a := range ases {
		if (a.NetworkType == "RES" || a.NetworkType == "MOB") && a.Country != "" && !activeASN[a.ASN] {
			asByCountry[a.Country] = append(asByCountry[a.Country], a)
		}
	}

	var out []NeedSpec
	for _, c := range countryTable { // sorted by code
		wanted := NodesWanted(c.Population)
		weight := populationWeight(c.Population)
		lat, lon := c.Lat, c.Lon
		mk := func(scopeType, key, reason string, severity float64, current, want int) NeedSpec {
			p := int(math.Round(100 * weight * severity))
			p = min(max(p, 0), 100)
			la, lo := lat, lon
			return NeedSpec{
				ScopeType: scopeType, ScopeKey: key, Country: c.Code, ReasonCode: reason,
				Priority: p, Level: levelOf(p), NodesCurrent: current, NodesWanted: want,
				Lat: &la, Lon: &lo, Origin: "computed", Population: c.Population,
			}
		}
		cs := stats[c.Code]
		if cs == nil || cs.nodes == 0 {
			out = append(out, mk("country", "country:"+c.Code, "no_nodes", 1, 0, wanted))
			continue
		}
		if cs.nodes < wanted {
			sev := 0.3 + 0.5*(1-float64(cs.nodes)/float64(wanted))
			out = append(out, mk("country", "country:"+c.Code+":density", "too_few_nodes", sev, cs.nodes, wanted))
		}
		if cs.nodes >= 2 && len(cs.asns) == 1 {
			out = append(out, mk("country", "country:"+c.Code+":networks", "single_network", 0.55, cs.nodes, cs.nodes+1))
		}
		if cs.res == 0 {
			n := mk("access_type", "access_type:"+c.Code+":RES", "no_residential", 0.6, 0, 1)
			n.NetworkType = "RES"
			out = append(out, n)
		}
		if cs.mob == 0 {
			n := mk("access_type", "access_type:"+c.Code+":MOB", "no_mobile", 0.45, 0, 1)
			n.NetworkType = "MOB"
			out = append(out, n)
		}
		if cs.v6 == 0 {
			out = append(out, mk("ipv6", "ipv6:"+c.Code, "no_ipv6", 0.5, 0, 1))
		}
		if cs.nodes < fineScopeMinNodes {
			continue
		}
		// A large country where every node sits in one subdivision: name the
		// populous subdivisions that have none.
		if subs := subdivisionIndex()[c.Code]; len(subs) > 0 && cs.regionKnown == cs.nodes && len(cs.regions) == 1 {
			added := 0
			for _, sub := range subs {
				if cs.regions[sub.Code] > 0 || added >= maxRegionNeeds {
					continue
				}
				n := mk("region", "region:"+c.Code+"-"+sub.Code, "no_nodes", 0.55-0.05*float64(added), 0, 1)
				n.RegionCode, n.RegionName = sub.Code, sub.Name
				la, lo := sub.Lat, sub.Lon
				n.Lat, n.Lon = &la, &lo
				out = append(out, n)
				added++
			}
		}
		// Known access networks of the country without a node, largest first.
		if list := asByCountry[c.Code]; len(list) > 0 {
			sort.Slice(list, func(i, j int) bool {
				pi, pj := -1, -1
				if list[i].Prefixes != nil {
					pi = *list[i].Prefixes
				}
				if list[j].Prefixes != nil {
					pj = *list[j].Prefixes
				}
				if pi != pj {
					return pi > pj
				}
				return list[i].ASN < list[j].ASN
			})
			for i, a := range list {
				if i >= maxNetworkNeeds {
					break
				}
				n := mk("asn", fmt.Sprintf("asn:%s:%d", c.Code, a.ASN), "major_network_missing", 0.5-0.05*float64(i), 0, 1)
				n.ASN, n.ASName, n.NetworkType = a.ASN, a.Name, a.NetworkType
				out = append(out, n)
			}
		}
	}

	// Hints of the coverage engine: raise the priority of a need we already
	// have, or add one. Region and network hints pass the same privacy gate.
	byKey := map[string]int{}
	for i := range out {
		byKey[out[i].ScopeKey] = i
	}
	for _, h := range hints {
		c, ok := countryByCode(h.Country)
		if !ok || !validScopes[h.ScopeType] || !validReasons[h.ReasonCode] || h.ScopeKey == "" ||
			!strings.HasPrefix(h.ScopeKey, h.ScopeType+":") {
			continue
		}
		p := min(max(h.Priority, 0), 100)
		if i, ok := byKey[h.ScopeKey]; ok {
			if p > out[i].Priority {
				out[i].Priority, out[i].Level = p, levelOf(p)
			}
			continue
		}
		if h.ScopeType == "region" || h.ScopeType == "asn" {
			if cs := stats[h.Country]; cs == nil || cs.nodes < fineScopeMinNodes {
				continue
			}
		}
		lat, lon := c.Lat, c.Lon
		byKey[h.ScopeKey] = len(out)
		out = append(out, NeedSpec{
			ScopeType: h.ScopeType, ScopeKey: h.ScopeKey, Country: h.Country,
			RegionCode: h.RegionCode, RegionName: h.RegionName, ASN: h.ASN, ASName: h.ASName,
			NetworkType: h.NetworkType, Priority: p, Level: levelOf(p),
			NodesCurrent: max(h.NodesCurrent, 0), NodesWanted: max(h.NodesWanted, 1),
			ReasonCode: h.ReasonCode, Lat: &lat, Lon: &lon, Origin: "coverage_engine", Population: c.Population,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].ScopeKey < out[j].ScopeKey
	})
	return out
}

// matchesNeed reports whether a node lies in the scope of a need.
func matchesNeed(n *NodeFacts, need *NeedSpec) bool {
	if n.Country == "" || n.Country != need.Country {
		return false
	}
	switch need.ScopeType {
	case "country":
		return true
	case "region":
		return n.RegionCode != "" && n.RegionCode == need.RegionCode
	case "asn":
		return n.ASN != 0 && n.ASN == need.ASN
	case "access_type":
		return n.NetworkType == need.NetworkType
	case "ipv6":
		return n.HasIPv6
	}
	return false
}

// arrivedAt is the time from which a node helps with a need: its validation,
// or the first working IPv6 for an IPv6 need.
func arrivedAt(n *NodeFacts, need *NeedSpec) (time.Time, bool) {
	if need.ScopeType == "ipv6" && n.IPv6Since != nil {
		return *n.IPv6Since, true
	}
	if n.ValidatedAt != nil {
		return *n.ValidatedAt, true
	}
	return time.Time{}, false
}

// attribute finds the node that made the condition of a need go away: the
// latest arrival in its scope after the need was opened. "" if there is none.
func attribute(row *NeedRow, nodes []NodeFacts, now time.Time) string {
	best, bestAt := "", time.Time{}
	for i := range nodes {
		n := &nodes[i]
		if !n.Active(now) || !matchesNeed(n, &row.NeedSpec) {
			continue
		}
		at, ok := arrivedAt(n, &row.NeedSpec)
		if !ok || !at.After(row.OpenedAt) {
			continue
		}
		if best == "" || at.After(bestAt) || (at.Equal(bestAt) && n.ID < best) {
			best, bestAt = n.ID, at
		}
	}
	return best
}

// NeedChanges is the result of ReconcileNeeds.
type NeedChanges struct {
	Upsert   []NeedRow // rows to insert or update, complete
	Closed   []NeedRow // subset of Upsert that was closed in this pass
	Reopened []NeedRow
	Opened   []NeedRow // new rows
}

// ReconcileNeeds compares the stored needs with the computed ones. Rows keep
// their id: a need is updated in place, closed when its condition has been
// gone for the hysteresis period, and reopened when the condition returns.
func ReconcileNeeds(existing []NeedRow, desired []NeedSpec, nodes []NodeFacts, now time.Time, hysteresis time.Duration, newID func() string) NeedChanges {
	want := make(map[string]NeedSpec, len(desired))
	for _, d := range desired {
		want[d.ScopeKey] = d
	}
	active := map[string]bool{}
	for i := range nodes {
		if nodes[i].Active(now) {
			active[nodes[i].ID] = true
		}
	}
	var ch NeedChanges
	have := make(map[string]bool, len(existing))
	for _, row := range existing {
		have[row.ScopeKey] = true
		spec, wanted := want[row.ScopeKey]
		switch {
		case row.Status == "open" && wanted:
			if !sameSpec(row.NeedSpec, spec) || row.ClearedSince != nil {
				row.NeedSpec = spec
				row.ClearedSince, row.ClearedByNodeID = nil, ""
				ch.Upsert = append(ch.Upsert, row)
			}
		case row.Status == "open":
			if row.ClearedSince == nil {
				t := now
				row.ClearedSince = &t
				row.ClearedByNodeID = attribute(&row, nodes, now)
			}
			if now.Sub(*row.ClearedSince) >= hysteresis {
				t := now
				row.Status, row.ClosedAt = "closed", &t
				row.ClosedByNodeID = ""
				if active[row.ClearedByNodeID] {
					row.ClosedByNodeID = row.ClearedByNodeID
				}
				ch.Closed = append(ch.Closed, row)
			}
			ch.Upsert = append(ch.Upsert, row)
		case wanted: // closed, and the condition is back
			row.NeedSpec = spec
			row.Status, row.OpenedAt = "open", now
			row.ClosedAt, row.ClosedByNodeID = nil, ""
			row.ClearedSince, row.ClearedByNodeID = nil, ""
			ch.Reopened = append(ch.Reopened, row)
			ch.Upsert = append(ch.Upsert, row)
		}
	}
	for _, d := range desired {
		if have[d.ScopeKey] {
			continue
		}
		row := NeedRow{NeedSpec: d, ID: newID(), Status: "open", OpenedAt: now}
		ch.Opened = append(ch.Opened, row)
		ch.Upsert = append(ch.Upsert, row)
	}
	return ch
}

func sameSpec(a, b NeedSpec) bool {
	eq := func(x, y *float64) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	return a.ScopeType == b.ScopeType && a.Country == b.Country && a.RegionCode == b.RegionCode &&
		a.RegionName == b.RegionName && a.ASN == b.ASN && a.ASName == b.ASName && a.NetworkType == b.NetworkType &&
		a.Priority == b.Priority && a.Level == b.Level && a.NodesCurrent == b.NodesCurrent &&
		a.NodesWanted == b.NodesWanted && a.ReasonCode == b.ReasonCode && eq(a.Lat, b.Lat) && eq(a.Lon, b.Lon) &&
		a.Origin == b.Origin && a.Population == b.Population
}

// Pledge is a row of coverage_pledges.
type Pledge struct {
	ID        string
	UserID    string
	NeedID    string
	Status    string
	CreatedAt time.Time
}

// PledgeChange is a status change of a pledge.
type PledgeChange struct {
	ID     string
	Status string // fulfilled, expired
	NodeID string // the fulfilling node
}

// ResolvePledges decides what happens to the open pledges: fulfilled when a
// node of the pledger closed the need or arrived in its scope after the
// pledge was made, expired when somebody else closed the need or 90 days have
// passed.
func ResolvePledges(pledges []Pledge, needs map[string]NeedRow, nodes []NodeFacts, now time.Time) []PledgeChange {
	byOwner := map[string][]*NodeFacts{}
	owner := map[string]string{}
	for i := range nodes {
		n := &nodes[i]
		owner[n.ID] = n.OwnerID
		if n.OwnerID != "" && n.Active(now) {
			byOwner[n.OwnerID] = append(byOwner[n.OwnerID], n)
		}
	}
	var out []PledgeChange
	for _, p := range pledges {
		if p.Status != "open" {
			continue
		}
		need, ok := needs[p.NeedID]
		if !ok {
			continue
		}
		if need.Status == "closed" && need.ClosedByNodeID != "" && owner[need.ClosedByNodeID] == p.UserID {
			out = append(out, PledgeChange{p.ID, "fulfilled", need.ClosedByNodeID})
			continue
		}
		fulfilled := ""
		for _, n := range byOwner[p.UserID] {
			at, ok := arrivedAt(n, &need.NeedSpec)
			if ok && matchesNeed(n, &need.NeedSpec) && !at.Before(p.CreatedAt) && (fulfilled == "" || n.ID < fulfilled) {
				fulfilled = n.ID
			}
		}
		switch {
		case fulfilled != "":
			out = append(out, PledgeChange{p.ID, "fulfilled", fulfilled})
		case need.Status == "closed", now.Sub(p.CreatedAt) >= pledgeLifetime:
			out = append(out, PledgeChange{p.ID, "expired", ""})
		}
	}
	return out
}

// SuggestNeeds orders open needs for one operator: first the needs in the
// countries of the operator's own nodes, then needs within 3,000 km of those
// countries, nearest first, then the highest priorities worldwide.
func SuggestNeeds(open []NeedRow, ownCountries []string, limit int) []NeedRow {
	own := map[string]bool{}
	var homes []Country
	for _, c := range ownCountries {
		own[c] = true
		if ct, ok := countryByCode(c); ok {
			homes = append(homes, ct)
		}
	}
	type ranked struct {
		row  NeedRow
		tier int
		dist float64
	}
	list := make([]ranked, 0, len(open))
	for _, r := range open {
		it := ranked{row: r, tier: 2}
		if own[r.Country] {
			it.tier = 0
		} else if r.Lat != nil && r.Lon != nil && len(homes) > 0 {
			it.dist = math.Inf(1)
			for _, h := range homes {
				it.dist = math.Min(it.dist, haversineKm(h.Lat, h.Lon, *r.Lat, *r.Lon))
			}
			if it.dist <= 3000 {
				it.tier = 1
			}
		}
		list = append(list, it)
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.tier == 1 && math.Round(a.dist/250) != math.Round(b.dist/250) {
			return a.dist < b.dist
		}
		if a.row.Priority != b.row.Priority {
			return a.row.Priority > b.row.Priority
		}
		return a.row.ScopeKey < b.row.ScopeKey
	})
	out := make([]NeedRow, 0, limit)
	for _, it := range list {
		if len(out) >= limit {
			break
		}
		out = append(out, it.row)
	}
	return out
}
