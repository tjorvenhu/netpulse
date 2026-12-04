// Package load runs the load generator (backend/cmd/netpulse-load) against a
// throwaway NetPulse stack in Docker and records what the client and the
// server side saw. It runs only with NETPULSE_TEST_LOAD=1. See README.md.
package load

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Agents get 198.18.0.0/16 (one agent per /24 in turn), readers
// 198.19.0.0/16. The GeoIP table maps every /24 of the agent range.
const agentRange = "198.18.0.0/16"

// sites are the locations the GeoIP table cycles through.
var sites = []struct {
	cc, continent, city string
	lat, lon            float64
}{
	{"DE", "EU", "Frankfurt am Main", 50.1109, 8.6821}, {"FR", "EU", "Paris", 48.8566, 2.3522},
	{"GB", "EU", "London", 51.5072, -0.1276}, {"NL", "EU", "Amsterdam", 52.3676, 4.9041},
	{"US", "NA", "New York", 40.7128, -74.006}, {"US", "NA", "Los Angeles", 34.0522, -118.2437},
	{"CA", "NA", "Toronto", 43.6532, -79.3832}, {"BR", "SA", "Sao Paulo", -23.5505, -46.6333},
	{"JP", "AS", "Tokyo", 35.6762, 139.6503}, {"SG", "AS", "Singapore", 1.3521, 103.8198},
	{"AU", "OC", "Sydney", -33.8688, 151.2093}, {"IN", "AS", "Mumbai", 19.076, 72.8777},
	{"ZA", "AF", "Johannesburg", -26.2041, 28.0473}, {"SE", "EU", "Stockholm", 59.3293, 18.0686},
	{"PL", "EU", "Warsaw", 52.2297, 21.0122}, {"ES", "EU", "Madrid", 40.4168, -3.7038},
	{"IT", "EU", "Milan", 45.4642, 9.19}, {"KR", "AS", "Seoul", 37.5665, 126.978},
	{"HK", "AS", "Hong Kong", 22.3193, 114.1694}, {"MX", "NA", "Mexico City", 19.4326, -99.1332},
	{"AR", "SA", "Buenos Aires", -34.6037, -58.3816}, {"NG", "AF", "Lagos", 6.5244, 3.3792},
	{"AE", "AS", "Dubai", 25.2048, 55.2708}, {"CH", "EU", "Zurich", 47.3769, 8.5417},
}

var netTypes = []string{"RES", "DC", "MOB", "RES", "ENT"}

// geoipTable writes one entry per /24 of the agent range: 256 networks, each
// its own ASN, over 24 locations.
func geoipTable() []map[string]any {
	out := make([]map[string]any, 0, 256)
	for i := range 256 {
		s := sites[i%len(sites)]
		out = append(out, map[string]any{
			"prefix": fmt.Sprintf("198.18.%d.0/24", i), "country": s.cc, "continent": s.continent, "city": s.city,
			"lat": s.lat + float64(i%7)*0.01, "lon": s.lon + float64(i%5)*0.01,
			"asn": 64600 + i, "as_name": fmt.Sprintf("Load Test Network %d", i), "network_type": netTypes[i%len(netTypes)],
		})
	}
	return out
}

type stack struct {
	t       *testing.T
	project string
	file    string
	env     []string
	start   time.Time
	base    string
	metrics string
	dir     string // artifacts of this run
}

func newStack(t *testing.T, label string) *stack {
	t.Helper()
	file, err := filepath.Abs("compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := &stack{t: t, file: file, start: time.Now(), project: "np-load-" + randHex(3), metrics: randHex(16)}
	s.dir, err = filepath.Abs(filepath.Join("artifacts", s.project+"-"+label))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "out"), 0o777); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(s.dir, "out"), 0o777)
	geo, _ := json.MarshalIndent(geoipTable(), "", " ")
	if err := os.WriteFile(filepath.Join(s.dir, "geoip.json"), geo, 0o644); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	s.env = append(os.Environ(),
		"LOAD_SECRET_KEY="+base64.StdEncoding.EncodeToString(key),
		"LOAD_DB_PASSWORD="+randHex(12),
		"LOAD_METRICS_TOKEN="+s.metrics,
		"LOAD_GEOIP_FILE="+filepath.Join(s.dir, "geoip.json"),
		"LOAD_OUT_DIR="+filepath.Join(s.dir, "out"),
		"COMPOSE_PROGRESS=quiet",
	)
	return s
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *stack) logf(format string, args ...any) {
	s.t.Logf("[%6.1fs] %s", time.Since(s.start).Seconds(), fmt.Sprintf(format, args...))
}

