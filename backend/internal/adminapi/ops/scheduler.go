package ops

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

const tagScheduler = "Scheduler"

// Keys of system_settings this file reads and writes.
const (
	settingEnabled       = "scheduler.enabled"
	settingEmergencyStop = "scheduler.emergency_stop"
	settingBucketShares  = "scheduler.bucket_shares"
)

const (
	schedulerRunsShown = 20
	nodeLoadShown      = 50
)

// EmergencyStop is the body of POST /scheduler/emergency-stop.
type EmergencyStop struct {
	Reason string `json:"reason"`
}

// EmergencyResume is the body of POST /scheduler/resume.
type EmergencyResume struct {
	Reason string `json:"reason,omitempty"`
}

// SchedulerRunStarted is the answer of POST /scheduler/run.
type SchedulerRunStarted struct {
	RunID string `json:"run_id"`
}

// Assignment is one row of GET /assignments: what the scheduler gave a node,
// with the reasons, and what the node last reported for it.
type Assignment struct {
	contract.NodeAssignment
	Node   contract.IDName `json:"node"`
	Active bool            `json:"active"`
}

func (a *API) mountScheduler(rt *httpx.Router) {
	route(rt, "GET", "/scheduler", auth.PermSystemRead, a.getScheduler, httpx.Doc{Summary: "Scheduler state: switches, last runs, assignments by bucket and type, node load",
		Tag: tagScheduler, Response: contract.SchedulerStatus{}})
	route(rt, "POST", "/scheduler/run", auth.PermSchedulerRun, a.runScheduler, httpx.Doc{Summary: "Start a scheduler run now", Tag: tagScheduler,
		Response: SchedulerRunStarted{}, Needs: "Scheduler"})
	route(rt, "POST", "/scheduler/emergency-stop", auth.PermSchedulerEmergencyStop, a.emergencyStop, httpx.Doc{Summary: "Emergency stop: every node stops measuring at once",
		Tag: tagScheduler, Body: EmergencyStop{}, Response: contract.SchedulerStatus{}})
	route(rt, "POST", "/scheduler/resume", auth.PermSchedulerReset, a.emergencyResume, httpx.Doc{Summary: "Lift the emergency stop (nodes paused one by one stay paused)",
		Tag: tagScheduler, Body: EmergencyResume{}, Response: contract.SchedulerStatus{}})
	route(rt, "GET", "/assignments", auth.PermPlansRead, a.listAssignments, httpx.Doc{Summary: "Assignments of the scheduler with their reasons and last results",
		Tag: tagScheduler, Query: []string{"node", "target", "plan", "type", "bucket", "active", "sort", "limit", "cursor"},
		Sort: assignmentSorts.Values(), SortDefault: assignmentSorts.Default, Response: []Assignment{}})
}

// assignmentSorts: "id" is the creation order (UUIDv7) and the order
// without ?sort=.
var assignmentSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"id":           {Expr: "a.id", Kind: httpx.KeyUUID},
		"node":         {Expr: "n.name", Kind: httpx.KeyText},
		"target":       {Expr: "t.name", Kind: httpx.KeyText},
		"plan":         {Expr: "p.name", Kind: httpx.KeyText},
		"type":         {Expr: "a.measurement_type", Kind: httpx.KeyText},
		"bucket":       {Expr: "a.bucket", Kind: httpx.KeyText},
		"priority":     {Expr: "a.priority", Kind: httpx.KeyInt},
		"interval_sec": {Expr: "a.interval_sec", Kind: httpx.KeyInt},
		"distance_km":  {Expr: "a.distance_km", Kind: httpx.KeyInt, Nullable: true},
		"score":        {Expr: "a.score::float8", Kind: httpx.KeyFloat},
	},
	Default: "id", ID: "a.id", IDKind: httpx.KeyUUID,
}

