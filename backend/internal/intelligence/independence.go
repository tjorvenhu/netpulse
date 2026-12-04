package intelligence

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// PerspectiveRow is one node, target, type, IP version and minute of
// agg_perspective_1m. Total and OK count rows with quality >= 50, LQTotal and
// LQOK the rest.
type PerspectiveRow struct {
	TargetID      uuid.UUID
	Type          string
	IPVersion     uint8
	NodeID        uuid.UUID
	Country       string
	ASN           uint32
	Minute        time.Time
	Total, OK     uint64
	LQTotal, LQOK uint64
	LatencySum    float64
	LatencyCount  uint64
	LossSum       float64
	LossCount     uint64
}

// NodeObs is what one node saw of a series in the evaluation window.
type NodeObs struct {
	NodeID        uuid.UUID
	ASN           uint32
	Country       string
	Total, OK     uint64
	LQTotal, LQOK uint64
	LatencySum    float64
	LatencyCount  uint64
	LossSum       float64
	LossCount     uint64
	RefLatency    float64 // median of the node's hourly mean latency before the window, NaN when unknown
}

// MinuteCount is one minute of a series, over nodes with usable quality.
type MinuteCount struct {
	At           time.Time
	Total        uint64
	Failed       uint64
	LatencySum   float64
	LatencyCount uint64
}

// Perspective is the per-node view of one series.
type Perspective struct {
	Nodes       []NodeObs
	Minutes     []MinuteCount
	ByIPVersion map[string]anomaly.Counts
	Targets     map[uuid.UUID]anomaly.Counts
}

// BuildPerspective folds the rows that match into a perspective.
func BuildPerspective(rows []PerspectiveRow, match func(*PerspectiveRow) bool) Perspective {
	nodes := map[uuid.UUID]*NodeObs{}
	minutes := map[int64]*MinuteCount{}
	p := Perspective{ByIPVersion: map[string]anomaly.Counts{}, Targets: map[uuid.UUID]anomaly.Counts{}}
	for i := range rows {
		r := &rows[i]
		if match != nil && !match(r) {
			continue
		}
		n := nodes[r.NodeID]
		if n == nil {
			n = &NodeObs{NodeID: r.NodeID, ASN: r.ASN, Country: r.Country, RefLatency: math.NaN()}
			nodes[r.NodeID] = n
		}
		n.Total += r.Total
		n.OK += r.OK
		n.LQTotal += r.LQTotal
		n.LQOK += r.LQOK
		n.LatencySum += r.LatencySum
		n.LatencyCount += r.LatencyCount
		n.LossSum += r.LossSum
		n.LossCount += r.LossCount

		failed := r.Total - min(r.OK, r.Total)
		m := minutes[r.Minute.Unix()]
		if m == nil {
			m = &MinuteCount{At: r.Minute}
			minutes[r.Minute.Unix()] = m
		}
		m.Total += r.Total
		m.Failed += failed
		m.LatencySum += r.LatencySum
		m.LatencyCount += r.LatencyCount

		ipv := "4"
		if r.IPVersion == 6 {
			ipv = "6"
		}
		c := p.ByIPVersion[ipv]
		c.Total += r.Total
		c.Failed += failed
		p.ByIPVersion[ipv] = c

		t := p.Targets[r.TargetID]
		t.Total += r.Total
		t.Failed += failed
		p.Targets[r.TargetID] = t
	}
	for _, n := range nodes {
		p.Nodes = append(p.Nodes, *n)
	}
	sort.Slice(p.Nodes, func(i, j int) bool { return p.Nodes[i].NodeID.String() < p.Nodes[j].NodeID.String() })
	for _, m := range minutes {
		p.Minutes = append(p.Minutes, *m)
	}
	sort.Slice(p.Minutes, func(i, j int) bool { return p.Minutes[i].At.Before(p.Minutes[j].At) })
	return p
}

// Mode says how a node qualifies as affected.
type Mode int

const (
	ModeFailures Mode = iota
	ModeLatency
	ModeLoss
)

