package benchmark

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// t0 is a Wednesday noon, the same as in the scenario tests.
var t0 = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

const (
	defaultTargets = 2000
	asnsPerCountry = 2
	nodesPerASN    = 2
	firstNodeASN   = 65001      // private use, RFC 6996
	firstTargetASN = 4200000000 // private use, RFC 6996
	maxPasses      = 7          // minutes every phase may replay: one for the framework's trial call, six measured

	historyDays     = 7
	historyInterval = 20 * time.Minute // three rows per pair and hour
	denseFromMin    = -8
	denseToMin      = 32

	// The test connection cuts every query at 60 s. The first full run lost a
	// baseline history query to that limit, so the engine's queries get more.
	engineMaxExecutionSec = 900
)

var benchCountries = []struct {
	code, continent string
	offsetMs        float64
}{
	{"DE", "EU", 6}, {"FR", "EU", 9}, {"NL", "EU", 7}, {"GB", "EU", 11}, {"ES", "EU", 18},
	{"IT", "EU", 15}, {"PL", "EU", 14}, {"SE", "EU", 16}, {"CH", "EU", 8}, {"AT", "EU", 10},
	{"US", "NA", 88}, {"CA", "NA", 95}, {"MX", "NA", 120}, {"BR", "SA", 196}, {"AR", "SA", 215},
	{"CL", "SA", 208}, {"JP", "AS", 228}, {"KR", "AS", 235}, {"IN", "AS", 140}, {"SG", "AS", 170},
	{"ID", "AS", 185}, {"AU", "OC", 281}, {"NZ", "OC", 290}, {"ZA", "AF", 165}, {"NG", "AF", 130},
}

func targetType(i int) (typ, category string) {
	switch i % 10 {
	case 0, 1:
		return "http", "cloud"
	case 2:
		return "http", "cdn"
	case 3:
		return "http", "service"
	case 4:
		return "dns", "dns_resolver"
	case 5, 6:
		return "dns", "dns_authoritative"
	case 7:
		return "ping", "reference"
	case 8:
		return "ping", "anchor"
	}
	return "tcp", "service"
}

// buildWorld returns 100 nodes in 50 country and network combinations (25
// countries with two networks each, two nodes per network, every second node
// with IPv6) and the given number of targets with one measurement type each,
// ten per provider. Every tenth target is measured over both IP versions.
func buildWorld(targets int) *scenario.World {
	w := &scenario.World{RandSeed: 7}
	ns := uuid.NewSHA1(uuid.NameSpaceOID, []byte("netpulse-benchmark"))
	idx := 0
	for ci, c := range benchCountries {
		for a := 0; a < asnsPerCountry; a++ {
			asn := uint32(firstNodeASN + ci*asnsPerCountry + a)
			for i := 1; i <= nodesPerASN; i++ {
				name := fmt.Sprintf("%s-B%02d-DC-%03d", c.code, ci*asnsPerCountry+a+1, i)
				n := scenario.Node{
					ID: uuid.NewSHA1(ns, []byte("node:"+name)), Name: name, PublicID: fmt.Sprintf("np-bench-%03d", idx),
					Country: c.code, Continent: c.continent, ASN: asn, ASName: fmt.Sprintf("Benchmark Network %02d", ci*asnsPerCountry+a+1),
					City: "Benchmark", Location: "BEN", IPv4: netip.AddrFrom4([4]byte{198, 18, byte(idx), 10}),
					HasIPv6: idx%2 == 0, Trust: "trusted", NetworkType: "DC", Status: "online",
					LatencyOffsetMs: c.offsetMs + float64(a)*1.5 + float64(i-1)*0.7, Quality: 100,
				}
				if n.HasIPv6 {
					n.IPv6 = netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 0, byte(idx), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10})
				}
				w.Nodes = append(w.Nodes, n)
				idx++
			}
		}
	}
	kinds := []string{"cloud", "cdn", "dns", "hosting", "content", "other"}
	for p := 0; p*10 < targets; p++ {
		slug := fmt.Sprintf("bench-p%03d", p)
		w.Providers = append(w.Providers, scenario.Provider{ID: uuid.NewSHA1(ns, []byte("provider:"+slug)), Slug: slug,
			Name: fmt.Sprintf("Bench Provider %03d", p), Kind: kinds[p%len(kinds)]})
	}
	for i := 0; i < targets; i++ {
		typ, category := targetType(i)
		slug := fmt.Sprintf("bench-t%04d", i)
		w.Targets = append(w.Targets, scenario.Target{
			ID: uuid.NewSHA1(ns, []byte("target:"+slug)), Slug: slug, Name: fmt.Sprintf("Bench Target %04d", i), Category: category,
			Host: fmt.Sprintf("t%04d.bench.test", i), ProviderSlug: fmt.Sprintf("bench-p%03d", i/10),
			ASN: uint32(firstTargetASN + i/10), ASName: fmt.Sprintf("Bench Provider %03d", i/10), Priority: 50,
			Types: []string{typ}, IPv6: i%10 == 4, BaseLatencyMs: 8 + float64(i%37),
		})
	}
	return w
}

