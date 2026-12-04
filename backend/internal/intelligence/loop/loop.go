// Package loop runs the periodic passes of the intelligence and incident
// engines. A pass is single-flight across all server processes: it runs only
// while the process holds a PostgreSQL advisory lock. The state of the loop
// (last run, duration, items, errors) is kept in memory for Status() and
// written to intelligence_loop_state so that the operations UI of any process
// can show it.
package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Advisory lock keys of the loops.
const (
	LockDetector  int64 = 0x4e505f444554 // "NP_DET"
	LockBaselines int64 = 0x4e505f42534c // "NP_BSL"
	LockIncidents int64 = 0x4e505f494e43 // "NP_INC"
	LockTrust     int64 = 0x4e505f545253 // "NP_TRS"
)

// Status is the state of one loop.
type Status struct {
	Name          string         `json:"name"`
	Instance      string         `json:"instance"`
	Running       bool           `json:"running"`
	LastRunAt     time.Time      `json:"last_run_at"`
	LastSuccessAt time.Time      `json:"last_success_at"`
	LastDuration  time.Duration  `json:"last_duration_ns"`
	Items         int            `json:"items"` // items evaluated in the last run
	Runs          uint64         `json:"runs"`
	Errors        uint64         `json:"errors"`
	SkippedLocked uint64         `json:"skipped_locked"` // passes skipped because another process held the lock
	LastError     string         `json:"last_error"`
	Details       map[string]any `json:"details,omitempty"` // loop specific, e.g. series evaluated, queries issued
}

// Result is what a pass reports.
type Result struct {
	Items   int
	Details map[string]any
}

// Runner runs one loop.
type Runner struct {
	Name     string
	LockKey  int64
	Pool     *pgxpool.Pool
	Logger   *slog.Logger
	Now      func() time.Time
	Instance string
	// Interval is read before every wait, so a changed setting takes effect
	// without a restart.
	Interval func() time.Duration
	Pass     func(ctx context.Context) (Result, error)

	mu     sync.Mutex
	flight sync.Mutex
	status Status
}

// Status returns a copy of the loop state.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.status
	s.Name, s.Instance = r.Name, r.Instance
	if r.status.Details != nil {
		s.Details = make(map[string]any, len(r.status.Details))
		for k, v := range r.status.Details {
			s.Details[k] = v
		}
	}
	return s
}

// Run calls RunOnce every Interval until ctx is done. Errors of a pass are
// logged and counted, they do not stop the loop.
func (r *Runner) Run(ctx context.Context) error {
	for {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.Logger.Error("loop pass failed", "loop", r.Name, "error", err)
		}
		wait := r.Interval()
		if wait <= 0 {
			wait = time.Minute
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// RunOnce runs one pass if the advisory lock is free. ran is false when
// another process (or another goroutine of this one) is in a pass.
func (r *Runner) RunOnce(ctx context.Context) (ran bool, err error) {
	if !r.flight.TryLock() {
		r.skipped()
		return false, nil
	}
	defer r.flight.Unlock()

	conn, err := r.Pool.Acquire(ctx)
	if err != nil {
		return false, r.finish(ctx, r.Now(), 0, Result{}, fmt.Errorf("%s: acquire lock connection: %w", r.Name, err))
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", r.LockKey).Scan(&locked); err != nil {
		return false, r.finish(ctx, r.Now(), 0, Result{}, fmt.Errorf("%s: advisory lock: %w", r.Name, err))
	}
	if !locked {
		r.skipped()
		return false, nil
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", r.LockKey) //nolint:errcheck

	r.mu.Lock()
	r.status.Running = true
	r.mu.Unlock()

	startedAt := r.Now()
	wall := time.Now()
	res, err := r.Pass(ctx)
	return true, r.finish(ctx, startedAt, time.Since(wall), res, err)
}

func (r *Runner) skipped() {
	r.mu.Lock()
	r.status.SkippedLocked++
	r.mu.Unlock()
}

func (r *Runner) finish(ctx context.Context, startedAt time.Time, took time.Duration, res Result, err error) error {
	r.mu.Lock()
	r.status.Running = false
	r.status.Runs++
	r.status.LastRunAt = startedAt
	r.status.LastDuration = took
	r.status.Items = res.Items
	r.status.Details = res.Details
	if err != nil {
		r.status.Errors++
		r.status.LastError = err.Error()
	} else {
		r.status.LastSuccessAt = startedAt
		r.status.LastError = ""
	}
	s := r.status
	r.mu.Unlock()

	details, jerr := json.Marshal(res.Details)
	if jerr != nil || res.Details == nil {
		details = []byte("{}")
	}
	var lastSuccess *time.Time
	if !s.LastSuccessAt.IsZero() {
		lastSuccess = &s.LastSuccessAt
	}
	_, werr := r.Pool.Exec(context.WithoutCancel(ctx), `
		INSERT INTO intelligence_loop_state (name, instance, last_run_at, last_success_at, duration_ms, items, errors, last_error, details, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $3)
		ON CONFLICT (name) DO UPDATE SET instance = EXCLUDED.instance, last_run_at = EXCLUDED.last_run_at,
			last_success_at = COALESCE(EXCLUDED.last_success_at, intelligence_loop_state.last_success_at),
			duration_ms = EXCLUDED.duration_ms, items = EXCLUDED.items,
			errors = intelligence_loop_state.errors + $10, last_error = EXCLUDED.last_error,
			details = EXCLUDED.details, updated_at = EXCLUDED.updated_at`,
		r.Name, r.Instance, startedAt, lastSuccess, int(took.Milliseconds()), res.Items, s.Errors, s.LastError, details, boolToInt(err != nil))
	if werr != nil && r.Logger != nil {
		r.Logger.Warn("loop state not written", "loop", r.Name, "error", werr)
	}
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
