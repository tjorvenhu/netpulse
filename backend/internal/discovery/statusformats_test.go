package discovery

// Fixtures in testdata/statusformats, origin in SOURCE.txt there.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/catalog"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func fmtTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func describeIncidents(incs []statusIncident) string {
	var b []string
	for _, i := range incs {
		r := "open"
		if i.Resolved {
			r = "resolved " + fmtTime(i.ResolvedAt)
		}
		b = append(b, strings.Join([]string{i.ID, i.Title, i.Status, i.Impact, i.URL, fmtTime(i.StartedAt), r, strings.Join(i.Components, "+")}, "|"))
	}
	return strings.Join(b, "\n")
}

// appendAWSItem adds an update to the AWS fixture, as the feed would after
// the event of key was resolved.
func appendAWSItem(t *testing.T, title, key string, ts int64, pub string) []byte {
	b := string(fixture(t, "statusformats/aws-all.rss"))
	item := "\n\t <item>\n\t  <title><![CDATA[" + title + "]]></title>\n\t  <link>https://status.aws.amazon.com/</link>\n\t  <pubDate>" + pub +
		"</pubDate>\n\t  <guid isPermaLink=\"false\">https://status.aws.amazon.com/#" + key + "_" + itoa64(ts) + "</guid>\n\t </item>"
	i := strings.Index(b, "\n\t <item>")
	return []byte(b[:i] + item + b[i:])
}