func providerTargets(w *scenario.World, slug string) []uuid.UUID {
	var out []uuid.UUID
	for i := range w.Targets {
		if w.Targets[i].ProviderSlug == slug {
			out = append(out, w.Targets[i].ID)
		}
	}
	return out
}

func TestBuildWorld(t *testing.T) {
	w := buildWorld(defaultTargets)
	combos := map[string]bool{}
	prefixes := map[netip.Prefix]bool{}
	for _, n := range w.Nodes {
		combos[fmt.Sprintf("%s/%d", n.Country, n.ASN)] = true
		prefixes[netip.PrefixFrom(n.IPv4, 24).Masked()] = true
	}
	if len(w.Nodes) != 100 || len(combos) != 50 || len(prefixes) != 100 {
		t.Fatalf("nodes %d, country and network combinations %d, /24 prefixes %d", len(w.Nodes), len(combos), len(prefixes))
	}
	types := map[string]int{}
	ids := map[uuid.UUID]bool{}
	for _, tg := range w.Targets {
		types[tg.Types[0]]++
		ids[tg.ID] = true
	}
	if len(ids) != 2000 || len(w.Providers) != 200 || types["http"] != 800 || types["dns"] != 600 || types["ping"] != 400 || types["tcp"] != 200 {
		t.Fatalf("targets %d, providers %d, types %v", len(ids), len(w.Providers), types)
	}
	if got := len(providerTargets(w, "bench-p000")); got != 10 {
		t.Fatalf("targets of one provider = %d", got)
	}
}

type clock struct{ ns atomic.Int64 }

func (c *clock) Now() time.Time  { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) Set(t time.Time) { c.ns.Store(t.UnixNano()) }

type queryStat struct {
	Calls int
	Rows  int64
	Took  time.Duration // from the call until the rows were closed, so it includes reading them
}

// countingConn counts everything the engine sends to ClickHouse.
type countingConn struct {
	driver.Conn
	// maxExecutionSec replaces the 60 s limit of the test connection for the
	// engine's queries, so that a query beyond it is measured instead of cut off.
	maxExecutionSec int
	mu              sync.Mutex
	calls           int
	stats           map[string]*queryStat
	failed          []string
}

func (c *countingConn) limit(ctx context.Context) context.Context {
	if c.maxExecutionSec <= 0 {
		return ctx
	}
	return clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"max_execution_time": c.maxExecutionSec}))
}

func (c *countingConn) fail(label string, took time.Duration, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed = append(c.failed, fmt.Sprintf("%s after %d ms: %v", label, took.Milliseconds(), err))
}

func queryLabel(sql string) string {
	has := func(s string) bool { return strings.Contains(sql, s) }
	switch {
	case has("FROM agg_1m"):
		return "series_window"
	case has("FROM agg_5m"):
		return "history_agg_5m"
	case has("FROM agg_1h") && has("GROUPING(node_country)"):
		return "history_agg_1h_cross"
	case has("FROM agg_1h"):
		return "history_agg_1h"
	case has("FROM agg_perspective_1m") && has("toStartOfHour"):
		return "latency_reference"
	case has("FROM agg_perspective_1m") && has("uniqExact"):
		return "node_totals"
	case has("FROM agg_perspective_1m") && has("node_id"):
		return "perspectives"
	case has("FROM agg_perspective_1m"):
		return "latency_minutes"
	case has("FROM agg_global_1m"):
		return "ingest_lag"
	case has("FROM traceroutes"):
		return "path_pairs"
	case has("FROM routing_notable"):
		return "routing_notable"
	}
	return "other"
}

