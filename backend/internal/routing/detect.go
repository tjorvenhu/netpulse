package routing

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// OrgResolver tells which organisation an AS belongs to
// (autonomous_systems.org_name). It returns "" if that is not known.
type OrgResolver interface {
	OrgName(asn uint32) string
}

type noOrgs struct{}

func (noOrgs) OrgName(uint32) string { return "" }

// suspicionNote is stored with every finding. The detectors see BGP updates
// at route collectors, not intent.
const suspicionNote = "This is a suspicion derived from BGP updates seen by public route collectors (RIPE RIS, and RouteViews where enabled), not a confirmed cause."

// rpkiInvalidNote is the caveat required for RPKI findings.
const rpkiInvalidNote = "An RPKI-invalid announcement is not necessarily an attack. Most are caused by ROAs that were not updated after a change of origin or prefix length."

// churnMinPeers is the number of peers that must take part in a churn window.
// Updates from fewer peers are a property of those sessions, not of the
// prefix.
const churnMinPeers = 3

const maxCandidates = 20_000
const maxSightings = 4096

type originKey struct {
	prefix netip.Prefix
	asn    uint32 // new origin, or the AS in the middle of a leak pattern
}

type sighting struct {
	at      time.Time
	peerASN uint32
}

// candidate collects independent sightings of one suspicious fact until the
// thresholds are met, and remembers that it was reported.
type candidate struct {
	first     time.Time
	last      time.Time
	sightings map[peerKey]sighting
	path      []uint32
	pattern   [3]uint32 // leak: upstream tier 1, leaker, tier 1 it learned from

	alerted   bool
	alertedAt time.Time
	idleSince time.Time
}

func (c *candidate) add(now time.Time, e *Event) {
	if c.sightings == nil {
		c.sightings = map[peerKey]sighting{}
	}
	if c.first.IsZero() {
		c.first = now
	}
	c.last = now
	key := peerKey{collector: e.Collector, peer: e.PeerIP}
	if _, ok := c.sightings[key]; !ok && len(c.sightings) >= maxSightings {
		return
	}
	c.sightings[key] = sighting{at: now, peerASN: e.PeerASN}
	c.path = e.Path
}

func (c *candidate) prune(now time.Time, window time.Duration) {
	for k, s := range c.sightings {
		if now.Sub(s.at) > window {
			delete(c.sightings, k)
		}
	}
}

func (c *candidate) support() (peers, peerASNs int, collectors []string) {
	asns := map[uint32]struct{}{}
	cols := map[string]struct{}{}
	for k, s := range c.sightings {
		asns[s.peerASN] = struct{}{}
		cols[k.collector] = struct{}{}
	}
	return len(c.sightings), len(asns), sortedKeys(cols)
}

// engineCounters are exposed through Status.
type engineCounters struct {
	OriginUnknown        uint64 // announcements whose origin is an AS_SET
	CandidatesDropped    uint64
	PeerResets           uint64 // session resets applied to the state
	PeerResetsRecognised uint64 // bursts of one peer that were not reported
	SeededRoutes         uint64
}

// engine holds the detectors. It is not safe for concurrent use: the
// processor goroutine owns it. Every method takes the current time, so tests
// can replay a sequence of events without sleeping.
type engine struct {
	opt      DetectorOptions
	siblings map[uint32]int
	table    *stateTable
	watch    *watchSet
	orgs     OrgResolver
	validate func(now time.Time, prefix netip.Prefix, origin uint32) Validation

	// warmupUntil: before this time the state is known to be incomplete.
	// Loss of visibility and churn are not evaluated, and origins seen for a
	// prefix without expected origins are learned instead of reported.
	warmupUntil time.Time

	established map[netip.Prefix]map[uint32]struct{} // watch prefix -> learned origins
	origins     map[originKey]*candidate
	invalids    map[originKey]*candidate
	leaks       map[originKey]*candidate
	wd          *withdrawalTracker

	churnWindowStart time.Time
	lastForget       time.Time
	counters         engineCounters
}

func newEngine(opt DetectorOptions, table *stateTable, orgs OrgResolver, validate func(time.Time, netip.Prefix, uint32) Validation) *engine {
	if orgs == nil {
		orgs = noOrgs{}
	}
	if validate == nil {
		validate = func(time.Time, netip.Prefix, uint32) Validation { return Validation{Status: RPKIUnknown} }
	}
	g := &engine{
		table:       table,
		watch:       newWatchSet(nil),
		orgs:        orgs,
		validate:    validate,
		established: map[netip.Prefix]map[uint32]struct{}{},
		origins:     map[originKey]*candidate{},
		invalids:    map[originKey]*candidate{},
		leaks:       map[originKey]*candidate{},
	}
	g.wd = newWithdrawalTracker(g)
	g.setOptions(opt)
	return g
}