// schedulerStatus reads the state of the scheduler from the database.
//
// The scheduler owns the defaults of its settings. While a row is missing,
// enabled reads as true and emergency_stop as false (nothing has switched the
// scheduler off), and bucket_shares is empty: the API does not know the
// built-in shares.
func schedulerStatus(ctx context.Context, q auth.Querier) (contract.SchedulerStatus, error) {
	st := contract.SchedulerStatus{Enabled: true, BucketShares: map[string]float64{}, LastRuns: []contract.SchedulerRun{},
		AssignmentsByBucket: map[string]int{}, AssignmentsByType: map[string]int{}, NodeLoad: []contract.NodeLoad{}}
	rows, err := q.Query(ctx, `SELECT key, value FROM system_settings WHERE key = ANY($1)`, []string{settingEnabled, settingEmergencyStop, settingBucketShares})
	if err != nil {
		return st, err
	}
	var key string
	var value []byte
	if _, err := pgx.ForEachRow(rows, []any{&key, &value}, func() error {
		switch key {
		case settingEnabled:
			_ = json.Unmarshal(value, &st.Enabled)
		case settingEmergencyStop:
			_ = json.Unmarshal(value, &st.EmergencyStop)
		case settingBucketShares:
			shares := map[string]float64{}
			if json.Unmarshal(value, &shares) == nil {
				st.BucketShares = shares
			}
		}
		return nil
	}); err != nil {
		return st, err
	}

	rows, err = q.Query(ctx, `SELECT id, started_at, finished_at, trigger, status, nodes_considered, targets_considered, assignments_total,
			assignments_added, assignments_removed, rate_limited
		FROM scheduler_runs ORDER BY started_at DESC, id DESC LIMIT $1`, schedulerRunsShown)
	if err != nil {
		return st, err
	}
	var run contract.SchedulerRun
	var runID uuid.UUID
	if _, err := pgx.ForEachRow(rows, []any{&runID, &run.StartedAt, &run.FinishedAt, &run.Trigger, &run.Status, &run.NodesConsidered, &run.TargetsConsidered,
		&run.AssignmentsTotal, &run.AssignmentsAdded, &run.AssignmentsRemoved, &run.RateLimited}, func() error {
		run.ID = runID.String()
		st.LastRuns = append(st.LastRuns, run)
		return nil
	}); err != nil {
		return st, err
	}

	for _, b := range buckets {
		st.AssignmentsByBucket[b] = 0
	}
	rows, err = q.Query(ctx, `SELECT bucket, measurement_type, count(*) FROM measurement_assignments WHERE active GROUP BY bucket, measurement_type`)
	if err != nil {
		return st, err
	}
	var bucket, typ string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&bucket, &typ, &n}, func() error {
		st.AssignmentsByBucket[bucket] += n
		st.AssignmentsByType[typ] += n
		return nil
	}); err != nil {
		return st, err
	}

	// The budget of a node is max_requests_per_min of the policy that wins
	// for it (same order as the policy trace of the node detail).
	rows, err = q.Query(ctx, `SELECT n.id, n.name, l.assignments, l.per_min, (
			SELECT (p.settings->>'max_requests_per_min')::float8 FROM node_policies p
			WHERE p.enabled AND jsonb_typeof(p.settings->'max_requests_per_min') = 'number'
				AND (p.group_id IS NULL OR EXISTS (SELECT 1 FROM node_group_members m WHERE m.group_id = p.group_id AND m.node_id = n.id))
			ORDER BY p.priority DESC, (p.group_id IS NOT NULL) DESC, p.created_at DESC, p.id DESC LIMIT 1)
		FROM (SELECT node_id, count(*) AS assignments, COALESCE(sum(60.0 / NULLIF(interval_sec, 0)), 0)::float8 AS per_min
			FROM measurement_assignments WHERE active GROUP BY node_id ORDER BY count(*) DESC, node_id LIMIT $1) l
		JOIN nodes n ON n.id = l.node_id ORDER BY l.assignments DESC, n.name`, nodeLoadShown)
	if err != nil {
		return st, err
	}
	var load contract.NodeLoad
	var nodeID uuid.UUID
	var budget *float64
	if _, err := pgx.ForEachRow(rows, []any{&nodeID, &load.Name, &load.Assignments, &load.RequestsPerMin, &budget}, func() error {
		load.NodeID, load.BudgetUsed = nodeID.String(), 0
		if budget != nil && *budget > 0 {
			load.BudgetUsed = math.Round(load.RequestsPerMin / *budget * 10000) / 10000
		}
		load.RequestsPerMin = round2(load.RequestsPerMin)
		st.NodeLoad = append(st.NodeLoad, load)
		return nil
	}); err != nil {
		return st, err
	}
	return st, nil
}

func (a *API) getScheduler(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	st, err := schedulerStatus(r.Context(), pool)
	if err != nil {
		return err
	}
	return httpx.OK(w, st, a.d.Meta())
}

func (a *API) runScheduler(w http.ResponseWriter, r *http.Request) error {
	if a.d.Scheduler == nil {
		return core.NotWired("The scheduler", "Scheduler")
	}
	ctx := r.Context()
	runID, err := a.d.Scheduler.RunNow(ctx, "manual")
	if err != nil {
		return err
	}
	// The run is the scheduler's own transaction and has started: the audit
	// row cannot share one with it.
	if err := a.inTx(ctx, func(tx pgx.Tx) error {
		return auth.AuditRequest(ctx, tx, r, "scheduler.run", "scheduler_run", runID.String(), map[string]any{"trigger": "manual"})
	}); err != nil {
		return err
	}
	return httpx.OK(w, SchedulerRunStarted{RunID: runID.String()}, a.d.Meta())
}

