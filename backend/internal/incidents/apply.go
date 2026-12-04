package incidents

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

const (
	maxEvidenceEventsPerPass = 10
	maxDiagnosticsAttempts   = 3
)

func eventOf(t Transition) eventRow {
	return eventRow{Kind: t.Kind, From: t.From, To: t.To, Message: t.Message, Public: t.Public}
}

func impactRank(s string) int {
	switch s {
	case anomaly.ImpactOutage:
		return 2
	case anomaly.ImpactDegraded:
		return 1
	}
	return 0
}

func words(identifier string) string { return strings.ReplaceAll(identifier, "_", " ") }

// splitLinked separates the anomalies linked to an incident into the ones
// that carry it and the ones that only support it.
func splitLinked(linked []anomaly.Anomaly) (primary, corroborating []anomaly.Anomaly) {
	for _, a := range linked {
		if a.IsCorroborating() {
			corroborating = append(corroborating, a)
		} else {
			primary = append(primary, a)
		}
	}
	return primary, corroborating
}

// withLinked adds the anomalies that were linked earlier and are closed by
// now, so that an observation does not disappear when its anomaly closes.
func withLinked(current, linked []anomaly.Anomaly) []anomaly.Anomaly {
	out := append([]anomaly.Anomaly(nil), current...)
	have := map[uuid.UUID]bool{}
	for i := range current {
		have[current[i].ID] = true
	}
	for _, a := range linked {
		if !have[a.ID] {
			have[a.ID] = true
			out = append(out, a)
		}
	}
	sortAnomalies(out)
	return out
}

// endedWithoutData reports whether the anomaly that closed last ended because
// its data ended, not because the data was back within bounds.
func endedWithoutData(linked []anomaly.Anomaly) bool {
	var last *anomaly.Anomaly
	for i := range linked {
		a := &linked[i]
		if a.IsCorroborating() || a.ClosedAt == nil {
			continue
		}
		if last == nil || a.ClosedAt.After(*last.ClosedAt) {
			last = a
		}
	}
	return last != nil && last.Details.CloseReason == anomaly.CloseNoData
}

func unionStrings(a, b []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	if len(out) > maxListedEntities {
		out = out[:maxListedEntities]
	}
	return out
}

