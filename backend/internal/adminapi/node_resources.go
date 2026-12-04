package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

// PostgreSQL keeps microseconds: the cursor carries all of them.
const cursorTime = "2006-01-02T15:04:05.000000Z"

var eventSeverities = []string{"info", "warning", "critical"}

func (a *API) mountNodeResources(rt *httpx.Router) {
	route(rt, "GET", "/nodes/{id}/events", auth.PermNodesRead, a.nodeEvents, httpx.Doc{Summary: "Events of a node, newest first",
		Tag: tagNodes, Query: []string{"kind", "severity", "sort", "limit", "cursor"}, Sort: nodeEventSorts.Values(), SortDefault: nodeEventSorts.Default,
		Response: []contract.NodeEvent{}})
	route(rt, "GET", "/nodes/{id}/assignments", auth.PermNodesRead, a.nodeAssignments, httpx.Doc{Summary: "Scheduler assignments of a node with reasons and last result",
		Tag: tagNodes, Query: []string{"active", "sort", "limit", "cursor"}, Sort: nodeAssignmentSorts.Values(), SortDefault: nodeAssignmentSorts.Default,
		Response: []contract.NodeAssignment{}})
	route(rt, "GET", "/nodes/{id}/measurements", auth.PermNodesRead, a.nodeMeasurements, httpx.Doc{Summary: "Raw results of a node, newest first",
		Tag: tagNodes, Query: []string{"range", "from", "to", "type", "success", "target", "limit", "cursor"}, Response: []contract.MeasurementRow{}})
	route(rt, "GET", "/nodes/{id}/metrics", auth.PermNodesRead, a.nodeMetrics, httpx.Doc{Summary: "Heartbeat metrics of a node as time series",
		Tag: tagNodes, Query: []string{"range", "from", "to"}, Response: contract.TimeseriesResponse{}})
}

// nodeEventSorts are the orders of GET /nodes/{id}/events. Severity sorts
// by weight (info, warning, critical), not alphabetically.
var nodeEventSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"at":       {Expr: "e.at", Kind: httpx.KeyTime},
		"kind":     {Expr: "e.kind", Kind: httpx.KeyText},
		"severity": {Expr: "CASE e.severity WHEN 'info' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END", Kind: httpx.KeyInt},
	},
	Default: "-at",
	ID:      "e.id",
	IDKind:  httpx.KeyUUID,
}

// nodeAssignmentSorts are the orders of GET /nodes/{id}/assignments.
var nodeAssignmentSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"target":       {Expr: "t.name", Kind: httpx.KeyText},
		"plan":         {Expr: "p.name", Kind: httpx.KeyText},
		"type":         {Expr: "a.measurement_type", Kind: httpx.KeyText},
		"interval_sec": {Expr: "a.interval_sec", Kind: httpx.KeyInt},
		"priority":     {Expr: "a.priority", Kind: httpx.KeyInt},
		"score":        {Expr: "a.score::float8", Kind: httpx.KeyFloat},
		"distance_km":  {Expr: "a.distance_km", Kind: httpx.KeyInt, Nullable: true},
		"created_at":   {Expr: "a.created_at", Kind: httpx.KeyTime},
	},
	Default: "target",
	ID:      "a.id",
	IDKind:  httpx.KeyUUID,
}