func (c *countingConn) record(label string, rows int64, took time.Duration, call bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stats == nil {
		c.stats = map[string]*queryStat{}
	}
	s := c.stats[label]
	if s == nil {
		s = &queryStat{}
		c.stats[label] = s
	}
	if call {
		c.calls++
		s.Calls++
	}
	s.Rows += rows
	s.Took += took
}

// take returns what was counted since the last call.
func (c *countingConn) take() (int, map[string]queryStat) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]queryStat, len(c.stats))
	for k, v := range c.stats {
		out[k] = *v
	}
	n := c.calls
	c.calls, c.stats = 0, nil
	return n, out
}

type countingRows struct {
	driver.Rows
	conn  *countingConn
	label string
	start time.Time
	rows  int64
	once  sync.Once
}

func (r *countingRows) Next() bool {
	ok := r.Rows.Next()
	if ok {
		r.rows++
	}
	return ok
}

func (r *countingRows) Close() error {
	err := r.Rows.Close()
	r.once.Do(func() {
		took := time.Since(r.start)
		r.conn.record(r.label, r.rows, took, false)
		if rerr := r.Rows.Err(); rerr != nil {
			r.conn.fail(r.label, took, rerr)
		}
	})
	return err
}

func (c *countingConn) Query(ctx context.Context, query string, args ...any) (driver.Rows, error) {
	label := queryLabel(query)
	c.record(label, 0, 0, true)
	start := time.Now()
	rows, err := c.Conn.Query(c.limit(ctx), query, args...)
	if err != nil {
		c.record(label, 0, time.Since(start), false)
		c.fail(label, time.Since(start), err)
		return nil, err
	}
	return &countingRows{Rows: rows, conn: c, label: label, start: start}, nil
}

func (c *countingConn) QueryRow(ctx context.Context, query string, args ...any) driver.Row {
	start := time.Now()
	row := c.Conn.QueryRow(c.limit(ctx), query, args...)
	label := queryLabel(query)
	c.record(label, 0, 0, true)
	c.record(label, 1, time.Since(start), false)
	return row
}

func (c *countingConn) Select(ctx context.Context, dest any, query string, args ...any) error {
	start := time.Now()
	err := c.Conn.Select(c.limit(ctx), dest, query, args...)
	label := queryLabel(query)
	c.record(label, 0, 0, true)
	c.record(label, 0, time.Since(start), false)
	return err
}

func (c *countingConn) Exec(ctx context.Context, query string, args ...any) error {
	start := time.Now()
	err := c.Conn.Exec(ctx, query, args...)
	c.record("exec", 0, 0, true)
	c.record("exec", 0, time.Since(start), false)
	return err
}

func (c *countingConn) PrepareBatch(ctx context.Context, query string, opts ...driver.PrepareBatchOption) (driver.Batch, error) {
	c.record("batch", 0, 0, true)
	return c.Conn.PrepareBatch(ctx, query, opts...)
}

func (c *countingConn) AsyncInsert(ctx context.Context, query string, wait bool, args ...any) error {
	c.record("async_insert", 0, 0, true)
	return c.Conn.AsyncInsert(ctx, query, wait, args...)
}

// pgCounter counts the statements pgx sends: single statements and the
// statements inside batches.
type pgCounter struct{ statements, batched atomic.Int64 }

func (c *pgCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.statements.Add(1)
	return ctx
}
func (c *pgCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (c *pgCounter) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (c *pgCounter) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {
	c.batched.Add(1)
}
func (c *pgCounter) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}
func (c *pgCounter) total() int64                                                    { return c.statements.Load() + c.batched.Load() }

// warnings keeps the engine's warnings, which say when a limit was hit.
type warnings struct {
	mu   sync.Mutex
	seen map[string]int
}

func (w *warnings) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (w *warnings) WithAttrs([]slog.Attr) slog.Handler           { return w }
func (w *warnings) WithGroup(string) slog.Handler                { return w }
func (w *warnings) Handle(_ context.Context, r slog.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[string]int{}
	}
	w.seen[r.Message]++
	return nil
}

