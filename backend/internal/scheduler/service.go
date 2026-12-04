package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Deps are the dependencies of the scheduler service.
type Deps struct {
	Pool *pgxpool.Pool
	// ClickHouse is optional. With it the planner uses measured latency as a
	// topological signal; nil switches the signal off.
	ClickHouse driver.Conn
	Logger     *slog.Logger
	// Now is the clock. nil selects time.Now.
	Now func() time.Time
	// Prepare is called at the start of every run, while the run holds the
	// advisory lock, so that only one controller does it at a time. The
	// server rewrites the members of dynamic node groups here, so that a
	// node whose country, network or version changed is planned with the
	// groups it belongs to now. Optional. An error is logged and reported as
	// a warning of the run; the run goes on with the data as it is.
	Prepare func(ctx context.Context) error
}

// Triggers of a run (scheduler_runs.trigger).
const (
	TriggerInterval     = "interval"
	TriggerNodeChange   = "node_change"
	TriggerTargetChange = "target_change"
	TriggerPlanChange   = "plan_change"
	TriggerManual       = "manual"
	TriggerIncident     = "incident"
)

const (
	// advisoryLockKey serializes runs across controller instances ("NPSCHED").
	advisoryLockKey int64 = 0x4e505343484544
	// triggerDebounce collects triggers that arrive in a burst (a batch of
	// node heartbeats, a catalog load) into one run.
	triggerDebounce = 2 * time.Second
	// inactiveRetention is how long a deactivated assignment row is kept, so
	// that results that still arrive for its task ID can be attributed.
	inactiveRetention = 30 * 24 * time.Hour
	// staleRunAfter marks a run that never finished (controller crash) as failed.
	staleRunAfter = time.Hour
	// statusNodeLoad is how many nodes Status reports, most loaded first.
	statusNodeLoad = 100
	statusLastRuns = 20
)

// Service loads the planner's input, runs it and applies the result.
type Service struct {
	pool    *pgxpool.Pool
	ch      driver.Conn
	log     *slog.Logger
	now     func() time.Time
	prepare func(ctx context.Context) error

	runMu sync.Mutex // one run at a time in this process

	mu      sync.Mutex
	reasons map[string]struct{}
	wake    chan struct{}
}

// New creates the service. It does not start anything: call Run for the loop
// or RunOnce for a single run.
func New(deps Deps) *Service {
	s := &Service{pool: deps.Pool, ch: deps.ClickHouse, log: deps.Logger, now: deps.Now, prepare: deps.Prepare,
		reasons: map[string]struct{}{}, wake: make(chan struct{}, 1)}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// RunResult describes one run.
type RunResult struct {
	RunID   string `json:"run_id,omitempty"`
	Trigger string `json:"trigger"`
	// Skipped is empty for a run that planned. Otherwise: "disabled"
	// (scheduler.enabled is false), "emergency_stop", "busy" (a run is in
	// progress in this process) or "locked" (another controller holds the
	// lock). Only Run skips for the last two; RunOnce waits.
	Skipped       string        `json:"skipped,omitempty"`
	Stats         Stats         `json:"stats"`
	Warnings      []string      `json:"warnings"`
	AffectedNodes []string      `json:"affected_nodes"`
	Duration      time.Duration `json:"duration_ns"`
}

// runStats is what scheduler_runs.stats holds.
type runStats struct {
	Stats
	Warnings    []string         `json:"warnings,omitempty"`
	RateLimited []RateLimitEvent `json:"rate_limited_events,omitempty"`
	NodeLoad    []NodeLoad       `json:"node_load,omitempty"`
	LoadMs      int64            `json:"load_ms"`
	PlanMs      int64            `json:"plan_ms"`
	ApplyMs     int64            `json:"apply_ms"`
	Written     int64            `json:"rows_written"`
	Deactivated int64            `json:"rows_deactivated"`
	Latency     int              `json:"latency_signals"`
}

// NodeLoad is one entry of SchedulerStatus.node_load.
type NodeLoad struct {
	NodeID         string  `json:"node_id"`
	Name           string  `json:"name"`
	Assignments    int     `json:"assignments"`
	RequestsPerMin float64 `json:"requests_per_min"`
	BudgetUsed     float64 `json:"budget_used"`
}

// Trigger asks for a run soon. It never blocks. Several triggers within a
// short time lead to one run. reason is one of the Trigger constants.
func (s *Service) Trigger(reason string) {
	if reason == "" {
		reason = TriggerManual
	}
	s.mu.Lock()
	s.reasons[reason] = struct{}{}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// intervalTrigger is the trigger of a run at start or after the interval.
// Triggers that arrived before it are served by it and named with it.
func (s *Service) intervalTrigger() string {
	select {
	case <-s.wake:
	default:
	}
	if r := s.takeReasons(); r != "" {
		return TriggerInterval + "," + r
	}
	return TriggerInterval
}

// takeReasons returns the pending trigger reasons, joined, and clears them.
// It returns "" when there are none.
func (s *Service) takeReasons() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reasons) == 0 {
		return ""
	}
	list := make([]string, 0, len(s.reasons))
	for r := range s.reasons {
		list = append(list, r)
	}
	s.reasons = map[string]struct{}{}
	sort.Strings(list)
	return strings.Join(list, ",")
}