// Assessment is the independence of a signal plus the pieces the decision
// rules need.
type Assessment struct {
	anomaly.Independence
	SingleNode uuid.UUID // set for PatternSingleNode
	SingleASN  uint32    // set for PatternSingleASN and PatternSingleNode

	// The fields below are filled for ModeFailures only. DominantASN is the
	// network with the most failures among the reliable affected nodes.
	// RestTotal and RestOK count the measurements of all observing nodes
	// outside it. OutsideStrong says that a reliable node outside it fails
	// clearly on its own.
	DominantASN   uint32
	RestTotal     uint64
	RestOK        uint64
	OutsideStrong bool
}

// reliable reports whether a node counts as a full perspective: trusted, not
// in warm-up, and most of its data of usable quality.
func reliable(n NodeObs, info NodeInfo, known bool, cfg Config, now time.Time) bool {
	if !known || info.Trust != "trusted" {
		return false
	}
	if info.Status == "quarantined" || info.Status == "revoked" || info.Status == "pending" {
		return false
	}
	since := info.FirstResultAt
	if since.IsZero() {
		since = info.RegisteredAt
	}
	if since.IsZero() || now.Sub(since) < cfg.Warmup {
		return false
	}
	return n.LQTotal <= n.Total
}

// AssessIndependence decides which nodes are affected and how independent
// they are. exclude lists targets that fail everywhere, they do not count as
// affected targets of an observer-side scope. baseLoss is the baseline packet
// loss of the series in percent and only used by ModeLoss.
func AssessIndependence(p Perspective, world *World, mode Mode, baseLoss float64, exclude map[uuid.UUID]bool, cfg Config, now time.Time) Assessment {
	return assessIndependence(p, world, mode, baseLoss, exclude, cfg, now, 0)
}

// BeyondDominant checks that a failure pattern over several networks holds
// without its most affected network. Two failures out of five from one node
// are everyday noise, and such a node must not turn the outage of one network
// into a problem of the target. The pattern holds when a reliable node outside
// the dominant network fails clearly on its own (node_strong_min_failures,
// node_strong_fail_rate), or when all nodes outside it together are below
// bound by the Wilson rule of the series. Otherwise the assessment is redone
// with the dominant network as the only affected one.
func BeyondDominant(a Assessment, p Perspective, world *World, bound float64, exclude map[uuid.UUID]bool, cfg Config, now time.Time) Assessment {
	if a.ASNsAffected < 2 || a.OutsideStrong || a.DominantASN == 0 {
		return a
	}
	if a.RestTotal > 0 && finite(bound) {
		if _, hi := stats.Wilson(a.RestOK, a.RestTotal, cfg.WilsonZ); hi < bound {
			return a
		}
	}
	return assessIndependence(p, world, ModeFailures, math.NaN(), exclude, cfg, now, a.DominantASN)
}

// signalBound is the success rate the series had to fall below to fire.
func signalBound(sig *Signal) float64 {
	if b, ok := sig.Thresholds["bound"]; ok {
		return b
	}
	return 0.5
}

