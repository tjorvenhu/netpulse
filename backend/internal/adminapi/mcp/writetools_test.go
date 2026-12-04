package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/mcp"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

var writeToolNames = []string{"set_source_enabled", "sync_source", "review_targets", "approve_nodes", "set_setting"}

// writeTokenFor creates a token of scope write for the account.
func (e *env) writeTokenFor(user uuid.UUID) string {
	e.t.Helper()
	var created *auth.CreatedOperatorToken
	err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		var err error
		created, err = e.svc.CreateOperatorToken(context.Background(), tx, user,
			auth.OperatorTokenCreate{Name: "assistant", ExpiresInDays: 30, Scope: auth.OperatorTokenScopeWrite})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if created.Scope != auth.OperatorTokenScopeWrite {
		e.t.Fatalf("scope %q", created.Scope)
	}
	return created.Token
}

// giveMFA marks the account as having a second factor (only the token is
// used afterwards, not the session of the account).
func (e *env) giveMFA(user uuid.UUID) {
	e.exec(`UPDATE users SET totp_enabled_at = now() WHERE id = $1`, user)
}

// rpc sends one JSON-RPC request with a token and returns result and error.
func (e *env) rpc(token, method string, params any) (json.RawMessage, map[string]any) {
	e.t.Helper()
	p, _ := json.Marshal(params)
	res := e.post(token, `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+string(p)+`}`)
	if res.status != 200 {
		e.t.Fatalf("%s: %d %s", method, res.status, res.raw)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  map[string]any  `json:"error"`
	}
	if err := json.Unmarshal(res.raw, &resp); err != nil {
		e.t.Fatal(err)
	}
	return resp.Result, resp.Error
}

// callTok runs tools/call with a token and returns the tool result.
func (e *env) callTok(token, name string, args any) toolResult {
	e.t.Helper()
	raw, rpcErr := e.rpc(token, "tools/call", map[string]any{"name": name, "arguments": args})
	if rpcErr != nil {
		e.t.Fatalf("tools/call %s: JSON-RPC error %v", name, rpcErr)
	}
	var r toolResult
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Content) != 1 {
		e.t.Fatalf("tools/call %s: %s", name, raw)
	}
	return r
}

func (e *env) mustTok(token, name string, args any) map[string]any {
	e.t.Helper()
	r := e.callTok(token, name, args)
	if r.IsError {
		e.t.Fatalf("%s failed: %s", name, r.Content[0].Text)
	}
	return r.StructuredContent
}

func toolNames(t *testing.T, raw json.RawMessage) map[string]map[string]any {
	t.Helper()
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, tl := range list.Tools {
		out[tl.Name] = tl.Annotations
	}
	return out
}

// lastAudit returns label and the token prefix in the details of the newest
// audit row of an action.
func (e *env) lastAudit(action string) (label, prefix string) {
	e.t.Helper()
	var p *string
	err := e.pool.QueryRow(context.Background(), `SELECT actor_label, details->'`+auth.AuditDetailAccessToken+`'->>'prefix'
		FROM audit_logs WHERE action = $1 ORDER BY at DESC, id DESC LIMIT 1`, action).Scan(&label, &p)
	if err != nil {
		e.t.Fatalf("audit row of %s: %v", action, err)
	}
	if p != nil {
		prefix = *p
	}
	return label, prefix
}

func prefixOf(token string) string { return strings.Split(token, "_")[1] }

func TestWriteTokenCreation(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name   string
		role   auth.Role
		body   map[string]any
		status int
		field  string
		scope  string
	}{
		{"default is read", auth.RoleAnalyst, map[string]any{"name": "a"}, 201, "", "read"},
		{"read", auth.RoleAnalyst, map[string]any{"name": "a", "scope": "read"}, 201, "", "read"},
		{"unknown scope", auth.RoleAdministrator, map[string]any{"name": "a", "scope": "admin"}, 400, "scope", ""},
		{"analyst cannot change anything", auth.RoleAnalyst, map[string]any{"name": "a", "scope": "write"}, 403, "", ""},
		{"operator without a second factor", auth.RoleOperator, map[string]any{"name": "a", "scope": "write"}, 400, "scope", ""},
		{"administrator with a second factor", auth.RoleAdministrator, map[string]any{"name": "a", "scope": "write"}, 201, "", "write"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := e.admin("POST", "/operator-tokens", e.sessions[c.role], c.body)
			if r.status != c.status {
				t.Fatalf("%d %s, want %d", r.status, r.raw, c.status)
			}
			if c.field != "" && !strings.Contains(string(r.raw), `"field":"`+c.field+`"`) {
				t.Errorf("no error for %s in %s", c.field, r.raw)
			}
			if c.scope != "" && !strings.Contains(string(r.raw), `"scope":"`+c.scope+`"`) {
				t.Errorf("scope %s missing in %s", c.scope, r.raw)
			}
		})
	}
	list := e.admin("GET", "/operator-tokens", e.sessions[auth.RoleAdministrator], nil)
	if !strings.Contains(string(list.raw), `"scope":"write"`) || !strings.Contains(string(list.raw), `"scope":"read"`) {
		t.Errorf("list does not show the scopes: %s", list.raw)
	}
	var details string
	if err := e.pool.QueryRow(context.Background(), `SELECT details::text FROM audit_logs WHERE action = 'operator_token.create'
		AND actor_id = $1 ORDER BY at DESC, id DESC LIMIT 1`, e.users[auth.RoleAdministrator]).Scan(&details); err != nil || !strings.Contains(details, `"write"`) {
		t.Errorf("audit of the creation without the scope: %s %v", details, err)
	}
}

// TestReadTokenSeesNoWriteTools: a read token neither lists nor calls the
// tools that change something; for it they do not exist.
func TestReadTokenSeesNoWriteTools(t *testing.T) {
	e := newEnv(t)
	read := e.tokens[auth.RoleSuperAdmin]
	raw, _ := e.rpc(read, "tools/list", map[string]any{})
	tools := toolNames(t, raw)
	for _, name := range writeToolNames {
		if _, ok := tools[name]; ok {
			t.Errorf("a read token lists %s", name)
		}
		_, rpcErr := e.rpc(read, "tools/call", map[string]any{"name": name, "arguments": map[string]any{}})
		if rpcErr == nil || rpcErr["code"] != float64(-32602) || rpcErr["message"] != "Unknown tool: "+name {
			t.Errorf("%s with a read token: %v", name, rpcErr)
		}
	}
	for name, a := range tools {
		if a["readOnlyHint"] != true {
			t.Errorf("%s is not read-only", name)
		}
	}
	init, _ := e.rpc(read, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if !strings.Contains(string(init), "(read-only)") || !strings.Contains(string(init), "Nothing can be changed") {
		t.Errorf("initialize of a read token: %s", init)
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM system_settings WHERE key = 'scheduler.interval_sec'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a setting was written: %d %v", n, err)
	}
}

// TestWriteTokenIdentity: a write token holds the read permissions and the
// write permissions of its tools that the role holds, nothing else, and
// opens no route but the MCP endpoint.
func TestWriteTokenIdentity(t *testing.T) {
	e := newEnv(t)
	e.giveMFA(e.users[auth.RoleOperator])
	cases := []struct {
		role auth.Role
		can  []string
		not  []string
	}{
		{auth.RoleOperator, []string{auth.PermNodesRead, auth.PermNodesWrite, auth.PermTargetsReview, auth.PermDiscoverySync},
			[]string{auth.PermSettingsWrite, auth.PermBlocklistWrite, auth.PermSchedulerEmergencyStop, auth.PermViewsWrite, auth.PermTargetsWrite}},
		{auth.RoleSuperAdmin, []string{auth.PermSettingsWrite, auth.PermNodesWrite, auth.PermAuditRead},
			[]string{auth.PermUsersWrite, auth.PermRolesWrite, auth.PermKeysRotate, auth.PermSchedulerReset, auth.PermReleasesWrite,
				auth.PermEnrollmentWrite, auth.PermStorageWrite, auth.PermBlocklistWrite, auth.PermAPIKeysWrite}},
	}
	for _, c := range cases {
		tok := e.writeTokenFor(e.users[c.role])
		id, err := e.svc.AuthenticateOperatorToken(context.Background(), tok)
		if err != nil {
			t.Fatal(err)
		}
		if id.ReadOnly || !id.CanWriteThroughToken() {
			t.Fatalf("%s: read-only %v", c.role, id.ReadOnly)
		}
		for _, p := range c.can {
			if !id.Can(p) {
				t.Errorf("%s write token cannot %s", c.role, p)
			}
		}
		for _, p := range c.not {
			if id.Can(p) {
				t.Errorf("%s write token can %s", c.role, p)
			}
		}
		for _, p := range id.Info().Permissions {
			if !auth.IsReadPermission(p) && !auth.IsOperatorTokenWritePermission(p) {
				t.Errorf("%s write token lists %s", c.role, p)
			}
		}
		for _, rt := range []struct{ method, path string }{{"PATCH", "/settings"}, {"POST", "/nodes/bulk"}, {"GET", "/overview"}} {
			var body any
			if rt.method != "GET" {
				body = map[string]any{}
			}
			if r := e.admin(rt.method, rt.path, "", body, "Authorization", "Bearer "+tok); r.status != 401 {
				t.Errorf("%s %s with a write token: %d, want 401", rt.method, rt.path, r.status)
			}
		}
	}

	// A write token stops working when its account loses the second factor.
	tok := e.writeTokenFor(e.users[auth.RoleOperator])
	e.exec(`UPDATE users SET totp_enabled_at = NULL WHERE id = $1`, e.users[auth.RoleOperator])
	if r := e.post(tok, ping); r.status != 401 || r.problemCode() != "mfa_required" {
		t.Errorf("write token without a second factor: %d %s", r.status, r.raw)
	}
	// A read token of the same account goes on working.
	if r := e.post(e.tokens[auth.RoleOperator], ping); r.status != 200 {
		t.Errorf("read token: %d %s", r.status, r.raw)
	}
}

type syncStub struct{ runID uuid.UUID }

func (s syncStub) SyncSource(context.Context, string) (uuid.UUID, error) { return s.runID, nil }

func TestWriteTools(t *testing.T) {
	runID := uuid.Must(uuid.NewV7())
	e := newEnv(t, withWorld(), withDeps(func(d *adminapi.Deps) { d.Discovery = syncStub{runID: runID} }))
	tok := e.writeTokenFor(e.users[auth.RoleAdministrator])
	prefix := prefixOf(tok)

	raw, _ := e.rpc(tok, "tools/list", map[string]any{})
	tools := toolNames(t, raw)
	for _, name := range writeToolNames {
		a, ok := tools[name]
		if !ok {
			t.Fatalf("a write token does not list %s", name)
		}
		if a["readOnlyHint"] != false || a["destructiveHint"] == nil {
			t.Errorf("%s annotations %v", name, a)
		}
	}
	if tools["get_overview"]["readOnlyHint"] != true {
		t.Error("reading tools lost readOnlyHint")
	}
	init, _ := e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if !strings.Contains(string(init), "(read and change)") {
		t.Errorf("initialize of a write token: %s", init)
	}

	checkAudit := func(action string) {
		t.Helper()
		label, p := e.lastAudit(action)
		if p != prefix || !strings.Contains(label, "npo_"+prefix) || !strings.Contains(label, "assistant") {
			t.Errorf("audit of %s: label %q prefix %q, want the token %s", action, label, p, prefix)
		}
	}

	t.Run("set_source_enabled", func(t *testing.T) {
		out := e.mustTok(tok, "set_source_enabled", map[string]any{"source": "peeringdb", "enabled": false})
		src, _ := out["source"].(map[string]any)
		if out["changed"] != true || src["enabled"] != false || src["health"] != "disabled" {
			t.Fatalf("answer %v", out)
		}
		if _, ok := src["url"]; ok {
			t.Error("the answer carries the URL of the source")
		}
		var enabled bool
		if err := e.pool.QueryRow(context.Background(), `SELECT enabled FROM external_sources WHERE id = 'peeringdb'`).Scan(&enabled); err != nil || enabled {
			t.Fatalf("still enabled: %v", err)
		}
		checkAudit("discovery.source_update")
		again := e.mustTok(tok, "set_source_enabled", map[string]any{"source": "peeringdb", "enabled": false})
		if again["changed"] != false {
			t.Errorf("second call: %v", again)
		}
		e.mustTok(tok, "set_source_enabled", map[string]any{"source": "peeringdb", "enabled": true})
		for _, args := range []map[string]any{{"source": "nope", "enabled": true}, {"source": "../settings", "enabled": true}, {"source": "dbip"}} {
			if r := e.callTok(tok, "set_source_enabled", args); !r.IsError {
				t.Errorf("%v: %s", args, r.Content[0].Text)
			}
		}
	})

	t.Run("sync_source", func(t *testing.T) {
		e.exec(`INSERT INTO source_sync_runs (id, source_id, started_at, finished_at, status, items_seen, error)
			VALUES ($1, 'peeringdb', now(), now(), 'success', 7, $2)`, runID, "fetched from "+leakIPv4)
		out := e.mustTok(tok, "sync_source", map[string]any{"source": "peeringdb"})
		run, _ := out["run"].(map[string]any)
		if out["run_id"] != runID.String() || run["status"] != "success" || run["items_seen"] != float64(7) {
			t.Fatalf("answer %v", out)
		}
		if strings.Contains(run["error"].(string), leakIPv4) {
			t.Error("the run error leaks an address")
		}
		checkAudit("discovery.sync")
	})

	t.Run("review_targets", func(t *testing.T) {
		var pending, approved string
		for _, tg := range e.world.Targets {
			switch tg.Status {
			case "pending_review":
				pending = tg.ID.String()
			case "approved":
				approved = tg.ID.String()
			}
		}
		unknown := uuid.NewString()
		out := e.mustTok(tok, "review_targets", map[string]any{"ids": []string{pending, unknown, pending, approved},
			"action": "approve", "approval_basis": "public_service", "note": "checked"})
		if out["succeeded"] != float64(1) || out["failed"] != float64(2) {
			t.Fatalf("answer %v", out)
		}
		results, _ := out["results"].([]any)
		if len(results) != 3 {
			t.Fatalf("results %v (duplicates must be dropped)", results)
		}
		first, _ := results[0].(map[string]any)
		if first["ok"] != true || first["status"] != "approved" || first["approval_basis"] != "public_service" {
			t.Errorf("first %v", first)
		}
		for _, r := range results[1:] {
			if m, _ := r.(map[string]any); m["ok"] != false || m["error"] == "" {
				t.Errorf("failed result %v", m)
			}
		}
		var status string
		if err := e.pool.QueryRow(context.Background(), `SELECT status FROM targets WHERE id = $1`, pending).Scan(&status); err != nil || status != "approved" {
			t.Fatalf("status %s %v", status, err)
		}
		checkAudit("target.approve")
		for _, args := range []map[string]any{
			{"ids": []string{pending}, "action": "reject"},                                       // no note
			{"ids": []string{pending}, "action": "disable", "note": "abc"},                       // not offered
			{"ids": []string{}, "action": "approve"},                                             // no ids
			{"ids": []string{"x"}, "action": "approve"},                                          // not a UUID
			{"ids": []string{pending}, "action": "reject", "note": "abc", "approval_basis": "x"}, // basis with reject
		} {
			if r := e.callTok(tok, "review_targets", args); !r.IsError {
				t.Errorf("%v: %s", args, r.Content[0].Text)
			}
		}
	})

	t.Run("approve_nodes", func(t *testing.T) {
		var pending, online string
		var names []string
		for _, n := range e.world.Nodes {
			names = append(names, n.Name)
			switch n.Status {
			case "pending":
				pending = n.ID.String()
			case "online":
				online = n.ID.String()
			}
		}
		if pending == "" || online == "" {
			t.Fatal("the world has no pending or no online node")
		}
		unknown := uuid.NewString()
		out := e.mustTok(tok, "approve_nodes", map[string]any{"ids": []string{pending, online, unknown}, "reason": "known operator"})
		approved, _ := out["approved"].([]any)
		skipped, _ := out["not_pending"].([]any)
		if len(approved) != 1 || approved[0] != pending || len(skipped) != 2 {
			t.Fatalf("answer %v", out)
		}
		statuses := map[string]any{}
		for _, s := range skipped {
			m, _ := s.(map[string]any)
			statuses[m["id"].(string)] = m["status"]
		}
		if statuses[online] != "online" || statuses[unknown] != "unknown" {
			t.Errorf("not pending %v", statuses)
		}
		var status string
		if err := e.pool.QueryRow(context.Background(), `SELECT status FROM nodes WHERE id = $1`, pending).Scan(&status); err != nil || status == "pending" {
			t.Fatalf("status %s %v", status, err)
		}
		checkAudit("node.approve")
		// Nothing pending any more: nothing to do, no error.
		again := e.mustTok(tok, "approve_nodes", map[string]any{"ids": []string{pending}})
		if a, _ := again["approved"].([]any); len(a) != 0 {
			t.Errorf("second call %v", again)
		}
		b, _ := json.Marshal(out)
		for _, name := range names {
			if strings.Contains(string(b), name) {
				t.Errorf("the answer names node %s", name)
			}
		}
	})

	t.Run("set_setting", func(t *testing.T) {
		out := e.mustTok(tok, "set_setting", map[string]any{"key": "scheduler.interval_sec", "value": 120})
		s, _ := out["setting"].(map[string]any)
		if s["value"] != float64(120) || s["key"] != "scheduler.interval_sec" {
			t.Fatalf("answer %v", out)
		}
		if _, ok := s["updated_by"]; ok {
			t.Error("the answer names who changed it")
		}
		checkAudit("settings.update")
		for _, args := range []map[string]any{
			{"key": "scheduler.emergency_stop", "value": true},
			{"key": "retention.raw_days", "value": 3},
			{"key": "no.such.key", "value": 1},
			{"key": "scheduler.interval_sec", "value": 5},     // out of range: the route says no
			{"key": "scheduler.interval_sec", "value": "120"}, // wrong type
			{"key": "scheduler.interval_sec"},                 // no value
		} {
			r := e.callTok(tok, "set_setting", args)
			if !r.IsError {
				t.Errorf("%v: %s", args, r.Content[0].Text)
			}
		}
		var stop int
		if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM system_settings WHERE key IN ('scheduler.emergency_stop', 'retention.raw_days')
			AND updated_at > now() - interval '1 minute'`).Scan(&stop); err != nil || stop != 0 {
			t.Errorf("a protected setting was written: %d %v", stop, err)
		}
	})
}