// Run is the run loop: one run at start, then one every scheduler.interval_sec
// and one shortly after every Trigger. It returns when ctx is cancelled. A
// failed run is logged and the loop goes on.
func (s *Service) Run(ctx context.Context) error {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	first := true
	for {
		var trigger string
		if first {
			first = false
			trigger = s.intervalTrigger()
		} else {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				trigger = s.intervalTrigger()
			case <-s.wake:
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(triggerDebounce):
				}
				if trigger = s.takeReasons(); trigger == "" {
					// An interval run already served these triggers.
					continue
				}
			}
		}
		res, err := s.run(ctx, trigger, false)
		switch {
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			s.log.Error("scheduler run failed", "trigger", trigger, "error", err)
		case res.Skipped != "":
			s.log.Debug("scheduler run skipped", "trigger", trigger, "reason", res.Skipped)
		default:
			s.log.Info("scheduler run finished", "run_id", res.RunID, "trigger", trigger,
				"assignments", res.Stats.Assignments, "added", res.Stats.Added, "removed", res.Stats.Removed,
				"changed", res.Stats.Changed, "nodes_affected", len(res.AffectedNodes), "duration_ms", res.Duration.Milliseconds())
		}
		if err := s.Housekeeping(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("scheduler housekeeping failed", "error", err)
		}
		interval := time.Duration(DefaultSettings().IntervalSec) * time.Second
		if set, _, err := loadSettings(ctx, s.pool); err == nil {
			interval = time.Duration(set.IntervalSec) * time.Second
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(interval)
	}
}

// RunOnce plans and applies once. If another run is in progress, here or in
// another controller instance, it waits for it and then runs.
func (s *Service) RunOnce(ctx context.Context, trigger string) (RunResult, error) {
	if trigger == "" {
		trigger = TriggerManual
	}
	return s.run(ctx, trigger, true)
}