// assessIndependence is AssessIndependence with an optional restriction: when
// only is not zero, nodes outside that network observe but cannot be affected.
func assessIndependence(p Perspective, world *World, mode Mode, baseLoss float64, exclude map[uuid.UUID]bool, cfg Config, now time.Time, only uint32) Assessment {
	var a Assessment
	type failing struct {
		asn          uint32
		fails, total uint64
	}
	var failingNodes []failing
	obsTotal, obsOK := map[uint32]uint64{}, map[uint32]uint64{}
	asnsObs, ccObs := map[uint32]bool{}, map[string]bool{}
	asnsAff, ccAff := map[uint32]bool{}, map[string]bool{}
	prefixes := map[string]uuid.UUID{}
	var wObs, wAff float64
	for _, n := range p.Nodes {
		info, known := world.Nodes[n.NodeID]
		asn, cc := n.ASN, n.Country
		if known && info.ASN != 0 {
			asn = info.ASN
		}
		if known && info.Country != "" {
			cc = info.Country
		}
		rel := reliable(n, info, known, cfg, now)
		total, ok := n.Total, n.OK
		if !rel {
			total, ok = n.Total+n.LQTotal, n.OK+n.LQOK
		}
		observing := total > 0
		affected := false
		fails := total - min(ok, total)
		switch mode {
		case ModeFailures:
			affected = fails > 0 && float64(fails)/float64(total) >= cfg.NodeAffectedFailRate &&
				(fails >= uint64(cfg.NodeMinFailures) || fails == total)
			obsTotal[asn] += total
			obsOK[asn] += min(ok, total)
		case ModeLatency:
			observing = n.LatencyCount > 0
			if observing && finite(n.RefLatency) && n.RefLatency > 0 {
				cur := n.LatencySum / float64(n.LatencyCount)
				affected = cur-n.RefLatency >= cfg.LatencyMinAbsMs && (cur-n.RefLatency)/n.RefLatency >= cfg.LatencyMinRel
			}
		case ModeLoss:
			observing = n.LossCount > 0
			if observing && finite(baseLoss) {
				affected = n.LossSum/float64(n.LossCount)-baseLoss >= cfg.LossMinIncreasePct
			}
		}
		if !observing {
			continue
		}
		if only != 0 && asn != only {
			affected = false
		}
		w := 1.0
		if !rel {
			w = cfg.LowTrustWeight
		}
		a.NodesObserving++
		wObs += w
		asnsObs[asn] = true
		ccObs[cc] = true
		if !affected {
			continue
		}
		a.NodesAffected++
		wAff += w
		if !rel {
			a.WeakNodesAffected++
			continue
		}
		prefix := info.Prefix24
		if prefix == "" {
			prefix = n.NodeID.String()
		}
		if _, seen := prefixes[prefix]; !seen {
			prefixes[prefix] = n.NodeID
		}
		asnsAff[asn] = true
		ccAff[cc] = true
		if mode == ModeFailures {
			failingNodes = append(failingNodes, failing{asn, fails, total})
		}
	}
	failsByASN := map[uint32]uint64{}
	for _, n := range failingNodes {
		failsByASN[n.asn] += n.fails
	}
	for asn, n := range failsByASN {
		if best := failsByASN[a.DominantASN]; a.DominantASN == 0 || n > best || (n == best && asn < a.DominantASN) {
			a.DominantASN = asn
		}
	}
	for asn, n := range obsTotal {
		if asn != a.DominantASN {
			a.RestTotal += n
			a.RestOK += obsOK[asn]
		}
	}
	for _, n := range failingNodes {
		if n.asn != a.DominantASN && n.fails >= uint64(cfg.NodeStrongMinFailures) && float64(n.fails)/float64(n.total) >= cfg.NodeStrongFailRate {
			a.OutsideStrong = true
		}
	}
	a.ASNsObserving, a.CountriesObserving = len(asnsObs), len(ccObs)
	a.ASNsAffected, a.CountriesAffected = len(asnsAff), len(ccAff)
	for asn := range asnsAff {
		a.AffectedASNs = append(a.AffectedASNs, asn)
	}
	sort.Slice(a.AffectedASNs, func(i, j int) bool { return a.AffectedASNs[i] < a.AffectedASNs[j] })
	for cc := range ccAff {
		a.AffectedCountries = append(a.AffectedCountries, cc)
	}
	sort.Strings(a.AffectedCountries)
	if wObs > 0 {
		a.AffectedShare = wAff / wObs
	}
	switch {
	case len(prefixes) == 0 && a.WeakNodesAffected > 0:
		a.Pattern = anomaly.PatternWeakOnly
	case len(prefixes) == 0:
		a.Pattern = anomaly.PatternNone
	case len(prefixes) == 1:
		a.Pattern = anomaly.PatternSingleNode
		for _, id := range prefixes {
			a.SingleNode = id
		}
		a.SingleASN = a.AffectedASNs[0]
	case len(asnsAff) == 1:
		a.Pattern = anomaly.PatternSingleASN
		a.SingleASN = a.AffectedASNs[0]
	default:
		a.Pattern = anomaly.PatternDistributed
	}

	networks := map[string]bool{}
	a.TargetsObserved = len(p.Targets)
	for id, c := range p.Targets {
		if exclude[id] || c.Total == 0 {
			continue
		}
		if c.Failed < uint64(cfg.NodeMinFailures) || float64(c.Failed)/float64(c.Total) < cfg.NodeAffectedFailRate {
			continue
		}
		a.TargetsAffected++
		a.AffectedTargets = append(a.AffectedTargets, id.String())
		if t, ok := world.Targets[id]; ok && t.ASN != 0 {
			networks[fmt.Sprintf("as%d", t.ASN)] = true
		} else {
			networks[id.String()] = true
		}
	}
	sort.Strings(a.AffectedTargets)
	a.TargetNetworks = len(networks)
	return a
}