// requireNode answers 404 for a node that does not exist, so that an empty
// list always means "nothing recorded" and never "wrong ID".
func requireNode(ctx context.Context, pool *pgxpool.Pool, r *http.Request) (uuid.UUID, error) {
	id, err := pathID(r, "Node")
	if err != nil {
		return id, err
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE id = $1)`, id).Scan(&exists); err != nil {
		return id, err
	}
	if !exists {
		return id, httpx.NotFound("Node")
	}
	return id, nil
}

func (a *API) nodeEvents(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	kinds, severities := q.Strings("kind"), q.Enums("severity", eventSeverities...)
	k := q.Keyset(nodeEventSorts)
	if err := q.Err(); err != nil {
		return err
	}
	id, err := requireNode(r.Context(), pool, r)
	if err != nil {
		return err
	}
	c := &conds{}
	c.add("e.node_id = ?", id)
	if len(kinds) > 0 {
		c.add("e.kind = ANY(?)", kinds)
	}
	if len(severities) > 0 {
		c.add("e.severity = ANY(?)", severities)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT e.id, e.at, e.kind, e.severity, e.message, e.details,
			CASE WHEN u.id IS NULL THEN NULL WHEN u.display_name <> '' THEN u.display_name ELSE u.email::text END, `+k.Expr()+`
		FROM node_events e LEFT JOIN users u ON u.id = e.actor_user_id`+c.where()+`
		ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]contract.NodeEvent, 0, limit)
	var keys []any
	var ids []uuid.UUID
	for rows.Next() {
		var (
			ev   contract.NodeEvent
			evID uuid.UUID
			at   time.Time
		)
		key := k.NewKey()
		if err := rows.Scan(&evID, &at, &ev.Kind, &ev.Severity, &ev.Message, &ev.Details, &ev.Actor, key); err != nil {
			return err
		}
		ev.ID, ev.At = evID.String(), contract.T(at)
		out, keys, ids = append(out, ev), append(keys, key), append(ids, evID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], ids[limit-1])
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) nodeAssignments(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	active := q.Bool("active")
	k := q.Keyset(nodeAssignmentSorts)
	if err := q.Err(); err != nil {
		return err
	}
	id, err := requireNode(r.Context(), pool, r)
	if err != nil {
		return err
	}
	c := &conds{}
	c.add("a.node_id = ?", id)
	if active == nil || *active {
		c.add("a.active")
	} else {
		c.add("NOT a.active")
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT a.id, t.id::text, t.name, t.host, t.category, p.id::text, p.name, a.measurement_type, a.ip_version,
			a.interval_sec, a.bucket, a.priority, a.distance_km, a.score, a.reasons, `+k.Expr()+`
		FROM measurement_assignments a JOIN targets t ON t.id = a.target_id JOIN measurement_plans p ON p.id = a.plan_id`+c.where()+`
		ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]contract.NodeAssignment, 0, limit)
	var keys []any
	var ids []uuid.UUID
	for rows.Next() {
		var (
			as      contract.NodeAssignment
			asID    uuid.UUID
			score   float32
			reasons []byte
		)
		key := k.NewKey()
		if err := rows.Scan(&asID, &as.Target.ID, &as.Target.Name, &as.Target.Host, &as.Target.Category, &as.Plan.ID, &as.Plan.Name,
			&as.MeasurementType, &as.IPVersion, &as.IntervalSec, &as.Bucket, &as.Priority, &as.DistanceKm, &score, &reasons, key); err != nil {
			return err
		}
		as.ID, as.Score = asID.String(), round3(float64(score))
		as.Reasons = []contract.AssignmentReason{}
		if err := json.Unmarshal(reasons, &as.Reasons); err != nil || as.Reasons == nil {
			as.Reasons = []contract.AssignmentReason{}
		}
		out, keys, ids = append(out, as), append(keys, key), append(ids, asID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], ids[limit-1])
	}
	a.lastResults(r.Context(), id, out)
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// lastResults fills last_result and success_rate_1h from the raw results of
// the last day. Without ClickHouse both stay null.
func (a *API) lastResults(ctx context.Context, node uuid.UUID, list []contract.NodeAssignment) {
	if !a.ch.Ready() || len(list) == 0 {
		return
	}
	byID := make(map[string]*contract.NodeAssignment, len(list))
	ids := make([]string, len(list))
	for i := range list {
		byID[list[i].ID], ids[i] = &list[i], list[i].ID
	}
	now := a.d.Clock().UTC()
	// A failed result has no latency. argMax would skip the NULL and report
	// the latency of an older result, so the NULL travels as -1.
	rs, err := a.ch.Query(ctx, `SELECT task_id, max(started_at), argMax(success, started_at), argMax(error_class, started_at),
			argMax(ifNull(latency_ms, -1), started_at), countIf(started_at >= toDateTime(@t_hour, 'UTC')),
			countIf(success = 1 AND started_at >= toDateTime(@t_hour, 'UTC'))
		FROM measurements
		WHERE node_id = toUUID(@node) AND started_at >= toDateTime(@t_from, 'UTC') AND task_id IN (SELECT toUUID(arrayJoin(@ids)))
		GROUP BY task_id`,
		chq.Named("node", node.String()), chq.Named("ids", ids), chq.Named("t_from", now.Add(-24*time.Hour).Unix()),
		chq.Named("t_hour", now.Add(-time.Hour).Unix()))
	if err != nil {
		a.d.Logger.Warn("node assignments: last results unavailable", "error", err)
		return
	}
	defer rs.Close()
	for rs.Next() {
		var (
			task       uuid.UUID
			at         time.Time
			success    uint8
			errorClass string
			latency    float32
			total, ok  uint64
		)
		if err := rs.Scan(&task, &at, &success, &errorClass, &latency, &total, &ok); err != nil {
			a.d.Logger.Warn("node assignments: last results unavailable", "error", err)
			return
		}
		as := byID[task.String()]
		if as == nil {
			continue
		}
		as.LastResult = &contract.AssignmentLastResult{At: contract.T(at), Success: success != 0, ErrorClass: errorClass}
		if latency >= 0 {
			as.LastResult.LatencyMs = f32(&latency)
		}
		if total > 0 {
			as.SuccessRate1h = chq.Round(contract.F(float64(ok)/float64(total)), 4)
		}
	}
}

func (a *API) nodeMeasurements(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	if !a.ch.Ready() {
		return core.NoDatabase("ClickHouse")
	}
	types := make([]string, len(protocol.AllTypes))
	for i, t := range protocol.AllTypes {
		types[i] = string(t)
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	tr := q.Range(a.d.Clock(), "24h")
	mtype, success, target := q.Enum("type", "", types...), q.Bool("success"), q.UUID("target")
	if err := q.Err(); err != nil {
		return err
	}
	id, err := requireNode(r.Context(), pool, r)
	if err != nil {
		return err
	}
	tail := `WHERE node_id = toUUID(@node) AND started_at >= fromUnixTimestamp64Milli(toInt64(@t_from))
		AND started_at <= fromUnixTimestamp64Milli(toInt64(@t_to))`
	args := []any{chq.Named("node", id.String()), chq.Named("t_from", tr.From.UnixMilli()), chq.Named("t_to", tr.To.UnixMilli()),
		chq.Named("lim", limit+1)}
	if mtype != "" {
		tail += ` AND type = @type`
		args = append(args, chq.Named("type", mtype))
	}
	if success != nil {
		v := 0
		if *success {
			v = 1
		}
		tail += ` AND success = @success`
		args = append(args, chq.Named("success", v))
	}
	if target != nil {
		tail += ` AND target_id = toUUID(@target)`
		args = append(args, chq.Named("target", target.String()))
	}
	if cursor != "" {
		var ms int64
		var last string
		if err := httpx.DecodeCursor(cursor, &ms, &last); err != nil {
			return err
		}
		lastID, err := uuid.Parse(last)
		if err != nil {
			return httpx.Validation("The cursor is not valid.", httpx.Field("cursor", "must be a next_cursor value returned by this endpoint"))
		}
		tail += ` AND (started_at, result_id) < (fromUnixTimestamp64Milli(toInt64(@c_at)), toUUID(@c_id))`
		args = append(args, chq.Named("c_at", ms), chq.Named("c_id", lastID.String()))
	}
	raws, err := a.readMeasurements(r.Context(), a.ch, tail+` ORDER BY started_at DESC, result_id DESC LIMIT @lim`, args...)
	if err != nil {
		return err
	}
	next := ""
	if len(raws) > limit {
		raws = raws[:limit]
		last := raws[limit-1]
		next = httpx.EncodeCursor(last.startedAt.UnixMilli(), last.resultID.String())
	}
	out, err := a.nameMeasurements(r.Context(), pool, raws)
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

// metricSeries are the columns of node_metrics shown as series. Counters
// that the agent reports per day take the highest value of a bucket, gauges
// the mean.
var metricSeries = []struct{ key, label, unit, expr string }{
	{"cpu_percent", "CPU", "percent", "avg(cpu_percent)"},
	{"memory_rss_mb", "Memory (RSS)", "megabytes", "avg(memory_rss_mb)"},
	{"queue_results", "Results waiting on the node", "count", "avg(queue_results)"},
	{"traffic_bytes_day", "Traffic of the day", "bytes", "max(traffic_bytes_day)"},
	{"clock_offset_ms", "Clock offset", "ms", "avg(clock_offset_ms)"},
	{"heartbeat_gap_ms", "Longest heartbeat gap", "ms", "max(heartbeat_gap_ms)"},
}

func (a *API) nodeMetrics(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	if !a.ch.Ready() {
		return core.NoDatabase("ClickHouse")
	}
	q := httpx.Q(r)
	tr := q.Range(a.d.Clock(), "24h")
	if err := q.Err(); err != nil {
		return err
	}
	id, err := requireNode(r.Context(), pool, r)
	if err != nil {
		return err
	}
	res := chq.Pick(tr.From, tr.To, a.d.Clock(), chq.MaxPoints)
	step := int64(res.Step() / time.Second)
	sql := `SELECT intDiv(toInt64(toUnixTimestamp(at)), @step) * @step AS bucket`
	for _, s := range metricSeries {
		sql += `, toNullable(toFloat64(` + s.expr + `))`
	}
	sql += ` FROM node_metrics WHERE node_id = toUUID(@node) AND at >= toDateTime(@t_from, 'UTC') AND at <= toDateTime(@t_to, 'UTC')
		GROUP BY bucket ORDER BY bucket`
	rs, err := a.ch.Query(r.Context(), sql, chq.Named("step", step), chq.Named("node", id.String()),
		chq.Named("t_from", tr.From.Unix()), chq.Named("t_to", tr.To.Unix()))
	if err != nil {
		return err
	}
	defer rs.Close()
	values := make([]map[int64]*float64, len(metricSeries))
	for i := range values {
		values[i] = map[int64]*float64{}
	}
	for rs.Next() {
		var bucket int64
		cells := make([]*float64, len(metricSeries))
		dest := []any{&bucket}
		for i := range cells {
			dest = append(dest, &cells[i])
		}
		if err := rs.Scan(dest...); err != nil {
			return chq.Err(err)
		}
		for i, v := range cells {
			values[i][bucket] = chq.Round(v, 3)
		}
	}
	if err := rs.Err(); err != nil {
		return chq.Err(err)
	}
	out := contract.TimeseriesResponse{Range: tr.Label, Resolution: string(res), Series: make([]contract.Series, len(metricSeries)),
		Annotations: []contract.Annotation{}}
	for i, s := range metricSeries {
		out.Series[i] = contract.Series{Key: s.key, Label: s.label, Unit: s.unit, Points: chq.Fill(tr.From, tr.To, res, values[i])}
	}
	return httpx.OK(w, out, a.d.Meta())
}
