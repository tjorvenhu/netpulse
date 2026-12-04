package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

func TestJudgeScheduler(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ok := health.Run{At: now.Add(-time.Minute), SuccessAt: now.Add(-time.Minute)}
	on := DefaultSettings()
	stopped, off := on, on
	stopped.EmergencyStop = true
	off.Enabled = false
	cases := []struct {
		name  string
		set   Settings
		run   health.Run
		state health.State
	}{
		{"healthy", on, ok, health.StateOK},
		{"no run yet", on, health.Run{}, health.StateUnknown},
		{"last run failed", on, health.Run{At: now.Add(-time.Minute), SuccessAt: now.Add(-time.Hour), Error: "boom"}, health.StateFailing},
		{"late", on, health.Run{At: now.Add(-16 * time.Minute), SuccessAt: now.Add(-16 * time.Minute)}, health.StateDegraded},
		{"emergency stop", stopped, ok, health.StateDegraded},
		{"switched off", off, ok, health.StateDegraded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := judgeScheduler(c.set, c.run, 10, now); got.State != c.state || got.Metrics["interval_sec"] != 300 {
				t.Fatalf("got %+v, want %s", got, c.state)
			}
		})
	}
}

// Health reads the runs any process wrote.
func TestSchedulerHealth(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 4, Countries: 2, ASNs: 2, Targets: 3, Seed: 5})
	ctx := context.Background()
	svc := New(Deps{Pool: w.pool, Now: w.clock.Now})
	if got := svc.Health(ctx); got.State != health.StateUnknown {
		t.Fatalf("before the first run: %+v", got)
	}
	if _, err := svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	if got := svc.Health(ctx); got.State != health.StateOK || got.Metrics["assignments_total"] == 0 {
		t.Fatalf("after a run: %+v", got)
	}
	if _, err := w.pool.Exec(ctx, `INSERT INTO scheduler_runs (id, started_at, finished_at, status, error)
		VALUES (gen_random_uuid(), $1, $1, 'failed', 'planner crashed')`, w.clock.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := svc.Health(ctx); got.State != health.StateFailing || got.Detail != "last run failed: planner crashed" {
		t.Fatalf("after a failed run: %+v", got)
	}
}
