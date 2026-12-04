// Package coverage answers how well the online nodes cover the Internet and
// where the gaps are: a score from 0 to 100 with documented components, the
// list of gaps behind it, the cells of the public map, and a periodic
// snapshot for history. The formula is in docs/coverage-score.md and must be
// changed there together with this file.
package coverage

import (
	"fmt"
	"math"
	"sort"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
)

// Weights of the score components. They add up to 1.
const (
	WeightGeographicBreadth = 0.30
	WeightNetworkDiversity  = 0.25
	WeightAccessMix         = 0.20
	WeightIPv6              = 0.10
	WeightTargetObservation = 0.15
)

// Targets of the components: the value at which a component is full.
const (
	// FullASNs is the number of distinct networks that counts as full
	// network breadth.
	FullASNs = 100
	// FullResidentialShare and FullMobileShare are the shares of online nodes
	// in residential and mobile access networks that count as a full access
	// mix.
	FullResidentialShare = 0.40
	FullMobileShare      = 0.10
	// FullIPv6Share is the share of online nodes with working IPv6 that
	// counts as full.
	FullIPv6Share = 0.50
)

// Thresholds of the gap lists.
const (
	// UnderrepresentedBelow: a country with nodes is under-represented when
	// it has less than this fraction of the nodes wanted for it.
	UnderrepresentedBelow = 0.5
	// OverrepresentedShare and OverrepresentedMinNodes: a data center network
	// is over-represented when it holds more than this share of the online
	// nodes and at least this many.
	OverrepresentedShare    = 0.10
	OverrepresentedMinNodes = 3
	// LargeCountryKm2, RegionMinNodes and RegionShare: in a country of at
	// least this area with at least this many located nodes, one 8° cell
	// holding more than this share of them is reported as a concentration.
	LargeCountryKm2 = 1_000_000
	RegionMinNodes  = 4
	RegionShare     = 0.60
	// EyeballASNsPerCountry is how many of the largest access networks of a
	// country are checked for a node.
	EyeballASNsPerCountry = 5
	// maxListed caps the long gap lists.
	maxListed = 100
)

// Node is what the analysis needs to know about a node.
type Node struct {
	ID          string
	Online      bool
	Country     string
	Continent   string
	Lat, Lon    float64
	HasLocation bool
	ASN         int64
	ASName      string
	NetworkType string // DC, RES, MOB, ENT, EDU, UNK
	HasIPv6     bool
	// Hidden is public_visibility = 'hidden': the node counts in every total
	// but is in no cell of the public map.
	Hidden bool
	// Anchor is a platform anchor (ownership 'platform', role 'anchor'). The
	// public API shows anchors one by one, so they are in no cell either.
	Anchor bool
	// Operator, Platform and Member describe the node for the privacy rule
	// of public groups (package privacy): who runs it, whether the platform
	// owns it, and whether it counts as a member of its groups.
	Operator string
	Platform bool
	Member   bool
}

// TargetObservation is a measurable target with the number of online nodes
// that currently measure it and the number it wants at least (min_nodes).
type TargetObservation struct {
	ID        string
	Name      string
	Observers int
	Wanted    int
}

// AccessNetwork is an access network (residential or mobile) known to the
// registry of autonomous systems.
type AccessNetwork struct {
	Country     string
	ASN         int64
	Name        string
	NetworkType string
	PrefixesV4  int
}

// CountryStat is what the score needs to know about a country.
type CountryStat struct {
	Code      string
	Continent string
	// Users is the number of Internet users.
	Users   float64
	AreaKm2 float64
}

// Input is everything Compute looks at.
type Input struct {
	Nodes          []Node
	Targets        []TargetObservation
	AccessNetworks []AccessNetwork
	// Countries is the reference table. nil selects DefaultCountries.
	Countries []CountryStat
}

