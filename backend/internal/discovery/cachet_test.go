package discovery

// Fixtures cachet-v2-incidents.json and cachet-v3-incidents.json in
// testdata/statusformats, origin in SOURCE.txt there.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// cachetV2Open is the real Cachet 2 list with its newest incident still
// open (latest update "identified").
func cachetV2Open(t *testing.T) []byte {
	return []byte(strings.Replace(string(fixture(t, "statusformats/cachet-v2-incidents.json")), `"latest_status": 4`, `"latest_status": 2`, 1))
}

func TestCachetParsers(t *testing.T) {
	saoPaulo, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Skip("no time zone database:", err)
	}
	v2 := fixture(t, "statusformats/cachet-v2-incidents.json")
	v3 := fixture(t, "statusformats/cachet-v3-incidents.json")
	const (
		t2366 = "2366|Indisponibilidade de PIX - Fibras ópticas / PIX unavailability - Optic fibers"
		t2365 = "2365|Indisponibilidade na matriz de comutação / Unavailability in the peering fabric"
		t2364 = "2364|Indisponibilidade de PIX - falha elétrica / PIX unavailability - electrical failure"
		g3    = "https://v3.cachethq.io/incidents/f01c674d-8a6e-4ea6-9a1a-f328d59671ef"
		g2    = "https://v3.cachethq.io/incidents/5dc61200-ea36-4396-9594-d98f882f538a"
		g1    = "https://v3.cachethq.io/incidents/5285ec24-4373-454b-a982-3c485e19e7e5"
	)
	for _, tc := range []struct {
		name, kind, url string
		body            []byte
		loc             *time.Location
		want            string
	}{
		{"cachet 2 with zone (real ix.br)", KindCachet, "https://status.ix.br/api/v1/incidents", v2, saoPaulo,
			t2366 + "|fixed||https://status.ix.br/incidents/2366|2026-11-26T07:08:42Z|resolved 2026-11-26T20:44:48Z|\n" +
				t2365 + "|fixed||https://status.ix.br/incidents/2365|2026-11-25T06:25:00Z|resolved 2026-11-26T06:42:21Z|\n" +
				t2364 + "|fixed||https://status.ix.br/incidents/2364|2026-11-22T21:45:00Z|resolved 2026-11-23T10:43:23Z|"},
		// Without a zone the times without offset are not trusted.
		{"cachet 2 without zone (real ix.br)", KindCachet, "https://status.ix.br", v2, nil,
			t2366 + "|fixed||https://status.ix.br/incidents/2366|-|resolved -|\n" +
				t2365 + "|fixed||https://status.ix.br/incidents/2365|-|resolved -|\n" +
				t2364 + "|fixed||https://status.ix.br/incidents/2364|-|resolved -|"},
		{"cachet 2 open", KindCachet, "https://status.ix.br", cachetV2Open(t), saoPaulo,
			t2366 + "|identified||https://status.ix.br/incidents/2366|2026-11-26T07:08:42Z|open|\n" +
				t2365 + "|fixed||https://status.ix.br/incidents/2365|2026-11-25T06:25:00Z|resolved 2026-11-26T06:42:21Z|\n" +
				t2364 + "|fixed||https://status.ix.br/incidents/2364|2026-11-22T21:45:00Z|resolved 2026-11-23T10:43:23Z|"},
		// Cachet 2 on MySQL may send numbers as strings; state 0 is maintenance.
		{"cachet 2 states as strings", KindCachet, "https://status.example.net",
			[]byte(`{"meta":{},"data":[{"id":"7","name":"Planned work","status":"0"},` +
				`{"id":8,"name":"Packet loss in one site","status":"3","latest_status":null,"occurred_at":"2026-12-03T10:00:00+00:00"}]}`), nil,
			"8|Packet loss in one site|watching||https://status.example.net/incidents/8|2026-12-03T10:00:00Z|open|"},
		{"cachet 3 (real demo)", KindCachetV3, "https://v3.cachethq.io/", v3, nil,
			"3|Documentation Search Unavailable|investigating||" + g3 + "|-|open|Cachet Documentation\n" +
				"2|Documentation Performance Degradation|fixed||" + g2 + "|-|resolved -|Cachet Documentation\n" +
				"1|DNS Provider Outage|fixed||" + g1 + "|-|resolved -|"},
		{"cachet 3 with zone", KindCachetV3, "https://v3.cachethq.io/api/incidents", v3, time.UTC,
			"3|Documentation Search Unavailable|investigating||" + g3 + "|2026-12-04T11:28:24Z|open|Cachet Documentation\n" +
				"2|Documentation Performance Degradation|fixed||" + g2 + "|2026-12-04T11:00:24Z|resolved 2026-12-04T11:00:24Z|Cachet Documentation\n" +
				"1|DNS Provider Outage|fixed||" + g1 + "|2026-12-03T11:30:24Z|resolved 2026-12-03T11:30:24Z|"},
		{"cachet 3 without status", KindCachetV3, "https://status.example.net",
			[]byte(`{"data":[{"id":"5","type":"incidents","attributes":{"name":"Reported problem","status":{"human":null,"value":null}}}]}`), nil,
			"5|Reported problem|reported|||-|open|"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := statusFormats[tc.kind]
			u, err := f.requestURL(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			incs, err := f.parse(tc.body, formatInput{base: pageBase(u), now: time.Now(), maxAge: 14 * 24 * time.Hour, loc: tc.loc})
			if err != nil {
				t.Fatal(err)
			}
			if got := describeIncidents(incs); got != tc.want {
				t.Errorf("\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}

// The two Cachet versions refuse each other's documents with a hint.
func TestCachetVersionMismatch(t *testing.T) {
	in := formatInput{base: "https://x.example", now: time.Now()}
	if _, err := parseCachet(fixture(t, "statusformats/cachet-v3-incidents.json"), in); err == nil || !strings.Contains(err.Error(), KindCachetV3) {
		t.Errorf("cachet 2 parser on a cachet 3 document: %v", err)
	}
	if _, err := parseCachetV3(fixture(t, "statusformats/cachet-v2-incidents.json"), in); err == nil {
		t.Error("cachet 3 parser accepted a cachet 2 document")
	}
}

func TestFormatZone(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://status.ix.br/api/v1/incidents#tz=America/Sao_Paulo", "America/Sao_Paulo"},
		{"https://status.ix.br/api/v1/incidents#tz=UTC", "UTC"},
		{"https://status.ix.br/api/v1/incidents", ""},
		{"https://status.ix.br/#other", ""},
		{"https://status.ix.br/#tz=Mars/Olympus_Mons", "error"},
	} {
		loc, err := formatZone(tc.in)
		got := ""
		switch {
		case err != nil:
			got = "error"
		case loc != nil:
			got = loc.String()
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestCachetSync(t *testing.T) {
	if _, err := time.LoadLocation("America/Sao_Paulo"); err != nil {
		t.Skip("no time zone database:", err)
	}
	pool := testdb.Postgres(t)
	srv := newStaticServer(t, map[string][]byte{
		"/c2/api/v1/incidents": cachetV2Open(t),
		"/c3/api/incidents":    fixture(t, "statusformats/cachet-v3-incidents.json"),
	})
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, status_api_kind, status_api_url, status_page_url) VALUES
		('018f0000-0000-7000-8000-0000000000e1','c2','Cachet 2','cachet', $1||'/c2/api/v1/incidents#tz=America/Sao_Paulo', ''),
		('018f0000-0000-7000-8000-0000000000e2','c3','Cachet 3','cachet_v3', '', $1||'/c3/')`, srv.URL)
	c := StatusPages{}
	sc, _ := syncContext(t, pool, c, nil, nil)
	ctx := context.Background()
	events := func() string {
		return queryOne[string](t, pool, `SELECT string_agg(p.slug::text||'|'||external_id||'|'||status||'|'||
				coalesce(to_char(started_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS'),'')||'|'||coalesce(raw->>'started_inferred','')||'|'||
				coalesce(to_char(resolved_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS'),'')||'|'||coalesce(raw->>'resolved_inferred','')||'|'||(raw->>'format'),
				E'\n' ORDER BY p.slug, external_id)
			FROM external_status_events e JOIN providers p ON p.id = e.provider_id`)
	}
	stats, err := c.Sync(ctx, sc)
	if err != nil || len(stats.Warnings) != 0 {
		t.Fatalf("first sync: %v %v", err, stats.Warnings)
	}
	// Resolved history is not imported. Cachet 3 without a zone: the start is
	// the first observation.
	first := sc.Now().UTC().Format("2006-01-02T15:04:05")
	want := "c2|2366|identified|2026-11-26T07:08:42||||cachet\n" +
		"c3|3|investigating|" + first + "|true|||cachet_v3"
	if got := events(); got != want {
		t.Errorf("first sync\n got  %s\n want %s", got, want)
	}
	srv.mu.Lock()
	queries := strings.Join(srv.queries, " ")
	srv.mu.Unlock()
	if !strings.Contains(queries, "/c2/api/v1/incidents?sort=id&order=desc&per_page=50") ||
		!strings.Contains(queries, "/c3/api/incidents?sort=-id&per_page=50&include=components") {
		t.Errorf("requests %s", queries)
	}

	// Cachet 2 publishes the fix, Cachet 3 stops listing the incident.
	srv.set("/c2/api/v1/incidents", fixture(t, "statusformats/cachet-v2-incidents.json"))
	srv.set("/c3/api/incidents", []byte(`{"data":[],"links":{},"meta":{"current_page":1,"per_page":50}}`))
	if _, err := c.Sync(ctx, sc); err != nil {
		t.Fatal(err)
	}
	now := sc.Now().UTC().Format("2006-01-02T15:04:05")
	want = "c2|2366|resolved|2026-11-26T07:08:42||2026-11-26T20:44:48||cachet\n" +
		"c3|3|resolved|" + first + "|true|" + now + "|true|cachet_v3"
	if got := events(); got != want {
		t.Errorf("second sync\n got  %s\n want %s", got, want)
	}
}
