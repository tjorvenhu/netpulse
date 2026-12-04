package ops

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func TestParamProblems(t *testing.T) {
	for _, tc := range []struct {
		typ, params string
		partial, ok bool
	}{
		{"ping", `{}`, false, true},
		{"ping", `{"count":20,"interval_ms":100,"packet_size":1400}`, false, true},
		{"ping", `{"count":21}`, false, false},
		{"ping", `{"interval_ms":50}`, false, false},
		{"ping", `{"packet_size":9000}`, false, false},
		{"ping", `{"flood":true}`, false, false},
		{"ping", `[]`, false, false},
		{"dns", `{"qname":"example.com","qtype":"aaaa","transport":"dot","tls_server_name":"one.one.one.one"}`, false, true},
		{"dns", `{"qname":"."}`, false, true},
		{"dns", `{"qname":"_dmarc.example.com","qtype":"TXT"}`, false, true},
		{"dns", `{}`, false, false},
		{"dns", `{}`, true, true},
		{"dns", `{"qname":"example.com","qtype":"ANY"}`, false, false},
		{"dns", `{"qname":"exa mple.com"}`, false, false},
		{"dns", `{"qname":"example.com","transport":"smoke"}`, false, false},
		{"dns", `{"qname":"example.com","doh_path":"dns-query"}`, false, false},
		{"http", `{"scheme":"https","path":"/status","method":"HEAD","http_version":"2","max_redirects":-1,"expect_status":[200,204]}`, false, true},
		{"http", `{"method":"POST"}`, false, false},
		{"http", `{"max_redirects":6}`, false, false},
		{"http", `{"max_body_bytes":2000000}`, false, false},
		{"http", `{"expect_status":[99]}`, false, false},
		{"http", `{"headers":{"X":"y"}}`, false, false},
		{"tcp", `{}`, false, true},
		{"tcp", `{"port":22}`, false, false},
		{"tls", `{"server_name":"example.org","alpn":["h2"],"min_version":"TLS1.3"}`, false, true},
		{"tls", `{"min_version":"SSL3"}`, false, false},
		{"traceroute", `{"method":"tcp","max_ttl":40,"probes_per_hop":3,"hop_timeout_ms":3000}`, false, true},
		{"traceroute", `{"max_ttl":64}`, false, false},
		{"traceroute", `{"probes_per_hop":10}`, false, false},
		{"ntp", `{"samples":4}`, false, true},
		{"ntp", `{"samples":5}`, false, false},
		{"quic", `{"h3_path":"/"}`, false, true},
		{"quic", `{"h3_path":"x"}`, false, false},
		{"throughput", `{"direction":"download","duration_sec":15,"streams":4}`, false, true},
		{"throughput", `{}`, false, false},
		{"throughput", `{"direction":"both"}`, false, false},
		{"throughput", `{"direction":"upload","max_bytes":999999999}`, false, false},
		{"smtp", `{}`, false, false},
	} {
		if msgs := paramProblems(tc.typ, []byte(tc.params), tc.partial); (len(msgs) == 0) != tc.ok {
			t.Errorf("%s %s (partial %v): %v, want ok=%v", tc.typ, tc.params, tc.partial, msgs, tc.ok)
		}
	}
}

type fakeSimulator struct {
	got contract.MeasurementPlan
	res contract.PlanSimulation
}

func (f *fakeSimulator) Simulate(_ context.Context, p contract.MeasurementPlan) (contract.PlanSimulation, error) {
	f.got = p
	return f.res, nil
}

