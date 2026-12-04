package discovery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// The tests in this file talk to the real sources. They run only with
// NETPULSE_TEST_INTERNET=1, make a handful of requests in total, pace them
// like production does and keep a response cache between runs
// (NETPULSE_TEST_CACHE_DIR, default: a directory under the system temp
// directory), so a second run sends conditional requests.

func internetContext(t *testing.T, c Connector, config any) (*SyncContext, *pgxpool.Pool) {
	t.Helper()
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to talk to the real source")
	}
	pool := testdb.Postgres(t)
	dir := os.Getenv("NETPULSE_TEST_CACHE_DIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "discovery-internet-test-cache")
	}
	f := NewFetcher(FetchOptions{
		UserAgent:   "discovery-connector-test/1.0",
		CacheDir:    filepath.Join(dir, c.ID()),
		MinInterval: c.Describe().MinRequestInterval,
		MaxRetries:  1,
		Timeout:     90 * time.Second,
	})
	var raw json.RawMessage
	if config != nil {
		b, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	info := c.Describe()
	mustExec(t, pool, `INSERT INTO external_sources (id, name, license, commercial_use) VALUES ($1,$2,$3,$4)`, c.ID(), info.Name, info.License, info.CommercialUse)
	return &SyncContext{SourceID: c.ID(), HTTP: f, Config: raw, Log: quietLogger(), Now: time.Now,
		Secret: func(string) string { return "" }, Store: NewStore(pool, time.Now), State: NewState(pool, c.ID())}, pool
}

func internetCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func TestInternetPeeringDB(t *testing.T) {
	c := PeeringDB{}
	// One page of five exchanges. The connector then reports that there is more, which is expected here.
	sc, pool := internetContext(t, c, map[string]any{"objects": []string{"ix"}, "page_size": 5, "max_pages": 1})
	stats, err := c.Sync(internetCtx(t), sc)
	if err == nil || !strings.Contains(err.Error(), "more than 1 pages") {
		t.Fatalf("sync: %+v, %v", stats, err)
	}
	n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='ixp' AND name <> '' AND external_ids ? 'peeringdb_ix' AND source_id='peeringdb'`)
	if n != 5 || sc.HTTP.Requests != 1 {
		t.Errorf("%d exchanges from %d requests, want 5 from 1", n, sc.HTTP.Requests)
	}
	t.Logf("peeringdb: %d exchanges, %d with a country", n, queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='ixp' AND country IS NOT NULL`))
}

func TestInternetRIPEstat(t *testing.T) {
	c := RIPEstat{}
	sc, pool := internetContext(t, c, map[string]any{"sourceapp": "discovery-connector-test", "max_per_run": 1})
	mustExec(t, pool, `INSERT INTO targets (id, slug, name, category, host, asn) VALUES ('018f0000-0000-7000-8000-000000000009','t1','T1','cdn','example.org',3333)`)
	stats, err := c.Sync(internetCtx(t), sc)
	if err != nil || stats.Seen != 1 {
		t.Fatalf("sync: %+v, %v", stats, err)
	}
	got := queryOne[string](t, pool, `SELECT name||'|'||org_name||'|'||(prefixes_v4 > 0)||'|'||(prefixes_v6 > 0) FROM autonomous_systems WHERE asn=3333`)
	if !strings.HasPrefix(got, "RIPE-NCC-AS|RIPE-NCC-AS ") || !strings.HasSuffix(got, "|true|true") {
		t.Errorf("AS3333 = %s", got)
	}
	t.Logf("ripestat: %s, warnings %v, %d requests", got, stats.Warnings, sc.HTTP.Requests)
}

func TestInternetRIRStats(t *testing.T) {
	c := RIRStats{}
	sc, pool := internetContext(t, c, nil)
	stats, err := c.Sync(internetCtx(t), sc)
	if err != nil {
		t.Fatalf("sync: %+v, %v", stats, err)
	}
	if stats.Details["not_modified"] == true {
		t.Log("rir_stats: not modified since the cached copy was processed")
		return
	}
	n := queryOne[int](t, pool, `SELECT count(*) FROM autonomous_systems WHERE rir <> ''`)
	rirs := queryOne[string](t, pool, `SELECT string_agg(DISTINCT rir, ',' ORDER BY rir) FROM autonomous_systems`)
	if n < 80000 || rirs != "afrinic,apnic,arin,lacnic,ripencc" {
		t.Errorf("%d autonomous systems, registries %s", n, rirs)
	}
	if got := queryOne[string](t, pool, `SELECT country||'|'||rir FROM autonomous_systems WHERE asn=3333`); got != "NL|ripencc" {
		t.Errorf("AS3333 = %s", got)
	}
	t.Logf("rir_stats: seen %d, created %d, %d rows, details %v, warnings %d", stats.Seen, stats.Created, n, stats.Details, len(stats.Warnings))
}

func TestInternetIANA(t *testing.T) {
	c := IANA{}
	sc, pool := internetContext(t, c, nil)
	stats, err := c.Sync(internetCtx(t), sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("sync: %+v, %v", stats, err)
	}
	roots := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='dns_root' AND attributes ? 'ipv4' AND attributes ? 'ipv6'`)
	tlds := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='dns_tld'`)
	if roots != 13 || tlds < 1000 || queryOne[int](t, pool, `SELECT count(*) FROM targets`) != 0 {
		t.Errorf("%d root servers, %d TLDs", roots, tlds)
	}
	t.Logf("iana_root: %d root servers, %d TLDs, zone serial %v, %d requests", roots, tlds, stats.Details["zone_serial"], sc.HTTP.Requests)
}

func TestInternetCloudRegions(t *testing.T) {
	c := CloudRegions{}
	sc, pool := internetContext(t, c, nil)
	stats, err := c.Sync(internetCtx(t), sc)
	if err != nil {
		t.Fatalf("sync: %+v, %v", stats, err)
	}
	aws := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='cloud_region' AND external_ids ? 'aws_region'`)
	gcp := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='cloud_region' AND external_ids ? 'gcp_region'`)
	noPos := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE kind='cloud_region' AND latitude IS NULL`)
	notPending := queryOne[int](t, pool, `SELECT count(*) FROM targets WHERE status <> 'pending_review'`)
	if aws < 20 || gcp < 30 || notPending != 0 {
		t.Errorf("aws %d, gcp %d, targets not pending %d", aws, gcp, notPending)
	}
	t.Logf("cloud_regions: aws %d, gcp %d, without position %d, proposals %d, details %v, warnings %v, %d requests",
		aws, gcp, noPos, queryOne[int](t, pool, `SELECT count(*) FROM targets`), stats.Details, stats.Warnings, sc.HTTP.Requests)
}

func TestInternetStatusPage(t *testing.T) {
	c := StatusPages{}
	sc, pool := internetContext(t, c, nil)
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url) VALUES
		('018f0000-0000-7000-8000-0000000000e1','github','GitHub','statuspage_io','https://www.githubstatus.com/api/v2/summary.json')`)
	stats, err := c.Sync(internetCtx(t), sc)
	if err != nil || len(stats.Warnings) != 0 || sc.HTTP.Requests != 1 {
		t.Fatalf("sync: %+v, %v, %d requests", stats, err, sc.HTTP.Requests)
	}
	t.Logf("status_pages: %d open incidents on the page, details %v", queryOne[int](t, pool, `SELECT count(*) FROM external_status_events`), stats.Details)
}