// Decision is what happens with a firing signal after the independence check.
type Decision struct {
	Emit       bool
	Severity   string
	Redirect   string // "", anomaly.ScopeNode or anomaly.ScopeASN: the pattern points there instead
	Suppressed string // reason when neither emitted nor redirected
}

// DecideTarget applies the independence rules to a target-level signal
// (kinds target and target_ipv). A single node or a single ASN can never
// blame a target: the signal is redirected to the node or the ASN.
func DecideTarget(sig Signal, a Assessment, cfg Config) Decision {
	switch a.Pattern {
	case anomaly.PatternNone:
		return Decision{Suppressed: "no_affected_nodes"}
	case anomaly.PatternWeakOnly:
		return Decision{Suppressed: "low_trust_only"}
	case anomaly.PatternSingleNode:
		return Decision{Redirect: anomaly.ScopeNode}
	case anomaly.PatternSingleASN:
		return Decision{Redirect: anomaly.ScopeASN}
	}
	if a.ASNsAffected < cfg.MinASNsTarget {
		return Decision{Redirect: anomaly.ScopeASN}
	}
	if sig.HardFailure && a.ASNsAffected < cfg.HardFailureMinASNs {
		return Decision{Suppressed: "warm_up"}
	}
	sev := anomaly.SeverityMinor
	switch sig.Family {
	case anomaly.FamilyAvailability, anomaly.FamilyDivergence:
		switch {
		case sig.Kind == anomaly.KindUnreachable && a.ASNsAffected >= cfg.SeverityCriticalMinASNs && a.AffectedShare >= cfg.SeverityCriticalShare:
			sev = anomaly.SeverityCritical
		case a.AffectedShare >= cfg.SeverityMajorShare && a.ASNsAffected >= cfg.SeverityMinASNs:
			sev = anomaly.SeverityMajor
		case a.AffectedShare >= cfg.SeverityModerateShare && a.ASNsAffected >= cfg.SeverityMinASNs:
			sev = anomaly.SeverityModerate
		}
		if sig.Family == anomaly.FamilyDivergence && sev == anomaly.SeverityCritical {
			sev = anomaly.SeverityMajor
		}
	default:
		if sig.Effect >= cfg.SeverityModerateEffect && a.AffectedShare >= cfg.SeverityMajorShare && a.ASNsAffected >= cfg.SeverityMinASNs {
			sev = anomaly.SeverityModerate
		}
	}
	return Decision{Emit: true, Severity: sev}
}

// DecideObserver applies the rules to an observer-side signal: one country
// or ASN, pooled over all targets or limited to one target.
func DecideObserver(sig Signal, a Assessment, cfg Config) Decision {
	switch a.Pattern {
	case anomaly.PatternNone:
		return Decision{Suppressed: "no_affected_nodes"}
	case anomaly.PatternWeakOnly:
		return Decision{Suppressed: "low_trust_only"}
	case anomaly.PatternSingleNode:
		return Decision{Redirect: anomaly.ScopeNode}
	}
	kind := sig.Key.Kind
	if kind == KindTargetCountry && a.Pattern == anomaly.PatternSingleASN {
		return Decision{Redirect: anomaly.ScopeASN}
	}
	if kind == KindCountry && a.Pattern == anomaly.PatternSingleASN {
		return Decision{Suppressed: "single_asn"}
	}
	if kind.crossKind() {
		// One network or country seeing one target fail is context, not a verdict.
		return Decision{Emit: true, Severity: anomaly.SeverityInformational}
	}
	if a.TargetsAffected == 0 {
		return Decision{Suppressed: "targets_fail_everywhere"}
	}
	if sig.HardFailure && a.NodesAffected < cfg.HardFailureMinASNs {
		return Decision{Suppressed: "warm_up"}
	}
	sev := anomaly.SeverityMinor
	switch {
	case sig.Kind == anomaly.KindUnreachable && a.AffectedShare >= cfg.ObserverMajorShare && a.TargetNetworks >= cfg.ObserverMinTargetNetwork:
		sev = anomaly.SeverityMajor
	case a.AffectedShare >= cfg.ObserverModerateShare && a.TargetNetworks >= cfg.ObserverMinTargetNetwork:
		sev = anomaly.SeverityModerate
	}
	return Decision{Emit: true, Severity: sev}
}