func TestPlans(t *testing.T) {
	sim := &fakeSimulator{res: contract.PlanSimulation{Targets: 3, Nodes: 7, Assignments: 21, RequestsPerMin: 4.2, EstimatedBytesDay: 1 << 20,
		Warnings: []string{"2 targets have fewer than 3 nodes in reach."}}}
	var triggers atomic.Int32
	e := newEnv(t, withWorld(), withDeps(func(d *core.Deps) {
		d.Simulator = sim
		d.OnPlanChange = func(string) { triggers.Add(1) }
	}))
	op := e.signIn(auth.RoleOperator)
	base := map[string]any{"name": "TLS of cloud regions", "measurement_type": "tls", "params": map[string]any{"min_version": "TLS1.2"},
		"target_selector": map[string]any{"categories": []string{"cloud"}, "countries": []string{"de"}}}

	for _, tc := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"type", with(base, "measurement_type", "smtp"), "measurement_type"},
		{"params of another type", with(base, "params", map[string]any{"qname": "example.com"}), "params"},
		{"params out of range", with(base, "measurement_type", "ping", "params", map[string]any{"count": 50}), "params"},
		{"required param", with(base, "measurement_type", "dns", "params", map[string]any{}), "params"},
		{"interval", with(base, "interval_sec", 10), "interval_sec,timeout_ms"},
		{"traceroute interval", with(base, "measurement_type", "traceroute", "params", map[string]any{}, "interval_sec", 60), "interval_sec"},
		{"timeout", with(base, "timeout_ms", 100000), "timeout_ms"},
		{"timeout above interval", with(base, "interval_sec", 30, "timeout_ms", 30000), "timeout_ms"},
		{"bucket", with(base, "bucket", "everything"), "bucket"},
		{"priority", with(base, "priority", -1), "priority"},
		{"no selector", with(base, "target_selector", map[string]any{}), "target_selector"},
		{"category", with(base, "target_selector", map[string]any{"categories": []string{"website"}}), "target_selector.categories"},
		{"target", with(base, "target_selector", map[string]any{"target_ids": []string{uuid.NewString()}}), "target_selector.target_ids"},
		{"target syntax", with(base, "target_selector", map[string]any{"target_ids": []string{"cloudflare"}, "tags": []string{"fixture"}}), "target_selector.target_ids"},
		{"group", with(base, "node_selector", map[string]any{"group_ids": []string{uuid.NewString()}}), "node_selector.group_ids"},
		{"trust", with(base, "node_selector", map[string]any{"min_trust": "revoked"}), "node_selector.min_trust"},
		{"network type", with(base, "node_selector", map[string]any{"network_types": []string{"SAT"}}), "node_selector.network_types"},
		{"country", with(base, "node_selector", map[string]any{"countries": []string{"Germany"}}), "node_selector.countries"},
		{"nodes per target", with(base, "nodes_per_target", 0), "nodes_per_target,min_distinct_asns"},
		{"networks", with(base, "nodes_per_target", 3, "min_distinct_asns", 4), "min_distinct_asns"},
		{"distance", with(base, "max_distance_km", 0), "max_distance_km"},
		{"address family", with(base, "ip_versions", []int{5}), "ip_versions"},
		{"no address family", with(base, "ip_versions", []int{}), "ip_versions"},
		{"name", with(base, "name", " "), "name"},
	} {
		status, out, raw := op.do("POST", "/plans", tc.body)
		if status != 400 || problemFields(out) != tc.field {
			t.Errorf("%s: status %d, fields %q, want %q: %s", tc.name, status, problemFields(out), tc.field, raw)
		}
	}

	d := data(op.mutate(201, "POST", "/plans", with(base, "status", "active", "node_selector", map[string]any{"group_ids": []string{e.world.GroupStatic.String()}, "require_ipv6": true})))
	id := d["id"].(string)
	if triggers.Load() != 1 {
		t.Fatalf("scheduler asked %d times after creating a plan (refused requests must not count), want 1", triggers.Load())
	}
	if d["status"] != "draft" || d["built_in"] != false || d["interval_sec"] != float64(300) || d["bucket"] != "regional" || d["nodes_per_target"] != float64(5) ||
		len(d["ip_versions"].([]any)) != 2 || d["max_distance_km"] != nil || d["live"].(map[string]any)["assignments"] != float64(0) {
		t.Fatalf("created plan: %v", d)
	}
	if sel := d["target_selector"].(map[string]any); len(sel) != 2 || sel["countries"].([]any)[0] != "DE" {
		t.Fatalf("target selector: %v", sel)
	}
	if e.audits("plan.create", id) != 1 || e.count(`SELECT config_version FROM measurement_plans WHERE id = $1`, id) != 1 {
		t.Fatal("plan.create audit row or config version")
	}

	// A named selector replaces the stored one.
	d = data(op.mutate(200, "PATCH", "/plans/"+id, map[string]any{"name": "TLS everywhere", "target_selector": map[string]any{"tags": []string{"Fixture"}}, "max_distance_km": 2500}))
	if sel := d["target_selector"].(map[string]any); d["name"] != "TLS everywhere" || len(sel) != 1 || sel["tags"].([]any)[0] != "fixture" || d["max_distance_km"] != float64(2500) {
		t.Fatalf("patched plan: %v", d)
	}
	if sel := d["node_selector"].(map[string]any); sel["require_ipv6"] != true || len(sel["group_ids"].([]any)) != 1 {
		t.Fatalf("node selector was touched: %v", sel)
	}
	op.mutate(400, "PATCH", "/plans/"+id, map[string]any{"measurement_type": "http"})
	op.mutate(400, "PATCH", "/plans/"+id, map[string]any{"status": "active"})
	op.mutate(400, "PATCH", "/plans/"+id, map[string]any{"interval_sec": 5})
	op.mutate(404, "PATCH", "/plans/"+uuid.NewString(), map[string]any{"name": "x"})
	if d = data(op.mutate(200, "PATCH", "/plans/"+id, map[string]any{"status": "archived"})); d["status"] != "archived" {
		t.Fatalf("archived plan: %v", d)
	}
	op.mutate(409, "POST", "/plans/"+id+"/activate", nil)
	op.mutate(200, "PATCH", "/plans/"+id, map[string]any{"status": "draft"})
	if d = data(op.mutate(200, "POST", "/plans/"+id+"/activate", nil)); d["status"] != "active" {
		t.Fatalf("activated plan: %v", d)
	}
	op.mutate(409, "POST", "/plans/"+id+"/activate", nil)
	op.mutate(409, "DELETE", "/plans/"+id, nil)
	op.mutate(200, "POST", "/plans/"+id+"/pause", nil)
	op.mutate(204, "DELETE", "/plans/"+id, nil)
	op.must(404, "GET", "/plans/"+id, nil)

	// Pause, activate and edit bump exactly the nodes the plan is assigned to.
	dns, http := e.world.Plans[0].String(), e.world.Plans[1].String()
	// Three nodes lose the HTTP plan, so the two plans differ in their nodes.
	e.exec(`UPDATE measurement_assignments SET active = false WHERE plan_id = $1 AND node_id = ANY($2)`, http,
		[]uuid.UUID{e.world.Nodes[0].ID, e.world.Nodes[1].ID, e.world.Nodes[2].ID})
	e.exec(`UPDATE measurement_assignments SET active = false WHERE node_id = $1`, e.world.Nodes[3].ID)
	dnsNodes := e.ids(`SELECT DISTINCT node_id FROM measurement_assignments WHERE plan_id = $1 AND active`, dns)
	httpNodes := e.ids(`SELECT DISTINCT node_id FROM measurement_assignments WHERE plan_id = $1 AND active`, http)
	if len(dnsNodes) != 20 || len(httpNodes) != 17 {
		t.Fatalf("fixture: %d and %d nodes", len(dnsNodes), len(httpNodes))
	}
	versions := e.planVersions()
	if d = data(op.mutate(200, "POST", "/plans/"+http+"/pause", nil)); d["status"] != "paused" || d["live"].(map[string]any)["nodes"] != float64(17) {
		t.Fatalf("paused plan: %v", d)
	}
	versions = e.bumped("pause", versions, httpNodes)
	op.mutate(409, "POST", "/plans/"+http+"/pause", nil)
	op.mutate(200, "POST", "/plans/"+http+"/activate", nil)
	versions = e.bumped("activate", versions, httpNodes)
	if e.audits("plan.pause", http) != 1 || e.audits("plan.activate", http) != 1 {
		t.Fatal("pause and activate left no audit rows")
	}
	d = data(op.mutate(200, "PATCH", "/plans/"+dns, map[string]any{"interval_sec": 600, "params": map[string]any{"qname": "example.net"}}))
	if d["interval_sec"] != float64(600) || d["built_in"] != true || d["params"].(map[string]any)["qname"] != "example.net" {
		t.Fatalf("edited built-in plan: %v", d)
	}
	versions = e.bumped("edit", versions, dnsNodes)

	// A built-in plan stays, whatever its status.
	op.mutate(409, "DELETE", "/plans/"+dns, nil)
	op.mutate(200, "POST", "/plans/"+dns+"/pause", nil)
	versions = e.bumped("pause of the built-in plan", versions, dnsNodes)
	op.mutate(409, "DELETE", "/plans/"+dns, nil)
	// Deleting a plan takes its assignments along and tells their nodes.
	op.mutate(409, "DELETE", "/plans/"+http, nil)
	op.mutate(200, "POST", "/plans/"+http+"/pause", nil)
	versions = e.bumped("second pause", versions, httpNodes)
	op.mutate(204, "DELETE", "/plans/"+http, nil)
	e.bumped("delete", versions, httpNodes)
	if e.count(`SELECT count(*) FROM measurement_assignments WHERE plan_id = $1`, http) != 0 {
		t.Fatal("assignments of a deleted plan remain")
	}

	// List and live counts.
	plans := list(op.must(200, "GET", "/plans", nil))
	if len(plans) != 1 {
		t.Fatalf("plans: %v", plans)
	}
	live := plans[0].(map[string]any)["live"].(map[string]any)
	if live["targets"] != float64(3) || live["nodes"] != float64(20) || live["assignments"] != float64(60) || live["requests_per_min"] != float64(12) {
		t.Fatalf("live counts: %v", live)
	}
	for query, want := range map[string]int{"status=paused": 1, "status=active": 0, "type=dns": 1, "type=http": 0, "built_in=true": 1, "q=resolvers": 1, "bucket=regional": 0} {
		if got := len(list(op.must(200, "GET", "/plans?"+query, nil))); got != want {
			t.Errorf("plans %q: %d, want %d", query, got, want)
		}
	}
	op.must(400, "GET", "/plans?status=deleted", nil)

	// Simulation: validated like a plan, then passed to the scheduler.
	op.must(400, "POST", "/plans/simulate", with(base, "interval_sec", 1))
	d = data(op.must(200, "POST", "/plans/simulate", with(base, "nodes_per_target", 7)))
	if d["assignments"] != float64(21) || d["requests_per_min"] != 4.2 || len(d["warnings"].([]any)) != 1 || len(d["sample"].([]any)) != 0 {
		t.Fatalf("simulation: %v", d)
	}
	if sim.got.MeasurementType != "tls" || sim.got.NodesPerTarget != 7 || sim.got.IntervalSec != 300 || sim.got.Status != "draft" ||
		len(sim.got.TargetSelector.Categories) != 1 || sim.got.TargetSelector.Countries[0] != "DE" {
		b, _ := json.Marshal(sim.got)
		t.Fatalf("plan passed to the simulator: %s", b)
	}
}

