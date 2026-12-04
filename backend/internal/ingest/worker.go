// Package ingest is the worker between the result stream and ClickHouse. It
// enriches every result with node and target dimensions, scores its quality,
// writes batches and acknowledges a message only after its rows are stored.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Stream is what the worker needs from the bus.
type Stream interface {
	IngestConsumer(ctx context.Context, maxAckPending int) (jetstream.Consumer, error)
	DeadLetter(ctx context.Context, m jetstream.Msg, reason string) error
	PublishAsync(subject string, v any) error
	ResultsBacklog(ctx context.Context) (uint64, error)
}

// Config tunes the worker. Zero values select the defaults.
type Config struct {
	BatchSize     int           // messages per ClickHouse insert, default 5000
	FlushInterval time.Duration // longest wait for a batch to fill, default 1 s
	MaxDeliver    int           // deliveries before a poison message is dead-lettered, default 5
	SampleRate    float64       // share of results published on np.events.measurement, 0 disables sampling
	SampleMaxPerS int           // cap of sampled events per second, default 50
	CacheRefresh  time.Duration // reload of nodes and targets, default 60 s
	NodeTouch     time.Duration // how often last_result_at is written, default 5 s
	// DedupWindow is the duplicate window of the result stream
	// (NETPULSE_INGEST_DEDUP_WINDOW), default 10 min. Results older than
	// half of it get the durable check (dedup.go).
	DedupWindow time.Duration
}

func (c *Config) defaults() {
	if c.BatchSize <= 0 {
		c.BatchSize = 5000
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = time.Second
	}
	if c.MaxDeliver <= 0 {
		c.MaxDeliver = 5
	}
	if c.SampleRate < 0 {
		c.SampleRate = 0
	}
	if c.SampleMaxPerS <= 0 {
		c.SampleMaxPerS = 50
	}
	if c.CacheRefresh <= 0 {
		c.CacheRefresh = time.Minute
	}
	if c.NodeTouch <= 0 {
		c.NodeTouch = 5 * time.Second
	}
	if c.DedupWindow <= 0 {
		c.DedupWindow = 10 * time.Minute
	}
}

// Deps are the dependencies of the worker.
type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn
	Stream     Stream
	Clock      platform.Clock
	Logger     *slog.Logger
	Metrics    prometheus.Registerer // optional
	Health     *health.Registry      // optional
	// ASNLookup maps a traceroute hop address to its origin AS. Optional:
	// without it hop ASNs are 0 and no AS path is derived.
	ASNLookup func(netip.Addr) uint32
	// Seen is the seen-set of late results shared by all workers. Optional:
	// without it late results are only looked up in ClickHouse, which misses
	// two copies processed at the same moment by different workers.
	Seen   SeenSet
	Config Config
}

// MeasurementEvent is the sampled live result published on
// np.events.measurement. It is an internal event: node_id must not reach
// public clients.
type MeasurementEvent struct {
	At             time.Time `json:"at"`
	ResultID       string    `json:"result_id"`
	NodeID         string    `json:"node_id"`
	NodeCountry    string    `json:"node_country"`
	NodeASN        uint32    `json:"node_asn"`
	TargetID       string    `json:"target_id"`
	TargetCategory string    `json:"target_category"`
	Type           string    `json:"type"`
	IPVersion      uint8     `json:"ip_version"`
	Success        bool      `json:"success"`
	ErrorClass     string    `json:"error_class,omitempty"`
	LatencyMs      *float32  `json:"latency_ms"`
	LossPct        *float32  `json:"loss_pct"`
	Quality        uint8     `json:"quality"`
}

// Worker consumes the result stream.
type Worker struct {
	d     Deps
	cfg   Config
	cache *dimCache
	seen  *recentIDs

	mu          sync.Mutex
	touched     map[uuid.UUID]time.Time
	lastInsert  time.Time
	lastErr     error
	lastErrAt   time.Time
	lagSeconds  float64
	sampleCount uint64
	sampleSec   int64
	sampleInSec int

	m workerMetrics
}

