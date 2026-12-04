package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Late resends outside the JetStream duplicate window: copies of the same
// results under other message IDs, processed by two workers at once and, a
// while later, by a third that never saw the first copies. Every result is
// stored once.
func TestLateResendsAreStoredOnce(t *testing.T) {
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	url, prefix := testdb.NATS(t)
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: logger})
	if err != nil {
		cancel()
		t.Fatal(err)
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
	seen, err := b.Store(ctx, bus.BucketResultsSeen, bus.StoreOptions{TTL: ingest.SeenTTL})
	if err != nil {
		t.Fatal(err)
	}

	node, target := platform.NewID(), platform.NewID()
	if _, err := pool.Exec(ctx, `INSERT INTO nodes (id, name, public_id, status, trust_level, health, ownership, country, continent, region_code, asn, network_type)
		VALUES ($1, 'DE-FRA-DC-001', 'np-1', 'online', 'trusted', 'ok', 'platform', 'DE', 'EU', 'HE', 64500, 'DC')`, node); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO targets (id, slug, name, category, host, country, status)
		VALUES ($1, 'resolver', 'Resolver', 'dns_resolver', '192.0.2.1', 'US', 'approved')`, target); err != nil {
		t.Fatal(err)
	}

	type workerRun struct {
		stop func()
		reg  *prometheus.Registry
	}
	start := func() workerRun {
		reg := prometheus.NewRegistry()
		w, err := ingest.New(ingest.Deps{Pool: pool, ClickHouse: ch, Stream: b, Logger: logger, Metrics: reg, Seen: seen,
			Config: ingest.Config{BatchSize: 1, FlushInterval: 50 * time.Millisecond}})
		if err != nil {
			t.Fatal(err)
		}
		wctx, cancelWorker := context.WithCancel(ctx)
		done := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done)
			if err := w.Run(wctx); err != nil && wctx.Err() == nil {
				t.Errorf("worker: %v", err)
			}
		}()
		// A worker that is still fetching while the next copy is published
		// would hold a message until the acknowledgement times out.
		return workerRun{func() { cancelWorker(); <-done }, reg}
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	results := make([]protocol.Result, 40)
	for i := range results {
		started := now.Add(-time.Hour - time.Duration(i)*time.Second)
		results[i] = protocol.Result{
			ID: platform.NewID().String(), Target: target.String(), Type: protocol.TypePing,
			ScheduledAt: started, StartedAt: started, DurationMs: 1000, IPVersion: 4, Success: true,
			Ping: &protocol.PingResult{Method: "icmp_raw", Sent: 4, Received: 4, MinMs: 9, AvgMs: 10, MedianMs: 10, MaxMs: 11},
		}
	}
	// A message ID other than the first copy's stands for a resend after
	// the duplicate window: JetStream takes both. The copies of a result
	// follow each other, so that two workers take them at the same time.
	publish := func(copyNames ...string) {
		t.Helper()
		var msgs []bus.ResultMessage
		for _, r := range results {
			for _, copyName := range copyNames {
				data, err := bus.EncodeEnvelope(&bus.ResultEnvelope{V: bus.EnvelopeVersion, BatchID: copyName, NodeID: node.String(),
					SentAt: now, ReceivedAt: now, Results: []protocol.Result{r}})
				if err != nil {
					t.Fatal(err)
				}
				msgs = append(msgs, bus.ResultMessage{ID: copyName + "-" + r.ID, Data: data})
			}
		}
		dup, err := b.PublishResults(ctx, node.String(), msgs)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dup {
			if d {
				t.Fatal("JetStream treated a copy as duplicate: the test needs distinct message IDs")
			}
		}
	}
	count := func(sql string) uint64 {
		t.Helper()
		var n uint64
		if err := ch.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	drained := func() bool {
		n, err := b.ResultsBacklog(ctx)
		return err == nil && n == 0
	}

	w1, w2 := start(), start()
	publish("first", "second")
	eventually(t, 30*time.Second, "backlog drained", drained)
	eventually(t, 10*time.Second, "40 rows", func() bool { return count(`SELECT count() FROM measurements`) >= 40 })
	time.Sleep(300 * time.Millisecond)
	if n, u := count(`SELECT count() FROM measurements`), count(`SELECT uniqExact(result_id) FROM measurements`); n != 40 || u != 40 {
		t.Fatalf("two workers on two copies stored %d rows of %d results", n, u)
	}
	w1.stop()
	w2.stop()

	// A third copy, later, for a worker that has nothing in memory.
	w3 := start()
	publish("third")
	eventually(t, 30*time.Second, "third copy handled", func() bool {
		return drained() && counterValue(t, w3.reg, "netpulse_ingest_late_results_total", "duplicate") == 40
	})
	if n := count(`SELECT count() FROM measurements`); n != 40 {
		t.Fatalf("after the third copy: %d rows", n)
	}
	if got := counterValue(t, w3.reg, "netpulse_ingest_late_results_total", "checked"); got != 40 {
		t.Errorf("checked = %v, want 40", got)
	}
}