// Progress carries the running numbers of an anomaly from pass to pass: the
// onset, the last bad minute, cumulative counts since the onset and the worst
// window. prev is nil for a new anomaly. onsetHint, when not zero, is the
// onset found by another method (level shift search for latency).
func Progress(prev *anomaly.Details, sig Signal, p Perspective, ind anomaly.Independence, windowStart, windowEnd time.Time, onsetHint time.Time, cfg Config) (onset, lastBad time.Time, cum anomaly.Cumulative, peak anomaly.Peak) {
	failures := sig.Family == anomaly.FamilyAvailability || sig.Family == anomaly.FamilyDivergence || sig.Family == anomaly.FamilyNode
	thr := cfg.SuccessMinDrop
	if finite(sig.Baseline) && failures && sig.Family != anomaly.FamilyDivergence {
		thr = math.Max(thr, 2*(1-sig.Baseline))
	}
	bad := func(m MinuteCount) bool {
		return m.Total > 0 && float64(m.Failed)/float64(m.Total) > thr
	}

	if prev != nil && prev.OnsetAt != nil {
		onset = *prev.OnsetAt
	} else {
		onset = windowStart
		if !onsetHint.IsZero() {
			onset = onsetHint
		} else if failures {
			// The onset is the bad minute from which the failures exceed half
			// the failure share of the worst minute by the largest total
			// (a backward CUSUM). A stray bad minute before the real start does
			// not pull the onset forward, a good minute inside the run does
			// not cut it short.
			var worst float64
			for _, m := range p.Minutes {
				if m.Total > 0 {
					worst = math.Max(worst, float64(m.Failed)/float64(m.Total))
				}
			}
			ref := math.Max(thr, worst/2)
			best, sum := 0.0, 0.0
			for i := len(p.Minutes) - 1; i >= 0; i-- {
				m := p.Minutes[i]
				sum += float64(m.Failed) - ref*float64(m.Total)
				if bad(m) && sum >= best {
					best, onset = sum, m.At
				}
			}
		}
	}

	if prev != nil && prev.LastBadAt != nil {
		lastBad = *prev.LastBadAt
	}
	if failures {
		for _, m := range p.Minutes {
			if end := m.At.Add(time.Minute); bad(m) && end.After(lastBad) {
				lastBad = end
			}
		}
	} else if sig.State == StateFiring {
		lastBad = windowEnd
	}
	if lastBad.IsZero() {
		lastBad = windowEnd
	}

	cum = anomaly.Cumulative{From: onset, Through: onset}
	if prev != nil && prev.Cumulative != nil {
		cum = *prev.Cumulative
	}
	// The counts cover onset to lastBad, each minute once. Good minutes after
	// the last bad one are not part of the problem unless it comes back.
	for _, m := range p.Minutes {
		if m.At.Before(cum.Through) || m.At.Before(onset) || !m.At.Before(lastBad) {
			continue
		}
		cum.Total += m.Total
		cum.Failed += m.Failed
	}
	if lastBad.After(cum.Through) {
		cum.Through = lastBad
	}

	cur := anomaly.Peak{At: windowEnd, Total: sig.Obs.Total, Failed: sig.Obs.Failed,
		NodesAffected: ind.NodesAffected, NodesObserving: ind.NodesObserving, ASNsAffected: ind.ASNsAffected, P50Ms: sig.Obs.P50Ms}
	if sig.Obs.Total > 0 {
		cur.FailedShare = float64(sig.Obs.Failed) / float64(sig.Obs.Total)
	}
	peak = cur
	if prev != nil && prev.Peak != nil {
		old := *prev.Peak
		worse := cur.FailedShare > old.FailedShare || (cur.FailedShare == old.FailedShare && cur.NodesAffected > old.NodesAffected)
		if !failures {
			worse = cur.P50Ms != nil && (old.P50Ms == nil || *cur.P50Ms > *old.P50Ms)
		}
		if !worse {
			peak = old
		}
	}
	return onset, lastBad, cum, peak
}