type workerMetrics struct {
	late     *prometheus.CounterVec
	lookup   prometheus.Histogram
	results  *prometheus.CounterVec
	batches  *prometheus.CounterVec
	insert   prometheus.Histogram
	lag      prometheus.Gauge
	backlog  prometheus.Gauge
	rowsLast prometheus.Gauge
}

// New creates the worker.
func New(d Deps) (*Worker, error) {
	if d.Pool == nil || d.ClickHouse == nil || d.Stream == nil {
		return nil, errors.New("ingest: Pool, ClickHouse and Stream are required")
	}
	d.Config.defaults()
	if d.Clock == nil {
		d.Clock = platform.SystemClock()
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	w := &Worker{d: d, cfg: d.Config, cache: newDimCache(d.Pool), seen: newRecentIDs(10 * time.Minute), touched: map[uuid.UUID]time.Time{}}
	w.m = newWorkerMetrics()
	if d.Metrics != nil {
		d.Metrics.MustRegister(w.m.results, w.m.batches, w.m.insert, w.m.lag, w.m.backlog, w.m.rowsLast, w.m.late, w.m.lookup)
	}
	if d.Health != nil {
		d.Health.Register("ingest", w.healthCheck)
	}
	return w, nil
}

func newWorkerMetrics() workerMetrics {
	return workerMetrics{
		results: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_ingest_results_total", Help: "Results handled by the ingest worker, by outcome (stored, duplicate, retried, dead_lettered).",
		}, []string{"outcome"}),
		batches: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_ingest_batches_total", Help: "ClickHouse insert batches by outcome.",
		}, []string{"outcome"}),
		insert: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "netpulse_ingest_insert_seconds", Help: "Duration of one ClickHouse insert batch.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}),
		lag: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "netpulse_ingest_lag_seconds", Help: "Age of the oldest result in the last processed batch (accepted by the API until written).",
		}),
		backlog: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "netpulse_ingest_backlog", Help: "Results waiting in the stream.",
		}),
		rowsLast: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "netpulse_ingest_last_batch_rows", Help: "Rows in the last successful insert.",
		}),
		late: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "netpulse_ingest_late_results_total",
			Help: "Late or redelivered results checked against stored ones, by outcome (checked, duplicate, unchecked: the seen-set failed).",
		}, []string{"outcome"}),
		lookup: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "netpulse_ingest_dedup_lookup_seconds", Help: "Duration of the ClickHouse lookup of late results in one batch.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}),
	}
}

// Run consumes until ctx ends.
func (w *Worker) Run(ctx context.Context) error {
	cons, err := w.d.Stream.IngestConsumer(ctx, 4*w.cfg.BatchSize)
	if err != nil {
		return err
	}
	if err := w.cache.refresh(ctx, w.d.Clock.Now()); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.housekeeping(ctx)
	}()
	defer wg.Wait()

	for ctx.Err() == nil {
		batch, err := cons.Fetch(w.cfg.BatchSize, jetstream.FetchMaxWait(w.cfg.FlushInterval))
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			w.d.Logger.Warn("result stream fetch failed", "error", err)
			sleep(ctx, time.Second)
			continue
		}
		var msgs []jetstream.Msg
		for m := range batch.Messages() {
			msgs = append(msgs, m)
		}
		if err := batch.Error(); err != nil && ctx.Err() == nil && !errors.Is(err, jetstream.ErrNoMessages) && !errors.Is(err, context.DeadlineExceeded) {
			w.d.Logger.Warn("result stream fetch ended with an error", "error", err)
			if len(msgs) == 0 {
				sleep(ctx, time.Second)
			}
		}
		if len(msgs) == 0 {
			continue
		}
		w.process(ctx, msgs)
	}
	// Whatever was fetched is either acknowledged or will be redelivered.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	w.flushTouched(c)
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (w *Worker) housekeeping(ctx context.Context) {
	refresh := time.NewTicker(w.cfg.CacheRefresh)
	touch := time.NewTicker(w.cfg.NodeTouch)
	backlog := time.NewTicker(5 * time.Second)
	defer refresh.Stop()
	defer touch.Stop()
	defer backlog.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			if err := w.cache.refresh(ctx, w.d.Clock.Now()); err != nil && ctx.Err() == nil {
				w.d.Logger.Warn("enrichment cache not refreshed", "error", err)
			}
			w.seen.rotate(w.d.Clock.Now())
		case <-touch.C:
			w.flushTouched(ctx)
		case <-backlog.C:
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			if n, err := w.d.Stream.ResultsBacklog(c); err == nil {
				w.m.backlog.Set(float64(n))
			}
			cancel()
		}
	}
}