type passRecord struct {
	phase  string
	minute int
	wall   time.Duration
	chN    int
	ch     map[string]queryStat
	pg     int64
	res    intelligence.PassResult
}

func (p passRecord) String() string {
	labels := make([]string, 0, len(p.ch))
	for l := range p.ch {
		labels = append(labels, l)
	}
	sort.Slice(labels, func(i, j int) bool { return p.ch[labels[i]].Took > p.ch[labels[j]].Took })
	var qs []string
	for _, l := range labels {
		s := p.ch[l]
		qs = append(qs, fmt.Sprintf("%s %dx %d ms %d rows", l, s.Calls, s.Took.Milliseconds(), s.Rows))
	}
	return fmt.Sprintf("%s t0%+dm: %d ms, clickhouse %d (engine counted %d), postgres %d statements, series %d, truncated %v, candidates %d, suppressed %v, opened %d updated %d closed %d open %d, paused %v | %s",
		p.phase, p.minute, p.wall.Milliseconds(), p.chN, p.res.Queries, p.pg, p.res.SeriesEvaluated, p.res.Truncated, p.res.Candidates,
		p.res.Suppressed, p.res.Opened, p.res.Updated, p.res.Closed, p.res.OpenAnomalies, p.res.Paused, strings.Join(qs, "; "))
}

type bench struct {
	b     *testing.B
	ctx   context.Context
	pool  *pgxpool.Pool // traced, used by the engine
	ch    *countingConn
	pg    *pgCounter
	warn  *warnings
	clock *clock
	eng   *intelligence.Engine
	all   []passRecord
}

func (h *bench) newEngine() {
	h.eng = intelligence.New(intelligence.Deps{Pool: h.pool, ClickHouse: h.ch, Now: h.clock.Now, Logger: slog.New(h.warn)})
}

func (h *bench) pass(tb testing.TB, phase string, minute int) passRecord {
	h.clock.Set(at(minute))
	h.ch.take()
	pg0 := h.pg.total()
	start := time.Now()
	res, err := h.eng.RunOnce(h.ctx)
	wall := time.Since(start)
	n, stats := h.ch.take()
	if err != nil || !res.Ran {
		tb.Fatalf("%s pass at t0%+dm after %d ms: ran=%v err=%v, failed queries %v, queries %v", phase, minute, wall.Milliseconds(), res.Ran, err, h.ch.failed, stats)
	}
	return passRecord{phase: phase, minute: minute, wall: wall, chN: n, ch: stats, pg: h.pg.total() - pg0, res: res}
}

// phase runs one sub-benchmark. Every iteration is one pass, one minute after
// the previous one, starting at first.
func (h *bench) phase(name string, first int) {
	next := first
	begin := len(h.all)
	last := begin // where the passes of the framework's final call start
	h.b.Run(name, func(b *testing.B) {
		last = len(h.all)
		b.ReportAllocs()
		var chN, pg, series, cands int
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if next >= first+maxPasses {
				b.Fatalf("phase %s has only %d minutes of data, run with -benchtime 6x or less", name, maxPasses)
			}
			r := h.pass(b, name, next)
			next++
			h.all = append(h.all, r)
			chN += r.chN
			pg += int(r.pg)
			series += r.res.SeriesEvaluated
			cands += r.res.Candidates
		}
		b.StopTimer()
		n := float64(b.N)
		b.ReportMetric(float64(chN)/n, "clickhouse-queries/op")
		b.ReportMetric(float64(pg)/n, "postgres-statements/op")
		b.ReportMetric(float64(series)/n, "series/op")
		b.ReportMetric(float64(cands)/n, "candidates/op")
	})
	// The framework calls the function once with one iteration before the
	// requested count. That pass is real and stays in the list, the summary
	// covers the final call only, like the numbers the framework prints.
	for i := begin; i < last; i++ {
		h.all[i].phase += " (trial call)"
	}
	measured := h.all[last:]
	if len(measured) == 0 {
		return
	}
	walls := make([]time.Duration, len(measured))
	for i, r := range measured {
		walls[i] = r.wall
	}
	sort.Slice(walls, func(i, j int) bool { return walls[i] < walls[j] })
	h.b.Logf("%s: %d measured passes, wall min %d ms, median %d ms, max %d ms", name, len(walls),
		walls[0].Milliseconds(), walls[len(walls)/2].Milliseconds(), walls[len(walls)-1].Milliseconds())
	for _, r := range h.all[begin:] {
		h.b.Log(r.String())
	}
}

