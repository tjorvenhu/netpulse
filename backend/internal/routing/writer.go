package routing

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// SourceRISLive is the value of routing_events.source and the id of the
// external_sources row.
const SourceRISLive = "ris_live"

var errNoClickHouse = errors.New("routing: no ClickHouse connection configured")

// ---------------------------------------------------------------------------
// Per-minute aggregation of events that are not stored as raw rows
// ---------------------------------------------------------------------------

type aggKey struct {
	minute    int64 // unix seconds of the start of the minute
	collector string
	prefix    netip.Prefix
	origin    uint32
	peer      uint32
}

type aggHead struct {
	minute    int64
	collector string
	v6        bool
}

type aggCount struct{ ann, wd uint64 }

type aggRow struct {
	aggKey
	aggCount
}

// aggregator counts events per (minute, collector, prefix, origin, peer AS).
// It is bounded by maxTuples: once full, further events are added to an
// existing tuple of the same minute, collector and IP version. The numbers of
// announcements and withdrawals stay exact; only the distinct counts of that
// minute become a lower bound, which Folded makes visible.
//
// The reader, the processor and the writer all add events, so it is locked.
type aggregator struct {
	mu        sync.Mutex
	tuples    map[aggKey]aggCount
	heads     map[aggHead]aggKey
	maxTuples int

	events atomic.Uint64 // events added
	folded atomic.Uint64 // events added to a foreign tuple because the table was full
	lost   atomic.Uint64 // events of tuples given up after repeated write errors
}

func newAggregator(maxTuples int) *aggregator {
	return &aggregator{tuples: map[aggKey]aggCount{}, heads: map[aggHead]aggKey{}, maxTuples: maxTuples}
}

func (a *aggregator) add(e *Event) {
	c := aggCount{}
	if e.Type == Announcement {
		c.ann = 1
	} else {
		c.wd = 1
	}
	key := aggKey{minute: e.At.Unix() - e.At.Unix()%60, collector: e.Collector, prefix: e.Prefix, origin: e.OriginASN, peer: e.PeerASN}
	a.events.Add(1)
	a.mu.Lock()
	a.addLocked(key, c)
	a.mu.Unlock()
}

func (a *aggregator) addLocked(key aggKey, c aggCount) {
	head := aggHead{minute: key.minute, collector: key.collector, v6: key.prefix.Addr().Is6()}
	cur, ok := a.tuples[key]
	if !ok && len(a.tuples) >= a.maxTuples {
		if first, has := a.heads[head]; has {
			key, cur = first, a.tuples[first]
			a.folded.Add(c.ann + c.wd)
		}
		// Without a tuple to fold into, this one is added even though the
		// table is full: at most one per minute, collector and IP version.
	}
	cur.ann += c.ann
	cur.wd += c.wd
	a.tuples[key] = cur
	if _, has := a.heads[head]; !has {
		a.heads[head] = key
	}
}

// take removes and returns the tuples of minutes that started before the
// given time.
func (a *aggregator) take(before time.Time) []aggRow {
	limit := before.Unix()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []aggRow
	for k, c := range a.tuples {
		if k.minute < limit {
			out = append(out, aggRow{k, c})
			delete(a.tuples, k)
		}
	}
	for h := range a.heads {
		if h.minute < limit {
			delete(a.heads, h)
		}
	}
	return out
}

// putBack returns tuples that could not be written. Tuples older than
// maxAge are given up and counted as lost.
func (a *aggregator) putBack(rows []aggRow, now time.Time, maxAge time.Duration) {
	oldest := now.Add(-maxAge).Unix()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range rows {
		if r.minute < oldest {
			a.lost.Add(r.ann + r.wd)
			continue
		}
		a.addLocked(r.aggKey, r.aggCount)
	}
}

func (a *aggregator) len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.tuples)
}

// ---------------------------------------------------------------------------
// ClickHouse writer
// ---------------------------------------------------------------------------

