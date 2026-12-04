package adminapi

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

const (
	nodePollEvery        = 3 * time.Second
	measurementPollEvery = 5 * time.Second
	// A poll reports at most this many nodes: with many nodes every poll
	// sees fresh heartbeats, and the stream is a ticker, not a replica.
	nodePollMax = 200
	// A poller that was stopped (no client connected) does not replay what
	// happened in between.
	pollMaxGap           = 30 * time.Second
	measurementSampleMax = 20
)

// measurementPollLimits keep the sample query small: it has no index on
// time and runs every few seconds.
var measurementPollLimits = chq.Limits{MaxExecutionTime: 3 * time.Second, MaxMemoryBytes: 256 << 20, MaxRowsToRead: 50_000_000, MaxResultRows: 100}

func (a *API) mountStream(rt *httpx.Router) {
	route(rt, "GET", "/stream", auth.PermSystemRead, a.d.Broker.Handler(sse.HandlerOptions{Internal: true}), httpx.Doc{
		Summary: "Live stream: public events plus node and measurement events", Tag: tagOverview,
		Query: []string{"events"}, Produces: "text/event-stream"})
}

// addStreamPollers registers the sources of the internal events. They name
// nodes, so every event is internal and never reaches the public stream that
// shares the broker.
func (a *API) addStreamPollers() {
	a.d.Broker.AddPoller("admin-nodes", nodePollEvery, a.pollNodes())
	if a.ch.Ready() {
		a.d.Broker.AddPoller("admin-measurements", measurementPollEvery, a.pollMeasurements())
	}
}

// pollNodes reports the nodes whose status, health or heartbeat changed
// since the last poll. The watermark is database time.
func (a *API) pollNodes() sse.PollFunc {
	var mu sync.Mutex
	var since time.Time
	return func(ctx context.Context) ([]sse.Event, error) {
		mu.Lock()
		defer mu.Unlock()
		var dbNow time.Time
		if err := a.d.Pool.QueryRow(ctx, `SELECT now()`).Scan(&dbNow); err != nil {
			return nil, err
		}
		from := since
		since = dbNow
		if from.IsZero() {
			return nil, nil
		}
		if dbNow.Sub(from) > pollMaxGap {
			from = dbNow.Add(-pollMaxGap)
		}
		rows, err := a.d.Pool.Query(ctx, `SELECT id::text, name, status, health, last_heartbeat_at FROM nodes
			WHERE last_heartbeat_at > $1 OR status_changed_at > $1 OR updated_at > $1
			ORDER BY GREATEST(status_changed_at, updated_at) DESC LIMIT $2`, from, nodePollMax)
		if err != nil {
			return nil, err
		}
		var events []sse.Event
		var n contract.NodeStreamEvent
		_, err = pgx.ForEachRow(rows, []any{&n.ID, &n.Name, &n.Status, &n.Health, &n.LastHeartbeatAt}, func() error {
			e, err := sse.NewEvent("node", n, true)
			if err != nil {
				return err
			}
			events = append(events, e)
			return nil
		})
		return events, err
	}
}

// pollMeasurements reports a small sample of the results the controller
// received since the last poll.
func (a *API) pollMeasurements() sse.PollFunc {
	ch := a.ch.With(measurementPollLimits)
	var mu sync.Mutex
	var since time.Time
	return func(ctx context.Context) ([]sse.Event, error) {
		mu.Lock()
		defer mu.Unlock()
		now := a.d.Clock().UTC()
		from := since
		if from.IsZero() || now.Sub(from) > pollMaxGap {
			from = now.Add(-pollMaxGap)
		}
		// started_at bounds the partitions that are read.
		raws, err := a.readMeasurements(ctx, ch, `WHERE started_at >= fromUnixTimestamp64Milli(@t_part, 'UTC')
			AND received_at > fromUnixTimestamp64Milli(@t_from, 'UTC') ORDER BY received_at DESC LIMIT @n`,
			chq.Named("t_part", now.Add(-time.Hour).UnixMilli()), chq.Named("t_from", from.UnixMilli()), chq.Named("n", measurementSampleMax))
		if err != nil {
			return nil, err
		}
		if len(raws) == 0 {
			if since.IsZero() {
				since = from
			}
			return nil, nil
		}
		since = raws[0].receivedAtTime
		rows, err := a.nameMeasurements(ctx, a.d.Pool, raws)
		if err != nil {
			return nil, err
		}
		events := make([]sse.Event, 0, len(rows))
		for i := len(rows) - 1; i >= 0; i-- {
			e, err := sse.NewEvent("measurement", rows[i], true)
			if err != nil {
				return nil, err
			}
			events = append(events, e)
		}
		return events, nil
	}
}
