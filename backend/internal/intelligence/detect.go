package intelligence

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// Candidate is an anomaly the current pass wants to exist.
type Candidate struct {
	Fingerprint string
	Kind        string
	Metric      string
	ScopeType   string
	ScopeID     string
	Dimension   anomaly.Dimension
	Severity    string
	Observed    float64
	Baseline    float64
	Deviation   float64
	Details     anomaly.Details
	Immediate   bool // event anomalies open without the minimum duration

	sig       *Signal
	persp     Perspective
	onsetHint time.Time
	// redirected: derived from a target series whose pattern pointed at one
	// network. The series of that network and target replaces it when it
	// fired itself.
	redirected bool
}

type targetType struct {
	Target uuid.UUID
	Type   string
}

// passState is the working memory of one detector pass.
type passState struct {
	cfg        Config
	now        time.Time
	start, end time.Time
	world      *World
	base       *Baselines
	open       map[string]*anomaly.Anomaly
	cands      map[string]*Candidate
	states     map[string]State
	paused     bool
	res        *PassResult
}

func (ps *passState) add(c *Candidate) {
	c.Fingerprint = anomaly.Fingerprint(c.Details.Family, c.ScopeType, c.ScopeID, c.Dimension)
	if c.Details.ScopeLabel == "" {
		c.Details.ScopeLabel = ps.world.Label(c.ScopeType, c.ScopeID)
	}
	if old := ps.cands[c.Fingerprint]; old != nil && anomaly.SeverityRank(old.Severity) >= anomaly.SeverityRank(c.Severity) &&
		(!old.redirected || c.redirected) {
		return
	}
	ps.cands[c.Fingerprint] = c
}

func (ps *passState) suppress(reason, fp string) {
	ps.res.Suppressed[reason]++
	ps.states[fp] = StateOK
}

// view returns the baseline of a series, with the warm-up of its target.
func (ps *passState) view(key SeriesKey) SeriesBaseline {
	b := ps.base.View(key, ps.start.Add(ps.cfg.Window/2), ps.now, ps.cfg)
	if key.TargetID != uuid.Nil {
		if t, ok := ps.world.Targets[key.TargetID]; ok && ps.now.Sub(t.CreatedAt) < ps.cfg.Warmup {
			b.WarmUp = true
		}
	}
	return b
}

func pooledAdd(dst map[SeriesKey]*WindowStats, k SeriesKey, w WindowStats) {
	p := dst[k]
	if p == nil {
		e := EmptyWindow()
		e.Errors = map[string]uint64{}
		p = &e
		dst[k] = p
	}
	p.Total += w.Total
	p.OK += w.OK
	p.RecentTotal += w.RecentTotal
	p.RecentOK += w.RecentOK
	for class, n := range w.Errors {
		p.Errors[class] += n
	}
}

type firing struct {
	ev   *Evaluation
	sig  *Signal
	mode Mode
}

func kindRank(k ScopeKind) int {
	switch k {
	case KindTarget:
		return 0
	case KindTargetIPV:
		return 1
	case KindASN:
		return 2
	case KindCountry:
		return 3
	}
	return 4
}

func seriesCandidate(sig *Signal, scopeType, scopeID string, dim anomaly.Dimension, severity string, a Assessment, p Perspective) *Candidate {
	c := &Candidate{Kind: sig.Kind, Metric: sig.Metric, ScopeType: scopeType, ScopeID: scopeID, Dimension: dim, Severity: severity,
		Observed: sig.Observed, Baseline: sig.Baseline, Deviation: sig.Deviation, sig: sig, persp: p}
	ind := a.Independence
	obs := sig.Obs
	c.Details = anomaly.Details{Family: sig.Family, Type: sig.Key.Type, Rule: sig.Rule, Explanation: sig.Explanation,
		Thresholds: sig.Thresholds, Observed: &obs, Baseline: sig.Base, Independence: &ind, Effect: sig.Effect,
		Impact: sig.Impact, WarmUp: sig.HardFailure, ErrorClasses: sig.ErrorClasses, Latency: sig.Latency}
	if sig.Family == anomaly.FamilyAvailability || sig.Family == anomaly.FamilyDivergence {
		c.Details.ByIPVersion = p.ByIPVersion
	}
	return c
}