func (h *bench) setting(key string, value int) {
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO system_settings (key, value) VALUES ($1, to_jsonb($2::int))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value); err != nil {
		h.b.Fatalf("setting %s: %v", key, err)
	}
}

func heapMB() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc) / (1 << 20)
}

// round runs all phases with the current settings: baselines, a pass that
// loads nothing new, quiet passes, a provider failure, a network outage.
func (h *bench) round(name string) {
	b := h.b
	if _, err := h.pool.Exec(h.ctx, `DELETE FROM anomalies`); err != nil {
		b.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `DELETE FROM intelligence_baselines`); err != nil {
		b.Fatal(err)
	}
	h.newEngine()
	h.clock.Set(at(2))
	h.ch.take()
	heap0 := heapMB()
	pg0 := h.pg.total()
	start := time.Now()
	res, err := h.eng.RebuildBaselines(h.ctx)
	took := time.Since(start)
	n, stats := h.ch.take()
	if err != nil || !res.Ran {
		b.Fatalf("%s: rebuild baselines after %d ms: ran=%v err=%v, failed queries %v, queries %v", name, took.Milliseconds(), res.Ran, err, h.ch.failed, stats)
	}
	var qs []string
	for _, l := range []string{"history_agg_5m", "history_agg_1h", "history_agg_1h_cross"} {
		s := stats[l]
		qs = append(qs, fmt.Sprintf("%s %d ms %d rows", l, s.Took.Milliseconds(), s.Rows))
	}
	kinds := []intelligence.ScopeKind{intelligence.KindTarget, intelligence.KindTargetIPV, intelligence.KindTargetCountry,
		intelligence.KindTargetASN, intelligence.KindCountry, intelligence.KindASN, intelligence.KindProvider,
		intelligence.KindCategory, intelligence.KindGlobal}
	var models []string
	for _, k := range kinds {
		models = append(models, fmt.Sprintf("%s %d", k, len(h.eng.Baselines().Keys(k))))
	}
	b.Logf("%s: RebuildBaselines %d ms, %d models (%s), %d series skipped, clickhouse %d queries (%s), postgres %d statements, heap %.0f MB before and %.0f MB after",
		name, took.Milliseconds(), res.Series, strings.Join(models, ", "), res.Skipped, n, strings.Join(qs, "; "),
		h.pg.total()-pg0, heap0, heapMB())

	// A second process would start like this: no baselines in memory, the first pass loads the persisted set.
	h.newEngine()
	cold := h.pass(b, name+"/cold_start", 2)
	h.all = append(h.all, cold)
	b.Logf("%s: first pass of a fresh engine (loads %d persisted baselines): %s", name, h.eng.Baselines().Len(), cold)

	h.phase(name+"/quiet", 3)
	h.phase(name+"/provider_failure", 11)
	if _, err := h.pool.Exec(h.ctx, `DELETE FROM anomalies`); err != nil {
		b.Fatal(err)
	}
	h.phase(name+"/network_outage", 27)
}

