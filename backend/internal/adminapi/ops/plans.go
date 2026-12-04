package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

const tagPlans = "Measurement plans"

// Ranges of a plan this API accepts beyond those of protocol/params.go.
const (
	maxPlanNodesPerTarget = 100
	maxPlanDistanceKm     = 20040 // half the circumference of the Earth
	maxSelectorIDs        = 500
)

// PlanInput is the body of POST /plans, PATCH /plans/{id} and POST
// /plans/simulate. A PATCH changes the fields it names; a selector it names
// replaces the stored one.
type PlanInput struct {
	Name            string                  `json:"name"`
	Description     string                  `json:"description,omitempty"`
	MeasurementType string                  `json:"measurement_type"`
	Params          contract.Object         `json:"params,omitempty"`
	IntervalSec     int                     `json:"interval_sec,omitempty"`
	TimeoutMs       int                     `json:"timeout_ms,omitempty"`
	Priority        int                     `json:"priority,omitempty"`
	Bucket          string                  `json:"bucket,omitempty"`
	TargetSelector  contract.TargetSelector `json:"target_selector"`
	NodeSelector    contract.NodeSelector   `json:"node_selector,omitempty"`
	NodesPerTarget  int                     `json:"nodes_per_target,omitempty"`
	MinDistinctASNs int                     `json:"min_distinct_asns,omitempty"`
	MaxDistanceKm   *int64                  `json:"max_distance_km,omitempty"`
	IPVersions      []int                   `json:"ip_versions,omitempty"`
	// Status is read by PATCH only, and only to archive a plan ("archived")
	// or to bring an archived one back ("draft"). A plan starts and stops
	// measuring through POST /plans/{id}/activate and /pause.
	Status string `json:"status,omitempty"`
}

func defaultPlan() PlanInput {
	return PlanInput{IntervalSec: 300, TimeoutMs: 10000, Priority: 50, Bucket: "regional", NodesPerTarget: 5, MinDistinctASNs: 2,
		IPVersions: []int{4, 6}, Status: "draft"}
}

func (a *API) mountPlans(rt *httpx.Router) {
	route(rt, "GET", "/plans", auth.PermPlansRead, a.listPlans, httpx.Doc{Summary: "List measurement plans with their live assignment counts", Tag: tagPlans,
		Query: []string{"q", "status", "type", "bucket", "built_in", "sort", "limit", "cursor"}, Sort: planSorts.Values(), SortDefault: planSorts.Default, Response: []contract.MeasurementPlan{}})
	route(rt, "POST", "/plans", auth.PermPlansWrite, a.createPlan, httpx.Doc{Summary: "Create a measurement plan as a draft", Tag: tagPlans,
		Body: PlanInput{}, Response: contract.MeasurementPlan{}, Status: 201})
	route(rt, "POST", "/plans/simulate", auth.PermPlansWrite, a.simulatePlan, httpx.Doc{Summary: "Compute what a plan would cause before it is activated", Tag: tagPlans,
		Body: PlanInput{}, Response: contract.PlanSimulation{}, Needs: "Simulator"})
	route(rt, "GET", "/plans/{id}", auth.PermPlansRead, a.getPlan, httpx.Doc{Summary: "One measurement plan", Tag: tagPlans, Response: contract.MeasurementPlan{}})
	route(rt, "PATCH", "/plans/{id}", auth.PermPlansWrite, a.updatePlan, httpx.Doc{Summary: "Change, archive or restore a measurement plan", Tag: tagPlans,
		Body: PlanInput{}, Response: contract.MeasurementPlan{}})
	route(rt, "DELETE", "/plans/{id}", auth.PermPlansWrite, a.deletePlan, httpx.Doc{Summary: "Delete a plan that is not built in and not active", Tag: tagPlans, Status: 204})
	route(rt, "POST", "/plans/{id}/activate", auth.PermPlansWrite, a.activatePlan, httpx.Doc{Summary: "Activate a draft or paused plan", Tag: tagPlans,
		Response: contract.MeasurementPlan{}})
	route(rt, "POST", "/plans/{id}/pause", auth.PermPlansWrite, a.pausePlan, httpx.Doc{Summary: "Pause an active plan", Tag: tagPlans,
		Response: contract.MeasurementPlan{}})
}