// chWriter buffers rows for routing_events and writes them in batches. It
// never blocks the processor: when a buffer is full the row is refused and
// the caller counts it in the aggregate instead. ClickHouse being down fills
// the buffers and is retried with backoff; it never stops the service.
type chWriter struct {
	conn  driver.Conn
	log   *slog.Logger
	clock Clock
	agg   *aggregator

	batchRows   int
	interval    time.Duration
	aggInterval time.Duration
	maxWatched  int
	maxGlobal   int

	mu      sync.Mutex
	watched []Event
	global  []Event
	wake    chan struct{}

	rowsWatched    atomic.Uint64 // rows written with watched=1
	rowsGlobal     atomic.Uint64
	batches        atomic.Uint64
	aggRows        atomic.Uint64 // rows written to routing_stats_in
	aggEvents      atomic.Uint64 // events those rows stand for
	writeErrors    atomic.Uint64
	droppedWatched atomic.Uint64 // raw rows refused because the buffer was full
	droppedGlobal  atomic.Uint64
	lastSuccess    atomic.Int64
	lastErrorAt    atomic.Int64
	lastError      atomic.Value // string
}

func newCHWriter(conn driver.Conn, log *slog.Logger, clock Clock, agg *aggregator, opt Options) *chWriter {
	w := &chWriter{
		conn: conn, log: log, clock: clock, agg: agg,
		batchRows: opt.WriteBatchRows, interval: opt.WriteInterval, aggInterval: opt.AggFlushInterval,
		maxWatched: opt.WriterWatchedRows, maxGlobal: opt.WriterGlobalRows,
		wake: make(chan struct{}, 1),
	}
	w.lastError.Store("")
	return w
}

// addWatched queues a row of the watch tier. It returns false if the buffer
// is full; the event is then only counted.
func (w *chWriter) addWatched(e *Event) bool {
	w.mu.Lock()
	if len(w.watched) >= w.maxWatched {
		w.mu.Unlock()
		w.droppedWatched.Add(1)
		w.agg.add(e)
		return false
	}
	w.watched = append(w.watched, *e)
	full := len(w.watched)+len(w.global) >= w.batchRows
	w.mu.Unlock()
	if full {
		w.signal()
	}
	return true
}

// addGlobal queues a raw row of the global tier.
func (w *chWriter) addGlobal(e *Event) bool {
	w.mu.Lock()
	if len(w.global) >= w.maxGlobal {
		w.mu.Unlock()
		w.droppedGlobal.Add(1)
		w.agg.add(e)
		return false
	}
	w.global = append(w.global, *e)
	full := len(w.watched)+len(w.global) >= w.batchRows
	w.mu.Unlock()
	if full {
		w.signal()
	}
	return true
}

func (w *chWriter) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *chWriter) buffered() (watched, global int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watched), len(w.global)
}

func (w *chWriter) noteError(err error) {
	// The message first: a reader that sees the count must also see the message.
	w.lastError.Store(err.Error())
	w.lastErrorAt.Store(w.clock.Now().UnixNano())
	w.writeErrors.Add(1)
}

// run writes until ctx ends, then tries once more to write what is buffered.
func (w *chWriter) run(ctx context.Context) {
	tick := time.NewTicker(w.interval)
	defer tick.Stop()
	aggTick := time.NewTicker(w.aggInterval)
	defer aggTick.Stop()

	var failures int
	var notBefore time.Time
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			for i := 0; i < 50; i++ {
				n, err := w.flushRows(final)
				if err != nil || n == 0 {
					break
				}
			}
			_ = w.flushAgg(final, w.clock.Now().Add(time.Hour))
			cancel()
			return
		case <-aggTick.C:
			if err := w.flushAgg(ctx, w.clock.Now()); err != nil && ctx.Err() == nil {
				w.log.Warn("routing: writing aggregate counts to ClickHouse failed, will retry", "error", err)
			}
			continue
		case <-tick.C:
		case <-w.wake:
		}
		now := w.clock.Now()
		if now.Before(notBefore) {
			continue
		}
		for {
			n, err := w.flushRows(ctx)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				failures++
				delay := backoffDelay(time.Second, 30*time.Second, failures)
				notBefore = w.clock.Now().Add(delay)
				if failures == 1 || failures%20 == 0 {
					bw, bg := w.buffered()
					w.log.Warn("routing: writing events to ClickHouse failed, will retry",
						"error", err, "failures", failures, "buffered_watched", bw, "buffered_global", bg)
				}
				break
			}
			if failures > 0 && n > 0 {
				w.log.Info("routing: writing events to ClickHouse works again", "after_failures", failures)
				failures = 0
			}
			if n < w.batchRows {
				break
			}
		}
	}
}