// setEmergencyStop writes the setting and returns its previous value.
func (a *API) setEmergencyStop(ctx context.Context, tx pgx.Tx, r *http.Request, stop bool) (was bool, err error) {
	// The same lock as PATCH /settings: one writer of system_settings at a time.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('system_settings'))`); err != nil {
		return false, err
	}
	var old []byte
	err = tx.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, settingEmergencyStop).Scan(&old)
	if err != nil && err != pgx.ErrNoRows {
		return false, err
	}
	_ = json.Unmarshal(old, &was)
	value := []byte("false")
	if stop {
		value = []byte("true")
	}
	_, err = tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		settingEmergencyStop, value, a.d.Clock(), actorID(r))
	return was, err
}

func (a *API) emergencyStop(w http.ResponseWriter, r *http.Request) error {
	var in EmergencyStop
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var p problems
	p.text("reason", &in.Reason, 3, 200)
	if err := p.err("An emergency stop needs a reason."); err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.SchedulerStatus
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		// A second stop is not refused: it reaches nodes that enrolled since.
		was, err := a.setEmergencyStop(ctx, tx, r, true)
		if err != nil {
			return err
		}
		cmd, nodes, err := nodectl.QueueCommandAll(ctx, tx, protocol.CmdEmergencyStop, in.Reason)
		if err != nil {
			return err
		}
		if _, err := nodectl.BumpAllPlans(ctx, tx); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "scheduler.emergency_stop", "system_settings", settingEmergencyStop, map[string]any{
			"reason": in.Reason, "emergency_stop": map[string]any{"from": was, "to": true}, "nodes": nodes, "command_id": cmd.ID}); err != nil {
			return err
		}
		out, err = schedulerStatus(ctx, tx)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) emergencyResume(w http.ResponseWriter, r *http.Request) error {
	var in EmergencyResume
	if r.ContentLength != 0 {
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
	}
	var p problems
	p.text("reason", &in.Reason, 0, 200)
	if err := p.err("The reason is not valid."); err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.SchedulerStatus
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		was, err := a.setEmergencyStop(ctx, tx, r, false)
		if err != nil {
			return err
		}
		if !was {
			return httpx.Conflict("The emergency stop is not active.")
		}
		// An agent leaves the stopped mode of an emergency stop only on resume
		// or pause; it ignores plans and refresh_plan while stopped
		// (agent/internal/engine). A node an operator paused on its own gets
		// pause, so it stays paused; every other node gets resume.
		cmd, nodes, err := releaseCommands(ctx, tx, in.Reason)
		if err != nil {
			return err
		}
		if _, err := nodectl.BumpAllPlans(ctx, tx); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "scheduler.resume", "system_settings", settingEmergencyStop, map[string]any{
			"reason": in.Reason, "emergency_stop": map[string]any{"from": true, "to": false}, "nodes": nodes, "command_id": cmd.ID}); err != nil {
			return err
		}
		out, err = schedulerStatus(ctx, tx)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

// releaseCommands queues the commands that end an emergency stop on every
// node that still talks to the controller: resume, or pause for a node that
// is paused by an operator. It returns the resume command and the number of
// nodes reached.
func releaseCommands(ctx context.Context, tx pgx.Tx, reason string) (protocol.Command, int, error) {
	rows, err := tx.Query(ctx, `SELECT id, paused FROM nodes WHERE status NOT IN ('revoked', 'retired')`)
	if err != nil {
		return protocol.Command{}, 0, err
	}
	var running, paused []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		var p bool
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return protocol.Command{}, 0, err
		}
		if p {
			paused = append(paused, id)
		} else {
			running = append(running, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return protocol.Command{}, 0, err
	}
	cmd, err := nodectl.QueueCommand(ctx, tx, protocol.CmdResume, reason, running...)
	if err != nil {
		return cmd, 0, err
	}
	if _, err := nodectl.QueueCommand(ctx, tx, protocol.CmdPause, reason, paused...); err != nil {
		return cmd, 0, err
	}
	return cmd, len(running) + len(paused), nil
}

