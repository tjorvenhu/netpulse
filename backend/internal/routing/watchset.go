package routing

import (
	"net/netip"
	"sort"
)

// WatchEntry is one row of routing_watchlist.
type WatchEntry struct {
	ID              string
	Prefix          netip.Prefix
	ExpectedOrigins []uint32
	Label           string
	Origin          string // auto or manual
	EntityType      string
	EntityID        string
}

func (w *WatchEntry) expects(asn uint32) bool {
	for _, o := range w.ExpectedOrigins {
		if o == asn {
			return true
		}
	}
	return false
}

// watchSet is an immutable snapshot of the watchlist with a lookup from any
// prefix to the watchlist entry that covers it.
type watchSet struct {
	entries map[netip.Prefix]*WatchEntry
	lens4   []int // prefix lengths present, longest first
	lens6   []int
}

func newWatchSet(entries []WatchEntry) *watchSet {
	ws := &watchSet{entries: make(map[netip.Prefix]*WatchEntry, len(entries))}
	seen4, seen6 := map[int]bool{}, map[int]bool{}
	for i := range entries {
		e := entries[i]
		if !e.Prefix.IsValid() {
			continue
		}
		e.Prefix = e.Prefix.Masked()
		ws.entries[e.Prefix] = &e
		if e.Prefix.Addr().Is4() {
			seen4[e.Prefix.Bits()] = true
		} else {
			seen6[e.Prefix.Bits()] = true
		}
	}
	for l := range seen4 {
		ws.lens4 = append(ws.lens4, l)
	}
	for l := range seen6 {
		ws.lens6 = append(ws.lens6, l)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ws.lens4)))
	sort.Sort(sort.Reverse(sort.IntSlice(ws.lens6)))
	return ws
}

// Len returns the number of watched prefixes.
func (ws *watchSet) Len() int {
	if ws == nil {
		return 0
	}
	return len(ws.entries)
}

// Lookup returns the most specific watchlist entry that is equal to p or
// covers it.
func (ws *watchSet) Lookup(p netip.Prefix) (*WatchEntry, bool) {
	if ws == nil || len(ws.entries) == 0 || !p.IsValid() {
		return nil, false
	}
	lens := ws.lens6
	if p.Addr().Is4() {
		lens = ws.lens4
	}
	for _, l := range lens {
		if l > p.Bits() {
			continue
		}
		cand, err := p.Addr().Prefix(l)
		if err != nil {
			continue
		}
		if e, ok := ws.entries[cand]; ok {
			return e, true
		}
	}
	return nil, false
}

// Get returns the entry for exactly p.
func (ws *watchSet) Get(p netip.Prefix) (*WatchEntry, bool) {
	if ws == nil {
		return nil, false
	}
	e, ok := ws.entries[p]
	return e, ok
}

// Prefixes returns all watched prefixes in a stable order.
func (ws *watchSet) Prefixes() []netip.Prefix {
	if ws == nil {
		return nil
	}
	out := make([]netip.Prefix, 0, len(ws.entries))
	for p := range ws.entries {
		out = append(out, p)
	}
	sortPrefixes(out)
	return out
}

// Roots returns the watched prefixes that are not covered by another watched
// prefix. A RIS Live subscription with moreSpecific on a root also delivers
// everything below it, so only roots need a subscription.
func (ws *watchSet) Roots() []netip.Prefix {
	if ws == nil {
		return nil
	}
	var out []netip.Prefix
	for p := range ws.entries {
		covered := false
		lens := ws.lens6
		if p.Addr().Is4() {
			lens = ws.lens4
		}
		for _, l := range lens {
			if l >= p.Bits() {
				continue
			}
			cand, err := p.Addr().Prefix(l)
			if err != nil {
				continue
			}
			if _, ok := ws.entries[cand]; ok {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, p)
		}
	}
	sortPrefixes(out)
	return out
}

func sortPrefixes(p []netip.Prefix) {
	sort.Slice(p, func(i, j int) bool {
		if c := p[i].Addr().Compare(p[j].Addr()); c != 0 {
			return c < 0
		}
		return p[i].Bits() < p[j].Bits()
	})
}
