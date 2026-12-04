package discovery

import (
	"context"
	"testing"
	"time"

	obshealth "github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestJudgeSources(t *testing.T) {
	src := func(id, h string, enabled bool) SourceStatus {
		return SourceStatus{ID: id, Health: h, Enabled: enabled, Implemented: true}
	}
	cases := []struct {
		name    string
		sources []SourceStatus
		state   obshealth.State
		detail  string
	}{
		{"none enabled", []SourceStatus{src("a", "disabled", false)}, obshealth.StateOK, ""},
		{"all ok", []SourceStatus{src("a", "ok", true), src("b", "unknown", true)}, obshealth.StateOK, ""},
		{"one degraded", []SourceStatus{src("a", "ok", true), src("b", "degraded", true)}, obshealth.StateDegraded,
			"sources with errors in their last sync: b"},
		{"one failing", []SourceStatus{src("a", "failing", true), src("b", "degraded", true)}, obshealth.StateDegraded, "failing sources: a"},
		{"all failing", []SourceStatus{src("a", "failing", true), src("b", "failing", true), src("c", "failing", false)}, obshealth.StateFailing,
			"every enabled source fails: a, b"},
		{"not implemented", []SourceStatus{{ID: "x", Health: "failing", Enabled: true}}, obshealth.StateOK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := judgeSources(c.sources); got.State != c.state || got.Detail != c.detail {
				t.Fatalf("got %s %q, want %s %q", got.State, got.Detail, c.state, c.detail)
			}
		})
	}
}

func TestDiscoveryHealth(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	c := fake("src", true)
	c.sync = func(context.Context, *SyncContext) (SyncStats, error) { return SyncStats{Seen: 1}, nil }
	r := testRunner(t, pool, clock, nil, c)
	ctx := context.Background()
	clock.Advance(time.Minute)
	if _, err := r.SyncNow(ctx, "src"); err != nil {
		t.Fatal(err)
	}
	if got := r.Health(ctx); got.State != obshealth.StateOK || got.Metrics["sources_ok"] != 1 {
		t.Fatalf("after a sync: %+v", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE external_sources SET health = 'failing' WHERE id = 'src'`); err != nil {
		t.Fatal(err)
	}
	if got := r.Health(ctx); got.State != obshealth.StateFailing {
		t.Fatalf("failing source: %+v", got)
	}
}
