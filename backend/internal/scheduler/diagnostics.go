package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Hard caps of diagnostics. A request can ask for less, never for more.
const (
	DiagnosticDefaultNodes    = 8
	DiagnosticMaxNodes        = 20
	DiagnosticDefaultDuration = 600  // seconds
	DiagnosticMaxDuration     = 1800 // seconds
	DiagnosticDefaultRepeat   = 3
	DiagnosticMaxRepeat       = protocol.MaxJobRepeat
	DiagnosticMaxTypes        = 3
	// DiagnosticMaxCampaigns bounds how often the same incident may diagnose
	// the same target with the same measurement type.
	DiagnosticMaxCampaigns = 3
	// DiagnosticMaxOpenJobsPerNode bounds the one-off jobs a node holds at a time.
	DiagnosticMaxOpenJobsPerNode = 4
	diagnosticPriority           = 80
)

var (
	// ErrInvalidDiagnosticRequest is returned for a request that cannot be
	// served as it is (bad IDs, unknown target).
	ErrInvalidDiagnosticRequest = errors.New("scheduler: invalid diagnostic request")
	// ErrTargetNotMeasurable is returned when the target is not approved,
	// disabled, failing validation or on the blocklist.
	ErrTargetNotMeasurable = errors.New("scheduler: target is not measurable")
)

// diagnosticDefaultTypes are tried in this order when a request names none.
var diagnosticDefaultTypes = []protocol.MeasurementType{
	protocol.TypeTraceroute, protocol.TypePing, protocol.TypeDNS, protocol.TypeTCP, protocol.TypeHTTP,
}

// DiagnosticRequest asks for one-off measurements of a target that is part of
// an incident.
type DiagnosticRequest struct {
	IncidentID string `json:"incident_id"`
	TargetID   string `json:"target_id"`
	// Types to run. Empty selects up to three of traceroute, ping, dns, tcp
	// and http that the target offers.
	Types []protocol.MeasurementType `json:"types,omitempty"`
	// The affected area. Half of the nodes are taken from inside it, half
	// from outside, so that the results can be compared.
	AffectedCountries []string `json:"affected_countries,omitempty"`
	AffectedASNs      []int64  `json:"affected_asns,omitempty"`
	MaxNodes          int      `json:"max_nodes,omitempty"`    // default 8, cap 20
	DurationSec       int      `json:"duration_sec,omitempty"` // default 600, cap 1800
	Repeat            int      `json:"repeat,omitempty"`       // runs per node, default 3, cap protocol.MaxJobRepeat
	CreatedBy         string   `json:"created_by,omitempty"`   // user ID, empty for the intelligence engine
}

// DiagnosticCampaign is one campaign of a diagnostic request.
type DiagnosticCampaign struct {
	ID              string                   `json:"id"`
	MeasurementType protocol.MeasurementType `json:"measurement_type"`
	// Created is false when an open campaign of the same incident, target and
	// type already existed. Nothing was added in that case.
	Created      bool      `json:"created"`
	Jobs         int       `json:"jobs"`
	NodesInside  int       `json:"nodes_inside"`
	NodesOutside int       `json:"nodes_outside"`
	Repeat       int       `json:"repeat"`
	EndsAt       time.Time `json:"ends_at"`
}

// DiagnosticResult is the answer to a diagnostic request.
type DiagnosticResult struct {
	Campaigns   []DiagnosticCampaign `json:"campaigns"`
	JobsCreated int                  `json:"jobs_created"`
	// Notes say what was not done and why (a type the target does not offer,
	// a budget that left no room, a cap that was reached).
	Notes []string `json:"notes"`
}

// DiagnosticPick is one node chosen for a diagnostic campaign.
type DiagnosticPick struct {
	NodeID string
	Inside bool
}

// DiagnosticPlan is the pure part of a diagnostic request for one measurement
// type: which nodes run what.
type DiagnosticPlan struct {
	MeasurementType protocol.MeasurementType
	Params          json.RawMessage
	Port            int
	TimeoutMs       int
	Repeat          int
	Picks           []DiagnosticPick
	Note            string // set when Picks is empty
}