func unionASNs(a []int64, b []uint32) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, x := range a {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	for _, x := range b {
		if !seen[int64(x)] {
			seen[int64(x)] = true
			out = append(out, int64(x))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) > maxListedEntities {
		out = out[:maxListedEntities]
	}
	return out
}

func unionUUIDs(a, b []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	for _, list := range [][]uuid.UUID{a, b} {
		for _, id := range list {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sortUUIDs(out)
	return out
}

func equalStrings(a, b []string) bool {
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

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func (e *Engine) newIncident(ctx context.Context, g Group, as Assessment, now time.Time) (*Incident, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	var seq int64
	if err := e.pool.QueryRow(ctx, "SELECT nextval('incident_public_seq')").Scan(&seq); err != nil {
		return nil, fmt.Errorf("incidents: public id: %w", err)
	}
	inc := &Incident{ID: id, PublicID: fmt.Sprintf("NP-%d-%06d", now.Year(), seq), Origin: "automatic", Status: StatusSuspected,
		StartedAt: as.StartedAt, DetectedAt: now, CorrelationKey: g.Key}
	inc.Analysis.normalize()
	return inc, nil
}

func comparisonLabel(g Group, wc WorldContext) string {
	targets := g.Targets
	if g.Side == SideObserver {
		targets = g.RelatedTargets
	}
	if len(targets) > 0 {
		switch wc.Targets[targets[0]].Category {
		case "dns_resolver":
			return "other DNS resolvers"
		case "cdn":
			return "other CDNs"
		case "cloud":
			return "other cloud regions"
		}
	}
	return "comparable targets"
}

// requestDiagnostics asks the scheduler for diagnostic measurements within
// the caps. The outcome is kept in analysis.diagnostics.
func (e *Engine) requestDiagnostics(ctx context.Context, ps *passState, inc *Incident, g Group, as Assessment) {
	cfg := ps.cfg
	if e.diag == nil || !cfg.DiagnosticsEnabled {
		return
	}
	d := &DiagnosticsState{}
	if inc.Analysis.Diagnostics != nil {
		c := *inc.Analysis.Diagnostics
		d = &c
	}
	if d.Requests >= cfg.DiagnosticsMaxRequestsPerIncident || ps.diagHour >= cfg.DiagnosticsMaxRequestsPerHour {
		return
	}
	req := BuildDiagnosticsRequest(inc.ID, inc.PublicID, g, as, ps.wc, ps.busy, cfg, ps.now)
	if len(req.TargetIDs) == 0 {
		return
	}
	d.Attempts++
	inc.Analysis.Diagnostics = d
	if err := e.diag.RequestDiagnostics(ctx, req); err != nil {
		d.LastError = err.Error()
		e.log.Warn("diagnostics not requested", "incident", inc.PublicID, "error", err)
		return
	}
	t := ps.now
	d.LastError = ""
	d.Requests++
	d.LastRequestedAt = &t
	d.RequestTimes = append(append([]time.Time(nil), d.RequestTimes...), t)
	d.TargetIDs, d.ComparisonTargetIDs = req.TargetIDs, req.ComparisonTargetIDs
	d.AffectedASNs, d.AffectedCountries, d.Types = req.AffectedASNs, req.AffectedCountries, req.Types
	label := groupPhrase(g, ps.wc)
	d.Label, d.LabelText, d.ComparisonLabel = label.en, label.loc, comparisonLabel(g, ps.wc)
	ps.diagHour++
}

func diagnosticsRequested(inc *Incident) bool {
	return inc.Analysis.Diagnostics != nil && inc.Analysis.Diagnostics.Requests > 0
}

func retryDiagnostics(inc *Incident) bool {
	d := inc.Analysis.Diagnostics
	return d != nil && d.Requests == 0 && d.Attempts > 0 && d.Attempts < maxDiagnosticsAttempts
}

// applyGroup finds, reopens or creates the incident of a group and writes
// everything that follows from the group.
func (e *Engine) applyGroup(ctx context.Context, ps *passState, g Group) error {
	cfg, now, wc := ps.cfg, ps.now, ps.wc
	as := Assess(g, wc, cfg, now)

	var cands []*Incident
	seen := map[uuid.UUID]bool{}
	for _, k := range append([]string{g.Key}, g.Absorbs...) {
		if inc := ps.openByKey[k]; inc != nil && !seen[inc.ID] {
			seen[inc.ID] = true
			cands = append(cands, inc)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if !cands[i].DetectedAt.Equal(cands[j].DetectedAt) {
			return cands[i].DetectedAt.Before(cands[j].DetectedAt)
		}
		return cands[i].ID.String() < cands[j].ID.String()
	})
	for _, c := range cands {
		ps.handled[c.ID] = true
	}

	var inc *Incident
	var absorbed []*Incident
	created, reopened := false, false
	switch {
	case len(cands) > 0:
		inc, absorbed = cands[0], cands[1:]
	case ps.recentByKey[g.Key] != nil:
		inc, reopened = ps.recentByKey[g.Key], true
		delete(ps.recentByKey, g.Key)
	default:
		var err error
		if inc, err = e.newIncident(ctx, g, as, now); err != nil {
			return err
		}
		created = true
	}
	prev := *inc
	loaded := inc.Status
	oldKey := inc.CorrelationKey
	st := inc.state()
	var events []eventRow
	linked := ps.linked[inc.ID]

	if reopened {
		var tr Transition
		st, tr = Reopen(st, now)
		events = append(events, eventOf(tr))
	} else if !created && as.StartedAt.Before(st.StartedAt) {
		st.StartedAt = as.StartedAt
	}
	for _, m := range absorbed {
		linked = append(linked, ps.linked[m.ID]...)
		if m.StartedAt.Before(st.StartedAt) {
			st.StartedAt = m.StartedAt
		}
		if m.ConfirmedAt != nil && st.ConfirmedAt == nil {
			st.ConfirmedAt = m.ConfirmedAt
			if st.Status == StatusSuspected || st.Status == StatusInvestigating {
				events = append(events, eventRow{Kind: EventStatusChange, From: st.Status, To: StatusConfirmed, Public: true,
					Message: fmt.Sprintf("Confirmed: incident %s, which was merged into this one, had been confirmed.", m.PublicID)})
				st.Status = StatusConfirmed
			}
		}
		if m.Visibility == "public" {
			prev.Visibility = "public"
		}
		inc.AffectedTargets = unionUUIDs(inc.AffectedTargets, m.AffectedTargets)
	}

	atPeak := created || as.NodesAffected >= prev.NodesAffected
	keyChanged := !created && oldKey != g.Key
	if created || keyChanged || (prev.ConfirmedAt == nil && atPeak) {
		if !created && inc.Category != g.Category {
			events = append(events, eventRow{Kind: EventNote, From: inc.Category, To: g.Category, Public: true,
				Message: fmt.Sprintf("Category changed from %s to %s.", words(inc.Category), words(g.Category))})
		}
		inc.Category, inc.Analysis.CategoryRule = g.Category, g.CategoryRule
	}

	// tg is the group the texts are generated from: the category the incident
	// keeps, and every anomaly that was ever linked.
	tg := g
	tg.Category, tg.CategoryRule = inc.Category, inc.Analysis.CategoryRule
	linkedPrimary, linkedCorroborating := splitLinked(linked)
	tg.Primary = withLinked(g.Primary, linkedPrimary)
	tg.Corroborating = withLinked(g.Corroborating, linkedCorroborating)
	if g.Side == SideTarget && g.Rule != RuleTarget {
		tg.Targets = unionUUIDs(inc.AffectedTargets, g.Targets)
	}

	if g.Side != SidePlatform && (created || reopened || retryDiagnostics(inc)) {
		rg := g
		rg.Category = inc.Category
		e.requestDiagnostics(ctx, ps, inc, rg, as)
	}
	findings := e.newFindings(ctx, ps, inc)

	st, trs := NextState(st, Inputs{Now: now, Active: true, IndependenceMet: as.IndependenceMet, IndependenceText: as.IndependenceText,
		DiagnosticsRequested: diagnosticsRequested(inc), Platform: g.Side == SidePlatform}, cfg)
	for _, t := range trs {
		events = append(events, eventOf(t))
	}
	inc.apply(st)

	// Confidence, severity, impact and coverage are the highest values of the
	// episode. They do not shrink while the signal fades out.
	eff := as
	if !created {
		if prev.Confidence > as.Confidence && prev.Analysis.ConfidenceTerms != nil {
			eff.Confidence, eff.ConfidenceTerms = prev.Confidence, *prev.Analysis.ConfidenceTerms
		}
		if anomaly.SeverityRank(prev.Severity) > anomaly.SeverityRank(as.Severity) && prev.Analysis.SeverityTerms != nil {
			eff.Severity, eff.SeverityTerms = prev.Severity, *prev.Analysis.SeverityTerms
		}
		if impactRank(prev.Impact) > impactRank(as.Impact) {
			eff.Impact = prev.Impact
		}
		if eff.Severity != prev.Severity {
			events = append(events, eventRow{Kind: EventSeverityChange, From: prev.Severity, To: eff.Severity, Public: true,
				Message: fmt.Sprintf("Severity raised from %s to %s.", prev.Severity, eff.Severity)})
		}
	}
	inc.Severity, inc.Impact, inc.Confidence = eff.Severity, eff.Impact, eff.Confidence
	ct, sv := eff.ConfidenceTerms, eff.SeverityTerms
	inc.Analysis.ConfidenceTerms, inc.Analysis.SeverityTerms = &ct, &sv
	if atPeak {
		inc.NodesAffected, inc.NodesObserving, inc.ASNsAffected = as.NodesAffected, as.NodesObserving, as.ASNsAffected
	}
	inc.AffectedCountries = unionStrings(inc.AffectedCountries, as.AffectedCountries)
	inc.AffectedASNs = unionASNs(inc.AffectedASNs, as.AffectedASNs)
	inc.AffectedProviders = unionStrings(inc.AffectedProviders, as.AffectedProviders)
	inc.AffectedTargets = unionUUIDs(inc.AffectedTargets, as.AffectedTargets)
	inc.CorrelationKey = g.Key
	inc.Analysis.Rule = g.Rule
	inc.Visibility = Visibility(inc.Category, inc.Severity, inc.ConfirmedAt != nil, inc.Confidence, prev.Visibility, cfg)

	obs, obsText := observations(tg, wc)
	inc.Title, inc.Analysis.TitleText = title(tg, eff, wc)
	inc.Analysis.Observations, inc.Analysis.ObservationsText = obs, obsText
	var hyps []Hypothesis
	if atPeak {
		hyps = Hypotheses(tg, eff, wc, cfg)
		texts := make([]string, 0, len(hyps))
		locs := make([]*ltext, 0, len(hyps))
		for _, h := range hyps {
			texts = append(texts, h.Text)
			locs = append(locs, h.Loc)
		}
		if d := inc.Analysis.Diagnostics; d != nil {
			for _, f := range d.Findings {
				texts = append(texts, f.Hypothesis)
				locs = append(locs, f.HypothesisText)
			}
		}
		inc.Analysis.Hypotheses, inc.Analysis.HypothesesText = texts, locs
	}
	if atPeak || len(events) > 0 {
		inc.Analysis.Explanation = Explanation(tg, eff, st, wc, cfg)
	}
	if inc.Analysis.ConfirmedCauseSource != "operator" {
		if c := StatusPageCause(tg); c != nil {
			inc.Analysis.ConfirmedCause, inc.Analysis.ConfirmedCauseSource = c, "status_page"
		}
	}
	foldFindings(inc, findings)
	inc.setSummary(obs, obsText, st)
	inc.UpdatedAt = now

	if created {
		msg := "Incident detected."
		if len(obs) > 0 {
			msg += " " + obs[0]
		}
		events = append([]eventRow{{Kind: EventDetected, To: StatusSuspected, Message: msg, Public: true}}, events...)
	}

	err := e.inTx(ctx, func(tx pgx.Tx) error {
		for _, m := range absorbed {
			if err := e.mergeInto(ctx, tx, m, inc, now); err != nil {
				return err
			}
			events = append(events, eventRow{Kind: EventMerged, From: m.PublicID, To: inc.PublicID, Public: true,
				Message: fmt.Sprintf("Incident %s describes the same problem and was merged into this incident.", m.PublicID)})
		}
		if created {
			if err := insertIncident(ctx, tx, inc); err != nil {
				return err
			}
		} else if err := updateIncident(ctx, tx, inc, loaded); err != nil {
			return err
		}
		added, err := e.syncEvidence(ctx, tx, inc, tg, hyps, atPeak, findings, !created, wc, now)
		if err != nil {
			return err
		}
		for _, ev := range append(events, added...) {
			if err := insertEvent(ctx, tx, inc.ID, now, ev); err != nil {
				return err
			}
		}
		if err := replaceEntities(ctx, tx, inc.ID, entitiesFor(g, tg, as, wc)); err != nil {
			return err
		}
		return linkAnomalies(ctx, tx, inc.ID, g)
	})
	if errors.Is(err, errConcurrentChange) {
		// An operator changed the incident during the pass. The next pass
		// works with the new state.
		*inc = prev
		e.log.Info("incident changed during the pass, skipped", "incident", inc.PublicID)
		return nil
	}
	if err != nil {
		*inc = prev
		return err
	}

	delete(ps.openByKey, oldKey)
	for _, m := range absorbed {
		delete(ps.openByKey, m.CorrelationKey)
		ps.res.Merged++
		ps.pubs = append(ps.pubs, publication{SubjectResolved, m.summary()})
		ps.snaps = append(ps.snaps, snapshot{inc: m, statusChanged: true})
	}
	ps.openByKey[g.Key] = inc
	statusChanged := created || inc.Status != loaded
	ps.snaps = append(ps.snaps, snapshot{inc: inc, statusChanged: statusChanged})
	switch {
	case created:
		ps.res.Created++
		ps.pubs = append(ps.pubs, publication{SubjectCreated, inc.summary()})
	default:
		ps.res.Updated++
		if reopened {
			ps.res.Reopened++
		}
		if statusChanged || len(absorbed) > 0 || inc.Severity != prev.Severity || inc.Category != prev.Category ||
			inc.Visibility != prev.Visibility || inc.Title != prev.Title || inc.Impact != prev.Impact {
			ps.pubs = append(ps.pubs, publication{SubjectUpdated, inc.summary()})
		}
	}
	return nil
}

// applyIdle runs the lifecycle of an open incident whose group has no open
// primary anomaly in this pass.
func (e *Engine) applyIdle(ctx context.Context, ps *passState, inc *Incident) error {
	cfg, now, wc := ps.cfg, ps.now, ps.wc
	prev := *inc
	loaded := inc.Status
	linked := ps.linked[inc.ID]
	st, trs := NextState(inc.state(), Inputs{Now: now, Active: false, DiagnosticsRequested: diagnosticsRequested(inc),
		Platform: inc.CorrelationKey == KeyPlatform, EndedWithoutData: endedWithoutData(linked)}, cfg)
	findings := e.newFindings(ctx, ps, inc)

	// The anomalies got their final numbers when they closed.
	tg := Group{Key: inc.CorrelationKey, Rule: inc.Analysis.Rule, Category: inc.Category, CategoryRule: inc.Analysis.CategoryRule}
	tg.Primary, tg.Corroborating = splitLinked(linked)
	obs, obsText := inc.Analysis.Observations, inc.Analysis.ObservationsText
	if len(tg.Primary) > 0 {
		obs, obsText = observations(tg, wc)
	}
	stateChanged := st.Status != inc.Status || !sameTime(st.RecoveringSince, inc.RecoveringSince)
	if len(trs) == 0 && len(findings) == 0 && !stateChanged && equalStrings(obs, inc.Analysis.Observations) {
		ps.snaps = append(ps.snaps, snapshot{inc: inc})
		return nil
	}

	inc.apply(st)
	inc.Analysis.Observations, inc.Analysis.ObservationsText = obs, obsText
	foldFindings(inc, findings)
	inc.setSummary(obs, obsText, st)
	inc.UpdatedAt = now
	var events []eventRow
	for _, t := range trs {
		events = append(events, eventOf(t))
	}
	err := e.inTx(ctx, func(tx pgx.Tx) error {
		if err := updateIncident(ctx, tx, inc, loaded); err != nil {
			return err
		}
		added, err := e.syncEvidence(ctx, tx, inc, tg, nil, false, findings, false, wc, now)
		if err != nil {
			return err
		}
		for _, ev := range append(events, added...) {
			if err := insertEvent(ctx, tx, inc.ID, now, ev); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errConcurrentChange) {
		*inc = prev
		e.log.Info("incident changed during the pass, skipped", "incident", inc.PublicID)
		return nil
	}
	if err != nil {
		*inc = prev
		return err
	}

	ps.res.Updated++
	ps.snaps = append(ps.snaps, snapshot{inc: inc, statusChanged: inc.Status != loaded})
	switch {
	case inc.Status == loaded:
	case inc.Status == StatusResolved:
		ps.res.Resolved++
		delete(ps.openByKey, inc.CorrelationKey)
		ps.pubs = append(ps.pubs, publication{SubjectResolved, inc.summary()})
	case inc.Status == StatusFalsePositive:
		ps.res.FalsePositives++
		delete(ps.openByKey, inc.CorrelationKey)
		ps.pubs = append(ps.pubs, publication{SubjectResolved, inc.summary()})
	default:
		ps.pubs = append(ps.pubs, publication{SubjectUpdated, inc.summary()})
	}
	return nil
}

func (e *Engine) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("incidents: begin: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("incidents: commit: %w", err)
	}
	return nil
}

// mergeInto closes m in favour of the surviving incident and moves its
// anomalies and evidence.
func (e *Engine) mergeInto(ctx context.Context, tx pgx.Tx, m, into *Incident, now time.Time) error {
	loaded := m.Status
	m.Status = StatusResolved
	m.ResolvedAt = &now
	m.UpdatedAt = now
	m.Visibility = "internal"
	m.Analysis.MergedInto = into.PublicID
	m.Summary = fmt.Sprintf("Merged into %s.", into.PublicID)
	if err := updateIncident(ctx, tx, m, loaded); err != nil {
		return err
	}
	if err := insertEvent(ctx, tx, m.ID, now, eventRow{Kind: EventMerged, From: m.PublicID, To: into.PublicID, Public: false,
		Message: fmt.Sprintf("Merged into %s, which describes the same problem.", into.PublicID)}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE anomalies SET incident_id = $2 WHERE incident_id = $1`, m.ID, into.ID); err != nil {
		return fmt.Errorf("incidents: move anomalies: %w", err)
	}
	// Hypothesis rows are per rule and the survivor has its own.
	if _, err := tx.Exec(ctx, `UPDATE incident_evidence SET incident_id = $2 WHERE incident_id = $1 AND kind <> 'measurement_summary'`,
		m.ID, into.ID); err != nil {
		return fmt.Errorf("incidents: move evidence: %w", err)
	}
	return nil
}

func linkAnomalies(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, g Group) error {
	primary := make([]string, 0, len(g.Primary))
	for i := range g.Primary {
		primary = append(primary, g.Primary[i].ID.String())
	}
	if len(primary) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE anomalies SET incident_id = $1 WHERE id = ANY($2::uuid[]) AND incident_id IS DISTINCT FROM $1`,
			incidentID, primary); err != nil {
			return fmt.Errorf("incidents: link anomalies: %w", err)
		}
	}
	// A corroborating anomaly can support several incidents. It stays linked
	// to the first one.
	corroborating := make([]string, 0, len(g.Corroborating))
	for i := range g.Corroborating {
		corroborating = append(corroborating, g.Corroborating[i].ID.String())
	}
	if len(corroborating) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE anomalies SET incident_id = $1 WHERE id = ANY($2::uuid[]) AND incident_id IS NULL`,
			incidentID, corroborating); err != nil {
			return fmt.Errorf("incidents: link anomalies: %w", err)
		}
	}
	return nil
}

func evidenceKind(a *anomaly.Anomaly) (kind, classification string) {
	switch a.Details.Family {
	case anomaly.FamilyRouting:
		return "bgp_event", "observation"
	case anomaly.FamilyPath:
		return "traceroute_change", "observation"
	case anomaly.FamilyExternal:
		// An official status page speaks for the provider. A signal of an
		// external observatory is an observation of a third party.
		if a.Details.ExternalSignal != nil {
			return "external_status", "observation"
		}
		return "external_status", "confirmed"
	case anomaly.FamilyDropout:
		return "node_dropout", "observation"
	}
	return "anomaly", "observation"
}

// syncEvidence keeps one evidence row per linked anomaly, one per hypothesis
// rule and one per diagnostic finding. It returns the timeline events for
// evidence that is new.
func (e *Engine) syncEvidence(ctx context.Context, tx pgx.Tx, inc *Incident, tg Group, hyps []Hypothesis, syncHyps bool,
	findings []Finding, announce bool, wc WorldContext, now time.Time) ([]eventRow, error) {
	have, err := loadEvidence(ctx, tx, inc.ID)
	if err != nil {
		return nil, err
	}
	byAnomaly := map[uuid.UUID]evidenceRow{}
	byRule := map[string]evidenceRow{}
	for _, r := range have {
		switch {
		case r.AnomalyID != nil:
			byAnomaly[*r.AnomalyID] = r
		case r.Kind == "measurement_summary":
			byRule[r.Rule] = r
		}
	}
	var events []eventRow
	sync := func(list []anomaly.Anomaly, role string, weight float64) error {
		for i := range list {
			a := &list[i]
			summary := ObservationFor(*a, wc)
			data := map[string]any{"anomaly_id": a.ID.String(), "fingerprint": a.Fingerprint, "anomaly_kind": a.Kind,
				"family": a.Details.Family, "scope_type": a.ScopeType, "scope_id": a.ScopeID, "severity": a.Severity,
				"rule": a.Details.Rule, "role": role, "status": a.Status}
			if sig := a.Details.ExternalSignal; sig != nil {
				data["signal_id"], data["source_id"], data["source"] = sig.SignalID, sig.SourceID, sig.SourceName
				data["license"], data["attribution"], data["url"] = sig.License, sig.Attribution, sig.URL
			}
			if row, ok := byAnomaly[a.ID]; ok {
				if row.Summary != summary {
					if err := updateEvidence(ctx, tx, row.ID, summary, data); err != nil {
						return err
					}
				}
				continue
			}
			kind, class := evidenceKind(a)
			id := a.ID
			if err := insertEvidence(ctx, tx, inc.ID, now, kind, class, &id, summary, weight, data); err != nil {
				return err
			}
			if announce && len(events) < maxEvidenceEventsPerPass {
				ev := eventRow{Kind: EventEvidenceAdded, Message: summary, Public: true, Details: map[string]any{"anomaly_id": a.ID.String()}}
				if kind == "external_status" && a.Details.ExternalSignal == nil {
					ev.Kind = EventExternalStatus
				}
				events = append(events, ev)
			}
		}
		return nil
	}
	if err := sync(tg.Primary, "primary", 1); err != nil {
		return nil, err
	}
	if err := sync(tg.Corroborating, "corroborating", 0.5); err != nil {
		return nil, err
	}
	if syncHyps {
		for _, h := range hyps {
			data := map[string]any{"rule": h.Rule}
			if row, ok := byRule[h.Rule]; ok {
				if row.Summary != h.Text {
					if err := updateEvidence(ctx, tx, row.ID, h.Text, data); err != nil {
						return nil, err
					}
				}
				continue
			}
			if err := insertEvidence(ctx, tx, inc.ID, now, "measurement_summary", "hypothesis", nil, h.Text, 0.5, data); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range findings {
		data := map[string]any{"rule": f.Rule, "hypothesis": f.Hypothesis}
		for k, v := range f.Data {
			data[k] = v
		}
		if err := insertEvidence(ctx, tx, inc.ID, now, "diagnostic_result", "observation", nil, f.Summary, 1, data); err != nil {
			return nil, err
		}
		events = append(events, eventRow{Kind: EventDiagnosis, Message: f.Summary, Public: true, Details: map[string]any{"rule": f.Rule}})
	}
	return events, nil
}

// entitiesFor lists the entities of an incident. On the observer side the
// failing targets are related, not affected: the target is not blamed.
func entitiesFor(g, tg Group, as Assessment, wc WorldContext) []entityRow {
	if g.Side == SidePlatform {
		return nil
	}
	var out []entityRow
	asLabels := map[string]string{}
	for i := range tg.Primary {
		if a := &tg.Primary[i]; a.ScopeType == anomaly.ScopeASN && a.Details.ScopeLabel != "" && a.Dimension.TargetID == "" {
			asLabels[a.ScopeID] = a.Details.ScopeLabel
		}
	}
	targetRole := "affected"
	targets := as.AffectedTargets
	if g.Side == SideObserver {
		targetRole, targets = "related", as.RelatedTargets
	}
	for _, id := range targets {
		label := id.String()
		if t, ok := wc.Targets[id]; ok && t.Name != "" {
			label = t.Name
		}
		out = append(out, entityRow{Type: "target", ID: id.String(), Label: label, Role: targetRole})
	}
	for _, slug := range as.AffectedProviders {
		label := slug
		if p, ok := wc.Providers[slug]; ok && p.Name != "" {
			label = p.Name
		}
		out = append(out, entityRow{Type: "provider", ID: slug, Label: label, Role: "affected"})
	}
	for _, asn := range as.AffectedASNs {
		id := strconv.FormatUint(uint64(asn), 10)
		label := "AS" + id
		if l := asLabels[id]; l != "" {
			label = l
		}
		out = append(out, entityRow{Type: "asn", ID: id, Label: label, Role: "affected"})
	}
	for _, cc := range as.AffectedCountries {
		out = append(out, entityRow{Type: "country", ID: cc, Label: cc, Role: "affected"})
	}
	for i := range tg.Corroborating {
		r := tg.Corroborating[i].Details.Routing
		if r == nil {
			continue
		}
		if r.Prefix != "" {
			out = append(out, entityRow{Type: "prefix", ID: r.Prefix, Label: r.Prefix, Role: "related"})
		}
		if k := tg.Corroborating[i].Kind; (k == anomaly.KindBGPOriginChange || k == anomaly.KindRPKIInvalid) && r.OriginASN != 0 {
			id := strconv.FormatUint(uint64(r.OriginASN), 10)
			out = append(out, entityRow{Type: "asn", ID: id, Label: "AS" + id, Role: "suspected_origin"})
		}
	}
	return out
}
