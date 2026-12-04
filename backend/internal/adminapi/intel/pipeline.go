package intel

import (
	"net/http"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagPipeline = "Pipeline"

// Pipeline is GET /pipeline: the state of the ingest path as the measurement
// store and the message bus show it.
type Pipeline struct {
	// Freshness is the age of the newest minute in which the controller
	// received results. Its precision is one minute.
	Freshness    contract.Freshness `json:"freshness"`
	IngestLagSec *int64             `json:"ingest_lag_sec"`
	// RowsPerMinute has one point per minute of the last hour, by the time
	// the controller received the result. A minute without rows is 0.
	RowsPerMinute []contract.Point `json:"rows_per_minute"`
	Rows1h        int64            `json:"rows_1h"`
	// Rejected1h and Duplicates1h are null: see Notes.
	Rejected1h   *int64 `json:"rejected_1h"`
	Duplicates1h *int64 `json:"duplicates_1h"`
	// QueueDepth is the sum over all queues, null without a message bus.
	QueueDepth *int64 `json:"queue_depth"`
	// Notes say why a value is null.
	Notes []string `json:"notes"`
}

func (a *API) mountPipeline(rt *httpx.Router) {
	route(rt, "GET", "/pipeline", auth.PermSystemRead, a.getPipeline, httpx.Doc{Summary: "Ingest lag, rows per minute and queue depth", Tag: tagPipeline,
		Response: Pipeline{}})
	route(rt, "GET", "/queues", auth.PermSystemRead, a.listQueues, httpx.Doc{Summary: "Queues of the message bus", Tag: tagPipeline,
		Response: []core.QueueInfo{}, Needs: "Queues"})
	route(rt, "GET", "/storage", auth.PermSystemRead, a.getStorage, httpx.Doc{Summary: "Size, growth and retention of both databases", Tag: tagPipeline,
		Response: Storage{}})
	route(rt, "PATCH", "/storage/retention", auth.PermStorageWrite, a.patchRetention, httpx.Doc{Summary: "Change how long measurements and rollups are kept (alters the table TTLs)",
		Tag: tagPipeline, Body: RetentionPatch{}, Response: RetentionResult{}})
}

func (a *API) getPipeline(w http.ResponseWriter, r *http.Request) error {
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	ctx := r.Context()
	now := a.d.Clock().UTC()
	out := Pipeline{Notes: []string{
		"No table records rejected results: rejected_1h is null.",
		"No table records duplicate results: duplicates_1h is null.",
	}}
	var err error
	if out.Freshness, err = a.ch.Freshness(ctx, now); err != nil {
		return err
	}
	out.IngestLagSec = out.Freshness.LagSec

	to := now.Truncate(time.Minute).Add(time.Minute)
	from := to.Add(-time.Hour)
	series, err := a.ch.GlobalSeries(ctx, from, to, time.Minute)
	if err != nil {
		return err
	}
	perMinute := map[int64]uint64{}
	for _, p := range series {
		perMinute[p.Time.Unix()] = p.Total
		out.Rows1h += int64(p.Total)
	}
	out.RowsPerMinute = make([]contract.Point, 0, 60)
	for t := from; t.Before(to); t = t.Add(time.Minute) {
		out.RowsPerMinute = append(out.RowsPerMinute, contract.Point{T: contract.T(t), V: contract.F(float64(perMinute[t.Unix()]))})
	}

	switch {
	case a.d.Queues == nil:
		out.Notes = append(out.Notes, "The message bus is not connected to this server: queue_depth is null.")
	default:
		queues, err := a.d.Queues.Queues(ctx)
		if err != nil {
			a.d.Logger.WarnContext(ctx, "queue depth not available", "error", err)
			out.Notes = append(out.Notes, "The message bus did not answer: queue_depth is null.")
			break
		}
		var depth int64
		for _, q := range queues {
			depth += q.Depth
		}
		out.QueueDepth = &depth
	}
	m := a.d.Meta()
	m.Freshness = &out.Freshness
	return httpx.OK(w, out, m)
}

func (a *API) listQueues(w http.ResponseWriter, r *http.Request) error {
	if a.d.Queues == nil {
		return core.NotWired("The message bus", "Queues")
	}
	queues, err := a.d.Queues.Queues(r.Context())
	if err != nil {
		u := httpx.Unavailable("The message bus did not answer.")
		u.Err = err
		return u
	}
	if queues == nil {
		queues = []core.QueueInfo{}
	}
	return httpx.OK(w, queues, a.d.Meta())
}
