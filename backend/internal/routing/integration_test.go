package routing

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type fakePublisher struct {
	mu       sync.Mutex
	subjects []string
	events   []RoutingEvent
}

func (p *fakePublisher) Publish(_ context.Context, subject string, v any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subjects = append(p.subjects, subject)
	if ev, ok := v.(RoutingEvent); ok {
		p.events = append(p.events, ev)
	}
	return nil
}

func (p *fakePublisher) firstSubject() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.subjects) == 0 {
		return ""
	}
	return p.subjects[0]
}

func (p *fakePublisher) snapshot() []RoutingEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]RoutingEvent(nil), p.events...)
}

// fakeRIPEstatAndVRPs serves the two RIPEstat data calls from the captured
// fixtures and the VRP export as CSV.
func fakeRIPEstatAndVRPs(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resource := r.URL.Query().Get("resource")
		switch {
		case r.URL.Path == "/vrps.csv":
			_, _ = w.Write(fixtureBytes(t, "vrps.csv"))
		case strings.HasPrefix(r.URL.Path, "/data/network-info/"):
			switch resource {
			case "1.1.1.1":
				_, _ = w.Write([]byte(`{"status":"ok","data":{"asns":["13335"],"prefix":"1.1.1.0/24"}}`))
			case "9.9.9.9":
				_, _ = w.Write([]byte(`{"status":"ok","data":{"asns":["19281"],"prefix":"9.9.9.0/24"}}`))
			default:
				_, _ = w.Write([]byte(`{"status":"ok","data":{"asns":[],"prefix":""}}`))
			}
		case strings.HasPrefix(r.URL.Path, "/data/looking-glass/"):
			if resource == "193.0.0.0/21" {
				_, _ = w.Write(fixtureBytes(t, "ripestat_looking_glass.json"))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","data":{"rrcs":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestIntegrationEventsStatsAndAnomalies runs the whole service against
// PostgreSQL and ClickHouse: the watchlist is built from a node and two
// targets, events from the fake RIS Live server end up in routing_events,
// routing_stats_1m counts every event exactly once, a hijack-like origin
// change becomes one anomaly and one routing_notable row, and a second
// process closes the anomaly when the origin is gone.
func TestIntegrationEventsStatsAndAnomalies(t *testing.T) {
	pg := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	ctx := context.Background()
	ext := fakeRIPEstatAndVRPs(t)
	ris := newFakeRIS(t)
	pub := &fakePublisher{}

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pg.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", strings.Fields(sql)[0]+" "+strings.Fields(sql)[2], err)
		}
	}
	hostTarget := uuid.New()
	exec(`INSERT INTO autonomous_systems (asn, name, org_name) VALUES
	        (3333, 'RIPE-NCC-AS', 'Reseaux IP Europeens Network Coordination Centre (RIPE NCC)'),
	        (64500, 'EXAMPLE-NET', 'Example Carrier Ltd')`)
	exec(`INSERT INTO nodes (id, name, public_id, status, asn, prefix_v4, prefix_v6) VALUES
	        (gen_random_uuid(), 'NL-AMS-DC-001', 'n-7f3a', 'online', 3333, '193.0.0.0/21', '2001:67c:2e8::/48'),
	        (gen_random_uuid(), 'NL-AMS-DC-002', 'n-7f3b', 'retired', 64999, '185.5.5.0/24', NULL)`)
	exec(`INSERT INTO targets (id, slug, name, category, host, status, enabled) VALUES
	        (gen_random_uuid(), 'cloudflare-dns', 'Cloudflare DNS', 'dns_resolver', '1.1.1.1', 'approved', true),
	        ($1, 'quad9', 'Quad9', 'dns_resolver', 'dns.quad9.net', 'approved', true),
	        (gen_random_uuid(), 'pending-one', 'Not approved', 'service', '4.4.4.4', 'pending_review', true)`, hostTarget)
	exec(`INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin) VALUES
	        (gen_random_uuid(), '8.8.8.0/24', '{15169}', 'Google Public DNS', 'manual'),
	        (gen_random_uuid(), '185.1.2.0/24', '{64999}', 'left over', 'auto')`)
	// The host-name target was measured at 9.9.9.9.
	if err := ch.Exec(ctx, fmt.Sprintf(`INSERT INTO measurements (target_id, resolved_ip, started_at) VALUES ('%s', '9.9.9.9', now())`, hostTarget)); err != nil {
		t.Fatalf("insert measurement: %v", err)
	}

	opt := testOptions(ris)
	opt.BrandName, opt.SiteURL = "NetPulse", "https://observatory.example.org"
	opt.RISClient = ""
	opt.RIPEstatURL = ext.URL
	opt.RPKIURL = ext.URL + "/vrps.csv"
	opt.RPKIMinVRPs = 100
	opt.RISRawRowsPerSec = 5
	opt.AggFlushInterval = 100 * time.Millisecond
	s := startService(t, Deps{Postgres: pg, ClickHouse: ch, Options: opt, Publisher: pub})

	// --- Watchlist --------------------------------------------------------
	waitUntil(t, 20*time.Second, "the watchlist", func() bool {
		st := s.Status()
		return st.WatchedPrefixes == 5 && st.Watchlist.Seeded == 5 && st.Watchlist.AutoComplete
	})
	type watchRow struct{ origin, label, entityType, origins string }
	rows, err := pg.Query(ctx, `SELECT prefix::text, origin, label, entity_type, expected_origins::text FROM routing_watchlist ORDER BY prefix`)
	if err != nil {
		t.Fatal(err)
	}
	watchlist := map[string]watchRow{}
	for rows.Next() {
		var p string
		var w watchRow
		if err := rows.Scan(&p, &w.origin, &w.label, &w.entityType, &w.origins); err != nil {
			t.Fatal(err)
		}
		watchlist[p] = w
	}
	rows.Close()
	wantWatch := map[string]watchRow{
		"193.0.0.0/21":      {"auto", "Node NL-AMS-DC-001", "node", "{3333}"},
		"2001:67c:2e8::/48": {"auto", "Node NL-AMS-DC-001", "node", "{3333}"},
		"1.1.1.0/24":        {"auto", "Cloudflare DNS", "target", "{13335}"},
		"9.9.9.0/24":        {"auto", "Quad9", "target", "{19281}"},
		"8.8.8.0/24":        {"manual", "Google Public DNS", "", "{15169}"},
	}
	if len(watchlist) != len(wantWatch) {
		t.Errorf("watchlist has %d rows: %v", len(watchlist), watchlist)
	}
	for p, w := range wantWatch {
		if watchlist[p] != w {
			t.Errorf("watchlist %s: %+v, want %+v", p, watchlist[p], w)
		}
	}

	conn := ris.conn(0)
	waitUntil(t, 5*time.Second, "subscriptions", func() bool { return len(conn.subscribed()) == 9 })
	if conn.client != "netpulse-observatory.example.org" {
		t.Errorf("client id %q", conn.client)
	}
	// The RIB snapshot of 193.0.0.0/21 holds twelve routes.
	waitUntil(t, 5*time.Second, "the RIB snapshot", func() bool { return s.Status().State.SeededRoutes == 12 })
	waitUntil(t, 5*time.Second, "the VRP set", func() bool { return s.Status().RPKI.State == "ok" })

	// --- Events -----------------------------------------------------------
	at := time.Now().UTC().Add(-2 * time.Minute)
	send := func(raw string) {
		t.Helper()
		if err := conn.send(raw); err != nil {
			t.Fatal(err)
		}
	}
	// Global tier: 40 UPDATEs of rrc00 with five prefixes each, then ten of
	// those prefixes withdrawn. 210 events, far above the budget of 5 raw
	// rows per second.
	for m := 0; m < 40; m++ {
		var prefixes []string
		for p := 0; p < 5; p++ {
			prefixes = append(prefixes, fmt.Sprintf("198.%d.%d.0/24", 20+m, p))
		}
		send(risUpdate("rrc00", m%8, at, []uint32{3356, 64496}, prefixes, nil))
	}
	for m := 0; m < 10; m++ {
		send(risUpdate("rrc00", m%8, at, nil, nil, []string{fmt.Sprintf("198.%d.0.0/24", 20+m)}))
	}
	// Watch tier: the node's prefix from its own AS at eight peers of two
	// collectors, one of them outside the global tier.
	for i := 0; i < 4; i++ {
		send(risUpdate("rrc00", 100+i, at, []uint32{3356, 3333}, []string{"193.0.0.0/21"}, nil))
		send(risUpdate("rrc01", 200+i, at, []uint32{1299, 3333}, []string{"193.0.0.0/21"}, nil))
	}
	// Then AS64500 originates it, seen by six peers on three collectors.
	for i := 0; i < 2; i++ {
		send(risUpdate("rrc00", 300+i, at, []uint32{174, 64500}, []string{"193.0.0.0/21"}, nil))
		send(risUpdate("rrc01", 400+i, at, []uint32{174, 64500}, []string{"193.0.0.0/21"}, nil))
		send(risUpdate("rrc03", 500+i, at, []uint32{174, 64500}, []string{"193.0.0.0/21"}, nil))
	}
	const globalEvents, watchedEvents = 210, 14
	waitUntil(t, 10*time.Second, "all events classified", func() bool {
		st := s.Status()
		return st.Events.Global == globalEvents && st.Events.Watched == watchedEvents
	})

	// --- Anomaly, notable row, published event ------------------------------
	fp := "bgp_origin_change|193.0.0.0/21|64500"
	var (
		anomalies             int
		kind, severity, state string
		scopeType, scopeID    string
		asns                  int
		summary, watchLabel   string
		relation              string
	)
	waitUntil(t, 15*time.Second, "the anomaly", func() bool {
		_ = pg.QueryRow(ctx, `SELECT count(*) FROM anomalies WHERE fingerprint = $1`, fp).Scan(&anomalies)
		return anomalies == 1
	})
	err = pg.QueryRow(ctx, `
		SELECT kind, severity, status, scope_type, scope_id, asns_affected,
		       details->>'summary', details->'watch'->>'label', COALESCE(details->>'relation', '')
		  FROM anomalies WHERE fingerprint = $1`, fp).
		Scan(&kind, &severity, &state, &scopeType, &scopeID, &asns, &summary, &watchLabel, &relation)
	if err != nil {
		t.Fatal(err)
	}
	if kind != "bgp_origin_change" || severity != "major" || state != "open" || scopeType != "prefix" || scopeID != "193.0.0.0/21" {
		t.Errorf("anomaly: kind %s severity %s status %s scope %s/%s", kind, severity, state, scopeType, scopeID)
	}
	if asns < 3 || watchLabel != "Node NL-AMS-DC-001" || relation != "" {
		t.Errorf("anomaly: %d peer networks, watch label %q, relation %q", asns, watchLabel, relation)
	}
	wantSummary := "AS64500 started originating 193.0.0.0/21, previously AS3333; seen by 5 peers on 3 collectors; RPKI: invalid (origin not authorised by the covering ROA)"
	if summary != wantSummary {
		t.Errorf("summary\n got %q\nwant %q", summary, wantSummary)
	}

	countNotable := func() (n uint64) {
		if err := ch.QueryRow(ctx, `SELECT count() FROM routing_notable`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitUntil(t, 10*time.Second, "the routing_notable row", func() bool { return countNotable() == 1 })
	var (
		nKind, nPrefix, nRPKI, nSeverity, nSummary, nDetails string
		nVersion                                             uint8
		nOrigin, nPrevious                                   uint32
		nPath                                                []uint32
		nCollectors                                          []string
		nPeers                                               uint16
	)
	err = ch.QueryRow(ctx, `SELECT kind, prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen, rpki, severity, summary, details FROM routing_notable`).
		Scan(&nKind, &nPrefix, &nVersion, &nOrigin, &nPrevious, &nPath, &nCollectors, &nPeers, &nRPKI, &nSeverity, &nSummary, &nDetails)
	if err != nil {
		t.Fatal(err)
	}
	if nKind != "origin_change" || nPrefix != "193.0.0.0/21" || nVersion != 4 || nOrigin != 64500 || nPrevious != 3333 ||
		nPeers != 5 || nRPKI != "invalid" || nSeverity != "major" || nSummary != wantSummary {
		t.Errorf("routing_notable: %s %s v%d origin %d previous %d peers %d rpki %s severity %s\n%s", nKind, nPrefix, nVersion, nOrigin, nPrevious, nPeers, nRPKI, nSeverity, nSummary)
	}
	if len(nPath) != 3 || nPath[2] != 64500 || strings.Join(nCollectors, ",") != "rrc00,rrc01,rrc03" {
		t.Errorf("routing_notable: path %v, collectors %v", nPath, nCollectors)
	}
	if !strings.Contains(nDetails, `"suspected":true`) || !strings.Contains(nDetails, `"entity_type":"node"`) {
		t.Errorf("details %s", nDetails)
	}

	waitUntil(t, 5*time.Second, "the published event", func() bool { return len(pub.snapshot()) == 1 })
	ev := pub.snapshot()[0]
	if pub.firstSubject() != "np.events.routing" || ev.Kind != "origin_change" || ev.Prefix == nil || *ev.Prefix != "193.0.0.0/21" ||
		ev.OriginASN == nil || *ev.OriginASN != 64500 || ev.OriginName == nil || *ev.OriginName != "EXAMPLE-NET" ||
		ev.PreviousOriginASN == nil || *ev.PreviousOriginASN != 3333 || !ev.Suspected || ev.RPKI != RPKIInvalid ||
		ev.Severity != SeverityMajor || ev.PeersSeen != 5 || ev.Country != nil || ev.Fingerprint != fp {
		t.Errorf("published event %s", mustJSON(ev))
	}

	// --- routing_events ---------------------------------------------------
	var watchedRows, globalRows uint64
	waitUntil(t, 10*time.Second, "the raw rows", func() bool {
		if err := ch.QueryRow(ctx, `SELECT countIf(watched = 1), countIf(watched = 0) FROM routing_events`).Scan(&watchedRows, &globalRows); err != nil {
			t.Fatal(err)
		}
		st := s.Status()
		return watchedRows == watchedEvents && st.Writer.BufferedGlobal == 0 && globalRows == st.Writer.RowsGlobal && globalRows > 0
	})
	st := s.Status()
	// Raw rows of the global tier are limited by the budget, everything else
	// was counted only.
	if globalRows >= 60 || globalRows+st.Drops.GlobalOverBudget != globalEvents {
		t.Errorf("global tier: %d raw rows, %d over budget, %d events", globalRows, st.Drops.GlobalOverBudget, globalEvents)
	}
	var (
		source, collector, peerIPs, typ, nextHop, rpki string
		peerAS, origin                                 uint32
		path                                           []uint32
		communities                                    []string
		pathLen, prefixLen, version, watched, asSet    uint8
		eventAt                                        time.Time
	)
	err = ch.QueryRow(ctx, `
		SELECT at, source, collector, peer_asn, peer_ip, type, prefix_len, ip_version, origin_asn, as_path, as_path_len,
		       communities, next_hop, rpki, watched, as_set
		  FROM routing_events WHERE prefix = '193.0.0.0/21' AND origin_asn = 64500 AND collector = 'rrc03' ORDER BY peer_asn LIMIT 1`).
		Scan(&eventAt, &source, &collector, &peerAS, &peerIPs, &typ, &prefixLen, &version, &origin, &path, &pathLen, &communities, &nextHop, &rpki, &watched, &asSet)
	if err != nil {
		t.Fatal(err)
	}
	if source != "ris_live" || peerAS != peerASN(500) || peerIPs != peerIP("rrc03", 500).String() || typ != "announcement" ||
		prefixLen != 21 || version != 4 || fmt.Sprint(path) != fmt.Sprintf("[%d 174 64500]", peerASN(500)) || pathLen != 3 ||
		fmt.Sprint(communities) != "[3356:100]" || nextHop != peerIPs || rpki != "invalid" || watched != 1 || asSet != 0 {
		t.Errorf("routing_events row: %s %d %s %s /%d v%d %v len %d %v %s %s watched=%d as_set=%d",
			source, peerAS, peerIPs, typ, prefixLen, version, path, pathLen, communities, nextHop, rpki, watched, asSet)
	}
	if d := eventAt.Sub(at); d < -time.Millisecond || d > time.Millisecond {
		t.Errorf("event time %s, sent %s", eventAt, at)
	}
	var validRows uint64
	if err := ch.QueryRow(ctx, `SELECT count() FROM routing_events WHERE prefix = '193.0.0.0/21' AND origin_asn = 3333 AND rpki = 'valid'`).Scan(&validRows); err != nil || validRows != 8 {
		t.Errorf("valid rows of the expected origin: %d (%v)", validRows, err)
	}

	// --- routing_stats_1m -------------------------------------------------
	// Raw rows arrive through the materialized view of 0001, the events
	// that were only counted through routing_stats_in. Together they count
	// every event once.
	var ann, wd, prefixes, peers uint64
	waitUntil(t, 15*time.Second, "routing_stats_1m to hold every event", func() bool {
		if err := ch.QueryRow(ctx, `SELECT sum(announcements), sum(withdrawals) FROM routing_stats_1m`).Scan(&ann, &wd); err != nil {
			t.Fatal(err)
		}
		return ann+wd == globalEvents+watchedEvents
	})
	if ann != 200+watchedEvents || wd != 10 {
		t.Errorf("routing_stats_1m: %d announcements, %d withdrawals", ann, wd)
	}
	err = ch.QueryRow(ctx, `
		SELECT sum(announcements) + sum(withdrawals), uniqMerge(prefixes), uniqMerge(peers)
		  FROM routing_stats_1m WHERE collector = 'rrc00' AND ip_version = 4`).Scan(&ann, &prefixes, &peers)
	if err != nil {
		t.Fatal(err)
	}
	// rrc00: 210 global events and 6 of the watched prefix; 200 distinct
	// global prefixes plus the watched one; 8 + 4 + 2 peer networks.
	if ann != 216 || prefixes != 201 || peers != 14 {
		t.Errorf("rrc00: %d events, %d prefixes, %d peers", ann, prefixes, peers)
	}
	st = s.Status()
	if st.Writer.AggregateEvents != st.Drops.GlobalOverBudget || st.Drops.AggregateLost != 0 || st.Writer.Errors != 0 {
		t.Errorf("writer %+v drops %+v", st.Writer, st.Drops)
	}

	// --- Deduplication ----------------------------------------------------
	// The same finding again (as after a restart with the origin still in
	// place) updates the open anomaly and writes no second row.
	again := Notable{
		At: time.Now(), Kind: KindOriginChange, AnomalyKind: AnomalyOriginChange, Prefix: netip.MustParsePrefix("193.0.0.0/21"),
		OriginASN: 64500, PreviousOriginASN: 3333, PeersSeen: 9, PeerASNs: 9, RPKI: RPKIInvalid, Severity: SeverityMajor,
		Summary: "repeated", Details: map[string]any{"suspected": true}, Fingerprint: fp, ScopeType: "prefix", ScopeID: "193.0.0.0/21", Record: true,
	}
	s.sink.submit(again)
	waitUntil(t, 10*time.Second, "the repeated finding", func() bool { return s.Status().Findings.AnomaliesRepeated == 1 })
	if err := pg.QueryRow(ctx, `SELECT count(*), max(asns_affected) FROM anomalies WHERE fingerprint = $1`, fp).Scan(&anomalies, &asns); err != nil || anomalies != 1 || asns != 9 {
		t.Errorf("after a repeated finding: %d anomalies, %d peer networks (%v)", anomalies, asns, err)
	}
	if n := countNotable(); n != 1 || len(pub.snapshot()) != 1 {
		t.Errorf("after a repeated finding: %d notable rows, %d published events", n, len(pub.snapshot()))
	}
	// A higher severity is an escalation: same anomaly, new row.
	again.Severity, again.Summary = SeverityCritical, "escalated"
	s.sink.submit(again)
	waitUntil(t, 10*time.Second, "the escalation", func() bool { return countNotable() == 2 })
	if err := pg.QueryRow(ctx, `SELECT count(*), max(severity) FROM anomalies WHERE fingerprint = $1`, fp).Scan(&anomalies, &severity); err != nil || anomalies != 1 || severity != "critical" {
		t.Errorf("after the escalation: %d anomalies, severity %s (%v)", anomalies, severity, err)
	}
	if evs := pub.snapshot(); len(evs) != 2 || !evs[1].Escalated {
		t.Errorf("published after escalation: %s", mustJSON(evs))
	}
	// The counter rises after Send returns, so the row can be visible first.
	waitUntil(t, 10*time.Second, "the row counter", func() bool { return s.Status().Findings.NotableRows == 2 })
	if st := s.Status(); st.Findings.AnomaliesOpened != 1 || st.Findings.NotableRows != 2 || st.Findings.PostgresErrors != 0 || st.Findings.ClickHouseErrors != 0 {
		t.Errorf("findings %+v", st.Findings)
	}

	// --- external_sources -------------------------------------------------
	var health, lastError, license string
	var enabled bool
	var lastSuccess *time.Time
	waitUntil(t, 5*time.Second, "source health", func() bool {
		err := pg.QueryRow(ctx, `SELECT health FROM external_sources WHERE id = 'rpki'`).Scan(&health)
		return err == nil && health == "ok"
	})
	err = pg.QueryRow(ctx, `SELECT health, last_error, license, enabled, last_success_at FROM external_sources WHERE id = 'ris_live'`).
		Scan(&health, &lastError, &license, &enabled, &lastSuccess)
	if err != nil || health != "ok" || lastError != "" || !enabled || lastSuccess == nil || !strings.Contains(license, "RIS Commercial Use") {
		t.Errorf("ris_live source: health %q error %q license %q enabled %v last success %v (%v)", health, lastError, license, enabled, lastSuccess, err)
	}

	// --- Restart ----------------------------------------------------------
	// A new process finds the open anomaly. The origin is no longer
	// announced (the snapshot shows AS3333 only), so the finding is closed
	// by the normal rule after routing_origin_clear_after.
	s.stop()
	if n := countNotable(); n != 2 {
		t.Errorf("%d notable rows after shutdown", n)
	}
	opt.Detect.OriginClearAfter = time.Second
	opt.Warmup = 500 * time.Millisecond
	s2 := startService(t, Deps{Postgres: pg, ClickHouse: ch, Options: opt, Publisher: pub})
	var closedAt *time.Time
	var closedSummary string
	waitUntil(t, 30*time.Second, "the anomaly to be closed by the second process", func() bool {
		err := pg.QueryRow(ctx, `SELECT status, closed_at, COALESCE(details->>'closed_summary', '') FROM anomalies WHERE fingerprint = $1`, fp).
			Scan(&state, &closedAt, &closedSummary)
		return err == nil && state == "closed"
	})
	if closedAt == nil || closedSummary == "" {
		t.Errorf("closed anomaly: closed_at %v, summary %q", closedAt, closedSummary)
	}
	if st := s2.Status(); st.Findings.AnomaliesClosed != 1 || st.Findings.AnomaliesOpened != 0 {
		t.Errorf("second process: %+v", st.Findings)
	}
	// Closing an origin change writes no notable row.
	if n := countNotable(); n != 2 {
		t.Errorf("%d notable rows after the resolution", n)
	}
}

// TestIntegrationAutoWatchlistKeepsRowsOnIncompleteRun checks the one rule
// that protects the watchlist from a failing lookup service.
func TestIntegrationAutoWatchlistKeepsRowsOnIncompleteRun(t *testing.T) {
	pg := testdb.Postgres(t)
	ctx := context.Background()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer down.Close()

	if _, err := pg.Exec(ctx, `INSERT INTO targets (id, slug, name, category, host, status) VALUES
		(gen_random_uuid(), 'cloudflare-dns', 'Cloudflare DNS', 'dns_resolver', '1.1.1.1', 'approved')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(ctx, `INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin, entity_type) VALUES
		(gen_random_uuid(), '1.1.1.0/24', '{13335}', 'Cloudflare DNS', 'auto', 'target'),
		(gen_random_uuid(), '8.8.8.0/24', '{15169}', 'Google Public DNS', 'manual', '')`); err != nil {
		t.Fatal(err)
	}
	opt := testOptions(nil)
	opt.RIPEstatURL = down.URL
	opt.Seed = false
	s, err := New(Deps{Postgres: pg, Options: opt, Log: testLogger()})
	if err != nil {
		t.Fatal(err)
	}
	// The lookup fails: the pass is incomplete, the row stays.
	if err := s.RefreshWatchlist(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if st := s.Status(); st.Watchlist.AutoComplete || st.WatchedPrefixes != 2 || st.Watchlist.PrefixLookups != 1 {
		t.Errorf("status %+v, %d watched", st.Watchlist, st.WatchedPrefixes)
	}

	// The target is disabled. Now the pass is complete and the automatic
	// row goes; the manual row stays.
	if _, err := pg.Exec(ctx, `UPDATE targets SET enabled = false`); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshWatchlist(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	var left string
	if err := pg.QueryRow(ctx, `SELECT string_agg(prefix::text || ' ' || origin, ',') FROM routing_watchlist`).Scan(&left); err != nil || left != "8.8.8.0/24 manual" {
		t.Errorf("watchlist after a complete pass: %q (%v)", left, err)
	}
	if st := s.Status(); !st.Watchlist.AutoComplete || st.WatchedPrefixes != 1 {
		t.Errorf("status %+v, %d watched", st.Watchlist, st.WatchedPrefixes)
	}

	// Detector thresholds from system_settings reach the engine.
	if _, err := pg.Exec(ctx, `INSERT INTO system_settings (key, value) VALUES ('routing.detectors', '{"routing_origin_min_peers": 9, "routing_origin_window": "20m"}')`); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshWatchlist(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	// Run was never called, so the control functions are still queued.
	for len(s.ctl) > 0 {
		(<-s.ctl)(s.engine, time.Now())
	}
	if s.engine.opt.OriginMinPeers != 9 || s.engine.opt.OriginWindow != 20*time.Minute || s.engine.opt.OriginMinCollectors != 2 {
		t.Errorf("detector options %+v", s.engine.opt)
	}
}