func (g *engine) setOptions(opt DetectorOptions) {
	opt.normalize()
	g.opt = opt
	sib, err := parseSiblings(builtinSiblings + "," + opt.Siblings)
	if err != nil {
		sib, _ = parseSiblings(builtinSiblings)
	}
	g.siblings = sib
}

func (g *engine) inWarmup(now time.Time) bool { return now.Before(g.warmupUntil) }

// extendWarmup is called at start and after every reconnect.
func (g *engine) extendWarmup(until time.Time) {
	if until.After(g.warmupUntil) {
		g.warmupUntil = until
	}
	for _, ps := range g.table.prefixes {
		ps.visLossSince = time.Time{}
		ps.visRecoverSince = time.Time{}
	}
}

// Reconnected is called when the stream is back after an interruption of
// length gap. Updates were missed, so the state is treated as incomplete
// until warmupUntil.
func (g *engine) Reconnected(now time.Time, gap time.Duration, warmupUntil time.Time) {
	g.extendWarmup(warmupUntil)
	g.wd.streamInterrupted(now, gap)
}

// Observe feeds one event of the stream through the state and the detectors.
// Events of watched prefixes update the state table; all events feed the
// withdrawal tracker.
func (g *engine) Observe(now time.Time, e *Event) []Notable {
	var out []Notable
	switch {
	case e.archived():
		// The withdrawal rules count per minute of arrival. A file of
		// fifteen minutes arrives at once and would look like a burst.
		if e.Type == Announcement {
			g.wd.learnOrigin(e.Prefix, e.OriginASN)
		}
	case e.Type == Announcement:
		g.wd.announce(now, e)
	default:
		g.wd.withdraw(now, e)
	}
	if !e.Watched {
		return out
	}
	entry, ok := g.watch.Get(e.Watch)
	if !ok {
		return out
	}
	ap := g.table.apply(now, e)
	if ap.ps == nil {
		return out
	}
	if !e.archived() {
		g.countChurn(ap.ps, e)
	}
	if e.Type != Announcement {
		return out
	}
	out = g.observeOrigin(now, e, entry, ap.ps, false, out)
	out = g.observeLeak(now, e, entry, out)
	return out
}

// Seed applies routes of a RIB snapshot for one watched prefix. Seeded
// routes go through the origin checks like announcements, because an
// unexpected origin that is already in place produces no further updates.
func (g *engine) Seed(now time.Time, watch netip.Prefix, routes []SeedRoute) []Notable {
	entry, ok := g.watch.Get(watch)
	if !ok {
		return nil
	}
	var out []Notable
	// The watchlist entry itself becomes "seeded" even if no peer carries
	// it: an empty snapshot is information too.
	if ps := g.table.get(now, watch, watch); ps != nil {
		ps.seeded = true
	}
	for _, s := range routes {
		covering, ok := g.watch.Lookup(s.Prefix)
		if !ok || covering.Prefix != watch {
			continue
		}
		ps := g.table.seed(now, watch, s)
		if ps == nil {
			continue
		}
		g.counters.SeededRoutes++
		e := Event{
			At: now, Collector: s.Collector, PeerASN: s.PeerASN, PeerIP: s.PeerIP, Type: Announcement,
			Prefix: s.Prefix, OriginASN: s.OriginASN, Path: s.Path, PathLen: len(s.Path),
			Watched: true, Watch: watch,
		}
		e.RPKI = g.validate(now, e.Prefix, e.OriginASN).Status
		g.wd.learnOrigin(e.Prefix, e.OriginASN)
		out = g.observeOrigin(now, &e, entry, ps, true, out)
		out = g.observeLeak(now, &e, entry, out)
	}
	return out
}

// PeerState applies a session change reported by RIS.
func (g *engine) PeerState(now time.Time, p *PeerState) {
	if !p.resetsRoutes() {
		return
	}
	key := peerKey{collector: p.Collector, peer: p.PeerIP}
	if g.table.peerDown(key) > 0 {
		g.counters.PeerResets++
	}
}

// SetWatch installs a new watchlist. Findings about prefixes that are no
// longer watched are closed.
func (g *engine) SetWatch(now time.Time, ws *watchSet) []Notable {
	var out []Notable
	g.watch = ws
	for p, ps := range g.table.prefixes {
		if _, ok := ws.Lookup(p); ok {
			continue
		}
		if ps.visLost {
			out = append(out, g.resolveSimple(now, AnomalyVisibilityLoss, KindVisibilityLoss, fingerprint(AnomalyVisibilityLoss, p.String()), p, "the prefix is no longer watched"))
		}
		if ps.churnUnstable {
			out = append(out, g.resolveSimple(now, AnomalyInstability, KindInstability, fingerprint(AnomalyInstability, p.String()), p, "the prefix is no longer watched"))
		}
	}
	g.table.retain(ws)
	drop := func(m map[originKey]*candidate, anomaly, kind string) {
		for k, c := range m {
			if _, ok := ws.Lookup(k.prefix); ok {
				continue
			}
			if c.alerted {
				out = append(out, g.resolveSimple(now, anomaly, kind, fingerprint(anomaly, k.prefix.String(), strconv.FormatUint(uint64(k.asn), 10)), k.prefix, "the prefix is no longer watched"))
			}
			delete(m, k)
		}
	}
	drop(g.origins, AnomalyOriginChange, KindOriginChange)
	drop(g.invalids, AnomalyRPKIInvalid, KindRPKIInvalid)
	drop(g.leaks, AnomalyLeakSuspected, KindLeakSuspected)
	for p := range g.established {
		if _, ok := ws.Get(p); !ok {
			delete(g.established, p)
		}
	}
	return out
}

