package discovery

// Fixtures:
//   - testdata/ioda/events-country.json and events-asn.json are real responses
//     of GET https://api.ioda.inetintel.cc.gatech.edu/v2/outages/events
//     (entityType country and asn, 48 hours, 2026-12-04), reduced to a few
//     events each, otherwise unchanged.
//   - testdata/radar/*.json are built from the response schema of the
//     Cloudflare API reference (annotations/outages, traffic_anomalies),
//     because the API needs a token. Ids, names and ASNs are fixture values
//     (64496 and 64497 are documentation ASNs).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// fixtureAPI serves one body per path, chosen by a function of the request.
type fixtureAPI struct {
	*httptest.Server
	mu      sync.Mutex
	body    func(r *http.Request) (int, []byte)
	queries []string
	headers []http.Header
}

func newFixtureAPI(t *testing.T, body func(r *http.Request) (int, []byte)) *fixtureAPI {
	a := &fixtureAPI{body: body}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.queries = append(a.queries, r.URL.Path+"?"+r.URL.RawQuery)
		a.headers = append(a.headers, r.Header.Clone())
		f := a.body
		a.mu.Unlock()
		status, b := f(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *fixtureAPI) set(body func(r *http.Request) (int, []byte)) {
	a.mu.Lock()
	a.body = body
	a.mu.Unlock()
}

func (a *fixtureAPI) take() ([]string, []http.Header) {
	a.mu.Lock()
	defer a.mu.Unlock()
	q, h := a.queries, a.headers
	a.queries, a.headers = nil, nil
	return q, h
}

// The time of the IODA fixtures: "until" of events-country.json.
var iodaNow = time.Unix(1796382577, 0).UTC()

// editIODA returns the fixture with the events changed by f.
func editIODA(t *testing.T, name string, f func(events []map[string]any) []map[string]any) []byte {
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	var events []map[string]any
	for _, e := range doc["data"].([]any) {
		events = append(events, e.(map[string]any))
	}
	doc["data"] = f(events)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func signalRow(t *testing.T, sc *SyncContext, id string) string {
	t.Helper()
	pool := sc.Store.pool
	return queryOne[string](t, pool, `SELECT concat_ws('|', signal_type, scope_type, scope_code, scope_name, coalesce(country,'-'),
		coalesce(asn::text,'-'), title, status, cause, outage_type, datasource, to_char(started_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS'),
		coalesce(to_char(ended_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS'),'ongoing'), url)
		FROM external_signals WHERE source_id = $1 AND external_id = $2`, sc.SourceID, id)
}

func TestIODASync(t *testing.T) {
	pool := testdb.Postgres(t)
	country, asn := fixture(t, "ioda/events-country.json"), fixture(t, "ioda/events-asn.json")
	api := newFixtureAPI(t, func(r *http.Request) (int, []byte) {
		if r.URL.Path != "/v2/outages/events" {
			return 404, []byte(`{}`)
		}
		if r.URL.Query().Get("entityType") == "asn" {
			return 200, asn
		}
		return 200, country
	})
	c := IODA{}
	sc, _ := syncContext(t, pool, c, map[string]any{"base_url": api.URL + "/v2"}, nil)
	sc.Now = func() time.Time { return iodaNow }
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("sync: %v %v", err, stats.Warnings)
	}
	if stats.Created != 18 || stats.Seen != 18 {
		t.Errorf("stats %+v", stats)
	}
	queries, headers := api.take()
	if len(queries) != 2 || !strings.Contains(queries[0], "entityType=country") || !strings.Contains(queries[1], "entityType=asn") {
		t.Fatalf("queries %v", queries)
	}
	for _, want := range []string{"from=1796296177", "until=1796382577", "format=codf", "limit=500", "page=0"} {
		if !strings.Contains(queries[0], want) {
			t.Errorf("query %s lacks %s", queries[0], want)
		}
	}
	if ua := headers[0].Get("User-Agent"); !strings.HasPrefix(ua, "NetPulse-discovery/") {
		t.Errorf("user agent %q", ua)
	}
	for id, want := range map[string]string{
		// Reaches the end of the window: ongoing.
		"country/BW|bgp|median|1796328000": "outage|country|BW|Botswana|BW|-|Botswana||||bgp|2026-12-03T20:00:00|ongoing|https://ioda.inetintel.cc.gatech.edu/country/BW",
		// Ended inside the window.
		"country/MN|bgp|median|1796208600": "outage|country|MN|Mongolia|MN|-|Mongolia||||bgp|2026-12-02T10:50:00|2026-12-02T12:50:00|https://ioda.inetintel.cc.gatech.edu/country/MN",
		// Started before the window (not clipped by the API).
		"country/FI|gtr|sarima|1795073400":     "outage|country|FI|Finland|FI|-|Finland||||gtr|2026-11-19T07:30:00|2026-12-03T22:30:00|https://ioda.inetintel.cc.gatech.edu/country/FI",
		"asn/10439|merit-nt|median|1796380020": "outage|asn|10439|AS10439 (CARINET)|-|10439|AS10439 (CARINET)||||merit-nt|2026-12-04T10:27:00|2026-12-04T10:38:00|https://ioda.inetintel.cc.gatech.edu/asn/10439",
	} {
		if got := signalRow(t, sc, id); got != want {
			t.Errorf("%s\n got  %s\n want %s", id, got, want)
		}
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE ended_at IS NULL`); n != 8 {
		t.Errorf("%d ongoing signals, want 4 countries and 4 networks", n)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE license NOT LIKE 'No published terms%' OR attribution NOT LIKE 'Outage signals from IODA%'
		OR source_ref NOT LIKE '%/v2/outages/events?%'`); n != 0 {
		t.Errorf("%d rows without license, attribution or origin", n)
	}

	// The same answer again changes nothing.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Created != 0 || stats.Updated != 0 {
		t.Fatalf("repeat: %+v %v", stats, err)
	}

	// An hour later: Laos has ended, Botswana is no longer listed.
	later := iodaNow.Add(time.Hour)
	sc.Now = func() time.Time { return later }
	country2 := editIODA(t, "ioda/events-country.json", func(events []map[string]any) []map[string]any {
		var out []map[string]any
		for _, e := range events {
			switch e["location"] {
			case "country/BW":
				continue
			case "country/LA":
				e["duration"], e["overlaps_window"] = 3600.0, false
			}
			out = append(out, e)
		}
		return out
	})
	api.set(func(r *http.Request) (int, []byte) {
		if r.URL.Query().Get("entityType") == "asn" {
			return 200, asn
		}
		return 200, country2
	})
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if got := signalRow(t, sc, "country/LA|bgp|median|1795214100"); !strings.Contains(got, "|2026-11-20T22:35:00|2026-11-20T23:35:00|") {
		t.Errorf("Laos: %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT to_char(ended_at AT TIME ZONE 'UTC','HH24:MI:SS')||'|'||(raw->>'ended_inferred') FROM external_signals
		WHERE external_id = 'country/BW|bgp|median|1796328000'`); got != "12:09:37|true" {
		t.Errorf("Botswana: %s", got)
	}

	// A listing cut off by the page limit ends nothing by absence; events
	// below min_score are not stored and not ended either.
	mustExec(t, pool, `DELETE FROM external_signals`)
	sc.Now = func() time.Time { return iodaNow }
	api.set(func(r *http.Request) (int, []byte) { return 200, country })
	sc.Config, _ = json.Marshal(map[string]any{"base_url": api.URL + "/v2", "entity_types": []string{"country"}})
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	sc.Config, _ = json.Marshal(map[string]any{"base_url": api.URL + "/v2", "entity_types": []string{"country"}, "page_size": 10, "max_pages": 1})
	api.set(func(r *http.Request) (int, []byte) {
		return 200, editIODA(t, "ioda/events-country.json", func(events []map[string]any) []map[string]any {
			return append(events[1:], events[1:2]...) // ten entries, Finland's first event missing
		})
	})
	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 1 || !strings.Contains(stats.Warnings[0], "more than 1 pages") {
		t.Fatalf("cut off: %v %v", err, stats.Warnings)
	}
	sc.Config, _ = json.Marshal(map[string]any{"base_url": api.URL + "/v2", "entity_types": []string{"country"}, "min_score": 10000})
	api.set(func(r *http.Request) (int, []byte) { return 200, country })
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE ended_at IS NULL`); n != 4 {
		t.Errorf("%d ongoing after a cut-off listing and a score filter, want 4", n)
	}

	// Old ended signals are deleted after the retention.
	mustExec(t, pool, `UPDATE external_signals SET started_at = $1, ended_at = $1 WHERE external_id = 'country/MN|bgp|median|1796208600'`, iodaNow.Add(-91*24*time.Hour))
	sc.Config, _ = json.Marshal(map[string]any{"base_url": api.URL + "/v2", "entity_types": []string{"country"}})
	api.set(func(r *http.Request) (int, []byte) {
		return 200, editIODA(t, "ioda/events-country.json", func(events []map[string]any) []map[string]any {
			var out []map[string]any
			for _, e := range events {
				if e["location"] != "country/MN" {
					out = append(out, e)
				}
			}
			return out
		})
	})
	if stats, err := c.Sync(ctx, sc); err != nil || stats.Details["pruned"] != int64(1) {
		t.Errorf("prune: %v %v", stats.Details, err)
	}

	// An error answer of the API fails the run.
	api.set(func(r *http.Request) (int, []byte) {
		return 200, []byte(`{"type":"outages.events","error":"Invalid entity type","data":null}`)
	})
	if _, err := c.Sync(ctx, sc); !errors.Is(err, ErrMalformedSource) {
		t.Errorf("error answer: %v", err)
	}
}

func TestIODAScope(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"country/BW", "country BW BW 0"},
		{"country/bw", "country BW BW 0"},
		{"asn/10439", "asn 10439  10439"},
		{"region/4858", "region 4858  0"},
		{"geoasn/6167-4420", "asn_region 6167-4420  6167"},
		{"asn/0", "bad"},
		{"asn/99999999999", "bad"},
		{"country/BWA", "bad"},
		{"planet/earth", "bad"},
		{"country", "bad"},
	} {
		got := "bad"
		if st, code, cc, asn, ok := iodaScope(tc.in); ok {
			got = st + " " + code + " " + cc + " " + itoa64(asn)
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.in, got, tc.want)
		}
	}
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestCloudflareRadarSync(t *testing.T) {
	pool := testdb.Postgres(t)
	annotations, anomalies := fixture(t, "radar/annotations-outages.json"), fixture(t, "radar/traffic-anomalies.json")
	serve := func(ann, anom []byte) func(r *http.Request) (int, []byte) {
		return func(r *http.Request) (int, []byte) {
			if r.Header.Get("Authorization") != "Bearer tok-radar-123" {
				return 401, []byte(`{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`)
			}
			switch r.URL.Path {
			case "/client/v4/radar/annotations/outages":
				return 200, ann
			case "/client/v4/radar/traffic_anomalies":
				return 200, anom
			}
			return 404, []byte(`{"success":false}`)
		}
	}
	api := newFixtureAPI(t, serve(annotations, anomalies))
	c := CloudflareRadar{}
	cfg := map[string]any{"base_url": api.URL + "/client/v4/radar"}
	ctx := context.Background()

	// Without a token the connector sends nothing.
	sc, _ := syncContext(t, pool, c, cfg, nil)
	if _, err := c.Sync(ctx, sc); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("without token: %v", err)
	}
	if q, _ := api.take(); len(q) != 0 {
		t.Fatalf("requests without token: %v", q)
	}

	sc, _ = syncContext(t, pool, c, cfg, map[string]string{RadarTokenEnv: "tok-radar-123"})
	stats, err := c.Sync(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Created != 6 || len(stats.Warnings) != 1 || !strings.Contains(stats.Warnings[0], "1 entries") ||
		stats.Details["anomalies_unverified_skipped"] != 1 {
		t.Errorf("stats %+v", stats)
	}
	queries, _ := api.take()
	if len(queries) != 2 || queries[0] != "/client/v4/radar/annotations/outages?dateRange=14d&format=JSON&limit=100&offset=0" ||
		queries[1] != "/client/v4/radar/traffic_anomalies?dateRange=14d&format=JSON&limit=100&offset=0" {
		t.Errorf("queries %v", queries)
	}
	for id, want := range map[string]string{
		"outage:fixture-nationwide:BW": "outage|country|BW|Botswana|BW|-|Fixture: nationwide power outage||POWER_OUTAGE|NATIONWIDE|ALL|2026-12-03T10:00:00|ongoing|https://radar.cloudflare.com/outage-center",
		"outage:fixture-regional:UA":   "outage|region|UA|Kherson|UA|-|Fixture: regional outage after a cable cut||CABLE_CUT|REGIONAL|ALL|2026-12-02T12:00:00|2026-12-02T18:30:00|",
		"outage:fixture-regional:AS64496": "outage|asn|64496|EXAMPLE-NET|UA|64496|Fixture: regional outage after a cable cut||CABLE_CUT|REGIONAL|ALL|" +
			"2026-12-02T12:00:00|2026-12-02T18:30:00|",
		// A link that is not http(s) is dropped.
		"outage:fixture-platform":                      "outage|other||Example platform|-|-|Fixture: platform outage without location||SOFTWARE|PLATFORM|ALL|2026-12-03T08:00:00|ongoing|",
		"anomaly:00000000-0000-4000-8000-000000000001": "traffic_anomaly|country|BW|Botswana|BW|-|Botswana|VERIFIED|||HTTP,BGP|2026-12-03T10:15:00|ongoing|",
		"anomaly:00000000-0000-4000-8000-000000000002": "traffic_anomaly|asn|64497|EXAMPLE-TRANSIT|DE|64497|EXAMPLE-TRANSIT|TP|||HTTP|2026-12-02T20:00:00|2026-12-02T21:00:00|",
	} {
		if got := signalRow(t, sc, id); got != want {
			t.Errorf("%s\n got  %s\n want %s", id, got, want)
		}
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE license <> 'CC BY-NC 4.0' OR attribution <> 'Source: Cloudflare Radar (CC BY-NC 4.0)'
		OR source_ref NOT LIKE '%/client/v4/radar/%'`); n != 0 {
		t.Errorf("%d rows without license, attribution or origin", n)
	}

	// The verified anomaly is no longer listed: ended by absence. The
	// unverified one is still not stored.
	var doc map[string]any
	_ = json.Unmarshal(anomalies, &doc)
	list := doc["result"].(map[string]any)["trafficAnomalies"].([]any)
	doc["result"].(map[string]any)["trafficAnomalies"] = list[1:]
	anomalies2, _ := json.Marshal(doc)
	api.set(serve(annotations, anomalies2))
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT (ended_at IS NOT NULL)::text||'|'||(raw->>'ended_inferred') FROM external_signals
		WHERE external_id = 'anomaly:00000000-0000-4000-8000-000000000001'`); got != "true|true" {
		t.Errorf("vanished anomaly: %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE external_id LIKE '%000000000003'`); n != 0 {
		t.Error("unverified anomaly stored")
	}

	// A wrong token: the run fails, the token appears nowhere.
	sc.Secret = func(string) string { return "tok-wrong-456" }
	_, err = c.Sync(ctx, sc)
	if err == nil || strings.Contains(err.Error(), "tok-") {
		t.Errorf("wrong token: %v", err)
	}
	// success false fails the run.
	sc.Secret = func(string) string { return "tok-radar-123" }
	api.set(func(r *http.Request) (int, []byte) {
		return 200, []byte(`{"success":false,"errors":[{"code":1,"message":"bad dateRange"}]}`)
	})
	if _, err := c.Sync(ctx, sc); !errors.Is(err, ErrMalformedSource) || !strings.Contains(err.Error(), "bad dateRange") {
		t.Errorf("success false: %v", err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_signals WHERE source_ref LIKE '%tok-%' OR raw::text LIKE '%tok-%'`); n != 0 {
		t.Error("token stored")
	}
}

// Both connectors go through the address guard: with the production policy
// a local API is refused before any request.
func TestSignalConnectorsGuard(t *testing.T) {
	pool := testdb.Postgres(t)
	api := newFixtureAPI(t, func(*http.Request) (int, []byte) { return 200, []byte(`{}`) })
	for _, c := range []Connector{IODA{}, CloudflareRadar{}} {
		sc, _ := syncContext(t, pool, c, map[string]any{"base_url": api.URL}, map[string]string{RadarTokenEnv: "tok"})
		sc.HTTP = NewFetcher(FetchOptions{UserAgent: "test", CacheDir: t.TempDir()})
		if _, err := c.Sync(context.Background(), sc); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%s: %v", c.ID(), err)
		}
	}
	if q, _ := api.take(); len(q) != 0 {
		t.Errorf("reached through the guard: %v", q)
	}
}