// DefaultCountries is the reference table from package geo: every country
// with a population.
func DefaultCountries() []CountryStat {
	list := geo.Countries()
	out := make([]CountryStat, 0, len(list))
	for _, c := range list {
		if c.Population <= 0 {
			continue
		}
		users, _ := c.InternetUsers()
		out = append(out, CountryStat{Code: c.Code, Continent: c.Continent, Users: users, AreaKm2: c.AreaKm2})
	}
	return out
}

// WantedNodes is the number of online nodes that counts as full coverage of
// a country: one, plus more for many Internet users and for a large area.
//
//	wanted = max(1, round(sqrt(users / 1,000,000) + sqrt(area_km2 / 1,000,000)))
//
// The square roots make the need grow slowly: a country with a hundred
// times the users wants ten times the nodes.
func WantedNodes(users, areaKm2 float64) int {
	w := int(math.Round(math.Sqrt(math.Max(0, users)/1e6) + math.Sqrt(math.Max(0, areaKm2)/1e6)))
	if w < 1 {
		return 1
	}
	return w
}

// Component is one part of the score.
type Component struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Value is 0..100.
	Value       float64 `json:"value"`
	Weight      float64 `json:"weight"`
	Explanation string  `json:"explanation"`
}

// Totals are the headline numbers of the report.
type Totals struct {
	NodesOnline      int `json:"nodes_online"`
	Countries        int `json:"countries"`
	ASNs             int `json:"asns"`
	IPv6Nodes        int `json:"ipv6_nodes"`
	ResidentialNodes int `json:"residential_nodes"`
	MobileNodes      int `json:"mobile_nodes"`
}

type CountryGap struct {
	Code   string `json:"code"`
	Nodes  int    `json:"nodes"`
	Wanted int    `json:"wanted"`
}

type ASNGap struct {
	ASN   int64   `json:"asn"`
	Name  string  `json:"name"`
	Share float64 `json:"share"`
}

type NetworkTypeGap struct {
	Country     string `json:"country"`
	NetworkType string `json:"network_type"`
}

type TargetGap struct {
	TargetID string `json:"target_id"`
	Name     string `json:"name"`
	Nodes    int    `json:"nodes"`
	Wanted   int    `json:"wanted"`
}