func (s *Service) run(ctx context.Context, trigger string, wait bool) (res RunResult, err error) {
	res = RunResult{Trigger: trigger, Warnings: []string{}, AffectedNodes: []string{}}
	if wait {
		s.runMu.Lock()
	} else if !s.runMu.TryLock() {
		res.Skipped = "busy"
		return res, nil
	}
	defer s.runMu.Unlock()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("scheduler: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// The lock is held until the transaction ends: load, plan and apply of
	// two controllers never interleave.
	if wait {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockKey); err != nil {
			return res, fmt.Errorf("scheduler: lock: %w", err)
		}
	} else {
		var got bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, advisoryLockKey).Scan(&got); err != nil {
			return res, fmt.Errorf("scheduler: lock: %w", err)
		}
		if !got {
			res.Skipped = "locked"
			return res, nil
		}
	}
	started := s.now()
	wall := time.Now()

	if s.prepare != nil {
		if perr := s.prepare(ctx); perr != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			s.log.Warn("scheduler: preparing the run failed", "error", perr)
			res.Warnings = append(res.Warnings, "Preparing the run failed, it plans with the data as it is: "+perr.Error())
		}
	}

	set, problems, err := loadSettings(ctx, tx)
	if err != nil {
		return res, err
	}
	res.Warnings = append(res.Warnings, problems...)
	if !set.Enabled {
		res.Skipped = "disabled"
		return res, nil
	}

	res.RunID = newID()
	if _, err := s.pool.Exec(ctx, `INSERT INTO scheduler_runs (id, started_at, trigger, status) VALUES ($1::uuid, $2, $3, 'running')`,
		res.RunID, started, trigger); err != nil {
		return res, fmt.Errorf("scheduler: record run: %w", err)
	}
	stats := runStats{}
	defer func() {
		// The run row is finished in any case, also when ctx was cancelled.
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		stats.Stats, stats.Warnings = res.Stats, res.Warnings
		if len(stats.Warnings) > 50 {
			stats.Warnings = stats.Warnings[:50]
		}
		raw, _ := json.Marshal(stats)
		status, msg := "success", ""
		if err != nil {
			status, msg = "failed", err.Error()
		}
		if _, ferr := s.pool.Exec(fctx, `
UPDATE scheduler_runs SET finished_at = $2, status = $3, nodes_considered = $4, targets_considered = $5,
       assignments_total = $6, assignments_added = $7, assignments_removed = $8, rate_limited = $9, stats = $10, error = $11
WHERE id = $1::uuid`, res.RunID, s.now(), status, res.Stats.NodesConsidered, res.Stats.TargetsConsidered,
			res.Stats.Assignments, res.Stats.Added, res.Stats.Removed, res.Stats.RateLimited, raw, msg); ferr != nil {
			s.log.Error("scheduler: finishing the run row failed", "run_id", res.RunID, "error", ferr)
		}
	}()

	t0 := time.Now()
	in, err := loadInput(ctx, tx, set, started)
	if err != nil {
		return res, err
	}
	if s.ch != nil && !set.EmergencyStop {
		if lat, lerr := loadLatency(ctx, s.ch); lerr != nil {
			res.Warnings = append(res.Warnings, "The latency signal from ClickHouse was not available for this run.")
			s.log.Warn("scheduler: latency signal unavailable", "error", lerr)
		} else if len(lat) > 0 {
			in.LatencyMs = lat
			stats.Latency = len(lat)
		}
	}
	stats.LoadMs = time.Since(t0).Milliseconds()

	t0 = time.Now()
	out := Plan(in)
	stats.PlanMs = time.Since(t0).Milliseconds()
	res.Stats = out.Stats
	res.Warnings = append(res.Warnings, out.Warnings...)
	res.Skipped = out.Stats.Skipped
	stats.RateLimited = out.RateLimited
	if len(stats.RateLimited) > 100 {
		stats.RateLimited = stats.RateLimited[:100]
	}
	stats.NodeLoad = topNodeLoad(out.Nodes, statusNodeLoad)

	if out.Stats.Skipped == "" {
		t0 = time.Now()
		written, deactivated, bumped, aerr := applyDiff(ctx, tx, res.RunID, started, &out.Diff)
		if aerr != nil {
			err = aerr
			return res, err
		}
		stats.Written, stats.Deactivated = written, deactivated
		if bumped != nil {
			res.AffectedNodes = bumped
		}
		if err = tx.Commit(ctx); err != nil {
			err = fmt.Errorf("scheduler: commit: %w", err)
			return res, err
		}
		stats.ApplyMs = time.Since(t0).Milliseconds()
	}
	res.Duration = time.Since(wall)
	return res, nil
}

