// Package privacy decides which groups of nodes a public answer may describe
// (docs/api/privacy-aggregation.md, threat B8-1).
//
// A group is the set of nodes behind one entry of a public breakdown: a
// country, a region of a country, a network (ASN), a network inside a
// country, a continent, a network type inside a country, a grid cell. A
// group may be published when it describes no community node at all, or
// when it holds at least k community nodes run by at least k distinct
// operators. Nodes owned by the platform are exempt: they are servers of the
// installation in data centers and protect nobody, so they neither need the
// threshold nor help a group of community nodes to reach it.
//
// Everything here is pure except LoadFleet. The public API, the coverage
// engine and the community service use the same Gate, so one rule holds for
// every public route.
package privacy

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
)

const (
	// DefaultMinGroup is k without NETPULSE_PRIVACY_MIN_GROUP. Three is the
	// smallest value at which no member of a group can subtract its own
	// contribution and be left with the exact contribution of one other.
	DefaultMinGroup = 3
	// MinGroupFloor is the smallest k accepted. A group of one is that node.
	MinGroupFloor = 2
	// MinGroupCeiling bounds k so that a typo cannot empty every page.
	MinGroupCeiling = 50
	// EnvMinGroup names the variable that sets k.
	EnvMinGroup = "NETPULSE_PRIVACY_MIN_GROUP"
)

// ParseMinGroup reads the value of NETPULSE_PRIVACY_MIN_GROUP. An empty value
// selects DefaultMinGroup. Values below MinGroupFloor or above
// MinGroupCeiling are refused, not clamped: a privacy setting that silently
// means something else is worse than a failed start.
func ParseMinGroup(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMinGroup, nil
	}
	k, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number, got %q", EnvMinGroup, raw)
	}
	if k < MinGroupFloor || k > MinGroupCeiling {
		return 0, fmt.Errorf("%s must be between %d and %d, got %d", EnvMinGroup, MinGroupFloor, MinGroupCeiling, k)
	}
	return k, nil
}

// Normalize returns k as the gate uses it: values below the floor select the
// default. It is for zero values in Deps and Options.
func Normalize(k int) int {
	if k < MinGroupFloor {
		return DefaultMinGroup
	}
	return min(k, MinGroupCeiling)
}

// Key names one group of a public breakdown.
type Key struct {
	kind, value string
}

// String is for logs and tests.
func (k Key) String() string { return k.kind + ":" + k.value }

// IsZero reports a key that names no group.
func (k Key) IsZero() bool { return k.kind == "" }

// Country is the group of a country (ISO 3166-1 alpha-2).
func Country(cc string) Key { return Key{"country", cc} }

// ASN is the group of a network, worldwide.
func ASN(asn int64) Key { return Key{"asn", strconv.FormatInt(asn, 10)} }

// CountryASN is the group of a network inside a country.
func CountryASN(cc string, asn int64) Key {
	return Key{"country_asn", cc + "/" + strconv.FormatInt(asn, 10)}
}

// Region is the group of a subdivision of a country (ISO 3166-2 code
// without the country prefix).
func Region(cc, region string) Key { return Key{"region", cc + "/" + region} }

// Continent is the group of a continent (AF, AN, AS, EU, NA, OC, SA).
func Continent(code string) Key { return Key{"continent", code} }

// CountryType is the group of a network type (RES, MOB, DC, ...) inside a
// country.
func CountryType(cc, networkType string) Key { return Key{"country_type", cc + "/" + networkType} }

// Of returns the key of the finest group a filter or a row names: country
// and network together, one of them, or the zero key when neither is set.
func Of(cc string, asn int64) Key {
	switch {
	case cc != "" && asn > 0:
		return CountryASN(cc, asn)
	case cc != "":
		return Country(cc)
	case asn > 0:
		return ASN(asn)
	}
	return Key{}
}

// Node is one member of the fleet as the gate sees it. Operator identifies
// who runs the node (see OperatorSQL); it never leaves the process.
type Node struct {
	ID          string
	Operator    string
	Platform    bool
	Country     string
	Continent   string
	Region      string
	ASN         int64
	NetworkType string
}

type tally struct {
	platform, community int
	operators           map[string]struct{}
}

// Gate counts the members of every group and answers whether a group may be
// published. Build it once per fleet view; it is not safe for concurrent
// writes, but concurrent reads after the last Add are fine.
type Gate struct {
	k      int
	groups map[Key]*tally
}

// NewGate returns an empty gate with threshold k (normalized).
func NewGate(k int) *Gate { return &Gate{k: Normalize(k), groups: map[Key]*tally{}} }

