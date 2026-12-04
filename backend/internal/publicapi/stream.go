package publicapi

import (
	"context"
	"sort"
	"time"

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

// namedPoller is a polling source of the public stream.
type namedPoller struct {
	name  string
	every time.Duration
	fn    sse.PollFunc
}

// pollers returns the polling sources of the public stream. since is the
// watermark they start from: only what happens after it becomes an event.
// Every poller keeps its own watermark and is never called concurrently with
// itself (the broker guarantees that).
func (a *API) pollers(since time.Time) []namedPoller {
	list := []namedPoller{
		{eventStats, 5 * time.Second, a.pollStats()},
		{eventCellActivity, 5 * time.Second, a.pollCellActivity(since)},
		{eventIncident, 5 * time.Second, a.pollIncidents(since)},
	}
	if a.ch.Ready() {
		list = append(list, namedPoller{eventRouting, 10 * time.Second, a.pollRouting(since)})
	}
	return list
}

func (a *API) registerPollers() {
	for _, p := range a.pollers(a.now()) {
		a.d.Broker.AddPoller(p.name, p.every, p.fn)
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
func (a *API) pollCellActivity(since time.Time) sse.PollFunc {
	watermark := since
	return func(ctx context.Context) ([]sse.Event, error) {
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