func TestSimulateWithoutSimulator(t *testing.T) {
	e := newEnv(t)
	op := e.signIn(auth.RoleOperator)
	out := op.must(503, "POST", "/plans/simulate", map[string]any{"name": "x"})
	if out["code"] != "unavailable" || !strings.Contains(out["detail"].(string), "Simulator") {
		t.Fatalf("simulate without simulator: %v", out)
	}
}

type fakeRunner struct {
	id      uuid.UUID
	trigger string
}

func (f *fakeRunner) RunNow(_ context.Context, trigger string) (uuid.UUID, error) {
	f.trigger = trigger
	return f.id, nil
}

func TestScheduler(t *testing.T) {
	e := newEnv(t, withWorld())
	analyst, op := e.signIn(auth.RoleAnalyst), e.signIn(auth.RoleOperator)
	admin, root := e.signIn(auth.RoleAdministrator), e.signIn(auth.RoleSuperAdmin)

	st := data(analyst.must(200, "GET", "/scheduler", nil))
	if st["enabled"] != true || st["emergency_stop"] != false || len(st["bucket_shares"].(map[string]any)) != 0 {
		t.Fatalf("switches without settings rows: %v", st)
	}
	runs := st["last_runs"].([]any)
	if len(runs) != 2 || runs[0].(map[string]any)["trigger"] != "interval" || runs[0].(map[string]any)["assignments_total"] != float64(140) ||
		runs[1].(map[string]any)["trigger"] != "manual" || runs[0].(map[string]any)["finished_at"] == nil {
		t.Fatalf("last runs: %v", runs)
	}
	byBucket, byType := st["assignments_by_bucket"].(map[string]any), st["assignments_by_type"].(map[string]any)
	if len(byBucket) != 5 || byBucket["global_reference"] != float64(63) || byBucket["regional"] != float64(42) || byBucket["diagnostic"] != float64(0) ||
		len(byType) != 2 || byType["dns"] != float64(63) || byType["http"] != float64(42) {
		t.Fatalf("assignment counts: %v %v", byBucket, byType)
	}
	load := st["node_load"].([]any)
	if len(load) != 21 {
		t.Fatalf("node load: %d nodes", len(load))
	}
	canary := e.world.Nodes[0].ID.String()
	for _, row := range load {
		n := row.(map[string]any)
		// 5 assignments every 300 s against a budget of 60 per minute, 90 for the canaries.
		want := 0.0167
		if n["node_id"] == canary || n["node_id"] == e.world.Nodes[9].ID.String() {
			want = 0.0111
		}
		if n["assignments"] != float64(5) || n["requests_per_min"] != float64(1) || n["budget_used"] != want || n["name"] == "" {
			t.Fatalf("node load row: %v, want budget_used %v", n, want)
		}
	}
	e.exec(`INSERT INTO system_settings (key, value) VALUES ('scheduler.enabled', 'false'),
		('scheduler.bucket_shares', '{"regional":0.5,"global_reference":0.2,"supra_regional":0.15,"diagnostic":0.1,"node_to_node":0.05}')`)
	st = data(analyst.must(200, "GET", "/scheduler", nil))
	if st["enabled"] != false || st["bucket_shares"].(map[string]any)["regional"] != 0.5 || len(st["bucket_shares"].(map[string]any)) != 5 {
		t.Fatalf("switches from settings: %v", st)
	}

	out := op.mutate(503, "POST", "/scheduler/run", nil)
	if out["code"] != "unavailable" || !strings.Contains(out["detail"].(string), "Scheduler") {
		t.Fatalf("run without scheduler: %v", out)
	}

	// Emergency stop.
	revoked := e.world.Node("BR-RIO-RES-001").ID
	paused := e.world.Nodes[5].ID
	e.exec(`UPDATE nodes SET status = 'revoked' WHERE id = $1`, revoked)
	e.exec(`UPDATE nodes SET paused = true, paused_reason = 'maintenance' WHERE id = $1`, paused)
	reachable := e.ids(`SELECT id FROM nodes WHERE status <> 'revoked'`)
	versions := e.planVersions()
	op.mutate(400, "POST", "/scheduler/emergency-stop", map[string]any{})
	op.mutate(400, "POST", "/scheduler/emergency-stop", map[string]any{"reason": " "})
	st = data(op.mutate(200, "POST", "/scheduler/emergency-stop", map[string]any{"reason": "Complaint from a target operator"}))
	if st["emergency_stop"] != true {
		t.Fatalf("status after the stop: %v", st)
	}
	versions = e.bumped("emergency stop", versions, reachable)
	const stopCmd = `SELECT count(*) FROM nodes WHERE EXISTS (SELECT 1 FROM jsonb_array_elements(pending_commands) c
		WHERE c->>'type' = $1 AND c->>'reason' = $2)`
	if e.count(stopCmd+` AND status <> 'revoked'`, "emergency_stop", "Complaint from a target operator") != 23 ||
		e.count(stopCmd+` AND status = 'revoked'`, "emergency_stop", "Complaint from a target operator") != 0 {
		t.Fatal("the stop command did not reach exactly the nodes that still talk to the controller")
	}
	if e.text(`SELECT value::text FROM system_settings WHERE key = 'scheduler.emergency_stop'`) != "true" ||
		e.text(`SELECT updated_by::text FROM system_settings WHERE key = 'scheduler.emergency_stop'`) != op.id.String() {
		t.Fatal("setting was not written")
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action = 'scheduler.emergency_stop' AND details->>'reason' = 'Complaint from a target operator' AND details->>'nodes' = '23'`) != 1 {
		t.Fatal("stop left no audit row")
	}

	// Lifting it is for super administrators.
	if status, _, _ := op.do("POST", "/scheduler/resume", nil); status != 403 {
		t.Fatalf("resume as operator: %d", status)
	}
	if status, _, _ := admin.do("POST", "/scheduler/resume", nil); status != 403 {
		t.Fatalf("resume as administrator: %d", status)
	}
	if e.text(`SELECT value::text FROM system_settings WHERE key = 'scheduler.emergency_stop'`) != "true" {
		t.Fatal("a refused resume changed the setting")
	}
	st = data(root.mutate(200, "POST", "/scheduler/resume", map[string]any{"reason": "Cleared with the operator"}))
	if st["emergency_stop"] != false {
		t.Fatalf("status after the resume: %v", st)
	}
	e.bumped("resume", versions, reachable)
	// An agent leaves the stopped mode only on resume or pause, so every
	// node that got the stop gets one of the two.
	if e.count(stopCmd+` AND status <> 'revoked' AND NOT paused`, "resume", "Cleared with the operator") != 22 ||
		e.count(stopCmd+` AND status = 'revoked'`, "resume", "Cleared with the operator") != 0 {
		t.Fatal("resume did not reach exactly the running nodes")
	}
	// A node that was paused on its own stays paused and is not told to resume.
	if e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND paused AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(pending_commands) c WHERE c->>'type' = 'resume')`, paused) != 1 ||
		e.count(stopCmd+` AND id = $3`, "pause", "Cleared with the operator", paused) != 1 {
		t.Fatal("the paused node was resumed, or not told to stay paused")
	}
	root.mutate(409, "POST", "/scheduler/resume", nil)
	if e.text(`SELECT value::text FROM system_settings WHERE key = 'scheduler.emergency_stop'`) != "false" {
		t.Fatal("setting after the resume")
	}
}