// Tick runs the time-driven parts: expiry, visibility, churn windows and
// the per-minute evaluation of withdrawals. Call it every few seconds.
func (g *engine) Tick(now time.Time) []Notable {
	var out []Notable
	out = g.tickCandidates(now, out)
	out = g.tickVisibility(now, out)
	out = g.tickChurn(now, out)
	out = g.wd.tick(now, out)
	if now.Sub(g.lastForget) >= 10*time.Minute {
		g.lastForget = now
		g.table.forget(now, g.opt.VisibilityForgetAfter)
	}
	return out
}

func fingerprint(parts ...string) string { return strings.Join(parts, "|") }

func (g *engine) resolveSimple(now time.Time, anomaly, kind, fp string, prefix netip.Prefix, reason string) Notable {
	return Notable{
		At: now, Kind: kind, AnomalyKind: anomaly, Prefix: prefix, Fingerprint: fp,
		ScopeType: "prefix", ScopeID: prefix.String(), Resolved: true,
		Severity: SeverityInformational, RPKI: RPKIUnknown,
		Summary: "Closed: " + reason,
		Details: map[string]any{"closed_reason": reason},
	}
}

// ---------------------------------------------------------------------------
// Origin change
// ---------------------------------------------------------------------------

func (g *engine) newCandidate(m map[originKey]*candidate, key originKey) *candidate {
	if c, ok := m[key]; ok {
		return c
	}
	if len(m) >= maxCandidates {
		// Make room by dropping candidates that never reached the thresholds.
		for k, c := range m {
			if !c.alerted {
				delete(m, k)
				g.counters.CandidatesDropped++
				if len(m) < maxCandidates*9/10 {
					break
				}
			}
		}
		if len(m) >= maxCandidates {
			g.counters.CandidatesDropped++
			return nil
		}
	}
	c := &candidate{}
	m[key] = c
	return c
}

