package publicapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

type fakeScorer struct{}

func (fakeScorer) Score(_ context.Context, r *contract.CoverageReport) error {
	r.Score = 42.5
	r.Components = []contract.CoverageComponent{{Key: "countries", Label: "Countries", Value: 0.3, Weight: 1, Explanation: "test"}}
	r.Gaps.CountriesWithoutNodes = []string{"AU"}
	return nil
}

func TestMountWithoutDependencies(t *testing.T) {
	a := New(Deps{})
	mux := http.NewServeMux()
	a.Mount(mux)
	routes := a.Routes()
	if len(routes) < 29 {
		t.Fatalf("only %d routes mounted", len(routes))
	}
	for _, r := range routes {
		if r.Summary == "" || r.Tag == "" {
			t.Errorf("%s %s: Summary and Tag are required", r.Method, r.Path)
		}
		if r.Method != http.MethodGet || r.Produces == "text/event-stream" || r.Auth != httpx.AuthNone {
			continue
		}
		// Without databases a data route answers 503 or rejects the request.
		// It never panics and never invents an answer.
		target := pathParam.ReplaceAllString(r.Path, "x")
		rec := request(mux, target)
		switch {
		case strings.HasSuffix(r.Path, "/openapi.json"):
			if rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		case rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusBadRequest:
			t.Errorf("GET %s without databases = %d, want 503 or 400: %s", target, rec.Code, rec.Body.String())
		}
	}
	if rec := request(mux, path("/countries/DE")); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET /countries/DE without databases = %d, want 503", rec.Code)
	}
}

func TestPublicAPI(t *testing.T) {
	e := newTestEnv(t)
	tests := []struct {
		name string
		fn   func(*testing.T, *env)
	}{
		{"PrivacyScan", testPrivacyScan},
		{"SmallGroups", testSmallGroups},
		{"Cells", testCells},
		{"MetaAndOverview", testMetaAndOverview},
		{"PlatformVersusObserved", testPlatformVersusObserved},
		{"InsufficientAndUnknown", testInsufficientAndUnknown},
		{"Caps", testCaps},
		{"CacheAndRateLimit", testCacheAndRateLimit},
		{"APIKeyScopes", testAPIKeyScopes},
		{"Incidents", testIncidents},
		{"Sorting", testSorting},
		{"IncidentSignals", testIncidentSignals},
		{"Explore", testExplore},
		{"Coverage", testCoverage},
		{"Registry", testRegistry},
		{"Replay", testReplay},
		{"Stream", testStream},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.fn(t, e) })
	}
}