// DiagnosticLoad is what is already queued: open one-off jobs per node and
// open runs against the target.
type DiagnosticLoad struct {
	OpenJobsPerNode map[string]int
	OpenTargetRuns  int
}

func (r *DiagnosticRequest) normalize() {
	if r.MaxNodes <= 0 {
		r.MaxNodes = DiagnosticDefaultNodes
	}
	r.MaxNodes = min(r.MaxNodes, DiagnosticMaxNodes)
	if r.DurationSec <= 0 {
		r.DurationSec = DiagnosticDefaultDuration
	}
	r.DurationSec = max(60, min(r.DurationSec, DiagnosticMaxDuration))
	if r.Repeat <= 0 {
		r.Repeat = DiagnosticDefaultRepeat
	}
	r.Repeat = min(r.Repeat, DiagnosticMaxRepeat)
}

// PlanDiagnostics chooses the nodes of a diagnostic request for one
// measurement type. It is pure. The rules:
//
//   - only nodes that may get new work, are at least "reduced" in trust, can
//     run the type and whose operator allows it and the target's category;
//   - never two nodes from one ASN, and countries are spread as far as the
//     candidates allow;
//   - half of the nodes inside the affected area, half outside; a side that
//     is short is filled from the other;
//   - the node's diagnostic share of its request budget and the cap of open
//     jobs per node are respected;
//   - the target receives at most its diagnostic reserve
//     (max_requests_per_min times the reserve share) over the duration: the
//     repeat count is lowered first, then the number of nodes.
func PlanDiagnostics(in Input, req DiagnosticRequest, typ protocol.MeasurementType, load DiagnosticLoad) DiagnosticPlan {
	req.normalize()
	dp := DiagnosticPlan{MeasurementType: typ}
	p := newPlanner(&in, nil)
	p.prepareNodes()
	p.prepareTargets()
	tIdx, ok := p.targetIdx[req.TargetID]
	if !ok {
		dp.Note = "The target does not exist."
		return dp
	}
	ti := &p.targets[tIdx]
	t := ti.t
	if !slices.Contains(t.Protocols, string(typ)) {
		dp.Note = fmt.Sprintf("The target does not offer %s.", typ)
		return dp
	}
	if typ == protocol.TypeThroughput {
		dp.Note = "Throughput is never run as a diagnostic."
		return dp
	}

	// Task settings: those of the first active plan that measures the target
	// with this type, else the defaults of the type.
	p.preparePlans()
	found := false
	for pIdx := range p.plans {
		if p.plans[pIdx].p.MeasurementType != typ {
			continue
		}
		if pr, v := p.pairFor(int32(pIdx), tIdx); v.ok() {
			dp.Params, dp.Port, dp.TimeoutMs = pr.params, pr.port, pr.timeout
			found = true
			break
		}
	}
	if !found {
		cfg := t.Config[string(typ)]
		merged, err := params.Merge(nil, cfg.Params)
		if err == nil {
			err = params.Validate(typ, merged, t.IsAnchor)
		}
		if err != nil {
			dp.Note = fmt.Sprintf("No active plan measures the target with %s and the type has no usable defaults for it.", typ)
			return dp
		}
		port, err := params.PortFor(typ, merged, cfg.Port, t.Ports, t.IsAnchor)
		if err != nil {
			dp.Note = fmt.Sprintf("No port of the target can be used for %s.", typ)
			return dp
		}
		dp.Params, dp.Port, dp.TimeoutMs = merged, port, 10000
		if typ == protocol.TypeTraceroute {
			dp.TimeoutMs = protocol.MaxTaskTimeoutMs
		}
	}
	cost := EstimateCost(typ, dp.Params)

	// Target budget over the duration.
	minutes := float64(req.DurationSec) / 60
	reserve := float64(t.MaxRequestsPerMin) * p.set.TargetDiagnosticReserve
	allowedRuns := int(math.Floor(reserve*minutes/cost.Requests+budgetEps)) - load.OpenTargetRuns
	if allowedRuns < 1 {
		dp.Note = fmt.Sprintf("The target's diagnostic reserve (%.1f requests per minute) leaves no room for %s.", reserve, typ)
		return dp
	}
	wantNodes := min(req.MaxNodes, t.MaxNodes)
	repeat := req.Repeat
	if allowedRuns < wantNodes*repeat {
		repeat = max(1, allowedRuns/wantNodes)
	}
	wantNodes = min(wantNodes, allowedRuns/repeat)
	dp.Repeat = repeat

	countries := map[string]bool{}
	for _, c := range req.AffectedCountries {
		countries[c] = true
	}
	asns := map[int64]bool{}
	for _, a := range req.AffectedASNs {
		asns[a] = true
	}
	hasArea := len(countries)+len(asns) > 0

	observing := map[string]bool{}
	for i := range in.Current {
		if in.Current[i].TargetID == t.ID {
			observing[in.Current[i].NodeID] = true
		}
	}
	diagShare := p.set.BucketShares[BucketDiagnostic]
	jobRate := float64(repeat) * cost.Requests / minutes
	seed := hashString("diag:" + req.IncidentID + ":" + req.TargetID + ":" + string(typ))

	type dcand struct {
		idx    int32
		inside bool
		base   float64
		tie    uint64
	}
	var cands []dcand
	for _, nIdx := range p.active {
		ni := &p.nodes[nIdx]
		n := ni.n
		if trustRank[n.TrustLevel] < trustRank["reduced"] {
			continue
		}
		if !supportsType(&n.Capabilities, typ, dp.Params).ok() || !operatorAllowsType(n, typ, BucketDiagnostic).ok() {
			continue
		}
		if !p.familyOK(ni, ti) || !p.categoryOK(ni, ti) || (t.AnchorNodeID != "" && t.AnchorNodeID == n.ID) {
			continue
		}
		if load.OpenJobsPerNode[n.ID] >= DiagnosticMaxOpenJobsPerNode {
			continue
		}
		if jobRate > n.Budget.MaxRequestsPerMin*diagShare+budgetEps {
			continue
		}
		c := dcand{idx: nIdx, base: ni.rel, tie: mix(ni.hash, seed)}
		c.inside = hasArea && (countries[n.Country] || asns[n.ASN])
		// A node that already measures the target has a baseline to compare with.
		if observing[n.ID] {
			c.base += 0.5
		}
		cands = append(cands, c)
	}

	usedASN := map[int32]bool{}
	usedCountry := map[int32]int{}
	taken := map[int32]bool{}
	pick := func(inside bool) bool {
		best := -1
		var bestScore float64
		for i := range cands {
			c := &cands[i]
			ni := &p.nodes[c.idx]
			if taken[c.idx] || (hasArea && c.inside != inside) || (ni.asn != 0 && usedASN[ni.asn]) {
				continue
			}
			score := c.base + 1/float64(1+usedCountry[ni.country])
			if best < 0 || score > bestScore || (score == bestScore && c.tie < cands[best].tie) {
				best, bestScore = i, score
			}
		}
		if best < 0 {
			return false
		}
		c := &cands[best]
		ni := &p.nodes[c.idx]
		taken[c.idx] = true
		if ni.asn != 0 {
			usedASN[ni.asn] = true
		}
		usedCountry[ni.country]++
		dp.Picks = append(dp.Picks, DiagnosticPick{NodeID: ni.n.ID, Inside: c.inside})
		return true
	}
	wantInside := 0
	if hasArea {
		wantInside = (wantNodes + 1) / 2
	}
	gotInside := 0
	for gotInside < wantInside && pick(true) {
		gotInside++
	}
	for len(dp.Picks) < wantNodes && pick(false) {
	}
	// Outside was short: fill up from inside.
	for hasArea && len(dp.Picks) < wantNodes && pick(true) {
	}
	if len(dp.Picks) == 0 {
		dp.Note = fmt.Sprintf("No node is available for a %s diagnostic of this target (capabilities, operator rules, trust or budget).", typ)
	}
	sort.SliceStable(dp.Picks, func(a, b int) bool { return dp.Picks[a].Inside && !dp.Picks[b].Inside })
	return dp
}

