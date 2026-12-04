package community

import (
	"context"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Health judges the runs in community_runs, whichever process wrote them.
func TestCommunityHealth(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if got := w.svc.Health(ctx); got.State != health.StateUnknown {
		t.Fatalf("before the first run: %+v", got)
	}
	if err := w.svc.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.svc.Health(ctx); got.State != health.StateOK || got.Metrics["interval_sec"] != 900 {
		t.Fatalf("after a run: %+v", got)
	}
	if _, err := w.pool.Exec(ctx, `INSERT INTO community_runs (id, started_at, finished_at, status, error)
		VALUES (gen_random_uuid(), $1, $1, 'failed', 'clickhouse gone')`, w.clock.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := w.svc.Health(ctx); got.State != health.StateFailing || got.Detail != "last run failed: clickhouse gone" {
		t.Fatalf("after a failed run: %+v", got)
	}
	if _, err := w.pool.Exec(ctx, `DELETE FROM community_runs WHERE status = 'failed'`); err != nil {
		t.Fatal(err)
	}
	w.clock.mu.Lock()
	w.clock.t = w.clock.t.Add(time.Hour)
	w.clock.mu.Unlock()
	if got := w.svc.Health(ctx); got.State != health.StateDegraded {
		t.Fatalf("an hour without a run: %+v", got)
	}
}