func (a *API) listAssignments(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if v := q.UUIDs("node"); len(v) > 0 {
		c.add("a.node_id = ANY(?)", v)
	}
	if v := q.UUIDs("target"); len(v) > 0 {
		c.add("a.target_id = ANY(?)", v)
	}
	if v := q.UUIDs("plan"); len(v) > 0 {
		c.add("a.plan_id = ANY(?)", v)
	}
	if v := q.Enums("type", typeNames()...); len(v) > 0 {
		c.add("a.measurement_type = ANY(?)", v)
	}
	if v := q.Enums("bucket", buckets...); len(v) > 0 {
		c.add("a.bucket = ANY(?)", v)
	}
	active := true
	if v := q.Bool("active"); v != nil {
		active = *v
	}
	c.add("a.active = ?", active)
	k := q.Keyset(assignmentSorts)
	if err := q.Err(); err != nil {
		return err
	}
	ctx := r.Context()
	var targets []uuid.UUID
	out, ids, next, err := keysetPage(ctx, pool, `SELECT a.id, a.node_id, n.name, a.target_id, t.name, t.host, t.category, a.plan_id, p.name, a.measurement_type, a.ip_version,
			a.interval_sec, a.bucket, a.priority, a.distance_km, a.score, a.reasons, a.active`,
		` FROM measurement_assignments a JOIN nodes n ON n.id = a.node_id JOIN targets t ON t.id = a.target_id JOIN measurement_plans p ON p.id = a.plan_id`,
		c, k, cursor, limit, func(row pgx.Row, key any) (Assignment, uuid.UUID, error) {
			var as Assignment
			var id, node, target, plan uuid.UUID
			var reasons []byte
			if err := row.Scan(&id, &node, &as.Node.Name, &target, &as.Target.Name, &as.Target.Host, &as.Target.Category, &plan, &as.Plan.Name,
				&as.MeasurementType, &as.IPVersion, &as.IntervalSec, &as.Bucket, &as.Priority, &as.DistanceKm, &as.Score, &reasons, &as.Active, key); err != nil {
				return as, id, err
			}
			as.ID, as.Node.ID, as.Target.ID, as.Plan.ID = id.String(), node.String(), target.String(), plan.String()
			_ = json.Unmarshal(reasons, &as.Reasons)
			targets = append(targets, target)
			return as, id, nil
		})
	if err != nil {
		return err
	}
	a.fillAssignmentResults(ctx, out, ids, targets[:len(out)])
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// fillAssignmentResults sets last_result (within the last 24 hours) and
// success_rate_1h from ClickHouse. Without it both stay null.
func (a *API) fillAssignmentResults(ctx context.Context, out []Assignment, ids, targets []uuid.UUID) {
	if len(out) == 0 || !a.ch.Ready() {
		return
	}
	byID := make(map[uuid.UUID]*Assignment, len(out))
	for i := range out {
		byID[ids[i]] = &out[i]
	}
	now := a.d.Clock().UTC()
	// A failed measurement has no latency. argMax would skip the NULL and
	// report the latency of an older result, so it travels as -1.
	rs, err := a.ch.Query(ctx, `SELECT task_id,
			countIf(started_at >= fromUnixTimestamp64Milli(@t_hour, 'UTC')), countIf(success = 1 AND started_at >= fromUnixTimestamp64Milli(@t_hour, 'UTC')),
			max(started_at), argMax(success, started_at), argMax(ifNull(latency_ms, -1), started_at), argMax(error_class, started_at)
		FROM measurements
		WHERE target_id IN (SELECT toUUID(arrayJoin(@targets))) AND task_id IN (SELECT toUUID(arrayJoin(@tasks)))
			AND started_at >= fromUnixTimestamp64Milli(@t_from, 'UTC')
		GROUP BY task_id`,
		chq.Named("targets", uuidStrings(targets)), chq.Named("tasks", uuidStrings(ids)),
		chq.Named("t_hour", now.Add(-time.Hour).UnixMilli()), chq.Named("t_from", now.Add(-24*time.Hour).UnixMilli()))
	if err != nil {
		a.d.Logger.Warn("assignments: last results unavailable", "error", err)
		return
	}
	defer rs.Close()
	for rs.Next() {
		var task uuid.UUID
		var total, ok uint64
		var at time.Time
		var success uint8
		var latency float32
		var errorClass string
		if err := rs.Scan(&task, &total, &ok, &at, &success, &latency, &errorClass); err != nil {
			a.d.Logger.Warn("assignments: last results unavailable", "error", err)
			return
		}
		as := byID[task]
		if as == nil {
			continue
		}
		last := &contract.AssignmentLastResult{At: contract.T(at), Success: success != 0, ErrorClass: errorClass}
		if latency >= 0 {
			last.LatencyMs = chq.Round(contract.F(float64(latency)), 3)
		}
		as.LastResult = last
		if total > 0 {
			as.SuccessRate1h = chq.Round(contract.F(float64(ok)/float64(total)), 4)
		}
	}
}
