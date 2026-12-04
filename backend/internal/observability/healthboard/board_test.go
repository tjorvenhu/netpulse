package healthboard

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestMerge(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st := func(name string, state health.State, detail string) health.Status {
		return health.Status{Name: name, State: state, Detail: detail, CheckedAt: now, Metrics: map[string]float64{"x": 1}}
	}
	rep := func(instance string, s health.Status, age time.Duration) Report {
		s.CheckedAt = now.Add(-age)
		return Report{Instance: instance, Status: s}
	}
	type want struct {
		name, detail string
		state        health.State
		instances    float64
	}
	cases := []struct {
		name   string
		local  []health.Status
		remote []Report
		want   []want
	}{
		{"local only", []health.Status{st("ingest", health.StateOK, "")}, nil,
			[]want{{"ingest", "", health.StateOK, 0}}},
		{"a role of another process", []health.Status{st("ingest", health.StateOK, "")},
			[]Report{rep("b", st("routing", health.StateDegraded, "not connected"), 10*time.Second)},
			[]want{{"ingest", "", health.StateOK, 0}, {"routing", "not connected", health.StateDegraded, 0}}},
		{"worst of two processes", []health.Status{st("nats", health.StateOK, "")},
			[]Report{rep("b", st("nats", health.StateFailing, "NATS JetStream does not answer"), 10*time.Second)},
			[]want{{"nats", "b: NATS JetStream does not answer", health.StateFailing, 2}}},
		{"own check wins a tie", []health.Status{st("geoip", health.StateDegraded, "mine")},
			[]Report{rep("b", st("geoip", health.StateDegraded, "theirs"), time.Second)},
			[]want{{"geoip", "a: mine", health.StateDegraded, 2}}},
		{"stale report alone", nil,
			[]Report{rep("b", st("routing", health.StateOK, ""), 5*time.Minute), rep("c", st("routing", health.StateOK, ""), 10*time.Minute)},
			[]want{{"routing", "no report from b since 2026-03-01T11:55:00Z", health.StateUnknown, 0}}},
		{"stale report next to a fresh one", nil,
			[]Report{rep("b", st("routing", health.StateFailing, "old"), 5*time.Minute), rep("c", st("routing", health.StateOK, ""), time.Second)},
			[]want{{"routing", "", health.StateOK, 0}}},
		{"own rows from the table are ignored", []health.Status{st("ingest", health.StateOK, "")},
			[]Report{rep("a", st("ingest", health.StateFailing, "old self"), time.Second)},
			[]want{{"ingest", "", health.StateOK, 0}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Merge("a", c.local, c.remote, now, 90*time.Second)
			if len(got) != len(c.want) {
				t.Fatalf("got %+v", got)
			}
			for i, w := range c.want {
				g := got[i]
				if g.Name != w.name || g.State != w.state || g.Detail != w.detail || g.Metrics["instances"] != w.instances {
					t.Fatalf("component %d = %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

// Two processes see each other's checks; a stopped process removes its rows.
func TestBoard(t *testing.T) {
	pool := testdb.Postgres(t)
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { return now }
	regA, regB := health.NewRegistry(clock), health.NewRegistry(clock)
	regA.Register("ingest", func(context.Context) health.Status { return health.Status{State: health.StateOK} })
	regB.Register("routing", func(context.Context) health.Status {
		return health.Status{State: health.StateDegraded, Detail: "not connected", Metrics: map[string]float64{"reconnects": 3}}
	})
	regB.Register("gone", func(context.Context) health.Status { return health.Status{State: health.StateOK} })
	a := New(Deps{Pool: pool, Registry: regA, Now: clock, Instance: "a"}, Config{})
	b := New(Deps{Pool: pool, Registry: regB, Now: clock, Instance: "b"}, Config{Interval: time.Hour})
	ctx := context.Background()

	if err := b.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	regB.Unregister("gone")
	if err := b.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := a.Components(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "ingest" || got[1].Name != "routing" || got[1].State != health.StateDegraded ||
		got[1].Metrics["reconnects"] != 3 || !got[1].CheckedAt.Equal(now) {
		t.Fatalf("components seen by a: %+v", got)
	}

	// Reports older than Forget are deleted by any process that publishes.
	if _, err := pool.Exec(ctx, `INSERT INTO component_health (instance, component, state, checked_at) VALUES ('dead', 'ingest', 'ok', $1)`,
		now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM component_health WHERE instance = 'dead'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("old report kept: %d %v", n, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- b.Run(runCtx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM component_health WHERE instance = 'b'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM component_health WHERE instance = 'b'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows of a stopped process: %d %v", n, err)
	}
}