func (s *stack) setEnv(key, value string) {
	prefix := key + "="
	for i, kv := range s.env {
		if strings.HasPrefix(kv, prefix) {
			s.env[i] = prefix + value
			return
		}
	}
	s.env = append(s.env, prefix+value)
}

func (s *stack) compose(ctx context.Context, args ...string) (string, error) {
	full := append([]string{"compose", "-p", s.project, "-f", s.file}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	cmd.Env = s.env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("docker compose %s: %w\n%s", strings.Join(args, " "), err, tail(out.String(), 40))
	}
	return out.String(), nil
}

func (s *stack) mustCompose(ctx context.Context, args ...string) string {
	s.t.Helper()
	out, err := s.compose(ctx, args...)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func (s *stack) psql(ctx context.Context, sql string) ([][]string, error) {
	out, err := s.compose(ctx, "exec", "-T", "postgres", "psql", "-U", "netpulse", "-d", "netpulse",
		"-v", "ON_ERROR_STOP=1", "-At", "-F", "|", "-c", sql)
	if err != nil {
		return nil, err
	}
	return splitRows(out, "|"), nil
}

func (s *stack) clickhouse(ctx context.Context, query string) ([][]string, error) {
	out, err := s.compose(ctx, "exec", "-T", "clickhouse", "clickhouse-client", "--user", "netpulse",
		"--password", s.envValue("LOAD_DB_PASSWORD"), "--database", "netpulse", "--format", "TabSeparated", "--query", query)
	if err != nil {
		return nil, err
	}
	return splitRows(out, "\t"), nil
}

func (s *stack) envValue(key string) string {
	for _, kv := range s.env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func splitRows(out, sep string) [][]string {
	var rows [][]string
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		rows = append(rows, strings.Split(line, sep))
	}
	return rows
}

func (s *stack) serverLog(ctx context.Context) []map[string]any {
	out, _ := s.compose(ctx, "logs", "--no-color", "--no-log-prefix", "server")
	var lines []map[string]any
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			lines = append(lines, m)
		}
	}
	return lines
}

func (s *stack) get(ctx context.Context, path string, auth bool) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
	if err != nil {
		return nil, 0, err
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+s.metrics)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return b, resp.StatusCode, err
}

