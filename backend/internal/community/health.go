package community

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Health reports the recomputation from community_runs: every API process
// tries to recompute, one gets the lock, and all of them report its runs.
func (s *Service) Health(ctx context.Context) health.Status {
	interval := time.Duration(defaultSettings().RecomputeIntervalSec) * time.Second
	if st, err := s.loadSettings(ctx); err == nil {
		interval = time.Duration(st.RecomputeIntervalSec) * time.Second
	}
	var (
		run       health.Run
		status    string
		successAt *time.Time
	)
	err := s.pool.QueryRow(ctx, `SELECT r.started_at, r.status, r.error,
			(SELECT max(started_at) FROM community_runs WHERE status = 'success')
		FROM community_runs r ORDER BY r.started_at DESC, r.id DESC LIMIT 1`).Scan(&run.At, &status, &run.Error, &successAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return health.Status{State: health.StateUnknown, Detail: "runs not readable"}
	}
	if successAt != nil {
		run.SuccessAt = *successAt
	}
	if status != "failed" {
		run.Error = ""
	}
	run.Running = s.Status().Running
	st := health.JudgeRun(run, interval, s.now())
	st.Metrics["interval_sec"] = interval.Seconds()
	return st
}
