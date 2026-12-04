package publicapi

import (
	"context"
	"sort"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

// Event types of the public stream (StreamEvent in types.ts).
const (
	eventStats        = "stats"
	eventCellActivity = "cell_activity"
	eventIncident     = "incident"
	eventRouting      = "routing"
)

// streamReconcile is the timer of the incident and routing polls while the
// bus is up. Their messages trigger a run at once, the timer only catches
// what no message announced (an edit in the operations center, a message
// lost while NATS was away).
const streamReconcile = time.Minute

// namedPoller is a polling source of the public stream.
type namedPoller struct {
	name  string
	every time.Duration
	fn    sse.PollFunc
	// While the bus is up: the timer interval (0: triggers only), the
	// subjects whose messages run the poll at once, and whether one process
	// runs it for all (see sse.Poll).
	reconcile time.Duration
	triggers  []string
	debounce  time.Duration
	shared    bool
}

// pollers returns the polling sources of the public stream. since is the
// watermark they start from: only what happens after it becomes an event.
// Every poller keeps its own watermark and is never called concurrently with
// itself (the broker guarantees that).
func (a *API) pollers(since time.Time) []namedPoller {
	list := []namedPoller{
		{name: eventStats, every: 5 * time.Second, fn: a.pollStats(), shared: true},
		{name: eventCellActivity, every: 5 * time.Second, fn: a.pollCellActivity(since), shared: true},
		{name: eventIncident, every: 5 * time.Second, fn: a.pollIncidents(since), reconcile: streamReconcile,
			triggers: []string{bus.SubjectIncidentEvents + ".>"}},
	}
	if a.ch.Ready() {
		// The routing sink publishes before it writes routing_notable: wait
		// for the row.
		list = append(list, namedPoller{name: eventRouting, every: 10 * time.Second, fn: a.pollRouting(since), reconcile: streamReconcile,
			triggers: []string{bus.SubjectRouting}, debounce: 2 * time.Second})
	}
	return list
}

func (a *API) registerPollers() {
	for _, p := range a.pollers(a.now()) {
		a.d.Broker.AddPoll(sse.Poll{Name: p.name, Every: p.every, Reconcile: p.reconcile, Triggers: p.triggers,
			Debounce: p.debounce, Shared: p.shared, Fn: p.fn})
	}
}

// pollStats publishes Overview.stats.
func (a *API) pollStats() sse.PollFunc {
	return func(ctx context.Context) ([]sse.Event, error) {
		if !a.ch.Ready() {
			return nil, nil
		}
		view, err := a.nodeView(ctx)
		if err != nil {
			return nil, err
		}
		stats, err := a.stats(ctx, a.now(), view)
		if err != nil {
			return nil, err
		}
		e, err := sse.NewEvent(eventStats, stats, false)
		if err != nil {
			return nil, err
		}
		return []sse.Event{e}, nil
	}
}

// pollCellActivity publishes which cells delivered results since the last
// poll. results counts the nodes of the cell that delivered at least one
// result: no rollup counts results per cell, and raw rows are not read for
// public data. Only cells with at least min_cell_nodes nodes are named, so a
// pulse never shows the rhythm of a single node.
//
// The poll is shared between API processes: one of them runs it per
// interval. A process whose last run is more than two intervals old looks
// back one interval only, so it does not repeat what the others reported.
func (a *API) pollCellActivity(since time.Time) sse.PollFunc {
	const every = 5 * time.Second
	watermark := since
	var lastRun time.Time
	return func(ctx context.Context) ([]sse.Event, error) {
		now := a.now()
		if !lastRun.IsZero() && now.Sub(lastRun) > 2*every && watermark.Before(now.Add(-every)) {
			watermark = now.Add(-every)
		}
		lastRun = now
		view, err := a.nodeView(ctx)
		if err != nil {
			return nil, err
		}
		counts := map[string]int64{}
		newest := watermark
		for _, n := range view.nodes {
			if n.anchor || n.cell == "" || view.CellNodes[n.cell] < view.MinCell || !n.lastResult.After(watermark) {
				continue
			}
			counts[n.cell]++
			if n.lastResult.After(newest) {
				newest = n.lastResult
			}
		}
		watermark = newest
		if len(counts) == 0 {
			return nil, nil
		}
		activity := make([]contract.CellActivity, 0, len(counts))
		for cell, n := range counts {
			activity = append(activity, contract.CellActivity{CellID: cell, Results: n})
		}
		sort.Slice(activity, func(i, j int) bool { return activity[i].CellID < activity[j].CellID })
		e, err := sse.NewEvent(eventCellActivity, activity, false)
		if err != nil {
			return nil, err
		}
		return []sse.Event{e}, nil
	}
}

// pollIncidents publishes public incidents that changed since the last poll.
func (a *API) pollIncidents(since time.Time) sse.PollFunc {
	watermark := since
	return func(ctx context.Context) ([]sse.Event, error) {
		list, err := a.queryIncidents(ctx, "i.updated_at > $1", "i.updated_at, i.id", 50, watermark)
		if err != nil {
			return nil, err
		}
		events := make([]sse.Event, 0, len(list))
		for _, i := range list {
			e, err := sse.NewEvent(eventIncident, i, false)
			if err != nil {
				return nil, err
			}
			events = append(events, e)
			if i.UpdatedAt.After(watermark) {
				watermark = i.UpdatedAt.Time
			}
		}
		return events, nil
	}
}

// pollRouting publishes new notable routing events.
func (a *API) pollRouting(since time.Time) sse.PollFunc {
	watermark := since
	return func(ctx context.Context) ([]sse.Event, error) {
		list, _, err := a.routingEvents(ctx, routingQuery{From: watermark, To: a.now().Add(time.Minute), After: &watermark, Ascending: true, Limit: 50})
		if err != nil {
			return nil, err
		}
		events := make([]sse.Event, 0, len(list))
		for _, r := range list {
			e, err := sse.NewEvent(eventRouting, r, false)
			if err != nil {
				return nil, err
			}
			events = append(events, e)
			if r.At.After(watermark) {
				watermark = r.At.Time
			}
		}
		return events, nil
	}
}