// evaluate runs the series rules, reads the node perspectives of everything
// that fired and decides which anomalies should exist.
func (e *Engine) evaluate(ctx context.Context, ps *passState, samples []SeriesSample) error {
	cfg := ps.cfg
	evals := make(map[SeriesKey]*Evaluation, len(samples))
	pooled := map[SeriesKey]*WindowStats{}
	for _, s := range samples {
		if s.Key.Kind != KindTarget {
			continue
		}
		if t, ok := ps.world.Targets[s.Key.TargetID]; ok {
			if t.ProviderSlug != "" {
				pooledAdd(pooled, SeriesKey{Kind: KindProvider, Group: t.ProviderSlug}, s.Window)
			}
			if t.Category != "" {
				pooledAdd(pooled, SeriesKey{Kind: KindCategory, Group: t.Category}, s.Window)
			}
		}
	}
	for k, w := range pooled {
		samples = append(samples, SeriesSample{Key: k, Window: *w})
	}
	for _, s := range samples {
		ev := EvaluateSeries(s.Key, s.Window, ps.view(s.Key), cfg)
		evals[s.Key] = &ev
	}
	// A series that is known but has no row at all is insufficient data, not healthy.
	for _, k := range ps.base.Keys(KindTarget, KindCountry, KindASN) {
		if evals[k] == nil {
			ev := EvaluateSeries(k, EmptyWindow(), ps.view(k), cfg)
			evals[k] = &ev
		}
	}
	ps.res.SeriesEvaluated = len(evals)

	var fired []firing
	for key, ev := range evals {
		switch key.Kind {
		case KindTarget:
			ps.states[key.Fingerprint(anomaly.FamilyAvailability)] = ev.Availability.State
			ps.states[key.Fingerprint(anomaly.FamilyLatency)] = ev.Latency.State
			ps.states[key.Fingerprint(anomaly.FamilyLoss)] = ev.Loss.State
			ps.states[key.Fingerprint(anomaly.FamilyCoverage)] = ev.Coverage.State
			if ev.Availability.State == StateFiring {
				fired = append(fired, firing{ev, &ev.Availability, ModeFailures})
			}
			if ev.Latency.State == StateFiring {
				fired = append(fired, firing{ev, &ev.Latency, ModeLatency})
			}
			if ev.Loss.State == StateFiring {
				fired = append(fired, firing{ev, &ev.Loss, ModeLoss})
			}
		case KindTargetIPV:
			other := key
			other.IPVersion = 10 - key.IPVersion
			good := evals[other]
			if good == nil {
				ps.states[key.Fingerprint(anomaly.FamilyDivergence)] = StateInsufficient
				continue
			}
			sig := EvaluateDivergence(*ev, *good, cfg)
			ps.states[key.Fingerprint(anomaly.FamilyDivergence)] = sig.State
			if sig.State == StateFiring {
				fired = append(fired, firing{ev, &sig, ModeFailures})
			}
		case KindTargetCountry, KindTargetASN, KindProvider, KindCategory:
			ps.states[key.Fingerprint(anomaly.FamilyAvailability)] = ev.Availability.State
			if ev.Availability.State == StateFiring && key.Kind.crossKind() {
				fired = append(fired, firing{ev, &ev.Availability, ModeFailures})
			}
		case KindCountry, KindASN:
			ps.states[key.Fingerprint(anomaly.FamilyAvailability)] = ev.Availability.State
			ps.states[key.Fingerprint(anomaly.FamilyCoverage)] = ev.Coverage.State
			if ev.Availability.State == StateFiring {
				fired = append(fired, firing{ev, &ev.Availability, ModeFailures})
			}
		}
	}
	sort.Slice(fired, func(i, j int) bool {
		a, b := fired[i], fired[j]
		if ra, rb := kindRank(a.sig.Key.Kind), kindRank(b.sig.Key.Kind); ra != rb {
			return ra < rb
		}
		if a.ev.Window.Total != b.ev.Window.Total {
			return a.ev.Window.Total > b.ev.Window.Total
		}
		return a.sig.Key.String()+a.sig.Family < b.sig.Key.String()+b.sig.Family
	})
	if cfg.MaxCandidates > 0 && len(fired) > cfg.MaxCandidates {
		for _, f := range fired[cfg.MaxCandidates:] {
			ps.states[f.sig.Key.Fingerprint(f.sig.Family)] = StateInsufficient
		}
		ps.res.Suppressed["max_candidates"] += len(fired) - cfg.MaxCandidates
		e.log.Warn("more firing series than max_candidates, the rest is not evaluated this pass",
			"firing", len(fired), "max_candidates", cfg.MaxCandidates)
		fired = fired[:cfg.MaxCandidates]
	}
	ps.res.Candidates = len(fired)

	filter := perspectiveFilter{Targets: map[uuid.UUID]bool{}, ASNs: map[uint32]bool{}, Countries: map[string]bool{}}
	latencyTargets := map[uuid.UUID]bool{}
	onsetTargets := map[uuid.UUID]bool{}
	for _, f := range fired {
		k := f.sig.Key
		switch k.Kind {
		case KindASN:
			filter.ASNs[k.ASN] = true
		case KindCountry:
			filter.Countries[k.Country] = true
		default:
			filter.Targets[k.TargetID] = true
		}
		if f.mode == ModeLatency {
			latencyTargets[k.TargetID] = true
			if ps.open[k.Fingerprint(anomaly.FamilyLatency)] == nil {
				onsetTargets[k.TargetID] = true
			}
		}
	}
	rows, err := e.queryPerspectives(ctx, ps.start, ps.end, filter)
	if err != nil {
		return err
	}
	refs, err := e.queryLatencyRefs(ctx, ps.start.Add(-time.Duration(cfg.LatencyRefHours)*time.Hour), ps.start, latencyTargets)
	if err != nil {
		return err
	}
	onsetMinutes, err := e.queryLatencyMinutes(ctx, ps.end.Add(-time.Duration(cfg.LatencyOnsetMin)*time.Minute), ps.end, onsetTargets)
	if err != nil {
		return err
	}
	byTarget := map[uuid.UUID][]PerspectiveRow{}
	for _, r := range rows {
		byTarget[r.TargetID] = append(byTarget[r.TargetID], r)
	}

	failingTargets := map[uuid.UUID]bool{}       // target-level availability anomaly: the target fails everywhere
	failingSeries := map[targetType]*Candidate{} // the same per target and type
	nodeRedirects := map[uuid.UUID]*Candidate{}  // single-node patterns, one candidate per node
	redirectNode := func(f firing, a Assessment) {
		id := a.SingleNode
		c := nodeRedirects[id]
		if c == nil {
			ind := anomaly.Independence{NodesObserving: 1, NodesAffected: 1, ASNsObserving: 1, ASNsAffected: 1,
				CountriesObserving: 1, CountriesAffected: 1, AffectedShare: 1, Pattern: anomaly.PatternSingleNode,
				AffectedASNs: a.AffectedASNs, AffectedCountries: a.AffectedCountries}
			c = &Candidate{Kind: anomaly.KindNodeFailure, Metric: "success_rate", ScopeType: anomaly.ScopeNode, ScopeID: id.String(),
				Severity: anomaly.SeverityInformational, Observed: math.NaN(), Baseline: math.NaN(), Deviation: math.NaN(),
				Details: anomaly.Details{Family: anomaly.FamilyNode, Rule: "single_node_pattern", Impact: anomaly.ImpactUnknown,
					Independence: &ind, Thresholds: map[string]float64{"node_affected_fail_rate": cfg.NodeAffectedFailRate}}}
			nodeRedirects[id] = c
		}
		ind := c.Details.Independence
		if k := f.sig.Key; k.TargetID != uuid.Nil && !contains(ind.AffectedTargets, k.TargetID.String()) {
			ind.AffectedTargets = append(ind.AffectedTargets, k.TargetID.String())
			sort.Strings(ind.AffectedTargets)
			ind.TargetsAffected = len(ind.AffectedTargets)
		}
		c.Details.Explanation = fmt.Sprintf("Only this node (or nodes behind the same /24) saw the problem for %d series. One node cannot blame a target, so the signal is recorded for the node.", len(ind.AffectedTargets))
	}
	redirectASN := func(f firing, a Assessment) {
		k := f.sig.Key
		dim := anomaly.Dimension{Type: k.Type, TargetID: k.TargetID.String()}
		if k.Kind == KindTargetIPV {
			dim.IPVersion = int(k.IPVersion)
		}
		asn := a.SingleASN
		if asn == 0 && len(a.AffectedASNs) > 0 {
			asn = a.AffectedASNs[0]
		}
		// The anomaly of the network carries the numbers of the network, not
		// those of the whole target series.
		p := BuildPerspective(byTarget[k.TargetID], func(r *PerspectiveRow) bool {
			return r.Type == k.Type && r.ASN == asn && (k.Kind != KindTargetIPV || r.IPVersion == k.IPVersion)
		})
		ar := AssessIndependence(p, ps.world, ModeFailures, math.NaN(), nil, cfg, ps.now)
		var total, ok uint64
		for _, n := range p.Nodes {
			total += n.Total
			ok += min(n.OK, n.Total)
		}
		sig := *f.sig
		sig.Rule = "single_network_pattern"
		sig.Obs = anomaly.Observed{WindowSec: sig.Obs.WindowSec, Total: total, Failed: total - ok}
		if total > 0 {
			sr := rate(ok, total)
			lo, hi := stats.Wilson(ok, total, cfg.WilsonZ)
			sig.Observed = sr
			sig.Obs.SuccessRate, sig.Obs.SuccessLow, sig.Obs.SuccessHigh = ptr(sr), ptr(lo), ptr(hi)
		}
		sig.Explanation = fmt.Sprintf("Only nodes in AS%d saw the failures: %d of %d measurements failed there in the last %d s, the other networks stayed within bounds. One network cannot blame a target, so the signal is recorded for the network.",
			asn, total-ok, total, sig.Obs.WindowSec)
		c := seriesCandidate(&sig, anomaly.ScopeASN, fmt.Sprint(asn), dim, anomaly.SeverityInformational, ar, p)
		c.redirected = true
		ps.add(c)
	}

	// Target level first: it decides which targets fail everywhere.
	for _, f := range fired {
		k := f.sig.Key
		if k.Kind != KindTarget && k.Kind != KindTargetIPV {
			continue
		}
		fp := k.Fingerprint(f.sig.Family)
		p := BuildPerspective(byTarget[k.TargetID], func(r *PerspectiveRow) bool {
			return r.Type == k.Type && (k.Kind == KindTarget || r.IPVersion == k.IPVersion)
		})
		if f.mode == ModeLatency {
			for i := range p.Nodes {
				p.Nodes[i].RefLatency = RefLatency(refs[latencyRefKey{k.TargetID, k.Type, p.Nodes[i].NodeID}])
			}
		}
		a := AssessIndependence(p, ps.world, f.mode, f.ev.Baseline.Loss.Location, nil, cfg, ps.now)
		if f.mode == ModeFailures {
			a = BeyondDominant(a, p, ps.world, signalBound(f.sig), nil, cfg, ps.now)
		}
		d := DecideTarget(*f.sig, a, cfg)
		switch {
		case d.Emit:
			st, id, dim := k.Scope()
			c := seriesCandidate(f.sig, st, id, dim, d.Severity, a, p)
			if f.mode == ModeLatency {
				c.onsetHint = LatencyOnset(onsetMinutes[SeriesKey{Kind: KindTarget, TargetID: k.TargetID, Type: k.Type}], cfg)
			}
			ps.add(c)
			if f.sig.Family == anomaly.FamilyAvailability && k.Kind == KindTarget {
				failingTargets[k.TargetID] = true
				failingSeries[targetType{k.TargetID, k.Type}] = c
			}
		case d.Redirect == anomaly.ScopeNode:
			redirectNode(f, a)
			ps.suppress("single_node", fp)
		case d.Redirect == anomaly.ScopeASN:
			if f.mode == ModeFailures {
				redirectASN(f, a)
			}
			ps.suppress("single_asn", fp)
		default:
			ps.suppress(d.Suppressed, fp)
		}
	}

	// Observer side: one country or ASN, for one target or pooled.
	for _, f := range fired {
		k := f.sig.Key
		if k.Kind == KindTarget || k.Kind == KindTargetIPV {
			continue
		}
		fp := k.Fingerprint(f.sig.Family)
		var p Perspective
		switch k.Kind {
		case KindTargetASN, KindTargetCountry:
			if failingSeries[targetType{k.TargetID, k.Type}] != nil {
				ps.suppress("target_fails_everywhere", fp)
				continue
			}
			p = BuildPerspective(byTarget[k.TargetID], func(r *PerspectiveRow) bool {
				return r.Type == k.Type && ((k.Kind == KindTargetASN && r.ASN == k.ASN) || (k.Kind == KindTargetCountry && r.Country == k.Country))
			})
		case KindASN:
			p = BuildPerspective(rows, func(r *PerspectiveRow) bool { return r.ASN == k.ASN })
		case KindCountry:
			p = BuildPerspective(rows, func(r *PerspectiveRow) bool { return r.Country == k.Country })
		}
		a := AssessIndependence(p, ps.world, ModeFailures, math.NaN(), failingTargets, cfg, ps.now)
		if k.Kind == KindCountry || k.Kind == KindTargetCountry {
			a = BeyondDominant(a, p, ps.world, signalBound(f.sig), failingTargets, cfg, ps.now)
		}
		d := DecideObserver(*f.sig, a, cfg)
		switch {
		case d.Emit:
			st, id, dim := k.Scope()
			ps.add(seriesCandidate(f.sig, st, id, dim, d.Severity, a, p))
		case d.Redirect == anomaly.ScopeNode:
			redirectNode(f, a)
			ps.suppress("single_node", fp)
		case d.Redirect == anomaly.ScopeASN:
			redirectASN(f, a)
			ps.suppress("single_asn", fp)
		default:
			ps.suppress(d.Suppressed, fp)
		}
	}

	// Provider and category: several of their targets fail everywhere.
	for key, ev := range evals {
		if (key.Kind != KindProvider && key.Kind != KindCategory) || ev.Availability.State != StateFiring {
			continue
		}
		fp := key.Fingerprint(anomaly.FamilyAvailability)
		var members, monitored int
		var lead *Candidate
		var targets []string
		for tt, c := range failingSeries {
			t := ps.world.Targets[tt.Target]
			if (key.Kind == KindProvider && t.ProviderSlug != key.Group) || (key.Kind == KindCategory && t.Category != key.Group) {
				continue
			}
			if !contains(targets, tt.Target.String()) {
				targets = append(targets, tt.Target.String())
			}
			if lead == nil || c.Details.Independence.NodesAffected > lead.Details.Independence.NodesAffected ||
				(c.Details.Independence.NodesAffected == lead.Details.Independence.NodesAffected && c.Fingerprint < lead.Fingerprint) {
				lead = c
			}
		}
		for _, t := range ps.world.Targets {
			if t.Monitored && ((key.Kind == KindProvider && t.ProviderSlug == key.Group) || (key.Kind == KindCategory && t.Category == key.Group)) {
				monitored++
			}
		}
		members = len(targets)
		need := cfg.ProviderMinTargets
		if key.Kind == KindCategory {
			need = cfg.CategoryMinTargets
		}
		if members < need || lead == nil {
			ps.suppress("few_targets", fp)
			continue
		}
		sort.Strings(targets)
		a := Assessment{Independence: *lead.Details.Independence}
		a.TargetsAffected, a.AffectedTargets, a.TargetsObserved = members, targets, monitored
		severity := anomaly.SeverityInformational
		if key.Kind == KindProvider {
			for tt, c := range failingSeries {
				if ps.world.Targets[tt.Target].ProviderSlug == key.Group && anomaly.SeverityRank(c.Severity) > anomaly.SeverityRank(severity) {
					severity = c.Severity
				}
			}
		}
		sig := ev.Availability
		sig.Explanation += fmt.Sprintf(" %d of %d monitored targets of this group have their own availability anomaly.", members, monitored)
		st, id, dim := key.Scope()
		ps.add(seriesCandidate(&sig, st, id, dim, severity, a, Perspective{}))
	}

	// Nodes that fail broadly, and single-node patterns found above.
	totals, err := e.queryNodeTotals(ctx, ps.start, ps.end)
	if err != nil {
		return err
	}
	failing, evaluated := EvaluateNodes(totals, cfg)
	for id := range evaluated {
		ps.states[anomaly.Fingerprint(anomaly.FamilyNode, anomaly.ScopeNode, id.String(), anomaly.Dimension{})] = StateOK
	}
	for _, c := range nodeRedirects {
		ps.add(c)
	}
	for _, nf := range failing {
		n := nf.Node
		info, known := ps.world.Nodes[n.NodeID]
		severity := anomaly.SeverityMinor
		if !known || info.Trust != "trusted" {
			severity = anomaly.SeverityInformational
		}
		failed := n.Total - min(n.OK, n.Total)
		ind := anomaly.Independence{NodesObserving: 1, NodesAffected: 1, ASNsObserving: 1, ASNsAffected: 1, CountriesObserving: 1,
			CountriesAffected: 1, AffectedShare: 1, Pattern: anomaly.PatternSingleNode, AffectedASNs: []uint32{n.ASN},
			AffectedCountries: []string{n.Country}, TargetsObserved: int(n.Targets), TargetsAffected: int(n.TargetsFailing)}
		sr := 1 - nf.FailRate
		ps.add(&Candidate{Kind: anomaly.KindNodeFailure, Metric: "success_rate", ScopeType: anomaly.ScopeNode, ScopeID: n.NodeID.String(),
			Severity: severity, Observed: sr, Baseline: 1 - nf.RestRate, Deviation: -nf.Z,
			Details: anomaly.Details{Family: anomaly.FamilyNode, Rule: "node_fails_more_than_rest", Impact: anomaly.ImpactUnknown,
				Effect:       clamp01(nf.FailRate - nf.RestRate),
				Independence: &ind,
				Observed:     &anomaly.Observed{WindowSec: int(cfg.Window.Seconds()), Total: n.Total, Failed: failed, SuccessRate: &sr},
				Thresholds: map[string]float64{"node_fail_rate": cfg.NodeFailRate, "node_fail_z": cfg.NodeFailZ,
					"node_min_samples": float64(cfg.NodeMinSamples), "node_min_targets": float64(cfg.NodeMinTargets)},
				Explanation: fmt.Sprintf("The node failed %s of %d measurements to %d targets in the last %d s while all other nodes together failed %s (two-proportion z %.1f). That points at the node or its network, not at the targets.",
					pct(nf.FailRate), n.Total, n.Targets, int(cfg.Window.Seconds()), pct(nf.RestRate), nf.Z)}})
	}

	// Coverage: known series whose volume collapsed.
	for key, ev := range evals {
		if ev.Coverage.State != StateFiring || (key.Kind != KindTarget && key.Kind != KindCountry && key.Kind != KindASN) {
			continue
		}
		st, id, dim := key.Scope()
		sig := ev.Coverage
		ps.add(seriesCandidate(&sig, st, id, dim, anomaly.SeverityInformational, Assessment{}, Perspective{}))
	}
	return nil
}

