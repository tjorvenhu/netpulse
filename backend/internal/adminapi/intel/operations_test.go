package intel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
)

type fakeQueues struct {
	list []core.QueueInfo
	err  error
}

func (f *fakeQueues) Queues(context.Context) ([]core.QueueInfo, error) { return f.list, f.err }

func withQueues(f *fakeQueues) envOption {
	return withDeps(func(d *core.Deps) { d.Queues = f })
}

// showCreate returns SHOW CREATE TABLE of a table in the throwaway ClickHouse
// database.
func (e *env) showCreate(table string) string {
	e.t.Helper()
	var s string
	if err := e.ch.QueryRow(context.Background(), "SHOW CREATE TABLE "+table).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// hasTTL reports whether the table definition carries a TTL of the given days.
func (e *env) hasTTL(table string, days int) bool {
	s := e.showCreate(table)
	return strings.Contains(s, fmt.Sprintf("toIntervalDay(%d)", days)) || strings.Contains(s, fmt.Sprintf("INTERVAL %d DAY", days))
}

func (e *env) setting(key string) string {
	e.t.Helper()
	var v string
	err := e.pool.QueryRow(context.Background(), `SELECT coalesce((SELECT value::text FROM system_settings WHERE key = $1), '')`, key).Scan(&v)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func TestPipelineAndQueues(t *testing.T) {
	queues := &fakeQueues{list: []core.QueueInfo{{Name: "results", Depth: 40, Consumers: 2}, {Name: "results.dlq", Depth: 2, Redelivered: 2, Detail: "dead letters"}}}
	e := newEnv(t, withWorld(), withQueues(queues))
	c := e.analyst

	p := data(c.must(200, "GET", "/pipeline", nil))
	lag, ok := p["ingest_lag_sec"].(float64)
	if !ok || lag < 0 || lag > 180 || obj(p["freshness"])["state"] != "live" || obj(p["freshness"])["newest_data_at"] == nil {
		t.Fatalf("ingest lag with fresh data: %v, freshness %v", p["ingest_lag_sec"], p["freshness"])
	}
	points := p["rows_per_minute"].([]any)
	sum, filled := 0.0, 0
	for _, pt := range points {
		v, ok := obj(pt)["v"].(float64)
		if !ok {
			t.Fatalf("a minute without a count: %v", pt)
		}
		sum += v
		if v > 0 {
			filled++
		}
	}
	if len(points) != 60 || sum == 0 || sum != p["rows_1h"] || filled < 10 || filled == 60 {
		t.Fatalf("rows per minute: %d points, %d with rows, sum %v, rows_1h %v", len(points), filled, sum, p["rows_1h"])
	}
	if p["rejected_1h"] != nil || p["duplicates_1h"] != nil || len(p["notes"].([]any)) != 2 || p["queue_depth"] != 42.0 {
		t.Fatalf("pipeline: rejected %v duplicates %v depth %v notes %v", p["rejected_1h"], p["duplicates_1h"], p["queue_depth"], p["notes"])
	}

	list := list(c.must(200, "GET", "/queues", nil))
	if len(list) != 2 || obj(list[0])["name"] != "results" || obj(list[0])["depth"] != 40.0 || obj(list[0])["consumers"] != 2.0 ||
		obj(list[0])["oldest_age_sec"] != nil || obj(list[1])["detail"] != "dead letters" {
		t.Fatalf("queues: %v", list)
	}

	// A message bus that does not answer.
	queues.err = errors.New("nats: timeout")
	if status, out, _ := c.do("GET", "/queues", nil); status != 503 || out["code"] != "unavailable" {
		t.Fatalf("queues with a failing bus: %d %v", status, out)
	}
	p = data(c.must(200, "GET", "/pipeline", nil))
	if p["queue_depth"] != nil || len(p["notes"].([]any)) != 3 {
		t.Fatalf("pipeline with a failing bus: depth %v notes %v", p["queue_depth"], p["notes"])
	}
}

func TestPipelineWithoutDataAndBus(t *testing.T) {
	e := newEnv(t, withClickHouse())
	c := e.analyst
	status, out, raw := c.do("GET", "/queues", nil)
	if status != 503 || out["code"] != "unavailable" || !strings.Contains(raw, "Deps.Queues") {
		t.Fatalf("queues without a source: %d %s", status, raw)
	}
	p := data(c.must(200, "GET", "/pipeline", nil))
	if p["ingest_lag_sec"] != nil || obj(p["freshness"])["state"] != "no_data" || p["rows_1h"] != 0.0 || p["queue_depth"] != nil ||
		len(p["rows_per_minute"].([]any)) != 60 || len(p["notes"].([]any)) != 3 {
		t.Fatalf("pipeline of an empty store: %v", p)
	}
}

func TestStorageAndRetention(t *testing.T) {
	e := newEnv(t, withWorld())
	c := e.admin

	s := data(e.analyst.must(200, "GET", "/storage", nil))
	pg := obj(s["postgres"])
	tables := pg["tables"].([]any)
	if pg["database_bytes"].(float64) < 1_000_000 || !strings.HasPrefix(pg["database"].(string), "np_test_") || len(tables) < 10 || len(tables) > 20 {
		t.Fatalf("postgres storage: %v bytes, %d tables", pg["database_bytes"], len(tables))
	}
	prev := -1.0
	for _, tb := range tables {
		tb := obj(tb)
		total := tb["total_bytes"].(float64)
		if tb["name"] == "" || total <= 0 || tb["table_bytes"].(float64) < 0 || tb["index_bytes"].(float64) < 0 || prev >= 0 && total > prev {
			t.Fatalf("postgres table: %v (previous %v bytes)", tb, prev)
		}
		prev = total
	}
	ch := obj(s["clickhouse"])
	byName := map[string]map[string]any{}
	for _, tb := range ch["tables"].([]any) {
		byName[obj(tb)["name"].(string)] = obj(tb)
	}
	m := byName["measurements"]
	if m == nil || m["rows"] != float64(e.world.Measurements) || m["bytes_on_disk"].(float64) <= 0 || m["uncompressed_bytes"].(float64) <= m["bytes_on_disk"].(float64)/10 ||
		m["compression_ratio"].(float64) <= 0 || m["parts"].(float64) < 1 || m["ttl_days"] != 7.0 {
		t.Fatalf("measurements table: %v (fixture has %d rows)", m, e.world.Measurements)
	}
	for name, ttl := range map[string]any{"agg_1m": 30.0, "agg_5m": 90.0, "agg_1h": 730.0, "agg_1d": nil, "routing_notable": nil, "traceroutes": 30.0} {
		if byName[name] == nil || byName[name]["ttl_days"] != ttl {
			t.Errorf("table %s: %v, want ttl_days %v", name, byName[name], ttl)
		}
	}
	if byName["agg_1m_mv"] != nil || byName["traceroutes"]["rows"] != 0.0 || byName["traceroutes"]["compression_ratio"] != nil {
		t.Fatalf("views are not tables, and an empty table has no ratio: %v %v", byName["agg_1m_mv"], byName["traceroutes"])
	}
	if !strings.HasPrefix(ch["database"].(string), "np_test_") || ch["rows"].(float64) < float64(e.world.Measurements) || ch["bytes_on_disk"].(float64) < m["bytes_on_disk"].(float64) ||
		ch["compression_ratio"].(float64) <= 0 {
		t.Fatalf("clickhouse totals: %v", ch)
	}
	growth := ch["growth"].([]any)
	rows := 0.0
	for _, g := range growth {
		rows += obj(g)["rows"].(float64)
	}
	if len(growth) != 14 || obj(growth[13])["day"] != e.now.Format("2006-01-02") || rows < float64(e.world.Measurements) {
		t.Fatalf("growth: %d days, last %v, %v rows", len(growth), obj(growth[len(growth)-1])["day"], rows)
	}
	want := []struct {
		key           string
		def, min, max float64
		table         string
	}{{"retention.raw_days", 7, 1, 90, "measurements"}, {"retention.agg_1m_days", 30, 1, 365, "agg_1m"},
		{"retention.agg_5m_days", 90, 1, 1095, "agg_5m"}, {"retention.agg_1h_days", 730, 30, 3650, "agg_1h"},
		{"retention.agg_1d_days", 0, 0, 36500, "agg_1d"}, {"retention.traceroute_days", 30, 1, 365, "traceroutes"},
		{"retention.node_metrics_days", 30, 1, 365, "node_metrics"}, {"retention.agg_node_1h_days", 730, 30, 3650, "agg_node_1h"},
		{"retention.routing_raw_days", 7, 1, 90, "routing_events"}, {"retention.audit_log_days", 400, 90, 3650, "audit_logs"}}
	ret := s["retention"].([]any)
	if len(ret) != len(want) {
		t.Fatalf("retention: %v", ret)
	}
	for i, w := range want {
		r := obj(ret[i])
		if r["key"] != w.key || r["days"] != w.def || r["default_days"] != w.def || r["min_days"] != w.min || r["max_days"] != w.max ||
			r["stored"] != false || r["table"] != w.table || r["applied_days"] != w.def || r["updated_at"] != nil {
			t.Errorf("retention setting %d: %v", i, r)
		}
	}

	// Validation: nothing reaches ClickHouse or the settings.
	for name, tc := range map[string]struct{ body, field string }{
		"raw longer than 1m":   {`{"retention.raw_days": 40}`, "retention.raw_days"},
		"1h shorter than 5m":   {`{"retention.agg_1h_days": 60}`, "retention.agg_1h_days"},
		"1m longer than 5m":    {`{"retention.raw_days": 20, "retention.agg_1m_days": 100}`, "retention.agg_1m_days"},
		"order within request": {`{"retention.agg_1m_days": 60, "retention.agg_5m_days": 45}`, "retention.agg_5m_days"},
		"raw too short":        {`{"retention.raw_days": 0}`, "retention.raw_days"},
		"raw too long":         {`{"retention.raw_days": 91}`, "retention.raw_days"},
		"1m too long":          {`{"retention.agg_1m_days": 366}`, "retention.agg_1m_days"},
		"5m too long":          {`{"retention.agg_5m_days": 1096}`, "retention.agg_5m_days"},
		"1h too short":         {`{"retention.agg_1h_days": 29}`, "retention.agg_1h_days"},
		"negative":             {`{"retention.raw_days": -3}`, "retention.raw_days"},
		"fraction":             {`{"retention.raw_days": 7.5}`, "retention.raw_days"},
		"whole fraction":       {`{"retention.raw_days": 7.0}`, "retention.raw_days"},
		"exponent":             {`{"retention.raw_days": 1e1}`, "retention.raw_days"},
		"string":               {`{"retention.raw_days": "7"}`, "retention.raw_days"},
		"null":                 {`{"retention.raw_days": null}`, "retention.raw_days"},
		"boolean":              {`{"retention.raw_days": true}`, "retention.raw_days"},
		"list":                 {`{"retention.raw_days": [7]}`, "retention.raw_days"},
		"injection":            {`{"retention.raw_days": "7 DAY, bucket + INTERVAL 1"}`, "retention.raw_days"},
		"unknown key":          {`{"retention.agg_2d_days": 10}`, "retention.agg_2d_days"},
		"1d shorter than 1h":   {`{"retention.agg_1d_days": 100}`, "retention.agg_1d_days"},
		"1d negative":          {`{"retention.agg_1d_days": -1}`, "retention.agg_1d_days"},
		"traceroutes too long": {`{"retention.traceroute_days": 366}`, "retention.traceroute_days"},
		"node 1h too short":    {`{"retention.agg_node_1h_days": 29}`, "retention.agg_node_1h_days"},
		"routing raw too long": {`{"retention.routing_raw_days": 91}`, "retention.routing_raw_days"},
		"audit log too short":  {`{"retention.audit_log_days": 89}`, "retention.audit_log_days"},
		"metrics zero":         {`{"retention.node_metrics_days": 0}`, "retention.node_metrics_days"},
		"table as key":         {`{"measurements": 3}`, "measurements"},
		"two errors":           {`{"retention.raw_days": 0, "retention.agg_1m_days": 5000}`, "retention.agg_1m_days,retention.raw_days"},
		"empty":                {`{}`, ""},
		"not an object":        {`[5]`, ""},
	} {
		status, out, raw := c.do("PATCH", "/storage/retention", tc.body)
		if status != 400 || problemFields(out) != tc.field {
			t.Errorf("retention (%s): %d, fields %q, want %q: %s", name, status, problemFields(out), tc.field, raw)
		}
	}
	if status, _, raw := e.operator.do("PATCH", "/storage/retention", `{"retention.raw_days": 5}`); status != 403 {
		t.Fatalf("retention as operator: %d %s", status, raw)
	}
	if !e.hasTTL("measurements", 7) || !e.hasTTL("agg_1m", 30) || e.count(`SELECT count(*) FROM system_settings WHERE key LIKE 'retention.%'`) != 0 || e.audits("storage.retention", "") != 0 {
		t.Fatal("a refused retention change altered a table, a setting or the audit log")
	}

	// A shorter retention, finest table first.
	res := data(c.must(200, "PATCH", "/storage/retention", `{"retention.agg_1m_days": 20, "retention.raw_days": 5}`))
	changed := res["changed"].([]any)
	if len(changed) != 2 || obj(changed[0])["table"] != "measurements" || obj(changed[0])["from_days"] != 7.0 || obj(changed[0])["to_days"] != 5.0 ||
		obj(changed[1])["table"] != "agg_1m" || obj(changed[1])["to_days"] != 20.0 {
		t.Fatalf("changed: %v", changed)
	}
	if notes := res["notes"].([]any); len(notes) < 1 || !strings.Contains(notes[0].(string), "materialize_ttl_after_modify = 0") {
		t.Fatalf("notes: %v", res["notes"])
	}
	raw := obj(res["retention"].([]any)[0])
	if raw["days"] != 5.0 || raw["stored"] != true || raw["applied_days"] != 5.0 || raw["updated_by"] != c.id.String() || raw["default_days"] != 7.0 {
		t.Fatalf("raw retention after the change: %v", raw)
	}
	if !e.hasTTL("measurements", 5) || !e.hasTTL("agg_1m", 20) || !e.hasTTL("agg_5m", 90) || !e.hasTTL("agg_1h", 730) {
		t.Fatalf("table definitions after the change:\n%s\n%s", e.showCreate("measurements"), e.showCreate("agg_1m"))
	}
	if e.setting("retention.raw_days") != "5" || e.setting("retention.agg_1m_days") != "20" || e.setting("retention.agg_5m_days") != "" {
		t.Fatalf("settings: raw %q, 1m %q, 5m %q", e.setting("retention.raw_days"), e.setting("retention.agg_1m_days"), e.setting("retention.agg_5m_days"))
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'storage.retention' AND actor_id = $1
		AND details->'retention.raw_days'->>'from' = '7' AND details->'retention.raw_days'->>'to' = '5'
		AND details->'retention.agg_1m_days'->>'to' = '20' AND details->'tables' = '["measurements", "agg_1m"]'::jsonb`, c.id); n != 1 || e.audits("storage.retention", "") != 1 {
		t.Fatalf("audit rows of the change: %d matching, %d in total", n, e.audits("storage.retention", ""))
	}
	// The change did not rewrite or remove data, and GET /storage shows it.
	s = data(e.analyst.must(200, "GET", "/storage", nil))
	for _, tb := range obj(s["clickhouse"])["tables"].([]any) {
		if tb := obj(tb); tb["name"] == "measurements" && (tb["rows"] != float64(e.world.Measurements) || tb["ttl_days"] != 5.0) {
			t.Fatalf("measurements after the change: %v", tb)
		}
	}
	if r := obj(s["retention"].([]any)[1]); r["days"] != 20.0 || r["applied_days"] != 20.0 || r["stored"] != true {
		t.Fatalf("1m retention in GET /storage: %v", r)
	}

	// A longer retention, coarsest table first.
	res = data(c.must(200, "PATCH", "/storage/retention", `{"retention.agg_5m_days": 120, "retention.agg_1h_days": 800}`))
	changed = res["changed"].([]any)
	if len(changed) != 2 || obj(changed[0])["table"] != "agg_1h" || obj(changed[1])["table"] != "agg_5m" || !e.hasTTL("agg_5m", 120) || !e.hasTTL("agg_1h", 800) {
		t.Fatalf("longer retention: %v", changed)
	}
	// The stored values now take part in the order rule.
	if status, out, raw := c.do("PATCH", "/storage/retention", `{"retention.agg_1m_days": 121}`); status != 400 || problemFields(out) != "retention.agg_1m_days" {
		t.Fatalf("order rule against stored values: %d %s", status, raw)
	}

	// The tables outside the chain, the daily rollup and the audit log.
	res = data(c.must(200, "PATCH", "/storage/retention", `{"retention.agg_1d_days": 1000, "retention.traceroute_days": 14,
		"retention.node_metrics_days": 20, "retention.agg_node_1h_days": 400, "retention.routing_raw_days": 3, "retention.audit_log_days": 500}`))
	if len(res["changed"].([]any)) != 6 || !e.hasTTL("agg_1d", 1000) || !e.hasTTL("traceroutes", 14) || !e.hasTTL("node_metrics", 20) ||
		!e.hasTTL("agg_node_1h", 400) || !e.hasTTL("routing_events", 3) || e.setting("retention.audit_log_days") != "500" {
		t.Fatalf("other tables: %v\n%s", res["changed"], e.showCreate("agg_1d"))
	}
	for _, r := range res["retention"].([]any) {
		if r := obj(r); r["key"] == "retention.audit_log_days" && (r["days"] != 500.0 || r["applied_days"] != 500.0 || r["table"] != "audit_logs") {
			t.Fatalf("audit log setting: %v", r)
		}
	}
	if status, out, raw := c.do("PATCH", "/storage/retention", `{"retention.agg_1d_days": 799}`); status != 400 || problemFields(out) != "retention.agg_1d_days" {
		t.Fatalf("1d shorter than the stored 1h: %d %s", status, raw)
	}
	// 0 removes the expiry of the daily rollup; then the hourly one may grow.
	c.must(200, "PATCH", "/storage/retention", `{"retention.agg_1d_days": 0}`)
	if strings.Contains(e.showCreate("agg_1d"), "TTL") || e.setting("retention.agg_1d_days") != "0" {
		t.Fatalf("unlimited agg_1d:\n%s", e.showCreate("agg_1d"))
	}
	c.must(200, "PATCH", "/storage/retention", `{"retention.agg_1d_days": 0, "retention.agg_1h_days": 900}`)
	if !e.hasTTL("agg_1h", 900) || strings.Contains(e.showCreate("agg_1d"), "TTL") {
		t.Fatal("a longer hourly rollup under an unlimited daily one")
	}
	c.must(200, "PATCH", "/storage/retention", `{"retention.agg_1h_days": 800}`)

	// An ALTER that fails in the middle: the tables before it and their
	// settings are changed, the rest stays.
	for _, stmt := range []string{"DROP VIEW agg_5m_mv", "DROP TABLE agg_5m"} {
		if err := e.ch.Exec(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	status, out, body := c.do("PATCH", "/storage/retention", `{"retention.raw_days": 3, "retention.agg_1m_days": 10, "retention.agg_5m_days": 60, "retention.agg_1h_days": 700}`)
	detail, _ := out["detail"].(string)
	if status != 503 || out["code"] != "unavailable" || !strings.Contains(detail, "alter agg_5m") || !strings.Contains(detail, "measurements (3 days), agg_1m (10 days)") {
		t.Fatalf("partial failure: %d %s", status, body)
	}
	if !e.hasTTL("measurements", 3) || !e.hasTTL("agg_1m", 10) || !e.hasTTL("agg_1h", 800) {
		t.Fatal("partial failure: the tables are not in the reported state")
	}
	if e.setting("retention.raw_days") != "3" || e.setting("retention.agg_1m_days") != "10" || e.setting("retention.agg_5m_days") != "120" || e.setting("retention.agg_1h_days") != "800" {
		t.Fatalf("partial failure: settings raw %q, 1m %q, 5m %q, 1h %q", e.setting("retention.raw_days"), e.setting("retention.agg_1m_days"),
			e.setting("retention.agg_5m_days"), e.setting("retention.agg_1h_days"))
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'storage.retention' AND details->>'failed_table' = 'agg_5m'
		AND details->'retention.raw_days'->>'to' = '3' AND NOT details ? 'retention.agg_5m_days'`); n != 1 {
		t.Fatal("partial failure: no audit row that names the failed table")
	}
	// GET /storage shows the drift between the setting and the missing table.
	s = data(e.analyst.must(200, "GET", "/storage", nil))
	if r := obj(s["retention"].([]any)[2]); r["days"] != 120.0 || r["applied_days"] != nil {
		t.Fatalf("5m retention without its table: %v", r)
	}
}