// RegionGap is a large country whose nodes sit mostly in one place.
type RegionGap struct {
	Country string `json:"country"`
	// Cell is the 8° grid cell that holds most of the nodes.
	Cell  string  `json:"cell"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Nodes int     `json:"nodes"`
	Share float64 `json:"share"`
}

// AccessNetworkGap is a large access network of a country without a node.
type AccessNetworkGap struct {
	Country     string `json:"country"`
	ASN         int64  `json:"asn"`
	Name        string `json:"name"`
	NetworkType string `json:"network_type"`
}

// Gaps are the lists behind the score. The first five are the API contract;
// the last three are additions.
type Gaps struct {
	// CountriesWithoutNodes is ordered by Internet users, largest first.
	CountriesWithoutNodes     []string         `json:"countries_without_nodes"`
	UnderrepresentedCountries []CountryGap     `json:"underrepresented_countries"`
	OverrepresentedASNs       []ASNGap         `json:"overrepresented_asns"`
	MissingNetworkTypes       []NetworkTypeGap `json:"missing_network_types"`
	TargetsUnderObserved      []TargetGap      `json:"targets_under_observed"`

	UnderrepresentedRegions []RegionGap        `json:"underrepresented_regions"`
	MissingEyeballASNs      []AccessNetworkGap `json:"missing_eyeball_asns"`
	CountriesWithoutIPv6    []string           `json:"countries_without_ipv6"`
}

// Report is the coverage report (CoverageReport in the API contract).
type Report struct {
	// Score is 0..100, rounded to one decimal.
	Score      float64     `json:"score"`
	Components []Component `json:"components"`
	Totals     Totals      `json:"totals"`
	Gaps       Gaps        `json:"gaps"`
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func share(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

func capped(v float64) float64 { return math.Min(1, math.Max(0, v)) }

// Compute builds the report. It is pure: the same input gives the same
// report. Only online nodes count.
func Compute(in Input) Report {
	countries := append([]CountryStat(nil), in.Countries...)
	if in.Countries == nil {
		countries = DefaultCountries()
	}
	sort.Slice(countries, func(a, b int) bool { return countries[a].Code < countries[b].Code })

	var online []*Node
	for i := range in.Nodes {
		if in.Nodes[i].Online {
			online = append(online, &in.Nodes[i])
		}
	}
	n := len(online)

	perCountry := map[string][]*Node{}
	perASN := map[int64]int{}
	asName := map[int64]string{}
	asType := map[int64]string{}
	totals := Totals{NodesOnline: n}
	withASN := 0
	for _, node := range online {
		if node.Country != "" {
			perCountry[node.Country] = append(perCountry[node.Country], node)
		}
		if node.ASN > 0 {
			perASN[node.ASN]++
			withASN++
			if node.ASName != "" {
				asName[node.ASN] = node.ASName
			}
			asType[node.ASN] = node.NetworkType
		}
		if node.HasIPv6 {
			totals.IPv6Nodes++
		}
		switch node.NetworkType {
		case "RES":
			totals.ResidentialNodes++
		case "MOB":
			totals.MobileNodes++
		}
	}
	totals.Countries, totals.ASNs = len(perCountry), len(perASN)

	report := Report{Totals: totals}
	gaps := &report.Gaps
	gaps.CountriesWithoutNodes = []string{}
	gaps.UnderrepresentedCountries = []CountryGap{}
	gaps.OverrepresentedASNs = []ASNGap{}
	gaps.MissingNetworkTypes = []NetworkTypeGap{}
	gaps.TargetsUnderObserved = []TargetGap{}
	gaps.UnderrepresentedRegions = []RegionGap{}
	gaps.MissingEyeballASNs = []AccessNetworkGap{}
	gaps.CountriesWithoutIPv6 = []string{}

	// --- Geographic breadth ------------------------------------------------
	var worldUsers, met float64
	for _, c := range countries {
		worldUsers += c.Users
	}
	users := map[string]float64{}
	area := map[string]float64{}
	covered, full := 0, 0
	type empty struct {
		code  string
		users float64
	}
	var without []empty
	for _, c := range countries {
		users[c.Code], area[c.Code] = c.Users, c.AreaKm2
		have := len(perCountry[c.Code])
		wanted := WantedNodes(c.Users, c.AreaKm2)
		if worldUsers > 0 {
			met += c.Users / worldUsers * capped(float64(have)/float64(wanted))
		}
		switch {
		case have == 0:
			without = append(without, empty{c.Code, c.Users})
		case float64(have) < UnderrepresentedBelow*float64(wanted):
			covered++
			gaps.UnderrepresentedCountries = append(gaps.UnderrepresentedCountries, CountryGap{Code: c.Code, Nodes: have, Wanted: wanted})
		default:
			covered++
			if have >= wanted {
				full++
			}
		}
	}
	sort.SliceStable(without, func(a, b int) bool { return without[a].users > without[b].users })
	for _, w := range without {
		gaps.CountriesWithoutNodes = append(gaps.CountriesWithoutNodes, w.code)
	}
	// Largest shortfall first.
	sort.SliceStable(gaps.UnderrepresentedCountries, func(a, b int) bool {
		ga, gb := gaps.UnderrepresentedCountries[a], gaps.UnderrepresentedCountries[b]
		return ga.Wanted-ga.Nodes > gb.Wanted-gb.Nodes
	})
	geographic := 100 * met
	report.Components = append(report.Components, Component{
		Key: "geographic_breadth", Label: "Geographic breadth", Value: round1(geographic), Weight: WeightGeographicBreadth,
		Explanation: fmt.Sprintf("Online nodes are in %d of %d countries, %d of them have as many nodes as wanted. Weighted by Internet users, %.1f %% of the need is met.",
			covered, len(countries), full, geographic),
	})

	// --- Network diversity -------------------------------------------------
	var sumSquares float64
	for _, count := range perASN {
		s := share(count, withASN)
		sumSquares += s * s
	}
	effective := 0.0
	if sumSquares > 0 {
		effective = 1 / sumSquares
	}
	breadth := capped(float64(len(perASN)) / FullASNs)
	evenness := 0.0
	if withASN > 0 {
		evenness = capped(effective / (float64(withASN) / 2))
	}
	network := 100 * breadth * (0.5 + 0.5*evenness)
	report.Components = append(report.Components, Component{
		Key: "network_diversity", Label: "Network diversity", Value: round1(network), Weight: WeightNetworkDiversity,
		Explanation: fmt.Sprintf("%d nodes with a known network are in %d networks (full marks from %d). By node share that is as much as %.1f equally large networks.",
			withASN, len(perASN), FullASNs, effective),
	})
	asns := make([]int64, 0, len(perASN))
	for asn := range perASN {
		asns = append(asns, asn)
	}
	sort.Slice(asns, func(a, b int) bool {
		if perASN[asns[a]] != perASN[asns[b]] {
			return perASN[asns[a]] > perASN[asns[b]]
		}
		return asns[a] < asns[b]
	})
	for _, asn := range asns {
		s := share(perASN[asn], n)
		if asType[asn] == "DC" && s > OverrepresentedShare && perASN[asn] >= OverrepresentedMinNodes {
			gaps.OverrepresentedASNs = append(gaps.OverrepresentedASNs, ASNGap{ASN: asn, Name: asName[asn], Share: math.Round(s*1000) / 1000})
		}
	}

	// --- Access networks ---------------------------------------------------
	resShare, mobShare := share(totals.ResidentialNodes, n), share(totals.MobileNodes, n)
	access := 100 * (0.7*capped(resShare/FullResidentialShare) + 0.3*capped(mobShare/FullMobileShare))
	report.Components = append(report.Components, Component{
		Key: "access_mix", Label: "Access networks", Value: round1(access), Weight: WeightAccessMix,
		Explanation: fmt.Sprintf("%.1f %% of the online nodes are in residential networks (full marks from %.0f %%) and %.1f %% in mobile networks (full marks from %.0f %%).",
			100*resShare, 100*FullResidentialShare, 100*mobShare, 100*FullMobileShare),
	})

	// --- IPv6 --------------------------------------------------------------
	v6Share := share(totals.IPv6Nodes, n)
	ipv6 := 100 * capped(v6Share/FullIPv6Share)
	report.Components = append(report.Components, Component{
		Key: "ipv6", Label: "IPv6", Value: round1(ipv6), Weight: WeightIPv6,
		Explanation: fmt.Sprintf("%.1f %% of the online nodes have working IPv6 (full marks from %.0f %%).", 100*v6Share, 100*FullIPv6Share),
	})

	// --- Target observation ------------------------------------------------
	observed := 0
	for _, t := range in.Targets {
		wanted := t.Wanted
		if wanted < 1 {
			wanted = 1
		}
		if t.Observers >= wanted {
			observed++
			continue
		}
		gaps.TargetsUnderObserved = append(gaps.TargetsUnderObserved, TargetGap{TargetID: t.ID, Name: t.Name, Nodes: t.Observers, Wanted: wanted})
	}
	sort.SliceStable(gaps.TargetsUnderObserved, func(a, b int) bool {
		ga, gb := gaps.TargetsUnderObserved[a], gaps.TargetsUnderObserved[b]
		if ga.Wanted-ga.Nodes != gb.Wanted-gb.Nodes {
			return ga.Wanted-ga.Nodes > gb.Wanted-gb.Nodes
		}
		return ga.Name < gb.Name
	})
	underObserved := len(gaps.TargetsUnderObserved)
	if underObserved > maxListed {
		gaps.TargetsUnderObserved = gaps.TargetsUnderObserved[:maxListed]
	}
	targets := 100 * share(observed, len(in.Targets))
	explanation := fmt.Sprintf("%d of %d measurable targets are measured by at least as many online nodes as they ask for.", observed, len(in.Targets))
	if len(in.Targets) == 0 {
		explanation = "There is no measurable target, so nothing is observed."
	}
	report.Components = append(report.Components, Component{
		Key: "target_observation", Label: "Target observation", Value: round1(targets), Weight: WeightTargetObservation, Explanation: explanation,
	})

	report.Score = round1(WeightGeographicBreadth*geographic + WeightNetworkDiversity*network + WeightAccessMix*access +
		WeightIPv6*ipv6 + WeightTargetObservation*targets)

	// --- Gaps inside the countries that have nodes ---------------------------
	codes := make([]string, 0, len(perCountry))
	for code := range perCountry {
		codes = append(codes, code)
	}
	// Countries with many users first: their gaps matter most.
	sort.Slice(codes, func(a, b int) bool {
		if users[codes[a]] != users[codes[b]] {
			return users[codes[a]] > users[codes[b]]
		}
		return codes[a] < codes[b]
	})
	hasASN := func(asn int64) bool { return perASN[asn] > 0 }
	networksByCountry := map[string][]AccessNetwork{}
	for _, a := range in.AccessNetworks {
		if a.NetworkType == "RES" || a.NetworkType == "MOB" {
			networksByCountry[a.Country] = append(networksByCountry[a.Country], a)
		}
	}
	grid := geo.DefaultGrid
	for _, code := range codes {
		nodes := perCountry[code]
		types := map[string]int{}
		v6, located := 0, 0
		cells := map[string]int{}
		centers := map[string]geo.Cell{}
		for _, node := range nodes {
			types[node.NetworkType]++
			if node.HasIPv6 {
				v6++
			}
			if node.HasLocation {
				located++
				c := grid.CellAt(node.Lat, node.Lon, 2)
				cells[c.ID]++
				centers[c.ID] = c
			}
		}
		for _, typ := range []string{"RES", "MOB"} {
			if types[typ] == 0 {
				gaps.MissingNetworkTypes = append(gaps.MissingNetworkTypes, NetworkTypeGap{Country: code, NetworkType: typ})
			}
		}
		if len(nodes) >= 2 && v6 == 0 {
			gaps.CountriesWithoutIPv6 = append(gaps.CountriesWithoutIPv6, code)
		}
		if area[code] >= LargeCountryKm2 && located >= RegionMinNodes {
			best := ""
			for id, count := range cells {
				if best == "" || count > cells[best] || (count == cells[best] && id < best) {
					best = id
				}
			}
			if s := share(cells[best], located); s > RegionShare {
				gaps.UnderrepresentedRegions = append(gaps.UnderrepresentedRegions, RegionGap{Country: code, Cell: best,
					Lat: centers[best].Lat, Lon: centers[best].Lon, Nodes: cells[best], Share: math.Round(s*1000) / 1000})
			}
		}
		networks := networksByCountry[code]
		sort.Slice(networks, func(a, b int) bool {
			if networks[a].PrefixesV4 != networks[b].PrefixesV4 {
				return networks[a].PrefixesV4 > networks[b].PrefixesV4
			}
			return networks[a].ASN < networks[b].ASN
		})
		for i, a := range networks {
			if i == EyeballASNsPerCountry {
				break
			}
			if !hasASN(a.ASN) {
				gaps.MissingEyeballASNs = append(gaps.MissingEyeballASNs, AccessNetworkGap{Country: code, ASN: a.ASN, Name: a.Name, NetworkType: a.NetworkType})
			}
		}
	}
	if len(gaps.MissingEyeballASNs) > maxListed {
		gaps.MissingEyeballASNs = gaps.MissingEyeballASNs[:maxListed]
	}
	return report
}
