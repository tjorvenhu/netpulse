package routing

import (
	"net/netip"
	"sort"
	"time"
)

// route is what one peer of one collector currently says about one prefix.
type route struct {
	peerASN      uint32
	origin       uint32
	originIsSet  bool
	present      bool // announced and not withdrawn since
	seeded       bool // from a RIB snapshot, not yet confirmed by the stream
	archived     bool // last set by an archive file (RouteViews), see visibility
	path         []uint32
	lastAnnounce time.Time
	lastWithdraw time.Time
}

// prefixState is the per-prefix view over all peers.
type prefixState struct {
	prefix   netip.Prefix
	watch    netip.Prefix // covering watchlist prefix
	exact    bool         // prefix == watch
	routes   map[peerKey]*route
	carrying int  // routes with present == true
	seeded   bool // a RIB snapshot was applied, so quiet peers are known
	created  time.Time

	// Loss of visibility state machine.
	visLossSince    time.Time
	visLost         bool
	visLostAt       time.Time
	visRecoverSince time.Time
	visLowestShare  float64

	// Update churn.
	churnCount    int
	churnPeers    map[peerKey]struct{}
	churnHistory  []int
	churnUnstable bool
}

// stateTable holds the current routes of watched prefixes (the watchlist
// entries and their more specifics). It is bounded by maxPrefixes and
// maxRoutes and is owned by the processor goroutine.
type stateTable struct {
	prefixes    map[netip.Prefix]*prefixState
	routes      int
	maxPrefixes int
	maxRoutes   int

	lastEvict        time.Time
	evictedPrefixes  uint64
	rejectedPrefixes uint64
	rejectedRoutes   uint64
}

func newStateTable(maxPrefixes, maxRoutes int) *stateTable {
	return &stateTable{prefixes: map[netip.Prefix]*prefixState{}, maxPrefixes: maxPrefixes, maxRoutes: maxRoutes}
}

// get returns the state of a prefix, creating it if there is room.
func (t *stateTable) get(now time.Time, prefix, watch netip.Prefix) *prefixState {
	if ps, ok := t.prefixes[prefix]; ok {
		return ps
	}
	exact := prefix == watch
	if len(t.prefixes) >= t.maxPrefixes {
		t.evictIdle(now)
		// Watchlist entries themselves are always kept; only more specifics
		// compete for the remaining room.
		if len(t.prefixes) >= t.maxPrefixes && !exact {
			t.rejectedPrefixes++
			return nil
		}
	}
	ps := &prefixState{prefix: prefix, watch: watch, exact: exact, routes: map[peerKey]*route{}, created: now}
	t.prefixes[prefix] = ps
	return ps
}

// evictIdle removes more specifics that no peer carries any more. It scans
// the table, so it runs at most every 30 seconds.
func (t *stateTable) evictIdle(now time.Time) {
	if !t.lastEvict.IsZero() && now.Sub(t.lastEvict) < 30*time.Second {
		return
	}
	t.lastEvict = now
	for p, ps := range t.prefixes {
		if !ps.exact && ps.carrying == 0 && !ps.churnUnstable {
			t.routes -= len(ps.routes)
			delete(t.prefixes, p)
			t.evictedPrefixes++
		}
	}
}

// applied describes what an event changed.
type applied struct {
	ps *prefixState
	// previous origin of this peer's route, 0 if it had none.
	prevOrigin uint32
	hadRoute   bool
	// changed is false for a duplicate announcement or withdrawal.
	changed bool
}

// apply records one event of the stream.
func (t *stateTable) apply(now time.Time, e *Event) applied {
	ps := t.get(now, e.Prefix, e.Watch)
	if ps == nil {
		return applied{}
	}
	key := peerKey{collector: e.Collector, peer: e.PeerIP}
	r, ok := ps.routes[key]
	res := applied{ps: ps}
	if ok && r.present {
		res.prevOrigin, res.hadRoute = r.origin, true
	}
	if !ok {
		if t.routes >= t.maxRoutes {
			t.rejectedRoutes++
			return res
		}
		r = &route{peerASN: e.PeerASN}
		ps.routes[key] = r
		t.routes++
	}
	r.peerASN = e.PeerASN
	r.seeded = false
	r.archived = e.archived()
	switch e.Type {
	case Announcement:
		res.changed = !r.present || r.origin != e.OriginASN || !equalPath(r.path, e.Path)
		if !r.present {
			ps.carrying++
		}
		r.present = true
		r.origin = e.OriginASN
		r.originIsSet = e.OriginIsSet
		r.path = e.Path
		r.lastAnnounce = now
	case Withdrawal:
		res.changed = r.present || !ok
		if r.present {
			ps.carrying--
		}
		r.present = false
		r.lastWithdraw = now
	}
	return res
}

// SeedRoute is one route of a RIB snapshot (see ripestat.go).
type SeedRoute struct {
	Prefix    netip.Prefix
	Collector string
	PeerIP    netip.Addr
	PeerASN   uint32
	OriginASN uint32
	Path      []uint32
}

