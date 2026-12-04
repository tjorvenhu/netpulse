package problems

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// Several processes raise and end the same problem at the same moment:
// exactly one of them opens it and exactly one closes it.
func TestOpenAndResolveOnce(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	var opened atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := Open(ctx, pool, KindInstanceSilent, "host-a:1", at, map[string]any{"last_report_at": at.Add(-5 * time.Minute)})
			if err != nil {
				t.Error(err)
			}
			if ok {
				opened.Add(1)
			}
		}()
	}
	wg.Wait()
	if opened.Load() != 1 {
		t.Fatalf("opened %d times, want 1", opened.Load())
	}
	p, found, err := Current(ctx, pool, KindInstanceSilent, "host-a:1")
	if err != nil || !found || !p.Open() || !p.OpenedAt.Equal(at) {
		t.Fatalf("current %+v %v %v", p, found, err)
	}
	// Another subject is another problem.
	if _, ok, err := Open(ctx, pool, KindInstanceSilent, "host-b:1", at, nil); err != nil || !ok {
		t.Fatalf("second subject: %v %v", ok, err)
	}
	if err := Update(ctx, pool, p.ID, at.Add(time.Minute), map[string]any{"components": []string{"ingest"}}); err != nil {
		t.Fatal(err)
	}

	var resolved atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := Resolve(ctx, pool, p.ID, at.Add(2*time.Minute), Recovered, map[string]any{"back_at": "x"})
			if err != nil {
				t.Error(err)
			}
			if ok {
				resolved.Add(1)
			}
		}()
	}
	wg.Wait()
	if resolved.Load() != 1 {
		t.Fatalf("resolved %d times, want 1", resolved.Load())
	}
	open, err := OpenOf(ctx, pool, KindInstanceSilent)
	if err != nil || len(open) != 1 || open[0].Subject != "host-b:1" {
		t.Fatalf("open after resolve: %+v %v", open, err)
	}
	all, err := Since(ctx, pool, at, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("since: %+v %v", all, err)
	}
	for _, q := range all {
		if q.ID == p.ID {
			if q.Resolution != Recovered || q.ResolvedAt == nil || q.Details["back_at"] != "x" || q.Details["components"] == nil || q.Details["last_report_at"] == nil {
				t.Errorf("resolved row %+v", q)
			}
		}
	}

	// The same subject can be raised again once the first one ended.
	if again, ok, err := Open(ctx, pool, KindInstanceSilent, "host-a:1", at.Add(time.Hour), nil); err != nil || !ok || again.ID == p.ID {
		t.Fatalf("raise again: %v %v", ok, err)
	}
	// A resolution before the opening is clamped to the opening.
	q, _, _ := Current(ctx, pool, KindInstanceSilent, "host-b:1")
	if r, ok, err := Resolve(ctx, pool, q.ID, at.Add(-time.Hour), Retired, nil); err != nil || !ok || !r.ResolvedAt.Equal(at) {
		t.Fatalf("clamped: %+v %v %v", r, ok, err)
	}
	if n, err := Prune(ctx, pool, at.Add(3*time.Minute)); err != nil || n != 2 {
		t.Fatalf("prune: %d %v", n, err)
	}
}

func TestNumber(t *testing.T) {
	p := Problem{Details: map[string]any{"a": float64(3), "b": 4, "c": "x"}}
	for k, want := range map[string]float64{"a": 3, "b": 4, "c": 0, "missing": 0} {
		if got := p.Number(k); got != want {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
}