func TestStatusFormatParsers(t *testing.T) {
	day := 24 * time.Hour
	dec3 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	sep15 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, kind, url string
		body            []byte
		now             time.Time
		want            string
	}{
		{"incident.io empty (real)", KindIncidentIO, "https://status.openai.com/", fixture(t, "statusformats/incidentio-summary-empty.json"), dec3, ""},
		{"incident.io ongoing", KindIncidentIO, "https://status.openai.com/", fixture(t, "statusformats/incidentio-summary-ongoing.json"), dec3,
			"01H0QJ89CRW5BKTY9N89MSDT5S|Login failing for some users|identified|partial_outage|https://status.openai.com/incidents/01H0QJ89CRW5BKTY9N89MSDT5S|-|open|Login"},
		{"instatus resolved (real)", KindInstatus, "https://status.gcore.com", fixture(t, "statusformats/instatus-summary.json"), dec3,
			"cmx7i68jm0pj90wpfp8au1e87|Customer Portal | Global Incident Details|resolved|partialoutage|https://status.gcore.com/cmx7i68jm0pj90wpfp8au1e87|2026-12-03T12:00:14Z|resolved 2026-12-03T12:19:04Z|"},
		{"instatus without incidents (real)", KindInstatus, "https://status.cdnetworks.com", fixture(t, "statusformats/instatus-summary-up.json"), dec3, ""},
		{"instatus active", KindInstatus, "https://status.gcore.com", fixture(t, "statusformats/instatus-summary-active.json"), dec3,
			"cmx7i68jm0pj90wpfp8au1e87|Customer Portal | Global Incident Details|investigating|partialoutage|https://status.gcore.com/cmx7i68jm0pj90wpfp8au1e87|2026-12-03T12:00:14Z|open|"},
		{"better stack (real)", KindBetterStack, "https://status.betterstack.com", fixture(t, "statusformats/betterstack-index.json"), dec3,
			"1111244|Dashboard intermittently unavailable for some users|resolved||https://status.betterstack.com/incident/1111244|2026-11-02T13:48:00Z|resolved 2026-11-02T13:56:00Z|\n" +
				"1097882|Incorrectly sent out downtime notifications to single-region monitors due to intermittent Internet backbone issue|resolved||https://status.betterstack.com/incident/1097882|2026-10-21T18:30:00Z|resolved 2026-10-21T19:09:26Z|"},
		{"status.io empty (real)", KindStatusIO, "https://api.status.io/1.0/status/5b36dc6502d06804c08349f7", fixture(t, "statusformats/statusio-empty.json"), dec3, ""},
		{"status.io incident", KindStatusIO, "https://api.status.io/1.0/status/5b36dc6502d06804c08349f7", fixture(t, "statusformats/statusio-incident.json"), dec3,
			"61ae3daa9c768905d9f0f6fd|Authentication Issues|identified|partial_service_disruption||2026-12-03T11:43:22Z|open|Mobile App"},
		{"google cloud (real)", KindGoogleCloud, "https://status.cloud.google.com/incidents.json", fixture(t, "statusformats/gcp-incidents.json"), dec3,
			"Xs2XTHzAVC9YnafnPyzj|Multiple services were experiencing issues in the europe-west2 region.|resolved|medium|https://status.cloud.google.com/incidents/Xs2XTHzAVC9YnafnPyzj|2026-10-20T06:00:00Z|resolved 2026-10-20T12:08:00Z|" +
				"AlloyDB for PostgreSQL+Apigee+BigQuery Data Transfer Service+Cloud Data Fusion+Cloud Filestore+Cloud Firestore+Cloud Load Balancing+Cloud Memorystore+Cloud NAT+Cloud Run+" +
				"Cloud Spanner+Cloud Workstations+Datastream+Google App Engine+Google BigQuery+Google Cloud Bigtable+Google Cloud Dataflow+Google Cloud Dataproc+Google Cloud NetApp Volumes+Google Cloud Pub/Sub\n" +
				"mSFVt6PiP557bjRyYsut|Google Cloud Storage (GCS) customers experienced elevated latencies and error rates when performing upload or write operations.|resolved|medium|" +
				"https://status.cloud.google.com/incidents/mSFVt6PiP557bjRyYsut|2026-10-08T11:00:00Z|resolved 2026-10-09T16:46:00Z|Google Cloud Storage\n" +
				"J5ia5t9p3g9Q5Wi7r8Ev|Multiple products in us-central1-b are experiencing network service degradation.|resolved|medium|https://status.cloud.google.com/incidents/J5ia5t9p3g9Q5Wi7r8Ev|" +
				"2026-09-01T14:42:00Z|resolved 2026-09-01T18:52:00Z|AlloyDB for PostgreSQL+Apigee+Cloud Filestore+Cloud Firestore+Cloud Run+Cloud Spanner+Google App Engine+Google BigQuery+" +
				"Google Cloud Bigtable+Google Cloud Dataflow+Google Cloud SQL+Google Compute Engine+Google Kubernetes Engine+Hybrid Connectivity+Looker (Google Cloud core)+Virtual Private Cloud (VPC)"},
		{"aws, two events within max age (real)", KindAWSHealth, "https://status.aws.amazon.com/rss/all.rss", fixture(t, "statusformats/aws-all.rss"), sep15,
			"multipleservices-me-south-1_1789467748|Increased Error Rates|open|service_disruption|https://status.aws.amazon.com/|2026-09-15T10:22:28Z|open|\n" +
				"multipleservices-me-central-1_1789468030|Increased Error Rates|open|service_disruption|https://status.aws.amazon.com/|2026-09-15T10:27:10Z|open|"},
		{"aws, nothing within max age (real)", KindAWSHealth, "https://status.aws.amazon.com/rss/all.rss", fixture(t, "statusformats/aws-all.rss"), dec3, ""},
		{"aws, resolved and reopened", KindAWSHealth, "https://status.aws.amazon.com/rss/all.rss",
			appendAWSItem(t, "Service is operating normally: [RESOLVED] Increased Error Rates", "multipleservices-me-south-1", 1789470000, "Tue, 15 Sep 2026 04:00:00 PDT"), sep15,
			"multipleservices-me-south-1_1789467748|Increased Error Rates|resolved|service_disruption|https://status.aws.amazon.com/|2026-09-15T10:22:28Z|resolved 2026-09-15T11:00:00Z|\n" +
				"multipleservices-me-central-1_1789468030|Increased Error Rates|open|service_disruption|https://status.aws.amazon.com/|2026-09-15T10:27:10Z|open|"},
		{"azure empty (real)", KindAzureRSS, "https://rssfeed.azure.status.microsoft/en-us/status/feed/", fixture(t, "statusformats/azure-empty.rss"), dec3, ""},
		{"azure active", KindAzureRSS, "https://rssfeed.azure.status.microsoft/en-us/status/feed/", fixture(t, "statusformats/azure-active.rss"), dec3,
			"FIXTURE-TRACKING-ID-1|Fixture: connectivity issues in West Europe|active||https://azure.status.microsoft/en-us/status/|2026-12-03T11:30:00Z|open|"},
		{"rss", KindRSS, "https://status.example.net/feed.rss", fixture(t, "statusformats/generic.rss"), dec3,
			"link:https://status.example.net/incidents/41@1796202000|API latency|resolved||https://status.example.net/incidents/41|2026-12-02T09:00:00Z|resolved 2026-12-02T09:00:00Z|\n" +
				"link:https://status.example.net/incidents/42@1796296800|Elevated DNS resolution errors|open||https://status.example.net/incidents/42|2026-12-03T11:20:00Z|open|"},
		{"atom (real google cloud feed)", KindAtom, "https://status.cloud.google.com/en/feed.atom", fixture(t, "statusformats/gcp-feed.atom"), time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC),
			"link:https://status.cloud.google.com/incidents/Xs2XTHzAVC9YnafnPyzj@1793859462|Multiple services were experiencing issues in the europe-west2 region.|resolved||https://status.cloud.google.com/incidents/Xs2XTHzAVC9YnafnPyzj|2026-11-05T06:17:42Z|resolved 2026-11-05T06:17:42Z|"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := statusFormats[tc.kind]
			u, err := f.requestURL(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			incs, err := f.parse(tc.body, formatInput{base: pageBase(u), now: tc.now, maxAge: 14 * day})
			if err != nil {
				t.Fatal(err)
			}
			if got := describeIncidents(incs); got != tc.want {
				t.Errorf("\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}

// A document of another format is refused, never interpreted.
func TestStatusFormatWrongShape(t *testing.T) {
	docs := map[string][]byte{
		"statuspage": fixture(t, "statuspage/unresolved.json"),
		"incidentio": fixture(t, "statusformats/incidentio-summary-empty.json"),
		"instatus":   fixture(t, "statusformats/instatus-summary.json"),
		"statusio":   fixture(t, "statusformats/statusio-empty.json"),
		"gcp":        fixture(t, "statusformats/gcp-incidents.json"),
		"betterstk":  fixture(t, "statusformats/betterstack-index.json"),
		"rss":        fixture(t, "statusformats/generic.rss"),
		"atom":       fixture(t, "statusformats/gcp-feed.atom"),
		"cachet2":    fixture(t, "statusformats/cachet-v2-incidents.json"),
		"cachet3":    fixture(t, "statusformats/cachet-v3-incidents.json"),
		"html":       []byte("<!doctype html><html><body>Status</body></html>"),
	}
	own := map[string]string{KindIncidentIO: "incidentio", KindInstatus: "instatus", KindStatusIO: "statusio", KindGoogleCloud: "gcp",
		KindBetterStack: "betterstk", KindRSS: "rss", KindAzureRSS: "rss", KindAWSHealth: "rss", KindAtom: "atom",
		KindCachet: "cachet2", KindCachetV3: "cachet3"}
	for kind, f := range statusFormats {
		for name, body := range docs {
			if own[kind] == name {
				continue
			}
			if _, err := f.parse(body, formatInput{base: "https://x.example", now: time.Now(), maxAge: time.Hour}); !errors.Is(err, ErrMalformedSource) {
				t.Errorf("%s accepted %s: %v", kind, name, err)
			}
		}
	}
}

func TestStatusFormatURLs(t *testing.T) {
	for _, tc := range []struct{ kind, in, want string }{
		{KindIncidentIO, "https://status.openai.com/", "https://status.openai.com/api/v1/summary"},
		{KindIncidentIO, "https://status.openai.com/api/v1/summary", "https://status.openai.com/api/v1/summary"},
		{KindInstatus, "https://status.gcore.com", "https://status.gcore.com/summary.json"},
		{KindInstatus, "https://status.gcore.com/v2/incidents.json", "https://status.gcore.com/summary.json"},
		{KindBetterStack, "https://status.betterstack.com/", "https://status.betterstack.com/index.json"},
		{KindGoogleCloud, "https://status.cloud.google.com/", "https://status.cloud.google.com/incidents.json"},
		{KindStatusIO, "https://api.status.io/1.0/status/abc", "https://api.status.io/1.0/status/abc"},
		{KindStatusIO, "https://status.example.io/", "error"},
		{KindAWSHealth, "https://status.aws.amazon.com/rss/all.rss#x", "https://status.aws.amazon.com/rss/all.rss"},
		{KindRSS, "ftp://status.example.net/feed", "error"},
		{KindAtom, "https://user:pw@status.example.net/feed", "error"},
		{KindCachet, "https://status.ix.br", "https://status.ix.br/api/v1/incidents?sort=id&order=desc&per_page=50"},
		{KindCachet, "https://status.ix.br/api/v1/incidents#tz=America/Sao_Paulo", "https://status.ix.br/api/v1/incidents?sort=id&order=desc&per_page=50"},
		{KindCachet, "https://example.net/status/api/v1/incidents?page=2", "https://example.net/status/api/v1/incidents?sort=id&order=desc&per_page=50"},
		{KindCachetV3, "https://v3.cachethq.io/", "https://v3.cachethq.io/api/incidents?sort=-id&per_page=50&include=components"},
		{KindCachetV3, "https://v3.cachethq.io/api/incidents", "https://v3.cachethq.io/api/incidents?sort=-id&per_page=50&include=components"},
	} {
		got, err := statusFormats[tc.kind].requestURL(tc.in)
		if err != nil {
			got = "error"
		}
		if got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.kind, tc.in, got, tc.want)
		}
	}
}

func TestParseFeedTime(t *testing.T) {
	for in, want := range map[string]string{
		"Tue, 15 Sep 2026 03:27:10 PDT":  "2026-09-15T10:27:10Z",
		"Tue, 03 Mar 2026 08:40:00 PST":  "2026-03-03T16:40:00Z",
		"Fri, 04 Dec 2026 10:44:00 Z":    "2026-12-04T10:44:00Z",
		"Fri, 4 Dec 2026 10:44:00 +0100": "2026-12-04T09:44:00Z",
		"2026-11-05T06:17:42+00:00":      "2026-11-05T06:17:42Z",
		"Sun, 01 Nov 2026 09:00:00 GMT":  "2026-11-01T09:00:00Z",
		"yesterday":                      "-",
		"Tue, 15 Sep 2026 03:27:10 XYZT": "-",
		"":                               "-",
	} {
		if got := fmtTime(parseFeedTime(in)); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func TestStatusFormatsSync(t *testing.T) {
	pool := testdb.Postgres(t)
	open := map[string][]byte{
		"/iio/api/v1/summary":                  fixture(t, "statusformats/incidentio-summary-ongoing.json"),
		"/ins/summary.json":                    fixture(t, "statusformats/instatus-summary-active.json"),
		"/sio/1.0/status/p1":                   fixture(t, "statusformats/statusio-incident.json"),
		"/azure/feed/":                         fixture(t, "statusformats/azure-active.rss"),
		"/rss/feed.rss":                        fixture(t, "statusformats/generic.rss"),
		"/sp/api/v2/incidents/unresolved.json": fixture(t, "statuspage/unresolved.json"),
		// The real Google Cloud history with its newest incident still open.
		"/gcp/incidents.json": []byte(strings.Replace(string(fixture(t, "statusformats/gcp-incidents.json")),
			`"end": "2026-10-20T12:08:00+00:00",`, ``, 1)),
	}
	srv := newStaticServer(t, open)
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url, status_page_url) VALUES
		('018f0000-0000-7000-8000-0000000000d1','iio','IIO','incident_io', $1||'/iio/', ''),
		('018f0000-0000-7000-8000-0000000000d2','ins','INS','instatus', '', $1||'/ins'),
		('018f0000-0000-7000-8000-0000000000d3','sio','SIO','status_io', $1||'/sio/1.0/status/p1', ''),
		('018f0000-0000-7000-8000-0000000000d4','azure','Azure','azure_rss', $1||'/azure/feed/', ''),
		('018f0000-0000-7000-8000-0000000000d5','rss','RSS','rss', $1||'/rss/feed.rss', ''),
		('018f0000-0000-7000-8000-0000000000d6','gcp','GCP','google_cloud', $1||'/gcp/incidents.json', ''),
		('018f0000-0000-7000-8000-0000000000d7','sp','SP','statuspage_io', $1||'/sp/', ''),
		('018f0000-0000-7000-8000-0000000000d8','sio-page','SIO page','status_io', $1||'/sio-page/', ''),
		('018f0000-0000-7000-8000-0000000000d9','wrong','Wrong','betterstack', $1||'/rss/feed.rss', '')`, srv.URL)
	c := StatusPages{}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()

	events := func() string {
		return queryOne[string](t, pool, `SELECT string_agg(p.slug::text||'|'||external_id||'|'||status||'|'||(resolved_at IS NOT NULL)||'|'||coalesce(raw->>'resolved_inferred','')||'|'||coalesce(raw->>'format',''), E'\n' ORDER BY p.slug, external_id)
			FROM external_status_events e JOIN providers p ON p.id = e.provider_id`)
	}
	stats, err := c.Sync(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Warnings) != 2 || !strings.Contains(strings.Join(stats.Warnings, " "), "sio-page: discovery: status.io needs the API url") ||
		!strings.Contains(strings.Join(stats.Warnings, " "), "wrong:") {
		t.Errorf("warnings %v", stats.Warnings)
	}
	want := `azure|FIXTURE-TRACKING-ID-1|active|false||azure_rss
gcp|Xs2XTHzAVC9YnafnPyzj|available|false||google_cloud
iio|01H0QJ89CRW5BKTY9N89MSDT5S|identified|false||incident_io
ins|cmx7i68jm0pj90wpfp8au1e87|investigating|false||instatus
rss|link:https://status.example.net/incidents/42@1796296800|open|false||rss
sio|61ae3daa9c768905d9f0f6fd|identified|false||status_io
sp|0ocqieaifg7h|identified|false||
sp|ocom6bohjq7l|monitoring|false||`
	if got := events(); got != want {
		t.Errorf("first sync\n got  %s\n want %s", got, want)
	}
	if got := queryOne[string](t, pool, `SELECT (raw->>'started_inferred')||'|'||to_char(started_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI')||'|'||(raw->>'source_url')
		FROM external_status_events WHERE external_id = '01H0QJ89CRW5BKTY9N89MSDT5S'`); got != "true|2026-12-03T12:00|"+srv.URL+"/iio/api/v1/summary" {
		t.Errorf("incident.io start and origin: %s", got)
	}

	// Unchanged pages are not processed again.
	stats, err = c.Sync(ctx, sc)
	if err != nil || stats.Created != 0 || stats.Updated != 0 {
		t.Fatalf("repeat: %+v %v", stats, err)
	}

	// The incidents end: real documents.
	srv.set("/iio/api/v1/summary", fixture(t, "statusformats/incidentio-summary-empty.json"))
	srv.set("/ins/summary.json", fixture(t, "statusformats/instatus-summary.json"))
	srv.set("/sio/1.0/status/p1", fixture(t, "statusformats/statusio-empty.json"))
	srv.set("/azure/feed/", fixture(t, "statusformats/azure-empty.rss"))
	srv.set("/gcp/incidents.json", fixture(t, "statusformats/gcp-incidents.json"))
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	want = `azure|FIXTURE-TRACKING-ID-1|resolved|true|true|azure_rss
gcp|Xs2XTHzAVC9YnafnPyzj|resolved|true||google_cloud
iio|01H0QJ89CRW5BKTY9N89MSDT5S|resolved|true|true|incident_io
ins|cmx7i68jm0pj90wpfp8au1e87|resolved|true||instatus
rss|link:https://status.example.net/incidents/42@1796296800|open|false||rss
sio|61ae3daa9c768905d9f0f6fd|resolved|true|true|status_io
sp|0ocqieaifg7h|identified|false||
sp|ocom6bohjq7l|monitoring|false||`
	if got := events(); got != want {
		t.Errorf("second sync\n got  %s\n want %s", got, want)
	}
	// Published end times are taken over, not the time of observation.
	if got := queryOne[string](t, pool, `SELECT string_agg(to_char(resolved_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS'), ' ' ORDER BY external_id)
		FROM external_status_events WHERE external_id IN ('Xs2XTHzAVC9YnafnPyzj','cmx7i68jm0pj90wpfp8au1e87')`); got != "2026-10-20T12:08:00 2026-12-03T12:19:04" {
		t.Errorf("published ends: %s", got)
	}
	// History of Google Cloud that was never open here is not imported.
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_status_events WHERE external_id IN ('mSFVt6PiP557bjRyYsut','J5ia5t9p3g9Q5Wi7r8Ev')`); n != 0 {
		t.Error("resolved history imported")
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM external_status_events WHERE external_id LIKE '%/incidents/41' OR external_id LIKE '%/incidents/7'`); n != 0 {
		t.Error("resolved or old feed items imported")
	}

	// The production policy refuses the local pages before any request.
	srv.mu.Lock()
	before := len(srv.queries)
	srv.mu.Unlock()
	sc.HTTP = NewFetcher(FetchOptions{UserAgent: "test", CacheDir: t.TempDir()})
	if _, err := c.Sync(ctx, sc); err == nil || !strings.Contains(err.Error(), "every provider failed") {
		t.Errorf("guard: %v", err)
	}
	srv.mu.Lock()
	after := len(srv.queries)
	srv.mu.Unlock()
	if after != before {
		t.Errorf("%d requests through the guard", after-before)
	}
}

// The catalog accepts exactly the kinds this package reads (plus "" and custom).
func TestStatusAPIKindsMatchCatalog(t *testing.T) {
	if strings.Join(catalog.StatusAPIKinds, ",") != strings.Join(StatusAPIKinds, ",") {
		t.Errorf("catalog %v, discovery %v", catalog.StatusAPIKinds, StatusAPIKinds)
	}
	for _, k := range StatusAPIKinds {
		if _, ok := statusFormats[k]; !ok && k != "" && k != KindCustom && k != KindStatuspage {
			t.Errorf("%s has no parser", k)
		}
	}
	if len(statusFormats)+3 != len(StatusAPIKinds) {
		t.Errorf("%d formats, %d kinds", len(statusFormats), len(StatusAPIKinds))
	}
}