func eventually(ctx context.Context, timeout, every time.Duration, check func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := check()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not reached within %s: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

// params of one run, from the environment.
type params struct {
	Agents     []int
	Warmup     time.Duration
	Duration   time.Duration
	Drain      time.Duration
	Readers    int
	SSE        int
	EnrollRate float64
	RateFactor float64
	// HeartbeatSec, when set, overrides agent.heartbeat_interval_sec. A
	// shorter interval puts the heartbeat load of more nodes on the server
	// than the generator simulates.
	HeartbeatSec int
	SkipBuild    bool
	Keep         bool
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func loadParams(t *testing.T) params {
	p := params{
		Warmup: envDuration("NETPULSE_LOAD_WARMUP", 3*time.Minute), Duration: envDuration("NETPULSE_LOAD_DURATION", 5*time.Minute),
		Drain: envDuration("NETPULSE_LOAD_DRAIN", 2*time.Minute), Readers: envInt("NETPULSE_LOAD_READERS", 0), SSE: envInt("NETPULSE_LOAD_SSE", 0),
		EnrollRate: 20, RateFactor: 1, SkipBuild: os.Getenv("NETPULSE_LOAD_SKIP_BUILD") == "1", Keep: os.Getenv("NETPULSE_LOAD_KEEP") == "1",
	}
	if v, err := strconv.ParseFloat(os.Getenv("NETPULSE_LOAD_ENROLL_RATE"), 64); err == nil && v > 0 {
		p.EnrollRate = v
	}
	if v, err := strconv.ParseFloat(os.Getenv("NETPULSE_LOAD_RATE_FACTOR"), 64); err == nil && v > 0 {
		p.RateFactor = v
	}
	if v := envInt("NETPULSE_LOAD_HEARTBEAT_SEC", 0); v != 0 {
		if v < 10 || v > 600 {
			t.Fatalf("NETPULSE_LOAD_HEARTBEAT_SEC: %d is outside the range the server accepts (10 to 600)", v)
		}
		p.HeartbeatSec = v
	}
	sizes := os.Getenv("NETPULSE_LOAD_AGENTS")
	if sizes == "" {
		sizes = "50"
	}
	for _, f := range strings.Split(sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 || n > 254*256 {
			t.Fatalf("NETPULSE_LOAD_AGENTS: %q is not a size between 1 and %d", f, 254*256)
		}
		p.Agents = append(p.Agents, n)
	}
	return p
}

func TestLoad(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_LOAD") != "1" {
		t.Skip("load test: set NETPULSE_TEST_LOAD=1 (needs Docker, takes about 15 minutes per size)")
	}
	p := loadParams(t)
	built := p.SkipBuild
	for _, n := range p.Agents {
		ok := t.Run(fmt.Sprintf("agents_%d", n), func(t *testing.T) {
			runSize(t, p, n, !built)
		})
		built = true
		if !ok {
			t.Fatalf("size %d failed, larger sizes skipped", n)
		}
	}
}

// result is everything one run records, written to artifacts/<run>/result.json.
type result struct {
	Project   string         `json:"project"`
	Date      string         `json:"date"`
	Machine   map[string]any `json:"machine"`
	Params    map[string]any `json:"params"`
	Generator map[string]any `json:"generator"`
	Server    map[string]any `json:"server"`
	Notes     []string       `json:"notes,omitempty"`
}

func runSize(t *testing.T, p params, agents int, build bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	s := newStack(t, fmt.Sprintf("%d", agents))
	res := &result{Project: s.project, Date: time.Now().UTC().Format(time.RFC3339), Server: map[string]any{},
		Params: map[string]any{"agents": agents, "warmup": p.Warmup.String(), "duration": p.Duration.String(), "drain": p.Drain.String(),
			"readers": p.Readers, "sse": p.SSE, "enroll_rate": p.EnrollRate, "rate_factor": p.RateFactor, "heartbeat_sec": p.HeartbeatSec}}
	s.logf("compose project %s, artifacts %s", s.project, s.dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		for _, svc := range []string{"server", "postgres", "clickhouse", "nats"} {
			out, _ := s.compose(ctx, "logs", "--no-color", "--timestamps", svc)
			_ = os.WriteFile(filepath.Join(s.dir, svc+".log"), []byte(out), 0o644)
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		_ = os.WriteFile(filepath.Join(s.dir, "result.json"), b, 0o644)
		if p.Keep {
			s.logf("NETPULSE_LOAD_KEEP=1: stack left running, remove it with: docker compose -p %s -f tests/load/compose.yml down -v", s.project)
			return
		}
		if _, err := s.compose(ctx, "--profile", "generator", "down", "-v", "--remove-orphans", "--timeout", "5"); err != nil {
			t.Errorf("teardown: %v", err)
		}
	})
	res.Machine = machine(ctx)

	if build {
		s.logf("building images (server, generator)")
		bctx, bcancel := context.WithTimeout(ctx, 30*time.Minute)
		s.mustCompose(bctx, "--profile", "generator", "build", "server", "load")
		bcancel()
	}
	s.mustCompose(ctx, "up", "-d", "--no-build", "--wait", "--wait-timeout", "300", "postgres", "clickhouse", "nats", "server")
	out := strings.TrimSpace(s.mustCompose(ctx, "port", "server", "8080"))
	s.base = "http://" + strings.Fields(out)[0]
	if err := eventually(ctx, 3*time.Minute, 2*time.Second, func() error {
		b, code, err := s.get(ctx, "/readyz", false)
		if err != nil {
			return err
		}
		if code != 200 {
			return fmt.Errorf("readyz %d: %s", code, b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The scheduler role loads the built-in catalog and plans at start;
	// the run should begin with them in place, as on a fresh install.
	if err := eventually(ctx, 2*time.Minute, 2*time.Second, func() error {
		for _, l := range s.serverLog(ctx) {
			if l["msg"] == "target catalog loaded" {
				return nil
			}
		}
		return errors.New("catalog not loaded yet")
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.psql(ctx, `SELECT (SELECT count(*) FROM targets WHERE enabled), (SELECT count(*) FROM measurement_plans WHERE status = 'active')`)
	if err != nil {
		t.Fatal(err)
	}
	res.Server["catalog_targets_enabled"], res.Server["plans_active"] = cell(rows, 0, 0), cell(rows, 0, 1)

	// Test setup by SQL: one enrollment token for the simulated agents. It
	// is a platform token that approves its nodes, so they are trusted and
	// get assignments like the platform's own nodes.
	token := "load-" + randHex(16)
	if _, err := s.psql(ctx, fmt.Sprintf(`INSERT INTO enrollment_tokens (id, token_hash, label, ownership, auto_approve, max_uses, expires_at)
VALUES (gen_random_uuid(), sha256('%s'::bytea), 'load test', 'platform', true, %d, now() + interval '6 hours')`, token, agents+10)); err != nil {
		t.Fatal(err)
	}
	s.setEnv("LOAD_ENROLLMENT_TOKEN", token)
	if p.HeartbeatSec == 0 {
		res.Notes = append(res.Notes, "test setup: enrollment token inserted by SQL; server settings left at their defaults")
	} else {
		if _, err := s.psql(ctx, fmt.Sprintf(`INSERT INTO system_settings (key, value) VALUES ('agent.heartbeat_interval_sec', '%d'::jsonb)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, p.HeartbeatSec)); err != nil {
			t.Fatal(err)
		}
		// The server reloads its settings every 10 s. No agent exists yet, so
		// no plan has to be bumped.
		time.Sleep(12 * time.Second)
		res.Notes = append(res.Notes, fmt.Sprintf("test setup: enrollment token inserted by SQL; agent.heartbeat_interval_sec set to %d by SQL, other settings at their defaults", p.HeartbeatSec))
	}
	s.logf("stack ready at %s: %s enabled catalog targets, %s active plans", s.base, res.Server["catalog_targets_enabled"], res.Server["plans_active"])

	// Container load during the run, sampled every 5 s.
	sampler := newSampler(s.project)
	sctx, stopSampler := context.WithCancel(ctx)
	go sampler.run(sctx)

	args := []string{"--profile", "generator", "run", "--rm", "--no-deps", "load",
		"-url", "http://server:8080", "-agents", strconv.Itoa(agents), "-enroll-rate", fmt.Sprint(p.EnrollRate),
		"-warmup", p.Warmup.String(), "-duration", p.Duration.String(), "-drain", p.Drain.String(),
		"-xff-cidr", agentRange, "-readers", strconv.Itoa(p.Readers), "-sse", strconv.Itoa(p.SSE), "-rate-factor", fmt.Sprint(p.RateFactor), "-report", "/out/report.json"}
	s.logf("generator: %s", strings.Join(args[6:], " "))
	genStart := time.Now()
	// The metrics are read once in the middle of the window.
	enrollEstimate := time.Duration(float64(agents)/p.EnrollRate*float64(time.Second)) + 10*time.Second
	go func() {
		select {
		case <-sctx.Done():
			return
		case <-time.After(enrollEstimate + p.Warmup + p.Duration/2):
		}
		if b, code, err := s.get(sctx, "/metrics", true); err == nil && code == 200 {
			_ = os.WriteFile(filepath.Join(s.dir, "metrics-mid.txt"), b, 0o644)
		}
	}()
	gctx, gcancel := context.WithTimeout(ctx, enrollEstimate+p.Warmup+p.Duration+p.Drain+15*time.Minute)
	genOut, genErr := s.compose(gctx, args...)
	gcancel()
	stopSampler()
	_ = os.WriteFile(filepath.Join(s.dir, "generator.log"), []byte(genOut), 0o644)
	s.logf("generator finished after %s", time.Since(genStart).Round(time.Second))
	if genErr != nil {
		t.Fatalf("generator: %v", genErr)
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, "out", "report.json"))
	if err != nil {
		t.Fatalf("generator report: %v", err)
	}
	var gen map[string]any
	if err := json.Unmarshal(raw, &gen); err != nil {
		t.Fatal(err)
	}
	res.Generator = gen
	windowStart, _ := time.Parse(time.RFC3339Nano, str(gen, "window_start"))
	windowEnd, _ := time.Parse(time.RFC3339Nano, str(gen, "window_end"))
	res.Server["containers"] = sampler.summary(windowStart, windowEnd)

	// Ingest drains on its own after the generator stopped. Wait until the
	// rows in ClickHouse stop growing.
	total := obj(gen, "total")
	accepted := int64(num(total, "accepted"))
	var rowsCH, uniqCH int64
	drainStart := time.Now()
	last := int64(-1)
	_ = eventually(ctx, 5*time.Minute, 5*time.Second, func() error {
		rows, err := s.clickhouse(ctx, `SELECT count(), uniqExact(result_id) FROM measurements`)
		if err != nil {
			return err
		}
		rowsCH, uniqCH = atoi64(cell(rows, 0, 0)), atoi64(cell(rows, 0, 1))
		if rowsCH >= accepted || rowsCH == last {
			return nil
		}
		last = rowsCH
		return fmt.Errorf("%d rows of %d accepted", rowsCH, accepted)
	})
	res.Server["ingest_drain_after_generator_sec"] = math.Round(time.Since(drainStart).Seconds())
	res.Server["clickhouse_rows"], res.Server["clickhouse_unique_result_ids"] = rowsCH, uniqCH
	res.Server["accepted_by_api"] = accepted
	s.logf("ClickHouse: %d rows, %d unique result IDs; API accepted %d", rowsCH, uniqCH, accepted)

	ws, we := windowStart.UTC().Format("2006-01-02 15:04:05.000"), windowEnd.UTC().Format("2006-01-02 15:04:05.000")
	q := fmt.Sprintf(`SELECT count(), quantiles(0.5, 0.95, 0.99)(dateDiff('millisecond', received_at, processed_at)),
max(dateDiff('millisecond', received_at, processed_at)), quantiles(0.5, 0.95)(dateDiff('millisecond', started_at, received_at))
FROM measurements WHERE received_at >= toDateTime64('%s', 3, 'UTC') AND received_at < toDateTime64('%s', 3, 'UTC')`, ws, we)
	if rows, err := s.clickhouse(ctx, q); err == nil && len(rows) > 0 {
		n := atoi64(cell(rows, 0, 0))
		res.Server["window_rows"] = n
		if d := windowEnd.Sub(windowStart).Seconds(); d > 0 {
			res.Server["window_rows_per_sec"] = math.Round(float64(n)/d*10) / 10
		}
		res.Server["ingest_lag_ms_p50_p95_p99"] = cell(rows, 0, 1)
		res.Server["ingest_lag_ms_max"] = cell(rows, 0, 2)
		res.Server["started_to_received_ms_p50_p95"] = cell(rows, 0, 3)
	} else if err != nil {
		res.Notes = append(res.Notes, "lag query failed: "+err.Error())
	}
	if rows, err := s.clickhouse(ctx, `SELECT table, count(), sum(rows) FROM system.parts WHERE active AND database = 'netpulse' GROUP BY table ORDER BY table`); err == nil {
		parts := map[string]string{}
		for _, r := range rows {
			parts[cell([][]string{r}, 0, 0)] = cell([][]string{r}, 0, 1) + " parts, " + cell([][]string{r}, 0, 2) + " rows"
		}
		res.Server["clickhouse_parts"] = parts
	}

	// PostgreSQL: the heartbeat writes to nodes (bottleneck 1) and the
	// assignments the scheduler made.
	if rows, err := s.psql(ctx, `SELECT n_tup_upd, n_tup_hot_upd, n_dead_tup, n_live_tup FROM pg_stat_user_tables WHERE relname = 'nodes'`); err == nil {
		res.Server["pg_nodes_updates_hot_dead_live"] = strings.Join(rowOrEmpty(rows), "|")
	}
	if rows, err := s.psql(ctx, `SELECT xact_commit, xact_rollback, tup_inserted, tup_updated, tup_deleted FROM pg_stat_database WHERE datname = 'netpulse'`); err == nil {
		res.Server["pg_db_commit_rollback_ins_upd_del"] = strings.Join(rowOrEmpty(rows), "|")
	}
	if rows, err := s.psql(ctx, `SELECT count(*), count(DISTINCT node_id) FROM measurement_assignments WHERE active`); err == nil {
		res.Server["assignments_active_nodes"] = strings.Join(rowOrEmpty(rows), "|")
	} else {
		res.Notes = append(res.Notes, "assignment query failed: "+err.Error())
	}
	if rows, err := s.psql(ctx, `SELECT status, count(*) FROM nodes GROUP BY status ORDER BY status`); err == nil {
		res.Server["nodes_by_status"] = rows
	}
	// Scheduler runs, from the server log.
	var runs []map[string]any
	for _, l := range s.serverLog(ctx) {
		if l["msg"] == "scheduler run finished" {
			runs = append(runs, map[string]any{"time": l["time"], "trigger": l["trigger"], "assignments": l["assignments"],
				"added": l["added"], "nodes_affected": l["nodes_affected"], "duration_ms": l["duration_ms"]})
		}
		if lvl, _ := l["level"].(string); lvl == "ERROR" {
			res.Notes = append(res.Notes, fmt.Sprintf("server error: %v %v", l["msg"], l["error"]))
		}
	}
	res.Server["scheduler_runs"] = runs
	if b, code, err := s.get(ctx, "/metrics", true); err == nil && code == 200 {
		_ = os.WriteFile(filepath.Join(s.dir, "metrics-end.txt"), b, 0o644)
		res.Server["metrics_end"] = pickMetrics(b)
	}
	if b, err := os.ReadFile(filepath.Join(s.dir, "metrics-mid.txt")); err == nil {
		res.Server["metrics_mid"] = pickMetrics(b)
	}

	summary := summarize(res)
	s.logf("summary: %s", summary)
	res.Notes = append(res.Notes, "summary: "+summary)

	// Correctness, not capacity: nothing the API accepted may be missing or
	// stored twice, and the generator's results must all be valid.
	if uniqCH != rowsCH {
		t.Errorf("ClickHouse holds %d rows for %d result IDs: duplicates", rowsCH, uniqCH)
	}
	if rowsCH < accepted {
		t.Errorf("ClickHouse holds %d rows, the API accepted %d", rowsCH, accepted)
	}
	if rej := num(total, "rejected"); rej > 0 {
		t.Errorf("the server rejected %v generated results: %v", rej, gen["rejected_by_reason"])
	}
	agentsOut := obj(gen, "agents")
	if int(num(agentsOut, "enrolled")) != agents {
		t.Errorf("%v of %d agents enrolled: %v", agentsOut["enrolled"], agents, agentsOut["enroll_errors"])
	}
}

func rowOrEmpty(rows [][]string) []string {
	if len(rows) == 0 {
		return nil
	}
	return rows[0]
}

var metricLine = regexp.MustCompile(`^(netpulse_ingest_backlog|netpulse_results_backlog|netpulse_ingest_lag_seconds|process_resident_memory_bytes|process_cpu_seconds_total|go_goroutines|netpulse_nodes)(\{[^}]*\})?\s+(\S+)`)

func pickMetrics(b []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if m := metricLine.FindStringSubmatch(line); m != nil {
			out[m[1]+m[2]] = m[3]
		}
	}
	return out
}

// summarize is one line for the stage table in docs/architecture/scalability.md.
func summarize(res *result) string {
	g := res.Generator
	eps := obj(g, "endpoints")
	lat := func(name string) string {
		e := obj(eps, name)
		if e == nil {
			return "n/a"
		}
		return fmt.Sprintf("p50 %v / p95 %v / p99 %v ms (%v req)", e["p50_ms"], e["p95_ms"], e["p99_ms"], e["requests"])
	}
	w := obj(g, "window")
	a := obj(g, "agents")
	return fmt.Sprintf("agents %v (tasks %v, expected %v results/s); window accepted %v/s generated %v/s; heartbeat %s; results %s; plan %s; ClickHouse window rows %v/s, lag p50/p95/p99 %v ms; rows %v unique %v accepted %v",
		a["enrolled"], a["tasks"], a["expected_results_per_sec"], w["accepted_per_sec"], w["generated_per_sec"], lat("heartbeat"), lat("results"), lat("plan"),
		res.Server["window_rows_per_sec"], res.Server["ingest_lag_ms_p50_p95_p99"], res.Server["clickhouse_rows"], res.Server["clickhouse_unique_result_ids"], res.Server["accepted_by_api"])
}

// machine records what the run ran on.
func machine(ctx context.Context) map[string]any {
	m := map[string]any{}
	if out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.NCPU}}|{{.MemTotal}}|{{.ServerVersion}}|{{.OperatingSystem}}|{{.KernelVersion}}").Output(); err == nil {
		f := strings.Split(strings.TrimSpace(string(out)), "|")
		if len(f) == 5 {
			m["docker_cpus"], m["docker_mem_bytes"], m["docker_version"], m["docker_os"], m["kernel"] = f[0], f[1], f[2], f[3], f[4]
		}
	}
	if v := os.Getenv("NETPULSE_LOAD_MACHINE"); v != "" {
		m["host"] = v
	}
	return m
}

// sampler records CPU and memory of the stack's containers.
type sampler struct {
	project string
	mu      sync.Mutex
	samples []sample
}

type sample struct {
	at  time.Time
	cpu map[string]float64 // percent of one CPU
	mem map[string]float64 // MiB
}

func newSampler(project string) *sampler { return &sampler{project: project} }

func (sm *sampler) run(ctx context.Context) {
	for ctx.Err() == nil {
		out, err := exec.CommandContext(ctx, "docker", "stats", "--no-stream", "--format", "{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}").Output()
		if err == nil {
			s := sample{at: time.Now(), cpu: map[string]float64{}, mem: map[string]float64{}}
			for _, line := range strings.Split(string(out), "\n") {
				f := strings.Split(strings.TrimSpace(line), "|")
				if len(f) != 3 || !strings.HasPrefix(f[0], sm.project+"-") {
					continue
				}
				name := strings.TrimPrefix(f[0], sm.project+"-")
				name = regexp.MustCompile(`-\d+$`).ReplaceAllString(name, "")
				if strings.HasPrefix(name, "load-run-") {
					name = "generator"
				}
				cpu, _ := strconv.ParseFloat(strings.TrimSuffix(f[1], "%"), 64)
				s.cpu[name] = cpu
				s.mem[name] = parseMiB(strings.TrimSpace(strings.Split(f[2], "/")[0]))
			}
			sm.mu.Lock()
			sm.samples = append(sm.samples, s)
			sm.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func parseMiB(s string) float64 {
	units := []struct {
		suffix string
		mul    float64
	}{{"GiB", 1024}, {"MiB", 1}, {"KiB", 1.0 / 1024}, {"B", 1.0 / 1024 / 1024}}
	for _, u := range units {
		if v, ok := strings.CutSuffix(s, u.suffix); ok {
			f, _ := strconv.ParseFloat(v, 64)
			return f * u.mul
		}
	}
	return 0
}

// summary gives mean and max CPU (percent of one core) and max memory per
// container over the samples inside the window.
func (sm *sampler) summary(from, to time.Time) map[string]string {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	type acc struct{ sum, max, mem float64 }
	m := map[string]*acc{}
	n := map[string]int{}
	for _, s := range sm.samples {
		if !from.IsZero() && (s.at.Before(from) || s.at.After(to)) {
			continue
		}
		for name, cpu := range s.cpu {
			a := m[name]
			if a == nil {
				a = &acc{}
				m[name] = a
			}
			a.sum += cpu
			a.max = math.Max(a.max, cpu)
			a.mem = math.Max(a.mem, s.mem[name])
			n[name]++
		}
	}
	out := map[string]string{}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		a := m[k]
		out[k] = fmt.Sprintf("cpu mean %.0f%% max %.0f%%, mem max %.0f MiB (%d samples)", a.sum/float64(n[k]), a.max, a.mem, n[k])
	}
	return out
}

func str(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func num(m map[string]any, key string) float64 {
	v, _ := m[key].(float64)
	return v
}

func obj(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func cell(rows [][]string, i, j int) string {
	if i < len(rows) && j < len(rows[i]) {
		return rows[i][j]
	}
	return ""
}
