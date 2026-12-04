// Package e2e is the end-to-end test of NetPulse: server, stores and agents
// as real processes in Docker, real measurements against a controlled target,
// an outage that becomes an incident and goes away again, a node that goes
// offline and comes back, and the emergency stop. See README.md.
package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// agentSpec is one agent container and what the fixed GeoIP table
// (geoip.json) says about its network.
type agentSpec struct {
	service  string
	asn      int64
	country  string
	city     string
	netType  string
	lat, lon float64
}

var agentSpecs = []agentSpec{
	{"agent-a", 65001, "DE", "Frankfurt am Main", "RES", 50.1109, 8.6821},
	{"agent-b", 65002, "DE", "Frankfurt am Main", "DC", 50.1213, 8.6974},
	{"agent-c", 65003, "DE", "Frankfurt am Main", "MOB", 50.1027, 8.6439},
	{"agent-d", 65004, "FR", "Paris", "RES", 48.8566, 2.3522},
	{"agent-e", 65005, "US", "New York", "DC", 40.7128, -74.0060},
}

// The measurement types of the test plans, with the plan params.
var planTypes = []struct {
	typ    string
	params map[string]any
}{
	{"http", map[string]any{"scheme": "http", "path": "/"}},
	{"dns", map[string]any{"qname": "www.e2e-target.net", "qtype": "A"}},
	{"tcp", map[string]any{}},
	{"ping", map[string]any{"count": 3, "interval_ms": 200}},
}

const (
	adminPrefix     = "/api/admin/v1"
	bootstrapEmail  = "admin@e2e.netpulse.example"
	heartbeatSec    = 10 // agent.heartbeat_interval_sec set by the test
	offlineGraceSec = 15 // NETPULSE_NODE_OFFLINE_GRACE, server default
	planIntervalSec = 30
)

// Settings that shorten the loops so the scenario fits into minutes. They
// are written to system_settings (the admin API only knows a short list of
// keys, see manage/settings.go). Everything else keeps its default.
var timingSettings = map[string]string{
	// Detector: pass every 15 s over the last two complete minutes.
	"intelligence.interval_sec":          "15",
	"intelligence.watermark_sec":         "45",
	"intelligence.window_sec":            "120",
	"intelligence.recent_sec":            "60",
	"intelligence.open_min_duration_sec": "20",
	"intelligence.recovery_sec":          "60",
	// Fresh nodes and targets are in warm-up for 48 h by default and then
	// count only a quarter. One minute lets the five test nodes count as
	// reliable observers. Baselines are not seeded: the detector judges by
	// its warm-up rule (hard failure, at least 3 independent ASNs).
	"intelligence.warmup_sec": "60",
	// Incident engine: pass every 10 s, confirm after one minute, resolve
	// after one quiet minute in monitoring.
	"incidents.interval_sec":             "10",
	"incidents.confirm_min_duration_sec": "60",
	"incidents.recovery_window_sec":      "60",
}

// run holds what the steps learn about the stack.
type run struct {
	s      *stack
	ctx    context.Context
	admin  *api
	public *api

	targetID, controlID string
	planIDs             []string
	nodes               map[string]nodeInfo // by service

	report report
	sc     scenarioState // TestScenarios only
}

type nodeInfo struct {
	ID, Name, PublicID string
	spec               agentSpec
}

// report is what the test observed, written to artifacts/<project>/report.json.
type report struct {
	Project          string              `json:"project"`
	StartedAt        time.Time           `json:"started_at"`
	Steps            []stepTiming        `json:"steps"`
	Migrations       any                 `json:"migrations,omitempty"`
	Nodes            []map[string]any    `json:"nodes,omitempty"`
	Assignments      int                 `json:"assignments"`
	Measurements     map[string]any      `json:"measurements,omitempty"`
	Rollups          map[string]any      `json:"rollups,omitempty"`
	Overview         map[string]any      `json:"overview,omitempty"`
	GlobeCells       []map[string]any    `json:"globe_cells,omitempty"`
	Anomalies        []map[string]any    `json:"anomalies,omitempty"`
	Incident         map[string]any      `json:"incident,omitempty"`
	IncidentStates   []stateChange       `json:"incident_states,omitempty"`
	IncidentTimeline []map[string]any    `json:"incident_timeline,omitempty"`
	Outage           map[string]string   `json:"outage,omitempty"`
	Offline          map[string]any      `json:"offline,omitempty"`
	Emergency        map[string]any      `json:"emergency,omitempty"`
	Scenarios        map[string]any      `json:"scenarios,omitempty"`
	Notes            []string            `json:"notes,omitempty"`
	Extra            map[string][]string `json:"extra,omitempty"`
}

type stepTiming struct {
	Name     string  `json:"name"`
	Seconds  float64 `json:"seconds"`
	Passed   bool    `json:"passed"`
	Finished string  `json:"finished"`
}

type stateChange struct {
	Status string `json:"status"`
	SeenAt string `json:"seen_at"`
}