func (g *engine) observeOrigin(now time.Time, e *Event, entry *WatchEntry, ps *prefixState, fromSeed bool, out []Notable) []Notable {
	if e.OriginIsSet || e.OriginASN == 0 {
		// The path ends in an AS_SET: there is no single origin to compare.
		g.counters.OriginUnknown++
		if e.RPKI == RPKIInvalid {
			return g.observeInvalid(now, e, entry, out)
		}
		return out
	}
	origin := e.OriginASN
	known := entry.expects(origin)
	if !known {
		est := g.established[entry.Prefix]
		if _, ok := est[origin]; ok {
			known = true
		} else if len(entry.ExpectedOrigins) == 0 && (fromSeed || g.inWarmup(now) || len(est) == 0) {
			// Nobody said which origins are expected, so the first origin
			// and everything seen while the state is still being built is
			// the baseline, not a change.
			if est == nil {
				est = map[uint32]struct{}{}
				g.established[entry.Prefix] = est
			}
			est[origin] = struct{}{}
			known = true
		}
	}
	if known {
		if e.RPKI == RPKIInvalid {
			return g.observeInvalid(now, e, entry, out)
		}
		return out
	}

	key := originKey{prefix: e.Prefix, asn: origin}
	c := g.newCandidate(g.origins, key)
	if c == nil {
		return out
	}
	c.add(now, e)
	c.idleSince = time.Time{}
	if c.alerted {
		return out
	}
	c.prune(now, g.opt.OriginWindow)
	peers, peerASNs, collectors := c.support()
	if peers < g.opt.OriginMinPeers || len(collectors) < g.opt.OriginMinCollectors || peerASNs < g.opt.OriginMinPeerASNs {
		return out
	}
	c.alerted, c.alertedAt = true, now

	previous := g.previousOrigin(ps, entry, origin)
	relation, orgNew, orgPrev := g.relation(origin, previous, entry)
	v := g.validate(now, e.Prefix, origin)
	moreSpecific := e.Prefix != entry.Prefix

	// Severity: an unrelated new origin of the watched prefix itself is
	// "moderate". A more specific attracts traffic everywhere and RPKI says
	// the origin is not authorised: one step up each. RPKI valid: one step
	// down. A related origin is at most "minor".
	rank := SeverityModerate.rank()
	if moreSpecific {
		rank++
	}
	switch v.Status {
	case RPKIInvalid:
		rank++
	case RPKIValid:
		rank--
	}
	if relation != "" && rank > SeverityMinor.rank() {
		rank = SeverityMinor.rank()
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s started originating %s", asName(origin), e.Prefix)
	if moreSpecific {
		fmt.Fprintf(&sb, ", a more specific of watched %s", entry.Prefix)
	}
	if previous != 0 {
		fmt.Fprintf(&sb, ", previously %s", asName(previous))
	} else if len(entry.ExpectedOrigins) > 0 {
		fmt.Fprintf(&sb, ", expected %s", asList(entry.ExpectedOrigins))
	}
	fmt.Fprintf(&sb, "; seen by %s on %s; RPKI: %s", plural(peers, "peer", "peers"), plural(len(collectors), "collector", "collectors"), rpkiText(v))
	switch relation {
	case "same_org":
		fmt.Fprintf(&sb, "; both ASes belong to %s", orgNew)
	case "sibling":
		sb.WriteString("; both ASes are configured as siblings")
	}

	text := originChangeText(e.Prefix, entry, origin, previous, moreSpecific, peers, len(collectors), v, relation, orgNew)
	details := map[string]any{
		"suspected":        true,
		"confidence":       "medium",
		"note":             suspicionNote + " A new origin can be legitimate: a new upstream, anycast, DDoS mitigation or renumbering.",
		"watched_prefix":   entry.Prefix.String(),
		"more_specific":    moreSpecific,
		"new_origin":       origin,
		"previous_origin":  previous,
		"expected_origins": entry.ExpectedOrigins,
		"peers":            peers,
		"peer_asns":        peerASNs,
		"collectors":       collectors,
		"window_sec":       int(g.opt.OriginWindow.Seconds()),
		"thresholds":       map[string]int{"min_peers": g.opt.OriginMinPeers, "min_collectors": g.opt.OriginMinCollectors, "min_peer_asns": g.opt.OriginMinPeerASNs},
		"rpki":             rpkiDetails(v),
		"relation":         relation,
		"org_new":          orgNew,
		"org_previous":     orgPrev,
		"sample_path":      c.path,
		"sample_peers":     samplePeers(c),
		"from_rib_seed":    fromSeed,
	}
	if relation != "" {
		details["confidence"] = "low"
	}
	return append(out, Notable{
		At: now, Kind: KindOriginChange, AnomalyKind: AnomalyOriginChange,
		Prefix: e.Prefix, OriginASN: origin, PreviousOriginASN: previous, Path: c.path,
		Collectors: collectors, PeersSeen: peers, PeerASNs: peerASNs, RPKI: v.Status,
		Severity: severityFromRank(rank), Summary: sb.String(), SummaryText: text, Details: details,
		Fingerprint: fingerprint(AnomalyOriginChange, e.Prefix.String(), strconv.FormatUint(uint64(origin), 10)),
		ScopeType:   "prefix", ScopeID: e.Prefix.String(),
		Dimension: map[string]any{"ip_version": e.IPVersion(), "origin_asn": origin},
		Metric:    "peers_seeing_new_origin", Observed: fptr(float64(peers)), Baseline: fptr(0),
		WindowStart: c.first, WindowEnd: now, Record: true,
	})
}

// previousOrigin is the origin the prefix had before: what the other peers
// still carry, else what the covering watched prefix carries, else the first
// expected origin.
func (g *engine) previousOrigin(ps *prefixState, entry *WatchEntry, newOrigin uint32) uint32 {
	pick := func(ps *prefixState) uint32 {
		if ps == nil {
			return 0
		}
		for _, oc := range ps.origins() {
			if oc.origin != newOrigin && oc.origin != 0 {
				return oc.origin
			}
		}
		return 0
	}
	if o := pick(ps); o != 0 {
		return o
	}
	if ps == nil || ps.prefix != entry.Prefix {
		if o := pick(g.table.prefixes[entry.Prefix]); o != 0 {
			return o
		}
	}
	for _, o := range entry.ExpectedOrigins {
		if o != newOrigin {
			return o
		}
	}
	est := make([]uint32, 0, len(g.established[entry.Prefix]))
	for o := range g.established[entry.Prefix] {
		if o != newOrigin {
			est = append(est, o)
		}
	}
	if len(est) > 0 {
		sort.Slice(est, func(i, j int) bool { return est[i] < est[j] })
		return est[0]
	}
	return 0
}

// relation reports whether the new origin belongs to the same organisation
// as the previous or an expected origin ("same_org"), or is configured as a
// sibling of one ("sibling").
func (g *engine) relation(origin, previous uint32, entry *WatchEntry) (relation, orgNew, orgOther string) {
	others := make([]uint32, 0, len(entry.ExpectedOrigins)+1)
	if previous != 0 {
		others = append(others, previous)
	}
	others = append(others, entry.ExpectedOrigins...)
	for o := range g.established[entry.Prefix] {
		others = append(others, o)
	}
	orgNew = strings.TrimSpace(g.orgs.OrgName(origin))
	normNew := normalizeOrg(orgNew)
	if previous != 0 {
		orgOther = strings.TrimSpace(g.orgs.OrgName(previous))
	}
	for _, o := range others {
		if o == origin {
			continue
		}
		if grp := g.siblings[origin]; grp != 0 && grp == g.siblings[o] {
			return "sibling", orgNew, orgOther
		}
	}
	if normNew == "" {
		return "", orgNew, orgOther
	}
	for _, o := range others {
		if o == origin {
			continue
		}
		name := strings.TrimSpace(g.orgs.OrgName(o))
		if normalizeOrg(name) == normNew {
			return "same_org", orgNew, name
		}
	}
	return "", orgNew, orgOther
}

var orgSuffixes = map[string]bool{
	"inc": true, "incorporated": true, "llc": true, "ltd": true, "limited": true, "gmbh": true, "ag": true,
	"bv": true, "sa": true, "sas": true, "srl": true, "spa": true, "plc": true, "corp": true, "corporation": true,
	"co": true, "company": true, "ab": true, "as": true, "oy": true, "nv": true, "pty": true, "kg": true, "se": true,
}

// normalizeOrg makes organisation names comparable: lower case, punctuation
// removed, legal forms dropped.
func normalizeOrg(s string) string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r < 128
	})
	out := fields[:0]
	for _, f := range fields {
		if !orgSuffixes[f] {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

func rpkiText(v Validation) string {
	if v.Status == RPKIInvalid && v.Reason != "" {
		switch v.Reason {
		case RPKIReasonASN:
			return "invalid (origin not authorised by the covering ROA)"
		case RPKIReasonLength:
			return "invalid (more specific than the ROA allows)"
		case RPKIReasonNoOrigin:
			return "invalid (path ends in an AS_SET)"
		}
	}
	return strings.ReplaceAll(string(v.Status), "_", " ")
}

func rpkiDetails(v Validation) map[string]any {
	d := map[string]any{"status": string(v.Status)}
	if v.Reason != "" {
		d["reason"] = v.Reason
	}
	if v.CoveringCount > 0 {
		vrps := make([]map[string]any, 0, len(v.Covering))
		for _, c := range v.Covering {
			vrps = append(vrps, map[string]any{"prefix": c.Prefix.String(), "max_length": c.MaxLength, "asn": c.ASN})
		}
		d["covering_vrps"] = vrps
		d["covering_vrp_count"] = v.CoveringCount
	}
	return d
}

// samplePeers lists up to 20 sightings as collector and peer ASN.
func samplePeers(c *candidate) []map[string]any {
	keys := make([]peerKey, 0, len(c.sightings))
	for k := range c.sightings {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].collector != keys[j].collector {
			return keys[i].collector < keys[j].collector
		}
		return keys[i].peer.Compare(keys[j].peer) < 0
	})
	if len(keys) > 20 {
		keys = keys[:20]
	}
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"collector": k.collector, "peer_asn": c.sightings[k].peerASN})
	}
	return out
}

