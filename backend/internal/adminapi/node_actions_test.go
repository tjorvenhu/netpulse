package adminapi

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// nodeSnap is what every action must or must not move.
type nodeSnap struct {
	plan           string
	events, audits int
	commands       []string
}

func (e *env) snap(id uuid.UUID) nodeSnap {
	e.t.Helper()
	var s nodeSnap
	err := e.pool.QueryRow(context.Background(), `SELECT n.plan_version,
			(SELECT count(*) FROM node_events WHERE node_id = n.id AND kind = 'admin_action'),
			(SELECT count(*) FROM audit_logs WHERE entity_type = 'node' AND entity_id = n.id::text),
			(SELECT COALESCE(array_agg(c ->> 'type' ORDER BY ord), '{}') FROM jsonb_array_elements(n.pending_commands) WITH ORDINALITY t(c, ord))
		FROM nodes n WHERE n.id = $1`, id).Scan(&s.plan, &s.events, &s.audits, &s.commands)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) nodeIs(id uuid.UUID, cond string, args ...any) bool {
	e.t.Helper()
	return e.queryInt(`SELECT count(*) FROM nodes n WHERE n.id = $1 AND (`+cond+`)`, append([]any{id}, args...)...) == 1
}

func TestNodeActions(t *testing.T) {
	e := newEnv(t, withWorld())
	n := e.world.Nodes
	cloudflare := e.world.Target("cloudflare-dns")
	cases := []struct {
		name    string
		node    int
		body    map[string]any
		bump    bool
		command string
		after   string
	}{
		{"rename", 0, map[string]any{"action": "rename", "display_name": "  Rack 12 "}, false, "", "n.display_name = 'Rack 12'"},
		{"set_tags", 1, map[string]any{"action": "set_tags", "tags": []string{"Lab", "edge", "lab"}}, true, "", "n.tags = '{edge,lab}'"},
		{"pause", 2, map[string]any{"action": "pause", "reason": "Power work"}, true, "pause", "n.paused AND n.paused_reason = 'Power work'"},
		{"resume", 2, map[string]any{"action": "resume"}, true, "resume", "NOT n.paused AND n.paused_reason = ''"},
		{"maintenance", 3, map[string]any{"action": "maintenance", "enabled": true}, true, "", "n.status = 'maintenance'"},
		{"maintenance", 3, map[string]any{"action": "maintenance", "enabled": false}, true, "", "n.status = 'online'"},
		{"quarantine", 4, map[string]any{"action": "quarantine", "reason": "Results disagree with peers"}, true, "",
			"n.status = 'quarantined' AND n.trust_level = 'quarantined' AND n.status_reason = 'Results disagree with peers'"},
		{"release_quarantine", 17, map[string]any{"action": "release_quarantine"}, true, "", "n.status = 'offline' AND n.trust_level = 'reduced'"},
		{"approve", 21, map[string]any{"action": "approve"}, true, "", "n.status = 'offline' AND n.approved_at > now() - interval '1 minute'"},
		{"revoke", 5, map[string]any{"action": "revoke", "reason": "Key leaked"}, true, "revoked",
			"n.status = 'revoked' AND NOT EXISTS (SELECT 1 FROM node_identities i WHERE i.node_id = n.id AND i.revoked_at IS NULL)"},
		{"retire", 6, map[string]any{"action": "retire"}, true, "revoked", "n.status = 'retired'"},
		{"refresh_plan", 7, map[string]any{"action": "refresh_plan"}, true, "refresh_plan", "true"},
		{"set_location", 9, map[string]any{"action": "set_location", "country": "us", "city": "Chicago", "latitude": 41.8781, "longitude": -87.6298}, true, "",
			`n.country = 'US' AND n.continent = 'NA' AND n.city = 'Chicago' AND n.latitude = 41.8781 AND n.longitude = -87.6298 AND n.location_override
				AND n.geo_source = 'operator' AND EXISTS (SELECT 1 FROM node_locations l WHERE l.node_id = n.id AND l.source = 'operator' AND l.city = 'Chicago')`},
		// The gazetteer entry wins over the location fields sent with it.
		{"set_location", 0, map[string]any{"action": "set_location", "city_id": 2867714, "country": "US", "city": "Elsewhere", "latitude": 0, "longitude": 0}, true, "",
			`n.country = 'DE' AND n.continent = 'EU' AND n.city = 'Munich' AND n.region_name = 'Bavaria' AND n.latitude = 48.1374 AND n.longitude = 11.5755
				AND n.location_override AND n.geo_source = 'operator' AND EXISTS (SELECT 1 FROM node_locations l WHERE l.node_id = n.id AND l.source = 'operator' AND l.city = 'Munich')`},
		{"set_role", 10, map[string]any{"action": "set_role", "role": "anchor"}, true, "", "n.role = 'anchor'"},
		// A platform node has no community owner left.
		{"set_ownership", 12, map[string]any{"action": "set_ownership", "ownership": "platform"}, true, "", "n.ownership = 'platform' AND n.owner_user_id IS NULL"},
		{"diagnostic", 11, map[string]any{"action": "diagnostic", "measurement_type": "ping", "target_id": cloudflare.ID.String()}, false, "",
			`EXISTS (SELECT 1 FROM measurement_jobs j WHERE j.node_id = n.id AND j.target_id = '` + cloudflare.ID.String() + `' AND j.measurement_type = 'ping'
				AND j.status = 'queued' AND j.campaign_id IS NULL AND j.not_after > now() AND j.not_after <= now() + interval '10 minutes' AND j.created_by IS NOT NULL)`},
	}
	for _, c := range cases {
		id := n[c.node].ID
		before := e.snap(id)
		res := e.do("POST", "/nodes/"+id.String()+"/actions", auth.RoleOperator, c.body)
		if res.status != 200 {
			t.Fatalf("%s: %d %s", c.name, res.status, res.raw)
		}
		var out NodeActionResult
		res.data(t, &out)
		after := e.snap(id)
		if out.Node.ID != id.String() {
			t.Errorf("%s: answered node %q", c.name, out.Node.ID)
		}
		if (out.JobID != nil) != (c.name == "diagnostic") {
			t.Errorf("%s: job_id = %v", c.name, out.JobID)
		}
		if !e.nodeIs(id, c.after) {
			t.Errorf("%s: the node is not in the expected state (%s)", c.name, c.after)
		}
		if c.bump != (after.plan != before.plan) {
			t.Errorf("%s: plan_version %q -> %q, want a change: %v", c.name, before.plan, after.plan, c.bump)
		}
		added := after.commands[len(before.commands):]
		if c.command == "" && len(added) != 0 || c.command != "" && !slices.Equal(added, []string{c.command}) {
			t.Errorf("%s: queued commands %v, want %q", c.name, added, c.command)
		}
		if after.events != before.events+1 {
			t.Errorf("%s: %d node events written, want 1", c.name, after.events-before.events)
		}
		if after.audits != before.audits+1 {
			t.Errorf("%s: %d audit rows written, want 1", c.name, after.audits-before.audits)
		}
		if got := e.queryInt(`SELECT count(*) FROM audit_logs WHERE entity_type = 'node' AND entity_id = $1 AND action = $2 AND actor_id = $3
			AND details ->> 'action' = $4 AND details ? 'changes'`, id.String(), "node."+c.name, e.users[auth.RoleOperator], c.name); got == 0 {
			t.Errorf("%s: no audit row with action, actor and changes", c.name)
		}
	}
	if e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'node.rename' AND details::text LIKE '%Rack 12%'`) != 1 {
		t.Error("the audit row of rename does not carry the new name")
	}
	if e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'node.set_location' AND details ->> 'city_id' = '2867714'`) != 1 {
		t.Error("the audit row of set_location does not carry the GeoNames id")
	}
	if e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'node.revoke' AND details ->> 'reason' = 'Key leaked'`) != 1 {
		t.Error("the audit row of revoke does not carry the reason")
	}
	if e.queryInt(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'admin_action' AND severity = 'critical' AND actor_user_id = $2`,
		n[5].ID, e.users[auth.RoleOperator]) != 1 {
		t.Error("revoke did not write a critical node event with the actor")
	}

	// The moved node (was FR, now US) answers to the country filter.
	var moved []contract.AdminNode
	e.get("/nodes?country=US&q="+n[9].Name).data(t, &moved)
	if len(moved) != 1 || moved[0].ID != n[9].ID.String() {
		t.Errorf("node list after set_location: %v", nodeNames(moved))
	}
}

