package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestWorkerThroughput checks that a throughput result lands in measurements
// and in throughputs, and that a failed test has no rate rather than 0.
func TestWorkerThroughput(t *testing.T) {
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	url, prefix := testdb.NATS(t)
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: logger})
	if err != nil {
		cancel()
		t.Fatalf("nats: %v", err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		c, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		b.DeleteStreams(c)
		b.Close()
	})
	if err := b.EnsureStreams(ctx); err != nil {
		t.Fatal(err)
	}

	node, target := platform.NewID(), platform.NewID()
	for _, sql := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO nodes (id, name, public_id, status, trust_level, health, ownership, country, continent, asn, network_type)
			VALUES ($1, 'DE-FRA-RES-001', 'np-tp', 'online', 'trusted', 'ok', 'community', 'DE', 'EU', 3320, 'RES')`, []any{node}},
		{`INSERT INTO targets (id, slug, name, category, host, status, is_anchor, approval_basis)
			VALUES ($1, 'speed-fra', 'Speed FRA', 'throughput', 'speed-fra.netpulse.example', 'approved', true, 'own_infrastructure')`, []any{target}},
	} {
		if _, err := pool.Exec(ctx, sql.q, sql.args...); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}

	worker, err := ingest.New(ingest.Deps{Pool: pool, ClickHouse: ch, Stream: b, Logger: logger, Config: ingest.Config{FlushInterval: 100 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := worker.Run(ctx); err != nil && ctx.Err() == nil {
			t.Errorf("worker: %v", err)
		}
	}()

	now := time.Now().UTC().Truncate(time.Millisecond)
	retrans := int64(7)
	ok := protocol.Result{
		ID: platform.NewID().String(), Target: target.String(), Type: protocol.TypeThroughput,
		ScheduledAt: now.Add(-time.Second), StartedAt: now.Add(-time.Second), DurationMs: 2100, IPVersion: 6, Success: true,
		BytesReceived: 26_300_000, BytesSent: 4000,
		Throughput: &protocol.ThroughputResult{Direction: "download", HTTPVersion: "2", Streams: 2, Bytes: 26_214_400,
			TransferMs: 2000, Mbps: 104.858, TTFBMs: 11.5, ConnectMs: 3.2, TLSMs: 7.4, TCPRetransmits: &retrans, LimitedBy: "bytes"},
	}
	failed := protocol.Result{
		ID: platform.NewID().String(), Target: target.String(), Type: protocol.TypeThroughput,
		ScheduledAt: now.Add(-time.Second), StartedAt: now.Add(-time.Second), DurationMs: 300, IPVersion: 4,
		ErrorClass: protocol.ErrHTTPStatus, ErrorDetail: "endpoint busy",
		Throughput: &protocol.ThroughputResult{Direction: "upload", HTTPVersion: "1.1", Streams: 1, FailedPhase: "hello"},
	}
	refused := protocol.Result{
		ID: platform.NewID().String(), Target: target.String(), Type: protocol.TypeThroughput,
		ScheduledAt: now, StartedAt: now, ErrorClass: protocol.ErrLocalLimit, ErrorDetail: "daily budget used up",
	}
	data, err := bus.EncodeEnvelope(&bus.ResultEnvelope{V: bus.EnvelopeVersion, BatchID: platform.NewID().String(), NodeID: node.String(),
		SentAt: now, ReceivedAt: now, Results: []protocol.Result{ok, failed, refused}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.PublishResults(ctx, node.String(), []bus.ResultMessage{{ID: ok.ID, Data: data}}); err != nil {
		t.Fatal(err)
	}

	count := func(sql string, args ...any) uint64 {
		t.Helper()
		var n uint64
		if err := ch.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("clickhouse: %v\n%s", err, sql)
		}
		return n
	}
	eventually(t, 20*time.Second, "3 measurements", func() bool { return count(`SELECT count() FROM measurements WHERE type = 'throughput'`) == 3 })
	if n := count(`SELECT count() FROM throughputs`); n != 2 {
		t.Fatalf("throughput rows = %d, want 2 (the refusal without detail has none)", n)
	}

	var (
		direction, version, limited, country, network string
		bytes                                         uint64
		mbps                                          *float64
		ttfb                                          *float32
		retransmits                                   *uint32
		asn                                           uint32
		quality                                       uint8
	)
	if err := ch.QueryRow(ctx, `SELECT direction, http_version, limited_by, node_country, node_network_type, bytes, mbps, ttfb_ms, tcp_retransmits, node_asn, quality
		FROM throughputs WHERE result_id = ?`, ok.ID).Scan(&direction, &version, &limited, &country, &network, &bytes, &mbps, &ttfb, &retransmits, &asn, &quality); err != nil {
		t.Fatal(err)
	}
	if direction != "download" || version != "2" || limited != "bytes" || country != "DE" || network != "RES" || bytes != 26_214_400 ||
		mbps == nil || *mbps != 104.858 || ttfb == nil || retransmits == nil || *retransmits != 7 || asn != 3320 || quality != 100 {
		t.Fatalf("row = %s %s %s %s %s %d %v %v %v %d %d", direction, version, limited, country, network, bytes, mbps, ttfb, retransmits, asn, quality)
	}
	var phase string
	if err := ch.QueryRow(ctx, `SELECT mbps, transfer_ms IS NULL, failed_phase FROM throughputs WHERE result_id = ?`, failed.ID).Scan(&mbps, new(uint8), &phase); err != nil {
		t.Fatal(err)
	}
	if mbps != nil || phase != "hello" {
		t.Fatalf("failed test: mbps %v, phase %q", mbps, phase)
	}
	var latency *float32
	var category string
	if err := ch.QueryRow(ctx, `SELECT latency_ms, target_category FROM measurements WHERE result_id = ?`, ok.ID).Scan(&latency, &category); err != nil {
		t.Fatal(err)
	}
	if latency != nil || category != "throughput" {
		t.Fatalf("measurement row: latency %v, category %q", latency, category)
	}
}