// RequestDiagnostics creates bounded one-off measurements of a target for an
// incident: one campaign per measurement type with one job per chosen node
// (see PlanDiagnostics for the selection). It is idempotent per incident,
// target and type: while a campaign is open, a second request returns it and
// adds nothing. Nodes that get a job receive a fresh plan version.
func (s *Service) RequestDiagnostics(ctx context.Context, req DiagnosticRequest) (DiagnosticResult, error) {
	res := DiagnosticResult{Campaigns: []DiagnosticCampaign{}, Notes: []string{}}
	if _, err := uuid.Parse(req.IncidentID); err != nil {
		return res, fmt.Errorf("%w: incident_id is not a UUID", ErrInvalidDiagnosticRequest)
	}
	if _, err := uuid.Parse(req.TargetID); err != nil {
		return res, fmt.Errorf("%w: target_id is not a UUID", ErrInvalidDiagnosticRequest)
	}
	if req.CreatedBy != "" {
		if _, err := uuid.Parse(req.CreatedBy); err != nil {
			return res, fmt.Errorf("%w: created_by is not a UUID", ErrInvalidDiagnosticRequest)
		}
	}
	req.normalize()
	now := s.now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("scheduler: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Two requests for the same incident and target never run side by side.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "diag:"+req.IncidentID+":"+req.TargetID); err != nil {
		return res, fmt.Errorf("scheduler: lock: %w", err)
	}

	set, _, err := loadSettings(ctx, tx)
	if err != nil {
		return res, err
	}
	if set.EmergencyStop || !set.Enabled {
		res.Notes = append(res.Notes, "The scheduler is stopped: no diagnostics were started.")
		return res, nil
	}
	in, err := loadInput(ctx, tx, set, now)
	if err != nil {
		return res, err
	}
	var target *Target
	for i := range in.Targets {
		if in.Targets[i].ID == req.TargetID {
			target = &in.Targets[i]
			break
		}
	}
	if target == nil {
		return res, fmt.Errorf("%w: unknown target", ErrInvalidDiagnosticRequest)
	}
	if !target.Measurable() {
		return res, ErrTargetNotMeasurable
	}

	types := req.Types
	if len(types) == 0 {
		for _, typ := range diagnosticDefaultTypes {
			if slices.Contains(target.Protocols, string(typ)) && len(types) < DiagnosticMaxTypes {
				types = append(types, typ)
			}
		}
	}
	if len(types) > DiagnosticMaxTypes {
		res.Notes = append(res.Notes, fmt.Sprintf("Only the first %d measurement types were used.", DiagnosticMaxTypes))
		types = types[:DiagnosticMaxTypes]
	}
	if len(types) == 0 {
		res.Notes = append(res.Notes, "The target offers no measurement type that can be used for diagnostics.")
		return res, nil
	}

	// What exists already for this incident and target.
	type existing struct {
		id     string
		open   bool
		endsAt time.Time
		jobs   int
	}
	campaigns := map[protocol.MeasurementType][]existing{}
	rows, err := tx.Query(ctx, `
SELECT c.id::text, c.measurement_type, c.status IN ('scheduled', 'running') AND c.ends_at > $3, c.ends_at,
       (SELECT count(*) FROM measurement_jobs j WHERE j.campaign_id = c.id)
FROM measurement_campaigns c
WHERE c.incident_id = $1::uuid AND c.kind = 'diagnostic' AND c.target_ids = ARRAY[$2::uuid]
ORDER BY c.created_at, c.id`, req.IncidentID, req.TargetID, now)
	if err != nil {
		return res, fmt.Errorf("scheduler: load campaigns: %w", err)
	}
	for rows.Next() {
		var e existing
		var typ string
		if err := rows.Scan(&e.id, &typ, &e.open, &e.endsAt, &e.jobs); err != nil {
			rows.Close()
			return res, fmt.Errorf("scheduler: load campaigns: %w", err)
		}
		campaigns[protocol.MeasurementType(typ)] = append(campaigns[protocol.MeasurementType(typ)], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("scheduler: load campaigns: %w", err)
	}

	load := DiagnosticLoad{OpenJobsPerNode: map[string]int{}}
	rows, err = tx.Query(ctx, `
SELECT node_id::text, count(*), coalesce(sum(repeat) FILTER (WHERE target_id = $2::uuid), 0)
FROM measurement_jobs WHERE status IN ('queued', 'leased') AND not_after > $1 GROUP BY node_id`, now, req.TargetID)
	if err != nil {
		return res, fmt.Errorf("scheduler: load open jobs: %w", err)
	}
	for rows.Next() {
		var node string
		var n, runs int
		if err := rows.Scan(&node, &n, &runs); err != nil {
			rows.Close()
			return res, fmt.Errorf("scheduler: load open jobs: %w", err)
		}
		load.OpenJobsPerNode[node] = n
		load.OpenTargetRuns += runs
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("scheduler: load open jobs: %w", err)
	}

	endsAt := now.Add(time.Duration(req.DurationSec) * time.Second)
	selector, _ := json.Marshal(map[string]any{
		"affected_countries": req.AffectedCountries, "affected_asns": req.AffectedASNs, "max_nodes": req.MaxNodes,
	})
	var createdBy *string
	if req.CreatedBy != "" {
		createdBy = &req.CreatedBy
	}
	var withJobs []string
	for _, typ := range types {
		prior := campaigns[typ]
		if i := slices.IndexFunc(prior, func(e existing) bool { return e.open }); i >= 0 {
			e := prior[i]
			res.Campaigns = append(res.Campaigns, DiagnosticCampaign{ID: e.id, MeasurementType: typ, Jobs: e.jobs, EndsAt: e.endsAt})
			continue
		}
		if len(prior) >= DiagnosticMaxCampaigns {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: the incident already ran %d diagnostic campaigns against this target, which is the limit.", typ, len(prior)))
			continue
		}
		dp := PlanDiagnostics(in, req, typ, load)
		if len(dp.Picks) == 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: %s", typ, dp.Note))
			continue
		}
		c := DiagnosticCampaign{ID: newID(), MeasurementType: typ, Created: true, Repeat: dp.Repeat, EndsAt: endsAt}
		if _, err := tx.Exec(ctx, `
INSERT INTO measurement_campaigns
  (id, name, kind, status, incident_id, measurement_type, params, target_ids, node_selector, starts_at, ends_at, max_jobs, created_by, created_at, updated_at)
VALUES ($1::uuid, $2, 'diagnostic', 'running', $3::uuid, $4, $5, ARRAY[$6::uuid], $7, $8, $9, $10, $11::uuid, $8, $8)`,
			c.ID, fmt.Sprintf("Diagnostics: %s to %s", typ, target.Name), req.IncidentID, string(typ), []byte(orEmpty(dp.Params)),
			req.TargetID, selector, now, endsAt, len(dp.Picks), createdBy); err != nil {
			return res, fmt.Errorf("scheduler: create campaign: %w", err)
		}
		for _, pk := range dp.Picks {
			key := fmt.Sprintf("diag:%s:%s:%s:%s:%d", req.IncidentID, req.TargetID, typ, pk.NodeID, len(prior)+1)
			tag, err := tx.Exec(ctx, `
INSERT INTO measurement_jobs
  (id, campaign_id, node_id, target_id, measurement_type, params, ip_version, port, priority, timeout_ms, repeat, status,
   not_before, not_after, idempotency_key, created_by, created_at)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, 'queued', $12, $13, $14, $15::uuid, $12)
ON CONFLICT (idempotency_key) DO NOTHING`,
				newID(), c.ID, pk.NodeID, req.TargetID, string(typ), []byte(orEmpty(dp.Params)), int16(target.IPVersion), dp.Port,
				diagnosticPriority, dp.TimeoutMs, dp.Repeat, now, endsAt, key, createdBy)
			if err != nil {
				return res, fmt.Errorf("scheduler: create job: %w", err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			c.Jobs++
			if pk.Inside {
				c.NodesInside++
			} else {
				c.NodesOutside++
			}
			withJobs = append(withJobs, pk.NodeID)
			// The next type of this request sees what this one queued.
			load.OpenJobsPerNode[pk.NodeID]++
			load.OpenTargetRuns += dp.Repeat
		}
		res.JobsCreated += c.Jobs
		res.Campaigns = append(res.Campaigns, c)
	}
	if len(withJobs) > 0 {
		slices.Sort(withJobs)
		if _, err := bumpPlanVersions(ctx, tx, slices.Compact(withJobs)); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("scheduler: commit: %w", err)
	}
	return res, nil
}