// ---------------------------------------------------------------------------
// RPKI-invalid announcements by an expected origin
// ---------------------------------------------------------------------------

func (g *engine) observeInvalid(now time.Time, e *Event, entry *WatchEntry, out []Notable) []Notable {
	key := originKey{prefix: e.Prefix, asn: e.OriginASN}
	c := g.newCandidate(g.invalids, key)
	if c == nil {
		return out
	}
	c.add(now, e)
	c.idleSince = time.Time{}
	if c.alerted {
		return out
	}
	c.prune(now, g.opt.OriginWindow)
	peers, peerASNs, collectors := c.support()
	if peers < g.opt.RPKIInvalidMinPeers {
		return out
	}
	v := g.validate(now, e.Prefix, e.OriginASN)
	if v.Status != RPKIInvalid {
		return out
	}
	c.alerted, c.alertedAt = true, now

	// Informational to moderate, never more: see rpkiInvalidNote.
	sev := SeverityMinor
	switch {
	case v.Reason == RPKIReasonLength || v.Reason == RPKIReasonNoOrigin:
		sev = SeverityInformational
	case !entry.expects(e.OriginASN):
		sev = SeverityModerate
	}
	var why string
	switch v.Reason {
	case RPKIReasonLength:
		why = "the prefix is more specific than the ROA allows"
	case RPKIReasonNoOrigin:
		why = "the path ends in an AS_SET"
	default:
		why = "the covering ROA names " + coveringASNs(v)
	}
	who := asName(e.OriginASN)
	if e.OriginASN == 0 {
		who = "an AS_SET origin"
	}
	summary := fmt.Sprintf("RPKI-invalid announcement of %s by %s (%s), seen by %s on %s; not necessarily an attack",
		e.Prefix, who, why, plural(peers, "peer", "peers"), plural(len(collectors), "collector", "collectors"))
	text := rpkiInvalidText(e.Prefix, e.OriginASN, v, peers, len(collectors))
	return append(out, Notable{
		At: now, Kind: KindRPKIInvalid, AnomalyKind: AnomalyRPKIInvalid,
		Prefix: e.Prefix, OriginASN: e.OriginASN, Path: c.path,
		Collectors: collectors, PeersSeen: peers, PeerASNs: peerASNs, RPKI: RPKIInvalid,
		Severity: sev, Summary: summary, SummaryText: text,
		Details: map[string]any{
			"suspected":       true,
			"confidence":      "low",
			"note":            rpkiInvalidNote,
			"watched_prefix":  entry.Prefix.String(),
			"origin":          e.OriginASN,
			"origin_expected": entry.expects(e.OriginASN),
			"peers":           peers,
			"peer_asns":       peerASNs,
			"collectors":      collectors,
			"rpki":            rpkiDetails(v),
			"sample_path":     c.path,
		},
		Fingerprint: fingerprint(AnomalyRPKIInvalid, e.Prefix.String(), strconv.FormatUint(uint64(e.OriginASN), 10)),
		ScopeType:   "prefix", ScopeID: e.Prefix.String(),
		Dimension: map[string]any{"ip_version": e.IPVersion(), "origin_asn": e.OriginASN, "reason": v.Reason},
		Metric:    "peers_seeing_rpki_invalid", Observed: fptr(float64(peers)), Baseline: fptr(0),
		WindowStart: c.first, WindowEnd: now, Record: true,
	})
}

