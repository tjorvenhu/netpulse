package healthboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

type recorder struct {
	events []ComponentEvent
	fail   bool
}

func (r *recorder) Publish(_ context.Context, subject string, v any) error {
	if subject != SubjectComponent {
		return errors.New("wrong subject " + subject)
	}
	if r.fail {
		return errors.New("bus down")
	}
	r.events = append(r.events, v.(ComponentEvent))
	return nil
}

func TestWatchProblems(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	const (
		ok   = health.StateOK
		bad  = health.StateFailing
		deg  = health.StateDegraded
		unk  = health.StateUnknown
		none = health.State("") // the check is not registered in this report
	)
	cases := []struct {
		name   string
		states []health.State
		// want lists the events as "<report index> <action>".
		want []string
	}{
		{"one failed check is no problem", []health.State{ok, bad, ok, bad, ok}, nil},
		{"two failed reports in a row", []health.State{ok, bad, bad, bad, bad}, []string{"2 failing"}},
		{"failure and recovery", []health.State{bad, bad, ok, ok}, []string{"1 failing", "2 recovered"}},
		{"degraded ends a failure", []health.State{bad, bad, deg}, []string{"1 failing", "2 recovered"}},
		{"unknown neither counts nor ends it", []health.State{bad, unk, bad, unk, ok}, []string{"2 failing", "4 recovered"}},
		{"a second failure is a new problem", []health.State{bad, bad, ok, bad, bad}, []string{"1 failing", "2 recovered", "4 failing"}},
		{"a check that goes away is forgotten", []health.State{bad, bad, none, bad, bad}, []string{"1 failing", "4 failing"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := start
			rec := &recorder{}
			b := New(Deps{Registry: health.NewRegistry(nil), Now: func() time.Time { return now }, Instance: "host:1", Events: rec}, Config{})
			at := map[time.Time]int{}
			for i, st := range c.states {
				at[now] = i
				var snap []health.Status
				if st != none {
					snap = []health.Status{{Name: "ingest", State: st, Detail: "NATS does not answer"}, {Name: "geoip", State: ok}}
				}
				b.watchProblems(context.Background(), snap)
				now = now.Add(30 * time.Second)
			}
			var got []string
			for _, ev := range rec.events {
				got = append(got, strings.Join([]string{string(rune('0' + at[ev.At])), ev.Action}, " "))
				if ev.Component != "ingest" || ev.Instance != "host:1" || ev.Since.IsZero() || ev.Since.After(ev.At) {
					t.Errorf("event %+v", ev)
				}
				if ev.Action == ComponentFailing && ev.Detail != "NATS does not answer" {
					t.Errorf("failing event without the detail of the check: %+v", ev)
				}
			}
			if strings.Join(got, ", ") != strings.Join(c.want, ", ") {
				t.Fatalf("events %v, want %v", got, c.want)
			}
		})
	}

	t.Run("one failure keeps its start", func(t *testing.T) {
		now := start
		rec := &recorder{}
		b := New(Deps{Registry: health.NewRegistry(nil), Now: func() time.Time { return now }, Events: rec}, Config{})
		for _, st := range []health.State{bad, bad, bad, ok} {
			b.watchProblems(context.Background(), []health.Status{{Name: "ingest", State: st}})
			now = now.Add(30 * time.Second)
		}
		if len(rec.events) != 2 || !rec.events[0].Since.Equal(start) || !rec.events[1].Since.Equal(start) || rec.events[1].State != "ok" {
			t.Fatalf("events %+v", rec.events)
		}
	})

	t.Run("a failure that could not be published is tried again", func(t *testing.T) {
		now := start
		rec := &recorder{fail: true}
		b := New(Deps{Registry: health.NewRegistry(nil), Now: func() time.Time { return now }, Events: rec}, Config{})
		for i := 0; i < 3; i++ {
			if i == 2 {
				rec.fail = false
			}
			b.watchProblems(context.Background(), []health.Status{{Name: "ingest", State: bad}})
			now = now.Add(30 * time.Second)
		}
		if len(rec.events) != 1 || rec.events[0].Action != ComponentFailing || !rec.events[0].Since.Equal(start) {
			t.Fatalf("events %+v", rec.events)
		}
	})

	t.Run("without a bus nothing happens", func(t *testing.T) {
		b := New(Deps{Registry: health.NewRegistry(nil)}, Config{})
		b.watchProblems(context.Background(), []health.Status{{Name: "ingest", State: bad}})
	})
}