// TestWriteToolPermission: a write token of an operator reaches the routes
// with the operator's permissions. What the role does not hold is refused
// by the route and reported as a tool error, and nothing changes.
func TestWriteToolPermission(t *testing.T) {
	e := newEnv(t, withWorld())
	e.giveMFA(e.users[auth.RoleOperator])
	tok := e.writeTokenFor(e.users[auth.RoleOperator])

	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"set_setting", map[string]any{"key": "scheduler.interval_sec", "value": 120}},
		{"set_source_enabled", map[string]any{"source": "peeringdb", "enabled": false}},
	} {
		r := e.callTok(tok, c.name, c.args)
		if !r.IsError || !strings.Contains(r.Content[0].Text, auth.PermSettingsWrite) || !strings.Contains(r.Content[0].Text, "403") {
			t.Errorf("%s by an operator: %v %s", c.name, r.IsError, r.Content[0].Text)
		}
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM system_settings WHERE key = 'scheduler.interval_sec'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the setting was written: %d %v", n, err)
	}
	var enabled bool
	if err := e.pool.QueryRow(context.Background(), `SELECT enabled FROM external_sources WHERE id = 'peeringdb'`).Scan(&enabled); err != nil || !enabled {
		t.Errorf("the source was switched off: %v", err)
	}
	// What the operator may do works.
	var pending string
	for _, tg := range e.world.Targets {
		if tg.Status == "pending_review" {
			pending = tg.ID.String()
		}
	}
	out := e.mustTok(tok, "review_targets", map[string]any{"ids": []string{pending}, "action": "reject", "note": "not a public resolver"})
	if out["succeeded"] != float64(1) {
		t.Errorf("reject by an operator: %v", out)
	}
	// A demoted account keeps its token, which then holds no write permission.
	e.exec(`UPDATE users SET role = 'analyst' WHERE id = $1`, e.users[auth.RoleOperator])
	r := e.callTok(tok, "approve_nodes", map[string]any{"ids": []string{e.world.Nodes[0].ID.String(), uuid.NewString()}})
	if r.IsError {
		// no pending node among them: nothing is sent, nothing to refuse
		t.Logf("approve_nodes after demotion: %s", r.Content[0].Text)
	}
	for _, n := range e.world.Nodes {
		if n.Status == "pending" {
			r := e.callTok(tok, "approve_nodes", map[string]any{"ids": []string{n.ID.String()}})
			if !r.IsError || !strings.Contains(r.Content[0].Text, auth.PermNodesWrite) {
				t.Errorf("approve by a demoted account: %s", r.Content[0].Text)
			}
		}
	}
}

