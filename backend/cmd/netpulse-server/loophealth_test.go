package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// A loop is judged by the state the holder of the lock stored, also in a
// process that never ran a pass.
func TestLoopHealth(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	interval := func() time.Duration { return time.Minute }
	stored := func(s loop.Stored, found bool, err error) func(context.Context) (loop.Stored, bool, error) {
		return func(context.Context) (loop.Stored, bool, error) { return s, found, err }
	}
	recent := loop.Stored{LastRunAt: now.Add(-30 * time.Second), LastSuccessAt: now.Add(-30 * time.Second), Items: 12,
		Details: map[string]any{"open_anomalies": 3.0}}
	paused := recent
	paused.Details = map[string]any{"paused": true}
	failed := loop.Stored{LastRunAt: now.Add(-30 * time.Second), LastSuccessAt: now.Add(-time.Hour), LastError: "clickhouse gone"}
	idle := loop.Status{SkippedLocked: 4}
	ranHere := loop.Status{Runs: 1, LastRunAt: now.Add(-10 * time.Second), LastSuccessAt: now.Add(-10 * time.Second)}
	cases := []struct {
		name   string
		local  loop.Status
		stored func(context.Context) (loop.Stored, bool, error)
		state  health.State
		detail string
	}{
		{"another process runs it", idle, stored(recent, true, nil), health.StateOK, ""},
		{"another process failed", idle, stored(failed, true, nil), health.StateFailing, "last run failed: clickhouse gone"},
		{"another process stopped", idle, stored(loop.Stored{LastRunAt: now.Add(-time.Hour), LastSuccessAt: now.Add(-time.Hour)}, true, nil),
			health.StateDegraded, "no successful run for more than three intervals"},
		{"paused detectors", idle, stored(paused, true, nil), health.StateDegraded, "detectors paused by a platform problem"},
		{"nobody finished a pass", idle, stored(loop.Stored{}, false, nil), health.StateUnknown,
			"another process holds the lock and has not finished a pass yet"},
		{"table not readable", ranHere, stored(loop.Stored{}, false, errors.New("down")), health.StateOK, ""},
		{"fresh process", loop.Status{}, stored(loop.Stored{}, false, nil), health.StateUnknown, "no run yet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := loopHealth(func() time.Time { return now }, func() loop.Status { return c.local }, interval, c.stored)(context.Background())
			if got.State != c.state || got.Detail != c.detail {
				t.Fatalf("got %s %q, want %s %q", got.State, got.Detail, c.state, c.detail)
			}
			if got.Metrics["skipped_locked"] != float64(c.local.SkippedLocked) {
				t.Fatalf("metrics %v", got.Metrics)
			}
		})
	}
	got := loopHealth(func() time.Time { return now }, func() loop.Status { return idle }, interval, stored(recent, true, nil))(context.Background())
	if got.Metrics["items"] != 12 || got.Metrics["open_anomalies"] != 3 {
		t.Fatalf("stored metrics: %v", got.Metrics)
	}
}