func coveringASNs(v Validation) string {
	seen := map[uint32]bool{}
	var asns []uint32
	for _, c := range v.Covering {
		if !seen[c.ASN] {
			seen[c.ASN] = true
			asns = append(asns, c.ASN)
		}
	}
	sort.Slice(asns, func(i, j int) bool { return asns[i] < asns[j] })
	if len(asns) > 3 {
		return asList(asns[:3]) + " and others"
	}
	return asList(asns)
}

// ---------------------------------------------------------------------------
// Route leak suspicion
// ---------------------------------------------------------------------------

// findLeakPattern looks for "tier 1, other AS, different tier 1" in a path.
// A tier 1 network has no transit provider, so a route that a non-tier-1 AS
// learned from one tier 1 and passed on to another tier 1 went "up" after it
// went "down": a violation of the valley-free rule (RFC 7908 type 1,
// "hairpin turn with full prefix").
func (g *engine) findLeakPattern(path []uint32) (pattern [3]uint32, ok bool) {
	// Collapse prepending.
	hops := make([]uint32, 0, len(path))
	for _, a := range path {
		if n := len(hops); n == 0 || hops[n-1] != a {
			hops = append(hops, a)
		}
	}
	for i := 1; i+1 < len(hops); i++ {
		up, mid, down := hops[i-1], hops[i], hops[i+1]
		if !tier1ASNs[up] || !tier1ASNs[down] || up == down {
			continue
		}
		if tier1ASNs[mid] || largeTransitASNs[mid] {
			continue
		}
		if g.areSiblings(mid, up) || g.areSiblings(mid, down) || g.areSiblings(up, down) {
			continue
		}
		return [3]uint32{up, mid, down}, true
	}
	return pattern, false
}

func (g *engine) areSiblings(a, b uint32) bool {
	grp := g.siblings[a]
	return grp != 0 && grp == g.siblings[b]
}

