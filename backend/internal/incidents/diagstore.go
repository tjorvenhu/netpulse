package incidents

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	zeroUUID = "00000000-0000-0000-0000-000000000000"
	// How far back the last regular traceroute before the incident is searched.
	traceLookback = 7 * 24 * time.Hour
	maxJobFilter  = 2000
)

func quoteUUIDs(ids []uuid.UUID) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "'" + id.String() + "'"
	}
	return strings.Join(parts, ",")
}

// newFindings reads the diagnostic results of an incident and returns the
// findings that are not part of the incident yet.
func (e *Engine) newFindings(ctx context.Context, ps *passState, inc *Incident) []Finding {
	d := inc.Analysis.Diagnostics
	if e.ch == nil || d == nil || d.LastRequestedAt == nil || len(d.TargetIDs) == 0 ||
		ps.now.Sub(*d.LastRequestedAt) > ps.cfg.DiagnosticsResultWindow {
		return nil
	}
	results, traces, err := e.loadDiagnosticResults(ctx, inc, d)
	if err != nil {
		e.log.Warn("diagnostic results not read", "incident", inc.PublicID, "error", err)
		return nil
	}
	folded := map[string]bool{}
	for _, f := range d.Findings {
		folded[f.Rule] = true
	}
	var out []Finding
	for _, f := range DeriveDiagnosis(results, traces, DiagnosisScope{Label: d.Label, LabelText: d.LabelText, ComparisonLabel: d.ComparisonLabel}, ps.cfg) {
		if !folded[f.Rule] {
			out = append(out, f)
		}
	}
	return out
}

// foldFindings makes new findings part of the incident: each one is kept in
// analysis.diagnostics and its hypothesis is listed with the others.
func foldFindings(inc *Incident, findings []Finding) {
	if len(findings) == 0 || inc.Analysis.Diagnostics == nil {
		return
	}
	d := *inc.Analysis.Diagnostics
	d.Findings = append([]FoldedFinding(nil), d.Findings...)
	hyps := append([]string(nil), inc.Analysis.Hypotheses...)
	locs := append([]*ltext(nil), inc.Analysis.HypothesesText...)
	if len(locs) != len(hyps) {
		locs = make([]*ltext, len(hyps))
	}
	for _, f := range findings {
		d.Findings = append(d.Findings, FoldedFinding{Rule: f.Rule, Summary: f.Summary, Hypothesis: f.Hypothesis, HypothesisText: f.HypothesisText})
		hyps = append(hyps, f.Hypothesis)
		locs = append(locs, f.HypothesisText)
	}
	inc.Analysis.Diagnostics = &d
	inc.Analysis.Hypotheses, inc.Analysis.HypothesesText = hyps, locs
}