func BenchmarkDetectorPass(b *testing.B) {
	targets := defaultTargets
	if v := os.Getenv("NETPULSE_BENCH_TARGETS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 20 {
			b.Fatalf("NETPULSE_BENCH_TARGETS=%q: want a number of at least 20", v)
		}
		targets = n
	}
	base := testdb.Postgres(b)
	raw := testdb.ClickHouse(b)
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Minute)
	b.Cleanup(cancel)
	if err := scenario.FreezeTTL(ctx, raw); err != nil {
		b.Fatalf("freeze ttl: %v", err)
	}

	pg := &pgCounter{}
	cfg := base.Config()
	cfg.ConnConfig.Tracer = pg
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		b.Fatalf("traced pool: %v", err)
	}
	b.Cleanup(pool.Close)

	w := buildWorld(targets)
	start := time.Now()
	if err := w.Seed(ctx, base, t0); err != nil {
		b.Fatalf("seed: %v", err)
	}
	seedPG := time.Since(start)

	// History: the two hours around noon of the last seven days, three rows per
	// pair and hour. That gives every series, also every target in one network,
	// an hour-of-day baseline for the hours the passes run in. It is far less
	// than a real history, which matters for RebuildBaselines only.
	start = time.Now()
	historyRows := 0
	for d := historyDays; d >= 1; d-- {
		noon := t0.AddDate(0, 0, -d)
		n, err := w.Write(ctx, raw, noon.Add(-time.Hour), noon.Add(time.Hour), scenario.Options{Interval: historyInterval})
		if err != nil {
			b.Fatalf("history day -%d: %v", d, err)
		}
		historyRows += n
	}
	seedHistory := time.Since(start)

	// Dense data: one row per pair and minute. From t0+8 to t0+19 the ten
	// targets of one provider fail from 60 of the 100 nodes and the ten targets
	// of another provider answer 2.5 times slower. From t0+24 one network fails
	// towards every target.
	failing := w.PickNodes(0.6, 10)
	effects := []scenario.Effect{
		{Selector: scenario.Selector{Nodes: w.NodeIDs(failing), Targets: providerTargets(w, "bench-p000"), From: at(8), To: at(19)}, FailProbability: 1},
		{Selector: scenario.Selector{Targets: providerTargets(w, "bench-p001"), From: at(8), To: at(19)}, LatencyFactor: 2.5},
		{Selector: scenario.Selector{ASNs: []uint32{firstNodeASN}, From: at(24)}, FailProbability: 1},
	}
	start = time.Now()
	denseRows, err := w.Write(ctx, raw, at(denseFromMin), at(denseToMin), scenario.Options{Interval: time.Minute, Effects: effects})
	if err != nil {
		b.Fatalf("dense: %v", err)
	}
	seedDense := time.Since(start)

	var pairs, v6 int
	for _, t := range w.Targets {
		pairs += len(w.Nodes)
		if t.IPv6 {
			v6 += len(w.NodesWithIPv6())
		}
	}
	b.Logf("world: %d targets, %d providers, %d nodes in %d networks and %d countries, %d node and target pairs plus %d over IPv6",
		len(w.Targets), len(w.Providers), len(w.Nodes), len(scenario.ASNs(w.AllNodes())), len(scenario.Countries(w.AllNodes())), pairs, v6)
	b.Logf("seeded: postgres in %d ms; history %d rows in %d ms (%d days, t0-1h to t0+1h of each day, every %s); dense %d rows in %d ms (t0%+dm to t0%+dm, every minute)",
		seedPG.Milliseconds(), historyRows, seedHistory.Milliseconds(), historyDays, historyInterval, denseRows, seedDense.Milliseconds(), denseFromMin, denseToMin)

	var kTarget, kIPV, kCountry, kASN, countries, asns, stored uint64
	if err := raw.QueryRow(ctx, `SELECT uniqExact(target_id, type), uniqExact(target_id, type, ip_version), uniqExact(target_id, type, node_country),
			uniqExact(target_id, type, node_asn), uniqExact(node_country), uniqExact(node_asn), count()
		FROM agg_1m WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC')`, at(-5).Unix(), at(0).Unix()).
		Scan(&kTarget, &kIPV, &kCountry, &kASN, &countries, &asns, &stored); err != nil {
		b.Fatalf("count series: %v", err)
	}
	b.Logf("series in one five-minute window of agg_1m: target %d, target_ipv %d, target_country %d, target_asn %d, country %d, asn %d (%d stored rows)",
		kTarget, kIPV, kCountry, kASN, countries, asns, stored)

	h := &bench{b: b, ctx: ctx, pool: pool, ch: &countingConn{Conn: raw, maxExecutionSec: engineMaxExecutionSec}, pg: pg, warn: &warnings{}, clock: &clock{}}
	h.round("default_limits")
	h.setting("intelligence.max_series_per_scope", 200000)
	h.round("all_series")

	h.warn.mu.Lock()
	for msg, n := range h.warn.seen {
		b.Logf("engine warning %dx: %s", n, msg)
	}
	h.warn.mu.Unlock()
}
