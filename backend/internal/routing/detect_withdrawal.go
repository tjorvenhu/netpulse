package routing

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// maxWithdrawalASNs is how many distinct peer networks are remembered per
// withdrawn prefix. WithdrawalMinPeerASNs is capped at this value.
const maxWithdrawalASNs = 8

type asnSet struct {
	asns [maxWithdrawalASNs]uint32
	n    uint8
}

func (s *asnSet) add(asn uint32) {
	for i := uint8(0); i < s.n; i++ {
		if s.asns[i] == asn {
			return
		}
	}
	if int(s.n) < len(s.asns) {
		s.asns[s.n] = asn
		s.n++
	}
}

type wdKey struct {
	collector string
	prefix    netip.Prefix
}

// wdEntry tracks the recent withdrawals of one prefix at one collector.
type wdEntry struct {
	first, last    time.Time
	withdrawn      asnSet    // peer networks that withdrew it
	back           asnSet    // peer networks that announced it again afterwards
	corroboratedAt time.Time // when enough peer networks had withdrawn it
	origin         uint32    // last known origin, 0 if unknown
}

type collectorMinute struct {
	withdrawals  int
	corroborated int
	byPeer       map[peerKey]int
}

type originAlert struct {
	at       time.Time
	prefixes map[netip.Prefix]bool // true once announced again
	restored int
	adopted  bool // taken over after a restart: the prefixes are not known
	back     map[netip.Prefix]struct{}
}

type rateAlert struct {
	at    time.Time
	quiet int
}

// withdrawalTracker implements the mass withdrawal detector.
//
// The unit it counts is not a withdrawal but a corroborated withdrawn
// prefix: a prefix that at least WithdrawalMinPeerASNs different peer
// networks of a collector withdrew within the window. When one BGP session
// resets or one peer drops its table, every prefix is withdrawn by exactly
// one network, so nothing is corroborated and nothing is reported. Such
// bursts are counted as recognised peer resets instead.
//
// Two rules use the unit:
//
//   - by origin: many corroborated prefixes that were last seen with the same
//     origin AS, and a large share of what was seen from that AS;
//   - by rate: the number of prefixes corroborated at a collector within one
//     minute is far above that collector's own recent minutes (robust
//     z-score over median and MAD).
type withdrawalTracker struct {
	g       *engine
	entries map[wdKey]*wdEntry

	// Last origin per prefix, learned from announcements, and how many
	// prefixes each origin has in that cache.
	originCache map[netip.Prefix]uint32
	originCount map[uint32]int

	minute  time.Time
	cur     map[string]*collectorMinute
	history map[string][]float64
	pending []Notable

	originAlerts  map[uint32]*originAlert
	alertedPrefix map[netip.Prefix]uint32
	rateAlerts    map[string]*rateAlert

	lastOriginEval time.Time
	dropped        uint64
}

func newWithdrawalTracker(g *engine) *withdrawalTracker {
	return &withdrawalTracker{
		g:             g,
		entries:       map[wdKey]*wdEntry{},
		originCache:   map[netip.Prefix]uint32{},
		originCount:   map[uint32]int{},
		cur:           map[string]*collectorMinute{},
		history:       map[string][]float64{},
		originAlerts:  map[uint32]*originAlert{},
		alertedPrefix: map[netip.Prefix]uint32{},
		rateAlerts:    map[string]*rateAlert{},
	}
}

func (w *withdrawalTracker) minPeerASNs() int {
	k := w.g.opt.WithdrawalMinPeerASNs
	if k > maxWithdrawalASNs {
		k = maxWithdrawalASNs
	}
	return k
}

func (w *withdrawalTracker) learnOrigin(prefix netip.Prefix, origin uint32) {
	if origin == 0 {
		return
	}
	old, ok := w.originCache[prefix]
	if ok && old == origin {
		return
	}
	if ok {
		w.forgetOrigin(old)
	} else if size := w.g.opt.OriginCacheSize; len(w.originCache) >= size {
		// Full: drop a random 1/64 of the cache. Map iteration order is
		// random, which is good enough here.
		n := size/64 + 1
		for p, o := range w.originCache {
			delete(w.originCache, p)
			w.forgetOrigin(o)
			if n--; n <= 0 {
				break
			}
		}
	}
	w.originCache[prefix] = origin
	w.originCount[origin]++
}