func TestEndToEnd(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_E2E") != "1" {
		t.Skip("end-to-end test: set NETPULSE_TEST_E2E=1 (needs Docker, takes about 15 minutes)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	s := newStack(t)
	r := &run{s: s, ctx: ctx, nodes: map[string]nodeInfo{}}
	r.report.Project, r.report.StartedAt = s.project, s.start.UTC()
	s.logf("compose project %s", s.project)

	r.cleanupAtEnd(t)
	r.runSteps(t, []step{
		{"1_stack_starts", r.stepStack},
		{"2_admin_signs_in", r.stepAdmin},
		{"3_targets_and_plans", r.stepConfigure},
		{"4_agents_enroll", r.stepEnroll},
		{"5_scheduler_assigns", r.stepSchedule},
		{"6_measurements_stored", r.stepMeasurements},
		{"7_admin_node_views", r.stepAdminViews},
		{"8_public_api", r.stepPublic},
		{"9_outage_opens_incident", r.stepOutage},
		{"10_recovery_resolves_incident", r.stepRecovery},
		{"11_node_offline_and_back", r.stepOffline},
		{"12_emergency_stop", r.stepEmergencyStop},
	})
	s.logf("all steps passed in %s", time.Since(s.start).Round(time.Second))
}

type step struct {
	name string
	fn   func(t *testing.T)
}

// cleanupAtEnd writes logs and report and removes the stack when the test
// ends.
func (r *run) cleanupAtEnd(t *testing.T) {
	s := r.s
	t.Cleanup(func() {
		dir := s.dumpLogs()
		r.writeReport(dir)
		if os.Getenv("NETPULSE_E2E_KEEP") == "1" {
			s.logf("NETPULSE_E2E_KEEP=1: stack %s left running, remove it with: docker compose -p %s -f tests/e2e/compose.yml down -v", s.project, s.project)
			return
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer dcancel()
		if _, err := s.compose(dctx, "down", "-v", "--remove-orphans", "--timeout", "5"); err != nil {
			t.Errorf("teardown: %v", err)
		}
	})
}

// runSteps runs the steps in order and stops at the first that fails.
func (r *run) runSteps(t *testing.T, steps []step) {
	for _, st := range steps {
		begin := time.Now()
		ok := t.Run(st.name, st.fn)
		r.report.Steps = append(r.report.Steps, stepTiming{Name: st.name, Seconds: math.Round(time.Since(begin).Seconds()*10) / 10,
			Passed: ok, Finished: time.Now().UTC().Format(time.RFC3339)})
		if !ok {
			t.Fatalf("step %s failed, later steps skipped", st.name)
		}
	}
}

func (r *run) note(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.report.Notes = append(r.report.Notes, msg)
	r.s.logf("%s", msg)
}

func (r *run) writeReport(dir string) {
	if dir == "" {
		return
	}
	b, err := json.MarshalIndent(r.report, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "report.json"), b, 0o644)
	r.s.logf("logs and report: %s", dir)
}

// ---------------------------------------------------------------------------
// 1. Stack
// ---------------------------------------------------------------------------

func (r *run) stepStack(t *testing.T) {
	s := r.s
	if os.Getenv("NETPULSE_E2E_SKIP_BUILD") != "1" {
		s.logf("building images (server, agent, target)")
		bctx, cancel := context.WithTimeout(r.ctx, 30*time.Minute)
		s.mustCompose(bctx, "build", "server", "agent-a", "target")
		cancel()
	}
	s.logf("starting stores, server and targets")
	s.mustCompose(r.ctx, "up", "-d", "--no-build", "--wait", "--wait-timeout", "300",
		"postgres", "clickhouse", "nats", "server", "target", "control")
	out := strings.TrimSpace(s.mustCompose(r.ctx, "port", "server", "8080"))
	if out == "" {
		t.Fatal("server has no published port")
	}
	base := "http://" + strings.Fields(out)[0]
	r.admin, r.public = newAPI(base), newAPI(base)
	s.logf("server published at %s", base)

	err := eventually(r.ctx, 3*time.Minute, 2*time.Second, func() error {
		raw, err := r.public.do(r.ctx, http.MethodGet, "/readyz", nil)
		if err != nil {
			return err
		}
		var ready struct {
			Status string            `json:"status"`
			Checks map[string]string `json:"checks"`
		}
		if err := json.Unmarshal(raw, &ready); err != nil {
			return err
		}
		if ready.Status != "ready" || ready.Checks["migrations"] != "ok" {
			return fmt.Errorf("readyz: %s", raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := s.serverLogLines(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if l["msg"] == "migrations applied" {
			r.report.Migrations = map[string]any{"postgres": l["postgres"], "clickhouse": l["clickhouse"]}
		}
	}
	if r.report.Migrations == nil {
		t.Fatal("server log has no \"migrations applied\" line")
	}
	s.logf("ready, migrations applied: %v", r.report.Migrations)
}

// ---------------------------------------------------------------------------
// 2. Admin session
// ---------------------------------------------------------------------------

func (r *run) stepAdmin(t *testing.T) {
	lines, err := r.s.serverLogLines(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var password string
	for _, l := range lines {
		if p, ok := l["one_time_password"].(string); ok && l["email"] == bootstrapEmail {
			password = p
		}
	}
	if password == "" {
		t.Fatal("no bootstrap password in the server log")
	}
	if err := r.admin.adminSignIn(r.ctx, bootstrapEmail, password); err != nil {
		t.Fatal(err)
	}
	r.s.logf("bootstrap admin signed in: password changed, TOTP enrolled")
}

// ---------------------------------------------------------------------------
// 3. Settings, targets, plans, enrollment token
// ---------------------------------------------------------------------------

func (r *run) stepConfigure(t *testing.T) {
	ctx, a := r.ctx, r.admin

	// The built-in catalog is loaded by the scheduler role at start. It has
	// to be in the database before it is switched off below.
	err := eventually(ctx, 2*time.Minute, 2*time.Second, func() error {
		lines, err := r.s.serverLogLines(ctx)
		if err != nil {
			return err
		}
		for _, l := range lines {
			if l["msg"] == "target catalog loaded" {
				return nil
			}
		}
		return errors.New("catalog not loaded yet")
	})
	if err != nil {
		t.Fatal(err)
	}

	// Settings the admin API knows.
	if err := a.call(ctx, http.MethodPatch, adminPrefix+"/settings", map[string]any{
		"scheduler.interval_sec": 30, "agent.heartbeat_interval_sec": heartbeatSec, "public.min_cell_nodes": 3,
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Loop timings of the detector and the incident engine (SQL, see
	// timingSettings).
	keys := make([]string, 0, len(timingSettings))
	for k := range timingSettings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var values []string
	for _, k := range keys {
		values = append(values, fmt.Sprintf("('%s', '%s'::jsonb, now())", k, timingSettings[k]))
	}
	if _, err := r.s.psql(ctx, `INSERT INTO system_settings (key, value, updated_at) VALUES `+strings.Join(values, ", ")+
		` ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`); err != nil {
		t.Fatal(err)
	}
	r.note("test setup: %d loop timings written to system_settings by SQL: %v", len(keys), timingSettings)

	// Test setup: the agents must only measure the two test targets. The
	// built-in plans are paused through the API. The catalog targets are
	// disabled by SQL, because diagnostics may pick healthy targets of the
	// same category for comparison regardless of plans (321 targets, the API
	// would need one PATCH each).
	var plans []map[string]any
	if err := a.get(ctx, adminPrefix+"/plans?built_in=true&status=active&limit=200", &plans); err != nil {
		t.Fatal(err)
	}
	for _, p := range plans {
		if err := a.post(ctx, adminPrefix+"/plans/"+str(p, "id")+"/pause", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.s.psql(ctx, `WITH u AS (UPDATE targets SET enabled = false, updated_at = now() WHERE enabled RETURNING 1) SELECT count(*) FROM u`)
	if err != nil {
		t.Fatal(err)
	}
	r.note("test setup: %d built-in plans paused through the admin API, %s catalog targets disabled by SQL", len(plans), cell(rows, 0, 0))

	// The two test targets, through the admin API.
	r.targetID = r.createTarget(t, "e2e-target", "E2E target", "203.0.113.10")
	r.controlID = r.createTarget(t, "e2e-control", "E2E control", "203.0.113.20")

	// One plan per measurement type, selecting the targets by tag.
	for _, pt := range planTypes {
		var plan map[string]any
		if err := a.post(ctx, adminPrefix+"/plans", map[string]any{
			"name": "E2E " + pt.typ, "description": "End-to-end test plan", "measurement_type": pt.typ, "params": pt.params,
			"interval_sec": planIntervalSec, "timeout_ms": 5000, "priority": 60, "bucket": "global_reference",
			"target_selector":  map[string]any{"tags": []string{"e2e"}},
			"node_selector":    map[string]any{"min_trust": "trusted"},
			"nodes_per_target": 5, "min_distinct_asns": 3, "ip_versions": []int{4},
		}, &plan); err != nil {
			t.Fatal(err)
		}
		if err := a.post(ctx, adminPrefix+"/plans/"+str(plan, "id")+"/activate", nil, &plan); err != nil {
			t.Fatal(err)
		}
		if str(plan, "status") != "active" {
			t.Fatalf("plan %s: status %q after activate", pt.typ, str(plan, "status"))
		}
		r.planIDs = append(r.planIDs, str(plan, "id"))
	}

	// An enrollment token that approves its nodes: a platform-operated
	// network, so the nodes start as trusted.
	var token map[string]any
	if err := a.post(ctx, adminPrefix+"/enrollment-tokens", map[string]any{
		"label": "E2E agents", "ownership": "platform", "auto_approve": true, "max_uses": 10,
		"expires_at": time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339),
	}, &token); err != nil {
		t.Fatal(err)
	}
	secret := str(token, "token")
	if secret == "" {
		t.Fatalf("enrollment token answer without a token: %v", token)
	}
	r.s.setEnv("E2E_ENROLLMENT_TOKEN", secret)
	r.s.logf("targets %s (target) and %s (control), %d plans active, enrollment token created", r.targetID, r.controlID, len(r.planIDs))
}

func (r *run) createTarget(t *testing.T, slug, name, host string) string {
	t.Helper()
	var target map[string]any
	if err := r.admin.post(r.ctx, adminPrefix+"/targets", map[string]any{
		"slug": slug, "name": name, "category": "service", "host": host, "ip_version": 4,
		"scope": "global", "protocols": []string{"http", "dns", "tcp", "ping"}, "ports": []int{80, 53},
		"approval_basis": "own_infrastructure", "approval_note": "Test service inside the end-to-end compose network",
		"priority": 50, "max_requests_per_min": 120, "max_nodes": 10, "min_nodes": 3, "tags": []string{"e2e"}, "enabled": true,
	}, &target); err != nil {
		t.Fatal(err)
	}
	id := str(target, "id")
	if err := r.admin.post(r.ctx, adminPrefix+"/targets/"+id+"/review", map[string]any{"action": "approve", "note": "e2e"}, &target); err != nil {
		t.Fatal(err)
	}
	if str(target, "status") != "approved" {
		t.Fatalf("target %s: status %q after approval", slug, str(target, "status"))
	}
	return id
}

// ---------------------------------------------------------------------------
// 4. Enrollment
// ---------------------------------------------------------------------------

var nodeNameRe = regexp.MustCompile(`^([A-Z]{2})-([A-Z0-9]{2,5})-([A-Z]{2,4})-(\d{3})$`)

func (r *run) stepEnroll(t *testing.T) {
	services := make([]string, 0, len(agentSpecs))
	for _, sp := range agentSpecs {
		services = append(services, sp.service)
	}
	r.s.logf("starting %d agents", len(services))
	r.s.mustCompose(r.ctx, append([]string{"up", "-d", "--no-build"}, services...)...)

	var list []map[string]any
	err := eventually(r.ctx, 3*time.Minute, 3*time.Second, func() error {
		list = nil
		if err := r.admin.get(r.ctx, adminPrefix+"/nodes?limit=200", &list); err != nil {
			return err
		}
		online := 0
		for _, n := range list {
			if str(n, "status") == "online" {
				online++
			}
		}
		if len(list) != len(agentSpecs) || online != len(agentSpecs) {
			return fmt.Errorf("%d nodes, %d online", len(list), online)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list {
		asn := int64(num(n, "asn"))
		var spec *agentSpec
		for i := range agentSpecs {
			if agentSpecs[i].asn == asn {
				spec = &agentSpecs[i]
			}
		}
		if spec == nil {
			t.Errorf("node %s has ASN %d, which no agent network has", str(n, "name"), asn)
			continue
		}
		name := str(n, "name")
		m := nodeNameRe.FindStringSubmatch(name)
		switch {
		case m == nil:
			t.Errorf("%s: name %q does not have the form CC-LOC-TYPE-NNN", spec.service, name)
		case m[1] != spec.country || m[3] != spec.netType:
			t.Errorf("%s: name %q does not match country %s and network type %s", spec.service, name, spec.country, spec.netType)
		}
		if str(n, "country") != spec.country || str(n, "city") != spec.city || str(n, "network_type") != spec.netType {
			t.Errorf("%s: location %s/%s/%s, want %s/%s/%s", spec.service, str(n, "country"), str(n, "city"), str(n, "network_type"),
				spec.country, spec.city, spec.netType)
		}
		if str(n, "trust_level") != "trusted" || str(n, "ownership") != "platform" {
			t.Errorf("%s: trust %s, ownership %s", spec.service, str(n, "trust_level"), str(n, "ownership"))
		}
		r.nodes[spec.service] = nodeInfo{ID: str(n, "id"), Name: name, PublicID: str(n, "public_id"), spec: *spec}
		r.report.Nodes = append(r.report.Nodes, map[string]any{
			"service": spec.service, "id": str(n, "id"), "name": name, "country": str(n, "country"), "city": str(n, "city"),
			"asn": asn, "as_name": str(n, "as_name"), "network_type": str(n, "network_type"), "trust_level": str(n, "trust_level"),
			"geo_source": str(n, "geo_source"), "status": str(n, "status"),
		})
		r.s.logf("node %-15s %s AS%d %s %s (%s)", name, str(n, "id"), asn, str(n, "city"), str(n, "network_type"), spec.service)
	}
	if len(r.nodes) != len(agentSpecs) {
		t.Fatalf("%d of %d agents matched to nodes", len(r.nodes), len(agentSpecs))
	}
}

// ---------------------------------------------------------------------------
// 5. Scheduler
// ---------------------------------------------------------------------------

func (r *run) stepSchedule(t *testing.T) {
	if err := r.admin.post(r.ctx, adminPrefix+"/scheduler/run", nil, nil); err != nil {
		t.Fatal(err)
	}
	want := 2 * len(planTypes) * len(agentSpecs)
	var got []map[string]any
	err := eventually(r.ctx, 2*time.Minute, 3*time.Second, func() error {
		var err error
		got, err = r.assignments()
		if err != nil {
			return err
		}
		if len(got) != want {
			return fmt.Errorf("%d active assignments, want %d", len(got), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	perNode := map[string]int{}
	for _, as := range got {
		target := obj(as, "target")
		if id := str(target, "id"); id != r.targetID && id != r.controlID {
			t.Errorf("assignment to a target outside the test: %v", target)
		}
		perNode[str(obj(as, "node"), "id")]++
	}
	for svc, n := range r.nodes {
		if perNode[n.ID] != 2*len(planTypes) {
			t.Errorf("%s has %d assignments, want %d", svc, perNode[n.ID], 2*len(planTypes))
		}
	}
	r.report.Assignments = len(got)
	r.s.logf("%d assignments: every node measures both targets with %d types", len(got), len(planTypes))
}

func (r *run) assignments() ([]map[string]any, error) {
	var all []map[string]any
	if err := r.admin.get(r.ctx, adminPrefix+"/assignments?active=true&limit=200", &all); err != nil {
		return nil, err
	}
	return all, nil
}

// ---------------------------------------------------------------------------
// 6. Measurements in ClickHouse
// ---------------------------------------------------------------------------

const scheduledOnly = "job_id = toUUID('00000000-0000-0000-0000-000000000000')"

func (r *run) targetsSQL() string {
	return fmt.Sprintf("(toUUID('%s'), toUUID('%s'))", r.targetID, r.controlID)
}

func (r *run) stepMeasurements(t *testing.T) {
	ctx := r.ctx
	q := `SELECT node_asn, type, count(), countIf(success), anyIf(error_class, NOT success) FROM measurements
WHERE target_id IN ` + r.targetsSQL() + ` AND ` + scheduledOnly + ` GROUP BY node_asn, type ORDER BY node_asn, type`
	var rows [][]string
	err := eventually(ctx, 4*time.Minute, 5*time.Second, func() error {
		var err error
		rows, err = r.s.clickhouse(ctx, q)
		if err != nil {
			return err
		}
		ok := map[string]bool{}
		var failing []string
		for _, row := range rows {
			if atoi(row[3]) >= 2 {
				ok[row[0]+"/"+row[1]] = true
			} else if atoi(row[2]) > atoi(row[3]) {
				failing = append(failing, fmt.Sprintf("AS%s %s: %s", row[0], row[1], row[4]))
			}
		}
		for _, sp := range agentSpecs {
			for _, pt := range planTypes {
				if !ok[fmt.Sprintf("%d/%s", sp.asn, pt.typ)] {
					return fmt.Errorf("no two successful %s results from AS%d yet (failures: %v)", pt.typ, sp.asn, failing)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	total, success := 0, 0
	byType := map[string]int{}
	for _, row := range rows {
		total += atoi(row[2])
		success += atoi(row[3])
		byType[row[1]] += atoi(row[2])
	}
	r.report.Measurements = map[string]any{"total": total, "successful": success, "by_type": byType, "rows": rows}
	r.s.logf("measurements: %d rows (%d successful), by type %v", total, success, byType)

	// The rollups are fed by materialized views. agg_5m, agg_1h and agg_1d
	// are rolled up from the measurements in the same way.
	rollups := map[string]any{}
	err = eventually(ctx, 2*time.Minute, 5*time.Second, func() error {
		for _, table := range []string{"agg_1m", "agg_5m", "agg_1h", "agg_1d"} {
			rows, err := r.s.clickhouse(ctx, `SELECT countMerge(total), countIfMerge(ok), uniqMerge(nodes) FROM `+table+
				` WHERE target_id IN `+r.targetsSQL())
			if err != nil {
				return err
			}
			if len(rows) == 0 || atoi(rows[0][0]) == 0 {
				return fmt.Errorf("%s is empty", table)
			}
			rollups[table] = map[string]int{"total": atoi(rows[0][0]), "ok": atoi(rows[0][1]), "nodes": atoi(rows[0][2])}
		}
		rows, err := r.s.clickhouse(ctx, `SELECT sum(total), sum(ok), uniqExact(node_id) FROM agg_perspective_1m WHERE target_id IN `+r.targetsSQL())
		if err != nil {
			return err
		}
		if len(rows) == 0 || atoi(rows[0][0]) == 0 || atoi(rows[0][2]) != len(agentSpecs) {
			return fmt.Errorf("agg_perspective_1m: %v", rows)
		}
		rollups["agg_perspective_1m"] = map[string]int{"total": atoi(rows[0][0]), "ok": atoi(rows[0][1]), "nodes": atoi(rows[0][2])}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.report.Rollups = rollups
	r.s.logf("rollups: %v", rollups)
}

// ---------------------------------------------------------------------------
// 7. Admin node views
// ---------------------------------------------------------------------------

func (r *run) stepAdminViews(t *testing.T) {
	for _, svc := range sortedKeys(r.nodes) {
		n := r.nodes[svc]
		var d map[string]any
		if err := r.admin.get(r.ctx, adminPrefix+"/nodes/"+n.ID, &d); err != nil {
			t.Fatal(err)
		}
		if str(d, "name") != n.Name || str(d, "status") != "online" || str(d, "city") != n.spec.city || int64(num(d, "asn")) != n.spec.asn {
			t.Errorf("%s: detail name %s status %s city %s asn %v", svc, str(d, "name"), str(d, "status"), str(d, "city"), d["asn"])
		}
		if d["last_result_at"] == nil || d["last_heartbeat_at"] == nil {
			t.Errorf("%s: last_result_at %v, last_heartbeat_at %v", svc, d["last_result_at"], d["last_heartbeat_at"])
		}
		var as []map[string]any
		if err := r.admin.get(r.ctx, adminPrefix+"/nodes/"+n.ID+"/assignments", &as); err != nil {
			t.Fatal(err)
		}
		if len(as) != 2*len(planTypes) {
			t.Errorf("%s: %d assignments in the node view, want %d", svc, len(as), 2*len(planTypes))
		}
		r.s.logf("node detail %s: %s, %s AS%d %s, %d assignments, last result %v", n.Name, str(d, "status"), str(d, "city"),
			int64(num(d, "asn")), str(d, "as_name"), len(as), d["last_result_at"])
	}
}

// ---------------------------------------------------------------------------
// 8. Public API
// ---------------------------------------------------------------------------

func (r *run) stepPublic(t *testing.T) {
	ctx, p := r.ctx, r.public
	var overview map[string]any
	err := eventually(ctx, 2*time.Minute, 5*time.Second, func() error {
		raw, data, meta, err := p.envelope(ctx, "/api/v1/overview")
		if err != nil {
			return err
		}
		if err := r.privacyScan("overview", raw); err != nil {
			return err
		}
		if meta["demo"] == true {
			return errors.New("overview is marked as demo data")
		}
		stats := obj(data, "stats")
		switch {
		case int(num(stats, "nodes_online")) != len(agentSpecs):
			return fmt.Errorf("nodes_online %v", stats["nodes_online"])
		case int(num(stats, "countries_covered")) != 3:
			return fmt.Errorf("countries_covered %v", stats["countries_covered"])
		case int(num(stats, "networks_observed")) != len(agentSpecs):
			return fmt.Errorf("networks_observed %v", stats["networks_observed"])
		case stats["measurements_today"] == nil || num(stats, "measurements_today") <= 0:
			return fmt.Errorf("measurements_today %v", stats["measurements_today"])
		}
		overview = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.report.Overview = map[string]any{"stats": overview["stats"], "observed": overview["observed"], "platform": overview["platform"]}
	r.s.logf("public overview: %v", overview["stats"])

	raw, data, meta, err := p.envelope(ctx, "/api/v1/globe")
	if err != nil {
		t.Fatal(err)
	}
	if meta["demo"] == true {
		t.Error("globe is marked as demo data")
	}
	if err := r.privacyScan("globe", raw); err != nil {
		t.Error(err)
	}
	cells, _ := data["cells"].([]any)
	nodesInCells := 0
	var fine *map[string]any
	for _, c := range cells {
		cm, _ := c.(map[string]any)
		id := str(cm, "id")
		nodesInCells += int(num(cm, "nodes"))
		r.report.GlobeCells = append(r.report.GlobeCells, map[string]any{"id": id, "lat": cm["lat"], "lon": cm["lon"],
			"country": cm["country"], "nodes": cm["nodes"], "online": cm["online"]})
		if err := checkCell(cm); err != nil {
			t.Error(err)
		}
		if strings.HasPrefix(id, "g1-") {
			fine = &cm
		}
	}
	if nodesInCells != len(agentSpecs) {
		t.Errorf("cells hold %d nodes, want %d", nodesInCells, len(agentSpecs))
	}
	// The three Frankfurt nodes reach the threshold of 3 and share a fine
	// cell; Paris and New York are alone and go to their country cell.
	if fine == nil || int(num(*fine, "nodes")) != 3 {
		t.Errorf("want one fine cell with the 3 Frankfurt nodes, cells: %v", r.report.GlobeCells)
	}
	r.s.logf("globe cells: %v", r.report.GlobeCells)

	for _, path := range []string{"/api/v1/probes", "/api/v1/incidents"} {
		raw, err := p.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.privacyScan(path, raw); err != nil {
			t.Error(err)
		}
	}
}

// checkCell verifies that a public cell publishes the centre of its grid
// cell, never a node position (docs/api/privacy-aggregation.md).
func checkCell(c map[string]any) error {
	id := str(c, "id")
	size := 0.0
	var n int
	switch {
	case strings.HasPrefix(id, "g1-"):
		size, n = 1, atoi(strings.TrimPrefix(id, "g1-"))
	case strings.HasPrefix(id, "g5-"):
		size, n = 5, atoi(strings.TrimPrefix(id, "g5-"))
	case strings.HasPrefix(id, "cc-"):
		if int(num(c, "nodes")) < 1 {
			return fmt.Errorf("country cell %s without nodes", id)
		}
		return nil
	default:
		return fmt.Errorf("cell id %q is not a grid or country cell", id)
	}
	cols := int(360 / size)
	row, col := n/cols, n%cols
	wantLat := float64(row)*size - 90 + size/2
	wantLon := float64(col)*size - 180 + size/2
	if math.Abs(num(c, "lat")-wantLat) > 1e-6 || math.Abs(num(c, "lon")-wantLon) > 1e-6 {
		return fmt.Errorf("cell %s at %v,%v, want its centre %v,%v", id, c["lat"], c["lon"], wantLat, wantLon)
	}
	if int(num(c, "nodes")) < 3 {
		return fmt.Errorf("grid cell %s holds %v nodes, below the threshold 3", id, c["nodes"])
	}
	return nil
}

// privacyScan fails when a public response contains something that
// identifies a node: its address, name, ID or exact position.
func (r *run) privacyScan(what string, raw []byte) error {
	body := string(raw)
	forbidden := []string{"10.231.", bootstrapEmail}
	for _, n := range r.nodes {
		forbidden = append(forbidden, n.ID, n.Name,
			strconv.FormatFloat(n.spec.lat, 'f', -1, 64), strconv.FormatFloat(n.spec.lon, 'f', -1, 64))
	}
	for _, f := range forbidden {
		if f != "" && strings.Contains(body, f) {
			return fmt.Errorf("%s: public response contains %q", what, f)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 9. Outage
// ---------------------------------------------------------------------------

func (r *run) stepOutage(t *testing.T) {
	ctx := r.ctx
	r.report.Outage = map[string]string{}
	stopAt := time.Now().UTC()
	r.s.mustCompose(ctx, "stop", "--timeout", "2", "target")
	r.report.Outage["target_stopped_at"] = stopAt.Format(time.RFC3339)
	r.s.logf("target stopped: from now on every measurement of %s fails", r.targetID)

	var incident map[string]any
	seenAnomaly := map[string]bool{}
	err := eventually(ctx, 12*time.Minute, 5*time.Second, func() error {
		var anomalies []map[string]any
		if err := r.admin.get(ctx, adminPrefix+"/anomalies?status=open&target="+r.targetID+"&limit=50", &anomalies); err != nil {
			return err
		}
		for _, an := range anomalies {
			if str(an, "scope_type") != "target" || str(an, "scope_id") != r.targetID || seenAnomaly[str(an, "id")] {
				continue
			}
			seenAnomaly[str(an, "id")] = true
			rec := pick(an, "id", "kind", "metric", "severity", "status", "detected_at", "window_start", "window_end",
				"nodes_affected", "nodes_observing", "asns_affected", "countries_affected", "observed", "fingerprint")
			rec["rule"], rec["warm_up"] = obj(an, "details")["rule"], obj(an, "details")["warm_up"]
			rec["type"] = obj(an, "dimension")["type"]
			rec["seen_at"] = time.Now().UTC().Format(time.RFC3339)
			r.report.Anomalies = append(r.report.Anomalies, rec)
			r.s.logf("anomaly %s (%v): %s %s, %v of %v nodes, %v ASNs affected, rule %v", str(an, "id"), rec["type"], str(an, "kind"),
				str(an, "severity"), an["nodes_affected"], an["nodes_observing"], an["asns_affected"], rec["rule"])
		}
		inc, err := r.findIncident()
		if err != nil {
			return err
		}
		if inc == nil {
			return errors.New("no incident for the target yet")
		}
		r.trackState(inc)
		if str(inc, "status") != "confirmed" {
			return fmt.Errorf("incident %s is %s", str(inc, "public_id"), str(inc, "status"))
		}
		incident = inc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.report.Outage["incident_confirmed_seen_at"] = time.Now().UTC().Format(time.RFC3339)
	if len(r.report.Anomalies) == 0 {
		t.Error("an incident without a target anomaly seen before")
	}
	r.report.Incident = pick(incident, "id", "public_id", "title", "category", "status", "severity", "impact", "confidence",
		"started_at", "detected_at", "confirmed_at", "visibility", "correlation_key", "affected_countries", "affected_asns",
		"nodes_affected", "nodes_observing", "asns_affected")
	r.s.logf("incident %s %q: %s, %s, confidence %v, %v of %v nodes, ASNs %v", str(incident, "public_id"), str(incident, "title"),
		str(incident, "status"), str(incident, "severity"), incident["confidence"], incident["nodes_affected"], incident["nodes_observing"],
		incident["affected_asns"])

	if n := len(anySlice(incident, "affected_asns")); n < 3 {
		t.Errorf("incident has %d affected ASNs, want at least 3 independent networks", n)
	}
	// Public now: confirmed incidents are public.
	err = eventually(ctx, time.Minute, 5*time.Second, func() error {
		var list []map[string]any
		if err := r.public.get(ctx, "/api/v1/incidents", &list); err != nil {
			return err
		}
		for _, inc := range list {
			if str(inc, "id") == str(incident, "id") {
				return nil
			}
		}
		return errors.New("confirmed incident not in /api/v1/incidents")
	})
	if err != nil {
		t.Error(err)
	}
	// The control target stays healthy: no availability anomaly on it.
	var anomalies []map[string]any
	if err := r.admin.get(ctx, adminPrefix+"/anomalies?status=open&target="+r.controlID+"&limit=50", &anomalies); err != nil {
		t.Fatal(err)
	}
	for _, an := range anomalies {
		if str(an, "scope_type") == "target" && str(an, "scope_id") == r.controlID {
			t.Errorf("the control target has an open anomaly: %s %s", str(an, "kind"), str(an, "severity"))
		}
	}
}

// findIncident returns the open or most recent incident whose correlation
// key is the test target.
func (r *run) findIncident() (map[string]any, error) {
	var list []map[string]any
	if err := r.admin.get(r.ctx, adminPrefix+"/incidents?limit=50", &list); err != nil {
		return nil, err
	}
	for _, inc := range list {
		if str(inc, "correlation_key") == "target:"+r.targetID {
			return inc, nil
		}
	}
	return nil, nil
}

func (r *run) trackState(inc map[string]any) {
	status := str(inc, "status")
	if n := len(r.report.IncidentStates); n == 0 || r.report.IncidentStates[n-1].Status != status {
		r.report.IncidentStates = append(r.report.IncidentStates, stateChange{Status: status, SeenAt: time.Now().UTC().Format(time.RFC3339)})
		r.s.logf("incident %s is %s", str(inc, "public_id"), status)
	}
}

// ---------------------------------------------------------------------------
// 10. Recovery
// ---------------------------------------------------------------------------

func (r *run) stepRecovery(t *testing.T) {
	ctx := r.ctx
	r.s.mustCompose(ctx, "start", "target")
	r.report.Outage["target_started_at"] = time.Now().UTC().Format(time.RFC3339)
	r.s.logf("target started again")

	sawMonitoring := false
	var incident map[string]any
	err := eventually(ctx, 12*time.Minute, 5*time.Second, func() error {
		inc, err := r.findIncident()
		if err != nil {
			return err
		}
		if inc == nil {
			return errors.New("incident vanished")
		}
		r.trackState(inc)
		switch str(inc, "status") {
		case "monitoring":
			sawMonitoring = true
		case "resolved":
			incident = inc
			return nil
		}
		return fmt.Errorf("incident is %s", str(inc, "status"))
	})
	if err != nil {
		t.Fatal(err)
	}
	r.report.Outage["incident_resolved_seen_at"] = time.Now().UTC().Format(time.RFC3339)
	if !sawMonitoring {
		// A poll can miss a short monitoring phase; the timeline has it.
		r.note("the monitoring state was not seen by polling, checking the timeline")
	}

	var detail map[string]any
	if err := r.admin.get(ctx, adminPrefix+"/incidents/"+str(incident, "id"), &detail); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, e := range anySlice(detail, "timeline") {
		em, _ := e.(map[string]any)
		r.report.IncidentTimeline = append(r.report.IncidentTimeline, pick(em, "at", "kind", "from_value", "to_value", "public", "message"))
		if str(em, "kind") == "status_change" || str(em, "kind") == "detected" || str(em, "kind") == "resolved" || str(em, "kind") == "recovery_started" {
			statuses = append(statuses, str(em, "kind")+":"+str(em, "to_value"))
		}
	}
	timeline := strings.Join(statuses, " ")
	for _, want := range []string{"confirmed", "monitoring", "resolved"} {
		if !strings.Contains(timeline, want) {
			t.Errorf("timeline has no %s: %s", want, timeline)
		}
	}
	r.report.Incident["resolved_at"] = incident["resolved_at"]
	r.report.Incident["final_status"] = str(incident, "status")
	r.s.logf("incident %s resolved, timeline: %s", str(incident, "public_id"), timeline)

	var pub map[string]any
	if err := r.public.get(ctx, "/api/v1/incidents/"+str(incident, "id"), &pub); err != nil {
		t.Fatal(err)
	}
	if str(pub, "status") != "resolved" {
		t.Errorf("public incident status %s", str(pub, "status"))
	}
}

// ---------------------------------------------------------------------------
// 11. Offline and back
// ---------------------------------------------------------------------------

func (r *run) stepOffline(t *testing.T) {
	ctx := r.ctx
	n := r.nodes["agent-e"]
	offlineAfter := time.Duration(3*heartbeatSec+offlineGraceSec) * time.Second
	stoppedAt := time.Now()
	r.s.mustCompose(ctx, "stop", "--timeout", "5", "agent-e")
	r.s.logf("agent-e (%s) stopped; documented: offline after 3 heartbeat intervals + grace = %s", n.Name, offlineAfter)

	var lastHeartbeat time.Time
	err := eventually(ctx, offlineAfter+90*time.Second, 2*time.Second, func() error {
		var d map[string]any
		if err := r.admin.get(ctx, adminPrefix+"/nodes/"+n.ID, &d); err != nil {
			return err
		}
		if hb, err := time.Parse(time.RFC3339Nano, str(d, "last_heartbeat_at")); err == nil {
			lastHeartbeat = hb
		}
		if str(d, "status") != "offline" {
			return fmt.Errorf("status %s", str(d, "status"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	offlineSeen := time.Now()
	silence := offlineSeen.Sub(lastHeartbeat)
	r.report.Offline = map[string]any{
		"node": n.Name, "node_id": n.ID, "documented_offline_after_sec": offlineAfter.Seconds(),
		"stopped_to_offline_sec":        math.Round(offlineSeen.Sub(stoppedAt).Seconds()),
		"last_heartbeat_to_offline_sec": math.Round(silence.Seconds()),
	}
	if silence < offlineAfter-2*time.Second {
		t.Errorf("offline %s after the last heartbeat, before the documented %s", silence.Round(time.Second), offlineAfter)
	}
	r.s.logf("%s offline %s after stop (%s after its last heartbeat)", n.Name, offlineSeen.Sub(stoppedAt).Round(time.Second), silence.Round(time.Second))

	r.s.mustCompose(ctx, "start", "agent-e")
	startedAt := time.Now()
	var d map[string]any
	err = eventually(ctx, 2*time.Minute, 2*time.Second, func() error {
		if err := r.admin.get(ctx, adminPrefix+"/nodes/"+n.ID, &d); err != nil {
			return err
		}
		if str(d, "status") != "online" {
			return fmt.Errorf("status %s", str(d, "status"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if str(d, "name") != n.Name || str(d, "id") != n.ID {
		t.Errorf("after restart: id %s name %s, want %s %s", str(d, "id"), str(d, "name"), n.ID, n.Name)
	}
	var list []map[string]any
	if err := r.admin.get(ctx, adminPrefix+"/nodes?limit=200", &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != len(agentSpecs) {
		t.Errorf("%d nodes after the restart, want %d (a restart must not create a node)", len(list), len(agentSpecs))
	}
	status := r.agentStatus(t, "agent-e")
	if str(status, "node_id") != n.ID || str(status, "name") != n.Name {
		t.Errorf("agent state after restart: node %s name %s", str(status, "node_id"), str(status, "name"))
	}
	r.report.Offline["back_online_sec"] = math.Round(time.Since(startedAt).Seconds())
	r.report.Offline["id_after_restart"] = str(d, "id")
	r.report.Offline["name_after_restart"] = str(d, "name")
	r.s.logf("%s online again after %s, same ID and name, %d nodes in total", str(d, "name"), time.Since(startedAt).Round(time.Second), len(list))
}

// agentStatus runs "netpulse-agent status --json" in an agent container.
func (r *run) agentStatus(t *testing.T, service string) map[string]any {
	t.Helper()
	out, err := r.s.compose(r.ctx, "exec", "-T", service, "/netpulse-agent", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &st); err != nil {
		t.Fatalf("%s status: %v: %s", service, err, out)
	}
	return st
}

// ---------------------------------------------------------------------------
// 12. Emergency stop
// ---------------------------------------------------------------------------

func (r *run) stepEmergencyStop(t *testing.T) {
	ctx := r.ctx
	r.report.Emergency = map[string]any{}
	if err := r.admin.post(ctx, adminPrefix+"/scheduler/emergency-stop", map[string]any{"reason": "End-to-end test of the emergency stop"}, nil); err != nil {
		t.Fatal(err)
	}
	stopAt := time.Now().UTC()
	var sched map[string]any
	if err := r.admin.get(ctx, adminPrefix+"/scheduler", &sched); err != nil {
		t.Fatal(err)
	}
	if sched["emergency_stop"] != true {
		t.Fatalf("scheduler status after emergency stop: %v", sched["emergency_stop"])
	}
	r.s.logf("emergency stop set")

	// Every agent drops its plan and switches to the stopped mode.
	err := eventually(ctx, 2*time.Minute, 3*time.Second, func() error {
		for _, sp := range agentSpecs {
			st := r.agentStatus(t, sp.service)
			if str(st, "mode") != "stopped" {
				return fmt.Errorf("%s mode %q", sp.service, str(st, "mode"))
			}
			if plan := obj(st, "plan"); plan != nil && num(plan, "tasks") > 0 {
				return fmt.Errorf("%s still has a plan with %v tasks", sp.service, plan["tasks"])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	allStopped := time.Now().UTC()
	r.report.Emergency["set_at"] = stopAt.Format(time.RFC3339)
	r.report.Emergency["all_agents_stopped_seen_at"] = allStopped.Format(time.RFC3339)
	r.s.logf("all agents report mode stopped without plan after %s", allStopped.Sub(stopAt).Round(time.Second))

	// The planner leaves the assignments as they are while the stop holds
	// (scheduler/planner.go) and the agent API serves empty plans: the
	// agents above have no plan. The count is recorded, not judged.
	as, err := r.assignments()
	if err != nil {
		t.Fatal(err)
	}
	r.report.Emergency["assignments_kept_while_stopped"] = len(as)

	// No measurement starts after the agents stopped. Results already in
	// flight are uploaded later, so the check waits for two flush intervals.
	time.Sleep(45 * time.Second)
	rows, err := r.s.clickhouse(ctx, fmt.Sprintf(`SELECT count() FROM measurements WHERE started_at > toDateTime64('%s', 3, 'UTC')`,
		allStopped.Format("2006-01-02 15:04:05")))
	if err != nil {
		t.Fatal(err)
	}
	r.report.Emergency["measurements_started_while_stopped"] = atoi(cell(rows, 0, 0))
	if atoi(cell(rows, 0, 0)) != 0 {
		t.Errorf("%s measurements started during the emergency stop", cell(rows, 0, 0))
	}

	if err := r.admin.post(ctx, adminPrefix+"/scheduler/resume", map[string]any{"reason": "End-to-end test done"}, nil); err != nil {
		t.Fatal(err)
	}
	resumeAt := time.Now().UTC()
	r.report.Emergency["released_at"] = resumeAt.Format(time.RFC3339)
	err = eventually(ctx, 3*time.Minute, 5*time.Second, func() error {
		for _, sp := range agentSpecs {
			if st := r.agentStatus(t, sp.service); str(st, "mode") != "running" {
				return fmt.Errorf("%s mode %q", sp.service, str(st, "mode"))
			}
		}
		rows, err := r.s.clickhouse(ctx, fmt.Sprintf(`SELECT uniqExact(node_id) FROM measurements WHERE started_at > toDateTime64('%s', 3, 'UTC') AND %s`,
			resumeAt.Format("2006-01-02 15:04:05"), scheduledOnly))
		if err != nil {
			return err
		}
		if atoi(cell(rows, 0, 0)) != len(agentSpecs) {
			return fmt.Errorf("%s nodes measured since the release", cell(rows, 0, 0))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.report.Emergency["all_measuring_again_after_sec"] = math.Round(time.Since(resumeAt).Seconds())
	r.s.logf("emergency stop released, all agents measure again after %s", time.Since(resumeAt).Round(time.Second))
}

// ---------------------------------------------------------------------------
// JSON helpers
// ---------------------------------------------------------------------------

func str(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func num(m map[string]any, key string) float64 {
	switch v := m[key].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

func obj(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func anySlice(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}

func pick(m map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func cell(rows [][]string, i, j int) string {
	if i < len(rows) && j < len(rows[i]) {
		return rows[i][j]
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