// corroborate adds the anomalies that do not come from the rollups: nodes
// dropping out together, traceroute path changes, notable routing events and
// status page events.
func (e *Engine) corroborate(ctx context.Context, ps *passState) error {
	cfg := ps.cfg
	nan := math.NaN()
	for _, g := range EvaluateDropout(ps.world.Nodes, ps.now, cfg) {
		share := float64(g.Offline) / float64(g.Total)
		since := g.Since
		ps.add(&Candidate{Kind: anomaly.KindNodeDropout, Metric: "nodes_offline", ScopeType: g.ScopeType, ScopeID: g.ScopeID,
			Severity: anomaly.SeverityMinor, Observed: float64(g.Offline), Baseline: float64(g.Total), Deviation: nan,
			Details: anomaly.Details{Family: anomaly.FamilyDropout, Rule: "nodes_offline_together", Impact: anomaly.ImpactUnknown, Effect: clamp01(share),
				Dropout:      &anomaly.Dropout{NodesOffline: g.Offline, NodesTotal: g.Total, WindowSec: int(cfg.DropoutWindow.Seconds())},
				Independence: &anomaly.Independence{NodesObserving: g.Total, NodesAffected: g.Offline, AffectedShare: share, Pattern: anomaly.PatternNone},
				OnsetAt:      &since,
				Thresholds:   map[string]float64{"dropout_min_nodes": float64(cfg.DropoutMinNodes), "dropout_min_share": cfg.DropoutMinShare},
				Explanation: fmt.Sprintf("%d of %d nodes went offline within %d s. Required: at least %d nodes and %.0f %% of the nodes there. Offline nodes are missing data, not a measured outage.",
					g.Offline, g.Total, int(cfg.DropoutWindow.Seconds()), cfg.DropoutMinNodes, cfg.DropoutMinShare*100)}})
	}

	if e.lastPath.IsZero() || ps.now.Sub(e.lastPath) >= cfg.PathChangeInterval || ps.now.Before(e.lastPath) {
		from := ps.end.Add(-cfg.PathChangeWindow)
		pairs, err := e.queryPathPairs(ctx, from.AddDate(0, 0, -cfg.PathChangeBaselineDays), from, ps.end)
		if err != nil {
			return err
		}
		e.pathBursts = EvaluatePathChanges(pairs, cfg)
		e.lastPath = ps.now
	}
	for _, b := range e.pathBursts {
		ps.add(&Candidate{Kind: anomaly.KindPathChange, Metric: "pairs_changed", ScopeType: b.ScopeType, ScopeID: b.ScopeID,
			Severity: anomaly.SeverityInformational, Observed: float64(b.Changed), Baseline: float64(b.Observed), Deviation: nan,
			Details: anomaly.Details{Family: anomaly.FamilyPath, Rule: "path_change_burst", Impact: anomaly.ImpactUnknown,
				Effect: clamp01(float64(b.Changed) / float64(b.Observed)),
				Path:   &anomaly.Path{PairsObserved: b.Observed, PairsChanged: b.Changed, WindowSec: int(cfg.PathChangeWindow.Seconds()), BaselineDays: cfg.PathChangeBaselineDays},
				Independence: &anomaly.Independence{NodesAffected: b.Nodes, ASNsAffected: len(b.ASNs), CountriesAffected: len(b.Countries),
					AffectedASNs: b.ASNs, AffectedCountries: b.Countries, Pattern: anomaly.PatternDistributed},
				Thresholds: map[string]float64{"path_change_min_pairs": float64(cfg.PathChangeMinPairs), "path_change_min_share": cfg.PathChangeMinShare},
				Explanation: fmt.Sprintf("%d of %d node-target paths changed to an AS path that was not seen in the previous %d days. Required: at least %d pairs and %.0f %% of the observed pairs. Switching between known paths does not count.",
					b.Changed, b.Observed, cfg.PathChangeBaselineDays, cfg.PathChangeMinPairs, cfg.PathChangeMinShare*100)}})
	}

	var monitored *Monitored
	loadMonitored := func() (Monitored, error) {
		if monitored == nil {
			m, err := e.loadMonitored(ctx, ps.world)
			if err != nil {
				return m, err
			}
			monitored = &m
		}
		return *monitored, nil
	}

	events, err := e.queryRoutingEvents(ctx, ps.now.Add(-cfg.RoutingLookback), ps.now)
	if err != nil {
		return err
	}
	if len(events) > 0 {
		monitored, err := loadMonitored()
		if err != nil {
			return err
		}
		for _, m := range MatchRoutingEvents(events, monitored) {
			at := m.Latest.At
			ps.add(&Candidate{Kind: m.Kind, Metric: "routing_event", ScopeType: anomaly.ScopePrefix, ScopeID: m.Prefix,
				Dimension: anomaly.Dimension{Ref: m.Latest.Kind}, Severity: anomaly.SeverityInformational, Immediate: true,
				Observed: float64(m.Events), Baseline: nan, Deviation: nan,
				Details: anomaly.Details{Family: anomaly.FamilyRouting, Rule: "notable_routing_event_on_monitored_network", Impact: anomaly.ImpactUnknown,
					OnsetAt: &at,
					Routing: &anomaly.Routing{RoutingKind: m.Latest.Kind, Prefix: m.Prefix, OriginASN: m.Latest.OriginASN,
						PreviousOriginASN: m.Latest.PreviousOriginASN, RPKI: m.Latest.RPKI, PeersSeen: m.Latest.PeersSeen,
						Summary: m.Latest.Summary, SummaryText: m.Latest.SummaryText, RelatedTargets: m.Targets, RelatedASNs: m.ASNs, Events: m.Events},
					Explanation: fmt.Sprintf("The routing observatory recorded %d notable event(s) of kind %s for %s in the last %d s. The prefix or its origin belongs to a monitored target or node network.",
						m.Events, m.Latest.Kind, m.Prefix, int(cfg.RoutingLookback.Seconds()))}})
		}
	}

	external, err := e.loadExternalEvents(ctx, ps.now, cfg)
	if err != nil {
		return err
	}
	for i := range external {
		x := external[i]
		ps.add(&Candidate{Kind: anomaly.KindExternalStatus, Metric: "status_page", ScopeType: anomaly.ScopeProvider, ScopeID: x.ProviderSlug,
			Dimension: anomaly.Dimension{Ref: x.ExternalID}, Severity: anomaly.SeverityInformational, Immediate: true,
			Observed: nan, Baseline: nan, Deviation: nan,
			Details: anomaly.Details{Family: anomaly.FamilyExternal, Rule: "unresolved_status_page_event", Impact: anomaly.ImpactUnknown,
				External: &x, OnsetAt: x.StartedAt, ScopeLabel: x.ProviderName,
				Explanation: fmt.Sprintf("%s lists an unresolved event on its status page: %q (status %s).", x.ProviderName, x.Title, x.Status)}})
	}

	signals, err := e.loadExternalSignals(ctx, ps.now, cfg)
	if err != nil {
		return err
	}
	if len(signals) > 0 {
		monitored, err := loadMonitored()
		if err != nil {
			return err
		}
		for _, m := range MatchExternalSignals(signals, monitored, nodeCountries(ps.world)) {
			ps.add(signalCandidate(m, ps.world.Label(m.ScopeType, m.ScopeID)))
		}
	}
	return nil
}