// item is one stream message on its way through a batch.
type item struct {
	msg       jetstream.Msg
	delivered uint64
	seq       uint64 // stream sequence, the same on every delivery
	rows      []*row
	// err is a problem of this message alone (cannot be decoded, node
	// unknown, rejected by ClickHouse on its own): a poison candidate.
	err error
	// retry marks a failure that is not the message's fault.
	retry bool
}

// process handles one fetched batch: build rows, insert, then acknowledge,
// retry or dead-letter each message.
func (w *Worker) process(ctx context.Context, msgs []jetstream.Msg) {
	now := w.d.Clock.Now()
	items := make([]*item, 0, len(msgs))
	var oldest time.Time
	for _, m := range msgs {
		it := &item{msg: m, delivered: 1}
		if md, err := m.Metadata(); err == nil {
			it.delivered, it.seq = md.NumDelivered, md.Sequence.Stream
		}
		env, err := bus.DecodeEnvelope(m.Data())
		if err != nil {
			it.err = err
			items = append(items, it)
			continue
		}
		if oldest.IsZero() || env.ReceivedAt.Before(oldest) {
			oldest = env.ReceivedAt
		}
		for i := range env.Results {
			r, err := w.buildRow(ctx, env, &env.Results[i], now)
			if err != nil {
				var transient *transientError
				if errors.As(err, &transient) {
					it.retry = true
				}
				it.err = err
				it.rows = nil
				break
			}
			if r != nil {
				it.rows = append(it.rows, r)
			}
		}
		items = append(items, it)
	}

	w.dropLateDuplicates(ctx, items, now)

	var good []*item
	for _, it := range items {
		if it.err == nil && len(it.rows) > 0 {
			good = append(good, it)
		}
	}
	if len(good) > 0 {
		start := time.Now()
		err := w.insert(ctx, good)
		w.m.insert.Observe(time.Since(start).Seconds())
		if err != nil {
			w.m.batches.WithLabelValues("failed").Inc()
			w.noteError(err, now)
			w.d.Logger.Warn("measurement insert failed", "error", err, "messages", len(good))
			w.isolate(ctx, good, err)
		} else {
			w.m.batches.WithLabelValues("ok").Inc()
		}
	}

	stored := 0
	for _, it := range items {
		switch {
		case it.err == nil:
			_ = it.msg.Ack()
			if len(it.rows) == 0 {
				w.m.results.WithLabelValues("duplicate").Inc()
				continue
			}
			for _, r := range it.rows {
				w.seen.add(resultKey{r.nodeID, r.resultID}, now)
				w.touch(r.nodeID, r.receivedAt)
				w.sample(r, now)
				stored++
			}
		case it.retry || int(it.delivered) < w.cfg.MaxDeliver:
			w.m.results.WithLabelValues("retried").Inc()
			_ = it.msg.NakWithDelay(retryDelay(it.delivered))
		default:
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := w.d.Stream.DeadLetter(c, it.msg, it.err.Error())
			cancel()
			if err != nil {
				// Never drop a message that is not safely in the dead letter stream.
				w.d.Logger.Error("dead letter failed, message stays in the stream", "error", err)
				_ = it.msg.NakWithDelay(retryDelay(it.delivered))
				continue
			}
			w.d.Logger.Error("result dead-lettered", "reason", it.err.Error(), "deliveries", it.delivered)
			w.m.results.WithLabelValues("dead_lettered").Inc()
			_ = it.msg.Term()
		}
	}
	if stored > 0 {
		w.m.results.WithLabelValues("stored").Add(float64(stored))
		w.m.rowsLast.Set(float64(stored))
		lag := now.Sub(oldest).Seconds()
		if oldest.IsZero() || lag < 0 {
			lag = 0
		}
		w.m.lag.Set(lag)
		w.mu.Lock()
		w.lastInsert, w.lagSeconds = now, lag
		w.mu.Unlock()
	}
}

