package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Read views for the admin API: the active assignments as NodeAssignment
// (GET /nodes/{id}/assignments, GET /assignments) and the "live" block of
// MeasurementPlan.

// AssignmentFilter selects active assignments. Empty fields do not filter.
type AssignmentFilter struct {
	NodeID   string
	TargetID string
	PlanID   string
	// Limit bounds the result. 0 selects 500, the maximum is 5000.
	Limit int
}

const (
	defaultAssignmentLimit = 500
	maxAssignmentLimit     = 5000
	// lastResultWindow is how far back ListAssignments looks for the last
	// result of a task.
	lastResultWindow = 24 * time.Hour
)

// ListAssignments returns active assignments, highest priority first, with
// their stored score, distance and reasons. With ClickHouse it adds the last
// result of each task within 24 hours and the success rate of the last hour;
// both stay nil when there is no data, never 0.
func (s *Service) ListAssignments(ctx context.Context, f AssignmentFilter) ([]NodeAssignment, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultAssignmentLimit
	}
	limit = min(limit, maxAssignmentLimit)
	rows, err := s.pool.Query(ctx, `
SELECT a.id::text, a.node_id::text, t.id::text, t.name, t.host, t.category, p.id::text, p.name,
       a.measurement_type, a.ip_version, a.interval_sec, a.bucket, a.priority, a.distance_km, a.score, a.reasons
FROM measurement_assignments a
JOIN targets t ON t.id = a.target_id
JOIN measurement_plans p ON p.id = a.plan_id
WHERE a.active
  AND ($1 = '' OR a.node_id = nullif($1, '')::uuid)
  AND ($2 = '' OR a.target_id = nullif($2, '')::uuid)
  AND ($3 = '' OR a.plan_id = nullif($3, '')::uuid)
ORDER BY a.priority DESC, a.node_id, a.id
LIMIT $4`, f.NodeID, f.TargetID, f.PlanID, limit)
	if err != nil {
		return nil, fmt.Errorf("scheduler: list assignments: %w", err)
	}
	defer rows.Close()
	out := []NodeAssignment{}
	for rows.Next() {
		var a NodeAssignment
		var typ string
		var ipVersion int16
		var distance *int32
		var score float32
		var reasons []byte
		if err := rows.Scan(&a.ID, &a.NodeID, &a.Target.ID, &a.Target.Name, &a.Target.Host, &a.Target.Category, &a.Plan.ID, &a.Plan.Name,
			&typ, &ipVersion, &a.IntervalSec, &a.Bucket, &a.Priority, &distance, &score, &reasons); err != nil {
			return nil, fmt.Errorf("scheduler: list assignments: %w", err)
		}
		a.MeasurementType = protocol.MeasurementType(typ)
		a.IPVersion = int(ipVersion)
		a.Score = round3(float64(score))
		if distance != nil {
			d := int(*distance)
			a.DistanceKm = &d
		}
		a.Reasons = []Reason{}
		_ = json.Unmarshal(reasons, &a.Reasons)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: list assignments: %w", err)
	}
	if s.ch != nil && len(out) > 0 {
		if err := s.addResults(ctx, out); err != nil {
			// The list is useful without the results.
			s.log.Warn("scheduler: last results of assignments not available", "error", err)
		}
	}
	return out, nil
}

// addResults fills LastResult and SuccessRate1h from ClickHouse.
func (s *Service) addResults(ctx context.Context, list []NodeAssignment) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].ID
	}
	now := s.now().UTC()
	// argMax skips NULL values; wrapped in a tuple, a missing latency of the
	// last result stays NULL instead of showing an older one.
	rows, err := s.ch.Query(ctx, `
SELECT toString(task_id), max(started_at), argMax(success, started_at), tupleElement(argMax(tuple(latency_ms), started_at), 1), argMax(error_class, started_at),
       countIf(started_at >= ?), countIf(started_at >= ? AND success = 1)
FROM measurements
WHERE has(?, toString(task_id)) AND started_at >= ?
GROUP BY task_id`, now.Add(-time.Hour), now.Add(-time.Hour), ids, now.Add(-lastResultWindow))
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := make(map[string]*NodeAssignment, len(list))
	for i := range list {
		byID[list[i].ID] = &list[i]
	}
	for rows.Next() {
		var (
			id         string
			at         time.Time
			success    uint8
			latency    *float32
			errorClass string
			hour, good uint64
		)
		if err := rows.Scan(&id, &at, &success, &latency, &errorClass, &hour, &good); err != nil {
			return err
		}
		a := byID[id]
		if a == nil {
			continue
		}
		last := &AssignmentLastResult{At: at.UTC(), Success: success == 1, Error: errorClass}
		if latency != nil && !math.IsNaN(float64(*latency)) {
			v := round3(float64(*latency))
			last.LatencyMs = &v
		}
		a.LastResult = last
		if hour > 0 {
			rate := round3(float64(good) / float64(hour))
			a.SuccessRate1h = &rate
		}
	}
	return rows.Err()
}

// PlanLive is the "live" block of MeasurementPlan: what the plan's active
// assignments amount to now. Requests per minute use the same cost model as
// the planner and Simulate.
type PlanLive struct {
	Targets        int     `json:"targets"`
	Nodes          int     `json:"nodes"`
	Assignments    int     `json:"assignments"`
	RequestsPerMin float64 `json:"requests_per_min"`
}

// PlansLive returns the live block of every plan with active assignments,
// by plan ID. A plan without assignments is not in the map; its block is all
// zeros.
func (s *Service) PlansLive(ctx context.Context) (map[string]PlanLive, error) {
	rows, err := s.pool.Query(ctx, `
SELECT plan_id::text, target_id::text, node_id::text, measurement_type, params, interval_sec
FROM measurement_assignments
WHERE active`)
	if err != nil {
		return nil, fmt.Errorf("scheduler: plans live: %w", err)
	}
	defer rows.Close()
	type sets struct{ targets, nodes map[string]struct{} }
	seen := map[string]*sets{}
	out := map[string]PlanLive{}
	for rows.Next() {
		var plan, target, node, typ string
		var params []byte
		var interval int
		if err := rows.Scan(&plan, &target, &node, &typ, &params, &interval); err != nil {
			return nil, fmt.Errorf("scheduler: plans live: %w", err)
		}
		st := seen[plan]
		if st == nil {
			st = &sets{targets: map[string]struct{}{}, nodes: map[string]struct{}{}}
			seen[plan] = st
		}
		st.targets[target] = struct{}{}
		st.nodes[node] = struct{}{}
		live := out[plan]
		live.Assignments++
		live.RequestsPerMin += EstimateCost(protocol.MeasurementType(typ), params).PerMinute(interval)
		out[plan] = live
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: plans live: %w", err)
	}
	for plan, live := range out {
		live.Targets, live.Nodes = len(seen[plan].targets), len(seen[plan].nodes)
		live.RequestsPerMin = round3(live.RequestsPerMin)
		out[plan] = live
	}
	return out, nil
}