const insertEvents = `INSERT INTO routing_events (at, source, collector, peer_asn, peer_ip, type, prefix, prefix_len, ip_version, origin_asn, as_path, as_path_len, communities, next_hop, rpki, watched, as_set)`

// flushRows writes one batch, watched rows first, and returns its size. On
// an error the rows stay buffered.
func (w *chWriter) flushRows(ctx context.Context) (int, error) {
	w.mu.Lock()
	nw := min(len(w.watched), w.batchRows)
	ng := min(len(w.global), w.batchRows-nw)
	rows := make([]Event, 0, nw+ng)
	rows = append(rows, w.watched[:nw]...)
	rows = append(rows, w.global[:ng]...)
	w.mu.Unlock()
	if len(rows) == 0 {
		return 0, nil
	}
	if err := w.insertEvents(ctx, rows, nw); err != nil {
		w.noteError(err)
		return 0, err
	}
	// Rows are only ever appended, so the first nw and ng entries are still
	// the ones that were written.
	w.mu.Lock()
	w.watched = append(w.watched[:0], w.watched[nw:]...)
	w.global = append(w.global[:0], w.global[ng:]...)
	w.mu.Unlock()
	w.rowsWatched.Add(uint64(nw))
	w.rowsGlobal.Add(uint64(ng))
	w.batches.Add(1)
	w.lastSuccess.Store(w.clock.Now().UnixNano())
	return len(rows), nil
}

func (w *chWriter) insertEvents(ctx context.Context, rows []Event, watched int) error {
	if w.conn == nil {
		return errNoClickHouse
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	batch, err := w.conn.PrepareBatch(ctx, insertEvents)
	if err != nil {
		return err
	}
	defer func() { _ = batch.Abort() }()
	for i := range rows {
		e := &rows[i]
		communities := make([]string, len(e.Communities))
		for j, c := range e.Communities {
			communities[j] = c.String()
		}
		path := e.Path
		if path == nil {
			path = []uint32{}
		}
		rpki := string(e.RPKI)
		if e.Type == Withdrawal {
			rpki = "" // a withdrawal has no origin to validate
		}
		var isWatched, asSet uint8
		if i < watched {
			isWatched = 1
		}
		if e.PathHasSet {
			asSet = 1
		}
		if err := batch.Append(
			e.At, e.source(), e.Collector, e.PeerASN, e.PeerIP.String(), e.Type.String(),
			e.Prefix.String(), uint8(e.Prefix.Bits()), e.IPVersion(), e.OriginASN,
			path, uint8(min(e.PathLen, 255)), communities, e.NextHop, rpki, isWatched, asSet,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}

// flushAgg writes the tuples of all minutes that ended before the given time.
func (w *chWriter) flushAgg(ctx context.Context, before time.Time) error {
	rows := w.agg.take(before.Truncate(time.Minute))
	if len(rows) == 0 {
		return nil
	}
	err := w.insertAgg(ctx, rows)
	if err != nil {
		w.noteError(err)
		w.agg.putBack(rows, w.clock.Now(), time.Hour)
		return err
	}
	var events uint64
	for _, r := range rows {
		events += r.ann + r.wd
	}
	w.aggRows.Add(uint64(len(rows)))
	w.aggEvents.Add(events)
	w.lastSuccess.Store(w.clock.Now().UnixNano())
	return nil
}

func (w *chWriter) insertAgg(ctx context.Context, rows []aggRow) error {
	if w.conn == nil {
		return errNoClickHouse
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	batch, err := w.conn.PrepareBatch(ctx, `INSERT INTO routing_stats_in (bucket, collector, ip_version, prefix, origin_asn, peer_asn, announcements, withdrawals)`)
	if err != nil {
		return err
	}
	defer func() { _ = batch.Abort() }()
	for _, r := range rows {
		version := uint8(4)
		if r.prefix.Addr().Is6() {
			version = 6
		}
		if err := batch.Append(time.Unix(r.minute, 0).UTC(), r.collector, version, r.prefix.String(), r.origin, r.peer, r.ann, r.wd); err != nil {
			return err
		}
	}
	return batch.Send()
}
