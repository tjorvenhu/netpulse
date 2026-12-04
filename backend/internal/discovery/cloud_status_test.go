package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func cloudServer(t *testing.T) *staticServer {
	return newStaticServer(t, map[string][]byte{
		"/aws/ip-ranges.json": fixture(t, "cloud/aws-ip-ranges.json"),
		"/aws/endpoints.json": fixture(t, "cloud/botocore-endpoints.json"),
		"/gcp/cloud.json":     fixture(t, "cloud/gcp-cloud.json"),
		"/gcp/regions.json":   fixture(t, "cloud/gcp-region-picker.json"),
	})
}

func cloudConfig(base string) map[string]any {
	return map[string]any{
		"aws_ip_ranges_url": base + "/aws/ip-ranges.json", "aws_endpoints_url": base + "/aws/endpoints.json",
		"gcp_cloud_url": base + "/gcp/cloud.json", "gcp_regions_url": base + "/gcp/regions.json",
	}
}

func TestCloudRegionsSync(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := cloudServer(t)
	// cloud/hetzner-locations.json is not a capture: the API needs a token. It holds the example
	// values of the official OpenAPI description.
	var hetznerAuth atomic.Value
	hetzner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hetznerAuth.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer hz-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write(fixture(t, "cloud/hetzner-locations.json"))
	}))
	defer hetzner.Close()
	cfg := cloudConfig(srv.URL)
	cfg["hetzner_locations_url"] = hetzner.URL + "/v1/locations"
	env := map[string]string{}
	c := CloudRegions{}
	sc, _ := syncContext(t, pool, c, cfg, env)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("first sync: %+v, %v", stats, err)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(slug::text, ' ' ORDER BY slug) FROM infrastructure_entities WHERE kind='cloud_region'`)
	if got != "aws-ap-southeast-4 aws-eu-central-1 aws-us-east-1 gcp-africa-south1 gcp-europe-west3 gcp-us-central1" {
		t.Errorf("regions = %s", got)
	}
	// Codes that only the IP files know are reported, not imported.
	if d, _ := stats.Details["aws_regions_without_name"].([]string); len(d) != 1 || d[0] != "me-west-1" {
		t.Errorf("aws unnamed = %v", stats.Details["aws_regions_without_name"])
	}
	if d, _ := stats.Details["gcp_regions_without_name"].([]string); len(d) != 1 || d[0] != "us-central2" {
		t.Errorf("gcp unnamed = %v", stats.Details["gcp_regions_without_name"])
	}
	if stats.Details["hetzner"] != "skipped: NETPULSE_HETZNER_API_TOKEN is not set" || hetznerAuth.Load() != nil {
		t.Errorf("hetzner without token: %v, requested=%v", stats.Details["hetzner"], hetznerAuth.Load())
	}
	got = queryOne[string](t, pool, `SELECT e.name||'|'||e.city||'|'||e.country||'|'||round(e.latitude::numeric,2)||'|'||e.geo_accuracy_km||'|'||p.slug::text||'|'||e.source_id||'|'||(e.external_ids->>'aws_region')
		FROM infrastructure_entities e JOIN providers p ON p.id = e.provider_id WHERE e.slug='aws-eu-central-1'`)
	if got != "AWS eu-central-1, Europe (Frankfurt)|Frankfurt|DE|50.11|100|aws|cloud_regions|eu-central-1" {
		t.Errorf("aws region = %s", got)
	}
	// The upstream file has africa-south1 at +26.2 degrees. The built-in table is used instead.
	if lat := queryOne[float64](t, pool, `SELECT latitude FROM infrastructure_entities WHERE slug='gcp-africa-south1'`); lat > -26 || lat < -27 {
		t.Errorf("africa-south1 latitude = %v", lat)
	}

	// Endpoints are proposals: pending review, with basis, note, source and the literal host name.
	got = queryOne[string](t, pool, `SELECT string_agg(host||':'||status||':'||approval_basis||':'||array_to_string(protocols,'+')||':'||array_to_string(ports,'+'), ' ' ORDER BY host) FROM targets`)
	want := "ec2.ap-southeast-4.amazonaws.com:pending_review:operator_documented:tcp+tls:443 ec2.eu-central-1.amazonaws.com:pending_review:operator_documented:tcp+tls:443 ec2.us-east-1.amazonaws.com:pending_review:operator_documented:tcp+tls:443"
	if got != want {
		t.Errorf("targets\n got  %s\n want %s", got, want)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM targets WHERE approval_note <> '' AND source_url LIKE 'https://docs.aws.amazon.com/%' AND source_id='cloud_regions' AND entity_id IS NOT NULL AND provider_id IS NOT NULL AND category='cloud'`); n != 3 {
		t.Errorf("%d targets with full provenance, want 3", n)
	}
	if stats.Details["targets_proposed"] != 3 {
		t.Errorf("targets_proposed = %v", stats.Details["targets_proposed"])
	}

	// Unchanged files: four conditional requests, no writes.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 0 || stats.Details["aws_not_modified"] != true || stats.Details["gcp_not_modified"] != true {
		t.Fatalf("second sync: %+v, %v", stats, err)
	}
	if _, nm := srv.count("/aws/ip-ranges.json"); nm != 1 {
		t.Errorf("conditional requests for ip-ranges.json = %d", nm)
	}

	// A reviewer rejects a proposal and an administrator moves a region. A new file version changes neither.
	mustExec(t, pool, `UPDATE targets SET status='rejected' WHERE host='ec2.us-east-1.amazonaws.com'`)
	mustExec(t, pool, `UPDATE infrastructure_entities SET city='Frankfurt am Main', latitude=50.1, longitude=8.7, geo_accuracy_km=20 WHERE slug='aws-eu-central-1'`)
	srv.set("/aws/ip-ranges.json", append(fixture(t, "cloud/aws-ip-ranges.json"), '\n'))
	env["NETPULSE_HETZNER_API_TOKEN"] = "hz-token"
	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("third sync: %+v, %v", stats, err)
	}
	if got := queryOne[string](t, pool, `SELECT city||'|'||geo_accuracy_km FROM infrastructure_entities WHERE slug='aws-eu-central-1'`); got != "Frankfurt am Main|20" {
		t.Errorf("edited region = %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT status FROM targets WHERE host='ec2.us-east-1.amazonaws.com'`); got != "rejected" {
		t.Errorf("rejected target is now %s", got)
	}
	// Hetzner ran with the token: one location with coordinates from the API, one documented test host.
	if hetznerAuth.Load() != "Bearer hz-token" {
		t.Errorf("hetzner authorization = %v", hetznerAuth.Load())
	}
	if got := queryOne[string](t, pool, `SELECT name||'|'||country||'|'||round(latitude::numeric,3)||'|'||geo_accuracy_km FROM infrastructure_entities WHERE slug='hetzner-fsn1'`); got != "Hetzner fsn1, Falkenstein|DE|50.476|25" {
		t.Errorf("hetzner location = %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT host||'|'||status||'|'||source_url FROM targets WHERE slug='hetzner-speed-fsn1'`); got != "fsn1-speed.hetzner.com|pending_review|"+hetznerSpeedDoc {
		t.Errorf("hetzner target = %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT (SELECT count(*) FROM targets WHERE status NOT IN ('pending_review','rejected'))
		+ (SELECT count(*) FROM system_settings WHERE value::text LIKE '%hz-token%')
		+ (SELECT count(*) FROM infrastructure_entities WHERE attributes::text LIKE '%hz-token%')`); n != 0 {
		t.Errorf("unexpected target status or stored token: %d", n)
	}
}

func TestCloudRegionsFailuresAndNoProposals(t *testing.T) {
	pool := testdb.Postgres(t)
	srv := cloudServer(t)
	cfg := cloudConfig(srv.URL)
	cfg["propose_endpoints"] = false
	c := CloudRegions{}
	sc, _ := syncContext(t, pool, c, cfg, nil)
	ctx := context.Background()

	srv.mu.Lock()
	srv.status["/gcp/cloud.json"] = http.StatusInternalServerError
	srv.mu.Unlock()
	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 1 || !strings.HasPrefix(stats.Warnings[0], "gcp:") || stats.Created != 3 {
		t.Fatalf("one provider down: %+v, %v", stats, err)
	}
	if h, _ := srv.count("/gcp/cloud.json"); h != 4 {
		t.Errorf("%d attempts on a 500, want 4 (three retries)", h)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM targets`); n != 0 {
		t.Errorf("%d targets with propose_endpoints=false", n)
	}
	srv.set("/aws/endpoints.json", []byte(`{"partitions": []}`))
	srv.set("/aws/ip-ranges.json", []byte(`{"prefixes": [{"region": "eu-central-1"}]}`))
	if _, err := c.Sync(ctx, sc); err == nil || !strings.Contains(err.Error(), "every provider failed") {
		t.Fatalf("all providers down: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Status pages
// ---------------------------------------------------------------------------

func TestStatuspageBase(t *testing.T) {
	ok := map[string]string{
		"https://www.githubstatus.com":                                    "https://www.githubstatus.com",
		"https://www.githubstatus.com/":                                   "https://www.githubstatus.com",
		"https://www.githubstatus.com/api/v2/summary.json":                "https://www.githubstatus.com",
		"https://www.githubstatus.com/api":                                "https://www.githubstatus.com",
		"https://status.example.org/sub/api/v2/incidents/unresolved.json": "https://status.example.org/sub",
	}
	for in, want := range ok {
		if got, err := StatuspageBase(in); err != nil || got != want {
			t.Errorf("StatuspageBase(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "ftp://status.example.org", "status.example.org", "https://"} {
		if _, err := StatuspageBase(in); err == nil {
			t.Errorf("StatuspageBase(%q) accepted", in)
		}
	}
}

func TestStatusPagesSync(t *testing.T) {
	pool := testdb.Postgres(t)
	unresolved := fixture(t, "statuspage/unresolved.json") // Cloudflare, two open incidents
	srv := newStaticServer(t, map[string][]byte{
		"/cf/api/v2/incidents/unresolved.json": unresolved,
		"/gh/api/v2/incidents/unresolved.json": fixture(t, "statuspage/unresolved-empty.json"),
		"/gh/api/v2/incidents.json":            fixture(t, "statuspage/incidents.json"),
	})
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url, status_page_url) VALUES
		('018f0000-0000-7000-8000-0000000000c1','cloudflare','Cloudflare','statuspage_io','', $1),
		('018f0000-0000-7000-8000-0000000000c2','github','GitHub','statuspage_io', $2, 'https://ignored.example'),
		('018f0000-0000-7000-8000-0000000000c3','other','Other','instatus', $1, ''),
		('018f0000-0000-7000-8000-0000000000c4','none','None','', $1, '')`,
		srv.URL+"/cf/", srv.URL+"/gh/api/v2/summary.json")
	c := StatusPages{}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 || stats.Seen != 2 || stats.Created != 2 || stats.Details["providers"] != 2 {
		t.Fatalf("first sync: %+v, %v", stats, err)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(external_id||'|'||status||'|'||impact||'|'||url||'|'||(started_at IS NOT NULL)||'|'||(resolved_at IS NULL)||'|'||p.slug::text, ' ' ORDER BY external_id)
		FROM external_status_events e JOIN providers p ON p.id = e.provider_id`)
	want := "0ocqieaifg7h|identified|minor|https://www.cloudflarestatus.com/incidents/0ocqieaifg7h|true|true|cloudflare ocom6bohjq7l|monitoring|minor|https://www.cloudflarestatus.com/incidents/ocom6bohjq7l|true|true|cloudflare"
	if got != want {
		t.Errorf("events\n got  %s\n want %s", got, want)
	}
	// Update texts of the page owner are not stored.
	if raw := queryOne[string](t, pool, `SELECT raw::text FROM external_status_events WHERE external_id='ocom6bohjq7l'`); strings.Contains(raw, "body") || !strings.Contains(raw, `"updates": 2`) || !strings.Contains(raw, "Cloudflare") {
		t.Errorf("raw = %s", raw)
	}

	// Nothing changed: one conditional request per provider and nothing else.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Seen != 0 || stats.Details["providers_not_modified"] != 2 {
		t.Fatalf("second sync: %+v, %v", stats, err)
	}
	if h, _ := srv.count("/gh/api/v2/incidents.json"); h != 0 {
		t.Errorf("incidents.json requested %d times without need", h)
	}

	// One incident changes its status, the other one disappears from the open list.
	// Its final state comes from incidents.json.
	var doc map[string]any
	if err := json.Unmarshal(unresolved, &doc); err != nil {
		t.Fatal(err)
	}
	incs := doc["incidents"].([]any)
	var first, second map[string]any
	for _, i := range incs {
		m := i.(map[string]any)
		if m["id"] == "ocom6bohjq7l" {
			first = m
		} else {
			second = m
		}
	}
	first["status"] = "identified"
	doc["incidents"] = []any{first}
	b, _ := json.Marshal(doc)
	srv.set("/cf/api/v2/incidents/unresolved.json", b)
	second["status"], second["resolved_at"] = "resolved", "2026-12-03T22:00:00.000Z"
	doc["incidents"] = []any{second}
	b, _ = json.Marshal(doc)
	srv.set("/cf/api/v2/incidents.json", b)
	stats, err = c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 || stats.Updated != 2 {
		t.Fatalf("third sync: %+v, %v", stats, err)
	}
	got = queryOne[string](t, pool, `SELECT string_agg(external_id||'|'||status||'|'||coalesce(to_char(resolved_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI'),'open'), ' ' ORDER BY external_id) FROM external_status_events`)
	if got != "0ocqieaifg7h|resolved|2026-12-03T22:00 ocom6bohjq7l|identified|open" {
		t.Errorf("after change = %s", got)
	}

	// The last incident disappears and the history does not list it: resolved at the time of observation, marked as inferred.
	doc["incidents"] = []any{}
	b, _ = json.Marshal(doc)
	srv.set("/cf/api/v2/incidents/unresolved.json", b)
	if _, err = c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT status||'|'||(resolved_at IS NOT NULL)||'|'||(raw->>'resolved_inferred') FROM external_status_events WHERE external_id='ocom6bohjq7l'`); got != "resolved|true|true" {
		t.Errorf("inferred resolution = %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_status_events`); n != 2 {
		t.Errorf("%d events, want 2 (unique per provider and external id)", n)
	}
}

func TestStatusPagesGuardAndMalformedInput(t *testing.T) {
	pool := testdb.Postgres(t)
	var hits atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"page": {"name": "x"}, "incidents": [`))
	}))
	defer local.Close()
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url) VALUES
		('018f0000-0000-7000-8000-0000000000d1','a-plain-http','A','statuspage_io', $1),
		('018f0000-0000-7000-8000-0000000000d2','b-loopback','B','statuspage_io', 'https://127.0.0.1:9/'),
		('018f0000-0000-7000-8000-0000000000d3','c-metadata','C','statuspage_io', 'https://169.254.169.254/latest'),
		('018f0000-0000-7000-8000-0000000000d4','d-scheme','D','statuspage_io', 'file:///etc/passwd')`, local.URL)
	c := StatusPages{}
	sc, rec := syncContext(t, pool, c, nil, nil)
	// The production policy: https only, public addresses only.
	sc.HTTP = NewFetcher(FetchOptions{Sleep: rec.Sleep, CacheDir: t.TempDir()})
	stats, err := c.Sync(context.Background(), sc)
	if err == nil || len(stats.Warnings) != 4 {
		t.Fatalf("guard: err=%v warnings=%v", err, stats.Warnings)
	}
	for _, w := range stats.Warnings {
		if !strings.Contains(w, "not allowed") && !strings.Contains(w, "not an http(s) url") {
			t.Errorf("unexpected warning %q", w)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("local server reached %d times through the guard", hits.Load())
	}

	// With the test policy the local page is reachable and answers with broken JSON.
	sc2, _ := syncContext(t, pool, c, nil, nil)
	mustExec(t, pool, `DELETE FROM providers WHERE slug <> 'a-plain-http'`)
	stats, err = c.Sync(context.Background(), sc2)
	if err == nil || len(stats.Warnings) != 1 || !strings.Contains(stats.Warnings[0], "malformed") {
		t.Fatalf("malformed: err=%v warnings=%v", err, stats.Warnings)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_status_events`); n != 0 {
		t.Errorf("%d events from refused or broken pages", n)
	}
}

func TestDefaultConnectorDefaults(t *testing.T) {
	pool := testdb.Postgres(t)
	r, err := NewRunner(Deps{Pool: pool, Logger: quietLogger(), Clock: newClock()}, Options{CacheDir: t.TempDir()}, DefaultConnectors()...)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.EnsureSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(id||':'||enabled||':'||commercial_use||':'||sync_interval_sec, ' ' ORDER BY id) FROM external_sources`)
	want := "cloud_regions:true:unknown:604800 cloudflare_radar:false:forbidden:3600 iana_root:false:unknown:86400 ioda:false:unknown:3600 " +
		"peeringdb:true:restricted:86400 ripestat:true:restricted:21600 rir_stats:true:unknown:86400 status_pages:true:unknown:300"
	if got != want {
		t.Errorf("defaults\n got  %s\n want %s", got, want)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_sources WHERE license = '' OR license_url = '' OR url = '' OR name = ''`); n != 0 {
		t.Errorf("%d sources without license metadata", n)
	}
	// Rows written while IODA and Radar were stubs are taken over.
	mustExec(t, pool, `UPDATE external_sources SET last_error = 'not implemented' WHERE id IN ('ioda','cloudflare_radar')`)
	if err := r.EnsureSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_sources WHERE id IN ('ioda','cloudflare_radar') AND (last_error <> '' OR enabled)`); n != 0 {
		t.Error("stub leftovers after the connectors were implemented")
	}
	// Radar without its token: not configured, never run.
	mustExec(t, pool, `UPDATE external_sources SET enabled = true WHERE id = 'cloudflare_radar'`)
	if _, err := r.SyncNow(context.Background(), "cloudflare_radar"); !errors.Is(err, ErrMissingSecret) {
		t.Errorf("radar without token: %v", err)
	}
	if got := queryOne[string](t, pool, `SELECT health||'|'||last_error FROM external_sources WHERE id = 'cloudflare_radar'`); got != "unknown|not configured: NETPULSE_CLOUDFLARE_RADAR_TOKEN is not set" {
		t.Errorf("radar row: %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM source_sync_runs`); n != 0 {
		t.Errorf("%d runs without configuration", n)
	}
	for _, c := range DefaultConnectors() {
		info := c.Describe()
		if info.DefaultReason == "" {
			t.Errorf("%s: no reason for its default", c.ID())
		}
		if info.DefaultEnabled && (info.RequiresSecret || !info.Implemented) {
			t.Errorf("%s: enabled by default although it needs credentials or is a stub", c.ID())
		}
	}
}