func (w *withdrawalTracker) forgetOrigin(origin uint32) {
	if c := w.originCount[origin]; c <= 1 {
		delete(w.originCount, origin)
	} else {
		w.originCount[origin] = c - 1
	}
}

func (w *withdrawalTracker) announce(now time.Time, e *Event) {
	w.roll(now)
	w.learnOrigin(e.Prefix, e.OriginASN)
	if en, ok := w.entries[wdKey{collector: e.Collector, prefix: e.Prefix}]; ok && !en.corroboratedAt.IsZero() {
		en.back.add(e.PeerASN)
	}
	if origin, ok := w.alertedPrefix[e.Prefix]; ok {
		if al := w.originAlerts[origin]; al != nil && !al.prefixes[e.Prefix] {
			al.prefixes[e.Prefix] = true
			al.restored++
		}
	}
	if al := w.originAlerts[e.OriginASN]; al != nil && al.adopted {
		if al.back == nil {
			al.back = map[netip.Prefix]struct{}{}
		}
		if len(al.back) < 10_000 {
			al.back[e.Prefix] = struct{}{}
		}
	}
}

func (w *withdrawalTracker) withdraw(now time.Time, e *Event) {
	w.roll(now)
	var cm *collectorMinute
	if e.Global {
		cm = w.cur[e.Collector]
		if cm == nil {
			cm = &collectorMinute{byPeer: map[peerKey]int{}}
			w.cur[e.Collector] = cm
		}
		cm.withdrawals++
		cm.byPeer[peerKey{collector: e.Collector, peer: e.PeerIP}]++
	}
	key := wdKey{collector: e.Collector, prefix: e.Prefix}
	en := w.entries[key]
	if en == nil {
		if len(w.entries) >= w.g.opt.WithdrawalMaxTracked {
			w.dropped++
			return
		}
		en = &wdEntry{first: now, origin: w.originCache[e.Prefix]}
		w.entries[key] = en
	}
	if !en.corroboratedAt.IsZero() && int(en.back.n) >= w.minPeerASNs() {
		// It had come back and is withdrawn again: start over.
		*en = wdEntry{first: now, origin: w.originCache[e.Prefix]}
	}
	en.last = now
	en.withdrawn.add(e.PeerASN)
	if en.corroboratedAt.IsZero() && int(en.withdrawn.n) >= w.minPeerASNs() {
		en.corroboratedAt = now
		if cm != nil {
			cm.corroborated++
		}
	}
}

// streamInterrupted is called after a reconnect. Minutes without a
// connection hold no data, which is different from "no withdrawals".
func (w *withdrawalTracker) streamInterrupted(now time.Time, gap time.Duration) {
	drop := int(gap/time.Minute) + 1
	for c, h := range w.history {
		if drop >= len(h) {
			w.history[c] = h[:0]
		} else {
			w.history[c] = h[:len(h)-drop]
		}
	}
	w.cur = map[string]*collectorMinute{}
	w.minute = now.Truncate(time.Minute)
}

// roll closes every minute that has ended since the last call.
func (w *withdrawalTracker) roll(now time.Time) {
	m := now.Truncate(time.Minute)
	if w.minute.IsZero() {
		w.minute = m
		return
	}
	if !m.After(w.minute) {
		return
	}
	if m.Sub(w.minute) > 2*time.Hour {
		// The clock jumped or the process was suspended: start over.
		w.history = map[string][]float64{}
		w.cur = map[string]*collectorMinute{}
		w.minute = m
		return
	}
	for w.minute.Before(m) {
		w.closeMinute(w.minute)
		w.cur = map[string]*collectorMinute{}
		w.minute = w.minute.Add(time.Minute)
	}
}