func testCells(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	cells, meta := get[[]contract.ProbeCell](t, h, path("/probes"))
	// The test API runs with a minimum group of 2 (env.api): a cell needs
	// community nodes of two operators. Seattle and Sao Paulo are left with
	// nodes of one operator each, so they are in no cell.
	want := map[string]int{
		fineCellID(50.5, 8.5): 4, // Frankfurt: five nodes, one of them hidden
		fineCellID(48.5, 2.5): 4, // Paris
		coarseCellID(42, -73): 3, // New York: two 1 degree cells merged
		countryCellID("DE"):   4, // Berlin and Munich
		countryCellID("JP"):   2, // Tokyo
	}
	got := map[string]int{}
	total := 0
	for _, c := range cells {
		got[c.ID] = c.Nodes
		total += c.Nodes
		_, lat, lon, ok := CellCenter(c.ID)
		if !ok || lat != c.Lat || lon != c.Lon {
			t.Errorf("cell %s is at %v, %v: not the centre of the cell", c.ID, c.Lat, c.Lon)
		}
		if c.Nodes < DefaultMinCellNodes && !strings.HasPrefix(c.ID, cellPrefixCountry) {
			t.Errorf("grid cell %s has %d nodes, below the threshold", c.ID, c.Nodes)
		}
		if c.Nodes < DefaultMinCellNodes && (c.LastResultAgeSec != nil || c.MedianLatencyMs != nil) {
			t.Errorf("cell %s with %d nodes publishes values of single nodes", c.ID, c.Nodes)
		}
		if c.LossPct != nil {
			t.Errorf("cell %s has a loss value: no rollup carries one", c.ID)
		}
	}
	for id, n := range want {
		if got[id] != n {
			t.Errorf("cell %s has %d nodes, want %d (all cells: %v)", id, got[id], n, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("cells = %v, want %v", got, want)
	}
	// 24 nodes: 2 anchors, 1 pending, 1 hidden, 1 quarantined are in no
	// cell, Seattle and Sao Paulo are withheld.
	if total != 17 {
		t.Errorf("cells hold %d nodes, want 17", total)
	}
	if meta.Privacy == nil || meta.Privacy.MinGroup != 2 || meta.Privacy.Suppressed != 2 {
		t.Errorf("meta.privacy of /probes = %+v, want two withheld groups", meta.Privacy)
	}
	if meta.Coverage == nil || meta.Freshness == nil {
		t.Fatalf("meta of /probes lacks coverage or freshness: %+v", meta)
	}
	var frankfurt contract.ProbeCell
	for _, c := range cells {
		if c.ID == fineCellID(50.5, 8.5) {
			frankfurt = c
		}
	}
	if frankfurt.Online != 4 || frankfurt.IPv6 != 3 || frankfurt.NetworkTypes["RES"] != 2 || frankfurt.Country == nil || *frankfurt.Country != "DE" {
		t.Errorf("Frankfurt cell = %+v", frankfurt)
	}
	if frankfurt.MedianLatencyMs == nil || frankfurt.LastResultAgeSec == nil || *frankfurt.LastResultAgeSec != 30 {
		t.Errorf("Frankfurt cell lacks latency or result age: %+v", frankfurt)
	}

	// The hidden node is in no cell but counts in the totals.
	ov, _ := get[contract.Overview](t, h, path("/overview"))
	if ov.Stats.NodesOnline != 21 || ov.Stats.NodesTotal != 23 {
		t.Errorf("stats count %d online of %d nodes, want 21 of 23 (hidden nodes count)", ov.Stats.NodesOnline, ov.Stats.NodesTotal)
	}

	anchors, _ := get[[]contract.GlobePoint](t, h, path("/anchors"))
	if len(anchors) != 2 {
		t.Fatalf("anchors = %+v", anchors)
	}
	for _, p := range anchors {
		if p.Kind != "anchor" || p.State != contract.StateOperational || !strings.HasPrefix(p.Name, "Anchor ") || !strings.HasPrefix(p.ID, "np-") {
			t.Errorf("anchor = %+v", p)
		}
		if cityPrecision(p.Lat) != p.Lat || cityPrecision(p.Lon) != p.Lon {
			t.Errorf("anchor %s is at %v, %v: more than city precision", p.Name, p.Lat, p.Lon)
		}
	}

	// Raising the threshold moves the cells of four to the country.
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO system_settings (key, value) VALUES ('public.min_cell_nodes', '5')`); err != nil {
		t.Fatal(err)
	}
	defer e.pool.Exec(context.Background(), `DELETE FROM system_settings WHERE key = 'public.min_cell_nodes'`)
	_, strict := e.api(t, nil)
	cells, _ = get[[]contract.ProbeCell](t, strict, path("/probes"))
	for _, c := range cells {
		if !strings.HasPrefix(c.ID, cellPrefixCountry) && c.Nodes < 5 {
			t.Errorf("with min_cell_nodes = 5 the grid cell %s has %d nodes", c.ID, c.Nodes)
		}
	}
}

func TestBuildNodeViewHiddenNodes(t *testing.T) {
	now := time.Now()
	op := 0
	node := func(lat, lon float64, hidden bool) pubNode {
		op++
		return pubNode{status: "online", country: "DE", asn: 3320, netType: "RES", lat: lat, lon: lon, hasPos: true, hidden: hidden, ipv6: true, lastResult: now,
			operator: "u" + strconv.Itoa(op), member: true}
	}
	v := buildNodeView([]pubNode{node(50.1, 8.6, false), node(50.2, 8.7, false), node(50.3, 8.8, false), node(50.4, 8.9, true),
		{status: "online", country: "DE", asn: 24940, netType: "DC", lat: 50.11, lon: 8.73, hasPos: true, anchor: true, publicID: "np-1", city: "Frankfurt",
			platform: true, member: true}}, 3, 3, now)
	if v.Totals.Total != 5 || v.Totals.Online != 5 || v.Totals.ASNs != 2 || v.Totals.Countries != 1 || v.Countries["DE"].Online != 5 {
		t.Errorf("totals = %+v: hidden nodes and anchors count in totals", v.Totals)
	}
	if len(v.Cells) != 1 || v.Cells[0].Nodes != 3 || v.Cells[0].ID != fineCellID(50.5, 8.5) {
		t.Errorf("cells = %+v: the hidden node and the anchor are in no cell", v.Cells)
	}
	if len(v.Anchors) != 1 || v.Anchors[0].Lat != 50.1 || v.Anchors[0].Lon != 8.7 || v.Anchors[0].Name != "Anchor Frankfurt" {
		t.Errorf("anchors = %+v", v.Anchors)
	}
}

func testMetaAndOverview(t *testing.T, e *env) {
	_, h := e.api(t, func(d *Deps) { d.Options.DemoMode = true })
	sm, meta := get[contract.SiteMeta](t, h, path("/meta"))
	if sm.Brand.Name != "NetPulse" || sm.Agent.LatestVersion == nil || *sm.Agent.LatestVersion != "1.4.2" || len(sm.Agent.Channels) != 1 ||
		sm.Agent.InstallScriptURL != "https://agent.netpulse.example/install.sh" || len(sm.Attributions) != 2 || !sm.Features.DemoMode {
		t.Errorf("site meta = %+v", sm)
	}
	if !meta.Demo {
		t.Errorf("meta.demo is not set in demo mode")
	}
	ov, meta := get[contract.Overview](t, h, path("/overview"))
	if !meta.Demo || meta.Freshness == nil || meta.Freshness.State != contract.FreshLive || meta.Coverage == nil || meta.Coverage.Level != contract.CoverageEnough {
		t.Errorf("overview meta = %+v", meta)
	}
	s := ov.Stats
	if s.CountriesCovered != 5 || s.NetworksObserved != 12 || s.TargetsMonitored != 8 || s.MeasurementsPerSec == nil || s.MeasurementsToday == nil ||
		s.ObservedAvailability == nil || *s.ObservedAvailability <= 0.5 || *s.ObservedAvailability >= 1 || s.IPv6NodeShare == nil {
		t.Errorf("stats = %+v", s)
	}
	if s.Change24h.NodesOnline == nil || s.Change24h.MeasurementsPerSec == nil {
		t.Errorf("change_24h = %+v, want both from the snapshot and the rollup of yesterday", s.Change24h)
	}
	if len(ov.Incidents) != 2 || ov.Incidents[0].Severity != "major" || len(ov.RoutingEvents) != 3 {
		t.Errorf("overview lists %d incidents and %d routing events", len(ov.Incidents), len(ov.RoutingEvents))
	}
	if r := ov.RoutingEvents[0]; r.Kind != "origin_change" || !r.Suspected || r.Prefix == nil || r.PreviousOriginASN == nil || *r.PreviousOriginASN != 19281 {
		t.Errorf("routing event = %+v", r)
	}
	for _, target := range []string{"/incidents", "/countries", "/timeseries/latency", "/globe", "/measurements"} {
		if _, meta := get[json.RawMessage](t, h, path(target)); !meta.Demo {
			t.Errorf("GET %s: meta.demo is not set in demo mode", target)
		}
	}
	_, plain := e.api(t, nil)
	if _, meta := get[json.RawMessage](t, plain, path("/overview")); meta.Demo {
		t.Errorf("meta.demo is set without demo mode")
	}
	if rec := request(plain, path("/openapi.json")); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") ||
		!json.Valid(rec.Body.Bytes()) {
		t.Errorf("GET /openapi.json = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	g, _ := get[contract.GlobeData](t, plain, path("/globe"))
	if len(g.Cells) != 5 || len(g.Anchors) != 2 || len(g.Incidents) != 2 || len(g.Countries) != 4 || len(g.BGP) != 2 || len(g.Facilities) != 2 || len(g.Links) == 0 {
		t.Errorf("globe: %d cells, %d anchors, %d incidents, %d countries, %d bgp, %d facilities, %d links",
			len(g.Cells), len(g.Anchors), len(g.Incidents), len(g.Countries), len(g.BGP), len(g.Facilities), len(g.Links))
	}
	for _, l := range g.Links {
		if l.Kind != "measurement" || l.Samples == 0 {
			t.Errorf("link = %+v: only measured relations may be listed", l)
		}
	}
	assertLinksOnMarkers(t, g)
	only, _ := get[contract.GlobeData](t, plain, path("/globe?layers=anchors"))
	if len(only.Anchors) != 2 || len(only.Cells) != 0 || len(only.Countries) != 0 {
		t.Errorf("layers=anchors returned other layers")
	}
}

func testPlatformVersusObserved(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	st, meta := get[Status](t, h, path("/status"))
	if st.Platform.State != contract.StateOperational || st.Platform.Message != nil {
		t.Errorf("platform = %+v, want operational", st.Platform)
	}
	// Two open public incidents (major, minor). The internal one is not counted.
	if st.Observed.State != contract.StateDegraded || st.Observed.ActiveIncidents != 2 || st.Observed.HighestSeverity == nil ||
		*st.Observed.HighestSeverity != "major" || !strings.Contains(st.Observed.Basis, "2 open incidents") ||
		st.Observed.BasisCode != contract.BasisOpenIncidents || st.Observed.Reporting.Nodes == 0 || st.Observed.Reporting.WindowMin != 15 {
		t.Errorf("observed = %+v", st.Observed)
	}
	if meta.Freshness == nil || meta.Coverage == nil {
		t.Errorf("status meta = %+v", meta)
	}

	// Two hours later with no new measurement: the platform has a problem.
	// That must not read as an outage of the Internet.
	_, late := e.api(t, func(d *Deps) { d.Clock = func() time.Time { return e.now.Add(2 * time.Hour) } })
	st, meta = get[Status](t, late, path("/status"))
	if st.Platform.State != contract.StateOutage || st.Platform.Message == nil {
		t.Errorf("platform with stale ingest = %+v, want outage with a message", st.Platform)
	}
	if st.Observed.State != contract.StateUnknown || !strings.Contains(st.Observed.Basis, "platform") || st.Observed.BasisCode != contract.BasisPlatformNotOperational {
		t.Errorf("observed with stale ingest = %+v, want unknown because of the platform", st.Observed)
	}
	if meta.Freshness == nil || meta.Freshness.State != contract.FreshStale {
		t.Errorf("freshness with stale ingest = %+v", meta.Freshness)
	}
	ov, _ := get[contract.Overview](t, late, path("/overview"))
	if ov.Observed.State == contract.StateOutage || ov.Observed.State == contract.StateDegraded || ov.Stats.MeasurementsPerSec != nil {
		t.Errorf("overview with stale ingest: observed %+v, measurements_per_sec %v", ov.Observed, ov.Stats.MeasurementsPerSec)
	}

	// The pure functions: mass offline, and what observed makes of it.
	now := time.Now()
	fresh := now.Add(-time.Minute)
	if p := platformState(now, &fresh, nodeTotals{Online: 4, WentOffline: 6}); p.State != contract.StateOutage || p.Message == nil {
		t.Errorf("6 of 10 nodes went offline: platform = %+v", p)
	}
	if p := platformState(now, &fresh, nodeTotals{Online: 7, WentOffline: 3}); p.State != contract.StateDegraded {
		t.Errorf("3 of 10 nodes went offline: platform = %+v", p)
	}
	if p := platformState(now, &fresh, nodeTotals{Online: 20, WentOffline: 1}); p.State != contract.StateOperational {
		t.Errorf("1 of 21 nodes went offline: platform = %+v", p)
	}
	if p := platformState(now, nil, nodeTotals{}); p.State != contract.StateUnknown {
		t.Errorf("no data at all: platform = %+v", p)
	}
	critical := []contract.IncidentSummary{{Severity: "critical", Impact: "outage", Category: "isp_outage"}}
	enough := chq.Row{Total: 100, OK: 90, Nodes: 12, ASNs: 6, Countries: 3}
	if o := observedState(contract.OverviewPlatform{State: contract.StateDegraded}, critical, enough); o.State != contract.StateUnknown || o.ActiveIncidents != 1 {
		t.Errorf("observed while the platform is degraded = %+v", o)
	}
	if o := observedState(contract.OverviewPlatform{State: contract.StateOperational}, critical, enough); o.State != contract.StateOutage {
		t.Errorf("observed with a critical incident = %+v", o)
	}
	if o := observedState(contract.OverviewPlatform{State: contract.StateOperational}, nil, chq.Row{Total: 10, OK: 10, Nodes: 2, ASNs: 1}); o.State != contract.StateInsufficient {
		t.Errorf("observed with two nodes = %+v", o)
	}
	if o := observedState(contract.OverviewPlatform{State: contract.StateOperational}, nil, chq.Row{}); o.State != contract.StateUnknown {
		t.Errorf("observed without measurements = %+v", o)
	}
	infra := []contract.IncidentSummary{{Severity: "major", Category: "measurement_infrastructure"}}
	if o := observedState(contract.OverviewPlatform{State: contract.StateOperational}, infra, enough); o.State != contract.StateOperational || o.ActiveIncidents != 0 {
		t.Errorf("an incident of the measurement infrastructure changed observed: %+v", o)
	}
}

func testInsufficientAndUnknown(t *testing.T, e *env) {
	_, h := e.api(t, nil)

	// Brazil has one node of one operator: a group below the minimum. The
	// country page says so and publishes nothing about the node.
	br, meta := get[contract.CountryDetail](t, h, path("/countries/BR"))
	if !br.Suppressed || br.State != contract.StateInsufficient || br.MedianLatencyMs != nil || br.LossPct != nil || br.IPv6NodeShare != nil ||
		br.NodesOnline != 0 || br.ASNs != 0 || br.Networks != 0 || br.CoverageLevel != contract.CoverageInsufficient {
		t.Errorf("Brazil = %+v", br.CountrySummary)
	}
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageInsufficient || meta.Coverage.NodesReporting != 0 {
		t.Errorf("Brazil meta.coverage = %+v", meta.Coverage)
	}
	if meta.Privacy == nil || meta.Privacy.Suppressed == 0 {
		t.Errorf("Brazil meta.privacy = %+v", meta.Privacy)
	}
	if len(br.Providers) != 0 || len(br.DNS) != 0 || len(br.Regions) != 0 || br.Name != "Brazil" || br.Continent != "SA" {
		t.Errorf("Brazil publishes parts of a withheld group: providers %+v, dns %+v, regions %+v", br.Providers, br.DNS, br.Regions)
	}

	// A country nobody measures from.
	zz, meta := get[contract.CountryDetail](t, h, path("/countries/ZZ"))
	if zz.State != contract.StateUnknown || zz.MedianLatencyMs != nil || zz.LossPct != nil || zz.IPv6NodeShare != nil || zz.NodesOnline != 0 {
		t.Errorf("ZZ = %+v", zz.CountrySummary)
	}
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageInsufficient || meta.Coverage.NodesReporting != 0 {
		t.Errorf("ZZ meta.coverage = %+v", meta.Coverage)
	}

	de, meta := get[contract.CountryDetail](t, h, path("/countries/DE"))
	if de.State != contract.StateDegraded || de.MedianLatencyMs == nil || de.NodesOnline != 9 || de.ASNs != 3 || de.Incidents != 1 || len(de.IncidentsOpen) != 1 {
		t.Errorf("Germany = %+v", de.CountrySummary)
	}
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageLimited {
		t.Errorf("Germany meta.coverage = %+v", meta.Coverage)
	}

	// A target nobody measured.
	tg, meta := get[contract.TargetDetail](t, h, path("/targets/example-service"))
	if tg.State != contract.StateUnknown || tg.MedianLatencyMs != nil || tg.SuccessRate != nil || tg.LossPct != nil || tg.SuccessRateChange24h != nil || tg.Measurements != 0 {
		t.Errorf("unmeasured target = %+v", tg.TargetStats)
	}
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageInsufficient || meta.Freshness == nil {
		t.Errorf("unmeasured target meta = %+v", meta)
	}

	q9, meta := get[contract.TargetDetail](t, h, path("/dns/quad9-dns"))
	if q9.State != contract.StateDegraded || q9.SuccessRate == nil || *q9.SuccessRate > 0.9 || q9.NodesReporting != 21 || q9.Provider == nil ||
		len(q9.ByRegion) != 4 || len(q9.Errors) == 0 || q9.Errors[0].ErrorClass != "timeout" || len(q9.Incidents) != 1 || len(q9.ByIPVersion) != 2 {
		t.Errorf("quad9 = %+v", q9)
	}
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageEnough {
		t.Errorf("quad9 meta.coverage = %+v", meta.Coverage)
	}
	for _, r := range q9.ByRegion {
		if r.Country != nil && *r.Country == "BR" {
			t.Errorf("quad9 seen from Brazil is a withheld group: %+v", r)
		}
	}

	// Time series of a country with fewer than three nodes: the values are
	// withheld, the count of measurements is a fact and stays (Japan, two
	// nodes of two operators). Brazil is below the minimum group: not even
	// the count is given.
	ts, meta := get[contract.TimeseriesResponse](t, h, path("/timeseries/availability?country=JP&range=1h"))
	if meta.Coverage == nil || meta.Coverage.Level != contract.CoverageInsufficient {
		t.Errorf("time series of Japan meta.coverage = %+v", meta.Coverage)
	}
	for _, p := range ts.Series[0].Points {
		if p.V != nil {
			t.Fatalf("time series of Japan publishes a value: %+v", p)
		}
	}
	ts, _ = get[contract.TimeseriesResponse](t, h, path("/timeseries/measurements?country=JP&range=1h"))
	if !hasValue(ts.Series[0].Points) {
		t.Errorf("the measurement count of Japan is a fact and must be given")
	}
	ts, meta = get[contract.TimeseriesResponse](t, h, path("/timeseries/measurements?country=BR&range=1h"))
	if hasValue(ts.Series[0].Points) || meta.Privacy == nil {
		t.Errorf("the measurement count of Brazil is given: privacy %+v", meta.Privacy)
	}
	ts, meta = get[contract.TimeseriesResponse](t, h, path("/timeseries/availability?range=1h"))
	if ts.Resolution != "1m" || ts.Range != "1h" || !hasValue(ts.Series[0].Points) || len(ts.Annotations) != 2 || meta.Coverage.Level != contract.CoverageEnough {
		t.Errorf("global availability: resolution %s, %d annotations, coverage %+v", ts.Resolution, len(ts.Annotations), meta.Coverage)
	}
	nulls := 0
	for _, p := range ts.Series[0].Points {
		if p.V == nil {
			nulls++
		} else if *p.V == 0 {
			t.Errorf("a bucket has availability 0: a gap must be null")
		}
	}
	if nulls < 40 {
		t.Errorf("minutes without measurements must be null, got %d nulls in %d points", nulls, len(ts.Series[0].Points))
	}

	// A network page is scoped to one network: the node threshold applies.
	as, _ := get[contract.NetworkDetail](t, h, path("/networks/3320"))
	if as.State == contract.StateInsufficient || as.MedianLatencyMs == nil || as.NodesOnline != 4 {
		t.Errorf("AS3320 with four nodes = %+v", as.NetworkSummary)
	}
	as, _ = get[contract.NetworkDetail](t, h, path("/networks/28573"))
	if !as.Suppressed || as.State != contract.StateInsufficient || as.MedianLatencyMs != nil || as.NodesOnline != 0 || len(as.ByIPVersion) != 0 {
		t.Errorf("AS28573 with one node of one operator = %+v", as.NetworkSummary)
	}
}

func hasValue(points []contract.Point) bool {
	for _, p := range points {
		if p.V != nil {
			return true
		}
	}
	return false
}

func testCaps(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	validation := func(target, field string) {
		t.Helper()
		p := problem(t, h, http.StatusBadRequest, path(target))
		if p.Code != "validation" {
			t.Errorf("GET %s: code %q, want validation", target, p.Code)
		}
		for _, f := range p.Errors {
			if f.Field == field {
				return
			}
		}
		t.Errorf("GET %s: no error for field %q in %+v", target, field, p.Errors)
	}
	validation("/measurements?group_by=node", "group_by")
	validation("/measurements?group_by=country,node_id", "group_by")
	validation("/measurements?metric=password", "metric")
	validation("/measurements?sort=owner", "sort")
	validation("/measurements?sort=time", "sort")
	validation("/measurements?limit=100000", "limit")
	validation("/globe?layers=nodes,owners", "layers")
	validation("/timeseries/secrets", "metric")
	validation("/timeseries/latency?range=5y", "range")
	validation("/timeseries/latency?from=2020-01-01T00:00:00Z", "from")
	validation("/timeseries/latency?ip_version=5", "ip_version")
	validation("/incidents?status=open", "status")
	validation("/countries/DEU", "code")
	validation("/networks/abc", "asn")
	validation("/replay", "at")
	validation("/replay?at="+url.QueryEscape(e.now.Add(time.Hour).Format(time.RFC3339)), "at")

	// More than 20 series are refused.
	var many []string
	for i := 0; i < MaxSeries+1; i++ {
		many = append(many, "t"+strconv.Itoa(i))
	}
	validation("/timeseries/latency?target="+strings.Join(many, ","), "target")
	validation("/measurements?group_by=time,target,asn&range=1h", "group_by")

	// A long range is answered at a coarser resolution, never with more
	// than 500 points per series.
	for rng, res := range map[string]string{"1h": "1m", "24h": "5m", "7d": "1h", "90d": "1d"} {
		ts, _ := get[contract.TimeseriesResponse](t, h, path("/timeseries/latency?range="+rng))
		if ts.Resolution != res || len(ts.Series) != 2 {
			t.Errorf("range %s: resolution %s with %d series, want %s", rng, ts.Resolution, len(ts.Series), res)
		}
		for _, s := range ts.Series {
			if len(s.Points) > chq.MaxPoints || len(s.Points) < 24 {
				t.Errorf("range %s: series %s has %d points", rng, s.Key, len(s.Points))
			}
		}
	}
	ts, _ := get[contract.TimeseriesResponse](t, h, path("/timeseries/latency?target=quad9-dns,google-dns,cloudflare-dns&range=1h"))
	if len(ts.Series) != 3 || ts.Series[0].Key != "cloudflare-dns" || !hasValue(ts.Series[0].Points) {
		t.Errorf("per-target series = %d", len(ts.Series))
	}
	ex, _ := get[ExploreResult](t, h, path("/measurements?group_by=time,target&range=24h"))
	if ex.Resolution != "5m" || len(ex.Rows) == 0 || len(ex.Rows) > MaxSeries*chq.MaxPoints {
		t.Errorf("explore over time: resolution %s, %d rows", ex.Resolution, len(ex.Rows))
	}

	// Injection attempts in filter values are bound parameters: they match
	// nothing and break nothing.
	for _, target := range []string{
		"/timeseries/availability?range=1h&target=" + url.QueryEscape("x' OR 1=1 --"),
		"/timeseries/availability?range=1h&type=" + url.QueryEscape("dns') OR ('1'='1"),
		"/timeseries/availability?range=1h&category=" + url.QueryEscape("cloud'; DROP TABLE targets; --"),
	} {
		ts, meta := get[contract.TimeseriesResponse](t, h, path(target))
		if hasValue(ts.Series[0].Points) || meta.Coverage.NodesReporting != 0 {
			t.Errorf("GET %s returned data", target)
		}
	}
	for _, target := range []string{
		"/measurements?group_by=country&type=" + url.QueryEscape("dns' OR '1'='1"),
		"/measurements?group_by=country&target=" + url.QueryEscape("quad9-dns' OR 'a'='a"),
		"/measurements?group_by=target&category=" + url.QueryEscape("') UNION SELECT 1 --"),
	} {
		ex, _ := get[ExploreResult](t, h, path(target))
		if len(ex.Rows) != 0 {
			t.Errorf("GET %s returned %d rows", target, len(ex.Rows))
		}
	}
	if list, _ := get[[]contract.NetworkSummary](t, h, path("/networks?q="+url.QueryEscape("%' OR '1'='1"))); len(list) != 0 {
		t.Errorf("network search with an injection attempt returned %d rows", len(list))
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM targets`).Scan(&n); err != nil || n < 9 {
		t.Errorf("targets table after the injection attempts: %d rows, %v", n, err)
	}
}

func testCacheAndRateLimit(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	for target, maxAge := range map[string]string{"/status": "5", "/overview": "10", "/probes": "30", "/meta": "60", "/incidents.rss": "60",
		"/openapi.json": "60", "/measurements?group_by=country": "30", "/timeseries/latency?range=1h": "30"} {
		rec := request(h, path(target))
		etag := rec.Header().Get("ETag")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age="+maxAge || etag == "" {
			t.Errorf("GET %s = %d, Cache-Control %q, ETag %q", target, rec.Code, rec.Header().Get("Cache-Control"), etag)
			continue
		}
		again := request(h, path(target), "If-None-Match", etag)
		if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("GET %s with If-None-Match = %d with %d bytes, want 304", target, again.Code, again.Body.Len())
		}
		if other := request(h, path(target), "If-None-Match", `W/"other"`); other.Code != http.StatusOK {
			t.Errorf("GET %s with a foreign ETag = %d", target, other.Code)
		}
	}
	// Parameters that are not part of the route do not create cache entries.
	a, h2 := e.api(t, nil)
	request(h2, path("/countries"))
	before := a.cache.Len()
	for i := 0; i < 20; i++ {
		request(h2, path("/countries?nonce="+strconv.Itoa(i)))
	}
	if a.cache.Len() != before {
		t.Errorf("unknown parameters grew the cache from %d to %d entries", before, a.cache.Len())
	}
	if rec := request(h2, path("/countries/XX?x=1")); rec.Header().Get("Cache-Control") == "" {
		t.Errorf("no Cache-Control on a cached GET")
	}
	if rec := request(h2, path("/countries/DEU")); rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("an error response must not be cacheable, got %q", rec.Header().Get("Cache-Control"))
	}

	_, limited := e.api(t, func(d *Deps) { d.Options.AnonRatePerMin = 3 })
	for i := 0; i < 3; i++ {
		rec := request(limited, path("/status"))
		if rec.Code != http.StatusOK || rec.Header().Get("RateLimit-Limit") != "3" || rec.Header().Get("RateLimit-Remaining") != strconv.Itoa(2-i) ||
			rec.Header().Get("RateLimit-Reset") == "" {
			t.Fatalf("request %d = %d, RateLimit headers %v", i+1, rec.Code, rec.Header())
		}
	}
	rec := request(limited, path("/status"))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || rec.Header().Get("RateLimit-Remaining") != "0" {
		t.Errorf("fourth request = %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	var p contract.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code != "rate_limited" || p.RetryAfterSec < 1 {
		t.Errorf("rate limit problem = %+v, %v", p, err)
	}
	// Another client address has its own budget.
	other := httptestRequest(limited, path("/status"), "198.18.0.9:1000")
	if other != http.StatusOK {
		t.Errorf("another client address = %d", other)
	}

	// GET /measurements has a tighter budget for anonymous callers.
	_, explore := e.api(t, func(d *Deps) { d.Options.AnonRatePerMin = 60 })
	for i := 0; i < 10; i++ {
		if rec := request(explore, path("/measurements")); rec.Code != http.StatusOK || rec.Header().Get("RateLimit-Limit") != "10" {
			t.Fatalf("explore request %d = %d, limit %q", i+1, rec.Code, rec.Header().Get("RateLimit-Limit"))
		}
	}
	if rec := request(explore, path("/measurements")); rec.Code != http.StatusTooManyRequests {
		t.Errorf("eleventh explore request = %d, want 429", rec.Code)
	}
	if rec := request(explore, path("/status")); rec.Code != http.StatusOK {
		t.Errorf("the explore budget must not block other routes, got %d", rec.Code)
	}
}

