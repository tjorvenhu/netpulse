package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func (e *env) plan(id uuid.UUID) string {
	e.t.Helper()
	return e.snap(id).plan
}

// plans returns the plan version of every node of the fixture.
func (e *env) plans() map[uuid.UUID]string {
	e.t.Helper()
	out := map[uuid.UUID]string{}
	for _, n := range e.world.Nodes {
		out[n.ID] = e.plan(n.ID)
	}
	return out
}

// bumped returns the names of the nodes whose plan version changed.
func (e *env) bumped(before map[uuid.UUID]string) []string {
	e.t.Helper()
	var out []string
	for _, n := range e.world.Nodes {
		if e.plan(n.ID) != before[n.ID] {
			out = append(out, n.Name)
		}
	}
	sort.Strings(out)
	return out
}

func (e *env) namesIn(countries ...string) []string {
	var out []string
	for _, n := range e.world.Nodes {
		for _, c := range countries {
			if n.Country == c {
				out = append(out, n.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func sameNames(a, b []string) bool {
	return strings.Join(a, ",") == strings.Join(b, ",")
}

func TestEnrollmentTokens(t *testing.T) {
	e := newEnv(t, withWorld())
	body := map[string]any{"label": "Rack Frankfurt", "ownership": "platform", "is_anchor": true, "default_tags": []string{"FRA", "rack"},
		"max_uses": 3, "expires_at": e.now.Add(48 * time.Hour).Format(time.RFC3339)}
	if res := e.do("POST", "/enrollment-tokens", auth.RoleOperator, body); res.status != 403 {
		t.Fatalf("operator creates a token: %d %s", res.status, res.raw)
	}
	res := e.do("POST", "/enrollment-tokens", auth.RoleAdministrator, body)
	if res.status != 201 {
		t.Fatalf("create: %d %s", res.status, res.raw)
	}
	var created EnrollmentTokenCreated
	res.data(t, &created)
	if len(created.Token) < 40 || created.State != "active" || created.Label != "Rack Frankfurt" || !created.IsAnchor || !created.AutoApprove ||
		created.MaxUses == nil || *created.MaxUses != 3 || created.Uses != 0 || strings.Join(created.DefaultTags, ",") != "fra,rack" ||
		created.ExpiresAt == nil || created.CreatedBy == nil || *created.CreatedBy != "administrator@example.org" {
		t.Errorf("created token: %+v", created)
	}
	if e.queryInt(`SELECT count(*) FROM enrollment_tokens WHERE id = $1 AND token_hash = $2`, created.ID, auth.HashToken(created.Token)) != 1 {
		t.Error("the stored hash is not the SHA-256 of the token")
	}
	if e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'enrollment_token.create' AND entity_id = $1`, created.ID) != 1 ||
		e.queryInt(`SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%'`, created.Token) != 0 {
		t.Error("the audit log has no row for the token or carries the secret")
	}

	res = e.do("GET", "/enrollment-tokens", auth.RoleAdministrator, nil)
	var list []EnrollmentToken
	res.data(t, &list)
	if res.status != 200 || len(list) != 2 || list[0].ID != created.ID || list[1].Label != "Fixture token" {
		t.Fatalf("list: %d %s", res.status, res.raw)
	}
	if strings.Contains(string(res.raw), created.Token) || strings.Contains(string(res.raw), `"token"`) {
		t.Error("the list shows a token secret")
	}
	res = e.do("GET", "/enrollment-tokens?limit=1", auth.RoleAdministrator, nil)
	next, _ := res.page(t)
	e.do("GET", "/enrollment-tokens?limit=1&cursor="+next, auth.RoleAdministrator, nil).data(t, &list)
	if next == "" || len(list) != 1 || list[0].Label != "Fixture token" {
		t.Errorf("second page: %+v", list)
	}

	for name, bad := range map[string]map[string]any{
		"no label":             {"label": " "},
		"bad ownership":        {"label": "x", "ownership": "mine"},
		"community anchor":     {"label": "x", "ownership": "community", "is_anchor": true},
		"expiry in the past":   {"label": "x", "expires_at": e.now.Add(-time.Hour).Format(time.RFC3339)},
		"zero uses":            {"label": "x", "max_uses": 0},
		"unknown owner":        {"label": "x", "owner_user_id": uuid.NewString()},
		"owner that is no ID":  {"label": "x", "owner_user_id": "me"},
		"tag with a space":     {"label": "x", "default_tags": []string{"a b"}},
		"label with a newline": {"label": "a\nb"},
	} {
		if res := e.do("POST", "/enrollment-tokens", auth.RoleAdministrator, bad); res.status != 400 || res.code() != "validation" {
			t.Errorf("create with %s: %d %s", name, res.status, res.raw)
		}
	}

	path := "/enrollment-tokens/" + created.ID
	if res := e.do("DELETE", path, auth.RoleOperator, nil); res.status != 403 {
		t.Errorf("operator revokes a token: %d", res.status)
	}
	for i := 0; i < 2; i++ {
		if res := e.do("DELETE", path, auth.RoleAdministrator, nil); res.status != 204 {
			t.Fatalf("revoke: %d %s", res.status, res.raw)
		}
	}
	if e.queryInt(`SELECT count(*) FROM enrollment_tokens WHERE id = $1 AND revoked_at IS NOT NULL`, created.ID) != 1 ||
		e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = 'enrollment_token.revoke' AND entity_id = $1`, created.ID) != 1 {
		t.Error("revoking twice must revoke once and write one audit row")
	}
	if res := e.do("DELETE", "/enrollment-tokens/"+uuid.NewString(), auth.RoleAdministrator, nil); res.status != 404 {
		t.Errorf("revoke an unknown token: %d", res.status)
	}
	e.exec(`UPDATE enrollment_tokens SET uses = max_uses WHERE label = 'Fixture token'`)
	for state, label := range map[string]string{"revoked": "Rack Frankfurt", "exhausted": "Fixture token"} {
		e.do("GET", "/enrollment-tokens?state="+state, auth.RoleAdministrator, nil).data(t, &list)
		if len(list) != 1 || list[0].Label != label || list[0].State != state {
			t.Errorf("state=%s: %+v", state, list)
		}
	}
	e.do("GET", "/enrollment-tokens?state=active,expired", auth.RoleAdministrator, nil).data(t, &list)
	if len(list) != 0 {
		t.Errorf("state=active,expired: %+v", list)
	}
	e.exec(`UPDATE enrollment_tokens SET uses = 0, expires_at = $1 WHERE label = 'Fixture token'`, e.now.Add(-time.Minute))
	e.do("GET", "/enrollment-tokens?state=expired", auth.RoleAdministrator, nil).data(t, &list)
	if len(list) != 1 || list[0].State != "expired" {
		t.Errorf("state=expired: %+v", list)
	}
}

func TestNodeGroups(t *testing.T) {
	e := newEnv(t, withWorld())
	n := e.world.Nodes
	rule := func(countries ...string) map[string]any {
		return map[string]any{"all": []any{map[string]any{"field": "country", "op": "in", "value": countries}}}
	}
	memberNames := func(group string, query string) []string {
		t.Helper()
		var out []string
		for cursor, pages := "", 0; ; pages++ {
			var page []contract.AdminNode
			res := e.get("/node-groups/" + group + "/members?" + query + "&cursor=" + cursor)
			res.data(t, &page)
			out = append(out, nodeNames(page)...)
			if cursor, _ = res.page(t); cursor == "" {
				break
			}
			if pages > 30 {
				t.Fatal("the cursor does not end")
			}
		}
		sort.Strings(out)
		return out
	}

	// A dynamic group is filled when it is created.
	before := e.plans()
	res := e.do("POST", "/node-groups", auth.RoleOperator, map[string]any{"slug": "FR-Nodes", "name": "France", "kind": "dynamic", "rules": rule("FR")})
	if res.status != 201 {
		t.Fatalf("create dynamic group: %d %s", res.status, res.raw)
	}
	var fr NodeGroup
	res.data(t, &fr)
	if fr.Slug != "fr-nodes" || fr.Kind != "dynamic" || fr.Members != 4 || fr.Policies != 0 || !strings.Contains(string(fr.Rules), `"FR"`) {
		t.Errorf("created group: %+v", fr)
	}
	if got := e.bumped(before); !sameNames(got, e.namesIn("FR")) {
		t.Errorf("nodes with a new plan after create: %v, want the French nodes", got)
	}
	if got := memberNames(fr.ID, "limit=3"); !sameNames(got, e.namesIn("FR")) {
		t.Errorf("members: %v", got)
	}
	if e.queryInt(`SELECT count(*) FROM node_group_members WHERE group_id = $1 AND source = 'rule'`, fr.ID) != 4 {
		t.Error("the members of a dynamic group are not marked as rule members")
	}

	// New rules are evaluated at once; only nodes that enter or leave get a new plan.
	before = e.plans()
	res = e.do("PATCH", "/node-groups/"+fr.ID, auth.RoleOperator, map[string]any{"name": "France and Japan", "rules": rule("FR", "JP")})
	res.data(t, &fr)
	if res.status != 200 || fr.Members != 6 || fr.Name != "France and Japan" {
		t.Fatalf("update rules: %d %+v", res.status, fr)
	}
	if got := e.bumped(before); !sameNames(got, e.namesIn("JP")) {
		t.Errorf("nodes with a new plan after the rule change: %v, want the Japanese nodes", got)
	}
	if got := memberNames(fr.ID, "limit=50&country=JP"); !sameNames(got, e.namesIn("JP")) {
		t.Errorf("members filtered by country: %v", got)
	}

	// A node that moves out of the rule leaves the group with the action.
	if res := e.do("POST", "/nodes/"+n[9].ID.String()+"/actions", auth.RoleOperator,
		map[string]any{"action": "set_location", "country": "US", "city": "Boston", "latitude": 42.36, "longitude": -71.06}); res.status != 200 {
		t.Fatalf("set_location: %d %s", res.status, res.raw)
	}
	e.get("/node-groups/"+fr.ID).data(t, &fr)
	if fr.Members != 5 {
		t.Errorf("members after a node moved to the US: %d, want 5", fr.Members)
	}

	// Preview stores nothing.
	groups := e.queryInt(`SELECT count(*) FROM node_groups`)
	res = e.do("POST", "/node-groups/preview", auth.RoleOperator, map[string]any{"rules": map[string]any{"all": []any{
		map[string]any{"field": "country", "op": "eq", "value": "DE"}, map[string]any{"field": "has_ipv6", "op": "eq", "value": true}}}})
	var preview NodeGroupPreview
	res.data(t, &preview)
	want := 0
	for _, node := range n {
		if node.Country == "DE" && node.HasIPv6 {
			want++
		}
	}
	if res.status != 200 || preview.Count != want || len(preview.Sample) != want || want == 0 {
		t.Fatalf("preview: %d, count %d, sample %d, want %d", res.status, preview.Count, len(preview.Sample), want)
	}
	for i, s := range preview.Sample {
		if s.Country == nil || *s.Country != "DE" || s.Name == "" || s.Status == "" || i > 0 && s.Name < preview.Sample[i-1].Name {
			t.Errorf("preview sample %d: %+v", i, s)
		}
	}
	res = e.do("POST", "/node-groups/preview", auth.RoleOperator, map[string]any{"rules": rule("DE", "FR", "US", "JP", "BR")})
	res.data(t, &preview)
	if preview.Count != 24 || len(preview.Sample) != 20 {
		t.Errorf("preview of all nodes: count %d, sample %d", preview.Count, len(preview.Sample))
	}
	if e.queryInt(`SELECT count(*) FROM node_groups`) != groups {
		t.Error("preview created a group")
	}
	res = e.do("POST", "/node-groups/preview", auth.RoleOperator, map[string]any{"rules": map[string]any{"all": []any{
		map[string]any{"field": "country", "op": "eq", "value": "DE"}, map[string]any{"field": "shoe_size", "op": "eq", "value": 44}}}})
	if res.status != 400 || !strings.Contains(string(res.raw), `"field":"rules.all[1]`) {
		t.Errorf("preview with an unknown field: %d %s", res.status, res.raw)
	}
	if res := e.do("POST", "/node-groups/preview", auth.RoleAnalyst, map[string]any{"rules": rule("DE")}); res.status != 403 {
		t.Errorf("analyst previews: %d", res.status)
	}

	// Static groups take node IDs.
	before = e.plans()
	res = e.do("POST", "/node-groups", auth.RoleOperator, map[string]any{"slug": "lab", "name": "Lab", "description": "Bench nodes",
		"node_ids": []string{n[0].ID.String(), n[1].ID.String(), n[0].ID.String()}})
	var lab NodeGroup
	res.data(t, &lab)
	if res.status != 201 || lab.Kind != "static" || lab.Members != 2 || string(lab.Rules) != "null" {
		t.Fatalf("create static group: %d %s", res.status, res.raw)
	}
	entered := []string{n[0].Name, n[1].Name}
	sort.Strings(entered)
	if got := e.bumped(before); !sameNames(got, entered) {
		t.Errorf("nodes with a new plan after create: %v, want %v", got, entered)
	}
	before = e.plans()
	res = e.do("PATCH", "/node-groups/"+lab.ID, auth.RoleOperator, map[string]any{"node_ids": []string{n[1].ID.String(), n[2].ID.String()}})
	res.data(t, &lab)
	changed := []string{n[0].Name, n[2].Name}
	sort.Strings(changed)
	if got := e.bumped(before); res.status != 200 || lab.Members != 2 || !sameNames(got, changed) {
		t.Errorf("replace members: %d, members %d, new plans %v, want %v", res.status, lab.Members, got, changed)
	}
	if got := memberNames(lab.ID, "limit=50"); len(got) != 2 || !strings.Contains(strings.Join(got, ","), n[2].Name) {
		t.Errorf("static members: %v", got)
	}
	before = e.plans()
	if res := e.do("PATCH", "/node-groups/"+lab.ID, auth.RoleOperator, map[string]any{"description": "Changed"}); res.status != 200 || len(e.bumped(before)) != 0 {
		t.Errorf("a new description: %d, new plans %v", res.status, e.bumped(before))
	}

	for name, c := range map[string]struct {
		method, path string
		body         map[string]any
		status       int
	}{
		"duplicate slug":              {"POST", "/node-groups", map[string]any{"slug": "lab", "name": "Again"}, 409},
		"bad slug":                    {"POST", "/node-groups", map[string]any{"slug": "-x", "name": "X"}, 400},
		"no name":                     {"POST", "/node-groups", map[string]any{"slug": "noname"}, 400},
		"bad kind":                    {"POST", "/node-groups", map[string]any{"slug": "kind", "name": "X", "kind": "magic"}, 400},
		"dynamic without rules":       {"POST", "/node-groups", map[string]any{"slug": "norules", "name": "X", "kind": "dynamic"}, 400},
		"dynamic with nodes":          {"POST", "/node-groups", map[string]any{"slug": "mixed", "name": "X", "kind": "dynamic", "rules": rule("DE"), "node_ids": []string{n[0].ID.String()}}, 400},
		"static with rules":           {"POST", "/node-groups", map[string]any{"slug": "mixed", "name": "X", "rules": rule("DE")}, 400},
		"unknown node":                {"POST", "/node-groups", map[string]any{"slug": "ghost", "name": "X", "node_ids": []string{uuid.NewString()}}, 400},
		"bad operator in rules":       {"POST", "/node-groups", map[string]any{"slug": "badop", "name": "X", "kind": "dynamic", "rules": map[string]any{"field": "asn", "op": "contains", "value": 1}}, 400},
		"rules on a static group":     {"PATCH", "/node-groups/" + lab.ID, map[string]any{"rules": rule("DE")}, 400},
		"node IDs on a dynamic group": {"PATCH", "/node-groups/" + fr.ID, map[string]any{"node_ids": []string{n[0].ID.String()}}, 400},
		"patch of an unknown group":   {"PATCH", "/node-groups/" + uuid.NewString(), map[string]any{"name": "X"}, 404},
		"delete of an unknown group":  {"DELETE", "/node-groups/" + uuid.NewString(), nil, 404},
		"group with a policy":         {"DELETE", "/node-groups/" + e.world.GroupStatic.String(), nil, 409},
	} {
		if res := e.do(c.method, c.path, auth.RoleOperator, c.body); res.status != c.status {
			t.Errorf("%s: %d, want %d (%s)", name, res.status, c.status, res.raw)
		}
	}
	if e.queryInt(`SELECT count(*) FROM node_groups WHERE slug IN ('ghost', 'mixed', 'norules', 'badop')`) != 0 {
		t.Error("a refused request left a group behind")
	}
	if res := e.do("POST", "/node-groups", auth.RoleAnalyst, map[string]any{"slug": "analyst", "name": "X"}); res.status != 403 {
		t.Errorf("analyst creates a group: %d", res.status)
	}

	var list []NodeGroup
	e.get("/node-groups").data(t, &list)
	var slugs []string
	for _, g := range list {
		slugs = append(slugs, g.Slug)
	}
	if strings.Join(slugs, ",") != "canaries,de-residential,fr-nodes,lab" {
		t.Errorf("group list: %v", slugs)
	}
	if list[0].Policies != 1 || list[0].Members != 2 {
		t.Errorf("canaries: %+v", list[0])
	}
	res = e.get("/node-groups?limit=3")
	next, _ := res.page(t)
	e.get("/node-groups?limit=3&cursor="+next).data(t, &list)
	if len(list) != 1 || list[0].Slug != "lab" {
		t.Errorf("second page of groups: %+v", list)
	}
	e.get("/node-groups?kind=dynamic&q=FRANCE").data(t, &list)
	if len(list) != 1 || list[0].Slug != "fr-nodes" {
		t.Errorf("filtered groups: %+v", list)
	}

	// A group a plan selects nodes by cannot go.
	e.exec(`UPDATE measurement_plans SET node_selector = jsonb_build_object('group_ids', jsonb_build_array($1::text)) WHERE name = 'Cloud endpoints'`, lab.ID)
	if res := e.do("DELETE", "/node-groups/"+lab.ID, auth.RoleOperator, nil); res.status != 409 || !strings.Contains(string(res.raw), "Cloud endpoints") {
		t.Errorf("delete a group a plan uses: %d %s", res.status, res.raw)
	}
	before = e.plans()
	members := memberNames(fr.ID, "limit=50")
	if res := e.do("DELETE", "/node-groups/"+fr.ID, auth.RoleOperator, nil); res.status != 204 {
		t.Fatalf("delete: %d %s", res.status, res.raw)
	}
	if got := e.bumped(before); !sameNames(got, members) || len(members) != 5 {
		t.Errorf("nodes with a new plan after the delete: %v, want %v", got, members)
	}
	if res := e.do("GET", "/node-groups/"+fr.ID, auth.RoleAnalyst, nil); res.status != 404 {
		t.Errorf("deleted group: %d", res.status)
	}
	if res := e.do("GET", "/node-groups/"+fr.ID+"/members", auth.RoleAnalyst, nil); res.status != 404 {
		t.Errorf("members of a deleted group: %d", res.status)
	}
	for action, want := range map[string]int{"node_group.create": 2, "node_group.update": 3, "node_group.delete": 1} {
		if got := e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = $1 AND actor_id = $2`, action, e.users[auth.RoleOperator]); got != want {
			t.Errorf("%d audit rows for %s, want %d", got, action, want)
		}
	}
}

func TestPolicies(t *testing.T) {
	e := newEnv(t, withWorld())
	ctx := context.Background()
	n := e.world.Nodes
	canary, plain := n[0], n[1]
	// trace returns "value from policy" per setting, as the node detail shows it.
	trace := func(node uuid.UUID) map[string]string {
		t.Helper()
		var d contract.AdminNodeDetail
		e.get("/nodes/"+node.String()).data(t, &d)
		direct, err := PolicyTrace(ctx, e.pool, node)
		if err != nil {
			t.Fatal(err)
		}
		if len(direct) != len(d.PolicyTrace) {
			t.Fatalf("the node detail shows %d trace items, PolicyTrace %d", len(d.PolicyTrace), len(direct))
		}
		out := map[string]string{}
		for _, item := range d.PolicyTrace {
			v, _ := json.Marshal(item.Value)
			out[item.Setting] = fmt.Sprintf("%s from %s (%d)", v, item.PolicyName, item.Priority)
			if item.PolicyID == nil {
				t.Errorf("trace item %s names no policy", item.Setting)
			}
		}
		return out
	}
	expect := func(what string, node uuid.UUID, want map[string]string) {
		t.Helper()
		got := trace(node)
		if len(got) != len(want) {
			t.Errorf("%s: trace %v, want %v", what, got, want)
			return
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %s, want %s", what, k, got[k], v)
			}
		}
	}

	// The fixture: defaults for all nodes at priority 10, the canary group at 50.
	expect("canary node", canary.ID, map[string]string{"update_channel": `"canary" from Canary channel (50)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	expect("plain node", plain.ID, map[string]string{"update_channel": `"stable" from Default limits (10)`,
		"max_requests_per_min": `60 from Default limits (10)`, "max_traffic_mb_day": `200 from Default limits (10)`})

	var list []NodePolicy
	e.get("/policies").data(t, &list)
	if len(list) != 2 || list[0].Name != "Canary channel" || list[0].Group == nil || list[0].Group.Name == "" || list[0].Nodes != 2 ||
		list[1].Name != "Default limits" || list[1].Group != nil || list[1].Nodes != 24 || !strings.Contains(string(list[1].Settings), "max_traffic_mb_day") {
		t.Fatalf("policy list: %+v", list)
	}

	body := map[string]any{"name": "Beta wave", "priority": 70, "settings": map[string]any{"update_channel": "beta"}}
	if res := e.do("POST", "/policies", auth.RoleOperator, body); res.status != 403 {
		t.Fatalf("operator creates a policy: %d", res.status)
	}
	before := e.plans()
	res := e.do("POST", "/policies", auth.RoleAdministrator, body)
	var beta NodePolicy
	res.data(t, &beta)
	if res.status != 201 || beta.Priority != 70 || !beta.Enabled || beta.Group != nil || beta.Nodes != 24 {
		t.Fatalf("create: %d %s", res.status, res.raw)
	}
	if got := e.bumped(before); len(got) != 24 {
		t.Errorf("a policy for all nodes gave %d nodes a new plan, want 24", len(got))
	}
	expect("canary node under the beta wave", canary.ID, map[string]string{"update_channel": `"beta" from Beta wave (70)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})

	patch := func(what string, fields map[string]any, wantBumped int) {
		t.Helper()
		before := e.plans()
		res := e.do("PATCH", "/policies/"+beta.ID, auth.RoleAdministrator, fields)
		if res.status != 200 {
			t.Fatalf("%s: %d %s", what, res.status, res.raw)
		}
		res.data(t, &beta)
		if got := e.bumped(before); len(got) != wantBumped {
			t.Errorf("%s: %d nodes got a new plan, want %d (%v)", what, len(got), wantBumped, got)
		}
	}
	// Below the canary policy, above the defaults.
	patch("lower priority", map[string]any{"priority": 20}, 24)
	expect("canary node, beta at 20", canary.ID, map[string]string{"update_channel": `"canary" from Canary channel (50)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	expect("plain node, beta at 20", plain.ID, map[string]string{"update_channel": `"beta" from Beta wave (20)`,
		"max_requests_per_min": `60 from Default limits (10)`, "max_traffic_mb_day": `200 from Default limits (10)`})

	patch("new name", map[string]any{"name": "Beta", "description": "Second wave"}, 0)
	if beta.Name != "Beta" || beta.Description != "Second wave" || beta.Priority != 20 {
		t.Errorf("after rename: %+v", beta)
	}
	// Bound to the canary group: every node had it, two keep it.
	patch("bind to a group", map[string]any{"group_id": e.world.GroupStatic.String(), "priority": 60}, 24)
	if beta.Group == nil || beta.Nodes != 2 {
		t.Errorf("after binding: %+v", beta)
	}
	expect("plain node, beta bound to canaries", plain.ID, map[string]string{"update_channel": `"stable" from Default limits (10)`,
		"max_requests_per_min": `60 from Default limits (10)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	expect("canary node, beta bound to canaries", canary.ID, map[string]string{"update_channel": `"beta" from Beta (60)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	patch("new settings", map[string]any{"settings": map[string]any{"update_channel": "beta", "max_traffic_mb_day": 50}}, 2)
	expect("canary node, new settings", canary.ID, map[string]string{"update_channel": `"beta" from Beta (60)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `50 from Beta (60)`})
	patch("disable", map[string]any{"enabled": false}, 2)
	expect("canary node, beta disabled", canary.ID, map[string]string{"update_channel": `"canary" from Canary channel (50)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	patch("a disabled policy changes nothing", map[string]any{"priority": 61}, 0)
	// At the same priority the policy of a group beats the one for all nodes.
	patch("enable at the priority of the defaults", map[string]any{"enabled": true, "priority": 10}, 2)
	expect("canary node, tie", canary.ID, map[string]string{"update_channel": `"canary" from Canary channel (50)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `50 from Beta (10)`})
	patch("back to all nodes", map[string]any{"group_id": nil}, 24)
	if beta.Group != nil || beta.Nodes != 24 {
		t.Errorf("after unbinding: %+v", beta)
	}

	e.get("/policies?enabled=true&q=bet").data(t, &list)
	if len(list) != 1 || list[0].ID != beta.ID {
		t.Errorf("filtered list: %+v", list)
	}
	e.get("/policies?group="+e.world.GroupStatic.String()).data(t, &list)
	if len(list) != 1 || list[0].Name != "Canary channel" {
		t.Errorf("policies of the group: %+v", list)
	}
	var walked []string
	for cursor := ""; ; {
		res := e.get("/policies?limit=1&cursor=" + cursor)
		res.data(t, &list)
		for _, p := range list {
			walked = append(walked, p.Name)
		}
		if cursor, _ = res.page(t); cursor == "" || len(walked) > 5 {
			break
		}
	}
	if len(walked) != 3 || walked[0] != "Canary channel" {
		t.Errorf("cursor walk: %v", walked)
	}

	for name, c := range map[string]struct {
		method, path string
		body         map[string]any
		status       int
	}{
		"settings that are a list":  {"POST", "/policies", map[string]any{"name": "x", "settings": []int{1}}, 400},
		"no settings":               {"POST", "/policies", map[string]any{"name": "x"}, 400},
		"negative limit":            {"POST", "/policies", map[string]any{"name": "x", "settings": map[string]any{"max_traffic_mb_day": -1}}, 400},
		"limit that is no number":   {"POST", "/policies", map[string]any{"name": "x", "settings": map[string]any{"max_traffic_mb_day": "much"}}, 400},
		"bad key":                   {"POST", "/policies", map[string]any{"name": "x", "settings": map[string]any{"Update Channel": "beta"}}, 400},
		"priority out of range":     {"POST", "/policies", map[string]any{"name": "x", "priority": 2000, "settings": map[string]any{}}, 400},
		"unknown group":             {"POST", "/policies", map[string]any{"name": "x", "group_id": uuid.NewString(), "settings": map[string]any{}}, 400},
		"no name":                   {"POST", "/policies", map[string]any{"settings": map[string]any{}}, 400},
		"patch to an unknown group": {"PATCH", "/policies/" + beta.ID, map[string]any{"group_id": uuid.NewString()}, 400},
		"patch with bad settings":   {"PATCH", "/policies/" + beta.ID, map[string]any{"settings": "none"}, 400},
		"patch of an unknown":       {"PATCH", "/policies/" + uuid.NewString(), map[string]any{"name": "x"}, 404},
		"delete of an unknown":      {"DELETE", "/policies/" + uuid.NewString(), nil, 404},
		"get of an unknown":         {"GET", "/policies/" + uuid.NewString(), nil, 404},
	} {
		if res := e.do(c.method, c.path, auth.RoleAdministrator, c.body); res.status != c.status {
			t.Errorf("%s: %d, want %d (%s)", name, res.status, c.status, res.raw)
		}
	}
	if res := e.do("POST", "/policies", auth.RoleAdministrator, map[string]any{"name": "x", "settings": map[string]any{"max_traffic_mb_day": -1}}); !strings.Contains(string(res.raw), `"field":"settings.max_traffic_mb_day"`) {
		t.Errorf("a negative limit does not name its key: %s", res.raw)
	}

	if res := e.do("DELETE", "/policies/"+beta.ID, auth.RoleOperator, nil); res.status != 403 {
		t.Errorf("operator deletes a policy: %d", res.status)
	}
	before = e.plans()
	if res := e.do("DELETE", "/policies/"+beta.ID, auth.RoleAdministrator, nil); res.status != 204 {
		t.Fatalf("delete: %d %s", res.status, res.raw)
	}
	if got := e.bumped(before); len(got) != 24 {
		t.Errorf("deleting a policy for all nodes gave %d nodes a new plan", len(got))
	}
	expect("canary node after the delete", canary.ID, map[string]string{"update_channel": `"canary" from Canary channel (50)`,
		"max_requests_per_min": `90 from Canary channel (50)`, "max_traffic_mb_day": `200 from Default limits (10)`})
	for action, want := range map[string]int{"node_policy.create": 1, "node_policy.update": 8, "node_policy.delete": 1} {
		if got := e.queryInt(`SELECT count(*) FROM audit_logs WHERE action = $1 AND entity_id = $2`, action, beta.ID); got != want {
			t.Errorf("%d audit rows for %s, want %d", got, action, want)
		}
	}
}