func (w *withdrawalTracker) closeMinute(minute time.Time) {
	end := minute.Add(time.Minute)
	collectors := map[string]struct{}{}
	for c := range w.cur {
		collectors[c] = struct{}{}
	}
	for c := range w.history {
		collectors[c] = struct{}{}
	}
	for c := range w.rateAlerts {
		collectors[c] = struct{}{}
	}
	opt := &w.g.opt
	for c := range collectors {
		cm := w.cur[c]
		if cm == nil {
			cm = &collectorMinute{}
		}
		x := float64(cm.corroborated)
		hist := w.history[c]
		warm := w.g.inWarmup(minute)
		alert := false
		var z, med float64
		if !warm && len(hist) >= opt.WithdrawalBaselineMin {
			z, med = robustZ(x, hist, maxf(1, 0.1*median(append([]float64(nil), hist...))))
			alert = cm.corroborated >= opt.WithdrawalRateMin && z >= opt.WithdrawalRateZ
		}
		ra := w.rateAlerts[c]
		switch {
		case alert && ra == nil:
			w.rateAlerts[c] = &rateAlert{at: end}
			w.pending = append(w.pending, w.rateNotable(end, minute, c, cm, z, med))
		case alert:
			ra.quiet = 0
		case ra != nil:
			if cm.corroborated < (opt.WithdrawalRateMin+1)/2 {
				ra.quiet++
			} else {
				ra.quiet = 0
			}
			if ra.quiet >= 5 || end.Sub(ra.at) >= opt.WithdrawalMaxAge {
				delete(w.rateAlerts, c)
				w.pending = append(w.pending, Notable{
					At: end, Kind: KindMassWithdrawal, AnomalyKind: AnomalyMassWithdrawal,
					Fingerprint: fingerprint(AnomalyMassWithdrawal, "collector", c),
					ScopeType:   "global", ScopeID: c, Resolved: true, Severity: SeverityInformational, RPKI: RPKIUnknown,
					Summary: "Closed: the withdrawal rate at " + c + " is back to normal",
					Details: map[string]any{"closed_reason": "the withdrawal rate is back to normal"},
				})
			}
		}
		if !alert {
			// One peer withdrawing a large part of its table without the
			// other peers following is a session or router event.
			for _, n := range cm.byPeer {
				if n >= opt.WithdrawalResetMin {
					w.g.counters.PeerResetsRecognised++
				}
			}
		}
		if !alert && ra == nil && !warm {
			hist = append(hist, x)
			if extra := len(hist) - opt.WithdrawalBaselineMinutes; extra > 0 {
				hist = append(hist[:0], hist[extra:]...)
			}
			w.history[c] = hist
		}
	}
}

func (w *withdrawalTracker) rateNotable(at, minute time.Time, collector string, cm *collectorMinute, z, med float64) Notable {
	opt := &w.g.opt
	// Evidence: which origins the corroborated prefixes of this minute had.
	byOrigin := map[uint32]int{}
	asns := map[uint32]struct{}{}
	for k, en := range w.entries {
		if k.collector != collector || en.corroboratedAt.Before(minute) || !en.corroboratedAt.Before(minute.Add(time.Minute)) {
			continue
		}
		byOrigin[en.origin]++
		for i := uint8(0); i < en.withdrawn.n; i++ {
			asns[en.withdrawn.asns[i]] = struct{}{}
		}
	}
	type oc struct {
		ASN      uint32 `json:"asn"`
		Prefixes int    `json:"prefixes"`
	}
	var top []oc
	for o, n := range byOrigin {
		if o != 0 {
			top = append(top, oc{o, n})
		}
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Prefixes != top[j].Prefixes {
			return top[i].Prefixes > top[j].Prefixes
		}
		return top[i].ASN < top[j].ASN
	})
	if len(top) > 10 {
		top = top[:10]
	}
	sev := SeverityModerate
	if z >= 2*opt.WithdrawalRateZ && cm.corroborated >= 5*opt.WithdrawalRateMin {
		sev = SeverityMajor
	}
	k := w.minPeerASNs()
	return Notable{
		At: at, Kind: KindMassWithdrawal, AnomalyKind: AnomalyMassWithdrawal,
		Collectors: []string{collector}, PeersSeen: len(cm.byPeer), PeerASNs: len(asns), RPKI: RPKIUnknown, Severity: sev,
		Summary: fmt.Sprintf("%s saw %s withdrawn by at least %d peer networks each within one minute, baseline %.0f per minute; %s from %s in total",
			collector, plural(cm.corroborated, "prefix", "prefixes"), k, med,
			plural(cm.withdrawals, "withdrawal", "withdrawals"), plural(len(cm.byPeer), "peer", "peers")),
		SummaryText: loctext.New("routing.mass_withdrawal_rate", loctext.P{"collector": collector, "prefixes": cm.corroborated,
			"min_peer_asns": k, "baseline": loctext.Round(med, 0), "withdrawals": cm.withdrawals, "peers": len(cm.byPeer)}),
		Details: map[string]any{
			"suspected":             true,
			"confidence":            "medium",
			"rule":                  "rate",
			"note":                  suspicionNote + " Only prefixes withdrawn by several peer networks are counted, so the reset of one BGP session does not trigger this.",
			"collector":             collector,
			"corroborated_prefixes": cm.corroborated,
			"withdrawals":           cm.withdrawals,
			"withdrawing_peers":     len(cm.byPeer),
			"min_peer_asns":         k,
			"baseline_median":       med,
			"baseline_minutes":      len(w.history[collector]),
			"robust_z":              z,
			"top_origins":           top,
			"unknown_origin":        byOrigin[0],
		},
		Fingerprint: fingerprint(AnomalyMassWithdrawal, "collector", collector),
		ScopeType:   "global", ScopeID: collector,
		Dimension: map[string]any{"collector": collector, "source": "ris_live"},
		Metric:    "corroborated_withdrawn_prefixes_per_min", Observed: fptr(float64(cm.corroborated)), Baseline: fptr(med), Deviation: fptr(z),
		WindowStart: minute, WindowEnd: minute.Add(time.Minute), Record: true,
	}
}