// LatencyOnset looks for the start of an upward level shift in a series of
// per-minute mean latencies (oldest first). It returns the zero time when no
// shift is found, for example because it started before the series does.
func LatencyOnset(minutes []MinuteCount, cfg Config) time.Time {
	var xs []float64
	var at []time.Time
	for _, m := range minutes {
		if m.LatencyCount == 0 {
			continue
		}
		xs = append(xs, m.LatencySum/float64(m.LatencyCount))
		at = append(at, m.At)
	}
	s := stats.DetectLevelShift(xs, stats.ShiftOptions{MinSegment: 2, MinZ: cfg.LatencyZ, MinRel: cfg.LatencyMinRel / 2,
		MinAbs: cfg.LatencyMinAbsMs / 2, Floor: stats.Floor{Abs: cfg.MADFloorAbsMs, Rel: cfg.MADFloorRel}, Direction: 1})
	if !s.Found || s.Index <= 0 || s.Index >= len(at) {
		return time.Time{}
	}
	return at[s.Index]
}

// NodeTotals is one node over all targets in the evaluation window.
type NodeTotals struct {
	NodeID         uuid.UUID
	Country        string
	ASN            uint32
	Total, OK      uint64
	Targets        uint64
	TargetsFailing uint64
}

// NodeFailure is a node that fails far more than the rest of the network.
type NodeFailure struct {
	Node     NodeTotals
	FailRate float64
	RestRate float64
	Z        float64
}

// EvaluateNodes finds nodes that fail most of their measurements while the
// other nodes do not: the two-proportion test "this node fails more than the
// rest". evaluated holds every node with enough data to be judged.
func EvaluateNodes(nodes []NodeTotals, cfg Config) (failing []NodeFailure, evaluated map[uuid.UUID]bool) {
	evaluated = map[uuid.UUID]bool{}
	var allTotal, allFailed uint64
	for _, n := range nodes {
		allTotal += n.Total
		allFailed += n.Total - min(n.OK, n.Total)
	}
	for _, n := range nodes {
		if n.Total < uint64(cfg.NodeMinSamples) || n.Targets < uint64(cfg.NodeMinTargets) {
			continue
		}
		evaluated[n.NodeID] = true
		failed := n.Total - min(n.OK, n.Total)
		fr := float64(failed) / float64(n.Total)
		restTotal, restFailed := allTotal-n.Total, allFailed-failed
		if fr < cfg.NodeFailRate || restTotal == 0 {
			continue
		}
		z := stats.TwoProportionZ(failed, n.Total, restFailed, restTotal)
		if z < cfg.NodeFailZ {
			continue
		}
		failing = append(failing, NodeFailure{Node: n, FailRate: fr, RestRate: float64(restFailed) / float64(restTotal), Z: z})
	}
	sort.Slice(failing, func(i, j int) bool { return failing[i].Node.NodeID.String() < failing[j].Node.NodeID.String() })
	return failing, evaluated
}

// RefLatency is the robust reference latency of a node for one series: the
// median of its hourly mean latencies before the window. A shift that lasts
// less than half the reference period does not move it.
func RefLatency(hourlyMeans []float64) float64 {
	if len(hourlyMeans) == 0 {
		return math.NaN()
	}
	return stats.Median(hourlyMeans)
}
