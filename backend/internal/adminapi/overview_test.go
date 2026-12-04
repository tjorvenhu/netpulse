package adminapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

type fakeQueues struct{ queues []core.QueueInfo }

func (f fakeQueues) Queues(context.Context) ([]core.QueueInfo, error) { return f.queues, nil }

type fakeHealth struct {
	components []contract.HealthComponent
	err        error
}

func (f fakeHealth) Components(context.Context) ([]contract.HealthComponent, error) {
	return f.components, f.err
}

// fakeInstances stands in for the health board. Retire runs the audit in a
// transaction of pool, like the board does.
type fakeInstances struct {
	pool *pgxpool.Pool
	list []contract.ServerInstance
}

func (f *fakeInstances) Instances(context.Context) ([]contract.ServerInstance, error) {
	return f.list, nil
}

func (f *fakeInstances) Retire(ctx context.Context, name string, audit func(context.Context, pgx.Tx, map[string]any) error) (contract.ServerInstance, error) {
	for i, in := range f.list {
		if in.Instance != name {
			continue
		}
		if in.State == "reporting" {
			return contract.ServerInstance{}, httpx.Conflict("The process still reports.")
		}
		err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error { return audit(ctx, tx, map[string]any{"instance": name}) })
		if err != nil {
			return contract.ServerInstance{}, err
		}
		f.list = append(f.list[:i], f.list[i+1:]...)
		return in, nil
	}
	return contract.ServerInstance{}, httpx.NotFound("Server process")
}