func TestWriteRateLimit(t *testing.T) {
	e := newEnv(t)
	tok := e.writeTokenFor(e.users[auth.RoleAdministrator])
	// A refused argument still counts: the limit is on calls.
	args := map[string]any{"key": "retention.raw_days", "value": 3}
	for i := 0; i < mcp.RateWritesPerTokenPerMin; i++ {
		if r := e.callTok(tok, "set_setting", args); !r.IsError || strings.Contains(r.Content[0].Text, "Too many") {
			t.Fatalf("call %d: %s", i+1, r.Content[0].Text)
		}
	}
	r := e.callTok(tok, "set_setting", args)
	if !r.IsError || !strings.Contains(r.Content[0].Text, "Too many changes") {
		t.Fatalf("call over the limit: %s", r.Content[0].Text)
	}
	// Reading goes on.
	if r := e.callTok(tok, "get_settings", map[string]any{}); r.IsError {
		t.Errorf("reading after the write limit: %s", r.Content[0].Text)
	}
	// Another write token has its own budget.
	e.giveMFA(e.users[auth.RoleOperator])
	if r := e.callTok(e.writeTokenFor(e.users[auth.RoleSuperAdmin]), "set_setting", args); strings.Contains(r.Content[0].Text, "Too many") {
		t.Errorf("another token: %s", r.Content[0].Text)
	}
	e.advance(time.Minute)
	if r := e.callTok(tok, "set_setting", args); strings.Contains(r.Content[0].Text, "Too many") {
		t.Errorf("after the window: %s", r.Content[0].Text)
	}
}
