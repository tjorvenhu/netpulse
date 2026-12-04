package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for: %s", timeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestWorker feeds the stream directly, the way the agent API does, and
// checks what the worker makes of good, late, untrusted, repeated and broken
// messages.
func TestWorker(t *testing.T) {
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

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec: %v\n%s", err, sql)
		}
	}
	node := func(name, trust, health string) uuid.UUID {
		id := platform.NewID()
		exec(`INSERT INTO nodes (id, name, public_id, status, trust_level, health, ownership, country, continent, region_code, asn, network_type)
		      VALUES ($1, $2, $3, 'online', $4, $5, 'platform', 'DE', 'EU', 'HE', 64500, 'DC')`, id, name, "np-"+name, trust, health)
		return id
	}
	trusted := node("DE-FRA-DC-001", "trusted", "ok")
	quarantined := node("DE-FRA-DC-002", "quarantined", "ok")
	suspicious := node("DE-FRA-DC-003", "trusted", "suspicious")
	provider, target := platform.NewID(), platform.NewID()
	exec(`INSERT INTO providers (id, slug, name, kind) VALUES ($1, 'example-dns', 'Example DNS', 'dns')`, provider)
	exec(`INSERT INTO targets (id, slug, name, category, provider_id, host, country, status) VALUES ($1, 'resolver', 'Resolver', 'dns_resolver', $2, '192.0.2.1', 'US', 'approved')`, target, provider)
	plan, task := platform.NewID(), platform.NewID()
	exec(`INSERT INTO measurement_plans (id, name, measurement_type) VALUES ($1, 'p', 'ping')`, plan)
	exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket)
	      VALUES ($1, $2, $3, $4, 'ping', 60, 5000, 'global_reference')`, task, trusted, target, plan)

	var mu sync.Mutex
	var sampled []ingest.MeasurementEvent
	if _, err := b.Subscribe(ctx, bus.SubjectMeasurement, func(_ context.Context, m bus.Message) error {
		var ev ingest.MeasurementEvent
		if err := m.Decode(&ev); err != nil {
			return err
		}
		mu.Lock()
		sampled = append(sampled, ev)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	reg := prometheus.NewRegistry()
	checks := health.NewRegistry(time.Now)
	worker, err := ingest.New(ingest.Deps{
		Pool: pool, ClickHouse: ch, Stream: b, Logger: logger, Metrics: reg, Health: checks,
		Config: ingest.Config{FlushInterval: 100 * time.Millisecond, MaxDeliver: 2, SampleRate: 0.5, NodeTouch: 100 * time.Millisecond},
	})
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
	ping := func(targetID uuid.UUID, taskID string, started time.Time) protocol.Result {
		return protocol.Result{
			ID: platform.NewID().String(), TaskID: taskID, Target: targetID.String(), Type: protocol.TypePing,
			ScheduledAt: started, StartedAt: started, DurationMs: 1000, IPVersion: 4, ResolvedIP: "192.0.2.1", Success: true,
			Ping: &protocol.PingResult{Method: "icmp_raw", Sent: 4, Received: 4, MinMs: 9, AvgMs: 10, MedianMs: 10, MaxMs: 11},
		}
	}
	publish := func(msgID string, nodeID uuid.UUID, res protocol.Result) {
		t.Helper()
		data, err := bus.EncodeEnvelope(&bus.ResultEnvelope{
			V: bus.EnvelopeVersion, BatchID: platform.NewID().String(), NodeID: nodeID.String(), SentAt: now, ReceivedAt: now, Results: []protocol.Result{res},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.PublishResults(ctx, nodeID.String(), []bus.ResultMessage{{ID: msgID, Data: data}}); err != nil {
			t.Fatal(err)
		}
	}
	quality := func(resultID string) uint8 {
		t.Helper()
		var q uint8
		if err := ch.QueryRow(ctx, `SELECT quality FROM measurements WHERE result_id = ?`, resultID).Scan(&q); err != nil {
			t.Fatalf("quality of %s: %v", resultID, err)
		}
		return q
	}
	count := func(sql string, args ...any) uint64 {
		t.Helper()
		var n uint64
		if err := ch.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("clickhouse: %v\n%s", err, sql)
		}
		return n
	}

	good := ping(target, task.String(), now.Add(-2*time.Second))
	late := ping(target, task.String(), now.Add(-2*time.Hour))
	fromQuarantined := ping(target, "", now.Add(-2*time.Second))
	fromSuspicious := ping(target, "", now.Add(-2*time.Second))
	deletedTarget := ping(platform.NewID(), "", now.Add(-2*time.Second))
	unknownNode := ping(target, "", now.Add(-2*time.Second))

	publish(good.ID, trusted, good)
	publish(late.ID, trusted, late)
	publish(fromQuarantined.ID, quarantined, fromQuarantined)
	publish(fromSuspicious.ID, suspicious, fromSuspicious)
	publish(deletedTarget.ID, trusted, deletedTarget)

	eventually(t, 20*time.Second, "5 rows in measurements", func() bool { return count(`SELECT count() FROM measurements`) == 5 })
	for id, want := range map[string]uint8{good.ID: 100, late.ID: 85, fromQuarantined.ID: 0, fromSuspicious.ID: 40, deletedTarget.ID: 100} {
		if got := quality(id); got != want {
			t.Errorf("quality of %s = %d, want %d", id, got, want)
		}
	}
	var category, provSlug, targetCountry, bucketName, nodeRegion string
	if err := ch.QueryRow(ctx, `SELECT target_category, target_provider, target_country, bucket, node_region FROM measurements WHERE result_id = ?`, good.ID).
		Scan(&category, &provSlug, &targetCountry, &bucketName, &nodeRegion); err != nil {
		t.Fatal(err)
	}
	if category != "dns_resolver" || provSlug != "example-dns" || targetCountry != "US" || bucketName != "global_reference" || nodeRegion != "HE" {
		t.Fatalf("enrichment: %s %s %s %s %s", category, provSlug, targetCountry, bucketName, nodeRegion)
	}
	// The target was deleted after the result was accepted: the measurement
	// is kept, its target dimensions are empty.
	if err := ch.QueryRow(ctx, `SELECT target_category, node_country FROM measurements WHERE result_id = ?`, deletedTarget.ID).Scan(&category, &targetCountry); err != nil {
		t.Fatal(err)
	}
	if category != "" || targetCountry != "DE" {
		t.Fatalf("result of a deleted target: category=%q node_country=%q", category, targetCountry)
	}

	// Rollups leave out everything below quality 50: of the four results for
	// the target, only the two of the trusted, unsuspicious node count.
	eventually(t, 10*time.Second, "agg_1m holds exactly the results with quality >= 50", func() bool {
		return count(`SELECT countMerge(total) FROM agg_1m WHERE target_id = ?`, target.String()) == 2
	})
	if n := count(`SELECT uniqMerge(nodes) FROM agg_1m WHERE target_id = ?`, target.String()); n != 1 {
		t.Fatalf("nodes in agg_1m = %d, want 1", n)
	}

	// The same result under another message ID (a redelivery whose
	// acknowledgement was lost looks like this to the worker) is not stored
	// twice.
	publish("redelivery-"+good.ID, trusted, good)
	// Poison: a payload that is no envelope, and a result of a node that does
	// not exist. Both end in the dead letter stream after MaxDeliver attempts,
	// and the results around them are not held up.
	if _, err := b.PublishResults(ctx, trusted.String(), []bus.ResultMessage{{ID: "garbage", Data: []byte("this is not an envelope")}}); err != nil {
		t.Fatal(err)
	}
	publish(unknownNode.ID, platform.NewID(), unknownNode)
	after := ping(target, task.String(), now.Add(-time.Second))
	publish(after.ID, trusted, after)

	eventually(t, 20*time.Second, "result behind the poison messages", func() bool {
		return count(`SELECT count() FROM measurements WHERE result_id = ?`, after.ID) == 1
	})
	eventually(t, 30*time.Second, "2 dead letters", func() bool {
		n, err := b.StreamMessages(ctx, bus.StreamDLQ)
		return err == nil && n == 2
	})
	eventually(t, 10*time.Second, "empty result stream", func() bool {
		n, err := b.ResultsBacklog(ctx)
		return err == nil && n == 0
	})
	if n := count(`SELECT count() FROM measurements`); n != 6 {
		t.Fatalf("rows = %d, want 6 (no duplicate, no poison)", n)
	}
	if n := count(`SELECT count() FROM measurements WHERE result_id = ?`, good.ID); n != 1 {
		t.Fatalf("redelivered result stored %d times", n)
	}

	for outcome, want := range map[string]float64{"stored": 6, "duplicate": 1, "dead_lettered": 2, "retried": 2} {
		if got := counterValue(t, reg, "netpulse_ingest_results_total", outcome); got != want {
			t.Errorf("netpulse_ingest_results_total{outcome=%q} = %v, want %v", outcome, got, want)
		}
	}

	// Sampled live events: every second stored result at a rate of 0.5.
	eventually(t, 5*time.Second, "3 sampled events", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sampled) == 3
	})
	mu.Lock()
	ev := sampled[0]
	mu.Unlock()
	if ev.NodeCountry != "DE" || ev.Type != "ping" || ev.LatencyMs == nil || *ev.LatencyMs != 10 || ev.TargetID == "" {
		t.Fatalf("sampled event: %+v", ev)
	}

	// last_result_at follows the stored results.
	eventually(t, 5*time.Second, "last_result_at", func() bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE last_result_at IS NOT NULL AND first_result_at IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 3
	})

	statuses := checks.Snapshot(ctx)
	if len(statuses) != 1 || statuses[0].Name != "ingest" || statuses[0].State != health.StateOK {
		t.Fatalf("health: %+v", statuses)
	}
}

// counterValue reads a counter with one label from a registry, 0 when absent.
func counterValue(t *testing.T, reg *prometheus.Registry, name, label string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetValue() == label {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}
