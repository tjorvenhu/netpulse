package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/config"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

type testServer struct {
	base string
	cfg  *config.Config
	logs *lockedBuffer
	env  map[string]string
	stop func() error
}

// startServer runs the real server (run, as main does) against throwaway
// databases and a NATS prefix of its own, on a free loopback port.
func startServer(t *testing.T, extra map[string]string) *testServer {
	t.Helper()
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	natsURL, prefix := testdb.NATS(t)

	var chDatabase string
	if err := ch.QueryRow(context.Background(), "SELECT currentDatabase()").Scan(&chDatabase); err != nil {
		t.Fatal(err)
	}
	// Same server and credentials testdb uses, see its defaults.
	chURL := url.URL{
		Scheme: "clickhouse",
		User:   url.UserPassword(envOr("NETPULSE_TEST_CLICKHOUSE_USER", "netpulse"), envOr("NETPULSE_TEST_CLICKHOUSE_PASSWORD", "netpulse-dev")),
		Host:   envOr("NETPULSE_TEST_CLICKHOUSE_ADDR", "127.0.0.1:59000"),
		Path:   "/" + chDatabase,
	}
	env := map[string]string{
		"NETPULSE_PUBLIC_URL":            "https://netpulse.test",
		"NETPULSE_AGENT_URL":             "https://agents.netpulse.test",
		"NETPULSE_LISTEN":                "127.0.0.1:0",
		"NETPULSE_DATABASE_URL":          pool.Config().ConnString(),
		"NETPULSE_CLICKHOUSE_URL":        chURL.String(),
		"NETPULSE_NATS_URL":              natsURL,
		"NETPULSE_NATS_PREFIX":           prefix,
		"NETPULSE_SECRET_KEY":            base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)),
		"NETPULSE_PUBLIC_ENROLLMENT":     "true",
		"NETPULSE_INGEST_FLUSH_INTERVAL": "100ms",
		// No test may reach the Internet: every outbound feed is off.
		"NETPULSE_DATA_DIR":            t.TempDir(),
		"NETPULSE_GEOIP_AUTO_DOWNLOAD": "false",
		"NETPULSE_RIPESTAT_MODE":       "off",
		"NETPULSE_DISCOVERY_SYNC":      "false",
		"NETPULSE_RIS_URL":             "off",
		"NETPULSE_RPKI_URL":            "off",
		"NETPULSE_RIPESTAT_URL":        "off",
	}
	for k, v := range extra {
		env[k] = v
	}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("config: %v", err)
	}

	logs := &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, cfg, platform.NewLogger(logs, cfg.LogLevel), func(a net.Addr) { listening <- a })
	}()
	s := &testServer{cfg: cfg, logs: logs, env: env}
	stopped := false
	s.stop = func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			t.Fatal("server did not stop within 30 s")
			return nil
		}
	}
	t.Cleanup(func() {
		_ = s.stop()
		if b, err := bus.Connect(bus.Options{URL: natsURL, Prefix: prefix}); err == nil {
			c, done := context.WithTimeout(context.Background(), 10*time.Second)
			b.DeleteStreams(c)
			done()
			b.Close()
		}
	})
	select {
	case addr := <-listening:
		s.base = "http://" + addr.String()
	case err := <-done:
		t.Fatalf("server did not start: %v\n%s", err, logs.String())
	case <-time.After(60 * time.Second):
		t.Fatalf("server did not listen within 60 s\n%s", logs.String())
	}
	return s
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func get(t *testing.T, url string) (int, http.Header, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

// TestServerEndToEnd starts the binary's run function with all roles and only
// the pieces of this package set wired, and walks an agent through the API:
// the server alone serves the agent API from enrollment to ClickHouse.
func TestServerEndToEnd(t *testing.T) {
	// Every role but the scheduler: the test writes its own assignment for a
	// pending node, which a scheduler run would take away again.
	s := startServer(t, map[string]string{"NETPULSE_ROLES": "api,ingest,intelligence,routing,discovery,notify"})
	ctx := context.Background()

	if status, _, body := get(t, s.base+"/healthz"); status != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("/healthz: %d %s", status, body)
	}
	status, header, body := get(t, s.base+"/readyz")
	var ready struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal([]byte(body), &ready); err != nil || status != 200 || ready.Status != "ready" {
		t.Fatalf("/readyz: %d %s", status, body)
	}
	for _, check := range []string{"postgres", "clickhouse", "nats", "migrations"} {
		if ready.Checks[check] != "ok" {
			t.Fatalf("/readyz check %s = %q", check, ready.Checks[check])
		}
	}
	if header.Get("X-Request-Id") == "" {
		t.Fatal("response without X-Request-Id")
	}
	if status, _, body := get(t, s.base+"/install.sh"); status != 200 || !strings.Contains(body, "CONTROLLER='https://agents.netpulse.test'") {
		t.Fatalf("/install.sh: %d, controller not named in the script", status)
	}
	if status, _, body := get(t, s.base+"/install/manifest.json"); status != 404 || !strings.Contains(body, "no_release") {
		t.Fatalf("/install/manifest.json without releases: %d %s", status, body)
	}

	agent := agenttest.New(s.base, s.cfg.AgentAudience())
	enrolled, err := agent.Enroll(ctx, "")
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	// No GeoIP provider is wired in this build, so the place is unknown.
	if enrolled.Name != "XX-UNK-UNK-001" || enrolled.Status != protocol.NodePending || enrolled.ClaimCode == "" {
		t.Fatalf("enrollment: %+v", enrolled)
	}
	hb, err := agent.Heartbeat(ctx, protocol.HeartbeatRequest{})
	if err != nil || hb.PlanVersion == "" {
		t.Fatalf("heartbeat: %+v (%v)", hb, err)
	}

	// What the scheduler does (TestServerSchedulerRole): a target and an assignment.
	pool, err := platform.OpenPostgres(ctx, s.cfg.DatabaseURL, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	target, plan, task := platform.NewID(), platform.NewID(), platform.NewID()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO targets (id, slug, name, category, host, status, approval_basis, protocols) VALUES ($1, 'root-a', 'Root A', 'dns_root', '198.41.0.4', 'approved', 'public_service', '{ping}')`, []any{target}},
		{`INSERT INTO measurement_plans (id, name, status, measurement_type) VALUES ($1, 'roots', 'active', 'ping')`, []any{plan}},
		{`INSERT INTO measurement_assignments (id, node_id, target_id, plan_id, measurement_type, interval_sec, timeout_ms, bucket) VALUES ($1, $2, $3, $4, 'ping', 60, 5000, 'global_reference')`, []any{task, agent.NodeID, target, plan}},
		{`UPDATE nodes SET plan_version = $2 WHERE id = $1`, []any{agent.NodeID, platform.NewID().String()}},
	} {
		if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	signed, err := agent.Plan(ctx)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(signed.Tasks) != 1 || signed.Tasks[0].ID != task.String() || signed.Tasks[0].Target.Host != "198.41.0.4" {
		t.Fatalf("plan: %+v", signed)
	}

	started := time.Now().UTC().Add(-time.Second)
	result := protocol.Result{
		ID: agenttest.NewResultID(), TaskID: task.String(), Target: target.String(), Type: protocol.TypePing,
		ScheduledAt: started, StartedAt: started, DurationMs: 400, IPVersion: 4, ResolvedIP: "198.41.0.4", Success: true,
		Ping: &protocol.PingResult{Method: "icmp_datagram", Sent: 4, Received: 4, MinMs: 20, AvgMs: 21, MedianMs: 21, MaxMs: 22},
	}
	ack, err := agent.Upload(ctx, []protocol.Result{result})
	if err != nil || ack.Accepted != 1 {
		t.Fatalf("upload: %+v (%v)", ack, err)
	}
	ch, err := platform.OpenClickHouse(ctx, s.cfg.ClickHouseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var n uint64
		if err := ch.QueryRow(ctx, `SELECT count() FROM measurements WHERE result_id = ? AND bucket = 'global_reference' AND target_category = 'dns_root'`, result.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("result did not reach ClickHouse\n%s", s.logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	// A request the API refuses is refused by the running server too.
	stranger := agenttest.New(s.base, s.cfg.AgentAudience())
	stranger.NodeID = agent.NodeID
	if _, err := stranger.Heartbeat(ctx, protocol.HeartbeatRequest{}); agenttest.Code(err) != agentapi.CodeBadSignature {
		t.Fatalf("heartbeat with a foreign key: %v", err)
	}

	// Metrics are served to loopback and name the work just done. The worker
	// counts a result a moment after its row is visible.
	deadline = time.Now().Add(5 * time.Second)
	for {
		status, _, body = get(t, s.base+"/metrics")
		if status != 200 {
			t.Fatalf("/metrics: %d", status)
		}
		if strings.Contains(body, `netpulse_ingest_results_total{outcome="stored"} 1`) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, want := range []string{
		`netpulse_enrollments_total{outcome="public"} 1`,
		`netpulse_results_received_total{outcome="accepted"} 1`,
		`netpulse_ingest_results_total{outcome="stored"} 1`,
		`netpulse_agent_requests_rejected_total{code="bad_signature"} 1`,
		`netpulse_http_requests_total`,
		`go_goroutines`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %s", want)
		}
	}

	// The intelligence role runs its detector and incident loops on the
	// same databases without errors.
	deadline = time.Now().Add(20 * time.Second)
	for {
		var passes, failed int
		if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE last_error <> '') FROM intelligence_loop_state
			WHERE name IN ('intelligence.detector', 'incidents')`).Scan(&passes, &failed); err != nil {
			t.Fatal(err)
		}
		if failed > 0 {
			t.Fatalf("an intelligence loop failed\n%s", s.logs.String())
		}
		if passes == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("intelligence loops did not run\n%s", s.logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, _, body := get(t, s.base+"/metrics"); !strings.Contains(body, `netpulse_intelligence_loop_runs_total{loop="incidents"}`) {
		t.Error("/metrics lacks the intelligence loops")
	}

	// Logs are JSON lines and carry the request ID.
	var sawRequest bool
	for _, line := range strings.Split(strings.TrimSpace(s.logs.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %s", line)
		}
		if entry["request_id"] != nil && entry["msg"] != nil {
			sawRequest = true
		}
	}
	if !sawRequest {
		t.Fatal("no log line with a request_id")
	}

	if err := s.stop(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if _, err := http.Get(s.base + "/healthz"); err == nil {
		t.Fatal("server still answers after shutdown")
	}
}

// TestServerRoles: a process started with the ingest role only serves the
// probes but not the agent API.
func TestServerRoles(t *testing.T) {
	s := startServer(t, map[string]string{"NETPULSE_ROLES": "ingest"})
	if status, _, _ := get(t, s.base+"/readyz"); status != 200 {
		t.Fatalf("/readyz: %d", status)
	}
	resp, err := http.Post(s.base+protocol.PathEnroll, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("agent API on an ingest-only process: %d, want 404", resp.StatusCode)
	}
	_, _, body := get(t, s.base+"/metrics")
	if !strings.Contains(body, "netpulse_ingest_backlog") || strings.Contains(body, "netpulse_enrollments_total") {
		t.Fatal("metrics do not match the role: want ingest metrics and no agent API metrics")
	}

	// The process shares its checks with the admin API of other processes.
	pool, err := platform.OpenPostgres(context.Background(), s.cfg.DatabaseURL, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM component_health WHERE component = 'ingest'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the ingest process did not report its health to component_health")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestServerThroughputRole: the throughput role serves its routes with the
// token key of the configuration, and only when it is named.
func TestServerThroughputRole(t *testing.T) {
	s := startServer(t, map[string]string{"NETPULSE_ROLES": "throughput"})
	hello := func(token string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, s.base+protocol.ThroughputPathHello, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(protocol.HeaderThroughputNonce, "0123456789abcdef")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	token := protocol.MintThroughputToken(s.cfg.Throughput.TokenKey, "0193b5f0-7d2a-7c4e-9a51-3f0e8b2c6d11", time.Now().Add(time.Hour))
	if resp := hello(token); resp.StatusCode != http.StatusNoContent || resp.Header.Get(protocol.HeaderThroughput) != protocol.ThroughputMarker {
		t.Fatalf("hello: %d %v", resp.StatusCode, resp.Header)
	}
	if status, _, _ := get(t, s.base+protocol.PathEnroll); status != http.StatusNotFound {
		t.Errorf("agent API on a throughput-only process: %d, want 404", status)
	}

	all := startServer(t, map[string]string{"NETPULSE_ROLES": "all"})
	if status, _, _ := get(t, all.base+protocol.ThroughputPathHello); status != http.StatusNotFound {
		t.Errorf("throughput route with NETPULSE_ROLES=all: %d, want 404", status)
	}
}

// TestServerSchedulerRole: the scheduler role loads the built-in target
// catalog, plans at start and plans again after a node event. With the agent
// API in the same process, an enrolled node then gets a plan from the
// catalog with the ports the scheduler chose.
func TestServerSchedulerRole(t *testing.T) {
	// This process also shares replay protection and rate limits through NATS.
	s := startServer(t, map[string]string{"NETPULSE_ROLES": "api,scheduler", "NETPULSE_SHARED_STATE": "nats"})
	ctx := context.Background()
	if !strings.Contains(s.logs.String(), "shared through NATS") {
		t.Errorf("shared state not wired:\n%s", s.logs.String())
	}
	pool, err := platform.OpenPostgres(ctx, s.cfg.DatabaseURL, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitFor := func(what, sql string) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for count(sql) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not happen\n%s", what, s.logs.String())
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitFor("first scheduler run", `SELECT count(*) FROM scheduler_runs WHERE status = 'success'`)
	if n := count(`SELECT count(*) FROM targets WHERE status = 'approved' AND enabled`); n < 50 {
		t.Fatalf("%d approved catalog targets after start, want the built-in catalog", n)
	}
	if n := count(`SELECT count(*) FROM measurement_plans WHERE built_in`); n == 0 {
		t.Fatal("no built-in measurement plans after start")
	}

	b, err := bus.Connect(bus.Options{URL: s.cfg.NATSURL, Prefix: s.cfg.NATSPrefix})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Publish(ctx, bus.NodeSubject(bus.NodeEventStatus), map[string]any{"node_id": platform.NewID()}); err != nil {
		t.Fatal(err)
	}
	waitFor("run after a node event", `SELECT count(*) FROM scheduler_runs WHERE trigger LIKE '%node_change%' AND status = 'success'`)

	// An approved node in Frankfurt. No GeoIP provider runs in tests, so the
	// place is set directly.
	token := "npt_" + platform.NewID().String()
	if _, err := pool.Exec(ctx, `INSERT INTO enrollment_tokens (id, token_hash, ownership, auto_approve) VALUES ($1, $2, 'platform', true)`,
		platform.NewID(), platform.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	agent := agenttest.New(s.base, s.cfg.AgentAudience())
	enrolled, err := agent.Enroll(ctx, token)
	if err != nil || enrolled.Status != protocol.NodeOnline {
		t.Fatalf("enroll: %+v (%v)", enrolled, err)
	}
	// A dynamic group of German residential nodes. Nothing but the
	// scheduler's run rewrites its members after the node moved.
	if _, err := pool.Exec(ctx, `INSERT INTO node_groups (id, slug, name, kind, rules) VALUES ($1, 'de-res', 'DE residential', 'dynamic',
		'{"all":[{"field":"country","op":"eq","value":"DE"},{"field":"network_type","op":"eq","value":"RES"}]}')`, platform.NewID()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE nodes SET latitude = 50.11, longitude = 8.68, country = 'DE', continent = 'EU', asn = 3320, network_type = 'RES' WHERE id = $1`,
		agent.NodeID); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, bus.NodeSubject(bus.NodeEventLocation), map[string]any{"node_id": agent.NodeID}); err != nil {
		t.Fatal(err)
	}
	waitFor("dynamic group member after the node event", `SELECT count(*) FROM node_group_members m JOIN node_groups g ON g.id = m.group_id
		WHERE g.slug = 'de-res' AND m.source = 'rule' AND m.node_id = '`+agent.NodeID+`'`)
	waitFor("assignments for the new node", `SELECT count(*) FROM measurement_assignments WHERE active AND node_id = '`+agent.NodeID+`'`)
	signed, err := agent.Plan(ctx)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(signed.Tasks) == 0 {
		t.Fatal("plan without tasks")
	}
	withPort := 0
	for _, task := range signed.Tasks {
		var port int
		if err := pool.QueryRow(ctx, `SELECT port FROM measurement_assignments WHERE id = $1`, task.ID).Scan(&port); err != nil {
			t.Fatalf("task %s: %v", task.ID, err)
		}
		if port == 0 {
			continue // ICMP: the agent ignores the port
		}
		withPort++
		if task.Target.Port != port {
			t.Errorf("task %s (%s %s): port %d on the wire, the scheduler chose %d", task.ID, task.Type, task.Target.Host, task.Target.Port, port)
		}
	}
	if withPort == 0 {
		t.Errorf("none of %d tasks has a port", len(signed.Tasks))
	}
	t.Logf("%d tasks, %d with a port", len(signed.Tasks), withPort)
}
