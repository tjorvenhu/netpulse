package discovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// staticServer serves files by path with ETag handling and counts requests.
type staticServer struct {
	*httptest.Server
	mu          sync.Mutex
	files       map[string][]byte
	status      map[string]int
	retryAfter  map[string]string
	hits        map[string]int
	notModified map[string]int
	queries     []string
}

func newStaticServer(t *testing.T, files map[string][]byte) *staticServer {
	s := &staticServer{files: files, status: map[string]int{}, retryAfter: map[string]string{}, hits: map[string]int{}, notModified: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		body, ok := s.files[r.URL.Path]
		status := s.status[r.URL.Path]
		ra := s.retryAfter[r.URL.Path]
		s.hits[r.URL.Path]++
		s.queries = append(s.queries, r.URL.Path+"?"+r.URL.RawQuery)
		s.mu.Unlock()
		if status != 0 {
			if ra != "" {
				w.Header().Set("Retry-After", ra)
			}
			w.WriteHeader(status)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		etag := fmt.Sprintf(`"%x"`, valueHash(string(body)))
		if r.Header.Get("If-None-Match") == etag {
			s.mu.Lock()
			s.notModified[r.URL.Path]++
			s.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *staticServer) set(path string, body []byte) {
	s.mu.Lock()
	s.files[path] = body
	s.mu.Unlock()
}

func (s *staticServer) count(path string) (hits, notModified int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path], s.notModified[path]
}

// ---------------------------------------------------------------------------
// RIR delegation statistics
// ---------------------------------------------------------------------------

func TestParseDelegationStats(t *testing.T) {
	got := map[int64]string{}
	announced, records, malformed, err := ParseDelegationStats(bytes.NewReader(fixture(t, "rir/nro-delegated-stats.txt")),
		func(asn int64, cc, reg string) error { got[asn] = cc + "/" + reg; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if announced != 117894 || records != 17 || malformed != 0 {
		t.Errorf("announced=%d records=%d malformed=%d", announced, records, malformed)
	}
	// 1-6, 7, 306-371 (66), 680, 701-705 (5), 1299, 2906, 3320, 3333. Reserved 0, 112 and 212 are skipped.
	if len(got) != 83 {
		t.Errorf("%d AS numbers, want 83", len(got))
	}
	for asn, want := range map[int64]string{1: "US/arin", 7: "EU/ripencc", 306: "US/arin", 371: "US/arin", 705: "US/arin", 3333: "NL/ripencc", 680: "DE/ripencc"} {
		if got[asn] != want {
			t.Errorf("AS%d = %q, want %q", asn, got[asn], want)
		}
	}
	for _, absent := range []int64{0, 112, 212, 372, 706} {
		if _, ok := got[absent]; ok {
			t.Errorf("AS%d must not be emitted", absent)
		}
	}

	bad := []struct{ name, in string }{
		{"html", "<html><body>503</body></html>\n"},
		{"empty", ""},
		{"comments only", "# nothing\n\n"},
		{"version 1", "1|nro|20261203|10|19821213|20261203|+0000\n"},
	}
	for _, b := range bad {
		if _, _, _, err := ParseDelegationStats(strings.NewReader(b.in), func(int64, string, string) error { return nil }); !errors.Is(err, ErrMalformedSource) {
			t.Errorf("%s: err = %v, want ErrMalformedSource", b.name, err)
		}
	}
	_, records, malformed, err = ParseDelegationStats(strings.NewReader("2|nro|1|3|1|1|+0000\nnro|*|asn|*|3|summary\narin|US|asn|x|1|20010920|assigned|a|e\narin|US|asn|5|0|20010920|assigned|a|e\nshort|line\narin|US|asn|9|1|20010920|assigned|a|e\n"),
		func(int64, string, string) error { return nil })
	if err != nil || records != 3 || malformed != 3 {
		t.Errorf("records=%d malformed=%d err=%v", records, malformed, err)
	}
}

func TestRIRStatsSync(t *testing.T) {
	pool := testdb.Postgres(t)
	file := fixture(t, "rir/nro-delegated-stats.txt")
	srv := newStaticServer(t, map[string][]byte{"/nro-delegated-stats": file})
	c := RIRStats{}
	// The fixture is a trimmed file, so the completeness check is switched off here and tested below.
	sc, _ := syncContext(t, pool, c, map[string]any{"url": srv.URL + "/nro-delegated-stats", "min_complete_ratio": 0, "batch_size": 10}, nil)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || stats.Seen != 83 || stats.Created != 83 || stats.Updated != 0 {
		t.Fatalf("first sync: %+v, %v", stats, err)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(asn||':'||coalesce(country::text,'-')||':'||rir||':'||source, ' ' ORDER BY asn) FROM autonomous_systems WHERE asn IN (7, 371, 680, 3333)`)
	if got != "7:-:ripencc:rir_stats 371:US:arin:rir_stats 680:DE:ripencc:rir_stats 3333:NL:ripencc:rir_stats" {
		t.Errorf("rows = %s", got)
	}

	// Unchanged file: one conditional request, nothing parsed or written.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 0 || stats.Details["not_modified"] != true {
		t.Fatalf("second sync: %+v, %v", stats, err)
	}
	if hits, nm := srv.count("/nro-delegated-stats"); hits != 2 || nm != 1 {
		t.Errorf("hits=%d notModified=%d", hits, nm)
	}

	// An administrator corrects AS680. The registry file then changes AS680 and AS3320.
	mustExec(t, pool, `UPDATE autonomous_systems SET country='AT' WHERE asn=680`)
	changed := strings.Replace(string(file), "ripencc|DE|asn|680|", "ripencc|CH|asn|680|", 1)
	changed = strings.Replace(changed, "ripencc|DE|asn|3320|", "ripencc|FR|asn|3320|", 1)
	srv.set("/nro-delegated-stats", []byte(changed))
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 83 || stats.Created != 0 || stats.Updated != 1 {
		t.Fatalf("third sync: %+v, %v", stats, err)
	}
	if got := queryOne[string](t, pool, `SELECT string_agg(asn||':'||country, ' ' ORDER BY asn) FROM autonomous_systems WHERE asn IN (680, 3320)`); got != "680:AT 3320:FR" {
		t.Errorf("after change = %s", got)
	}
}

func TestRIRStatsRefusesTruncatedAndMalformedFiles(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newStaticServer(t, map[string][]byte{"/stats": fixture(t, "rir/nro-delegated-stats.txt")})
	c := RIRStats{URL: srv.URL + "/stats"}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	// With the default ratio the trimmed fixture is exactly what a truncated download looks like:
	// the header announces 117894 asn records, 17 are there.
	for i := 0; i < 2; i++ {
		if _, err := c.Sync(ctx, sc); !errors.Is(err, ErrMalformedSource) || !strings.Contains(err.Error(), "truncated") {
			t.Fatalf("run %d: err = %v", i, err)
		}
	}
	// The second run was answered with 304 and still parsed the cached copy: a failed run is not marked as processed.
	if hits, nm := srv.count("/stats"); hits != 2 || nm != 1 {
		t.Errorf("hits=%d notModified=%d", hits, nm)
	}
	srv.set("/stats", []byte("<html>maintenance</html>"))
	if _, err := c.Sync(ctx, sc); !errors.Is(err, ErrMalformedSource) {
		t.Fatalf("html: err = %v", err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM autonomous_systems`); n != 0 {
		t.Errorf("%d rows written from refused files", n)
	}
}

// ---------------------------------------------------------------------------
// RIPEstat
// ---------------------------------------------------------------------------

func TestRIPEstatEnrichmentIsBounded(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newStaticServer(t, map[string][]byte{
		"/data/as-overview/data.json":    fixture(t, "ripestat/as-overview.json"),
		"/data/routing-status/data.json": fixture(t, "ripestat/routing-status.json"),
	})
	mustExec(t, pool, `INSERT INTO nodes (id, name, public_id, asn) VALUES
		('018f0000-0000-7000-8000-000000000001','DE-FRA-DC-001','p1',3333), ('018f0000-0000-7000-8000-000000000002','DE-FRA-DC-002','p2',64500),
		('018f0000-0000-7000-8000-000000000003','DE-FRA-DC-003','p3',3333), ('018f0000-0000-7000-8000-000000000004','DE-FRA-DC-004','p4',NULL)`)
	mustExec(t, pool, `INSERT INTO targets (id, slug, name, category, host, asn) VALUES ('018f0000-0000-7000-8000-000000000009','t1','T1','cdn','one.one.one.one',13335)`)
	mustExec(t, pool, `INSERT INTO autonomous_systems (asn, name) VALUES (13335, 'Cloudflare'), (99999, 'Not in use')`)

	c := RIPEstat{BaseURL: srv.URL + "/data"}
	sc, rec := syncContext(t, pool, c, map[string]any{"max_per_run": 2, "sourceapp": "netpulse-test"}, nil)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || stats.Seen != 2 || len(stats.Warnings) != 0 {
		t.Fatalf("first run: %+v, %v", stats, err)
	}
	if h1, _ := srv.count("/data/as-overview/data.json"); h1 != 2 {
		t.Errorf("as-overview requests = %d, want 2", h1)
	}
	if h2, _ := srv.count("/data/routing-status/data.json"); h2 != 2 {
		t.Errorf("routing-status requests = %d, want 2", h2)
	}
	for _, q := range srv.queries {
		if !strings.Contains(q, "sourceapp=netpulse-test") || !(strings.Contains(q, "resource=AS3333") || strings.Contains(q, "resource=AS13335")) {
			t.Errorf("unexpected request %s", q)
		}
	}
	for _, d := range rec.Calls() {
		if d != 500*time.Millisecond {
			t.Errorf("pacing sleep %v, want 500ms", d)
		}
	}
	got := queryOne[string](t, pool, `SELECT string_agg(asn||'|'||name||'|'||org_name||'|'||coalesce(prefixes_v4::text,'-')||'|'||coalesce(prefixes_v6::text,'-'), ' ; ' ORDER BY asn) FROM autonomous_systems`)
	holder := "RIPE-NCC-AS Reseaux IP Europeens Network Coordination Centre (RIPE NCC)"
	want := "3333|RIPE-NCC-AS|" + holder + "|6|2 ; 13335|Cloudflare|" + holder + "|6|2 ; 99999|Not in use||-|-"
	if got != want {
		t.Errorf("after first run\n got  %s\n want %s", got, want)
	}

	// The second run takes the AS number that was left over, the third finds nothing due.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 1 {
		t.Fatalf("second run: %+v, %v", stats, err)
	}
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 0 || stats.Details["asns_due"] != 0 {
		t.Fatalf("third run: %+v, %v", stats, err)
	}
	if h, _ := srv.count("/data/as-overview/data.json"); h != 3 {
		t.Errorf("as-overview requests = %d, want 3 in total", h)
	}
	// After the refresh period everything is due again, oldest first, still bounded.
	rec.clock.Advance(8 * 24 * time.Hour)
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 2 || stats.Details["asns_due"] != 3 {
		t.Fatalf("run after refresh period: %+v, %v", stats, err)
	}
}

func TestRIPEstatErrors(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newStaticServer(t, map[string][]byte{
		"/data/as-overview/data.json":    []byte(`{"status":"error","data_call_status":"supported","data":{}}`),
		"/data/routing-status/data.json": fixture(t, "ripestat/routing-status.json"),
	})
	mustExec(t, pool, `INSERT INTO targets (id, slug, name, category, host, asn) VALUES
		('018f0000-0000-7000-8000-000000000001','t1','T1','cdn','a.example.org',64500), ('018f0000-0000-7000-8000-000000000002','t2','T2','cdn','b.example.org',64501)`)
	c := RIPEstat{BaseURL: srv.URL + "/data"}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	if _, err := c.Sync(ctx, sc); err == nil || !strings.Contains(err.Error(), "every request failed") {
		t.Fatalf("error envelope: %v", err)
	}
	// One hour of Retry-After: the run stops after the first AS number.
	srv.mu.Lock()
	srv.status["/data/as-overview/data.json"], srv.retryAfter["/data/as-overview/data.json"] = 429, "3600"
	srv.hits = map[string]int{}
	srv.mu.Unlock()
	stats, err := c.Sync(ctx, sc)
	if err == nil || len(stats.Warnings) != 1 {
		t.Fatalf("rate limit: %+v, %v", stats, err)
	}
	if h, _ := srv.count("/data/as-overview/data.json"); h != 1 {
		t.Errorf("%d requests after a long Retry-After, want 1", h)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM autonomous_systems`); n != 0 {
		t.Errorf("%d rows written", n)
	}
}

// RIPEstat cannot compute routing-status for the largest networks in time.
// The run keeps their names, leaves the prefix counts alone and does not
// count as partial.
func TestRIPEstatKeepsTheNameWhenRoutingStatusTimesOut(t *testing.T) {
	pool := testdb.Postgres(t)
	overview, status := fixture(t, "ripestat/as-overview.json"), fixture(t, "ripestat/routing-status.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/as-overview/data.json"):
			_, _ = w.Write(overview)
		case r.URL.Query().Get("resource") == "AS13335":
			<-r.Context().Done() // never answers in time
		default:
			_, _ = w.Write(status)
		}
	}))
	t.Cleanup(srv.Close)
	mustExec(t, pool, `INSERT INTO targets (id, slug, name, category, host, asn) VALUES
		('018f0000-0000-7000-8000-000000000001','t1','T1','cdn','one.one.one.one',13335), ('018f0000-0000-7000-8000-000000000002','t2','T2','cdn','b.example.org',3333)`)
	mustExec(t, pool, `INSERT INTO autonomous_systems (asn, name, prefixes_v4) VALUES (13335, 'Cloudflare', 1800)`)

	c := RIPEstat{BaseURL: srv.URL + "/data"}
	sc, _ := syncContext(t, pool, c, nil, nil)
	sc.HTTP, _ = testFetcher(t, FetchOptions{Client: &http.Client{Timeout: 200 * time.Millisecond}, Now: sc.Now})

	stats, err := c.Sync(context.Background(), sc)
	if err != nil || len(stats.Warnings) != 0 || stats.Seen != 2 {
		t.Fatalf("run: %+v, %v", stats, err)
	}
	if got := fmt.Sprint(stats.Details["routing_status_timeouts"]); got != "[13335]" {
		t.Errorf("routing_status_timeouts = %s", got)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(asn||'|'||(org_name <> '')||'|'||coalesce(prefixes_v4::text,'-'), ' ; ' ORDER BY asn) FROM autonomous_systems`)
	if want := "3333|true|6 ; 13335|true|1800"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// ---------------------------------------------------------------------------
// IANA
// ---------------------------------------------------------------------------

func TestParseRootFiles(t *testing.T) {
	servers, err := ParseRootHints(bytes.NewReader(fixture(t, "iana/named.root")))
	if err != nil || len(servers) != 13 {
		t.Fatalf("%d servers, %v", len(servers), err)
	}
	if s := servers[0]; s.Letter != "a" || s.Host != "a.root-servers.net" || s.IPv4 != "198.41.0.4" || s.IPv6 != "2001:503:ba3e::2:30" {
		t.Errorf("a = %+v", s)
	}
	if s := servers[12]; s.Letter != "m" || s.IPv4 == "" || s.IPv6 == "" {
		t.Errorf("m = %+v", s)
	}
	if _, err := ParseRootHints(strings.NewReader("; nothing here\n")); !errors.Is(err, ErrMalformedSource) {
		t.Errorf("empty hints: %v", err)
	}

	serial, tlds, err := ParseRootZone(bytes.NewReader(fixture(t, "iana/root.zone")))
	if err != nil || serial != "2026120301" || len(tlds) != 5 {
		t.Fatalf("serial=%s tlds=%d err=%v", serial, len(tlds), err)
	}
	de := tlds[2]
	if de.TLD != "de" || !de.DNSSEC || strings.Join(de.Nameservers, ",") != "a.nic.de,f.nic.de,l.de.net,n.de.net,s.de.net,z.nic.de" {
		t.Errorf("de = %+v", de)
	}
	if _, _, err := ParseRootZone(strings.NewReader("de. 172800 IN NS a.nic.de.\n")); !errors.Is(err, ErrMalformedSource) {
		t.Errorf("zone without SOA: %v", err)
	}
}

func TestIANASync(t *testing.T) {
	pool := testdb.Postgres(t)
	hints, zone := fixture(t, "iana/named.root"), fixture(t, "iana/root.zone")
	srv := newStaticServer(t, map[string][]byte{"/named.root": hints, "/root.zone": zone})
	// The built-in catalog already has A-Root under another slug and with an address that differs.
	mustExec(t, pool, `INSERT INTO external_sources (id, name) VALUES ('seed','Catalog')`)
	mustExec(t, pool, `INSERT INTO infrastructure_entities (id, kind, slug, name, attributes, source_id) VALUES
		('018f0000-0000-7000-8000-000000000001','dns_root','root-a','A-Root','{"ipv4":"198.41.0.99"}','seed')`)

	c := IANA{}
	sc, _ := syncContext(t, pool, c, map[string]any{"hints_url": srv.URL + "/named.root", "zone_url": srv.URL + "/root.zone", "min_tlds": 1}, nil)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("first sync: %+v, %v", stats, err)
	}
	if stats.Seen != 18 || stats.Created != 17 || stats.Updated != 1 {
		t.Errorf("stats = %+v", stats)
	}
	if got := queryOne[string](t, pool, `SELECT count(*)||'|'||count(*) FILTER (WHERE attributes->>'ipv6' <> '') FROM infrastructure_entities WHERE kind='dns_root'`); got != "13|13" {
		t.Errorf("root rows = %s", got)
	}
	// The catalog row was adopted, not duplicated. Its address stays and the difference is flagged.
	if got := queryOne[string](t, pool, `SELECT slug::text||'|'||(attributes->>'ipv4')||'|'||(attributes->>'ipv6')||'|'||source_id||'|'||(external_ids->>'iana_root') FROM infrastructure_entities WHERE id='018f0000-0000-7000-8000-000000000001'`); got != "root-a|198.41.0.99|2001:503:ba3e::2:30|seed|a" {
		t.Errorf("adopted row = %s", got)
	}
	if d, _ := stats.Details["root_address_differs_from_iana"].([]string); len(d) != 1 || d[0] != "a:ipv4" {
		t.Errorf("difference flag = %v", stats.Details["root_address_differs_from_iana"])
	}
	if _, has := stats.Details["tlds_added"]; has {
		t.Error("the first import must not report every TLD as added")
	}
	got := queryOne[string](t, pool, `SELECT string_agg(slug::text||':'||name||':'||(attributes->>'dnssec')||':'||jsonb_array_length(attributes->'nameservers'), ' ' ORDER BY slug) FROM infrastructure_entities WHERE kind='dns_tld'`)
	if got != "aaa:.aaa:true:6 com:.com:true:13 de:.de:true:6 org:.org:true:6 xn--p1ai:.рф (xn--p1ai):true:6" {
		t.Errorf("tlds = %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM targets`); n != 0 {
		t.Errorf("%d targets proposed, want none", n)
	}

	// Nothing changed: two conditional requests, no writes.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 0 || stats.Details["hints_not_modified"] != true || stats.Details["zone_not_modified"] != true {
		t.Fatalf("second sync: %+v, %v", stats, err)
	}
	if _, nm := srv.count("/root.zone"); nm != 1 {
		t.Errorf("zone conditional hits = %d", nm)
	}

	// B-Root is renumbered, .aaa leaves the zone, .newtld arrives, .de loses a name server.
	srv.set("/named.root", bytes.Replace(hints, []byte("170.247.170.2"), []byte("170.247.170.3"), 1))
	var z []string
	for _, line := range strings.Split(string(zone), "\n") {
		if strings.HasPrefix(line, "aaa.") || strings.Contains(line, "z.nic.de.") {
			continue
		}
		z = append(z, line)
	}
	z = append(z, "newtld.\t172800\tIN\tNS\tns1.nic.newtld.", "")
	srv.set("/root.zone", []byte(strings.Join(z, "\n")))
	stats, err = c.Sync(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"root_address_changes": "b:ipv4", "tlds_added": "newtld", "tld_delegation_changes": "de", "tlds_removed": "aaa"} {
		if d, _ := stats.Details[key].([]string); len(d) != 1 || d[0] != want {
			t.Errorf("%s = %v, want [%s]", key, stats.Details[key], want)
		}
	}
	if got := queryOne[string](t, pool, `SELECT string_agg(slug::text||':'||active, ' ' ORDER BY slug) FROM infrastructure_entities WHERE kind='dns_tld' AND slug IN ('aaa','newtld')`); got != "aaa:false newtld:true" {
		t.Errorf("after change = %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT attributes->>'ipv4' FROM infrastructure_entities WHERE external_ids @> '{"iana_root":"b"}'`); got != "170.247.170.3" {
		t.Errorf("b ipv4 = %s", got)
	}
	// A TLD that returns to the zone becomes active again.
	srv.set("/root.zone", zone)
	if _, err = c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if !queryOne[bool](t, pool, `SELECT active FROM infrastructure_entities WHERE kind='dns_tld' AND slug='aaa'`) {
		t.Error(".aaa not reactivated")
	}
}

func TestIANAPartialFailureAndSizeCap(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := newStaticServer(t, map[string][]byte{
		"/named.root": append(fixture(t, "iana/named.root"), bytes.Repeat([]byte("; padding\n"), 120000)...), // above the 1 MiB cap for this file
		"/root.zone":  fixture(t, "iana/root.zone"),
	})
	c := IANA{HintsURL: srv.URL + "/named.root", ZoneURL: srv.URL + "/root.zone"}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	// Hints too large, zone truncated (5 TLDs against the default minimum of 1000): both fail, the run fails.
	stats, err := c.Sync(ctx, sc)
	if err == nil || len(stats.Warnings) != 2 || !strings.Contains(stats.Warnings[0], "size cap") || !strings.Contains(stats.Warnings[1], "truncated") {
		t.Fatalf("err=%v warnings=%v", err, stats.Warnings)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities`); n != 0 {
		t.Errorf("%d rows from refused files", n)
	}
	// Only one of the two fails: partial.
	srv.set("/named.root", fixture(t, "iana/named.root"))
	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 1 || stats.Created != 13 {
		t.Fatalf("partial: err=%v stats=%+v", err, stats)
	}
}
