package healthboard

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/problems"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestDecideInstances(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	const silent, stale = 5 * time.Minute, 90 * time.Second
	rep := func(name string, age time.Duration) instanceReport {
		return instanceReport{Name: name, LastReport: now.Add(-age)}
	}
	open := func(name string, lastAge time.Duration) problems.Problem {
		return problems.Problem{Subject: name, Details: map[string]any{"last_report_at": now.Add(-lastAge).Format(time.RFC3339Nano)}}
	}
	cases := []struct {
		name    string
		reports []instanceReport
		open    []problems.Problem
		raise   string
		back    string
	}{
		{"fresh process", []instanceReport{rep("a", 10 * time.Second)}, nil, "", ""},
		{"late, not yet silent", []instanceReport{rep("a", 4 * time.Minute)}, nil, "", ""},
		{"silent", []instanceReport{rep("a", 10 * time.Second), rep("b", 6 * time.Minute)}, nil, "b", ""},
		{"silent and already announced", []instanceReport{rep("b", 20 * time.Minute)}, []problems.Problem{open("b", 20 * time.Minute)}, "", ""},
		{"reports again", []instanceReport{rep("b", 5 * time.Second)}, []problems.Problem{open("b", 20 * time.Minute)}, "", "b"},
		// One late report written after the announcement is not a comeback.
		{"one stale report after the announcement", []instanceReport{rep("b", 3 * time.Minute)}, []problems.Problem{open("b", 20 * time.Minute)}, "", ""},
		{"reports deleted, problem stays", nil, []problems.Problem{open("b", 30 * time.Hour)}, "", ""},
		{"several", []instanceReport{rep("a", 7 * time.Minute), rep("b", time.Second), rep("c", 8 * time.Minute)},
			[]problems.Problem{open("b", time.Hour), open("c", 8 * time.Minute)}, "a", "b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raise, back := decideInstances(c.reports, c.open, now, silent, stale)
			var r, b []string
			for _, x := range raise {
				r = append(r, x.Name)
			}
			for _, x := range back {
				b = append(b, x.problem.Subject)
			}
			if strings.Join(r, ",") != c.raise || strings.Join(b, ",") != c.back {
				t.Errorf("raise %v back %v, want %q %q", r, b, c.raise, c.back)
			}
		})
	}
}

type instanceRecorder struct {
	mu     sync.Mutex
	events []InstanceEvent
}

func (r *instanceRecorder) Publish(_ context.Context, subject string, v any) error {
	if subject != SubjectInstance {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, v.(InstanceEvent))
	return nil
}

func (r *instanceRecorder) actions() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, ev := range r.events {
		out = append(out, ev.Action+" "+ev.Instance)
	}
	return strings.Join(out, ", ")
}

// Two processes watch a third. It falls silent, is announced once, reports
// again, falls silent again and is retired by an operator.
func TestCheckInstances(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	var mu sync.Mutex
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }

	rec := &instanceRecorder{}
	reg := func(name string) *health.Registry {
		r := health.NewRegistry(clock)
		r.Register(name, func(context.Context) health.Status { return health.Status{State: health.StateOK} })
		return r
	}
	a := New(Deps{Pool: pool, Registry: reg("api"), Now: clock, Instance: "a:1", Events: rec}, Config{})
	b := New(Deps{Pool: pool, Registry: reg("scheduler"), Now: clock, Instance: "b:1", Events: rec}, Config{})
	c := New(Deps{Pool: pool, Registry: reg("ingest"), Now: clock, Instance: "c:1", Events: rec}, Config{})
	report := func(boards ...*Board) {
		t.Helper()
		for _, x := range boards {
			if err := x.Publish(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func() {
		t.Helper()
		var wg sync.WaitGroup
		for _, x := range []*Board{a, b} {
			wg.Add(1)
			go func(x *Board) {
				defer wg.Done()
				if err := x.CheckInstances(ctx); err != nil {
					t.Error(err)
				}
			}(x)
		}
		wg.Wait()
	}

	report(a, b, c)
	// Right after the start nobody is judged.
	advance(4 * time.Minute)
	report(a, b)
	check()
	if got := rec.actions(); got != "" {
		t.Fatalf("judged before SilentAfter: %s", got)
	}
	advance(2 * time.Minute)
	report(a, b)
	check()
	check()
	if got := rec.actions(); got != "silent c:1" {
		t.Fatalf("events %q", got)
	}
	ev := rec.events[0]
	if ev.LastReport.IsZero() || !ev.Since.Equal(now) || strings.Join(ev.Components, ",") != "ingest" || ev.ProblemID.String() == "" {
		t.Errorf("silent event %+v", ev)
	}

	list, err := a.Instances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var states []string
	for _, in := range list {
		states = append(states, in.Name+" "+in.State)
	}
	if strings.Join(states, ", ") != "a:1 reporting, b:1 reporting, c:1 silent" || !list[0].Self || list[2].SilentSince == nil {
		t.Fatalf("instances %v", states)
	}

	// A process that still reports cannot be retired, nor an unknown one.
	if _, err := a.Retire(ctx, "b:1", nil); !errors.Is(err, ErrInstanceReporting) {
		t.Errorf("retire reporting: %v", err)
	}
	if _, err := a.Retire(ctx, "x:9", nil); !errors.Is(err, ErrUnknownInstance) {
		t.Errorf("retire unknown: %v", err)
	}

	// c reports again.
	advance(30 * time.Second)
	report(a, b, c)
	check()
	if got := rec.actions(); got != "silent c:1, reporting c:1" {
		t.Fatalf("events %q", got)
	}

	// c falls silent again and is retired.
	advance(6 * time.Minute)
	report(a, b)
	check()
	var audited map[string]any
	in, err := b.Retire(ctx, "c:1", func(_ context.Context, _ pgx.Tx, d map[string]any) error { audited = d; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if in.State != StateSilent || in.SilentSince == nil || audited["problem_id"] == nil || audited["instance"] != "c:1" {
		t.Errorf("retired %+v, audit %v", in, audited)
	}
	if got := rec.actions(); got != "silent c:1, reporting c:1, silent c:1, retired c:1" {
		t.Fatalf("events %q", got)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM component_health WHERE instance = 'c:1'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("reports of a retired process: %d %v", rows, err)
	}
	advance(time.Hour)
	report(a, b)
	check()
	if got := rec.actions(); got != "silent c:1, reporting c:1, silent c:1, retired c:1" {
		t.Fatalf("a retired process was raised again: %q", got)
	}
	if list, _ := a.Instances(ctx); len(list) != 2 {
		t.Fatalf("instances after retire: %+v", list)
	}

	// A failing audit rolls the retirement back.
	report(c)
	advance(10 * time.Minute)
	report(a, b)
	check()
	if _, err := a.Retire(ctx, "c:1", func(context.Context, pgx.Tx, map[string]any) error { return errors.New("audit down") }); err == nil {
		t.Fatal("retire without audit")
	}
	if list, _ := a.Instances(ctx); len(list) != 3 || list[2].State != StateSilent {
		t.Fatalf("instances after a failed retire: %+v", list)
	}
}
