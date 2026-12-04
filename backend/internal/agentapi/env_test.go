package agentapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
	"github.com/tjorvenhu/netpulse/backend/internal/ingest"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	testAudience  = "agents.netpulse.test"
	testPublicURL = "https://netpulse.test"

	ipFrankfurt  = "198.51.100.10" // DE, Frankfurt, AS64500, datacenter
	ipFrankfurt2 = "198.51.100.20" // same network, other address
	ipAmsterdam  = "203.0.113.5"   // NL, Amsterdam, AS64501, datacenter
	ipUnknown    = "192.0.2.77"    // not in the GeoIP table
)

func testGeo() geoip.Static {
	frankfurt := geoip.Info{
		Country: "DE", Continent: "EU", RegionCode: "HE", RegionName: "Hesse", City: "Frankfurt", Timezone: "Europe/Berlin",
		HasCoordinates: true, Latitude: 50.11, Longitude: 8.68, AccuracyKm: 50, Confidence: 0.8, Source: "test",
		ASN: 64500, ASName: "EXAMPLE-DC", ISP: "Example Hosting", Prefix: netip.MustParsePrefix("198.51.100.0/24"),
		NetworkType: protocol.NetDatacenter, NetworkTypeSource: "test",
	}
	amsterdam := geoip.Info{
		Country: "NL", Continent: "EU", RegionCode: "NH", RegionName: "North Holland", City: "Amsterdam", Timezone: "Europe/Amsterdam",
		HasCoordinates: true, Latitude: 52.37, Longitude: 4.9, AccuracyKm: 50, Confidence: 0.8, Source: "test",
		ASN: 64501, ASName: "EXAMPLE-NL", ISP: "Example NL", Prefix: netip.MustParsePrefix("203.0.113.0/24"),
		NetworkType: protocol.NetDatacenter, NetworkTypeSource: "test",
	}
	return geoip.Static{
		netip.MustParseAddr(ipFrankfurt):  frankfurt,
		netip.MustParseAddr(ipFrankfurt2): frankfurt,
		netip.MustParseAddr(ipAmsterdam):  amsterdam,
	}
}

func testLocationCode(info geoip.Info) string {
	switch info.City {
	case "Frankfurt":
		return "FRA"
	case "Amsterdam":
		return "AMS"
	}
	return nodes.UnknownLocation
}

type envOpts struct {
	clock            platform.Clock
	publicEnrollment bool
	limits           agentapi.Limits
	results          func(real *bus.Bus) agentapi.ResultBus // wrap or replace the result stream
	ingest           bool                                   // run the ingest worker
	ingestConfig     ingest.Config
	debounce         time.Duration
	backpressure     int
	releaseKeys      []ed25519.PublicKey // with keys, releases are offered (no cache)
	throughputKey    []byte              // signs throughput tokens
	// internalEgress is Deps.InternalEgress: the public address of the host
	// for nodes on the internal listener.
	internalEgress func(context.Context) (netip.Addr, bool)
	geo            geoip.Resolver // nil: testGeo()
}

type env struct {
	t        *testing.T
	ctx      context.Context
	pool     *pgxpool.Pool
	ch       driver.Conn
	bus      *bus.Bus
	clock    platform.Clock
	settings *platform.Settings
	api      *agentapi.API
	srv      *httptest.Server
	logs     *syncBuffer

	mu      sync.Mutex
	events  []bus.Message
	sampled int
}

func (e *env) measurementEvents() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sampled
}