func topNodeLoad(nodes []NodeUsage, limit int) []NodeLoad {
	list := make([]NodeLoad, 0, len(nodes))
	for i := range nodes {
		u := &nodes[i]
		if u.Assignments == 0 {
			continue
		}
		list = append(list, NodeLoad{NodeID: u.NodeID, Name: u.Name, Assignments: u.Assignments, RequestsPerMin: u.RequestsPerMin, BudgetUsed: u.BudgetUsed})
	}
	sort.Slice(list, func(a, b int) bool {
		if list[a].BudgetUsed != list[b].BudgetUsed {
			return list[a].BudgetUsed > list[b].BudgetUsed
		}
		return list[a].NodeID < list[b].NodeID
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list
}

// Housekeeping expires one-off jobs and campaigns whose time is over, removes
// assignment rows that have been inactive for a long time and closes run rows
// of runs that never finished. Run calls it after every run.
func (s *Service) Housekeeping(ctx context.Context) error {
	now := s.now()
	var errs []error
	exec := func(what, sql string, args ...any) {
		if _, err := s.pool.Exec(ctx, sql, args...); err != nil {
			errs = append(errs, fmt.Errorf("scheduler: %s: %w", what, err))
		}
	}
	exec("expire jobs", `UPDATE measurement_jobs SET status = 'expired' WHERE status IN ('queued', 'leased') AND not_after < $1`, now)
	exec("start campaigns", `UPDATE measurement_campaigns SET status = 'running', updated_at = $1
WHERE status = 'scheduled' AND starts_at <= $1 AND ends_at > $1`, now)
	exec("close campaigns", `
UPDATE measurement_campaigns c
SET status = CASE WHEN EXISTS (SELECT 1 FROM measurement_jobs j WHERE j.campaign_id = c.id AND j.status = 'completed')
                  THEN 'completed' ELSE 'expired' END,
    updated_at = $1
WHERE c.status IN ('scheduled', 'running') AND c.ends_at <= $1`, now)
	exec("remove old inactive assignments", `DELETE FROM measurement_assignments WHERE NOT active AND updated_at < $1`, now.Add(-inactiveRetention))
	exec("close stale runs", `UPDATE scheduler_runs SET status = 'failed', finished_at = $1, error = 'run did not finish'
WHERE status = 'running' AND started_at < $2`, now, now.Add(-staleRunAfter))
	return errors.Join(errs...)
}

// LoadInput reads the planner's input as it is now. It is what the next run
// would plan with, without the optional latency signal.
func (s *Service) LoadInput(ctx context.Context) (Input, error) {
	set, _, err := loadSettings(ctx, s.pool)
	if err != nil {
		return Input{}, err
	}
	return loadInput(ctx, s.pool, set, s.now())
}

// Explain answers why a node measures a target, or why it does not. It plans
// the current state without writing anything.
func (s *Service) Explain(ctx context.Context, nodeID, targetID string) (Explanation, error) {
	in, err := s.LoadInput(ctx)
	if err != nil {
		return Explanation{}, err
	}
	return ExplainPair(in, nodeID, targetID), nil
}

// Simulate reports what a plan would cause if it were active now, without
// writing anything. See SimulatePlan.
func (s *Service) Simulate(ctx context.Context, draft MeasurementPlan) (PlanSimulation, error) {
	in, err := s.LoadInput(ctx)
	if err != nil {
		return PlanSimulation{}, err
	}
	return SimulatePlan(in, draft), nil
}

// SchedulerStatus is the SchedulerStatus shape of the API contract.
type SchedulerStatus struct {
	Enabled             bool               `json:"enabled"`
	EmergencyStop       bool               `json:"emergency_stop"`
	BucketShares        map[string]float64 `json:"bucket_shares"`
	LastRuns            []RunSummary       `json:"last_runs"`
	AssignmentsByBucket map[string]int     `json:"assignments_by_bucket"`
	AssignmentsByType   map[string]int     `json:"assignments_by_type"`
	// NodeLoad lists the most loaded nodes of the latest run that planned,
	// at most 100.
	NodeLoad []NodeLoad `json:"node_load"`
}

// RunSummary is one row of scheduler_runs.
type RunSummary struct {
	ID                 string     `json:"id"`
	StartedAt          time.Time  `json:"started_at"`
	FinishedAt         *time.Time `json:"finished_at"`
	Trigger            string     `json:"trigger"`
	Status             string     `json:"status"`
	NodesConsidered    int        `json:"nodes_considered"`
	TargetsConsidered  int        `json:"targets_considered"`
	AssignmentsTotal   int        `json:"assignments_total"`
	AssignmentsAdded   int        `json:"assignments_added"`
	AssignmentsRemoved int        `json:"assignments_removed"`
	RateLimited        int        `json:"rate_limited"`
}

// Status reports the scheduler's settings, its last runs and the current
// assignment set.
func (s *Service) Status(ctx context.Context) (SchedulerStatus, error) {
	set, _, err := loadSettings(ctx, s.pool)
	if err != nil {
		return SchedulerStatus{}, err
	}
	st := SchedulerStatus{
		Enabled: set.Enabled, EmergencyStop: set.EmergencyStop, BucketShares: set.BucketShares,
		LastRuns: []RunSummary{}, AssignmentsByBucket: map[string]int{}, AssignmentsByType: map[string]int{}, NodeLoad: []NodeLoad{},
	}
	for _, b := range Buckets {
		st.AssignmentsByBucket[b] = 0
	}

	rows, err := s.pool.Query(ctx, `
SELECT id::text, started_at, finished_at, trigger, status, nodes_considered, targets_considered,
       assignments_total, assignments_added, assignments_removed, rate_limited
FROM scheduler_runs ORDER BY started_at DESC, id DESC LIMIT $1`, statusLastRuns)
	if err != nil {
		return st, fmt.Errorf("scheduler: status: %w", err)
	}
	for rows.Next() {
		var r RunSummary
		if err := rows.Scan(&r.ID, &r.StartedAt, &r.FinishedAt, &r.Trigger, &r.Status, &r.NodesConsidered, &r.TargetsConsidered,
			&r.AssignmentsTotal, &r.AssignmentsAdded, &r.AssignmentsRemoved, &r.RateLimited); err != nil {
			rows.Close()
			return st, fmt.Errorf("scheduler: status: %w", err)
		}
		st.LastRuns = append(st.LastRuns, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, fmt.Errorf("scheduler: status: %w", err)
	}

	rows, err = s.pool.Query(ctx, `SELECT bucket, measurement_type, count(*) FROM measurement_assignments WHERE active GROUP BY bucket, measurement_type`)
	if err != nil {
		return st, fmt.Errorf("scheduler: status: %w", err)
	}
	for rows.Next() {
		var bucket, typ string
		var n int
		if err := rows.Scan(&bucket, &typ, &n); err != nil {
			rows.Close()
			return st, fmt.Errorf("scheduler: status: %w", err)
		}
		st.AssignmentsByBucket[bucket] += n
		st.AssignmentsByType[typ] += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, fmt.Errorf("scheduler: status: %w", err)
	}

	var raw []byte
	err = s.pool.QueryRow(ctx, `
SELECT stats -> 'node_load' FROM scheduler_runs
WHERE status = 'success' AND stats ? 'node_load'
ORDER BY started_at DESC, id DESC LIMIT 1`).Scan(&raw)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return st, fmt.Errorf("scheduler: status: %w", err)
	default:
		_ = json.Unmarshal(raw, &st.NodeLoad)
		if st.NodeLoad == nil {
			st.NodeLoad = []NodeLoad{}
		}
	}
	return st, nil
}