// seed adds a route from a RIB snapshot unless the stream already said
// something about that peer and prefix: the stream is newer.
func (t *stateTable) seed(now time.Time, watch netip.Prefix, s SeedRoute) *prefixState {
	ps := t.get(now, s.Prefix, watch)
	if ps == nil {
		return nil
	}
	ps.seeded = true
	key := peerKey{collector: s.Collector, peer: s.PeerIP}
	if _, ok := ps.routes[key]; ok {
		return ps
	}
	if t.routes >= t.maxRoutes {
		t.rejectedRoutes++
		return ps
	}
	ps.routes[key] = &route{peerASN: s.PeerASN, origin: s.OriginASN, present: true, seeded: true, path: s.Path, lastAnnounce: now}
	ps.carrying++
	t.routes++
	return ps
}

// peerDown forgets every route of a BGP session that RIS reported as down.
// The peer no longer counts as a known peer of any prefix, so a session
// reset is not mistaken for a loss of visibility.
func (t *stateTable) peerDown(key peerKey) (removed int) {
	for _, ps := range t.prefixes {
		if r, ok := ps.routes[key]; ok {
			if r.present {
				ps.carrying--
			}
			delete(ps.routes, key)
			t.routes--
			removed++
		}
	}
	return removed
}

// reset forgets all routes but keeps the prefixes and what the detectors know
// about them. It is used after an interruption of the stream that was long
// enough to make the routes guesswork; a new RIB snapshot or the stream
// fills the table again.
func (t *stateTable) reset() {
	for _, ps := range t.prefixes {
		ps.routes = map[peerKey]*route{}
		ps.carrying = 0
		ps.seeded = false
	}
	t.routes = 0
}

// forget drops routes that were withdrawn long ago, so that a peer that
// stopped carrying a prefix for good leaves the baseline. Prefixes that are
// currently reported as lost keep their peers.
func (t *stateTable) forget(now time.Time, after time.Duration) {
	for _, ps := range t.prefixes {
		if ps.visLost {
			continue
		}
		for k, r := range ps.routes {
			if !r.present && now.Sub(r.lastWithdraw) > after {
				delete(ps.routes, k)
				t.routes--
			}
		}
	}
}

// retain drops the state of prefixes that the watchlist no longer covers and
// re-links the rest to their (possibly new) covering entry.
func (t *stateTable) retain(ws *watchSet) {
	for p, ps := range t.prefixes {
		entry, ok := ws.Lookup(p)
		if !ok {
			t.routes -= len(ps.routes)
			delete(t.prefixes, p)
			continue
		}
		ps.watch = entry.Prefix
		ps.exact = entry.Prefix == p
	}
}

// visibility returns how many known peers carry the prefix and on how many
// collectors the known peers sit.
//
// Routes from archive files are left out. Such a file arrives up to half an
// hour after the fact, so its peers would still carry a prefix that the
// stream already saw withdrawn and delay every loss and recovery.
func (ps *prefixState) visibility() (carrying, known, collectors int) {
	seen := map[string]struct{}{}
	for k, r := range ps.routes {
		if r.archived {
			continue
		}
		seen[k.collector] = struct{}{}
		known++
		if r.present {
			carrying++
		}
	}
	return carrying, known, len(seen)
}

// originCount is the support for one origin of a prefix.
type originCount struct {
	origin     uint32
	peers      int
	peerASNs   int
	collectors []string
	path       []uint32
}

// origins returns the origins currently carried, most common first.
func (ps *prefixState) origins() []originCount {
	type acc struct {
		peers      int
		asns       map[uint32]struct{}
		collectors map[string]struct{}
		path       []uint32
	}
	m := map[uint32]*acc{}
	for k, r := range ps.routes {
		if !r.present {
			continue
		}
		a := m[r.origin]
		if a == nil {
			a = &acc{asns: map[uint32]struct{}{}, collectors: map[string]struct{}{}, path: r.path}
			m[r.origin] = a
		}
		a.peers++
		a.asns[r.peerASN] = struct{}{}
		a.collectors[k.collector] = struct{}{}
	}
	out := make([]originCount, 0, len(m))
	for o, a := range m {
		oc := originCount{origin: o, peers: a.peers, peerASNs: len(a.asns), path: a.path}
		for c := range a.collectors {
			oc.collectors = append(oc.collectors, c)
		}
		sort.Strings(oc.collectors)
		out = append(out, oc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].peers != out[j].peers {
			return out[i].peers > out[j].peers
		}
		return out[i].origin < out[j].origin
	})
	return out
}

// carriers returns how many peers currently carry the prefix with origin.
func (ps *prefixState) carriers(origin uint32) int {
	n := 0
	for _, r := range ps.routes {
		if r.present && r.origin == origin {
			n++
		}
	}
	return n
}

func equalPath(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
