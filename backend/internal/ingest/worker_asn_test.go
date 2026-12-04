package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// TestWorkerTracerouteASNs runs the worker with the cached ASN lookup the
// server wires in and checks that the hops and the AS path of a traceroute
// carry the origin ASes.
func TestWorkerTracerouteASNs(t *testing.T) {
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
			VALUES ($1, 'DE-FRA-RES-001', 'np-asn', 'online', 'trusted', 'ok', 'community', 'DE', 'EU', 3320, 'RES')`, []any{node}},
		{`INSERT INTO targets (id, slug, name, category, host, country, status) VALUES ($1, 'quad9', 'Quad9', 'dns_resolver', 'dns.quad9.net', 'CH', 'approved')`, []any{target}},
	} {
		if _, err := pool.Exec(ctx, sql.q, sql.args...); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}

	known := map[string]uint32{"80.150.1.1": 3320, "80.150.1.2": 3320, "62.115.1.1": 1299, "9.9.9.9": 19281}
	lookups := 0
	var mu sync.Mutex
	asns := geoip.NewASNCache(func(_ context.Context, ip netip.Addr) (uint32, error) {
		mu.Lock()
		lookups++
		mu.Unlock()
		if asn, ok := known[ip.String()]; ok {
			return asn, nil
		}
		return 0, geoip.ErrNotFound
	}, geoip.ASNCacheConfig{})

	worker, err := ingest.New(ingest.Deps{
		Pool: pool, ClickHouse: ch, Stream: b, Logger: logger, ASNLookup: asns.ASN,
		Config: ingest.Config{FlushInterval: 100 * time.Millisecond},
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
	hop := func(ttl int, addr string) protocol.TracerouteHop {
		h := protocol.TracerouteHop{TTL: ttl, RTTsMs: []float64{float64(ttl)}, Replies: 1}
		if addr != "" {
			h.Addrs = []string{addr}
		}
		return h
	}
	res := protocol.Result{
		ID: platform.NewID().String(), Target: target.String(), Type: protocol.TypeTraceroute,
		ScheduledAt: now.Add(-time.Second), StartedAt: now.Add(-time.Second), DurationMs: 900, IPVersion: 4, ResolvedIP: "9.9.9.9", Success: true,
		Traceroute: &protocol.TracerouteResult{Method: "udp", Reached: true, HopCount: 6, Hops: []protocol.TracerouteHop{
			hop(1, "192.168.178.1"), hop(2, "80.150.1.1"), hop(3, "80.150.1.2"), hop(4, ""), hop(5, "62.115.1.1"), hop(6, "9.9.9.9"),
		}},
	}
	data, err := bus.EncodeEnvelope(&bus.ResultEnvelope{V: bus.EnvelopeVersion, BatchID: platform.NewID().String(), NodeID: node.String(),
		SentAt: now, ReceivedAt: now, Results: []protocol.Result{res}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.PublishResults(ctx, node.String(), []bus.ResultMessage{{ID: res.ID, Data: data}}); err != nil {
		t.Fatal(err)
	}

	var (
		path    []uint32
		hash    string
		hopASNs []uint32
	)
	eventually(t, 20*time.Second, "traceroute row", func() bool {
		err := ch.QueryRow(ctx, `SELECT as_path, as_path_hash, hops.asn FROM traceroutes WHERE result_id = ?`, res.ID).Scan(&path, &hash, &hopASNs)
		return err == nil
	})
	want := []uint32{3320, 1299, 19281}
	if len(path) != len(want) || path[0] != want[0] || path[1] != want[1] || path[2] != want[2] || hash == "" {
		t.Fatalf("as_path = %v (%q), want %v", path, hash, want)
	}
	wantHops := []uint32{0, 3320, 3320, 0, 1299, 19281}
	for i := range wantHops {
		if i >= len(hopASNs) || hopASNs[i] != wantHops[i] {
			t.Fatalf("hops.asn = %v, want %v", hopASNs, wantHops)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if lookups != 4 {
		t.Fatalf("lookups = %d, want 4 (private and silent hops are not asked)", lookups)
	}
}
