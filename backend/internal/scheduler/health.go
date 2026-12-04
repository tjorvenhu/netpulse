package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Health reports the scheduler from scheduler_runs and its settings, so any
// process can judge the runs of the process that holds the lock.
func (s *Service) Health(ctx context.Context) health.Status {
	set, _, err := loadSettings(ctx, s.pool)
	if err != nil {
		return health.Status{State: health.StateUnknown, Detail: "settings not readable"}
	}
	var (
		run       health.Run
		status    string
		successAt *time.Time
		assigned  int
	)
	err = s.pool.QueryRow(ctx, `SELECT r.started_at, r.status, r.error, r.assignments_total,
			(SELECT max(started_at) FROM scheduler_runs WHERE status = 'success')
		FROM scheduler_runs r ORDER BY r.started_at DESC, r.id DESC LIMIT 1`).
		Scan(&run.At, &status, &run.Error, &assigned, &successAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return health.Status{State: health.StateUnknown, Detail: "runs not readable"}
	}
	if successAt != nil {
		run.SuccessAt = *successAt
	}
	run.Running = status == "running"
	if status != "failed" {
		run.Error = ""
	}
	return judgeScheduler(set, run, assigned, s.now())
}

func judgeScheduler(set Settings, run health.Run, assigned int, now time.Time) health.Status {
	st := health.JudgeRun(run, time.Duration(set.IntervalSec)*time.Second, now)
	st.Metrics["interval_sec"] = float64(set.IntervalSec)
	if !run.At.IsZero() {
		st.Metrics["assignments_total"] = float64(assigned)
	}
	// Both are decisions of an operator, but no node measures while they
	// hold, which the page must show.
	switch {
	case set.EmergencyStop:
		st.State, st.Detail = health.StateDegraded, "emergency stop is active, every node has a stopped plan"
	case !set.Enabled:
		st.State, st.Detail = health.StateDegraded, "the scheduler is switched off (scheduler.enabled)"
	}
	return st
}