func (w *withdrawalTracker) adopt(now time.Time, parts []string, detectedAt time.Time) {
	if len(parts) < 2 {
		return
	}
	switch parts[0] {
	case "asn":
		n, err := strconv.ParseUint(parts[1], 10, 32)
		if err == nil {
			if _, ok := w.originAlerts[uint32(n)]; !ok {
				w.originAlerts[uint32(n)] = &originAlert{at: detectedAt, adopted: true, prefixes: map[netip.Prefix]bool{}}
			}
		}
	case "collector":
		if _, ok := w.rateAlerts[parts[1]]; !ok {
			w.rateAlerts[parts[1]] = &rateAlert{at: detectedAt}
		}
	}
}

// tick closes finished minutes, evaluates the by-origin rule and expires
// entries.
func (w *withdrawalTracker) tick(now time.Time, out []Notable) []Notable {
	w.roll(now)
	if len(w.pending) > 0 {
		out = append(out, w.pending...)
		w.pending = nil
	}
	if now.Sub(w.lastOriginEval) < 10*time.Second {
		return out
	}
	w.lastOriginEval = now
	opt := &w.g.opt
	k := w.minPeerASNs()

	type group struct {
		prefixes   map[netip.Prefix]struct{}
		collectors map[string]struct{}
		asns       map[uint32]struct{}
		first      time.Time
	}
	groups := map[uint32]*group{}
	for key, en := range w.entries {
		_, alerted := w.alertedPrefix[key.prefix]
		if now.Sub(en.last) > opt.WithdrawalWindow && !alerted {
			delete(w.entries, key)
			continue
		}
		if en.corroboratedAt.IsZero() || en.origin == 0 || int(en.back.n) >= k {
			continue
		}
		if now.Sub(en.corroboratedAt) > opt.WithdrawalWindow {
			continue
		}
		grp := groups[en.origin]
		if grp == nil {
			grp = &group{prefixes: map[netip.Prefix]struct{}{}, collectors: map[string]struct{}{}, asns: map[uint32]struct{}{}, first: en.first}
			groups[en.origin] = grp
		}
		grp.prefixes[key.prefix] = struct{}{}
		grp.collectors[key.collector] = struct{}{}
		for i := uint8(0); i < en.withdrawn.n; i++ {
			grp.asns[en.withdrawn.asns[i]] = struct{}{}
		}
		if en.first.Before(grp.first) {
			grp.first = en.first
		}
	}
	for origin, grp := range groups {
		n := len(grp.prefixes)
		if al := w.originAlerts[origin]; al != nil {
			// Still going on: remember further prefixes for the recovery.
			for p := range grp.prefixes {
				if _, ok := al.prefixes[p]; !ok && len(al.prefixes) < 5000 {
					al.prefixes[p] = false
					w.alertedPrefix[p] = origin
				}
			}
			continue
		}
		if w.g.inWarmup(now) {
			continue
		}
		known := w.originCount[origin]
		if known < n {
			known = n
		}
		share := float64(n) / float64(known)
		if n < opt.WithdrawalMinPrefixes || share < opt.WithdrawalMinShare {
			continue
		}
		al := &originAlert{at: now, prefixes: map[netip.Prefix]bool{}}
		sample := make([]netip.Prefix, 0, n)
		for p := range grp.prefixes {
			if len(al.prefixes) < 5000 {
				al.prefixes[p] = false
				w.alertedPrefix[p] = origin
			}
			sample = append(sample, p)
		}
		w.originAlerts[origin] = al
		sortPrefixes(sample)
		if len(sample) > 20 {
			sample = sample[:20]
		}
		sampleStr := make([]string, len(sample))
		for i, p := range sample {
			sampleStr[i] = p.String()
		}
		sev := SeverityModerate
		if n >= 100 || (share >= 0.9 && n >= 20) {
			sev = SeverityMajor
		}
		collectors := sortedKeys(grp.collectors)
		out = append(out, Notable{
			At: now, Kind: KindMassWithdrawal, AnomalyKind: AnomalyMassWithdrawal,
			OriginASN: origin, Collectors: collectors, PeersSeen: len(grp.asns), PeerASNs: len(grp.asns),
			RPKI: RPKIUnknown, Severity: sev,
			Summary: fmt.Sprintf("%s originated by %s were withdrawn within %s (%s of the %d prefixes seen from this AS), each confirmed by at least %d peer networks; seen on %s",
				plural(n, "prefix", "prefixes"), asName(origin), shortDuration(opt.WithdrawalWindow), percent(share), known, k,
				plural(len(collectors), "collector", "collectors")),
			SummaryText: loctext.New("routing.mass_withdrawal_origin", loctext.P{"prefixes": n, "origin": origin,
				"window": loctext.Duration(opt.WithdrawalWindow), "share": percentValue(share), "known": known, "min_peer_asns": k,
				"collectors": len(collectors)}),
			Details: map[string]any{
				"suspected":          true,
				"confidence":         "medium",
				"rule":               "origin",
				"note":               suspicionNote + " The share is relative to the prefixes of this AS that the observatory has seen in the stream, not to everything the AS announces.",
				"origin":             origin,
				"withdrawn_prefixes": n,
				"known_prefixes":     known,
				"share":              share,
				"min_peer_asns":      k,
				"peer_asns":          len(grp.asns),
				"collectors":         collectors,
				"window_sec":         int(opt.WithdrawalWindow.Seconds()),
				"sample_prefixes":    sampleStr,
			},
			Fingerprint: fingerprint(AnomalyMassWithdrawal, "asn", strconv.FormatUint(uint64(origin), 10)),
			ScopeType:   "asn", ScopeID: strconv.FormatUint(uint64(origin), 10),
			Dimension: map[string]any{"origin_asn": origin, "source": "ris_live"},
			Metric:    "withdrawn_prefixes", Observed: fptr(float64(n)), Baseline: fptr(float64(known)),
			WindowStart: grp.first, WindowEnd: now, Record: true,
		})
	}

	for origin, al := range w.originAlerts {
		reason := ""
		switch {
		case !al.adopted && len(al.prefixes) > 0 && al.restored*2 >= len(al.prefixes):
			reason = fmt.Sprintf("%d of %d withdrawn prefixes were announced again", al.restored, len(al.prefixes))
		case al.adopted && len(al.back) >= opt.WithdrawalMinPrefixes:
			reason = fmt.Sprintf("%s announces prefixes again", asName(origin))
		case now.Sub(al.at) >= opt.WithdrawalMaxAge:
			reason = "not announced again within " + shortDuration(opt.WithdrawalMaxAge) + "; the finding is closed, the prefixes may still be gone"
		default:
			continue
		}
		for p := range al.prefixes {
			delete(w.alertedPrefix, p)
		}
		delete(w.originAlerts, origin)
		out = append(out, Notable{
			At: now, Kind: KindMassWithdrawal, AnomalyKind: AnomalyMassWithdrawal, OriginASN: origin,
			Fingerprint: fingerprint(AnomalyMassWithdrawal, "asn", strconv.FormatUint(uint64(origin), 10)),
			ScopeType:   "asn", ScopeID: strconv.FormatUint(uint64(origin), 10),
			Resolved: true, Severity: SeverityInformational, RPKI: RPKIUnknown,
			Summary: "Closed: " + reason, Details: map[string]any{"closed_reason": reason},
		})
	}
	return out
}
