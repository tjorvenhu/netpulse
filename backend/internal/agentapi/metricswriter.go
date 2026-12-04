package agentapi

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// metricsWriter batches node_metrics rows into ClickHouse. Heartbeats never
// wait for it: when ClickHouse is slow or down, rows beyond the buffer are
// dropped and counted. Node metrics are diagnostics, not measurements.
type metricsWriter struct {
	conn   driver.Conn
	logger *slog.Logger

	mu      sync.Mutex
	buf     []metricsRow
	dropped atomic.Uint64
}

const (
	metricsBufferMax     = 50_000
	metricsFlushInterval = 2 * time.Second
)

func newMetricsWriter(conn driver.Conn, logger *slog.Logger) *metricsWriter {
	return &metricsWriter{conn: conn, logger: logger}
}

func (m *metricsWriter) add(row metricsRow) {
	if m.conn == nil {
		return
	}
	m.mu.Lock()
	if len(m.buf) >= metricsBufferMax {
		m.mu.Unlock()
		m.dropped.Add(1)
		return
	}
	m.buf = append(m.buf, row)
	m.mu.Unlock()
}

func (m *metricsWriter) run(ctx context.Context) {
	if m.conn == nil {
		return
	}
	t := time.NewTicker(metricsFlushInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = m.flush(c)
			cancel()
			return
		case <-t.C:
			if err := m.flush(ctx); err != nil && ctx.Err() == nil {
				m.logger.Warn("node metrics not written", "error", err, "dropped_total", m.dropped.Load())
			}
		}
	}
}

// flush writes the buffered rows. On failure the rows are put back as far as
// the buffer allows.
func (m *metricsWriter) flush(ctx context.Context) error {
	if m.conn == nil {
		return nil
	}
	m.mu.Lock()
	rows := m.buf
	m.buf = nil
	m.mu.Unlock()
	if len(rows) == 0 {
		return nil
	}
	err := m.insert(ctx, rows)
	if err != nil {
		m.mu.Lock()
		if room := metricsBufferMax - len(m.buf); room > 0 {
			if len(rows) > room {
				m.dropped.Add(uint64(len(rows) - room))
				rows = rows[len(rows)-room:]
			}
			m.buf = append(rows, m.buf...)
		} else {
			m.dropped.Add(uint64(len(rows)))
		}
		m.mu.Unlock()
	}
	return err
}

func (m *metricsWriter) insert(ctx context.Context, rows []metricsRow) error {
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	batch, err := m.conn.PrepareBatch(c, `INSERT INTO node_metrics (
		node_id, at, status, agent_state, agent_version, cpu_percent, memory_rss_mb, queue_results, queue_dropped,
		measurements_total, measurements_ok, measurements_fail, measurements_skip, traffic_bytes_hour,
		traffic_bytes_day, clock_offset_ms, heartbeat_gap_ms, plan_in_sync)`)
	if err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		offset := r.clockOffset
		if err := batch.Append(r.nodeID, r.at, r.status, r.agentState, r.agentVersion, r.cpu, r.rss, r.queue, r.dropped,
			r.total, r.ok, r.fail, r.skip, r.trafficHour, r.trafficDay, &offset, r.gapMs, r.inSync); err != nil {
			_ = batch.Abort()
			return err
		}
	}
	return batch.Send()
}