func httptestRequest(h http.Handler, target, remote string) int {
	req, _ := http.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = remote
	rec := &statusRecorder{header: http.Header{}}
	h.ServeHTTP(rec, req)
	return rec.code
}

type statusRecorder struct {
	header http.Header
	code   int
}

func (r *statusRecorder) Header() http.Header         { return r.header }
func (r *statusRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (r *statusRecorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
}

func testAPIKeyScopes(t *testing.T, e *env) {
	ctx := context.Background()
	user, err := e.auth.CreateUser(ctx, e.pool, auth.CreateUserInput{Email: "keys@example.com", Password: "a good password", Role: auth.RoleContributor, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	key := func(rate int, scopes ...string) string {
		k, err := e.auth.CreateAPIKey(ctx, e.pool, auth.CreateAPIKeyInput{UserID: &user, Name: strings.Join(scopes, "+"), Scopes: scopes, RateLimitPerMin: rate})
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + k.Key
	}
	read, explore, both := key(2, auth.KeyScopeRead), key(100, auth.KeyScopeExplore), key(100, auth.KeyScopeRead, auth.KeyScopeExplore)
	_, h := e.api(t, func(d *Deps) { d.Auth = e.auth; d.Options.AnonRatePerMin = 1000 })

	if rec := request(h, path("/overview"), "Authorization", read); rec.Code != http.StatusOK || rec.Header().Get("RateLimit-Limit") != "2" {
		t.Errorf("read key on /overview = %d, limit %q", rec.Code, rec.Header().Get("RateLimit-Limit"))
	}
	if p := problem(t, h, http.StatusForbidden, path("/measurements"), "Authorization", read); p.Code != "forbidden" {
		t.Errorf("read key on /measurements: %+v", p)
	}
	if rec := request(h, path("/measurements"), "Authorization", explore); rec.Code != http.StatusOK {
		t.Errorf("explore key on /measurements = %d", rec.Code)
	}
	if p := problem(t, h, http.StatusForbidden, path("/overview"), "Authorization", explore); p.Code != "forbidden" {
		t.Errorf("explore key on /overview: %+v", p)
	}
	for _, target := range []string{"/overview", "/measurements", "/probes", "/incidents.rss"} {
		if rec := request(h, path(target), "Authorization", both); rec.Code != http.StatusOK {
			t.Errorf("key with both scopes on %s = %d", target, rec.Code)
		}
	}
	// The key has its own budget (2 per minute), apart from the address.
	request(h, path("/status"), "Authorization", read)
	if rec := request(h, path("/status"), "Authorization", read); rec.Code != http.StatusTooManyRequests {
		t.Errorf("third request with a key limited to 2 = %d", rec.Code)
	}
	if rec := request(h, path("/status")); rec.Code != http.StatusOK {
		t.Errorf("anonymous request after the key ran out = %d", rec.Code)
	}
	if p := problem(t, h, http.StatusUnauthorized, path("/overview"), "Authorization", "Bearer np_deadbeef_notakey"); p.Code != "unauthenticated" {
		t.Errorf("invalid key: %+v", p)
	}
	// A key with the explore scope may ask for more rows than an anonymous caller.
	if rec := request(h, path("/measurements?limit=5000"), "Authorization", both); rec.Code != http.StatusOK {
		t.Errorf("limit=5000 with an explore key = %d", rec.Code)
	}
	if rec := request(h, path("/measurements?limit=5000")); rec.Code != http.StatusBadRequest {
		t.Errorf("limit=5000 without a key = %d, want 400", rec.Code)
	}
}

func testIncidents(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	rec := request(h, path("/incidents"))
	if strings.Contains(rec.Body.String(), testworld.InternalIncidentMarker) {
		t.Fatalf("the incident list contains the internal incident")
	}
	list, meta := get[[]contract.IncidentSummary](t, h, path("/incidents"))
	if len(list) != 4 {
		t.Fatalf("%d public incidents, want 4", len(list))
	}
	if meta.Demo {
		t.Errorf("meta.demo set")
	}
	for i := 1; i < len(list); i++ {
		if list[i].StartedAt.After(list[i-1].StartedAt.Time) {
			t.Errorf("incidents are not sorted by start, newest first")
		}
	}
	if first := list[0]; first.Confidence != 0.82 || len(first.AffectedCountries) != 1 || first.AffectedASNs == nil || first.NodesObserving != 8 {
		t.Errorf("incident = %+v", first)
	}
	// Keyset pagination.
	var paged struct {
		Data []contract.IncidentSummary `json:"data"`
		Page contract.Page              `json:"page"`
	}
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 5; i++ {
		target := path("/incidents?limit=3")
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := json.Unmarshal(request(h, target).Body.Bytes(), &paged); err != nil {
			t.Fatal(err)
		}
		for _, inc := range paged.Data {
			if seen[inc.ID] {
				t.Errorf("incident %s appears on two pages", inc.PublicID)
			}
			seen[inc.ID] = true
		}
		if paged.Page.NextCursor == nil {
			break
		}
		cursor = *paged.Page.NextCursor
	}
	if len(seen) != 4 || paged.Page.Limit != 3 {
		t.Errorf("pagination saw %d incidents", len(seen))
	}
	if p := problem(t, h, http.StatusBadRequest, path("/incidents?cursor=garbage")); p.Code != "validation" {
		t.Errorf("bad cursor: %+v", p)
	}
	for target, want := range map[string]int{"/incidents?status=resolved": 1, "/incidents?country=DE": 1, "/incidents?asn=16509": 1,
		"/incidents?severity=minor": 2, "/incidents?category=elevated_latency": 1, "/incidents?status=investigating": 1,
		"/incidents?from=" + url.QueryEscape(e.now.Add(-4*time.Hour).Format(time.RFC3339)): 2,
		"/incidents?to=" + url.QueryEscape(e.now.Add(-40*time.Hour).Format(time.RFC3339)):  1} {
		if got, _ := get[[]contract.IncidentSummary](t, h, path(target)); len(got) != want {
			t.Errorf("GET %s: %d incidents, want %d", target, len(got), want)
		}
	}

	var main, internal testworld.Incident
	for _, inc := range e.world.Incidents {
		switch {
		case inc.Visibility == "internal":
			internal = inc
		case inc.Status == "confirmed":
			main = inc
		}
	}
	// Keys stored with the analysis are served next to the English texts. A
	// list of keys that does not match the English list is served as nulls.
	if _, err := e.pool.Exec(context.Background(), `UPDATE incidents SET analysis = analysis || jsonb_build_object(
		'title_text', '{"key":"incident.title.elevated","params":{"label":"Quad9"}}'::jsonb,
		'summary_text', '{"key":"incident.state.resolved","params":{}}'::jsonb,
		'observations_text', '[{"key":"incident.observation.further","params":{"count":4}}]'::jsonb,
		'hypotheses_text', (SELECT jsonb_agg('{"key":"x","params":{}}'::jsonb) FROM generate_series(0, jsonb_array_length(analysis->'hypotheses'))))
		WHERE id = $1`, main.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{main.ID.String(), main.PublicID} {
		d, meta := get[contract.IncidentDetail](t, h, path("/incidents/"+id))
		if d.TitleText == nil || d.TitleText.Key != "incident.title.elevated" || d.TitleText.Params["label"] != "Quad9" ||
			d.SummaryText == nil || d.SummaryText.Key != "incident.state.resolved" ||
			len(d.Analysis.ObservationsText) != 1 || d.Analysis.ObservationsText[0] == nil || d.Analysis.ObservationsText[0].Params["count"] != 4.0 {
			t.Errorf("texts: title %+v, summary %+v, observations %+v", d.TitleText, d.SummaryText, d.Analysis.ObservationsText)
		}
		if len(d.Analysis.HypothesesText) != len(d.Analysis.Hypotheses) || slices.ContainsFunc(d.Analysis.HypothesesText, func(x *contract.LocalizedText) bool { return x != nil }) {
			t.Errorf("hypotheses %d, texts %+v", len(d.Analysis.Hypotheses), d.Analysis.HypothesesText)
		}
		if d.PublicID != main.PublicID || d.Summary == "" || d.ConfirmedAt == nil || len(d.Analysis.Observations) != 1 || d.Analysis.ConfirmedCause != nil {
			t.Errorf("incident detail = %+v", d)
		}
		// The operator note has public = false.
		if len(d.Timeline) != 1 || d.Timeline[0].Kind != "detected" {
			t.Errorf("timeline = %+v: internal notes must not be served", d.Timeline)
		}
		if len(d.Evidence) != 1 || string(d.Evidence[0].Data) == "" || len(d.Entities) != 2 || len(d.ExternalStatus) != 1 {
			t.Errorf("evidence %d, entities %d, external status %d", len(d.Evidence), len(d.Entities), len(d.ExternalStatus))
		}
		if len(d.Charts) != 3 || !hasValue(d.Charts[0].Points) || meta.Coverage == nil || meta.Freshness == nil {
			t.Errorf("charts = %d, meta %+v", len(d.Charts), meta)
		}
	}
	for _, id := range []string{internal.ID.String(), internal.PublicID, "NP-0000-000000"} {
		if p := problem(t, h, http.StatusNotFound, path("/incidents/"+id)); p.Code != "not_found" {
			t.Errorf("internal or missing incident %s: %+v", id, p)
		}
	}
	if d := publicEvidenceData([]byte(`{"success_rate":0.31,"nodes":8,"node_ids":["a"],"node":"DE-FRA-RES-001","metric":"success_rate","ok":true,"nested":{"ip":"1.2.3.4"}}`)); string(d) == "" ||
		strings.Contains(string(d), "DE-FRA") || strings.Contains(string(d), "node_ids") || strings.Contains(string(d), "nested") || !strings.Contains(string(d), `"metric"`) {
		t.Errorf("evidence data = %s", d)
	}

	// RSS: well formed, public incidents only.
	rec = request(h, path("/incidents.rss"))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/rss+xml") {
		t.Fatalf("GET /incidents.rss = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Channel struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
			Items []struct {
				Title   string `xml:"title"`
				Link    string `xml:"link"`
				GUID    string `xml:"guid"`
				PubDate string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &feed); err != nil {
		t.Fatalf("RSS is not well formed: %v\n%s", err, rec.Body.String())
	}
	if feed.Version != "2.0" || feed.Channel.Title != "NetPulse incidents" || len(feed.Channel.Items) != 4 {
		t.Errorf("feed = %+v", feed)
	}
	for _, it := range feed.Channel.Items {
		if _, err := time.Parse(time.RFC1123Z, it.PubDate); err != nil || !strings.HasPrefix(it.Link, "https://netpulse.example/incidents/NP-") || it.GUID == "" {
			t.Errorf("feed item = %+v", it)
		}
		if strings.Contains(it.Title, testworld.InternalIncidentMarker) {
			t.Errorf("the feed contains the internal incident")
		}
	}
}

func testExplore(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	ex, meta := get[ExploreResult](t, h, path("/measurements?group_by=country&metric=measurements,success_rate,latency_p50,nodes&range=1h"))
	if len(ex.Rows) != 4 || ex.Resolution != "1m" || len(ex.Metrics) != 4 || ex.Truncated || meta.Coverage == nil || meta.Freshness == nil {
		t.Fatalf("explore by country = %+v, meta %+v", ex, meta)
	}
	if meta.Privacy == nil || meta.Privacy.Suppressed != 1 {
		t.Errorf("explore by country: Brazil is withheld, meta.privacy = %+v", meta.Privacy)
	}
	for _, row := range ex.Rows {
		if row.Country == nil || row.Time != nil || row.ASN != nil || row.Target != nil {
			t.Errorf("row dimensions = %+v", row)
		}
		if row.Values["measurements"] == nil || row.Values["nodes"] == nil {
			t.Errorf("counts are facts and must be given: %+v", row)
		}
		if *row.Country == "BR" {
			t.Errorf("explore lists a withheld group: %+v", row)
		}
		small := *row.Country == "JP"
		if small != (row.Values["success_rate"] == nil) || small != (row.Values["latency_p50"] == nil) || small != (row.CoverageLevel == contract.CoverageInsufficient) {
			t.Errorf("country %s with %d nodes: values %v, level %s", *row.Country, row.Nodes, row.Values, row.CoverageLevel)
		}
	}
	// Grouped by network, the network threshold cannot apply: nodes decide.
	// Only three networks have nodes of two operators.
	ex, meta = get[ExploreResult](t, h, path("/measurements?group_by=asn&sort=-nodes"))
	if len(ex.Rows) != 3 || *ex.Rows[0].ASN != 3320 || ex.Rows[0].Values["success_rate"] == nil {
		t.Errorf("explore by network: %d rows, first %+v", len(ex.Rows), ex.Rows[0])
	}
	if meta.Privacy == nil || meta.Privacy.Suppressed != 9 {
		t.Errorf("explore by network: meta.privacy = %+v, want nine withheld networks", meta.Privacy)
	}
	// Targets that are not public never appear by name.
	ex, _ = get[ExploreResult](t, h, path("/measurements?group_by=target,type"))
	if len(ex.Rows) != 5 {
		t.Errorf("explore by target: %d rows, want 5", len(ex.Rows))
	}
	for _, row := range ex.Rows {
		if row.Target == nil || row.Type == nil || row.TargetID == nil {
			t.Errorf("row = %+v", row)
		}
	}
	ex, _ = get[ExploreResult](t, h, path("/measurements?group_by=country&limit=2"))
	if len(ex.Rows) != 2 || !ex.Truncated {
		t.Errorf("limit=2: %d rows, truncated %v", len(ex.Rows), ex.Truncated)
	}

	rec := request(h, path("/measurements?group_by=country,ip_version&metric=measurements,success_rate&range=1h"), "Accept", "text/csv")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") || rec.Header().Get("Vary") != "Accept" {
		t.Fatalf("CSV = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	records, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatalf("CSV does not parse: %v", err)
	}
	if got := strings.Join(records[0], ","); got != "ip_version,country,measurements,success_rate,nodes,coverage_level" {
		t.Errorf("CSV header = %s", got)
	}
	// Japan over IPv6 is one node: a row needs as many nodes as the group.
	if len(records) != 8 {
		t.Errorf("CSV has %d rows, want 7 and the header", len(records)-1)
	}
	for _, r := range records[1:] {
		if len(r) != 6 || (r[0] != "4" && r[0] != "6") || len(r[1]) != 2 || r[2] == "" {
			t.Errorf("CSV row = %v", r)
		}
		if r[1] == "BR" {
			t.Errorf("CSV publishes a withheld group: %v", r)
		}
	}
	// JSON and CSV of the same query are separate cache entries.
	if rec := request(h, path("/measurements?group_by=country,ip_version&metric=measurements,success_rate&range=1h")); !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("JSON after CSV = %s", rec.Header().Get("Content-Type"))
	}
	if csvSafe("=cmd()") != "'=cmd()" || csvSafe("dns") != "dns" {
		t.Errorf("csvSafe")
	}

	m, meta := get[LatencyMatrix](t, h, path("/latency-matrix?range=1h"))
	if len(m.Regions) != 6 || len(m.Cells) == 0 || meta.Coverage == nil {
		t.Fatalf("latency matrix = %+v", m)
	}
	found := false
	for _, c := range m.Cells {
		if c.From == "EU" && c.To == "EU" {
			found = true
			if c.State == contract.StateUnknown || c.MedianLatencyMs == nil || c.Nodes != 13 || c.Measurements == 0 {
				t.Errorf("EU to EU = %+v", c)
			}
		}
		if c.From == "SA" {
			t.Errorf("South America has one node of one operator: %+v", c)
		}
	}
	if !found {
		t.Errorf("no EU to EU cell in %+v", m.Cells)
	}

	rs, meta := get[contract.TimeseriesResponse](t, h, path("/routing/stats?range=1h"))
	if len(rs.Series) != 2 || rs.Series[0].Key != "announcements" || !hasValue(rs.Series[0].Points) || meta.Freshness == nil || meta.Freshness.State != contract.FreshLive {
		t.Errorf("routing stats = %d series, freshness %+v", len(rs.Series), meta.Freshness)
	}
	ev, _ := get[[]contract.RoutingEventSummary](t, h, path("/routing/events?kind=mass_withdrawal"))
	if len(ev) != 1 || ev[0].Prefix != nil || ev[0].Suspected || ev[0].OriginName == nil || *ev[0].OriginName != "Claro NXT" || ev[0].Country == nil {
		t.Errorf("routing events = %+v", ev)
	}
}

func testCoverage(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	if p := problem(t, h, http.StatusServiceUnavailable, path("/coverage")); p.Code != "unavailable" {
		t.Errorf("coverage without a scorer: %+v", p)
	}
	a, scored := e.api(t, func(d *Deps) { d.Coverage = fakeScorer{} })
	rep, meta := get[contract.CoverageReport](t, scored, path("/coverage"))
	if rep.Score != 42.5 || len(rep.Components) != 1 || len(rep.Gaps.CountriesWithoutNodes) != 1 {
		t.Errorf("the scorer's part is missing: %+v", rep)
	}
	if want := (contract.CoverageTotals{NodesOnline: 21, Countries: 5, ASNs: 12, IPv6Nodes: 15, ResidentialNodes: 12, MobileNodes: 4}); rep.Totals != want {
		t.Errorf("totals = %+v, want %+v", rep.Totals, want)
	}
	if len(rep.Gaps.OverrepresentedASNs) == 0 || rep.Gaps.OverrepresentedASNs[0].ASN != 3320 || rep.Gaps.OverrepresentedASNs[0].Name != "Deutsche Telekom AG" {
		t.Errorf("overrepresented networks = %+v", rep.Gaps.OverrepresentedASNs)
	}
	missing := map[string]bool{}
	for _, m := range rep.Gaps.MissingNetworkTypes {
		missing[m.Country+"/"+m.NetworkType] = true
	}
	// Brazil is a withheld group: its gaps would describe it.
	if !missing["FR/MOB"] || !missing["US/MOB"] || !missing["JP/DC"] || len(missing) != 3 {
		t.Errorf("missing network types = %v", missing)
	}
	under := map[string]int{}
	for _, u := range rep.Gaps.TargetsUnderObserved {
		under[u.Name] = u.Nodes
		if u.Wanted != 3 {
			t.Errorf("under-observed target = %+v", u)
		}
	}
	if n, ok := under["Example Service"]; !ok || n != 0 || len(under) != 3 {
		t.Errorf("under-observed targets = %v", under)
	}
	if _, ok := under["Submitted Resolver"]; ok {
		t.Errorf("a target that is not approved is listed")
	}
	if meta.Coverage == nil || meta.Coverage.NodesReporting != 21 || meta.Freshness == nil {
		t.Errorf("coverage meta = %+v", meta)
	}
	for _, r := range a.Routes() {
		if r.Path == path("/coverage") && r.Needs != "Coverage" {
			t.Errorf("GET /coverage must document Needs: Coverage")
		}
	}
}

func testRegistry(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	countries, meta := get[[]contract.CountrySummary](t, h, path("/countries"))
	if len(countries) != 4 || countries[0].Code != "DE" || countries[0].Name != "Germany" || countries[0].Continent != "EU" || countries[0].Networks != 3 {
		t.Errorf("countries = %+v", countries)
	}
	if meta.Coverage == nil || meta.Freshness == nil {
		t.Errorf("countries meta = %+v", meta)
	}
	nets, _ := get[[]contract.NetworkSummary](t, h, path("/networks"))
	if len(nets) != 15 || nets[0].ASN != 3320 || nets[0].NodesOnline != 4 || nets[0].PrefixesV4 == nil || nets[len(nets)-1].NodesOnline != 0 {
		t.Errorf("networks: %d, first %+v", len(nets), nets[0])
	}
	suppressed := 0
	for _, n := range nets {
		if n.Suppressed {
			suppressed++
			if n.NodesOnline != 0 || n.State != contract.StateInsufficient || n.MedianLatencyMs != nil || n.LossPct != nil {
				t.Errorf("withheld network publishes numbers: %+v", n)
			}
			continue
		}
		if n.NodesOnline == 0 && (n.State != contract.StateUnknown || n.MedianLatencyMs != nil) {
			t.Errorf("network without nodes = %+v", n)
		}
	}
	// Networks with nodes of a single operator (alice or bob) are withheld.
	if suppressed != 9 {
		t.Errorf("%d networks withheld, want 9", suppressed)
	}
	if found, _ := get[[]contract.NetworkSummary](t, h, path("/networks?q=telekom")); len(found) != 1 || found[0].ASN != 3320 {
		t.Errorf("search telekom = %+v", found)
	}
	if found, _ := get[[]contract.NetworkSummary](t, h, path("/networks?q=AS16509")); len(found) != 1 {
		t.Errorf("search AS16509 = %+v", found)
	}
	seen := map[int64]bool{}
	cursor := ""
	for i := 0; i < 6; i++ {
		var paged struct {
			Data []contract.NetworkSummary `json:"data"`
			Page contract.Page             `json:"page"`
		}
		target := path("/networks?limit=4")
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := json.Unmarshal(request(h, target).Body.Bytes(), &paged); err != nil {
			t.Fatal(err)
		}
		for _, n := range paged.Data {
			if seen[n.ASN] {
				t.Errorf("AS%d appears on two pages", n.ASN)
			}
			seen[n.ASN] = true
		}
		if paged.Page.NextCursor == nil {
			break
		}
		cursor = *paged.Page.NextCursor
	}
	if len(seen) != 15 {
		t.Errorf("network pagination saw %d of 15", len(seen))
	}
	if p := problem(t, h, http.StatusNotFound, path("/networks/65000")); p.Code != "not_found" {
		t.Errorf("unknown network: %+v", p)
	}
	as, _ := get[contract.NetworkDetail](t, h, path("/networks/AS16509"))
	if as.RIR != "ripencc" || len(as.Incidents) != 1 || !as.Suppressed || len(as.ByIPVersion) != 0 {
		t.Errorf("AS16509 = %+v", as)
	}
	as, _ = get[contract.NetworkDetail](t, h, path("/networks/AS3320"))
	if as.Suppressed || len(as.ByIPVersion) != 2 {
		t.Errorf("AS3320 = %+v", as)
	}
	if as, _ := get[contract.NetworkDetail](t, h, path("/networks/28573")); len(as.RoutingEvents) != 1 {
		t.Errorf("AS28573 routing events = %+v", as.RoutingEvents)
	}

	dns, meta := get[[]contract.TargetStats](t, h, path("/dns"))
	if len(dns) != 4 || meta.Coverage == nil {
		t.Fatalf("dns = %+v", dns)
	}
	for _, d := range dns {
		if d.Slug == "pending-target" {
			t.Errorf("a target under review is listed")
		}
		if d.Slug == "google-dns" && (d.State != contract.StateOperational || d.MedianLatencyMs == nil || d.SuccessRateChange24h == nil || d.NodesReporting != 21 ||
			len(d.IPVersions) != 2 || d.HostDisplay != "8.8.8.8" || len(d.Protocols) != 2) {
			t.Errorf("google-dns = %+v", d)
		}
		if d.Slug == "a-root" && (d.State != contract.StateUnknown || d.SuccessRate != nil) {
			t.Errorf("a-root = %+v", d)
		}
	}
	services, _ := get[[]contract.TargetStats](t, h, path("/services"))
	if len(services) != 1 || services[0].Slug != "example-service" {
		t.Errorf("services = %+v: disabled targets must not be listed", services)
	}
	cloud, _ := get[[]CloudProvider](t, h, path("/cloud"))
	if len(cloud) != 1 || cloud[0].Provider != "aws" || len(cloud[0].Regions) != 2 || cloud[0].Regions[0].State != contract.StateOperational {
		t.Errorf("cloud = %+v", cloud)
	}
	for _, slug := range []string{"pending-target", "disabled-target", "missing"} {
		problem(t, h, http.StatusNotFound, path("/targets/"+slug))
	}
	problem(t, h, http.StatusNotFound, path("/dns/aws-eu-central-1"))
	if tg, _ := get[contract.TargetDetail](t, h, path("/targets/aws-eu-central-1")); tg.Country == nil || tg.ASN == nil || tg.ApprovalBasis != "public_service" || len(tg.ByProtocol) != 1 {
		t.Errorf("aws-eu-central-1 = %+v", tg)
	}

	ixps, meta := get[[]RegistryEntity](t, h, path("/ixps"))
	if len(ixps) != 1 || ixps[0].Slug != e.ixpSlug || ixps[0].Source == nil || len(ixps[0].Observations) != 1 || ixps[0].State != contract.StateUnknown || len(meta.Sources) != 1 {
		t.Errorf("ixps = %+v, sources %+v", ixps, meta.Sources)
	}
	ixp, _ := get[RegistryEntity](t, h, path("/ixps/"+e.ixpSlug))
	if ixp.Name != "Example-IX Frankfurt" || ixp.Lat == nil || len(ixp.Observations) != 1 || ixp.Observations[0].MedianLatencyMs != nil {
		t.Errorf("ixp = %+v", ixp)
	}
	problem(t, h, http.StatusNotFound, path("/ixps/example-dc-ashburn"))
}

func testReplay(t *testing.T, e *env) {
	_, h := e.api(t, nil)
	// The newest measurement of the fixture is 30 seconds older than now.
	at := e.now
	rp, meta := get[Replay](t, h, path("/replay?at="+url.QueryEscape(at.Format(time.RFC3339))))
	if rp.SnapshotAt == nil || !rp.SnapshotAt.Equal(e.now.Add(-10*time.Minute)) {
		t.Fatalf("snapshot_at = %v", rp.SnapshotAt)
	}
	// The snapshot holds online nodes per 1 degree cell. The replay must run
	// them through the same merge as the live view.
	want := map[string]int{fineCellID(50.5, 8.5): 4, fineCellID(48.5, 2.5): 4, coarseCellID(42, -73): 3,
		countryCellID("DE"): 3, countryCellID("JP"): 2}
	got := map[string]int{}
	for _, c := range rp.Globe.Cells {
		got[c.ID] = c.Nodes
	}
	for id, n := range want {
		if got[id] != n {
			t.Errorf("replay cell %s has %d nodes, want %d (%v)", id, got[id], n, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("replay cells = %v", got)
	}
	if rp.Stats.NodesOnline != 19 || rp.Stats.NodesTotal != 21 || rp.Stats.CountriesCovered != 5 || rp.Stats.NetworksObserved != 12 ||
		rp.Stats.MeasurementsPerSec == nil || rp.Stats.ObservedAvailability == nil || rp.Stats.TargetsMonitored != 5 {
		t.Errorf("replay stats = %+v", rp.Stats)
	}
	// Public incidents open at that time: the internal one has a snapshot too.
	if len(rp.Globe.Incidents) != 2 || len(rp.Globe.Countries) != 4 || len(rp.Globe.BGP) != 2 {
		t.Errorf("replay: %d incidents, %d countries, %d bgp", len(rp.Globe.Incidents), len(rp.Globe.Countries), len(rp.Globe.BGP))
	}
	for _, c := range rp.Globe.Countries {
		if c.Code == "BR" {
			t.Errorf("replay lists the withheld group Brazil: %+v", c)
		}
	}
	if meta.Privacy == nil || meta.Privacy.Suppressed == 0 {
		t.Errorf("replay meta.privacy = %+v", meta.Privacy)
	}
	if meta.Freshness == nil || meta.Freshness.State != contract.FreshLive || meta.Coverage == nil || meta.Coverage.Level != contract.CoverageEnough {
		t.Errorf("replay meta: freshness %+v, coverage %+v", meta.Freshness, meta.Coverage)
	}

	// A time with no snapshot and no measurements: nothing is known.
	empty, meta := get[Replay](t, h, path("/replay?at="+url.QueryEscape(e.now.Add(-10*24*time.Hour).Format(time.RFC3339))))
	if empty.SnapshotAt != nil || len(empty.Globe.Cells) != 0 || empty.Stats.MeasurementsPerSec != nil || empty.Stats.ObservedAvailability != nil ||
		empty.Stats.MeasurementsToday != nil || len(empty.Globe.Countries) != 0 {
		t.Errorf("replay of an empty time = %+v", empty)
	}
	if meta.Freshness.State != contract.FreshNoData || meta.Coverage.Level != contract.CoverageInsufficient {
		t.Errorf("replay of an empty time: meta %+v", meta)
	}
}

func testStream(t *testing.T, e *env) {
	a, h := e.api(t, nil)
	code, body := readStream(h, path("/stream?events=stats"), 1500*time.Millisecond)
	if code != http.StatusOK || !strings.Contains(body, "event: heartbeat") || !strings.Contains(body, "retry: 5000") {
		t.Fatalf("stream = %d %q", code, body)
	}
	// The stats poller runs while a client is connected.
	if !strings.Contains(body, "event: stats\ndata: {") || !strings.Contains(body, `"nodes_online":21`) {
		t.Errorf("no stats event on the stream: %q", body)
	}
	if strings.Contains(body, "event: incident") {
		t.Errorf("?events=stats delivered other events")
	}
	if a.d.Broker.Clients() != 0 {
		t.Errorf("%d clients after the stream ended", a.d.Broker.Clients())
	}

	// Pollers only report what happened after their watermark.
	quiet := 0
	for _, p := range a.pollers(e.now) {
		list, err := p.fn(context.Background())
		if err != nil {
			t.Fatalf("poller %s: %v", p.name, err)
		}
		if p.name != eventStats {
			quiet += len(list)
		}
	}
	if quiet != 0 {
		t.Errorf("pollers with a current watermark produced %d events", quiet)
	}
	byName := map[string][]json.RawMessage{}
	pollers := a.pollers(e.now.Add(-72 * time.Hour))
	for _, p := range pollers {
		list, err := p.fn(context.Background())
		if err != nil {
			t.Fatalf("poller %s: %v", p.name, err)
		}
		for _, ev := range list {
			byName[ev.Type] = append(byName[ev.Type], ev.Data)
		}
	}
	if len(byName[eventIncident]) != 4 || len(byName[eventRouting]) != 3 || len(byName[eventStats]) != 1 || len(byName[eventCellActivity]) != 1 {
		t.Fatalf("events = %d incident, %d routing, %d stats, %d cell_activity", len(byName[eventIncident]), len(byName[eventRouting]),
			len(byName[eventStats]), len(byName[eventCellActivity]))
	}
	var activity []contract.CellActivity
	if err := json.Unmarshal(byName[eventCellActivity][0], &activity); err != nil {
		t.Fatal(err)
	}
	// Only the three cells that reach the threshold of three nodes on the
	// grid, and Germany's country cell with four.
	if len(activity) != 4 {
		t.Errorf("cell activity = %+v", activity)
	}
	for _, c := range activity {
		if c.Results < DefaultMinCellNodes {
			t.Errorf("cell activity names a cell below the threshold: %+v", c)
		}
	}
	var inc contract.IncidentSummary
	if err := json.Unmarshal(byName[eventIncident][0], &inc); err != nil || inc.PublicID == "" {
		t.Errorf("incident event = %s", byName[eventIncident][0])
	}
	// A second poll reports nothing twice.
	for _, p := range pollers {
		list, _ := p.fn(context.Background())
		if p.name != eventStats && len(list) != 0 {
			t.Errorf("poller %s repeated %d events", p.name, len(list))
		}
	}
}