func (g *engine) observeLeak(now time.Time, e *Event, entry *WatchEntry, out []Notable) []Notable {
	if !g.opt.LeakEnabled || e.PathHasSet || len(e.Path) < 3 {
		return out
	}
	pattern, ok := g.findLeakPattern(e.Path)
	if !ok {
		return out
	}
	key := originKey{prefix: e.Prefix, asn: pattern[1]}
	c := g.newCandidate(g.leaks, key)
	if c == nil {
		return out
	}
	c.add(now, e)
	c.pattern = pattern
	c.idleSince = time.Time{}
	if c.alerted {
		return out
	}
	c.prune(now, g.opt.LeakWindow)
	peers, peerASNs, collectors := c.support()
	if peerASNs < g.opt.LeakMinPeerASNs {
		return out
	}
	c.alerted, c.alertedAt = true, now
	sev := SeverityMinor
	if peerASNs >= 10 {
		sev = SeverityModerate
	}
	summary := fmt.Sprintf("Possible route leak for %s: %s appears between %s and %s in paths from %s on %s; low confidence",
		e.Prefix, asName(pattern[1]), asName(pattern[0]), asName(pattern[2]),
		plural(peerASNs, "peer network", "peer networks"), plural(len(collectors), "collector", "collectors"))
	text := loctext.New("routing.leak_suspected", loctext.P{"prefix": e.Prefix.String(), "leaker": pattern[1], "upstream": pattern[0],
		"learned_from": pattern[2], "peer_asns": peerASNs, "collectors": len(collectors)})
	return append(out, Notable{
		At: now, Kind: KindLeakSuspected, AnomalyKind: AnomalyLeakSuspected,
		Prefix: e.Prefix, OriginASN: e.OriginASN, Path: c.path,
		Collectors: collectors, PeersSeen: peers, PeerASNs: peerASNs, RPKI: e.RPKI,
		Severity: sev, Summary: summary, SummaryText: text,
		Details: map[string]any{
			"suspected":        true,
			"confidence":       "low",
			"heuristic":        "tier1_valley",
			"note":             suspicionNote + " The heuristic only knows a short list of tier 1 networks (" + tier1Source + "). Paths that were poisoned on purpose, private transit arrangements and an outdated list all produce the same pattern.",
			"watched_prefix":   entry.Prefix.String(),
			"suspected_leaker": pattern[1],
			"upstream_tier1":   pattern[0],
			"learned_from":     pattern[2],
			"peers":            peers,
			"peer_asns":        peerASNs,
			"collectors":       collectors,
			"sample_path":      c.path,
		},
		Fingerprint: fingerprint(AnomalyLeakSuspected, e.Prefix.String(), strconv.FormatUint(uint64(pattern[1]), 10)),
		ScopeType:   "prefix", ScopeID: e.Prefix.String(),
		Dimension: map[string]any{"ip_version": e.IPVersion(), "suspected_leaker": pattern[1]},
		Metric:    "peer_networks_seeing_pattern", Observed: fptr(float64(peerASNs)), Baseline: fptr(0),
		WindowStart: c.first, WindowEnd: now, Record: true,
	})
}

// ---------------------------------------------------------------------------
// Expiry of candidates
// ---------------------------------------------------------------------------

func (g *engine) tickCandidates(now time.Time, out []Notable) []Notable {
	// Origin changes: closed when no peer carries the origin any more, or
	// when the origin was added to the expected origins.
	for k, c := range g.origins {
		if !c.alerted {
			c.prune(now, g.opt.OriginWindow)
			if len(c.sightings) == 0 {
				delete(g.origins, k)
			}
			continue
		}
		entry, watched := g.watch.Lookup(k.prefix)
		reason := ""
		switch {
		case !watched:
			reason = "the prefix is no longer watched"
		case entry.expects(k.asn):
			reason = asName(k.asn) + " is now an expected origin"
		default:
			carriers := 0
			if ps := g.table.prefixes[k.prefix]; ps != nil {
				carriers = ps.carriers(k.asn)
			}
			if carriers > 0 || g.inWarmup(now) {
				// During the warm-up the table does not know yet who carries
				// what: no carrier is not evidence that the origin is gone.
				c.idleSince = time.Time{}
				continue
			}
			if c.idleSince.IsZero() {
				c.idleSince = now
				continue
			}
			if now.Sub(c.idleSince) < g.opt.OriginClearAfter {
				continue
			}
			reason = fmt.Sprintf("no peer has carried %s with origin %s for %s", k.prefix, asName(k.asn), shortDuration(g.opt.OriginClearAfter))
		}
		out = append(out, g.resolveSimple(now, AnomalyOriginChange, KindOriginChange,
			fingerprint(AnomalyOriginChange, k.prefix.String(), strconv.FormatUint(uint64(k.asn), 10)), k.prefix, reason))
		delete(g.origins, k)
	}

	// RPKI-invalid: closed when the announcement is gone or validates again.
	for k, c := range g.invalids {
		if !c.alerted {
			c.prune(now, g.opt.OriginWindow)
			if len(c.sightings) == 0 {
				delete(g.invalids, k)
			}
			continue
		}
		reason := ""
		if v := g.validate(now, k.prefix, k.asn); v.Status == RPKIValid || v.Status == RPKINotFound {
			reason = "the announcement is no longer RPKI-invalid (" + strings.ReplaceAll(string(v.Status), "_", " ") + ")"
		} else {
			carriers := 0
			if ps := g.table.prefixes[k.prefix]; ps != nil {
				carriers = ps.carriers(k.asn)
			}
			if carriers > 0 || g.inWarmup(now) {
				// During the warm-up the table does not know yet who carries
				// what: no carrier is not evidence that the origin is gone.
				c.idleSince = time.Time{}
				continue
			}
			if c.idleSince.IsZero() {
				c.idleSince = now
				continue
			}
			if now.Sub(c.idleSince) < g.opt.RPKIInvalidClearAfter {
				continue
			}
			reason = fmt.Sprintf("no peer has carried the announcement for %s", shortDuration(g.opt.RPKIInvalidClearAfter))
		}
		out = append(out, g.resolveSimple(now, AnomalyRPKIInvalid, KindRPKIInvalid,
			fingerprint(AnomalyRPKIInvalid, k.prefix.String(), strconv.FormatUint(uint64(k.asn), 10)), k.prefix, reason))
		delete(g.invalids, k)
	}

	// Leaks: closed when no peer carries a path with the pattern any more.
	for k, c := range g.leaks {
		if !c.alerted {
			c.prune(now, g.opt.LeakWindow)
			if len(c.sightings) == 0 {
				delete(g.leaks, k)
			}
			continue
		}
		present := false
		if ps := g.table.prefixes[k.prefix]; ps != nil {
			for _, r := range ps.routes {
				if !r.present {
					continue
				}
				if p, ok := g.findLeakPattern(r.path); ok && p[1] == k.asn {
					present = true
					break
				}
			}
		}
		if present {
			c.idleSince = time.Time{}
			continue
		}
		if c.idleSince.IsZero() {
			c.idleSince = now
			continue
		}
		if now.Sub(c.idleSince) < g.opt.LeakClearAfter {
			continue
		}
		out = append(out, g.resolveSimple(now, AnomalyLeakSuspected, KindLeakSuspected,
			fingerprint(AnomalyLeakSuspected, k.prefix.String(), strconv.FormatUint(uint64(k.asn), 10)), k.prefix,
			fmt.Sprintf("no peer has carried a path through %s between two tier 1 networks for %s", asName(k.asn), shortDuration(g.opt.LeakClearAfter))))
		delete(g.leaks, k)
	}
	return out
}

