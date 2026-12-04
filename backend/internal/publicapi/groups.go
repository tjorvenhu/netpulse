package publicapi

import (
	"math"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// scope is the set of groups one aggregate describes: the countries and
// networks it is narrowed to, by a filter or by its own row. An empty scope
// describes the whole fleet and is not a breakdown.
type scope struct {
	countries []string
	asns      []int64
}

func (s scope) empty() bool { return len(s.countries) == 0 && len(s.asns) == 0 }

// keys lists the groups of the scope. With countries and networks together
// the groups are the pairs: a network inside a country can be small where
// both alone are large.
func (s scope) keys() []privacy.Key {
	var out []privacy.Key
	switch {
	case len(s.countries) > 0 && len(s.asns) > 0:
		for _, c := range s.countries {
			for _, a := range s.asns {
				out = append(out, privacy.CountryASN(c, a))
			}
		}
	case len(s.countries) > 0:
		for _, c := range s.countries {
			out = append(out, privacy.Country(c))
		}
	default:
		for _, a := range s.asns {
			out = append(out, privacy.ASN(a))
		}
	}
	return out
}

// allows reports whether every group of the scope may be described. An
// aggregate over several groups is refused when one of them is small: the
// difference to the same query without it would describe that group.
func (s scope) allows(gate *privacy.Gate) bool {
	for _, k := range s.keys() {
		if !gate.Allows(k) {
			return false
		}
	}
	return true
}

// allowsMeasured is allows for a measured aggregate that rests on nodes
// distinct nodes: an aggregate inside a scope must rest on at least k of
// them. An empty scope is not checked.
func (s scope) allowsMeasured(gate *privacy.Gate, nodes int) bool {
	if s.empty() {
		return true
	}
	return s.allows(gate) && nodes >= gate.K()
}

// filterScope is the scope a rollup filter narrows to.
func (f rollupFilter) scope() scope { return scope{countries: f.Countries, asns: f.ASNs} }

// minNodesFor returns the number of distinct nodes an aggregate in the scope
// must rest on before anything about it is published: 0 outside any scope,
// k inside one, and "never" when the scope itself is withheld.
func minNodesFor(gate *privacy.Gate, s scope) int {
	switch {
	case s.empty():
		return 0
	case !s.allows(gate):
		return math.MaxInt
	}
	return gate.K()
}
