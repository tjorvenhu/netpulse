package intel

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// counts runs GET requests and compares the number of returned rows.
func (c *client) counts(t *testing.T, path string, cases map[string]int) {
	t.Helper()
	for query, want := range cases {
		got := list(c.must(200, "GET", path+query, nil))
		if len(got) != want {
			t.Errorf("GET %s%s: %d rows, want %d", path, query, len(got), want)
		}
	}
}

func (c *client) refused(t *testing.T, path string, queries ...string) {
	t.Helper()
	for _, q := range queries {
		if status, _, raw := c.do("GET", path+q, nil); status != 400 {
			t.Errorf("GET %s%s: %d, want 400: %s", path, q, status, raw)
		}
	}
}

// pages walks a list with the given page size and returns the value of key
// of every row.
func (c *client) pages(t *testing.T, path string, limit int, key string) []string {
	t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var out []string
	cursor := ""
	for page := 0; page < 50; page++ {
		res := c.must(200, "GET", path+sep+"limit="+string(rune('0'+limit))+"&cursor="+url.QueryEscape(cursor), nil)
		rows := list(res)
		if len(rows) > limit {
			t.Fatalf("GET %s: page of %d rows with limit %d", path, len(rows), limit)
		}
		for _, r := range rows {
			out = append(out, obj(r)[key].(string))
		}
		if cursor = nextCursor(res); cursor == "" {
			return out
		}
	}
	t.Fatalf("GET %s: the pages do not end", path)
	return nil
}

func distinct(vals []string) int {
	seen := map[string]bool{}
	for _, v := range vals {
		seen[v] = true
	}
	return len(seen)
}

func ts(t time.Time) string { return url.QueryEscape(t.Format(time.RFC3339)) }