func retryDelay(delivered uint64) time.Duration {
	d := time.Duration(math.Min(float64(delivered), 6)) * 2 * time.Second
	return max(d, 2*time.Second)
}

// isolate runs after a failed batch insert. When ClickHouse itself is fine,
// one of the messages is the cause: each is inserted alone, so the good ones
// are stored and only the bad one counts as poison. When ClickHouse is not
// reachable, everything is retried and nothing counts against any message.
func (w *Worker) isolate(ctx context.Context, items []*item, cause error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	pingErr := w.d.ClickHouse.Ping(c)
	cancel()
	if pingErr != nil || ctx.Err() != nil {
		for _, it := range items {
			it.err, it.retry = cause, true
		}
		return
	}
	if len(items) == 1 {
		items[0].err = cause
		return
	}
	for _, it := range items {
		if err := w.insert(ctx, []*item{it}); err != nil {
			it.err = err
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			if w.d.ClickHouse.Ping(c) != nil {
				it.retry = true
			}
			cancel()
		}
	}
}

// transientError marks a failure that says nothing about the message.
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// buildRow turns one result into a row. It returns nil without error for a
// result that was stored a moment ago (redelivery after a lost
// acknowledgement).
func (w *Worker) buildRow(ctx context.Context, env *bus.ResultEnvelope, res *protocol.Result, now time.Time) (*row, error) {
	r := &row{mtype: string(res.Type), receivedAt: env.ReceivedAt.UTC()}
	var err error
	if r.resultID, err = uuid.Parse(res.ID); err != nil {
		return nil, fmt.Errorf("result id: %w", err)
	}
	if r.nodeID, err = uuid.Parse(env.NodeID); err != nil {
		return nil, fmt.Errorf("node id: %w", err)
	}
	if w.seen.has(resultKey{r.nodeID, r.resultID}) {
		return nil, nil
	}
	if r.targetID, err = uuid.Parse(res.Target); err != nil {
		return nil, fmt.Errorf("target id: %w", err)
	}
	if res.TaskID != "" {
		if r.taskID, err = uuid.Parse(res.TaskID); err != nil {
			return nil, fmt.Errorf("task id: %w", err)
		}
	}
	if res.JobID != "" {
		if r.jobID, err = uuid.Parse(res.JobID); err != nil {
			return nil, fmt.Errorf("job id: %w", err)
		}
	}

	node, ok, err := w.cache.node(ctx, r.nodeID, now)
	if err != nil {
		return nil, &transientError{err}
	}
	if !ok {
		return nil, fmt.Errorf("node %s does not exist", r.nodeID)
	}
	r.node = node
	// A target deleted after the result was accepted leaves its dimensions
	// empty. The measurement itself still happened and is kept.
	target, _, err := w.cache.target(ctx, r.targetID, now)
	if err != nil {
		return nil, &transientError{err}
	}
	r.target = target
	switch {
	case r.taskID != uuid.Nil:
		if r.bucket, err = w.cache.bucket(ctx, r.nodeID, r.taskID, now); err != nil {
			return nil, &transientError{err}
		}
	case r.jobID != uuid.Nil:
		r.bucket = "diagnostic"
	}

	correction := nodes.ClockCorrection(env.ClockOffsetMs)
	r.startedAt = res.StartedAt.Add(-correction).UTC()
	r.scheduledAt = res.ScheduledAt.Add(-correction).UTC()
	if res.ScheduledAt.IsZero() {
		r.scheduledAt = r.startedAt
	}
	r.durationMs = f32(res.DurationMs)
	r.success = flag(res.Success)
	r.errorClass, r.errorDetail = string(res.ErrorClass), res.ErrorDetail
	r.ipVersion = clampUint[uint8](int64(res.IPVersion))
	r.resolvedIP = res.ResolvedIP
	r.bytesSent, r.bytesReceived = clampUint[uint32](res.BytesSent), clampUint[uint32](res.BytesReceived)
	r.quality = Quality(QualityInput{
		Trust: node.trust, Status: node.status, Health: node.health,
		ClockOffset: time.Duration(env.ClockOffsetMs) * time.Millisecond,
		Lateness:    r.receivedAt.Sub(r.startedAt),
	})
	r.fill(res, w.d.ASNLookup)
	return r, nil
}