const (
	planRead = `SELECT p.id, p.name, p.description, p.status, p.measurement_type, p.params, p.interval_sec, p.timeout_ms, p.priority, p.bucket,
	p.target_selector, p.node_selector, p.nodes_per_target, p.min_distinct_asns, p.max_distance_km, p.ip_versions, p.built_in, p.created_at, p.updated_at,
	COALESCE(l.targets, 0), COALESCE(l.nodes, 0), COALESCE(l.assignments, 0), COALESCE(l.per_min, 0)`
	planSelect = planRead + planFrom
)

var planSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":         {Expr: "p.name", Kind: httpx.KeyText},
		"status":       {Expr: "p.status", Kind: httpx.KeyText},
		"type":         {Expr: "p.measurement_type", Kind: httpx.KeyText},
		"bucket":       {Expr: "p.bucket", Kind: httpx.KeyText},
		"priority":     {Expr: "p.priority", Kind: httpx.KeyInt},
		"interval_sec": {Expr: "p.interval_sec", Kind: httpx.KeyInt},
		"created_at":   {Expr: "p.created_at", Kind: httpx.KeyTime},
		"updated_at":   {Expr: "p.updated_at", Kind: httpx.KeyTime},
		"targets":      {Expr: "COALESCE(l.targets, 0)", Kind: httpx.KeyInt},
		"nodes":        {Expr: "COALESCE(l.nodes, 0)", Kind: httpx.KeyInt},
		"assignments":  {Expr: "COALESCE(l.assignments, 0)", Kind: httpx.KeyInt},
	},
	Default: "name", ID: "p.id", IDKind: httpx.KeyUUID,
}

const planFrom = `
	FROM measurement_plans p LEFT JOIN LATERAL (
		SELECT count(DISTINCT a.target_id) AS targets, count(DISTINCT a.node_id) AS nodes, count(*) AS assignments,
			sum(60.0 / NULLIF(a.interval_sec, 0))::float8 AS per_min
		FROM measurement_assignments a WHERE a.plan_id = p.id AND a.active) l ON true`

func scanPlan(row pgx.Row, extra ...any) (contract.MeasurementPlan, error) {
	var p contract.MeasurementPlan
	var id uuid.UUID
	var targetSel, nodeSel []byte
	var versions []int16
	if err := row.Scan(append([]any{&id, &p.Name, &p.Description, &p.Status, &p.MeasurementType, &p.Params, &p.IntervalSec, &p.TimeoutMs, &p.Priority, &p.Bucket,
		&targetSel, &nodeSel, &p.NodesPerTarget, &p.MinDistinctASNs, &p.MaxDistanceKm, &versions, &p.BuiltIn, &p.CreatedAt, &p.UpdatedAt,
		&p.Live.Targets, &p.Live.Nodes, &p.Live.Assignments, &p.Live.RequestsPerMin}, extra...)...); err != nil {
		return p, err
	}
	p.ID = id.String()
	// A selector another writer stored in a different shape reads as empty.
	_ = json.Unmarshal(targetSel, &p.TargetSelector)
	_ = json.Unmarshal(nodeSel, &p.NodeSelector)
	p.IPVersions = make([]int, len(versions))
	for i, v := range versions {
		p.IPVersions[i] = int(v)
	}
	p.Live.RequestsPerMin = round2(p.Live.RequestsPerMin)
	return p, nil
}