// A server process that stopped reporting degrades the platform, is an alert
// of the overview and can be retired by an administrator.
func TestServerInstances(t *testing.T) {
	since := contract.T(time.Now().UTC().Add(-10 * time.Minute))
	last := contract.T(time.Now().UTC().Add(-16 * time.Minute))
	fake := &fakeInstances{list: []contract.ServerInstance{
		{Instance: "api-1:1", Self: true, State: "reporting", Components: []string{"api"}, LastReportAt: &last},
		{Instance: "worker-2:1", State: "silent", Components: []string{"ingest"}, LastReportAt: &last, SilentSince: &since},
	}}
	e := newEnv(t, withDeps(func(d *Deps) { fake.pool = d.Pool; d.Instances = fake }))

	var h contract.SystemHealth
	e.get("/system/health").data(t, &h)
	if h.State != contract.StateDegraded || len(h.Instances) != 2 || h.Instances[1].State != "silent" {
		t.Fatalf("health: %s %+v", h.State, h.Instances)
	}
	var o contract.AdminOverview
	e.get("/overview").data(t, &o)
	found := false
	for _, a := range o.Alerts {
		if a.Code == "instance_silent" && a.Params["instance"] == "worker-2:1" && a.Scope == "platform" && a.Href != nil && *a.Href == "/health" {
			found = true
		}
	}
	if !found {
		t.Errorf("no alert for the silent process: %+v", o.Alerts)
	}

	if res := e.do("POST", "/system/instances/worker-2:1/retire", auth.RoleOperator, nil); res.status != 403 {
		t.Errorf("operator retired a process: %d", res.status)
	}
	if res := e.do("POST", "/system/instances/api-1:1/retire", auth.RoleAdministrator, nil); res.status != 409 {
		t.Errorf("retired a reporting process: %d %s", res.status, res.raw)
	}
	if res := e.do("POST", "/system/instances/nobody:1/retire", auth.RoleAdministrator, nil); res.status != 404 {
		t.Errorf("retired an unknown process: %d %s", res.status, res.raw)
	}
	res := e.do("POST", "/system/instances/worker-2:1/retire", auth.RoleAdministrator, nil)
	var in contract.ServerInstance
	res.data(t, &in)
	if res.status != 200 || in.Instance != "worker-2:1" {
		t.Fatalf("retire: %d %s", res.status, res.raw)
	}
	if n := e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'system.instance_retire' AND entity_id = 'worker-2:1' AND actor_type = 'user'`); n != 1 {
		t.Errorf("audit rows: %d", n)
	}
	e.get("/system/health").data(t, &h)
	// Without ClickHouse the rest of the platform is unknown, no longer degraded.
	if h.State != contract.StateUnknown || len(h.Instances) != 1 {
		t.Errorf("after retire: %s %+v", h.State, h.Instances)
	}
}

// fakeScorer stands in for the coverage engine: it keeps what it was given
// and adds a score, a component and one gap of its own.
type fakeScorer struct{ got *contract.CoverageReport }

func (f fakeScorer) Score(_ context.Context, r *contract.CoverageReport) error {
	*f.got = *r
	r.Score = 0.61234567
	r.Components = []contract.CoverageComponent{{Key: "countries", Label: "Countries", Value: 0.5, Weight: 1, Explanation: "test"}}
	r.Gaps.CountriesWithoutNodes = []string{"AQ"}
	return nil
}

func alertTitles(alerts []contract.AdminAlert) []string {
	out := make([]string, len(alerts))
	for i, a := range alerts {
		out[i] = a.Level + "/" + a.Scope + ": " + a.Title
	}
	return out
}

func TestOverview(t *testing.T) {
	e := newEnv(t, withWorld())
	res := e.get("/overview")
	var o contract.AdminOverview
	res.data(t, &o)

	wantNodes := map[string]int{"total": 24, "online": 21, "offline": 1, "quarantined": 1, "pending": 1, "degraded": 0, "maintenance": 0,
		"updating": 0, "revoked": 0, "retired": 0, "platform": 2, "community": 22, "anchors": 2}
	for k, want := range wantNodes {
		if got, ok := o.Nodes[k]; !ok || got != want {
			t.Errorf("nodes.%s = %d (present %v), want %d", k, got, ok, want)
		}
	}
	if len(o.AgentVersions) != 2 || o.AgentVersions[0] != (contract.AgentVersionCount{Version: "1.4.2", Nodes: 18}) ||
		o.AgentVersions[1] != (contract.AgentVersionCount{Version: "1.3.0", Nodes: 6}) {
		t.Errorf("agent_versions: %+v", o.AgentVersions)
	}
	// 21 online nodes with 5 assignments each report once in any 5 minutes.
	m := o.Measurements
	if m.PerSec == nil || *m.PerSec != 0.35 || m.Today == nil || *m.Today < 0 || *m.Today > int64(e.world.Measurements) ||
		m.FailedShare1h == nil || *m.FailedShare1h <= 0 || *m.FailedShare1h >= 0.5 {
		t.Errorf("measurements: per_sec %v today %v failed_share_1h %v", m.PerSec, m.Today, m.FailedShare1h)
	}
	s := o.Scheduler
	if s.LastRunAt == nil || !s.LastRunAt.Time.Equal(e.now.Add(-10*time.Minute)) || s.LastRunStatus != "success" || s.AssignmentsActive != 105 ||
		s.JobsQueued != 0 || s.Backlog != 0 {
		t.Errorf("scheduler: %+v", s)
	}
	p := o.Pipeline
	if p.QueueDepth != nil || p.IngestLagSec == nil || *p.IngestLagSec < 0 || *p.IngestLagSec > 120 {
		t.Errorf("pipeline: queue_depth %v ingest_lag_sec %v", p.QueueDepth, p.IngestLagSec)
	}
	if !strings.Contains(string(res.raw), `"queue_depth":null`) || !strings.Contains(string(res.raw), `"score":null`) {
		t.Errorf("values without a source must be null: %s", res.raw)
	}
	st := o.Storage
	if st.PostgresBytes == nil || *st.PostgresBytes <= 0 || st.ClickHouseBytes == nil || *st.ClickHouseBytes <= 0 || st.ClickHouseRows == nil ||
		*st.ClickHouseRows < int64(e.world.Measurements) || st.CompressionRatio == nil || *st.CompressionRatio <= 0 {
		t.Errorf("storage: %+v", st)
	}
	if o.Incidents.Open != 3 || o.Incidents.BySeverity["major"] != 1 || o.Incidents.BySeverity["minor"] != 2 || len(o.Incidents.BySeverity) != 2 {
		t.Errorf("incidents: %+v", o.Incidents)
	}
	if len(o.Feeds) != 2 || o.Feeds[0].ID != "dbip" || o.Feeds[0].Health != "ok" || o.Feeds[0].LastSuccessAt == nil ||
		o.Feeds[1].ID != "peeringdb" || o.Feeds[1].Health != "degraded" {
		t.Errorf("feeds: %+v", o.Feeds)
	}
	if o.Traffic.EstimatedBytesDay == nil || *o.Traffic.EstimatedBytesDay <= 0 || *o.Traffic.EstimatedBytesDay > int64(e.world.Measurements)*600 {
		t.Errorf("traffic: %v", o.Traffic.EstimatedBytesDay)
	}
	if o.Coverage.Score != nil || o.Coverage.Countries != 5 || o.Coverage.ASNs != 12 {
		t.Errorf("coverage: %+v", o.Coverage)
	}

	// Alerts: the highest level first, within a level the platform first.
	want := []string{
		"critical/internet: Quad9 resolution failures from Germany",
		"warning/platform: 1 node is quarantined",
		"info/platform: 1 node waits for approval",
		"info/platform: 1 target waits for review",
		"info/platform: The feed PeeringDB is degraded",
		"info/internet: Elevated latency in France",
		"info/internet: Ingest lag INTERNAL-ONLY-MARKER",
	}
	got := alertTitles(o.Alerts)
	if len(got) != len(want) {
		t.Fatalf("alerts: %v, want %v", got, want)
	}
	seen := map[string]bool{}
	for _, a := range got {
		seen[a] = true
	}
	for _, a := range want {
		if !seen[a] {
			t.Errorf("alert %q is missing in %v", a, got)
		}
	}
	rank := map[string]int{"critical/platform": 0, "critical/internet": 1, "warning/platform": 2, "warning/internet": 3, "info/platform": 4, "info/internet": 5}
	for i := 1; i < len(o.Alerts); i++ {
		if rank[o.Alerts[i].Level+"/"+o.Alerts[i].Scope] < rank[o.Alerts[i-1].Level+"/"+o.Alerts[i-1].Scope] {
			t.Errorf("alerts are not ordered by priority: %v", got)
		}
	}
	if href := o.Alerts[0].Href; href == nil || *href != "/incidents/"+e.world.Incidents[0].ID.String() {
		t.Errorf("href of the incident alert: %v", href)
	}
	if href := o.Alerts[1].Href; href == nil || *href != "/nodes?status=quarantined" {
		t.Errorf("href of the quarantine alert: %v", href)
	}
	if a := o.Alerts[1]; a.Code != "nodes_quarantined" || a.Params["count"] != float64(1) {
		t.Errorf("code and params of the quarantine alert: %q %v", a.Code, a.Params)
	}
	for _, a := range o.Alerts {
		if a.Code == "" || a.Params == nil {
			t.Errorf("alert without code or params: %+v", a)
		}
	}
}

func TestOverviewWithDependencies(t *testing.T) {
	var given contract.CoverageReport
	e := newEnv(t, withWorld(), withDeps(func(d *Deps) {
		d.Queues = fakeQueues{[]core.QueueInfo{{Name: "results", Depth: 3}, {Name: "heartbeats", Depth: 4}}}
		d.Coverage = fakeScorer{&given}
		d.Health = fakeHealth{components: []contract.HealthComponent{
			{ID: "ingest", Name: "Ingest", State: contract.StateOutage, Detail: "No worker is running."},
			{ID: "scheduler", Name: "Scheduler", State: contract.StateOperational}}}
	}))
	e.exec(`INSERT INTO scheduler_runs (id, started_at, finished_at, trigger, status, error) VALUES ($1, $2, $2, 'interval', 'failed', 'deadlock detected')`,
		uuid.Must(uuid.NewV7()), e.now.Add(-time.Minute))
	e.exec(`INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, status, not_before, not_after) VALUES
		($1, $4, $5, 'ping', 'queued', $6, $7), ($2, $4, $5, 'ping', 'queued', $7, $8), ($3, $4, $5, 'ping', 'queued', $9, $6)`,
		uuid.New(), uuid.New(), uuid.New(), e.world.Nodes[0].ID, e.world.Target("cloudflare-dns").ID,
		e.now.Add(-time.Minute), e.now.Add(5*time.Minute), e.now.Add(10*time.Minute), e.now.Add(-time.Hour))
	var o contract.AdminOverview
	e.get("/overview").data(t, &o)
	if o.Pipeline.QueueDepth == nil || *o.Pipeline.QueueDepth != 7 {
		t.Errorf("queue_depth: %v, want 7", o.Pipeline.QueueDepth)
	}
	if o.Coverage.Score == nil || *o.Coverage.Score != 0.6123 || o.Coverage.Countries != 5 || given.Totals.NodesOnline != 21 {
		t.Errorf("coverage: %+v (scorer was given %+v)", o.Coverage, given.Totals)
	}
	// One job is due, one is scheduled for later, one has expired.
	if o.Scheduler.LastRunStatus != "failed" || o.Scheduler.JobsQueued != 2 || o.Scheduler.Backlog != 1 {
		t.Errorf("scheduler: %+v", o.Scheduler)
	}
	got := alertTitles(o.Alerts)
	if len(got) < 3 || got[0] != "critical/platform: The last scheduler run failed" || got[1] != "critical/platform: Ingest is down" ||
		got[2] != "critical/internet: Quad9 resolution failures from Germany" || o.Alerts[0].Detail != "deadlock detected" {
		t.Errorf("alerts: %v", got)
	}
}

func TestSystemHealth(t *testing.T) {
	states := func(h contract.SystemHealth) string {
		var out []string
		for _, c := range h.Components {
			out = append(out, c.ID+"="+c.State)
			if c.Name == "" || c.Metrics == nil || c.CheckedAt.Time.IsZero() {
				t.Errorf("component %s is incomplete: %+v", c.ID, c)
			}
		}
		return strings.Join(out, " ")
	}
	t.Run("own checks", func(t *testing.T) {
		e := newEnv(t, withWorld())
		var h contract.SystemHealth
		res := e.get("/system/health")
		res.data(t, &h)
		if h.State != "operational" || states(h) != "api=operational postgres=operational clickhouse=operational" {
			t.Errorf("health: %s %s", h.State, states(h))
		}
		if h.Version != "1.2.3" || h.Commit != "abc1234" || !h.StartedAt.Time.Equal(e.now.Add(-time.Hour)) {
			t.Errorf("build: %s %s %v", h.Version, h.Commit, h.StartedAt)
		}
		if up, ok := h.Components[0].Metrics["uptime_sec"].(float64); !ok || up != 3600 {
			t.Errorf("uptime: %v", h.Components[0].Metrics)
		}
		if _, ok := h.Components[1].Metrics["latency_ms"]; !ok {
			t.Errorf("postgres metrics: %v", h.Components[1].Metrics)
		}
	})
	t.Run("server components", func(t *testing.T) {
		e := newEnv(t, withWorld(), withDeps(func(d *Deps) {
			d.Health = fakeHealth{components: []contract.HealthComponent{
				{ID: "scheduler", Name: "Scheduler", State: contract.StateDegraded, Detail: "Runs take long.", CheckedAt: contract.T(time.Now())},
				{ID: "postgres", Name: "Not ours", State: contract.StateOutage, CheckedAt: contract.T(time.Now())}}}
		}))
		var h contract.SystemHealth
		e.get("/system/health").data(t, &h)
		if h.State != "degraded" || states(h) != "api=operational postgres=operational clickhouse=operational scheduler=degraded" {
			t.Errorf("health: %s %s", h.State, states(h))
		}
	})
	t.Run("without ClickHouse and with a failing source", func(t *testing.T) {
		e := newEnv(t, withDeps(func(d *Deps) { d.Health = fakeHealth{err: errors.New("boom")} }))
		var h contract.SystemHealth
		res := e.get("/system/health")
		res.data(t, &h)
		if h.State != "unknown" || states(h) != "api=operational postgres=operational clickhouse=unknown server=unknown" {
			t.Errorf("health: %s %s", h.State, states(h))
		}
		if strings.Contains(string(res.raw), "boom") {
			t.Error("the answer carries an internal error text")
		}
	})
}

func TestSearch(t *testing.T) {
	e := newEnv(t, withWorld())
	search := func(role auth.Role, query string) []SearchResult {
		t.Helper()
		res := e.do("GET", "/search?"+query, role, nil)
		if res.status != 200 {
			t.Fatalf("search %s: %d %s", query, res.status, res.raw)
		}
		var out SearchResponse
		res.data(t, &out)
		return out.Results
	}
	kinds := func(hits []SearchResult) string {
		var out []string
		for _, h := range hits {
			out = append(out, h.Kind)
		}
		return strings.Join(out, ",")
	}

	hits := search(auth.RoleAnalyst, "q=quad9")
	if kinds(hits) != "target,incident,asn" || hits[0].Title != "Quad9" || hits[0].Href != "/targets/"+e.world.Target("quad9-dns").ID.String() ||
		!strings.Contains(hits[1].Title, "Quad9 resolution failures") || hits[2].Title != "AS19281 Quad9" || hits[2].Href != "/nodes?asn=19281" {
		t.Errorf("q=quad9: %+v", hits)
	}
	// Capped per kind: ten nodes sit in Germany, six of them in Frankfurt.
	hits = search(auth.RoleAnalyst, "q=frankfurt")
	if kinds(hits) != "node,node,node,node,node" {
		t.Errorf("q=frankfurt: %s", kinds(hits))
	}
	hits = search(auth.RoleAnalyst, "q=frankfurt&limit=20")
	if len(hits) != 6 || hits[0].Subtitle == "" || !strings.HasPrefix(hits[0].Href, "/nodes/") {
		t.Errorf("q=frankfurt&limit=20: %d hits %+v", len(hits), hits)
	}
	node := e.world.Nodes[3]
	for _, q := range []string{node.IPv4, node.ID.String(), node.PublicID, strings.ToLower(node.Name)} {
		hits = search(auth.RoleAnalyst, "q="+q)
		if len(hits) != 1 || hits[0].Kind != "node" || hits[0].ID != node.ID.String() || hits[0].Title != node.Name {
			t.Errorf("q=%s: %+v", q, hits)
		}
	}
	if hits = search(auth.RoleAnalyst, "q=as3320"); kinds(hits) != "asn" || hits[0].ID != "3320" {
		t.Errorf("q=as3320: %+v", hits)
	}
	if hits = search(auth.RoleAnalyst, "q=telekom"); !strings.Contains(kinds(hits), "asn") {
		t.Errorf("q=telekom: %+v", hits)
	}
	if hits = search(auth.RoleAnalyst, "q=internal-only"); kinds(hits) != "incident" {
		t.Errorf("q=internal-only: %+v", hits)
	}
	if hits = search(auth.RoleAnalyst, "q=NP-"+e.world.Incidents[0].PublicID[3:]); kinds(hits) != "incident" || hits[0].ID != e.world.Incidents[0].ID.String() {
		t.Errorf("search by public ID: %+v", hits)
	}
	if hits = search(auth.RoleAnalyst, "q=100%25"); len(hits) != 0 {
		t.Errorf("a percent sign matched everything: %d hits", len(hits))
	}

	// Users are for those who may read users.
	reader, _ := auth.MinRole(auth.PermUsersRead)
	if hits = search(reader, "q=example.org&limit=20"); !strings.Contains(kinds(hits), "user") {
		t.Errorf("%s searches users: %s", reader, kinds(hits))
	}
	if reader != auth.RoleAnalyst {
		if hits = search(auth.RoleAnalyst, "q=example.org&limit=20"); strings.Contains(kinds(hits), "user") {
			t.Errorf("an analyst found users: %+v", hits)
		}
	}
	for _, q := range []string{"", "q=a", "q=" + strings.Repeat("x", 101), "q=abc&limit=50"} {
		if res := e.do("GET", "/search?"+q, auth.RoleAnalyst, nil); res.status != 400 {
			t.Errorf("search %q: %d, want 400", q, res.status)
		}
	}
}

func TestCoverage(t *testing.T) {
	t.Run("without the coverage engine", func(t *testing.T) {
		e := newEnv(t, withWorld())
		res := e.do("GET", "/coverage", auth.RoleAnalyst, nil)
		if res.status != 503 || res.code() != "unavailable" || !strings.Contains(string(res.raw), "Deps.Coverage") {
			t.Errorf("coverage without a scorer: %d %s", res.status, res.raw)
		}
	})
	t.Run("with a scorer", func(t *testing.T) {
		var given contract.CoverageReport
		e := newEnv(t, withWorld(), withDeps(func(d *Deps) { d.Coverage = fakeScorer{&given} }))
		res := e.get("/coverage")
		var r contract.CoverageReport
		res.data(t, &r)
		ipv6 := 0
		for _, n := range e.world.Nodes {
			if n.Online() && n.HasIPv6 {
				ipv6++
			}
		}
		want := contract.CoverageTotals{NodesOnline: 21, Countries: 5, ASNs: 12, IPv6Nodes: ipv6, ResidentialNodes: 12, MobileNodes: 4}
		if r.Totals != want || given.Totals != want {
			t.Errorf("totals: %+v, scorer was given %+v, want %+v", r.Totals, given.Totals, want)
		}
		if r.Score != 0.61234567 || len(r.Components) != 1 || len(r.Gaps.CountriesWithoutNodes) != 1 {
			t.Errorf("the part of the scorer: score %v, %d components, %v", r.Score, len(r.Components), r.Gaps.CountriesWithoutNodes)
		}
		// Deutsche Telekom has 4 of the 21 reporting nodes.
		if len(r.Gaps.OverrepresentedASNs) != 1 || r.Gaps.OverrepresentedASNs[0] != (contract.OverrepresentedASN{ASN: 3320, Name: "Deutsche Telekom AG", Share: 0.1905}) {
			t.Errorf("overrepresented_asns: %+v", r.Gaps.OverrepresentedASNs)
		}
		var missing []string
		for _, m := range r.Gaps.MissingNetworkTypes {
			missing = append(missing, m.Country+" "+m.NetworkType)
		}
		if strings.Join(missing, ", ") != "BR DC, BR MOB, FR MOB, JP DC, US MOB" {
			t.Errorf("missing_network_types: %v", missing)
		}
		under := map[string]contract.TargetUnderObserved{}
		for _, u := range r.Gaps.TargetsUnderObserved {
			under[u.Name] = u
		}
		if len(under) != 2 || under["A Root Server"].Nodes != 0 || under["A Root Server"].Wanted != 3 || under["Example Service"].TargetID != e.world.Target("example-service").ID.String() {
			t.Errorf("targets_under_observed: %+v", r.Gaps.TargetsUnderObserved)
		}
		if len(given.Gaps.TargetsUnderObserved) != 2 || len(given.Gaps.MissingNetworkTypes) != 5 {
			t.Errorf("the scorer was not given the gaps: %+v", given.Gaps)
		}
		if !strings.Contains(string(res.raw), `"underrepresented_countries":[]`) {
			t.Errorf("an empty gap list must be [], not null: %s", res.raw)
		}
	})
}

func TestRegionsAndNetworks(t *testing.T) {
	e := newEnv(t, withWorld())
	var regions []RegionSummary
	e.get("/regions").data(t, &regions)
	var got []string
	total := 0
	for _, r := range regions {
		got = append(got, *r.Country)
		total += r.Nodes
		sum := 0
		for _, n := range r.Status {
			sum += n
		}
		if sum != r.Nodes || len(r.Status) != len(nodeStatuses) || r.Level != "country" || r.City != "" || r.RegionName != "" || r.Continent == nil ||
			len(r.NodeNames) == 0 || len(r.NodeNames) > 10 {
			t.Errorf("region %s: %+v", *r.Country, r)
		}
	}
	if strings.Join(got, ",") != "BR,DE,FR,JP,US" || total != 24 {
		t.Fatalf("countries: %v with %d nodes", got, total)
	}
	de, us, br := regions[1], regions[4], regions[0]
	if de.Nodes != 10 || de.Status["online"] != 9 || de.Status["offline"] != 1 || de.ASNs != 3 || *de.Continent != "EU" || len(de.NodeNames) != 10 ||
		us.Nodes != 6 || us.Status["quarantined"] != 1 || br.Status["pending"] != 1 || br.Status["online"] != 1 {
		t.Errorf("DE %+v, US %+v, BR %+v", de, us, br)
	}
	ipv6 := 0
	for _, n := range e.world.Nodes {
		if n.Country == "DE" && n.HasIPv6 {
			ipv6++
		}
	}
	if de.IPv6Nodes != ipv6 {
		t.Errorf("DE ipv6_nodes: %d, want %d", de.IPv6Nodes, ipv6)
	}

	e.get("/regions?level=city&country=DE").data(t, &regions)
	cities := map[string]int{}
	for _, r := range regions {
		cities[r.City] = r.Nodes
	}
	if len(regions) != 3 || cities["Frankfurt am Main"] != 6 || cities["Berlin"] != 2 || cities["Munich"] != 2 {
		t.Errorf("cities of DE: %v", cities)
	}
	var walked []string
	for cursor, pages := "", 0; ; pages++ {
		var page []RegionSummary
		res := e.get("/regions?level=city&limit=2&cursor=" + cursor)
		res.data(t, &page)
		for _, r := range page {
			walked = append(walked, *r.Country+"/"+r.City)
		}
		if cursor, _ = res.page(t); cursor == "" {
			break
		}
		if pages > 20 {
			t.Fatal("the cursor does not end")
		}
	}
	// Frankfurt, Berlin, Munich, Paris, New York, Seattle, Ashburn, Tokyo, Sao Paulo, Rio de Janeiro.
	seen := map[string]bool{}
	for _, c := range walked {
		seen[c] = true
	}
	if len(walked) != 10 || len(seen) != 10 || !seen["US/Ashburn"] || !seen["BR/Rio de Janeiro"] {
		t.Errorf("cursor walk over the cities: %v", walked)
	}
	e.get("/regions?level=region").data(t, &regions)
	total = 0
	for _, r := range regions {
		total += r.Nodes
	}
	if total != 24 || len(regions) < 5 {
		t.Errorf("regions: %d rows with %d nodes", len(regions), total)
	}
	res := e.get("/regions?level=city&limit=2")
	next, _ := res.page(t)
	for path, status := range map[string]int{"/regions?level=country&cursor=" + next: 400, "/regions?level=street": 400, "/regions?country=Germany": 400,
		"/networks?cursor=nope": 400} {
		if res := e.do("GET", path, auth.RoleAnalyst, nil); res.status != status {
			t.Errorf("GET %s: %d, want %d", path, res.status, status)
		}
	}

	var networks []NetworkSummary
	e.get("/networks").data(t, &networks)
	total = 0
	for _, n := range networks {
		total += n.Nodes
		sum := 0
		for _, c := range n.Status {
			sum += c
		}
		if sum != n.Nodes || n.Name == "" || n.Countries != 1 || len(n.NodeNames) != n.Nodes {
			t.Errorf("network %d: %+v", n.ASN, n)
		}
	}
	var asns []int64
	for _, n := range networks {
		asns = append(asns, n.ASN)
	}
	wantASNs := []int64{3320, 6805, 24940, 701, 3215, 7922, 16509, 28573, 2516, 4713, 12322, 16276}
	if len(asns) != len(wantASNs) || total != 24 {
		t.Fatalf("networks: %v with %d nodes", asns, total)
	}
	for i := range wantASNs {
		if asns[i] != wantASNs[i] {
			t.Fatalf("networks are not ordered by nodes, then number: %v, want %v", asns, wantASNs)
		}
	}
	if networks[0].Nodes != 4 || networks[0].Name != "Deutsche Telekom AG" || networks[3].Status["quarantined"] != 1 {
		t.Errorf("networks: %+v, %+v", networks[0], networks[3])
	}
	var walkedASNs []int64
	for cursor, pages := "", 0; ; pages++ {
		var page []NetworkSummary
		res := e.get("/networks?limit=5&cursor=" + cursor)
		res.data(t, &page)
		for _, n := range page {
			walkedASNs = append(walkedASNs, n.ASN)
		}
		if cursor, _ = res.page(t); cursor == "" {
			break
		}
		if pages > 10 {
			t.Fatal("the cursor does not end")
		}
	}
	if len(walkedASNs) != len(wantASNs) {
		t.Fatalf("cursor walk over the networks: %v", walkedASNs)
	}
	for i := range wantASNs {
		if walkedASNs[i] != wantASNs[i] {
			t.Fatalf("cursor walk over the networks: %v, want %v", walkedASNs, wantASNs)
		}
	}
	e.get("/networks?country=US").data(t, &networks)
	if len(networks) != 3 || networks[0].ASN != 701 || networks[2].ASN != 16509 {
		t.Errorf("networks of the US: %+v", networks)
	}
}

type sseEvent struct{ typ, data string }

// openStream reads one SSE stream and hands every event to a channel.

func openStream(t *testing.T, ctx context.Context, url, cookie string) <-chan sseEvent {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: cookie})
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream %s: %d %s", url, res.StatusCode, res.Header.Get("Content-Type"))
	}
	out := make(chan sseEvent, 256)
	go func() {
		defer res.Body.Close()
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.typ = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				ev.data = line[len("data: "):]
			case line == "" && ev.typ != "":
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
				ev = sseEvent{}
			}
		}
	}()
	return out
}

func TestAdminStream(t *testing.T) {
	e := newEnv(t, withWorld())
	// The public API shares the broker and opens it without Internal.
	public := http.NewServeMux()
	public.HandleFunc("GET /public/stream", func(w http.ResponseWriter, r *http.Request) {
		_ = e.api.d.Broker.Handler(sse.HandlerOptions{})(w, r)
	})
	public.Handle("/", e.mux)
	srv := httptest.NewServer(public)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if res := e.request("GET", "/stream", "", nil); res.status != 401 {
		t.Fatalf("stream without a session: %d", res.status)
	}
	admin := openStream(t, ctx, srv.URL+Prefix+"/stream?events=node,heartbeat,marker", e.tokens[auth.RoleAnalyst])
	pub := openStream(t, ctx, srv.URL+"/public/stream", "")
	wait := func(name string, ch <-chan sseEvent, match func(sseEvent) bool) []sseEvent {
		t.Helper()
		var seen []sseEvent
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("%s stream closed, saw %v", name, seen)
				}
				seen = append(seen, ev)
				if match(ev) {
					return seen
				}
			case <-ctx.Done():
				t.Fatalf("%s stream: timed out, saw %v", name, seen)
			}
		}
	}
	isHeartbeat := func(ev sseEvent) bool { return ev.typ == "heartbeat" }
	wait("admin", admin, isHeartbeat)
	wait("public", pub, isHeartbeat)

	node := e.world.Nodes[4]
	if res := e.do("POST", "/nodes/"+node.ID.String()+"/actions", auth.RoleOperator, map[string]any{"action": "quarantine", "reason": "stream test"}); res.status != 200 {
		t.Fatalf("quarantine: %d %s", res.status, res.raw)
	}
	// The poller reports what changes after its first reading, which it
	// takes when the first client connects. Should the action have been
	// faster than that reading, touching the node again makes it visible.
	var got contract.NodeStreamEvent
	found := false
	for attempt := 0; attempt < 3 && !found; attempt++ {
		if attempt > 0 {
			e.exec(`UPDATE nodes SET updated_at = now() WHERE id = $1`, node.ID)
		}
		timeout := time.After(2*nodePollEvery + time.Second)
		for waiting := true; waiting && !found; {
			select {
			case ev, ok := <-admin:
				if !ok {
					t.Fatal("admin stream closed")
				}
				found = ev.typ == "node" && json.Unmarshal([]byte(ev.data), &got) == nil && got.ID == node.ID.String()
			case <-timeout:
				waiting = false
			}
		}
	}
	if !found {
		t.Fatal("no node event for the quarantined node on the admin stream")
	}
	if got.Name != node.Name || got.Status != "quarantined" || got.LastHeartbeatAt == nil {
		t.Errorf("node event: %+v", got)
	}

	// A public event after it marks the point up to which the public stream
	// must not have seen anything about nodes.
	marker, err := sse.NewEvent("marker", map[string]string{"test": "done"}, false)
	if err != nil {
		t.Fatal(err)
	}
	e.api.d.Broker.Publish(marker)
	for _, ev := range wait("public", pub, func(ev sseEvent) bool { return ev.typ == "marker" }) {
		if ev.typ == "node" || ev.typ == "measurement" || strings.Contains(ev.data, node.Name) || strings.Contains(ev.data, node.ID.String()) {
			t.Errorf("the public stream received an internal event: %+v", ev)
		}
	}
	wait("admin", admin, func(ev sseEvent) bool { return ev.typ == "marker" })
}
