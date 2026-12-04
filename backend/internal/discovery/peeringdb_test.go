package discovery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type pdbRequest struct {
	obj                string
	limit, skip        int
	since              string
	auth, ua, rawQuery string
}

// pdbServer serves the captured PeeringDB fixtures with limit, skip and since.
type pdbServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []pdbRequest
	full     map[string][]map[string]any
	changed  map[string][]map[string]any // answer when since is set
	broken   map[string]string           // obj -> "malformed" or "429"
}

func pdbRows(t *testing.T, obj string) []map[string]any {
	t.Helper()
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(fixture(t, "peeringdb/"+obj+".json"), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func newPDBServer(t *testing.T) *pdbServer {
	s := &pdbServer{full: map[string][]map[string]any{}, changed: map[string][]map[string]any{}, broken: map[string]string{}}
	for _, obj := range []string{"fac", "ix", "ixfac", "net"} {
		s.full[obj] = pdbRows(t, obj)
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		obj := path.Base(r.URL.Path)
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		skip, _ := strconv.Atoi(q.Get("skip"))
		s.mu.Lock()
		s.requests = append(s.requests, pdbRequest{obj: obj, limit: limit, skip: skip, since: q.Get("since"),
			auth: r.Header.Get("Authorization"), ua: r.Header.Get("User-Agent"), rawQuery: r.URL.RawQuery})
		rows := s.full[obj]
		if q.Get("since") != "" {
			rows = s.changed[obj]
		}
		mode := s.broken[obj]
		s.mu.Unlock()
		switch mode {
		case "malformed":
			io.WriteString(w, `{"meta": {}, "data": [{"id": 1, "name": "x"`)
			return
		case "429":
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if skip > len(rows) {
			skip = len(rows)
		}
		end := skip + limit
		if end > len(rows) {
			end = len(rows)
		}
		json.NewEncoder(w).Encode(map[string]any{"meta": map[string]any{}, "data": rows[skip:end]})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *pdbServer) reset() []pdbRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.requests
	s.requests = nil
	return r
}

func countObj(reqs []pdbRequest, obj string) int {
	n := 0
	for _, r := range reqs {
		if r.obj == obj {
			n++
		}
	}
	return n
}

func TestPeeringDBNetworkTypeMapping(t *testing.T) {
	for in, want := range map[string]string{"Cable/DSL/ISP": "RES", "Educational/Research": "EDU", "Content": "DC",
		"Enterprise": "ENT", "Government": "ENT", "NSP": "UNK", "Non-Profit": "UNK", "Route Server": "DC",
		"Network Services": "DC", "Not Disclosed": "UNK", "": "UNK"} {
		if got := PeeringDBNetworkType(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestPeeringDBFullAndIncrementalSync(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newPDBServer(t)
	c := PeeringDB{}
	sc, rec := syncContext(t, pool, c, map[string]any{"base_url": srv.URL + "/api", "page_size": 2}, nil)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("first sync: %v, warnings %v", err, stats.Warnings)
	}
	reqs := srv.reset()
	// Paging: 6 fac, 4 ix, 6 ixfac, 7 net with pages of 2. A full page is followed by one more request.
	for obj, want := range map[string]int{"fac": 4, "ix": 3, "ixfac": 4, "net": 4} {
		if got := countObj(reqs, obj); got != want {
			t.Errorf("%s: %d requests, want %d", obj, got, want)
		}
	}
	for i, r := range reqs {
		if r.since != "" || r.auth != "" || r.limit != 2 || !strings.HasPrefix(r.ua, "NetPulse-discovery/1.0") {
			t.Errorf("request %d = %+v", i, r)
		}
	}
	// Anonymous limit is 20 per minute: 3.1 s between any two requests.
	sleeps := rec.Calls()
	if len(sleeps) != len(reqs)-1 {
		t.Errorf("%d pacing sleeps for %d requests", len(sleeps), len(reqs))
	}
	for _, d := range sleeps {
		if d != 3100*time.Millisecond {
			t.Errorf("sleep %v, want 3.1s", d)
		}
	}
	if stats.Seen != 6+4+7 || stats.Created != 6+4+7 {
		t.Errorf("stats = %+v", stats)
	}

	if got := queryOne[string](t, pool, `SELECT count(*)||'|'||count(latitude)||'|'||count(*) FILTER (WHERE source_id='peeringdb' AND license='PeeringDB Acceptable Use Policy' AND active)
		FROM infrastructure_entities WHERE kind='datacenter'`); got != "6|4|6" {
		t.Errorf("datacenters = %s", got)
	}
	got := queryOne[string](t, pool, `SELECT slug::text||'|'||name||'|'||country||'|'||continent||'|'||city||'|'||source_ref||'|'||(external_ids->>'peeringdb_fac')||'|'||round(latitude::numeric,4)||'|'||geo_accuracy_km
		FROM infrastructure_entities WHERE external_ids @> '{"peeringdb_fac": 18}'`)
	if got != "nikhef-amsterdam|NIKHEF Amsterdam|NL|EU|Amsterdam|fac/18|18|52.3564|1" {
		t.Errorf("fac 18 = %s", got)
	}
	// Exchanges take their position from a facility. The two LINX facilities of the fixture have no
	// coordinates in PeeringDB, and LOCIX has no facility link in the fixture: both stay without a position.
	got = queryOne[string](t, pool, `SELECT string_agg(slug::text||':'||coalesce(round(latitude::numeric,3)::text,'-')||':'||coalesce(geo_accuracy_km::text,'-')||':'||coalesce(attributes->>'location_source','-'), ' ' ORDER BY slug)
		FROM infrastructure_entities WHERE kind='ixp'`)
	want := "ams-ix:52.356:25:peeringdb_fac:18 de-cix-frankfurt:50.119:25:peeringdb_fac:58 linx-lon1:-:-:- locix-frankfurt:-:-:-"
	if got != want {
		t.Errorf("ixp positions\n got  %s\n want %s", got, want)
	}
	got = queryOne[string](t, pool, `SELECT string_agg(asn||':'||network_type||':'||network_type_source||':'||peeringdb_info_type, ' ' ORDER BY asn) FROM autonomous_systems`)
	want = "680:EDU:peeringdb:Educational/Research 1299:UNK:peeringdb:NSP 2906:DC:peeringdb:Content 3320:UNK:peeringdb:NSP 3333:UNK:peeringdb:Non-Profit 13335:DC:peeringdb:Content 15169:DC:peeringdb:Content"
	if got != want {
		t.Errorf("networks\n got  %s\n want %s", got, want)
	}
	if got := queryOne[string](t, pool, `SELECT name||'|'||website||'|'||peeringdb_id||'|'||source FROM autonomous_systems WHERE asn=680`); got != "DFN Deutsches Forschungsnetz e.V.|https://www.dfn.de|279|peeringdb" {
		t.Errorf("AS680 = %s", got)
	}
	// No contact data and no targets.
	if n := queryOne[int](t, pool, `SELECT (SELECT count(*) FROM infrastructure_entities WHERE attributes::text LIKE '%@%') + (SELECT count(*) FROM targets)`); n != 0 {
		t.Errorf("contact data or targets found: %d", n)
	}
	var cursor int64
	if ok, _ := sc.State.Get(ctx, "since_net", &cursor); !ok || cursor == 0 {
		t.Fatal("cursor not stored")
	}

	// --- Between the runs ---
	// An administrator edits a city and classifies two networks by hand.
	mustExec(t, pool, `UPDATE infrastructure_entities SET city='Amsterdam (edited)' WHERE slug='ams-ix'`)
	mustExec(t, pool, `UPDATE autonomous_systems SET network_type='RES', network_type_source='manual' WHERE asn=1299`)
	mustExec(t, pool, `UPDATE autonomous_systems SET name='Edited name' WHERE asn=2906`)
	// PeeringDB changes: AMS-IX is renamed and moves city, a facility is deleted, three networks change.
	ix := pdbRows(t, "ix")
	for _, r := range ix {
		if r["id"].(float64) == 26 {
			r["name"], r["city"] = "AMS-IX Amsterdam", "Amsterdam NL"
			srv.changed["ix"] = []map[string]any{r}
		}
	}
	for _, r := range pdbRows(t, "fac") {
		if r["id"].(float64) == 59 {
			r["status"] = "deleted"
			srv.changed["fac"] = []map[string]any{r}
		}
	}
	for _, r := range pdbRows(t, "net") {
		switch r["asn"].(float64) {
		case 1299:
			r["info_type"] = "Content"
		case 2906:
			r["name"], r["info_type"] = "Netflix Streaming", "Cable/DSL/ISP"
		case 3333:
			r["status"] = "deleted"
		default:
			continue
		}
		srv.changed["net"] = append(srv.changed["net"], r)
	}

	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("second sync: %v, warnings %v", err, stats.Warnings)
	}
	reqs = srv.reset()
	if len(reqs) != 5 { // fac 1, ix 1, ixfac 1, net 2 (a full page of 2, then the rest)
		t.Errorf("%d requests in the incremental run, want 5: %+v", len(reqs), reqs)
	}
	for _, r := range reqs {
		if r.since != strconv.FormatInt(cursor, 10) {
			t.Errorf("request without the stored cursor: %+v", r)
		}
	}
	if got := queryOne[string](t, pool, `SELECT name||'|'||city||'|'||slug::text FROM infrastructure_entities WHERE external_ids @> '{"peeringdb_ix": 26}'`); got != "AMS-IX Amsterdam|Amsterdam (edited)|ams-ix" {
		t.Errorf("AMS-IX after update = %s", got)
	}
	if queryOne[bool](t, pool, `SELECT active FROM infrastructure_entities WHERE external_ids @> '{"peeringdb_fac": 59}'`) {
		t.Error("deleted facility still active")
	}
	got = queryOne[string](t, pool, `SELECT string_agg(asn||':'||name||':'||network_type||':'||network_type_source||':'||peeringdb_info_type, ' ' ORDER BY asn) FROM autonomous_systems WHERE asn IN (1299, 2906, 3333)`)
	want = "1299:Arelion (Twelve99):RES:manual:Content 2906:Edited name:RES:peeringdb:Cable/DSL/ISP 3333:RIPE NCC:UNK:peeringdb:Non-Profit"
	if got != want {
		t.Errorf("networks after update\n got  %s\n want %s", got, want)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities`); n != 10 {
		t.Errorf("%d entities, want 10 (no duplicates)", n)
	}
}

func TestPeeringDBUsesAPIKeyFromEnvironment(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newPDBServer(t)
	c := PeeringDB{BaseURL: srv.URL + "/api"}
	sc, rec := syncContext(t, pool, c, map[string]any{"objects": []string{"ix"}}, map[string]string{"NETPULSE_PEERINGDB_API_KEY": "k-123"})
	if _, err := c.Sync(context.Background(), sc); err != nil {
		t.Fatal(err)
	}
	reqs := srv.reset()
	if len(reqs) != 1 || reqs[0].auth != "Api-Key k-123" || reqs[0].limit != 500 {
		t.Fatalf("requests = %+v", reqs)
	}
	if sc.HTTP.o.MinInterval != 1600*time.Millisecond || len(rec.Calls()) != 0 {
		t.Errorf("interval with key = %v, sleeps %v", sc.HTTP.o.MinInterval, rec.Calls())
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM system_settings WHERE value::text LIKE '%k-123%'`); n != 0 {
		t.Error("api key stored in the database")
	}
}

func TestPeeringDBRateLimitAndMalformedInput(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newPDBServer(t)
	c := PeeringDB{BaseURL: srv.URL + "/api"}
	sc, rec := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	// Malformed net response: the other objects are imported, the run is partial, the net cursor stays unset.
	srv.broken["net"] = "malformed"
	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 1 || !strings.Contains(stats.Warnings[0], "net:") {
		t.Fatalf("malformed: err=%v warnings=%v", err, stats.Warnings)
	}
	var cur int64
	if ok, _ := sc.State.Get(ctx, "since_net", &cur); ok {
		t.Error("cursor of the failed object was advanced")
	}
	if ok, _ := sc.State.Get(ctx, "since_ix", &cur); !ok {
		t.Error("cursor of a finished object was not stored")
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities`); n != 10 {
		t.Errorf("%d entities, want 10", n)
	}

	// A Retry-After of one hour: stop, do not wait, do not ask for the remaining objects.
	delete(srv.broken, "net")
	srv.broken["ix"] = "429"
	srv.reset()
	before := len(rec.Calls())
	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 1 || !strings.Contains(stats.Warnings[0], "rate limited") {
		t.Fatalf("rate limit: err=%v warnings=%v", err, stats.Warnings)
	}
	reqs := srv.reset()
	if countObj(reqs, "ix") != 1 || countObj(reqs, "ixfac") != 0 || countObj(reqs, "net") != 0 {
		t.Errorf("requests after the rate limit: %+v", reqs)
	}
	for _, d := range rec.Calls()[before:] {
		if d > 4*time.Second {
			t.Errorf("slept %v", d)
		}
	}

	// Everything broken: the run fails.
	for _, obj := range []string{"fac", "ix", "ixfac", "net"} {
		srv.broken[obj] = "malformed"
	}
	if _, err := c.Sync(ctx, sc); err == nil {
		t.Error("run with only failures reported success")
	}
}