// K is the threshold. A nil gate has the default threshold and allows
// everything it is asked about by Allows.
func (g *Gate) K() int {
	if g == nil {
		return DefaultMinGroup
	}
	return g.k
}

func (g *Gate) tally(key Key) *tally {
	t := g.groups[key]
	if t == nil {
		t = &tally{operators: map[string]struct{}{}}
		g.groups[key] = t
	}
	return t
}

// Add counts one node in the given groups. A node without an operator
// counts as its own operator.
func (g *Gate) Add(id, operator string, platform bool, keys ...Key) {
	if operator == "" {
		operator = "node:" + id
	}
	for _, key := range keys {
		if key.IsZero() {
			continue
		}
		t := g.tally(key)
		if platform {
			t.platform++
			continue
		}
		t.community++
		t.operators[operator] = struct{}{}
	}
}

// AddCounts adds members that are already counted: platform and community
// nodes and the distinct operators of the community nodes. It is for
// stored snapshots, whose operators are tokens.
func (g *Gate) AddCounts(key Key, platform, community int, operators []string) {
	if key.IsZero() {
		return
	}
	t := g.tally(key)
	t.platform += platform
	t.community += community
	for _, op := range operators {
		t.operators[op] = struct{}{}
	}
}

// Keys returns every group a node belongs to.
func Keys(n Node) []Key {
	keys := make([]Key, 0, 6)
	if n.ASN > 0 {
		keys = append(keys, ASN(n.ASN))
	}
	if n.Country == "" {
		return keys
	}
	keys = append(keys, Country(n.Country))
	continent := n.Continent
	if continent == "" {
		continent = geo.ContinentOf(n.Country)
	}
	if continent != "" {
		keys = append(keys, Continent(continent))
	}
	if n.ASN > 0 {
		keys = append(keys, CountryASN(n.Country, n.ASN))
	}
	if n.Region != "" {
		keys = append(keys, Region(n.Country, n.Region))
	}
	if n.NetworkType != "" {
		keys = append(keys, CountryType(n.Country, n.NetworkType))
	}
	return keys
}

// AddNode counts a node in all of its groups.
func (g *Gate) AddNode(n Node) { g.Add(n.ID, n.Operator, n.Platform, Keys(n)...) }

// FromNodes builds a gate over a fleet.
func FromNodes(k int, nodes []Node) *Gate {
	g := NewGate(k)
	for _, n := range nodes {
		g.AddNode(n)
	}
	return g
}

// Passes is the rule itself, for callers that count on their own (the grid
// merge): a group passes when it holds no community node, or at least k
// community nodes of at least k distinct operators.
func Passes(k, community, operators int) bool {
	return community == 0 || (community >= k && operators >= k)
}

// Allows reports whether the group may be published. A group the gate has
// never seen holds no community node and is allowed: an empty group singles
// out nobody.
func (g *Gate) Allows(key Key) bool {
	if g == nil || key.IsZero() {
		return true
	}
	t := g.groups[key]
	if t == nil {
		return true
	}
	return Passes(g.k, t.community, len(t.operators))
}

// AllowsMeasured is Allows for a measured aggregate: in addition, the
// aggregate itself must rest on at least k distinct nodes. A group can pass
// while only one of its nodes measured something in the window, and that
// aggregate would be that node's. A group of platform nodes only is exempt.
// A group the gate has not seen is not: its measurements come from nodes
// that have left the fleet, whose operators are unknown.
func (g *Gate) AllowsMeasured(key Key, nodes int) bool {
	if key.IsZero() {
		return true
	}
	if !g.Allows(key) {
		return false
	}
	if g != nil {
		if t := g.groups[key]; t != nil && t.community == 0 && t.platform > 0 {
			return true
		}
	}
	return nodes >= g.K()
}

// Community returns the number of community nodes in the group.
func (g *Gate) Community(key Key) int {
	if g == nil {
		return 0
	}
	if t := g.groups[key]; t != nil {
		return t.community
	}
	return 0
}

// Operators returns the number of distinct operators of the community nodes
// in the group.
func (g *Gate) Operators(key Key) int {
	if g == nil {
		return 0
	}
	if t := g.groups[key]; t != nil {
		return len(t.operators)
	}
	return 0
}

// Note counts what one response withholds. The zero value is ready.
type Note struct {
	K          int
	Suppressed int
}

// Withhold records one withheld group.
func (n *Note) Withhold() { n.Suppressed++ }

// Add records several withheld groups.
func (n *Note) Add(count int) { n.Suppressed += count }