func (e *env) scanString(sql string, args ...any) string {
	e.t.Helper()
	var s string
	e.scan(sql, args, &s)
	return s
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// generous limits so that tests which are not about rate limiting never hit one.
var openLimits = agentapi.Limits{EnrollRequestsPerIPMinute: 100_000, NewPerIPHour: 100_000, NewPerPrefixHour: 100_000, NewGlobalHour: 100_000}

func newEnv(t *testing.T, o envOpts) *env {
	t.Helper()
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	natsURL, prefix := testdb.NATS(t)

	ctx, cancel := context.WithCancel(context.Background())
	e := &env{t: t, ctx: ctx, pool: pool, ch: ch, clock: o.clock, logs: &syncBuffer{}}
	if e.clock == nil {
		e.clock = platform.SystemClock()
	}
	logger := slog.New(slog.NewTextHandler(io.MultiWriter(e.logs), &slog.HandlerOptions{Level: slog.LevelDebug}))

	b, err := bus.Connect(bus.Options{URL: natsURL, Prefix: prefix, Logger: logger, DedupWindow: 2 * time.Minute, ResultsMaxBytes: 64 << 20})
	if err != nil {
		cancel()
		t.Fatalf("nats: %v", err)
	}
	e.bus = b
	if err := b.EnsureStreams(ctx); err != nil {
		cancel()
		t.Fatalf("streams: %v", err)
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

	if _, err := b.Subscribe(ctx, bus.SubjectNodeEvents+".>", func(_ context.Context, m bus.Message) error {
		e.mu.Lock()
		e.events = append(e.events, m)
		e.mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := b.Subscribe(ctx, bus.SubjectMeasurement, func(context.Context, bus.Message) error {
		e.mu.Lock()
		e.sampled++
		e.mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	e.settings = platform.NewSettings(pool, logger)
	if err := e.settings.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	sealer, err := platform.NewSealer(bytes.Repeat([]byte{7}, platform.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	trusted, _ := platform.ParseTrustedProxies("127.0.0.0/8, ::1")
	limits := o.limits
	if limits == (agentapi.Limits{}) {
		limits = openLimits
	}
	var results agentapi.ResultBus = b
	if o.results != nil {
		results = o.results(b)
	}
	var rel *releases.Service
	if len(o.releaseKeys) > 0 {
		rel = releases.New(releases.Deps{Keys: o.releaseKeys, Events: b, Clock: e.clock, Logger: logger, CacheTTL: -1})
	}
	var geo geoip.Resolver = testGeo()
	if o.geo != nil {
		geo = o.geo
	}
	e.api, err = agentapi.New(ctx, agentapi.Deps{
		Pool: pool, ClickHouse: ch, Results: results, Events: b, Settings: e.settings, Sealer: sealer,
		GeoIP: geo, Location: testLocationCode, Clock: e.clock, Logger: logger, Releases: rel,
		InternalEgress: o.internalEgress,
		Config: agentapi.Config{
			Audience: testAudience, PublicURL: testPublicURL, TrustedProxies: trusted,
			PublicEnrollment: o.publicEnrollment, Limits: limits, RenameDebounce: o.debounce, BackpressurePending: o.backpressure,
			ThroughputTokenKey: o.throughputKey,
		},
	})
	if err != nil {
		t.Fatalf("agentapi: %v", err)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = e.api.Run(ctx)
	}()

	if o.ingest {
		cfg := o.ingestConfig
		if cfg.FlushInterval == 0 {
			cfg.FlushInterval = 100 * time.Millisecond
		}
		if cfg.NodeTouch == 0 {
			cfg.NodeTouch = 150 * time.Millisecond
		}
		if cfg.SampleRate == 0 {
			cfg.SampleRate = 1
		}
		worker, err := ingest.New(ingest.Deps{Pool: pool, ClickHouse: ch, Stream: b, Clock: e.clock, Logger: logger, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := worker.Run(ctx); err != nil && ctx.Err() == nil {
				t.Errorf("ingest worker: %v", err)
			}
		}()
	}

	mux := http.NewServeMux()
	e.api.Mount(mux)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

// agent returns a new agent identity that appears to connect from ip.
func (e *env) agent(ip string) *agenttest.Client {
	c := agenttest.New(e.srv.URL, testAudience)
	c.HTTP = e.srv.Client()
	c.HTTP.Timeout = 60 * time.Second
	c.ForwardedFor = ip
	c.Now = e.clock.Now
	return c
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("exec %s: %v", strings.Fields(sql)[0], err)
	}
}

func (e *env) scan(sql string, args []any, dst ...any) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(dst...); err != nil {
		e.t.Fatalf("query %q: %v", sql, err)
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	e.scan(sql, args, &n)
	return n
}

func (e *env) setSetting(key, jsonValue string) {
	e.t.Helper()
	e.exec(`INSERT INTO system_settings (key, value) VALUES ($1, $2::jsonb)
	        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, jsonValue)
	if err := e.settings.Refresh(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// seedTarget inserts an approved target with a provider.
func (e *env) seedTarget(slug, category, host string) uuid.UUID {
	e.t.Helper()
	providerID := platform.NewID()
	e.exec(`INSERT INTO providers (id, slug, name, kind) VALUES ($1, $2, $3, 'dns')`, providerID, "prov-"+slug, "Provider "+slug)
	id := platform.NewID()
	e.exec(`INSERT INTO targets (id, slug, name, category, provider_id, host, country, protocols, ports, status, approval_basis, enabled)
	        VALUES ($1, $2, $3, $4, $5, $6, 'US', '{ping,dns,http,tcp,tls,traceroute}', '{443,53}', 'approved', 'public_service', true)`,
		id, slug, "Target "+slug, category, providerID, host)
	return id
}

// assign creates a plan template and an assignment like the scheduler does,
// including the new plan version on the node.
func (e *env) assign(nodeID string, targetID uuid.UUID, mtype string, intervalSec int, params string) uuid.UUID {
	e.t.Helper()
	planID := platform.NewID()
	e.exec(`INSERT INTO measurement_plans (id, name, status, measurement_type, bucket) VALUES ($1, $2, 'active', $3, 'regional')`,
		planID, "plan "+mtype+" "+planID.String()[:8], mtype)
	id := platform.NewID()
	e.exec(`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, params, interval_sec, timeout_ms, priority, bucket)
	        VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, 5000, 60, 'regional')`, id, nodeID, targetID, planID, mtype, params, intervalSec)
	e.exec(`UPDATE nodes SET plan_version = $2 WHERE id = $1`, nodeID, nodes.NewPlanVersion())
	return id
}

func (e *env) eventsOf(kind string) []bus.Message {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []bus.Message
	for _, m := range e.events {
		if m.Subject == bus.NodeSubject(kind) {
			out = append(out, m)
		}
	}
	return out
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for: %s", timeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func mustEnroll(t *testing.T, c *agenttest.Client, token string) *protocol.EnrollResponse {
	t.Helper()
	resp, err := c.Enroll(context.Background(), token)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	return resp
}

func mustHeartbeat(t *testing.T, c *agenttest.Client, req protocol.HeartbeatRequest) *protocol.HeartbeatResponse {
	t.Helper()
	resp, err := c.Heartbeat(context.Background(), req)
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	return resp
}

func wantCode(t *testing.T, err error, status int, code string) *agenttest.Failure {
	t.Helper()
	f, ok := err.(*agenttest.Failure)
	if !ok {
		t.Fatalf("got %v, want %d %s", err, status, code)
	}
	if f.Status != status || f.Body.Code != code {
		t.Fatalf("got %d %s (%s), want %d %s", f.Status, f.Body.Code, f.Body.Message, status, code)
	}
	if f.Body.ServerTime.IsZero() {
		t.Fatalf("error without server_time: %s", f.Raw)
	}
	return f
}