// insert writes the rows of the given messages. The traceroute and
// throughput details go first and the measurements last: the rollups are fed by the measurements
// table, so a retry after a failure in between can at worst repeat a detail
// row, never count a measurement twice.
func (w *Worker) insert(ctx context.Context, items []*item) error {
	c, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	traces := 0
	for _, it := range items {
		for _, r := range it.rows {
			if r.trace != nil {
				traces++
			}
		}
	}
	if traces > 0 {
		tb, err := w.d.ClickHouse.PrepareBatch(c, "INSERT INTO traceroutes ("+tracerouteColumns+")")
		if err != nil {
			return fmt.Errorf("prepare traceroutes: %w", err)
		}
		for _, it := range items {
			for _, r := range it.rows {
				if r.trace == nil {
					continue
				}
				if err := tb.Append(r.traceValues()...); err != nil {
					_ = tb.Abort()
					return fmt.Errorf("append traceroute %s: %w", r.resultID, err)
				}
			}
		}
		if err := tb.Send(); err != nil {
			return fmt.Errorf("send traceroutes: %w", err)
		}
	}
	if err := w.insertThroughputs(c, items); err != nil {
		return err
	}
	batch, err := w.d.ClickHouse.PrepareBatch(c, "INSERT INTO measurements ("+measurementColumns+")")
	if err != nil {
		return fmt.Errorf("prepare measurements: %w", err)
	}
	for _, it := range items {
		for _, r := range it.rows {
			if err := batch.Append(r.values()...); err != nil {
				_ = batch.Abort()
				return fmt.Errorf("append measurement %s: %w", r.resultID, err)
			}
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("send measurements: %w", err)
	}
	return nil
}

// insertThroughputs writes the throughput details of the given messages.
func (w *Worker) insertThroughputs(ctx context.Context, items []*item) error {
	var rows []*row
	for _, it := range items {
		for _, r := range it.rows {
			if r.throughput != nil {
				rows = append(rows, r)
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	b, err := w.d.ClickHouse.PrepareBatch(ctx, "INSERT INTO throughputs ("+throughputColumns+")")
	if err != nil {
		return fmt.Errorf("prepare throughputs: %w", err)
	}
	for _, r := range rows {
		if err := b.Append(r.throughputValues()...); err != nil {
			_ = b.Abort()
			return fmt.Errorf("append throughput %s: %w", r.resultID, err)
		}
	}
	if err := b.Send(); err != nil {
		return fmt.Errorf("send throughputs: %w", err)
	}
	return nil
}

func (w *Worker) touch(nodeID uuid.UUID, at time.Time) {
	w.mu.Lock()
	if at.After(w.touched[nodeID]) {
		w.touched[nodeID] = at
	}
	w.mu.Unlock()
}

// flushTouched writes last_result_at and first_result_at for all nodes that
// delivered results since the last call, in one statement.
func (w *Worker) flushTouched(ctx context.Context) {
	w.mu.Lock()
	touched := w.touched
	w.touched = map[uuid.UUID]time.Time{}
	w.mu.Unlock()
	if len(touched) == 0 {
		return
	}
	ids := make([]uuid.UUID, 0, len(touched))
	times := make([]time.Time, 0, len(touched))
	for id, at := range touched {
		ids = append(ids, id)
		times = append(times, at)
	}
	_, err := w.d.Pool.Exec(ctx, `
		UPDATE nodes n
		SET last_result_at = GREATEST(COALESCE(n.last_result_at, v.at), v.at),
		    first_result_at = COALESCE(n.first_result_at, v.at)
		FROM unnest($1::uuid[], $2::timestamptz[]) AS v(id, at)
		WHERE n.id = v.id`, ids, times)
	if err != nil {
		w.d.Logger.Warn("last_result_at not written", "error", err)
		w.mu.Lock()
		for id, at := range touched {
			if at.After(w.touched[id]) {
				w.touched[id] = at
			}
		}
		w.mu.Unlock()
	}
}

// sample publishes a share of the stored results for live views.
func (w *Worker) sample(r *row, now time.Time) {
	if w.cfg.SampleRate <= 0 {
		return
	}
	every := uint64(math.Max(1, math.Round(1/w.cfg.SampleRate)))
	w.mu.Lock()
	w.sampleCount++
	hit := w.sampleCount%every == 0
	if sec := now.Unix(); sec != w.sampleSec {
		w.sampleSec, w.sampleInSec = sec, 0
	}
	if hit {
		if w.sampleInSec >= w.cfg.SampleMaxPerS {
			hit = false
		} else {
			w.sampleInSec++
		}
	}
	w.mu.Unlock()
	if !hit {
		return
	}
	_ = w.d.Stream.PublishAsync(bus.SubjectMeasurement, MeasurementEvent{
		At: r.startedAt, ResultID: r.resultID.String(), NodeID: r.nodeID.String(), NodeCountry: r.node.country, NodeASN: r.node.asn,
		TargetID: r.targetID.String(), TargetCategory: r.target.category, Type: r.mtype, IPVersion: r.ipVersion,
		Success: r.success == 1, ErrorClass: r.errorClass, LatencyMs: r.latencyMs, LossPct: r.lossPct, Quality: r.quality,
	})
}

func (w *Worker) noteError(err error, now time.Time) {
	w.mu.Lock()
	w.lastErr, w.lastErrAt = err, now
	w.mu.Unlock()
}

func (w *Worker) healthCheck(context.Context) health.Status {
	now := w.d.Clock.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	s := health.Status{State: health.StateOK, Metrics: map[string]float64{"lag_seconds": w.lagSeconds}}
	if !w.lastInsert.IsZero() {
		s.Metrics["seconds_since_last_insert"] = now.Sub(w.lastInsert).Seconds()
	}
	switch {
	case w.lastErr != nil && w.lastErrAt.After(w.lastInsert):
		s.State, s.Detail = health.StateFailing, "last insert into the measurement store failed"
	case w.lagSeconds > 120:
		s.State, s.Detail = health.StateDegraded, "results are written with delay"
	}
	return s
}

// recentIDs remembers result IDs stored a short while ago, in two
// generations. It catches the redelivery of a message whose rows were written
// but whose acknowledgement got lost. Duplicates sent again by an agent are
// caught earlier, by the message ID in the stream.
type recentIDs struct {
	span time.Duration
	mu   sync.Mutex
	cur  map[resultKey]struct{}
	prev map[resultKey]struct{}
	at   time.Time
}

// resultKey names a result by its node: the result ID is chosen by the
// node, so another node may send the same one.
type resultKey struct{ node, result uuid.UUID }

func newRecentIDs(span time.Duration) *recentIDs {
	return &recentIDs{span: span, cur: map[resultKey]struct{}{}, prev: map[resultKey]struct{}{}}
}

func (s *recentIDs) has(id resultKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.cur[id]; ok {
		return true
	}
	_, ok := s.prev[id]
	return ok
}

func (s *recentIDs) add(id resultKey, now time.Time) {
	s.mu.Lock()
	if s.at.IsZero() {
		s.at = now
	}
	s.cur[id] = struct{}{}
	s.mu.Unlock()
}

func (s *recentIDs) rotate(now time.Time) {
	s.mu.Lock()
	if now.Sub(s.at) >= s.span {
		s.prev, s.cur, s.at = s.cur, map[resultKey]struct{}{}, now
	}
	s.mu.Unlock()
}
