package health

import (
	"context"
	"testing"
	"time"
)

func TestRegistry(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r := NewRegistry(func() time.Time { return at })
	if got := r.Snapshot(context.Background()); len(got) != 0 || Worst(got) != StateOK {
		t.Fatalf("empty registry: %+v", got)
	}

	r.Register("scheduler", func(context.Context) Status {
		return Status{State: StateOK, Metrics: map[string]float64{"last_run_seconds": 3}}
	})
	r.Register("ingest", func(context.Context) Status {
		return Status{State: StateDegraded, Detail: "results are written with delay"}
	})
	r.Register("silent", func(context.Context) Status { return Status{} })
	r.Register("broken", func(context.Context) Status { panic("boom") })

	got := r.Snapshot(context.Background())
	if len(got) != 4 {
		t.Fatalf("%d statuses, want 4", len(got))
	}
	want := []struct {
		name  string
		state State
	}{{"broken", StateFailing}, {"ingest", StateDegraded}, {"scheduler", StateOK}, {"silent", StateUnknown}}
	for i, w := range want {
		if got[i].Name != w.name || got[i].State != w.state || !got[i].CheckedAt.Equal(at) {
			t.Errorf("status %d = %+v, want %s %s", i, got[i], w.name, w.state)
		}
	}
	if got[2].Metrics["last_run_seconds"] != 3 || got[1].Detail == "" {
		t.Fatalf("metrics or detail lost: %+v", got)
	}
	if Worst(got) != StateFailing {
		t.Fatalf("worst = %s, want failing", Worst(got))
	}

	r.Unregister("broken")
	if w := Worst(r.Snapshot(context.Background())); w != StateDegraded {
		t.Fatalf("worst = %s, want degraded", w)
	}
	// Replacing a check, and an unknown state alone does not lower the result.
	r.Register("ingest", func(context.Context) Status { return Status{State: StateOK} })
	if w := Worst(r.Snapshot(context.Background())); w != StateOK {
		t.Fatalf("worst = %s, want ok", w)
	}
}