// loadDiagnosticResults reads the job results for the targets of the
// diagnostics request. When the scheduler recorded its jobs under a campaign
// of the incident, only those jobs count. Otherwise every one-off job for the
// requested targets since the request counts.
func (e *Engine) loadDiagnosticResults(ctx context.Context, inc *Incident, d *DiagnosticsState) ([]DiagnosticResult, []TraceComparison, error) {
	from := *d.LastRequestedAt
	if len(d.RequestTimes) > 0 {
		from = d.RequestTimes[0]
	}
	comparison := map[uuid.UUID]bool{}
	for _, id := range d.ComparisonTargetIDs {
		comparison[id] = true
	}
	asns := map[uint32]bool{}
	for _, a := range d.AffectedASNs {
		asns[a] = true
	}
	countries := map[string]bool{}
	for _, c := range d.AffectedCountries {
		countries[c] = true
	}

	jobFilter := ""
	rows, err := e.pool.Query(ctx, `SELECT j.id FROM measurement_jobs j JOIN measurement_campaigns c ON c.id = j.campaign_id
		WHERE c.incident_id = $1 LIMIT $2`, inc.ID, maxJobFilter)
	if err != nil {
		return nil, nil, fmt.Errorf("incidents: load diagnostic jobs: %w", err)
	}
	var jobs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("incidents: scan diagnostic job: %w", err)
		}
		jobs = append(jobs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(jobs) > 0 && len(jobs) < maxJobFilter {
		jobFilter = " AND job_id IN (" + quoteUUIDs(jobs) + ")"
	}

	targets := quoteUUIDs(append(append([]uuid.UUID(nil), d.TargetIDs...), d.ComparisonTargetIDs...))
	mrows, err := e.ch.Query(ctx, `
		SELECT target_id, type, ip_version, node_asn, node_country, count() AS total, countIf(success = 1) AS ok
		FROM measurements
		WHERE job_id != toUUID('`+zeroUUID+`') AND target_id IN (`+targets+`)
			AND started_at >= toDateTime(?, 'UTC')`+jobFilter+`
		GROUP BY target_id, type, ip_version, node_asn, node_country`, from.Unix())
	if err != nil {
		return nil, nil, fmt.Errorf("incidents: diagnostic measurements: %w", err)
	}
	type key struct {
		target uuid.UUID
		typ    string
		ipv    int
		inside bool
	}
	agg := map[key]*DiagnosticResult{}
	var order []key
	for mrows.Next() {
		var target uuid.UUID
		var typ, cc string
		var ipv uint8
		var asn uint32
		var total, ok uint64
		if err := mrows.Scan(&target, &typ, &ipv, &asn, &cc, &total, &ok); err != nil {
			mrows.Close()
			return nil, nil, fmt.Errorf("incidents: scan diagnostic measurements: %w", err)
		}
		k := key{target, typ, int(ipv), asns[asn] || countries[cc]}
		r := agg[k]
		if r == nil {
			r = &DiagnosticResult{TargetID: target, Type: typ, IPVersion: int(ipv), Inside: k.inside, Comparison: comparison[target]}
			agg[k] = r
			order = append(order, k)
		}
		r.Total += total
		r.OK += ok
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return nil, nil, fmt.Errorf("incidents: diagnostic measurements: %w", err)
	}
	results := make([]DiagnosticResult, 0, len(order))
	for _, k := range order {
		results = append(results, *agg[k])
	}

	own := quoteUUIDs(d.TargetIDs)
	trows, err := e.ch.Query(ctx, `
		SELECT node_id, target_id, node_asn, node_country, argMax(as_path, started_at) AS path
		FROM traceroutes
		WHERE job_id != toUUID('`+zeroUUID+`') AND target_id IN (`+own+`)
			AND started_at >= toDateTime(?, 'UTC')`+jobFilter+`
		GROUP BY node_id, target_id, node_asn, node_country`, from.Unix())
	if err != nil {
		return nil, nil, fmt.Errorf("incidents: diagnostic traceroutes: %w", err)
	}
	type pair struct{ node, target uuid.UUID }
	var traces []TraceComparison
	index := map[pair]int{}
	var nodes []uuid.UUID
	seenNode := map[uuid.UUID]bool{}
	for trows.Next() {
		var t TraceComparison
		var asn uint32
		var cc string
		if err := trows.Scan(&t.NodeID, &t.TargetID, &asn, &cc, &t.After); err != nil {
			trows.Close()
			return nil, nil, fmt.Errorf("incidents: scan diagnostic traceroutes: %w", err)
		}
		t.Inside = asns[asn] || countries[cc]
		index[pair{t.NodeID, t.TargetID}] = len(traces)
		traces = append(traces, t)
		if !seenNode[t.NodeID] {
			seenNode[t.NodeID] = true
			nodes = append(nodes, t.NodeID)
		}
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return nil, nil, fmt.Errorf("incidents: diagnostic traceroutes: %w", err)
	}
	if len(traces) == 0 {
		return results, nil, nil
	}

	brows, err := e.ch.Query(ctx, `
		SELECT node_id, target_id, argMax(as_path, started_at) AS path
		FROM traceroutes
		WHERE job_id = toUUID('`+zeroUUID+`') AND target_id IN (`+own+`) AND node_id IN (`+quoteUUIDs(nodes)+`)
			AND started_at >= toDateTime(?, 'UTC') AND started_at < toDateTime(?, 'UTC')
		GROUP BY node_id, target_id`, inc.StartedAt.Add(-traceLookback).Unix(), inc.StartedAt.Unix())
	if err != nil {
		return nil, nil, fmt.Errorf("incidents: reference traceroutes: %w", err)
	}
	defer brows.Close()
	for brows.Next() {
		var node, target uuid.UUID
		var path []uint32
		if err := brows.Scan(&node, &target, &path); err != nil {
			return nil, nil, fmt.Errorf("incidents: scan reference traceroutes: %w", err)
		}
		if i, ok := index[pair{node, target}]; ok {
			traces[i].Before = path
		}
	}
	return results, traces, brows.Err()
}