func TestSchedulerRun(t *testing.T) {
	runner := &fakeRunner{id: core.NewID()}
	e := newEnv(t, withDeps(func(d *core.Deps) { d.Scheduler = runner }))
	op := e.signIn(auth.RoleOperator)
	d := data(op.mutate(200, "POST", "/scheduler/run", nil))
	if d["run_id"] != runner.id.String() || runner.trigger != "manual" || e.audits("scheduler.run", runner.id.String()) != 1 {
		t.Fatalf("run: %v (trigger %q)", d, runner.trigger)
	}
}

func TestAssignments(t *testing.T) {
	e := newEnv(t, withWorld())
	analyst := e.signIn(auth.RoleAnalyst)
	node, quad9, dns := e.world.Node("DE-FRA-RES-001"), e.world.Target("quad9-dns"), e.world.Plans[0]

	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		page := analyst.must(200, "GET", "/assignments?plan="+dns.String()+"&limit=25&cursor="+cursor, nil)
		for _, row := range list(page) {
			as := row.(map[string]any)
			if seen[as["id"].(string)] || as["measurement_type"] != "dns" || as["plan"].(map[string]any)["name"] != "Public resolvers" || as["active"] != true {
				t.Fatalf("assignment: %v", as)
			}
			seen[as["id"].(string)] = true
		}
		if cursor = nextCursor(page); cursor == "" {
			if pages != 2 {
				t.Fatalf("%d pages", pages+1)
			}
			break
		}
	}
	if len(seen) != 63 {
		t.Fatalf("%d assignments of the plan", len(seen))
	}
	for query, want := range map[string]int{
		"node=" + node.ID.String():                                  5,
		"node=" + node.ID.String() + "&type=http":                   2,
		"node=" + node.ID.String() + "&target=" + quad9.ID.String(): 1,
		"target=" + quad9.ID.String() + "&bucket=regional":          0,
		"node=" + node.ID.String() + "&active=false":                0,
		"node=" + uuid.NewString():                                  0,
	} {
		if got := len(list(analyst.must(200, "GET", "/assignments?"+query, nil))); got != want {
			t.Errorf("assignments %q: %d, want %d", query, got, want)
		}
	}
	analyst.must(400, "GET", "/assignments?node=fra", nil)

	// The German nodes fail against Quad9 in the fixture's last hour.
	as := list(analyst.must(200, "GET", "/assignments?node="+node.ID.String()+"&target="+quad9.ID.String(), nil))[0].(map[string]any)
	if as["node"].(map[string]any)["name"] != "DE-FRA-RES-001" || as["target"].(map[string]any)["host"] != "9.9.9.9" || as["interval_sec"] != float64(300) ||
		len(as["reasons"].([]any)) != 2 || as["reasons"].([]any)[0].(map[string]any)["code"] != "regional_coverage" || as["distance_km"] != float64(420) {
		t.Fatalf("assignment: %v", as)
	}
	rate, ok := as["success_rate_1h"].(float64)
	last, _ := as["last_result"].(map[string]any)
	if !ok || rate <= 0 || rate >= 0.5 || last == nil || last["success"] != true || last["latency_ms"] == nil || last["error_class"] != "" {
		t.Fatalf("results of the assignment: rate %v, last %v", as["success_rate_1h"], last)
	}
}