func TestNodeActionRefusals(t *testing.T) {
	e := newEnv(t, withWorld())
	n := e.world.Nodes
	act := func(node uuid.UUID, body map[string]any) response {
		return e.do("POST", "/nodes/"+node.String()+"/actions", auth.RoleOperator, body)
	}
	for _, setup := range []struct {
		node int
		body map[string]any
	}{
		{5, map[string]any{"action": "revoke", "reason": "test"}},
		{6, map[string]any{"action": "retire"}},
		{2, map[string]any{"action": "pause"}},
	} {
		if res := act(n[setup.node].ID, setup.body); res.status != 200 {
			t.Fatalf("setup %v: %d %s", setup.body, res.status, res.raw)
		}
	}
	e.exec(`INSERT INTO target_blocklist (id, kind, value, reason) VALUES ($1, 'asn', '15169', 'test'), ($2, 'cidr', '9.9.9.0/24', 'test'),
		($3, 'hostname', 'expired.example', 'test')`, uuid.New(), uuid.New(), uuid.New())
	target := func(slug string) string { return e.world.Target(slug).ID.String() }
	diag := func(mtype, slug string) map[string]any {
		return map[string]any{"action": "diagnostic", "measurement_type": mtype, "target_id": target(slug)}
	}
	cases := []struct {
		name   string
		node   uuid.UUID
		body   map[string]any
		status int
		code   string
	}{
		{"approve an online node", n[12].ID, map[string]any{"action": "approve"}, 409, "conflict"},
		{"release a node that is not quarantined", n[12].ID, map[string]any{"action": "release_quarantine"}, 409, "conflict"},
		{"resume a node that is not paused", n[12].ID, map[string]any{"action": "resume"}, 409, "conflict"},
		{"pause twice", n[2].ID, map[string]any{"action": "pause"}, 409, "conflict"},
		{"end a maintenance that never began", n[12].ID, map[string]any{"action": "maintenance", "enabled": false}, 409, "conflict"},
		{"maintenance for a pending node", n[21].ID, map[string]any{"action": "maintenance", "enabled": true}, 409, "conflict"},
		{"quarantine twice", n[17].ID, map[string]any{"action": "quarantine", "reason": "again"}, 409, "conflict"},
		{"rename a revoked node", n[5].ID, map[string]any{"action": "rename", "display_name": "x"}, 409, "conflict"},
		{"approve a revoked node", n[5].ID, map[string]any{"action": "approve"}, 409, "conflict"},
		{"resume a retired node", n[6].ID, map[string]any{"action": "resume"}, 409, "conflict"},
		{"retire a retired node", n[6].ID, map[string]any{"action": "retire"}, 409, "conflict"},
		{"quarantine without a reason", n[12].ID, map[string]any{"action": "quarantine"}, 400, "validation"},
		{"revoke without a reason", n[12].ID, map[string]any{"action": "revoke", "reason": "   "}, 400, "validation"},
		{"unknown action", n[12].ID, map[string]any{"action": "reboot"}, 400, "validation"},
		{"no action", n[12].ID, map[string]any{}, 400, "validation"},
		{"rename without a name", n[12].ID, map[string]any{"action": "rename"}, 400, "validation"},
		{"bad tag", n[12].ID, map[string]any{"action": "set_tags", "tags": []string{"has space"}}, 400, "validation"},
		{"bad role", n[12].ID, map[string]any{"action": "set_role", "role": "controller"}, 400, "validation"},
		{"bad ownership", n[12].ID, map[string]any{"action": "set_ownership", "ownership": "enterprise"}, 400, "validation"},
		{"ownership it already has", n[12].ID, map[string]any{"action": "set_ownership", "ownership": "community"}, 409, "conflict"},
		{"maintenance without enabled", n[12].ID, map[string]any{"action": "maintenance"}, 400, "validation"},
		{"location out of range", n[12].ID, map[string]any{"action": "set_location", "country": "DE", "city": "Kiel", "latitude": 91, "longitude": 10}, 400, "validation"},
		{"location without coordinates", n[12].ID, map[string]any{"action": "set_location", "country": "DE", "city": "Kiel"}, 400, "validation"},
		{"location with an unknown city", n[12].ID, map[string]any{"action": "set_location", "city_id": 1}, 400, "validation"},
		{"location with a bad country", n[12].ID, map[string]any{"action": "set_location", "country": "Germany", "city": "Kiel", "latitude": 54, "longitude": 10}, 400, "validation"},
		{"unknown node", uuid.New(), map[string]any{"action": "pause"}, 404, "not_found"},
		{"diagnostic of an unknown type", n[12].ID, map[string]any{"action": "diagnostic", "measurement_type": "shell", "target_id": target("cloudflare-dns")}, 400, "validation"},
		{"diagnostic without a target", n[12].ID, map[string]any{"action": "diagnostic", "measurement_type": "ping"}, 400, "validation"},
		{"diagnostic against an unknown target", n[12].ID, map[string]any{"action": "diagnostic", "measurement_type": "ping", "target_id": uuid.NewString()}, 400, "validation"},
		{"diagnostic from an offline node", n[8].ID, diag("ping", "cloudflare-dns"), 409, "conflict"},
		{"diagnostic from a paused node", n[2].ID, diag("ping", "cloudflare-dns"), 409, "conflict"},
		{"diagnostic against a target in review", n[12].ID, diag("dns", "pending-target"), 409, "conflict"},
		{"diagnostic against a disabled target", n[12].ID, diag("http", "disabled-target"), 409, "conflict"},
		{"diagnostic with a type the target does not allow", n[12].ID, diag("http", "cloudflare-dns"), 409, "conflict"},
		{"diagnostic with a type the node cannot run", n[12].ID, diag("traceroute", "cloudflare-dns"), 409, "conflict"},
		{"diagnostic against a blocked ASN", n[12].ID, diag("dns", "google-dns"), 409, "conflict"},
		{"diagnostic against a blocked prefix", n[12].ID, diag("dns", "quad9-dns"), 409, "conflict"},
	}
	jobs, audits := e.queryInt(`SELECT count(*) FROM measurement_jobs`), e.queryInt(`SELECT count(*) FROM audit_logs`)
	for _, c := range cases {
		res := act(c.node, c.body)
		if res.status != c.status || res.code() != c.code {
			t.Errorf("%s: %d %s, want %d %s (%s)", c.name, res.status, res.code(), c.status, c.code, res.raw)
		}
	}
	if got := e.queryInt(`SELECT count(*) FROM measurement_jobs`); got != jobs {
		t.Errorf("refused diagnostics queued %d jobs", got-jobs)
	}
	if got := e.queryInt(`SELECT count(*) FROM audit_logs`); got != audits {
		t.Errorf("refused actions wrote %d audit rows", got-audits)
	}

	// Port rule: a target without a port from protocol.AllowedPorts cannot be
	// measured, an anchor target can.
	e.exec(`UPDATE targets SET ports = '{8053}' WHERE slug = 'a-root'`)
	if res := act(n[12].ID, diag("dns", "a-root")); res.status != 409 {
		t.Errorf("diagnostic against a port outside the allowed list: %d %s", res.status, res.raw)
	}
	e.exec(`UPDATE targets SET is_anchor = true WHERE slug = 'a-root'`)
	if res := act(n[12].ID, diag("dns", "a-root")); res.status != 200 {
		t.Errorf("diagnostic against an anchor target: %d %s", res.status, res.raw)
	}
	// The job takes the parameters of the node's own assignment for the target.
	if res := act(n[12].ID, diag("dns", "cloudflare-dns")); res.status != 200 {
		t.Fatalf("diagnostic: %d %s", res.status, res.raw)
	}
	if e.queryInt(`SELECT count(*) FROM measurement_jobs WHERE node_id = $1 AND target_id = $2 AND params ->> 'qname' = 'example.com'`,
		n[12].ID, e.world.Target("cloudflare-dns").ID) != 1 {
		t.Error("the diagnostic job does not carry the parameters of the plan")
	}

	// Reading is all an analyst may do.
	for _, path := range []string{"/nodes/" + n[12].ID.String() + "/actions", "/nodes/bulk"} {
		if res := e.do("POST", path, auth.RoleAnalyst, map[string]any{"action": "pause"}); res.status != 403 || res.code() != "forbidden" {
			t.Errorf("analyst POST %s: %d %s", path, res.status, res.code())
		}
	}
	if e.nodeIs(n[12].ID, "n.paused") {
		t.Error("the analyst paused a node")
	}
}