func loadPlan(ctx context.Context, q auth.Querier, id uuid.UUID) (contract.MeasurementPlan, error) {
	p, err := scanPlan(q.QueryRow(ctx, planSelect+` WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.NotFound("Plan")
	}
	return p, err
}

func (a *API) listPlans(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if term := q.String("q"); term != "" {
		p := like(term)
		c.add(`(p.name ILIKE ? ESCAPE '\' OR p.description ILIKE ? ESCAPE '\')`, p, p)
	}
	if v := q.Enums("status", "draft", "active", "paused", "archived"); len(v) > 0 {
		c.add("p.status = ANY(?)", v)
	}
	if v := q.Enums("type", typeNames()...); len(v) > 0 {
		c.add("p.measurement_type = ANY(?)", v)
	}
	if v := q.Enums("bucket", buckets...); len(v) > 0 {
		c.add("p.bucket = ANY(?)", v)
	}
	if v := q.Bool("built_in"); v != nil {
		c.add("p.built_in = ?", *v)
	}
	k := q.Keyset(planSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, planRead, planFrom, c, k, cursor, limit, func(row pgx.Row, key any) (contract.MeasurementPlan, uuid.UUID, error) {
		p, err := scanPlan(row, key)
		return p, idOf(p.ID), err
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getPlan(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Plan")
	if err != nil {
		return err
	}
	p, err := loadPlan(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, p, a.d.Meta())
}

// uuidList checks a list of IDs in a selector and returns them parsed.
func (p *problems) uuidList(field string, list []string) []uuid.UUID {
	if len(list) > maxSelectorIDs {
		p.add(field, fmt.Sprintf("accepts at most %d IDs", maxSelectorIDs))
		return nil
	}
	out := make([]uuid.UUID, 0, len(list))
	seen := map[uuid.UUID]bool{}
	for _, s := range list {
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			p.add(field, "must contain UUIDs")
			return nil
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// checkNodeSelector normalizes and validates a node selector (plans and
// campaigns). prefix is the field name it is reported under.
func checkNodeSelector(ctx context.Context, q auth.Querier, p *problems, prefix string, sel *contract.NodeSelector) error {
	groups := p.uuidList(prefix+".group_ids", sel.GroupIDs)
	sel.GroupIDs = uuidStrings(groups)
	sel.Countries = p.countries(prefix+".countries", sel.Countries)
	for _, nt := range sel.NetworkTypes {
		if !contains(networkTypes, nt) {
			p.add(prefix+".network_types", "must contain network types: "+strings.Join(networkTypes, ", "))
			break
		}
	}
	if sel.MinTrust != "" && !contains(selectableTrust, sel.MinTrust) {
		p.add(prefix+".min_trust", "must be one of: "+strings.Join(selectableTrust, ", "))
	}
	if len(groups) > 0 {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM node_groups WHERE id = ANY($1)`, groups).Scan(&n); err != nil {
			return err
		}
		if n != len(groups) {
			p.add(prefix+".group_ids", "names a node group that does not exist")
		}
	}
	return nil
}

// checkPlan normalizes and validates the fields of a plan.
func checkPlan(ctx context.Context, q auth.Querier, in *PlanInput) error {
	var p problems
	p.text("name", &in.Name, 1, 120)
	in.Description = strings.TrimSpace(in.Description)
	if len([]rune(in.Description)) > 2000 || strings.ContainsRune(in.Description, 0) {
		p.add("description", "must have at most 2000 characters")
	}
	if !isType(in.MeasurementType) {
		p.add("measurement_type", "must be one of: "+strings.Join(typeNames(), ", "))
	} else {
		for _, msg := range paramProblems(in.MeasurementType, in.Params, false) {
			p.add("params", msg)
		}
		if msg := intervalProblem(in.MeasurementType, in.IntervalSec); msg != "" {
			p.add("interval_sec", msg)
		}
	}
	switch {
	case in.TimeoutMs < minTaskTimeoutMs || in.TimeoutMs > protocol.MaxTaskTimeoutMs:
		p.add("timeout_ms", fmt.Sprintf("must be between %d and %d", minTaskTimeoutMs, protocol.MaxTaskTimeoutMs))
	case in.TimeoutMs >= in.IntervalSec*1000:
		p.add("timeout_ms", "must be shorter than the interval")
	}
	p.intRange("priority", in.Priority, 0, 100)
	p.oneOf("bucket", in.Bucket, buckets)

	ts := &in.TargetSelector
	for _, c := range ts.Categories {
		if !contains(targetCategories, c) {
			p.add("target_selector.categories", "must contain target categories: "+strings.Join(targetCategories, ", "))
			break
		}
	}
	targets := p.uuidList("target_selector.target_ids", ts.TargetIDs)
	ts.TargetIDs = uuidStrings(targets)
	ts.Tags = p.tags("target_selector.tags", ts.Tags)
	ts.Countries = p.countries("target_selector.countries", ts.Countries)
	if len(ts.Categories)+len(ts.TargetIDs)+len(ts.Tags)+len(ts.Countries) == 0 {
		// An empty selector would mean every target of the registry.
		p.add("target_selector", "must select targets by category, ID, tag or country")
	}
	if len(targets) > 0 {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM targets WHERE id = ANY($1)`, targets).Scan(&n); err != nil {
			return err
		}
		if n != len(targets) {
			p.add("target_selector.target_ids", "names a target that does not exist")
		}
	}
	if err := checkNodeSelector(ctx, q, &p, "node_selector", &in.NodeSelector); err != nil {
		return err
	}

	p.intRange("nodes_per_target", in.NodesPerTarget, 1, maxPlanNodesPerTarget)
	if in.MinDistinctASNs < 1 || in.MinDistinctASNs > in.NodesPerTarget {
		p.add("min_distinct_asns", "must be between 1 and nodes_per_target")
	}
	if in.MaxDistanceKm != nil && (*in.MaxDistanceKm < 1 || *in.MaxDistanceKm > maxPlanDistanceKm) {
		p.add("max_distance_km", fmt.Sprintf("must be null or between 1 and %d", maxPlanDistanceKm))
	}
	versions := make([]int, 0, 2)
	for _, v := range in.IPVersions {
		if v != 4 && v != 6 {
			p.add("ip_versions", "must contain 4, 6 or both")
			break
		}
		if !(len(versions) > 0 && versions[0] == v) && len(versions) < 2 {
			versions = append(versions, v)
		}
	}
	in.IPVersions = versions
	if len(versions) == 0 {
		p.add("ip_versions", "must contain 4, 6 or both")
	}
	return p.err("The plan is not valid.")
}

// planCols are the columns PlanInput writes, in the order of args.
const planCols = `name, description, measurement_type, config_version, params, interval_sec, timeout_ms, priority, bucket, target_selector, node_selector,
	nodes_per_target, min_distinct_asns, max_distance_km, ip_versions, status`

const planColCount = 16

func (in *PlanInput) args() []any {
	params := []byte(in.Params)
	if isEmptyObject(params) {
		params = []byte("{}")
	}
	targetSel, _ := json.Marshal(in.TargetSelector)
	nodeSel, _ := json.Marshal(in.NodeSelector)
	versions := make([]int16, len(in.IPVersions))
	for i, v := range in.IPVersions {
		versions[i] = int16(v)
	}
	return []any{in.Name, in.Description, in.MeasurementType, protocol.CurrentConfigVersion[protocol.MeasurementType(in.MeasurementType)], params,
		in.IntervalSec, in.TimeoutMs, in.Priority, in.Bucket, targetSel, nodeSel, in.NodesPerTarget, in.MinDistinctASNs, in.MaxDistanceKm, versions, in.Status}
}

func (a *API) createPlan(w http.ResponseWriter, r *http.Request) error {
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	in := defaultPlan()
	if err := apply(raw, &in); err != nil {
		return err
	}
	in.Status = "draft"
	ctx := r.Context()
	var out contract.MeasurementPlan
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		if err := checkPlan(ctx, tx, &in); err != nil {
			return err
		}
		id := core.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO measurement_plans (id, created_by, `+planCols+`) VALUES (`+marks(1, 2+planColCount)+`)`,
			append([]any{id, actorID(r)}, in.args()...)...); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "plan.create", "plan", id.String(), snapshot(in)); err != nil {
			return err
		}
		out, err = loadPlan(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

// loadPlanInput reads the editable fields of a plan and locks the row.
func loadPlanInput(ctx context.Context, tx pgx.Tx, id uuid.UUID) (in PlanInput, builtIn bool, err error) {
	var targetSel, nodeSel []byte
	var versions []int16
	err = tx.QueryRow(ctx, `SELECT name, description, measurement_type, params, interval_sec, timeout_ms, priority, bucket, target_selector, node_selector,
			nodes_per_target, min_distinct_asns, max_distance_km, ip_versions, status, built_in
		FROM measurement_plans WHERE id = $1 FOR UPDATE`, id).Scan(&in.Name, &in.Description, &in.MeasurementType, &in.Params, &in.IntervalSec, &in.TimeoutMs,
		&in.Priority, &in.Bucket, &targetSel, &nodeSel, &in.NodesPerTarget, &in.MinDistinctASNs, &in.MaxDistanceKm, &versions, &in.Status, &builtIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, false, httpx.NotFound("Plan")
	}
	if err != nil {
		return in, false, err
	}
	_ = json.Unmarshal(targetSel, &in.TargetSelector)
	_ = json.Unmarshal(nodeSel, &in.NodeSelector)
	in.IPVersions = make([]int, len(versions))
	for i, v := range versions {
		in.IPVersions[i] = int(v)
	}
	return in, builtIn, nil
}

func (a *API) updatePlan(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Plan")
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.MeasurementPlan
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		in, _, err := loadPlanInput(ctx, tx, id)
		if err != nil {
			return err
		}
		before, oldType, oldStatus := snapshot(in), in.MeasurementType, in.Status
		// A selector that is named replaces the stored one as a whole.
		fields := named(raw)
		if fields["target_selector"] {
			in.TargetSelector = contract.TargetSelector{}
		}
		if fields["node_selector"] {
			in.NodeSelector = contract.NodeSelector{}
		}
		if err := apply(raw, &in); err != nil {
			return err
		}
		if in.MeasurementType != oldType {
			return httpx.Validation("The measurement type of a plan cannot change.", httpx.Field("measurement_type", "cannot change: create another plan"))
		}
		if in.Status != oldStatus && !(in.Status == "archived" || in.Status == "draft" && oldStatus == "archived") {
			return httpx.Validation("The status changes through the routes for it.",
				httpx.Field("status", "can be set to archived, or to draft for an archived plan. Use POST /plans/{id}/activate and /pause otherwise"))
		}
		if err := checkPlan(ctx, tx, &in); err != nil {
			return err
		}
		diff := auth.Diff(before, snapshot(in))
		if len(diff) == 0 {
			out, err = loadPlan(ctx, tx, id)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_plans SET (`+planCols+`) = (`+marks(2, planColCount)+`), updated_at = now() WHERE id = $1`,
			append([]any{id}, in.args()...)...); err != nil {
			return err
		}
		if _, err := nodectl.BumpPlansForPlan(ctx, tx, id); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "plan.update", "plan", id.String(), diff); err != nil {
			return err
		}
		out, err = loadPlan(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) activatePlan(w http.ResponseWriter, r *http.Request) error {
	return a.setPlanStatus(w, r, "activate", "active", "draft", "paused")
}

func (a *API) pausePlan(w http.ResponseWriter, r *http.Request) error {
	return a.setPlanStatus(w, r, "pause", "paused", "active")
}

func (a *API) setPlanStatus(w http.ResponseWriter, r *http.Request, verb, to string, from ...string) error {
	id, err := pathID(r, "Plan")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.MeasurementPlan
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var status, name string
		err := tx.QueryRow(ctx, `SELECT status, name FROM measurement_plans WHERE id = $1 FOR UPDATE`, id).Scan(&status, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Plan")
		}
		if err != nil {
			return err
		}
		if !contains(from, status) {
			return httpx.Conflict("A plan with the status " + status + " cannot take the action " + verb + ".")
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_plans SET status = $2, updated_at = now() WHERE id = $1`, id, to); err != nil {
			return err
		}
		nodes, err := nodectl.BumpPlansForPlan(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "plan."+verb, "plan", id.String(), map[string]any{
			"name": name, "status": map[string]any{"from": status, "to": to}, "nodes": nodes}); err != nil {
			return err
		}
		out, err = loadPlan(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deletePlan(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Plan")
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var status, name string
		var builtIn bool
		err := tx.QueryRow(ctx, `SELECT status, name, built_in FROM measurement_plans WHERE id = $1 FOR UPDATE`, id).Scan(&status, &name, &builtIn)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Plan")
		}
		if err != nil {
			return err
		}
		if builtIn {
			return httpx.Conflict("A built-in plan cannot be deleted. Pause or archive it instead.")
		}
		if status == "active" {
			return httpx.Conflict("The plan is active. Pause it before deleting it.")
		}
		// Before the delete: the assignments that name the nodes go with the row.
		nodes, err := nodectl.BumpPlansForPlan(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM measurement_plans WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "plan.delete", "plan", id.String(), map[string]any{"name": name, "status": status, "nodes": nodes})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) simulatePlan(w http.ResponseWriter, r *http.Request) error {
	if a.d.Simulator == nil {
		return core.NotWired("The scheduler", "Simulator")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	in := defaultPlan()
	if err := apply(raw, &in); err != nil {
		return err
	}
	in.Status = "draft"
	ctx := r.Context()
	if err := checkPlan(ctx, pool, &in); err != nil {
		return err
	}
	now := contract.T(a.d.Clock())
	sim, err := a.d.Simulator.Simulate(ctx, contract.MeasurementPlan{Name: in.Name, Description: in.Description, Status: in.Status,
		MeasurementType: in.MeasurementType, Params: in.Params, IntervalSec: in.IntervalSec, TimeoutMs: in.TimeoutMs, Priority: in.Priority, Bucket: in.Bucket,
		TargetSelector: in.TargetSelector, NodeSelector: in.NodeSelector, NodesPerTarget: in.NodesPerTarget, MinDistinctASNs: in.MinDistinctASNs,
		MaxDistanceKm: in.MaxDistanceKm, IPVersions: in.IPVersions, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return err
	}
	return httpx.OK(w, sim, a.d.Meta())
}