func TestAnomaliesCorrelationExternalStatus(t *testing.T) {
	e := newEnv(t, withWorld())
	c := e.analyst
	quad9 := e.world.Target("quad9-dns")
	main := e.incident("Quad9")
	e.exec(`INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, scope_type, scope_id, dimension, severity, status, closed_at, fingerprint) VALUES
		($1, $3, $3, $3, 'loss', 'country', 'DE', '{}', 'minor', 'dismissed', $4, 'loss|country|DE'),
		($2, $3, $3, $3, 'latency_shift', 'asn', '3320', '{"node_country":"FR","ip_version":6}', 'moderate', 'open', NULL, 'latency|asn|3320')`,
		uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), e.now.Add(-5*time.Hour), e.now.Add(-4*time.Hour))

	c.counts(t, "/anomalies", map[string]int{
		"":                                        5,
		"?status=open":                            3,
		"?status=closed,dismissed":                2,
		"?kind=dns_failure":                       1,
		"?kind=dns_failure,latency_shift":         3,
		"?severity=major":                         3,
		"?scope_type=country,asn":                 2,
		"?target=" + quad9.ID.String():            3,
		"?target=" + uuid.NewString():             0,
		"?country=de":                             1,
		"?country=FR":                             1,
		"?asn=AS3320":                             1,
		"?asn=3320&status=closed":                 0,
		"?incident=" + main.ID.String():           1,
		"?attached=false":                         4,
		"?attached=true":                          1,
		"?from=" + ts(e.now.Add(-45*time.Minute)): 2,
		"?to=" + ts(e.now.Add(-45*time.Minute)):   3,
		"?from=" + ts(e.now.Add(-6*time.Hour)) + "&to=" + ts(e.now.Add(-time.Hour)): 2,
	})
	c.refused(t, "/anomalies", "?status=new", "?target=quad9", "?incident=NP-1", "?severity=bad", "?scope_type=planet", "?country=DEU", "?attached=x", "?cursor=x")
	if ids := c.pages(t, "/anomalies", 2, "id"); len(ids) != 5 || distinct(ids) != 5 {
		t.Fatalf("anomaly pages: %v", ids)
	}

	attached := obj(list(c.must(200, "GET", "/anomalies?attached=true", nil))[0])
	if attached["incident_id"] != main.ID.String() || attached["incident_public_id"] != main.PublicID || attached["scope_label"] != quad9.Name ||
		attached["observed"] != 0.31 || attached["baseline"] != 0.99 || attached["nodes_observing"] != 8.0 || attached["closed_at"] != nil ||
		attached["fingerprint"] == "" || attached["dimension"] == nil || attached["details"] == nil {
		t.Fatalf("attached anomaly: %v", attached)
	}
	other := obj(list(c.must(200, "GET", "/anomalies?asn=3320", nil))[0])
	if other["scope_label"] != nil || other["observed"] != nil || other["incident_id"] != nil || obj(other["dimension"])["node_country"] != "FR" {
		t.Fatalf("anomaly without target, value and incident: %v", other)
	}
	// The detail of an incident lists its anomalies.
	if got := data(c.must(200, "GET", "/incidents/"+main.PublicID, nil))["anomalies"].([]any); len(got) != 1 || obj(got[0])["kind"] != "dns_failure" {
		t.Fatalf("anomalies of the incident: %v", got)
	}

	// Correlation.
	cor := data(c.must(200, "GET", "/correlation", nil))
	groups := cor["open_anomalies"].([]any)
	if len(groups) != 3 || cor["open_anomalies_total"] != 3.0 || cor["unattached_anomalies"] != 2.0 {
		t.Fatalf("open anomalies: %v total %v unattached %v", groups, cor["open_anomalies_total"], cor["unattached_anomalies"])
	}
	for _, g := range groups {
		g := obj(g)
		if g["count"] != 1.0 || g["oldest_detected_at"] == nil || g["kind"] == "node_dropout" {
			t.Fatalf("group: %v", g)
		}
		if g["kind"] == "dns_failure" && (g["scope_type"] != "target" || g["unattached"] != 0.0) {
			t.Fatalf("dns_failure group: %v", g)
		}
	}
	byStatus := obj(cor["incidents_by_status"])
	for status, want := range map[string]float64{"suspected": 0, "investigating": 2, "confirmed": 1, "monitoring": 0, "resolved": 1, "false_positive": 1} {
		if byStatus[status] != want {
			t.Errorf("incidents with status %s: %v, want %v", status, byStatus[status], want)
		}
	}
	activity := obj(cor["activity"])
	if cor["open_incidents"] != 3.0 || activity["last_anomaly_detected_at"] == nil || activity["last_anomaly_closed_at"] == nil ||
		activity["last_incident_detected_at"] == nil || activity["last_automatic_event_at"] == nil || activity["last_evidence_at"] == nil {
		t.Fatalf("correlation: open %v, activity %v", cor["open_incidents"], activity)
	}
	if len(cor["settings"].([]any)) != 0 || len(cor["notes"].([]any)) != 3 || !strings.Contains(cor["notes"].([]any)[0].(string), "no table of correlation rules") {
		t.Fatalf("settings %v notes %v", cor["settings"], cor["notes"])
	}
	e.exec(`INSERT INTO system_settings (key, value) VALUES ('intelligence.min_nodes', '3'), ('intelligencexother', '1'), ('scheduler.enabled', 'true')`)
	cor = data(c.must(200, "GET", "/correlation", nil))
	settings := cor["settings"].([]any)
	if len(settings) != 1 || obj(settings[0])["key"] != "intelligence.min_nodes" || obj(settings[0])["value"] != 3.0 || len(cor["notes"].([]any)) != 2 {
		t.Fatalf("stored settings: %v, notes %v", settings, cor["notes"])
	}

	// External status.
	c.counts(t, "/external-status", map[string]int{
		"":                                   1,
		"?provider=Quad9":                    1,
		"?provider=aws,cloudflare":           0,
		"?status=investigating":              1,
		"?status=resolved":                   0,
		"?resolved=false":                    1,
		"?resolved=true":                     0,
		"?q=frankfurt":                       1,
		"?q=tokyo":                           0,
		"?from=" + ts(e.now.Add(-time.Hour)): 1,
		"?to=" + ts(e.now.Add(-time.Hour)):   0,
	})
	c.refused(t, "/external-status", "?resolved=perhaps", "?from=today", "?cursor=x")
	ev := obj(list(c.must(200, "GET", "/external-status", nil))[0])
	if ev["provider"] != "quad9" || ev["provider_name"] != "Quad9" || ev["external_id"] != "ext-1" || ev["impact"] != "minor" ||
		ev["url"] != "https://status.quad9.example/1" || ev["started_at"] == nil || ev["resolved_at"] != nil || ev["updated_at"] == nil {
		t.Fatalf("external status entry: %v", ev)
	}
	e.exec(`INSERT INTO external_status_events (id, provider_id, external_id, title, status, started_at, resolved_at, updated_at)
		SELECT $1, id, 'ext-2', 'Network maintenance', 'resolved', $2, $3, $3 FROM providers WHERE slug = 'aws'`,
		uuid.Must(uuid.NewV7()), e.now.Add(-30*time.Hour), e.now.Add(-29*time.Hour))
	if ids := c.pages(t, "/external-status", 1, "external_id"); len(ids) != 2 || ids[0] != "ext-1" || ids[1] != "ext-2" {
		t.Fatalf("external status pages: %v", ids)
	}
	c.counts(t, "/external-status", map[string]int{"?resolved=true": 1, "?provider=aws": 1, "?from=" + ts(e.now.Add(-time.Hour)): 1})
}

