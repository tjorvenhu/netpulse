package discovery

// Fixtures in testdata/statusformats, origin in SOURCE.txt there.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// describeFeed shows id, title, status, end, components and the status of
// every update of each incident.
func describeFeed(incs []statusIncident) string {
	var b []string
	for _, i := range incs {
		end := "open"
		if i.Resolved {
			end = "resolved " + fmtTime(i.ResolvedAt)
		}
		var ups []string
		for _, u := range i.Updates {
			ups = append(ups, u.Status)
		}
		b = append(b, strings.Join([]string{i.ID, i.Title, i.Status, fmtTime(i.StartedAt), end, strings.Join(i.Components, "+"), strings.Join(ups, ">")}, "|"))
	}
	return strings.Join(b, "\n")
}

func TestClassifyFeedItem(t *testing.T) {
	for _, tc := range []struct {
		title, text string
		want        string // title|stem|status|resolved
	}{
		{"Investigating: Object storage errors in NBG1", "", "Object storage errors in NBG1|object storage errors in nbg1|investigating|false"},
		{"Update - Elevated packet loss in FSN1", "", "Elevated packet loss in FSN1|elevated packet loss in fsn1|update|false"},
		{"[Investigating] Elevated packet loss in FSN1", "", "Elevated packet loss in FSN1|elevated packet loss in fsn1|investigating|false"},
		{"Resolved: API errors", "", "API errors|api errors|resolved|true"},
		{"RESOLVED: Multiple services were experiencing issues in the europe-west2 region.", "",
			"Multiple services were experiencing issues in the europe-west2 region.|multiple services were experiencing issues in the europe west2 region|resolved|true"},
		{"Service is operating normally: [RESOLVED] Increased Error Rates", "", "Increased Error Rates|increased error rates|resolved|true"},
		{"Informational message: [RESOLVED] Increased API latency", "", "Increased API latency|increased api latency|resolved|true"},
		{"Login failures (Resolved)", "", "Login failures|login failures|resolved|true"},
		{"Login failures - Monitoring", "", "Login failures|login failures|monitoring|false"},
		{"Postmortem: Login failures", "", "Login failures|login failures|resolved|true"},
		// The status word in the text, after the date of the update.
		{"Delayed webhook deliveries", "Dec 3 , 11:45 UTC Monitoring - A fix has been deployed. Dec 3 , 10:58 UTC Investigating - Delays.",
			"Delayed webhook deliveries|delayed webhook deliveries|monitoring|false"},
		{"Database maintenance", "Dec 1 , 04:00 UTC Completed - The scheduled maintenance has been completed.", "Database maintenance|database maintenance|resolved|true"},
		{"Builds start normally again", "This incident has been resolved. Queued builds have started.", "Builds start normally again|builds start normally again|resolved|true"},
		// A resolution further down the text does not end an incident whose
		// newest update says otherwise.
		{"Webhooks", "Investigating - It is back. Earlier: the issue was resolved.", "Webhooks|webhooks|investigating|false"},
		// Words that only look like a status stay in the title.
		{"Scheduled maintenance of core routers", "", "Scheduled maintenance of core routers|scheduled maintenance of core routers||false"},
		{"Fixed IP addresses unreachable", "", "Fixed IP addresses unreachable|fixed ip addresses unreachable||false"},
		{"Resolved", "", "Resolved|resolved|resolved|true"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			title, stem, status, resolved := classifyFeedItem(feedItem{Title: tc.title, Summary: tc.text})
			got := strings.Join([]string{title, stem, status, map[bool]string{true: "true", false: "false"}[resolved]}, "|")
			if got != tc.want {
				t.Errorf("\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}

func TestGuidThread(t *testing.T) {
	for guid, want := range map[string]string{
		"https://status.example-ci.dev/incident/40417#update-3":                 "https://status.example-ci.dev/incident/40417",
		"https://status.aws.amazon.com/#multipleservices-me-south-1_1789467748": "https://status.aws.amazon.com/",
		"incident-81_1789467748":                  "incident-81",
		"a51b7c3e-2f45-4b0e-9a55-6c1d2e3f4a10":    "",
		"https://status.example.net/incidents/42": "",
		"tag:status.cloud.google.com,2026:feed:Xs2XTHzAVC9YnafnPyzj.yDoL9M3VHo6kJAhsNg4D": "",
		"#only-fragment": "",
	} {
		if got := guidThread(guid); got != want {
			t.Errorf("%s: got %q, want %q", guid, got, want)
		}
	}
}

func TestGenericFeedGrouping(t *testing.T) {
	day := 24 * time.Hour
	dec3 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, kind, fixture string
		now                 time.Time
		want                string
	}{
		{"one item per update, components and title stems", KindRSS, "feed-per-update.rss", dec3,
			"title:Network|elevated packet loss in fsn1@1796222400|Elevated packet loss in FSN1|resolved|2026-12-02T14:40:00Z|resolved 2026-12-02T16:20:00Z|Network|investigating>update>resolved\n" +
				"title:Cloud API|api errors@1796287800|API errors|resolved|2026-12-03T08:50:00Z|resolved 2026-12-03T09:30:00Z|Cloud API|investigating>resolved\n" +
				"title:Object Storage|object storage errors in nbg1@1796295300|Object storage errors in NBG1|update|2026-12-03T10:55:00Z|open|Object Storage|investigating>update\n" +
				"title:DNS API|api errors@1796296200|API errors|investigating|2026-12-03T11:10:00Z|open|DNS API|investigating"},
		{"one item per incident, updates in the text (statuspage history)", KindRSS, "statuspage-history.rss", dec3,
			"link:https://status.example-cloud.io/incidents/m1p6r0s9t3uv@1796030024|Database maintenance|resolved|2026-11-30T09:13:44Z|resolved 2026-11-30T09:13:44Z||resolved\n" +
				"link:https://status.example-cloud.io/incidents/b7n3c8d2f5gh@1796232069|Elevated error rates on the dashboard|resolved|2026-12-02T17:21:09Z|resolved 2026-12-02T17:21:09Z||resolved\n" +
				"link:https://status.example-cloud.io/incidents/k2v9m4x7q1zt@1796295511|Delayed webhook deliveries|monitoring|2026-12-03T10:58:31Z|open||monitoring"},
		{"atom, a link per incident, status in the text", KindAtom, "incidents.atom", dec3,
			"link:https://status.example-mail.com/incidents/5519@1796242800|Webmail login failures|resolved|2026-12-02T20:20:00Z|resolved 2026-12-02T21:10:00Z|Webmail|open>resolved\n" +
				"link:https://status.example-mail.com/incidents/5521@1796294700|Outgoing mail delayed|identified|2026-12-03T10:45:00Z|open|SMTP|investigating>identified"},
		{"guid threads with changing titles", KindRSS, "guid-thread.rss", dec3,
			"guid:https://status.example-ci.dev/incident/40417@1796287200|Builds start late|resolved|2026-12-03T08:40:00Z|resolved 2026-12-03T09:50:00Z||investigating>identified>resolved\n" +
				"guid:https://status.example-ci.dev/incident/40420@1796296800|Artifact uploads fail|investigating|2026-12-03T11:20:00Z|open||investigating"},
		{"items older than max age are left out", KindRSS, "feed-per-update.rss", dec3.Add(14*day - 12*time.Hour),
			"title:Cloud API|api errors@1796287800|API errors|resolved|2026-12-03T08:50:00Z|resolved 2026-12-03T09:30:00Z|Cloud API|investigating>resolved\n" +
				"title:Object Storage|object storage errors in nbg1@1796295300|Object storage errors in NBG1|update|2026-12-03T10:55:00Z|open|Object Storage|investigating>update\n" +
				"title:DNS API|api errors@1796296200|API errors|investigating|2026-12-03T11:10:00Z|open|DNS API|investigating"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incs, err := statusFormats[tc.kind].parse(fixture(t, "statusformats/"+tc.fixture), formatInput{now: tc.now, maxAge: 14 * day})
			if err != nil {
				t.Fatal(err)
			}
			if got := describeFeed(incs); got != tc.want {
				t.Errorf("\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}

// A link shared by items of three or more titles is an index page, not an
// incident; items without times are ordered by their place in the feed.
func TestGenericFeedSharedLinkAndMissingTimes(t *testing.T) {
	items := []feedItem{
		{ID: "4", Title: "Resolved: Search slow", Link: "https://status.example.org/history"},
		{ID: "3", Title: "Investigating: Search slow", Link: "https://status.example.org/history"},
		{ID: "2", Title: "Investigating: Login errors", Link: "https://status.example.org/history"},
		{ID: "1", Title: "Investigating: Push delays", Link: "https://status.example.org/history"},
	}
	got := describeFeed(genericFeed(items, formatInput{now: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}))
	want := "title:|push delays@-|Push delays|investigating|-|open||investigating\n" +
		"title:|login errors@-|Login errors|investigating|-|open||investigating\n" +
		"title:|search slow@-|Search slow|resolved|-|resolved -||investigating>resolved"
	if got != want {
		t.Errorf("\n got  %s\n want %s", got, want)
	}
	// Two titles on one link: the link names the incident.
	got = describeFeed(genericFeed(items[:3], formatInput{}))
	if !strings.HasPrefix(got, "link:https://status.example.org/history@-|Login errors|") || strings.Count(got, "\n") != 0 {
		t.Errorf("link thread: %s", got)
	}
}

type feedFixtureItem struct {
	title, guid, category string
	at                    time.Time
}

func feedFixture(items ...feedFixtureItem) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>Example Hosting status</title><link>https://status.example-hosting.net/</link>`)
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		b.WriteString("<item><title>" + it.title + "</title><link>https://status.example-hosting.net/</link><guid isPermaLink=\"false\">" + it.guid +
			"</guid><category>" + it.category + "</category><pubDate>" + it.at.Format(time.RFC1123Z) + "</pubDate></item>")
	}
	b.WriteString("</channel></rss>")
	return []byte(b.String())
}

func TestGenericFeedSync(t *testing.T) {
	pool := testdb.Postgres(t)
	at := func(hm string) time.Time {
		t, _ := time.Parse("2006-01-02 15:04", "2026-12-03 "+hm)
		return t
	}
	storage1 := feedFixtureItem{"Investigating: Object storage errors", "u1", "Object Storage", at("10:55")}
	storage2 := feedFixtureItem{"Update: Object storage errors", "u2", "Object Storage", at("11:40")}
	storage3 := feedFixtureItem{"Resolved: Object storage errors", "u3", "Object Storage", at("11:50")}
	storage4 := feedFixtureItem{"Investigating: Object storage errors", "u4", "Object Storage", at("12:30")}
	network := feedFixtureItem{"Investigating: Packet loss in FSN1", "p1", "Network", at("11:00")}

	srv := newStaticServer(t, map[string][]byte{"/feed.rss": feedFixture(storage1, network)})
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url, status_page_url) VALUES
		('018f0000-0000-7000-8000-0000000000e1','host','Host','rss', $1||'/feed.rss', '')`, srv.URL)
	c := StatusPages{}
	sc, rec := syncContext(t, pool, c, map[string]any{"feed_vanish_minutes": 60}, nil)
	ctx := context.Background()
	sync := func(step string) {
		t.Helper()
		if _, err := c.Sync(ctx, sc); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}
	rows := func() string {
		return queryOne[string](t, pool, `SELECT coalesce(string_agg(external_id||'|'||status||'|'||to_char(started_at AT TIME ZONE 'UTC','HH24:MI')||'|'||
				coalesce(to_char(resolved_at AT TIME ZONE 'UTC','HH24:MI'),'-')||'|'||coalesce(raw->>'resolved_inferred','')||'|'||
				coalesce(jsonb_array_length(raw->'updates'),0)||'|'||(raw ? 'missing_since'), E'\n' ORDER BY started_at, external_id), '')
			FROM external_status_events`)
	}
	check := func(step, want string) {
		t.Helper()
		if got := rows(); got != want {
			t.Errorf("%s\n got  %s\n want %s", step, got, want)
		}
	}
	storageID := "title:Object Storage|object storage errors@1796295300"
	networkID := "title:Network|packet loss in fsn1@1796295600"

	sync("first")
	check("first", storageID+"|investigating|10:55|-||1|false\n"+networkID+"|investigating|11:00|-||1|false")
	if got := queryOne[string](t, pool, `SELECT raw->>'thread'||' '||(raw->'updates'->0->>'id')||' '||(raw->'updates'->0->>'status')
		FROM external_status_events WHERE external_id = $1`, storageID); got != "title:Object Storage|object storage errors u1 investigating" {
		t.Errorf("thread and update: %s", got)
	}

	// An update joins the incident.
	srv.set("/feed.rss", feedFixture(storage1, network, storage2))
	sync("update")
	check("update", storageID+"|update|10:55|-||2|false\n"+networkID+"|investigating|11:00|-||1|false")

	// The first item drops out of the feed and the incident is resolved: the
	// open row of the thread takes the resolution, its start stays.
	srv.set("/feed.rss", feedFixture(network, storage2, storage3))
	sync("resolved")
	check("resolved", storageID+"|resolved|10:55|11:50||2|false\n"+networkID+"|investigating|11:00|-||1|false")

	// The incident is back later: a new incident of the same thread. The
	// network item is gone from the feed: it stays open for the grace time.
	srv.set("/feed.rss", feedFixture(storage2, storage3, storage4))
	sync("reopened")
	check("reopened", storageID+"|resolved|10:55|11:50||2|false\n"+networkID+"|investigating|11:00|-||1|true\n"+
		"title:Object Storage|object storage errors@1796301000|investigating|12:30|-||1|false")

	// Listed again, the item is no longer missing.
	rec.clock.Advance(10 * time.Minute)
	srv.set("/feed.rss", feedFixture(network, storage2, storage3, storage4))
	sync("listed again")
	check("listed again", storageID+"|resolved|10:55|11:50||2|false\n"+networkID+"|investigating|11:00|-||1|false\n"+
		"title:Object Storage|object storage errors@1796301000|investigating|12:30|-||1|false")

	// Gone again: the grace starts anew and runs out on unchanged polls.
	srv.set("/feed.rss", feedFixture(storage2, storage3, storage4))
	sync("gone")
	missing := networkID + "|investigating|11:00|-||1|true"
	rec.clock.Advance(59 * time.Minute)
	sync("within grace")
	check("within grace", storageID+"|resolved|10:55|11:50||2|false\n"+missing+"\n"+
		"title:Object Storage|object storage errors@1796301000|investigating|12:30|-||1|false")
	rec.clock.Advance(time.Minute)
	sync("grace over")
	check("grace over", storageID+"|resolved|10:55|11:50||2|false\n"+networkID+"|resolved|11:00|13:10|true|1|true\n"+
		"title:Object Storage|object storage errors@1796301000|investigating|12:30|-||1|false")
}

// A row written before feeds were grouped (id = guid of the item, no thread)
// is taken over by the incident with that item.
func TestGenericFeedTakesOverOldRows(t *testing.T) {
	pool := testdb.Postgres(t)
	item := feedFixtureItem{"Investigating: Packet loss in FSN1", "p1", "Network", time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC)}
	srv := newStaticServer(t, map[string][]byte{"/feed.rss": feedFixture(item,
		feedFixtureItem{"Resolved: Packet loss in FSN1", "p2", "Network", time.Date(2026, 12, 3, 11, 30, 0, 0, time.UTC)})})
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url, status_page_url) VALUES
		('018f0000-0000-7000-8000-0000000000e2','host','Host','rss', $1||'/feed.rss', '')`, srv.URL)
	mustExec(t, pool, `INSERT INTO external_status_events (id, provider_id, external_id, title, status, impact, url, started_at, updated_at, raw)
		VALUES ('018f0000-0000-7000-8000-0000000000f1','018f0000-0000-7000-8000-0000000000e2','p1','Investigating: Packet loss in FSN1','open','',
		'https://status.example-hosting.net/','2026-12-03T11:00:00Z','2026-12-03T11:00:00Z','{"format":"rss"}')`)
	c := StatusPages{}
	sc, _ := syncContext(t, pool, c, nil, nil)
	if _, err := c.Sync(context.Background(), sc); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT string_agg(external_id||'|'||status||'|'||(raw->>'thread'), E'\n') FROM external_status_events`); got != "p1|resolved|title:Network|packet loss in fsn1" {
		t.Errorf("got %s", got)
	}
}
