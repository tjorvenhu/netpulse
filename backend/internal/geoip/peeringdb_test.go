package geoip

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

// pdbServer is a stand-in for www.peeringdb.com/api/net.
type pdbServer struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	requests  []*http.Request
	networks  []PeeringDBNetwork // answer to requests without since
	changed   []PeeringDBNetwork // answer to requests with since
	intercept func(w http.ResponseWriter, r *http.Request, n int) bool
}

func newPDBServer(t *testing.T) *pdbServer {
	s := &pdbServer{t: t}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *pdbServer) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Clone(context.Background()))
	n := len(s.requests)
	intercept, list := s.intercept, s.networks
	if r.URL.Query().Has("since") {
		list = s.changed
	}
	s.mu.Unlock()
	if intercept != nil && intercept(w, r, n) {
		return
	}
	if r.URL.Path != "/api/net" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if in := q.Get("asn__in"); in != "" {
		want := map[string]bool{}
		for _, a := range strings.Split(in, ",") {
			want[a] = true
		}
		var filtered []PeeringDBNetwork
		for _, n := range list {
			if want[strconv.FormatUint(uint64(n.ASN), 10)] {
				filtered = append(filtered, n)
			}
		}
		list = filtered
	}
	skip, _ := strconv.Atoi(q.Get("skip"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if skip > len(list) {
		skip = len(list)
	}
	list = list[skip:]
	if limit > 0 && limit < len(list) {
		list = list[:limit]
	}
	if list == nil {
		list = []PeeringDBNetwork{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": list, "meta": map[string]any{}})
}

func (s *pdbServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *pdbServer) request(i int) *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[i]
}

func loadPDBFixture(t testing.TB, name string) []PeeringDBNetwork {
	t.Helper()
	var doc struct {
		Data []PeeringDBNetwork `json:"data"`
	}
	if err := json.Unmarshal(fixture(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Data
}

type pdbTest struct {
	server *pdbServer
	clock  *fakeClock
	sleeps []time.Duration
	client *PeeringDB
}

func newPDBTest(t *testing.T, pool *pgxpool.Pool, mutate func(*PeeringDBConfig)) *pdbTest {
	t.Helper()
	pt := &pdbTest{server: newPDBServer(t), clock: newFakeClock()}
	cfg := PeeringDBConfig{BaseURL: pt.server.srv.URL, Now: pt.clock.Now, sleep: pt.clock.sleeper(&pt.sleeps)}
	if mutate != nil {
		mutate(&cfg)
	}
	pt.client = NewPeeringDB(cfg, pool)
	return pt
}

func TestPeeringDBFixtureShape(t *testing.T) {
	page := loadPDBFixture(t, "peeringdb/net_page_limit4_skip0.json")
	if len(page) != 4 {
		t.Fatalf("%d networks in the fixture", len(page))
	}
	got := page[1]
	if got.ID != 2 || got.ASN != 20940 || got.Name != "Akamai Technologies" || got.Website != "https://www.akamai.com/" ||
		got.InfoType != "Content" || len(got.InfoTypes) != 1 || got.Status != "ok" ||
		!got.Updated.Equal(time.Date(2026, 11, 26, 3, 56, 30, 0, time.UTC)) {
		t.Errorf("decoded network = %+v", got)
	}

	changed := loadPDBFixture(t, "peeringdb/net_since.json")
	byASN := map[uint32]PeeringDBNetwork{}
	for _, n := range changed {
		byASN[n.ASN] = n
	}
	if byASN[328819].Status != "deleted" {
		t.Errorf("AS328819 should be deleted in the fixture: %+v", byASN[328819])
	}
	if got := strings.Join(byASN[267355].Types(), ","); got != "Content,Enterprise,NSP" {
		t.Errorf("AS267355 types = %q", got)
	}
	if got := byASN[4765].Types(); len(got) != 0 {
		t.Errorf("AS4765 has no type, got %q", got)
	}
}

func TestPeeringDBNetworkTypes(t *testing.T) {
	tests := []struct {
		n    PeeringDBNetwork
		want string
	}{
		{PeeringDBNetwork{InfoType: "NSP", InfoTypes: []string{"Content", "NSP"}}, "Content,NSP"},
		{PeeringDBNetwork{InfoType: "Content"}, "Content"}, // legacy field only
		{PeeringDBNetwork{InfoType: "Not Disclosed"}, ""},
		{PeeringDBNetwork{InfoType: "", InfoTypes: []string{}}, ""},
		{PeeringDBNetwork{InfoTypes: []string{" Enterprise ", ""}}, "Enterprise"},
	}
	for _, tt := range tests {
		if got := strings.Join(tt.n.Types(), ","); got != tt.want {
			t.Errorf("Types(%+v) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func manyNetworks(n int) []PeeringDBNetwork {
	out := make([]PeeringDBNetwork, n)
	for i := range out {
		out[i] = PeeringDBNetwork{ID: i + 1, ASN: uint32(64512 + i), Name: "Net " + strconv.Itoa(i), InfoTypes: []string{"Content"}, Status: "ok"}
	}
	return out
}

func TestPeeringDBFetchNetworksPaging(t *testing.T) {
	tests := []struct {
		name      string
		networks  int
		wantPages int
	}{
		{"last page short", 9, 3},
		{"last page full", 8, 3}, // one more request is needed to see the end
		{"single page", 3, 1},
		{"empty", 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pt := newPDBTest(t, nil, func(c *PeeringDBConfig) { c.PageSize = 4 })
			pt.server.networks = manyNetworks(tt.networks)
			seen := 0
			pages, err := pt.client.FetchNetworks(context.Background(), time.Time{}, func(page []PeeringDBNetwork) error {
				seen += len(page)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if pages != tt.wantPages || seen != tt.networks || pt.server.count() != tt.wantPages {
				t.Errorf("pages = %d, seen = %d, requests = %d; want %d pages, %d networks",
					pages, seen, pt.server.count(), tt.wantPages, tt.networks)
			}
			for i := 0; i < pt.server.count(); i++ {
				q := pt.server.request(i).URL.Query()
				if q.Get("limit") != "4" || q.Get("skip") != strconv.Itoa(4*i) || q.Get("depth") != "0" ||
					q.Get("fields") != peeringDBFields || q.Has("since") {
					t.Errorf("request %d query = %v", i, q)
				}
			}
			// Without a key: four seconds between requests, none before the
			// first.
			if len(pt.sleeps) != tt.wantPages-1 {
				t.Fatalf("sleeps = %v, want %d", pt.sleeps, tt.wantPages-1)
			}
			for _, d := range pt.sleeps {
				if d != 4*time.Second {
					t.Errorf("pause of %v between requests, want 4 s", d)
				}
			}
		})
	}
}

func TestPeeringDBAPIKeyAndUserAgent(t *testing.T) {
	pt := newPDBTest(t, nil, func(c *PeeringDBConfig) {
		c.APIKey = "secret-key"
		c.UserAgent = "netpulse-geoip/1 (+https://example.org/netpulse)"
		c.PageSize = 2
	})
	pt.server.networks = manyNetworks(3)
	if _, err := pt.client.FetchNetworks(context.Background(), time.Unix(1796000000, 0), func([]PeeringDBNetwork) error { return nil }); err != nil {
		t.Fatal(err)
	}
	req := pt.server.request(0)
	if got := req.Header.Get("Authorization"); got != "Api-Key secret-key" {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Header.Get("User-Agent"); got != "netpulse-geoip/1 (+https://example.org/netpulse)" {
		t.Errorf("User-Agent = %q", got)
	}
	if got := req.URL.Query().Get("since"); got != "1796000000" {
		t.Errorf("since = %q", got)
	}

	// With a key the limit is 40 per minute, so two seconds are enough.
	pt.server.changed = manyNetworks(3)
	pt.sleeps = nil
	if _, err := pt.client.FetchNetworks(context.Background(), time.Unix(1796000000, 0), func([]PeeringDBNetwork) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, d := range pt.sleeps {
		if d != 2*time.Second {
			t.Errorf("pause of %v between requests with a key, want 2 s", d)
		}
	}
	if len(pt.sleeps) == 0 {
		t.Error("no pause between requests")
	}

	// Without a key no Authorization header is sent.
	anon := newPDBTest(t, nil, nil)
	_, _ = anon.client.FetchByASN(context.Background(), []uint32{3333})
	if _, ok := anon.server.request(0).Header["Authorization"]; ok {
		t.Error("Authorization header sent without a key")
	}
	if got := anon.server.request(0).Header.Get("User-Agent"); got != DefaultUserAgent {
		t.Errorf("default User-Agent = %q", got)
	}
}

func TestPeeringDBFetchByASN(t *testing.T) {
	pt := newPDBTest(t, nil, nil)
	pt.server.networks = loadPDBFixture(t, "peeringdb/net_asn_in_3333_13335_3320.json")
	got, err := pt.client.FetchByASN(context.Background(), []uint32{3333, 13335, 3320})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || pt.server.request(0).URL.Query().Get("asn__in") != "3333,13335,3320" {
		t.Errorf("got %d networks, query %v", len(got), pt.server.request(0).URL.Query())
	}

	// 301 ASNs are split into requests of 150.
	asns := make([]uint32, 301)
	for i := range asns {
		asns[i] = uint32(64512 + i)
	}
	before := pt.server.count()
	if _, err := pt.client.FetchByASN(context.Background(), asns); err != nil {
		t.Fatal(err)
	}
	if n := pt.server.count() - before; n != 3 {
		t.Errorf("%d requests for 301 ASNs, want 3", n)
	}
	if n := len(strings.Split(pt.server.request(before).URL.Query().Get("asn__in"), ",")); n != 150 {
		t.Errorf("first request asks for %d ASNs, want 150", n)
	}
}

func TestPeeringDBThrottledAndRefused(t *testing.T) {
	pt := newPDBTest(t, nil, func(c *PeeringDBConfig) { c.BackoffBase = 5 * time.Second })
	pt.server.networks = manyNetworks(2)
	pt.server.intercept = func(w http.ResponseWriter, _ *http.Request, n int) bool {
		if n == 1 {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message": "Request was throttled. Expected available in 45 seconds."}`))
			return true
		}
		return false
	}
	got, err := pt.client.FetchByASN(context.Background(), []uint32{64512})
	if err != nil || len(got) != 1 {
		t.Fatalf("after a 429: %v, %d networks", err, len(got))
	}
	if len(pt.sleeps) != 1 || pt.sleeps[0] != 45*time.Second {
		t.Errorf("sleeps = %v, want one wait of 45 s as asked by Retry-After", pt.sleeps)
	}

	// A 400 is an answer, not an outage: no retry.
	pt.server.intercept = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(fixture(t, "peeringdb/error_400.json"))
		return true
	}
	before := pt.server.count()
	_, err = pt.client.FetchByASN(context.Background(), []uint32{64512})
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "ValueError") {
		t.Errorf("error = %v", err)
	}
	if n := pt.server.count() - before; n != 1 {
		t.Errorf("%d requests for a refused query, want 1", n)
	}

	// A persistent outage gives up after the retries.
	pt.server.intercept = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	before = pt.server.count()
	if _, err := pt.client.FetchByASN(context.Background(), []uint32{64512}); err == nil {
		t.Error("no error during an outage")
	}
	if n := pt.server.count() - before; n != 3 {
		t.Errorf("%d requests during an outage, want 3", n)
	}
}

// ---------------------------------------------------------------------------
// Sync into PostgreSQL
// ---------------------------------------------------------------------------

type asRow struct {
	Name, Website, NetworkType, Source, InfoType string
	PeeringDBID                                  *int32
}

func readAS(t *testing.T, pool *pgxpool.Pool, asn uint32) (asRow, bool) {
	t.Helper()
	var r asRow
	err := pool.QueryRow(context.Background(), `
		SELECT name, website, network_type, network_type_source, peeringdb_info_type, peeringdb_id
		FROM autonomous_systems WHERE asn = $1`, int64(asn)).
		Scan(&r.Name, &r.Website, &r.NetworkType, &r.Source, &r.InfoType, &r.PeeringDBID)
	if err != nil {
		return asRow{}, false
	}
	return r, true
}

func TestPeeringDBSyncNetworks(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	pt := newPDBTest(t, pool, func(c *PeeringDBConfig) { c.PageSize = 3 })

	first := append(loadPDBFixture(t, "peeringdb/net_asn_in_3333_13335_3320.json"),
		loadPDBFixture(t, "peeringdb/net_page_limit4_skip0.json")...)
	first = append(first,
		PeeringDBNetwork{ID: 26502, ASN: 328819, Name: "Bluecentrix", InfoTypes: []string{"Cable/DSL/ISP"}, Status: "ok"},
		PeeringDBNetwork{ID: 900001, ASN: 64700, Name: "Vanishes later", InfoTypes: []string{"Content"}, Status: "ok"},
	)
	pt.server.networks = first

	// Rows that exist before the first sync.
	seed := func(asn int, name, nt, source string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO autonomous_systems (asn, name, network_type, network_type_source) VALUES ($1, $2, $3, $4)`,
			asn, name, nt, source); err != nil {
			t.Fatal(err)
		}
	}
	seed(13335, "CLOUDFLARENET", "ENT", "manual")       // operator override
	seed(3320, "DTAG", "RES", "heuristic")              // PeeringDB says NSP: no evidence, the heuristic stays
	seed(3303, "SWISSCOM", "UNK", "")                   // PeeringDB says Cable/DSL/ISP
	seed(20940, "AKAMAI-ASN1", "RES", "heuristic")      // PeeringDB says Content: it wins over a heuristic
	seed(64999, "Not in PeeringDB", "EDU", "heuristic") // untouched
	started := pt.clock.Now()

	res, err := pt.client.SyncNetworks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || !res.Full || res.Seen != 9 || res.Created != 5 || res.Updated != 4 || res.Pages != 4 || res.Removed != 0 {
		t.Errorf("first sync = %+v", res)
	}
	for i := 0; i < pt.server.count(); i++ {
		if pt.server.request(i).URL.Query().Has("since") {
			t.Errorf("request %d of the first sync has a since parameter", i)
		}
	}

	checks := []struct {
		asn  uint32
		want asRow
		id   int32
	}{
		{13335, asRow{Name: "Cloudflare", Website: "https://www.cloudflare.com", NetworkType: "ENT", Source: "manual", InfoType: "Content"}, 4224},
		{3320, asRow{Name: "Deutsche Telekom", Website: "https://wholesale.telekom.com", NetworkType: "RES", Source: "heuristic", InfoType: "NSP"}, 196},
		{3303, asRow{Name: "Swisscom", Website: "http://www.swisscom.com", NetworkType: "RES", Source: "peeringdb", InfoType: "Cable/DSL/ISP"}, 5},
		{20940, asRow{Name: "Akamai Technologies", Website: "https://www.akamai.com/", NetworkType: "DC", Source: "peeringdb", InfoType: "Content"}, 2},
		{3333, asRow{Name: "RIPE NCC", Website: "http://www.ripe.net", NetworkType: "UNK", Source: "", InfoType: "Non-Profit"}, 5104},
		{4436, asRow{Name: "GTT Communications (AS4436)", Website: "http://www.gtt.net", NetworkType: "UNK", Source: "", InfoType: "NSP"}, 1},
		{328819, asRow{Name: "Bluecentrix", NetworkType: "RES", Source: "peeringdb", InfoType: "Cable/DSL/ISP"}, 26502},
	}
	for _, c := range checks {
		got, ok := readAS(t, pool, c.asn)
		if !ok {
			t.Errorf("AS%d missing", c.asn)
			continue
		}
		if got.PeeringDBID == nil || *got.PeeringDBID != c.id {
			t.Errorf("AS%d peeringdb_id = %v, want %d", c.asn, got.PeeringDBID, c.id)
		}
		got.PeeringDBID = nil
		if got != c.want {
			t.Errorf("AS%d = %+v, want %+v", c.asn, got, c.want)
		}
	}
	if got, _ := readAS(t, pool, 64999); got.NetworkType != "EDU" || got.Source != "heuristic" || got.PeeringDBID != nil {
		t.Errorf("row that is not in PeeringDB was changed: %+v", got)
	}

	var health, lastError string
	var lastSync, lastSuccess time.Time
	if err := pool.QueryRow(ctx, `SELECT health, last_error, last_sync_at, last_success_at FROM external_sources WHERE id = 'peeringdb'`).
		Scan(&health, &lastError, &lastSync, &lastSuccess); err != nil {
		t.Fatal(err)
	}
	if health != "ok" || lastError != "" || !lastSync.Equal(started) || !lastSuccess.After(lastSync) {
		t.Errorf("external_sources: health %q, error %q, sync %v, success %v", health, lastError, lastSync, lastSuccess)
	}

	// A second call within a day does nothing.
	requests := pt.server.count()
	pt.clock.Advance(23 * time.Hour)
	res, err = pt.client.SyncNetworks(ctx)
	if err != nil || !res.Skipped || !res.NextAllowed.Equal(started.Add(24*time.Hour)) {
		t.Errorf("second sync within a day = %+v, %v", res, err)
	}
	if pt.server.count() != requests {
		t.Errorf("a skipped sync made %d requests", pt.server.count()-requests)
	}

	// After a day: only the changes, deleted networks included.
	pt.clock.Advance(2 * time.Hour)
	pt.server.changed = loadPDBFixture(t, "peeringdb/net_since.json")
	res, err = pt.client.SyncNetworks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.Full || res.Seen != 6 || res.Created != 4 || res.Removed != 1 || !res.Since.Equal(started.Add(-time.Hour)) {
		t.Errorf("incremental sync = %+v", res)
	}
	if got := pt.server.request(requests).URL.Query().Get("since"); got != strconv.FormatInt(started.Add(-time.Hour).Unix(), 10) {
		t.Errorf("since = %q", got)
	}
	if got, _ := readAS(t, pool, 328819); got.NetworkType != "UNK" || got.Source != "" || got.InfoType != "" || got.PeeringDBID != nil {
		t.Errorf("deleted network still has PeeringDB data: %+v", got)
	}
	if _, ok := readAS(t, pool, 394381); ok {
		t.Error("a deleted network that was never stored must not create a row")
	}
	if got, _ := readAS(t, pool, 267355); got.InfoType != "Content,Enterprise,NSP" || got.NetworkType != "UNK" || got.Source != "" {
		t.Errorf("network with contradicting types = %+v", got)
	}
	if got, _ := readAS(t, pool, 20633); got.NetworkType != "EDU" || got.Source != "peeringdb" || got.Name != "Goethe Universitaet Frankfurt" {
		t.Errorf("educational network = %+v", got)
	}
	if got, _ := readAS(t, pool, 4765); got.NetworkType != "UNK" || got.InfoType != "" {
		t.Errorf("network without type = %+v", got)
	}

	// After FullSyncEvery the run is full again and clears what PeeringDB no
	// longer lists.
	pt.clock.Advance(31 * 24 * time.Hour)
	pt.server.networks = first[:len(first)-1] // AS64700 is gone
	res, err = pt.client.SyncNetworks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Full || res.Seen != 8 {
		t.Errorf("full sync = %+v", res)
	}
	if got, _ := readAS(t, pool, 64700); got.PeeringDBID != nil || got.NetworkType != "UNK" || got.Source != "" {
		t.Errorf("network missing from the full sync was not cleared: %+v", got)
	}
	if got, _ := readAS(t, pool, 13335); got.NetworkType != "ENT" || got.Source != "manual" {
		t.Errorf("operator override lost: %+v", got)
	}
	if got, _ := readAS(t, pool, 328819); got.NetworkType != "RES" || got.Source != "peeringdb" {
		t.Errorf("network that is listed again: %+v", got)
	}
}

func TestPeeringDBSyncFailure(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	pt := newPDBTest(t, pool, func(c *PeeringDBConfig) { c.PageSize = 2 })
	pt.server.networks = manyNetworks(5)
	pt.server.intercept = func(w http.ResponseWriter, _ *http.Request, n int) bool {
		if n >= 2 { // the first page works, then the API goes away
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}

	res, err := pt.client.SyncNetworks(ctx)
	if err == nil {
		t.Fatal("no error from a failed sync")
	}
	if res.Seen != 2 || res.Created != 2 {
		t.Errorf("failed sync = %+v", res)
	}
	var health, lastError string
	var lastSuccess *time.Time
	if err := pool.QueryRow(ctx, `SELECT health, last_error, last_success_at FROM external_sources WHERE id = 'peeringdb'`).
		Scan(&health, &lastError, &lastSuccess); err != nil {
		t.Fatal(err)
	}
	if health != "failing" || !strings.Contains(lastError, "HTTP 503") || lastSuccess != nil {
		t.Errorf("external_sources: health %q, error %q, success %v", health, lastError, lastSuccess)
	}

	// A failed run blocks for an hour, not for a day.
	pt.server.intercept = nil
	pt.clock.Advance(30 * time.Minute)
	if res, err := pt.client.SyncNetworks(ctx); err != nil || !res.Skipped {
		t.Errorf("retry after 30 min = %+v, %v; want skipped", res, err)
	}
	pt.clock.Advance(31 * time.Minute)
	res, err = pt.client.SyncNetworks(ctx)
	if err != nil || res.Skipped || !res.Full || res.Seen != 5 || res.Created != 3 || res.Updated != 2 {
		t.Errorf("retry after an hour = %+v, %v", res, err)
	}

	// Without a pool there is nothing to sync into.
	if _, err := NewPeeringDB(PeeringDBConfig{}, nil).SyncNetworks(ctx); err == nil {
		t.Error("sync without a pool did not fail")
	}
}

func TestPGASStore(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO autonomous_systems (asn, name, network_type, network_type_source, peeringdb_info_type) VALUES
		(13335, 'Cloudflare', 'DC', 'peeringdb', 'Content'),
		(64510, 'Example', 'MOB', 'manual', 'Cable/DSL/ISP,NSP')`); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	store := NewPGASStore(pool, time.Minute, clock.Now)

	rec, ok, err := store.AS(ctx, 64510)
	if err != nil || !ok {
		t.Fatalf("AS(64510) = %v, %v", ok, err)
	}
	if rec.NetworkType != protocol.NetMobile || rec.NetworkTypeSource != "manual" || strings.Join(rec.InfoTypes(), "|") != "Cable/DSL/ISP|NSP" {
		t.Errorf("record = %+v", rec)
	}
	if _, ok, err := store.AS(ctx, 64999); ok || err != nil {
		t.Errorf("AS(64999) = %v, %v; want not found", ok, err)
	}

	// The classifier reads override and PeeringDB types through the store.
	c := &Classifier{Store: store}
	if got := c.Classify(ctx, Evidence{ASN: 64510}); got.Type != protocol.NetMobile || got.Source != TypeSourceManual {
		t.Errorf("classification of the override = %+v", got)
	}
	if got := c.Classify(ctx, Evidence{ASN: 13335}); got.Type != protocol.NetDatacenter || got.Source != TypeSourcePeeringDB {
		t.Errorf("classification from PeeringDB = %+v", got)
	}

	// Answers are cached, misses included, until the TTL passes.
	if _, err := pool.Exec(ctx, `UPDATE autonomous_systems SET network_type = 'RES' WHERE asn = 64510`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO autonomous_systems (asn, name) VALUES (64999, 'New')`); err != nil {
		t.Fatal(err)
	}
	if rec, _, _ := store.AS(ctx, 64510); rec.NetworkType != protocol.NetMobile {
		t.Errorf("cached record changed: %+v", rec)
	}
	if _, ok, _ := store.AS(ctx, 64999); ok {
		t.Error("cached miss was not used")
	}
	clock.Advance(time.Minute)
	if rec, _, _ := store.AS(ctx, 64510); rec.NetworkType != protocol.NetResidential {
		t.Errorf("record after TTL = %+v", rec)
	}
	if _, ok, _ := store.AS(ctx, 64999); !ok {
		t.Error("new row not visible after TTL")
	}

	pool.Close()
	clock.Advance(time.Hour)
	if _, _, err := store.AS(ctx, 13335); err == nil {
		t.Error("no error from a closed pool")
	}
	// AS13335 is on the built-in hosting list, so the answer survives a
	// database outage, as a heuristic.
	if got := c.Classify(ctx, Evidence{ASN: 13335}); got.Type != protocol.NetDatacenter || got.Source != TypeSourceHeuristic {
		t.Errorf("classification without database = %+v", got)
	}
}