// ---------------------------------------------------------------------------
// Adoption of anomalies that were open before a restart
// ---------------------------------------------------------------------------

// OpenFinding identifies an anomaly that is still open in PostgreSQL.
type OpenFinding struct {
	Fingerprint string
	DetectedAt  time.Time
}

// Adopt takes over findings that an earlier process reported and that are
// still open. Without it they would stay open for ever: the detectors only
// close what they remember having reported. An adopted finding is closed by
// the normal rules, for example when no peer carries the origin any more.
func (g *engine) Adopt(now time.Time, open []OpenFinding) []Notable {
	var out []Notable
	for _, f := range open {
		parts := strings.Split(f.Fingerprint, "|")
		if len(parts) < 2 {
			continue
		}
		kind := parts[0]
		if kind == AnomalyMassWithdrawal {
			g.wd.adopt(now, parts[1:], f.DetectedAt)
			continue
		}
		prefix, err := netip.ParsePrefix(parts[1])
		if err != nil {
			continue
		}
		entry, watched := g.watch.Lookup(prefix)
		if !watched {
			out = append(out, g.resolveSimple(now, kind, notableKindOf(kind), f.Fingerprint, prefix, "the prefix is no longer watched"))
			continue
		}
		var asn uint32
		if len(parts) >= 3 {
			n, _ := strconv.ParseUint(parts[2], 10, 32)
			asn = uint32(n)
		}
		adoptCandidate := func(m map[originKey]*candidate) {
			c := g.newCandidate(m, originKey{prefix: prefix, asn: asn})
			if c == nil {
				return
			}
			c.alerted = true
			if c.first.IsZero() {
				c.first, c.alertedAt = f.DetectedAt, f.DetectedAt
			}
		}
		switch kind {
		case AnomalyOriginChange:
			adoptCandidate(g.origins)
		case AnomalyRPKIInvalid:
			adoptCandidate(g.invalids)
		case AnomalyLeakSuspected:
			adoptCandidate(g.leaks)
		case AnomalyVisibilityLoss:
			if ps := g.table.get(now, prefix, entry.Prefix); ps != nil && ps.exact {
				ps.visLost, ps.visLostAt = true, f.DetectedAt
			}
		case AnomalyInstability:
			if ps := g.table.get(now, prefix, entry.Prefix); ps != nil {
				ps.churnUnstable = true
			}
		}
	}
	return out
}

func notableKindOf(anomalyKind string) string {
	switch anomalyKind {
	case AnomalyOriginChange:
		return KindOriginChange
	case AnomalyMassWithdrawal:
		return KindMassWithdrawal
	case AnomalyLeakSuspected:
		return KindLeakSuspected
	case AnomalyRPKIInvalid:
		return KindRPKIInvalid
	case AnomalyVisibilityLoss:
		return KindVisibilityLoss
	case AnomalyInstability:
		return KindInstability
	}
	return anomalyKind
}

// routingAnomalyKinds are the anomaly kinds this package owns.
var routingAnomalyKinds = []string{
	AnomalyOriginChange, AnomalyMassWithdrawal, AnomalyLeakSuspected,
	AnomalyRPKIInvalid, AnomalyVisibilityLoss, AnomalyInstability,
}