func TestNodeBulk(t *testing.T) {
	e := newEnv(t, withWorld())
	n := e.world.Nodes
	ids := []string{n[13].ID.String(), n[14].ID.String(), n[15].ID.String(), n[13].ID.String()}
	before := []nodeSnap{e.snap(n[13].ID), e.snap(n[14].ID), e.snap(n[15].ID)}
	res := e.do("POST", "/nodes/bulk", auth.RoleOperator, map[string]any{"ids": ids, "action": map[string]any{"action": "pause", "reason": "Rollout"}})
	if res.status != 200 {
		t.Fatalf("bulk pause: %d %s", res.status, res.raw)
	}
	var out NodeBulkResult
	res.data(t, &out)
	if out.Action != "pause" || out.Applied != 3 || len(out.NodeIDs) != 3 {
		t.Errorf("bulk result: %+v", out)
	}
	for i, idx := range []int{13, 14, 15} {
		after := e.snap(n[idx].ID)
		if !e.nodeIs(n[idx].ID, "n.paused AND n.paused_reason = 'Rollout'") || after.plan == before[i].plan ||
			after.events != before[i].events+1 || after.audits != before[i].audits+1 || !slices.Equal(after.commands, []string{"pause"}) {
			t.Errorf("node %d after bulk pause: %+v (before %+v)", idx, after, before[i])
		}
	}
	if e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'node.pause' AND (details ->> 'bulk')::int = 3`) != 3 {
		t.Error("the audit rows of the bulk action do not carry its size")
	}

	// One node that cannot take the action stops all of them.
	mixed := []string{n[16].ID.String(), n[13].ID.String()}
	res = e.do("POST", "/nodes/bulk", auth.RoleOperator, map[string]any{"ids": mixed, "action": map[string]any{"action": "pause"}})
	if res.status != 409 || !strings.Contains(string(res.raw), n[13].Name) {
		t.Errorf("bulk with a paused node: %d %s", res.status, res.raw)
	}
	if e.nodeIs(n[16].ID, "n.paused") {
		t.Error("a refused bulk action changed a node")
	}

	many := make([]string, 501)
	for i := range many {
		many[i] = uuid.NewString()
	}
	for name, body := range map[string]map[string]any{
		"more than 500 nodes": {"ids": many, "action": map[string]any{"action": "pause"}},
		"no nodes":            {"ids": []string{}, "action": map[string]any{"action": "pause"}},
		"a bad ID":            {"ids": []string{"nope"}, "action": map[string]any{"action": "pause"}},
		"an unknown node":     {"ids": []string{n[16].ID.String(), uuid.NewString()}, "action": map[string]any{"action": "pause"}},
		"rename":              {"ids": []string{n[16].ID.String()}, "action": map[string]any{"action": "rename", "display_name": "x"}},
		"diagnostic": {"ids": []string{n[16].ID.String()}, "action": map[string]any{"action": "diagnostic", "measurement_type": "ping",
			"target_id": e.world.Target("cloudflare-dns").ID.String()}},
		"a missing reason": {"ids": []string{n[16].ID.String()}, "action": map[string]any{"action": "revoke"}},
	} {
		if res := e.do("POST", "/nodes/bulk", auth.RoleOperator, body); res.status != 400 || res.code() != "validation" {
			t.Errorf("bulk with %s: %d %s", name, res.status, res.raw)
		}
	}
	if e.nodeIs(n[16].ID, "n.paused OR n.status <> 'online'") {
		t.Error("a refused bulk action changed a node")
	}
}

func TestNodeEvents(t *testing.T) {
	e := newEnv(t, withWorld())
	id := e.world.Nodes[0].ID
	for _, body := range []map[string]any{{"action": "pause", "reason": "one"}, {"action": "resume"}, {"action": "quarantine", "reason": "two"}} {
		if res := e.do("POST", "/nodes/"+id.String()+"/actions", auth.RoleOperator, body); res.status != 200 {
			t.Fatalf("%v: %d %s", body, res.status, res.raw)
		}
	}
	base := "/nodes/" + id.String() + "/events"
	var all []contract.NodeEvent
	e.get(base).data(t, &all)
	want := e.queryInt(`SELECT count(*) FROM node_events WHERE node_id = $1`, id)
	if len(all) != want || want < 5 {
		t.Fatalf("%d events, the table has %d", len(all), want)
	}
	for i := 1; i < len(all); i++ {
		if all[i].At.Time.After(all[i-1].At.Time) {
			t.Errorf("events are not sorted newest first at %d", i)
		}
	}
	newest := all[0]
	if newest.Kind != "admin_action" || newest.Severity != "warning" || newest.Actor == nil || *newest.Actor != "operator@example.org" ||
		!strings.Contains(newest.Message, "two") || !strings.Contains(string(newest.Details), `"quarantine"`) {
		t.Errorf("newest event: %+v", newest)
	}
	if last := all[len(all)-1]; last.Kind != "registered" || last.Actor != nil {
		t.Errorf("oldest event: %+v", last)
	}

	var walked []string
	for cursor, pages := "", 0; ; pages++ {
		var page []contract.NodeEvent
		res := e.get(base + "?limit=2&cursor=" + cursor)
		res.data(t, &page)
		for _, ev := range page {
			walked = append(walked, ev.ID)
		}
		if cursor, _ = res.page(t); cursor == "" {
			break
		}
		if pages > 20 {
			t.Fatal("the cursor does not end")
		}
	}
	ids := make([]string, len(all))
	for i, ev := range all {
		ids[i] = ev.ID
	}
	if !slices.Equal(walked, ids) {
		t.Errorf("cursor walk: %v, want %v", walked, ids)
	}

	var filtered []contract.NodeEvent
	e.get(base+"?kind=registered,status_change").data(t, &filtered)
	if len(filtered) != 2 {
		t.Errorf("kind filter: %d events", len(filtered))
	}
	e.get(base+"?severity=warning").data(t, &filtered)
	if len(filtered) != 1 || filtered[0].ID != newest.ID {
		t.Errorf("severity filter: %d events", len(filtered))
	}
	for path, status := range map[string]int{
		base + "?severity=loud": 400, base + "?cursor=nope": 400, "/nodes/" + uuid.NewString() + "/events": 404, "/nodes/nope/events": 404,
	} {
		if res := e.do("GET", path, auth.RoleAnalyst, nil); res.status != status {
			t.Errorf("GET %s: %d, want %d", path, res.status, status)
		}
	}
}

func TestNodeAssignments(t *testing.T) {
	e := newEnv(t, withWorld())
	ctx := context.Background()
	id := e.world.Nodes[0].ID
	quad9 := e.world.Target("quad9-dns")

	// One result newer than the fixture that failed: it has no latency.
	var task uuid.UUID
	if err := e.pool.QueryRow(ctx, `SELECT id FROM measurement_assignments WHERE node_id = $1 AND target_id = $2`, id, quad9.ID).Scan(&task); err != nil {
		t.Fatal(err)
	}
	batch, err := e.ch.PrepareBatch(ctx, `INSERT INTO measurements (result_id, node_id, target_id, task_id, type, scheduled_at, started_at, received_at,
		success, error_class, ip_version, quality, latency_ms)`)
	if err != nil {
		t.Fatal(err)
	}
	at := e.now.Add(-5 * time.Second)
	if err := batch.Append(uuid.New(), id, quad9.ID, task, "dns", at, at, at, uint8(0), "timeout", uint8(4), uint8(100), (*float32)(nil)); err != nil {
		t.Fatal(err)
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}

	base := "/nodes/" + id.String() + "/assignments"
	var all []contract.NodeAssignment
	e.get(base).data(t, &all)
	if len(all) != 5 {
		t.Fatalf("%d assignments, want 5", len(all))
	}
	for _, a := range all {
		if a.Target.Name == "" || a.Target.Host == "" || a.Plan.Name == "" || a.IntervalSec != 300 || a.IPVersion != 4 || a.Score != 0.8 ||
			a.DistanceKm == nil || *a.DistanceKm != 420 {
			t.Errorf("assignment %s: %+v", a.ID, a)
		}
		if len(a.Reasons) != 2 || a.Reasons[0].Code != "regional_coverage" || a.Reasons[0].Weight != 0.5 || a.Reasons[0].Text == "" {
			t.Errorf("assignment %s: reasons %+v", a.ID, a.Reasons)
		}
		if a.LastResult == nil || a.SuccessRate1h == nil || *a.SuccessRate1h < 0 || *a.SuccessRate1h > 1 {
			t.Fatalf("assignment %s: last_result %v, success_rate_1h %v", a.ID, a.LastResult, a.SuccessRate1h)
		}
		if a.ID == task.String() {
			if a.LastResult.Success || a.LastResult.LatencyMs != nil || a.LastResult.ErrorClass != "timeout" || !a.LastResult.At.Time.Equal(at) {
				t.Errorf("failed last result: %+v", a.LastResult)
			}
			if *a.SuccessRate1h >= 1 {
				t.Errorf("success_rate_1h = %v with failures in the last hour", *a.SuccessRate1h)
			}
		} else if !a.LastResult.Success || a.LastResult.LatencyMs == nil || !a.LastResult.At.Time.Equal(e.now.Add(-30*time.Second)) {
			t.Errorf("last result of %s: %+v", a.Target.Name, a.LastResult)
		}
	}

	seen := map[string]bool{}
	for cursor, pages := "", 0; ; pages++ {
		var page []contract.NodeAssignment
		res := e.get(base + "?limit=2&cursor=" + cursor)
		res.data(t, &page)
		for _, a := range page {
			seen[a.ID] = true
		}
		if cursor, _ = res.page(t); cursor == "" {
			break
		}
		if pages > 5 {
			t.Fatal("the cursor does not end")
		}
	}
	if len(seen) != 5 {
		t.Errorf("cursor walk saw %d assignments", len(seen))
	}

	e.exec(`UPDATE measurement_assignments SET active = false WHERE id = $1`, task)
	e.get(base).data(t, &all)
	if len(all) != 4 {
		t.Errorf("%d active assignments after one ended", len(all))
	}
	e.get(base+"?active=false").data(t, &all)
	if len(all) != 1 || all[0].ID != task.String() {
		t.Errorf("inactive assignments: %d", len(all))
	}
	// A node without assignments has an empty list, not null.
	res := e.get("/nodes/" + e.world.Nodes[8].ID.String() + "/assignments")
	if !strings.Contains(string(res.raw), `"data":[]`) {
		t.Errorf("node without assignments: %s", res.raw)
	}
	if res := e.do("GET", "/nodes/"+uuid.NewString()+"/assignments", auth.RoleAnalyst, nil); res.status != 404 {
		t.Errorf("unknown node: %d", res.status)
	}
}

func TestNodeMeasurements(t *testing.T) {
	e := newEnv(t, withWorld())
	node := e.world.Nodes[0]
	base := "/nodes/" + node.ID.String() + "/measurements"
	walk := func(query string, limit string) []contract.MeasurementRow {
		t.Helper()
		var all []contract.MeasurementRow
		for cursor, pages := "", 0; ; pages++ {
			var page []contract.MeasurementRow
			res := e.get(base + "?" + query + "&limit=" + limit + "&cursor=" + cursor)
			res.data(t, &page)
			all = append(all, page...)
			if cursor, _ = res.page(t); cursor == "" {
				return all
			}
			if pages > 50 {
				t.Fatal("the cursor does not end")
			}
		}
	}
	// 5 assignments, 36 results each in the last three hours, 12 a day ago.
	rows := walk("range=6h", "50")
	if len(rows) != 180 {
		t.Fatalf("%d rows in 6h, want 180", len(rows))
	}
	seen := map[string]bool{}
	for i, m := range rows {
		seen[m.ResultID] = true
		if m.Node.ID != node.ID.String() || m.Node.Name != node.Name || m.Target.Name == "" || m.Type == "" || m.IPVersion == 0 {
			t.Fatalf("row %d: %+v", i, m)
		}
		if i > 0 && m.StartedAt.Time.After(rows[i-1].StartedAt.Time) {
			t.Fatalf("rows are not sorted newest first at %d", i)
		}
		if m.Success != (m.LatencyMs != nil) {
			t.Fatalf("row %d: success %v with latency %v", i, m.Success, m.LatencyMs)
		}
	}
	if len(seen) != 180 {
		t.Errorf("the cursor repeated rows: %d distinct of 180", len(seen))
	}
	// Five results share every start time: a page size that cuts through
	// them must not lose or repeat any.
	if got := walk("range=6h", "7"); len(got) != 180 {
		t.Errorf("%d rows with page size 7, want 180", len(got))
	}
	if got := walk("range=7d", "200"); len(got) != 240 {
		t.Errorf("%d rows in 7d, want 240", len(got))
	}
	if got := walk("range=6h&type=http", "200"); len(got) != 72 {
		t.Errorf("%d http rows, want 72", len(got))
	}
	quad9 := walk("range=6h&target="+e.world.Target("quad9-dns").ID.String(), "200")
	failed := 0
	for _, m := range quad9 {
		if !m.Success {
			failed++
		}
	}
	if len(quad9) != 36 || failed == 0 {
		t.Fatalf("quad9 rows: %d, failed %d", len(quad9), failed)
	}
	onlyFailed := walk("range=6h&success=false&target="+e.world.Target("quad9-dns").ID.String(), "200")
	if len(onlyFailed) != failed {
		t.Errorf("success=false: %d rows, want %d", len(onlyFailed), failed)
	}
	for _, m := range onlyFailed {
		if m.Success || m.ErrorClass == "" {
			t.Errorf("success=false returned %+v", m)
		}
	}
	for path, status := range map[string]int{
		base + "?type=shell": 400, base + "?cursor=nope": 400, base + "?range=forever": 400, base + "?target=nope": 400,
		"/nodes/" + uuid.NewString() + "/measurements": 404,
	} {
		if res := e.do("GET", path, auth.RoleAnalyst, nil); res.status != status {
			t.Errorf("GET %s: %d, want %d", path, res.status, status)
		}
	}
}

func TestNodeMetrics(t *testing.T) {
	e := newEnv(t, withWorld())
	ctx := context.Background()
	id := e.world.Nodes[0].ID
	batch, err := e.ch.PrepareBatch(ctx, `INSERT INTO node_metrics (node_id, at, status, cpu_percent, memory_rss_mb, queue_results, traffic_bytes_day,
		clock_offset_ms, heartbeat_gap_ms)`)
	if err != nil {
		t.Fatal(err)
	}
	minute := e.now.Truncate(time.Minute).Add(-10 * time.Minute)
	offset := int32(12)
	for _, m := range []struct {
		at      time.Time
		cpu     float32
		traffic uint64
		offset  *int32
		gap     uint32
	}{
		{minute.Add(5 * time.Second), 10, 1000, &offset, 30000},
		{minute.Add(35 * time.Second), 20, 3000, nil, 31000},
		{minute.Add(3 * time.Minute), 40, 9000, nil, 30500},
	} {
		if err := batch.Append(id, m.at, "online", m.cpu, float32(64), uint32(4), m.traffic, m.offset, m.gap); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}

	var out contract.TimeseriesResponse
	e.get("/nodes/"+id.String()+"/metrics?range=1h").data(t, &out)
	if out.Range != "1h" || out.Resolution != "1m" || len(out.Series) != 6 || out.Annotations == nil {
		t.Fatalf("metrics: range %q resolution %q, %d series", out.Range, out.Resolution, len(out.Series))
	}
	series := map[string]contract.Series{}
	for _, s := range out.Series {
		series[s.Key] = s
		if len(s.Points) < 60 || len(s.Points) > 61 || s.Unit == "" || s.Label == "" {
			t.Errorf("series %s: %d points, unit %q", s.Key, len(s.Points), s.Unit)
		}
	}
	at := func(key string, t0 time.Time) *float64 {
		for _, p := range series[key].Points {
			if p.T.Time.Equal(t0) {
				return p.V
			}
		}
		t.Fatalf("series %s has no bucket at %s", key, t0)
		return nil
	}
	check := func(key string, t0 time.Time, want *float64) {
		t.Helper()
		got := at(key, t0)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%s at %s: %v, want %v", key, t0.Format("15:04"), got, want)
		}
	}
	check("cpu_percent", minute, contract.F(15))
	check("cpu_percent", minute.Add(3*time.Minute), contract.F(40))
	check("cpu_percent", minute.Add(time.Minute), nil)
	check("memory_rss_mb", minute, contract.F(64))
	check("queue_results", minute, contract.F(4))
	check("traffic_bytes_day", minute, contract.F(3000))
	check("heartbeat_gap_ms", minute, contract.F(31000))
	check("clock_offset_ms", minute, contract.F(12))
	check("clock_offset_ms", minute.Add(3*time.Minute), nil)
	values := 0
	for _, p := range series["cpu_percent"].Points {
		if p.V != nil {
			values++
		}
	}
	if values != 2 {
		t.Errorf("cpu_percent has %d buckets with a value, want 2: a gap is null, not 0", values)
	}

	// A node that never reported metrics has series without values.
	e.get("/nodes/"+e.world.Nodes[1].ID.String()+"/metrics").data(t, &out)
	if out.Range != "24h" || len(out.Series) != 6 {
		t.Fatalf("metrics of a silent node: %+v", out)
	}
	for _, s := range out.Series {
		for _, p := range s.Points {
			if p.V != nil {
				t.Fatalf("series %s of a silent node has a value", s.Key)
			}
		}
	}
	if res := e.do("GET", "/nodes/"+uuid.NewString()+"/metrics", auth.RoleAnalyst, nil); res.status != 404 {
		t.Errorf("unknown node: %d", res.status)
	}
}

func TestNodeResourcesWithoutClickHouse(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/measurements", "/metrics"} {
		res := e.do("GET", "/nodes/"+uuid.NewString()+path, auth.RoleAnalyst, nil)
		if res.status != 503 || res.code() != "unavailable" {
			t.Errorf("GET %s without ClickHouse: %d %s", path, res.status, res.code())
		}
	}
}