func TestRoutingEvents(t *testing.T) {
	e := newEnv(t, withWorld())
	c := e.analyst
	c.counts(t, "/routing/events", map[string]int{
		"":                                 3,
		"?kind=origin_change":              1,
		"?kind=origin_change,rpki_invalid": 2,
		"?kind=leak_suspected":             0,
		"?severity=moderate":               1,
		"?rpki=invalid":                    2,
		"?asn=19281":                       1,
		"?asn=AS64500,3215":                2,
		"?prefix=9.9.9.0/24":               1,
		"?prefix=9.9.9.77/24":              1,
		"?prefix=9.9.8.0/24":               0,
		"?range=1h&kind=origin_change":     1,
		"?from=" + ts(e.now.Add(-30*time.Minute)):                                        1,
		"?from=" + ts(e.now.Add(-3*time.Hour)) + "&to=" + ts(e.now.Add(-30*time.Minute)): 2,
	})
	c.refused(t, "/routing/events", "?prefix=9.9.9.0", "?severity=bad", "?rpki=maybe", "?asn=-1", "?range=1y", "?cursor=x",
		"?from="+ts(e.now.Add(-200*24*time.Hour)))

	change := obj(list(c.must(200, "GET", "/routing/events?kind=origin_change", nil))[0])
	path := change["as_path"].([]any)
	if change["prefix"] != "9.9.9.0/24" || change["origin_asn"] != 64500.0 || change["previous_origin_asn"] != 19281.0 || change["suspected"] != true ||
		change["rpki"] != "invalid" || change["severity"] != "major" || change["peers_seen"] != 14.0 || change["ip_version"] != 4.0 ||
		len(path) != 3 || path[2] != 64500.0 || len(change["collectors"].([]any)) != 2 || change["details"] == nil || change["origin_name"] != nil {
		t.Fatalf("origin change: %v", change)
	}
	withdrawal := obj(list(c.must(200, "GET", "/routing/events?severity=moderate", nil))[0])
	if withdrawal["prefix"] != nil || withdrawal["previous_origin_asn"] != nil || withdrawal["suspected"] != false || withdrawal["rpki"] != "unknown" {
		t.Fatalf("mass withdrawal: %v", withdrawal)
	}
	// The origin network is named from the registry.
	var name string
	if err := e.pool.QueryRow(t.Context(), `SELECT name FROM autonomous_systems WHERE asn = 3215`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if invalid := obj(list(c.must(200, "GET", "/routing/events?kind=rpki_invalid", nil))[0]); invalid["origin_name"] != name || invalid["country"] == nil {
		t.Fatalf("named origin: %v, want %q", invalid, name)
	}
	if kinds := c.pages(t, "/routing/events", 1, "kind"); strings.Join(kinds, ",") != "origin_change,rpki_invalid,mass_withdrawal" {
		t.Fatalf("routing pages: %v", kinds)
	}
	if kinds := c.pages(t, "/routing/events?rpki=invalid", 2, "kind"); len(kinds) != 2 {
		t.Fatalf("routing pages with filter: %v", kinds)
	}
}

func TestRoutingEventsWithoutStore(t *testing.T) {
	e := newEnv(t)
	if status, out, _ := e.analyst.do("GET", "/routing/events", nil); status != 503 || out["code"] != "unavailable" {
		t.Fatalf("without ClickHouse: %d %v", status, out)
	}
}

func TestWatchlist(t *testing.T) {
	e := newEnv(t)
	c := e.operator
	e.exec(`INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin, entity_type, entity_id) VALUES ($1, '9.9.9.0/24', '{19281}', 'Quad9 anycast', 'auto', 'target', 'x')`,
		uuid.Must(uuid.NewV7()))

	for name, body := range map[string]map[string]any{
		"private":       {"prefix": "10.0.0.0/8"},
		"host bits":     {"prefix": "198.51.100.1/24"},
		"no prefix":     {"prefix": "nonsense"},
		"address only":  {"prefix": "198.51.100.0"},
		"default route": {"prefix": "0.0.0.0/0"},
		"too short":     {"prefix": "2001::/8"},
		"mapped":        {"prefix": "::ffff:1.2.3.0/120"},
		"loopback":      {"prefix": "127.0.0.0/8"},
		"carrier nat":   {"prefix": "100.64.0.0/10"},
		"unique local":  {"prefix": "fd00::/16"},
		"missing":       {},
		"label":         {"prefix": "198.51.100.0/24", "label": strings.Repeat("x", 201)},
	} {
		status, out, raw := c.do("POST", "/routing/watchlist", body)
		want := "prefix"
		if name == "label" {
			want = "label"
		}
		if status != 400 || problemFields(out) != want {
			t.Errorf("create (%s): %d %s", name, status, raw)
		}
	}
	for _, asn := range []int64{0, -5, 23456, 64496, 64512, 65535, 65551, 4200000000, 4294967295, 4294967296} {
		status, out, raw := c.do("POST", "/routing/watchlist", map[string]any{"prefix": "198.51.100.0/24", "expected_origins": []int64{3320, asn}})
		if status != 400 || problemFields(out) != "expected_origins" {
			t.Errorf("create with AS%d: %d %s", asn, status, raw)
		}
	}
	if n := e.count(`SELECT count(*) FROM routing_watchlist`); n != 1 {
		t.Fatalf("%d entries after refused creates", n)
	}

	created := data(c.must(201, "POST", "/routing/watchlist", map[string]any{"prefix": " 198.51.100.0/24 ", "expected_origins": []int64{3320, 1299, 3320}, "label": "Test network"}))
	id := created["id"].(string)
	origins := created["expected_origins"].([]any)
	if created["prefix"] != "198.51.100.0/24" || created["origin"] != "manual" || len(origins) != 2 || origins[0] != 1299.0 || created["label"] != "Test network" {
		t.Fatalf("created: %v", created)
	}
	if e.audits("routing_watchlist.create", id) != 1 {
		t.Fatal("create: no audit row")
	}
	c.must(409, "POST", "/routing/watchlist", map[string]any{"prefix": "198.51.100.0/24"})
	v6 := data(c.must(201, "POST", "/routing/watchlist", map[string]any{"prefix": "2001:db8:1::/48", "expected_origins": []int64{4199999999}}))
	if v6["prefix"] != "2001:db8:1::/48" || len(v6["expected_origins"].([]any)) != 1 || v6["label"] != "" {
		t.Fatalf("IPv6 entry: %v", v6)
	}

	if got := data(e.analyst.must(200, "GET", "/routing/watchlist/"+id, nil)); got["prefix"] != "198.51.100.0/24" {
		t.Fatalf("get: %v", got)
	}
	e.analyst.counts(t, "/routing/watchlist", map[string]int{
		"":                          3,
		"?q=test":                   1,
		"?q=9.9.9":                  1,
		"?origin=auto":              1,
		"?origin=manual":            2,
		"?asn=1299":                 1,
		"?asn=19281,3320":           2,
		"?prefix=198.51.100.128/25": 1,
		"?prefix=198.51.0.0/16":     1,
		"?prefix=203.0.113.0/24":    0,
		"?prefix=2001:db8::/32":     1,
	})
	e.analyst.refused(t, "/routing/watchlist", "?prefix=1.2.3", "?origin=other", "?asn=x", "?cursor=x")
	if prefixes := e.analyst.pages(t, "/routing/watchlist", 1, "prefix"); strings.Join(prefixes, " ") != "9.9.9.0/24 198.51.100.0/24 2001:db8:1::/48" {
		t.Fatalf("watchlist pages: %v", prefixes)
	}

	patched := data(c.must(200, "PATCH", "/routing/watchlist/"+id, map[string]any{"expected_origins": []int64{6805}, "label": "Renamed"}))
	if patched["label"] != "Renamed" || patched["expected_origins"].([]any)[0] != 6805.0 || patched["prefix"] != "198.51.100.0/24" {
		t.Fatalf("patched: %v", patched)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'routing_watchlist.update' AND entity_id = $1
		AND details->'label'->>'to' = 'Renamed' AND details ? 'expected_origins' AND NOT details ? 'prefix'`, id); n != 1 {
		t.Fatal("update: audit row with the diff is missing")
	}
	c.must(200, "PATCH", "/routing/watchlist/"+id, map[string]any{"label": "Renamed"})
	if e.audits("routing_watchlist.update", id) != 1 {
		t.Fatal("a PATCH without a difference wrote an audit row")
	}
	moved := data(c.must(200, "PATCH", "/routing/watchlist/"+id, map[string]any{"prefix": "198.51.100.0/25", "expected_origins": []int64{}}))
	if moved["prefix"] != "198.51.100.0/25" || len(moved["expected_origins"].([]any)) != 0 {
		t.Fatalf("moved: %v", moved)
	}
	c.must(409, "PATCH", "/routing/watchlist/"+id, map[string]any{"prefix": "9.9.9.0/24"})
	for field, body := range map[string]map[string]any{
		"prefix":           {"prefix": "192.168.0.0/16"},
		"expected_origins": {"expected_origins": []int64{65000}},
		"label":            {"label": "two\nlines"},
	} {
		if status, out, raw := c.do("PATCH", "/routing/watchlist/"+id, body); status != 400 || problemFields(out) != field {
			t.Errorf("patch with invalid %s: %d %s", field, status, raw)
		}
	}

	c.must(204, "DELETE", "/routing/watchlist/"+id, nil)
	c.must(404, "DELETE", "/routing/watchlist/"+id, nil)
	c.must(404, "GET", "/routing/watchlist/"+id, nil)
	c.must(404, "PATCH", "/routing/watchlist/"+uuid.NewString(), map[string]any{"label": "x"})
	c.must(404, "GET", "/routing/watchlist/not-a-uuid", nil)
	if e.audits("routing_watchlist.delete", id) != 1 || e.count(`SELECT count(*) FROM routing_watchlist`) != 2 {
		t.Fatal("delete: entry or audit row not as expected")
	}
}
