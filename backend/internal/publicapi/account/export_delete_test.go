package account

import (
	"context"
	"crypto/rand"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

// node inserts a node with one identity and returns its ID.
func (e *env) node(owner *uuid.UUID, name, displayName, status, ipv4 string) uuid.UUID {
	e.t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO nodes (id, name, display_name, public_id, status, owner_user_id, tags, ipv4, paused_reason, plan_version)
		VALUES ($1, $2, $3, $4, $5, $6, '{garage,fiber}', $7::inet, 'on holiday', 'v0')`, id, name, displayName, "pub-"+name, status, owner, ipv4); err != nil {
		e.t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	if _, err := e.pool.Exec(ctx, `INSERT INTO node_identities (id, node_id, public_key, fingerprint) VALUES ($1, $2, $3, 'fp')`,
		uuid.Must(uuid.NewV7()), id, key); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// populate gives a user one of everything an account can own.
func (e *env) populate(c *client, userID uuid.UUID, who, nodeName, ipv4, hookHost string) (plainKey string, nodeID uuid.UUID) {
	e.t.Helper()
	key := data(c.must(201, "POST", "/me/api-keys", map[string]any{"name": who + " key"}))
	ch := data(c.must(201, "POST", "/me/notifications/channels", map[string]any{"name": who + " hook", "kind": "webhook",
		"config": map[string]any{"url": "https://" + hookHost + hookPath, "secret": hookSecret}}))
	c.must(201, "POST", "/me/notifications/rules", map[string]any{"name": who + " rule", "channel_id": ch["id"],
		"filter": map[string]any{"countries": []string{"DE"}}})
	nodeID = e.node(&userID, nodeName, who+" box", "online", ipv4)
	e.exec(`INSERT INTO saved_views (id, user_id, scope, name, query) VALUES ($1, $2, 'explore', $3, '{"metric":"latency"}')`,
		uuid.Must(uuid.NewV7()), userID, who+" view")
	return key["key"].(string), nodeID
}

func TestExport(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", "contributor")
	bobID := e.user("bob@example.org", "contributor")
	a, b := e.login("alice@example.org"), e.login("bob@example.org")
	alicePlain, aliceNode := e.populate(a, aliceID, "alice", "DE-FRA-RES-001", "192.0.2.10", "hooks.example.com")
	bobPlain, bobNode := e.populate(b, bobID, "bob", "US-NYC-DC-002", "198.51.100.99", "bob-hooks.example.net")

	rec, body := a.do("GET", "/me/export", nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	doc := data(body)
	first := func(key string) map[string]any {
		l, _ := doc[key].([]any)
		if len(l) != 1 {
			t.Fatalf("%s: %d entries, want 1: %v", key, len(l), doc[key])
		}
		return l[0].(map[string]any)
	}
	if p := doc["profile"].(map[string]any); p["email"] != "alice@example.org" || p["id"] != aliceID.String() || p["role"] != "contributor" || p["mfa_enabled"] != false {
		t.Fatalf("profile: %v", p)
	}
	if s := first("sessions"); s["current"] != true || s["scope"] != "web" || s["ip"] != "198.51.100.20" {
		t.Fatalf("session: %v", s)
	}
	if k := first("api_keys"); k["name"] != "alice key" || k["prefix"] != strings.Split(alicePlain, "_")[1] {
		t.Fatalf("api key: %v", k)
	}
	if n := first("nodes"); n["id"] != aliceNode.String() || n["name"] != "DE-FRA-RES-001" || n["display_name"] != "alice box" || n["ipv4"] != "192.0.2.10" || n["status"] != "online" {
		t.Fatalf("node: %v", n)
	}
	if c := first("notification_channels"); c["name"] != "alice hook" || c["config_summary"] != "hooks.example.com" {
		t.Fatalf("channel: %v", c)
	}
	if r := first("notification_rules"); r["name"] != "alice rule" {
		t.Fatalf("rule: %v", r)
	}
	if v := first("saved_views"); v["name"] != "alice view" || v["query"].(map[string]any)["metric"] != "latency" {
		t.Fatalf("saved view: %v", v)
	}
	log, _ := doc["audit_log"].([]any)
	actions := map[string]bool{}
	for _, entry := range log {
		actions[entry.(map[string]any)["action"].(string)] = true
	}
	if !actions["auth.login"] || !actions["api_key.create"] || !actions["notification_channel.create"] || doc["audit_log_truncated"] != false {
		t.Fatalf("audit log: %v", actions)
	}
	if len(doc["organizations"].([]any)) != 0 || len(doc["passkeys"].([]any)) != 0 {
		t.Fatalf("organizations and passkeys: %v %v", doc["organizations"], doc["passkeys"])
	}

	// Nothing of bob.
	for _, s := range []string{"bob@example.org", bobID.String(), "bob key", strings.Split(bobPlain, "_")[1], "US-NYC-DC-002", bobNode.String(),
		"bob box", "198.51.100.99", "bob hook", "bob rule", "bob view", "bob-hooks.example.net"} {
		if strings.Contains(raw, s) {
			t.Errorf("alice's export contains %q of bob", s)
		}
	}
	// No credential.
	for _, s := range []string{strings.Split(alicePlain, "_")[2], a.cookie.Value, "$argon2id", "password_hash", "key_hash", "token_hash",
		"config_enc", "totp", "recovery", hookPath, hookSecret} {
		if strings.Contains(raw, s) {
			t.Errorf("the export contains %q", s)
		}
	}

	// The audit log is capped at the newest 1000 entries.
	e.exec(`INSERT INTO audit_logs (id, at, actor_type, actor_id, action) SELECT gen_random_uuid(), now() - interval '1 day', 'user', $1, 'test.old'
		FROM generate_series(1, 1005)`, aliceID)
	doc = data(a.must(200, "GET", "/me/export", nil))
	log, _ = doc["audit_log"].([]any)
	if len(log) != exportMaxAuditRows || doc["audit_log_truncated"] != true || log[0].(map[string]any)["action"] == "test.old" {
		t.Fatalf("capped audit log: %d entries, truncated %v", len(log), doc["audit_log_truncated"])
	}

	// Six exports per hour and user.
	for i := 2; i < exportPerHour; i++ {
		a.must(200, "GET", "/me/export", nil)
	}
	rec, body = a.do("GET", "/me/export", nil)
	if rec.Code != 429 || problemCode(body) != "rate_limited" || rec.Header().Get("Retry-After") == "" || rec.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("seventh export: %d %v %v", rec.Code, body, rec.Header())
	}
	b.must(200, "GET", "/me/export", nil)
	e.clock.Add(61 * time.Minute)
	a.must(200, "GET", "/me/export", nil)
}

func TestDeleteAccountRefusals(t *testing.T) {
	e := newEnv(t, nil)
	aliceID := e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	for name, body := range map[string]any{
		"wrong password": map[string]any{"password": "not the password"},
		"no password":    map[string]any{},
		"long password":  map[string]any{"password": strings.Repeat("x", 4*auth.MaxPasswordLen+1)},
	} {
		rec, out := a.do("DELETE", "/me", body)
		if rec.Code != 400 || problemCode(out) != "validation" || problemFields(out) != "password" {
			t.Errorf("%s: %d %v", name, rec.Code, out)
		}
	}
	if rec, _ := a.do("DELETE", "/me", nil); rec.Code != 400 {
		t.Errorf("no body: %d", rec.Code)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, aliceID); n != 1 {
		t.Fatal("a refused deletion removed the account")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.delete_failed' AND actor_id = $1`, aliceID); n != 3 {
		t.Fatalf("audit rows of the failed attempts: %d", n)
	}
	// Guessing is throttled: after five attempts even the right password waits.
	a.must(400, "DELETE", "/me", map[string]any{"password": "guess four"})
	a.must(400, "DELETE", "/me", map[string]any{"password": "guess five"})
	if rec, out := a.do("DELETE", "/me", map[string]any{"password": testPassword}); rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("sixth attempt: %d %v", rec.Code, out)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, aliceID); n != 1 {
		t.Fatal("the throttled deletion removed the account")
	}

	// Staff accounts are removed by an administrator.
	for _, role := range []auth.Role{auth.RoleAnalyst, auth.RoleOperator, auth.RoleAdministrator, auth.RoleSuperAdmin} {
		email := string(role) + "@example.org"
		id := e.user(email, role)
		c := e.login(email)
		if rec, out := c.do("DELETE", "/me", map[string]any{"password": testPassword}); rec.Code != 403 || problemCode(out) != "forbidden" {
			t.Errorf("%s deleting itself: %d %v", role, rec.Code, out)
		}
		if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, id); n != 1 {
			t.Errorf("the %s account is gone", role)
		}
		c.must(200, "GET", "/me/api-keys", nil)
	}
}

// TestDeleteAccount deletes at once (immediately: true). The scheduled
// deletion is in deletion_test.go.
func TestDeleteAccount(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	aliceID := e.user("alice@example.org", "contributor")
	bobID := e.user("bob@example.org", "contributor")
	a, b := e.login("alice@example.org"), e.login("bob@example.org")
	a2 := e.login("alice@example.org")
	alicePlain, n1 := e.populate(a, aliceID, "alice", "DE-FRA-RES-001", "192.0.2.10", "hooks.example.com")
	bobPlain, bobNode := e.populate(b, bobID, "bob", "US-NYC-DC-002", "198.51.100.99", "bob-hooks.example.net")
	n2 := e.node(&aliceID, "DE-FRA-RES-002", "alice attic", "offline", "192.0.2.11")
	n3 := e.node(&aliceID, "DE-FRA-RES-003", "alice old", "revoked", "192.0.2.12")
	e.exec(`UPDATE nodes SET status_reason = 'key leaked', trust_level = 'revoked' WHERE id = $1`, n3)
	aliceToken, bobToken := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO enrollment_tokens (id, token_hash, owner_user_id, ownership) VALUES ($1, 'a', $2, 'community'), ($3, 'b', $4, 'community')`,
		aliceToken, aliceID, bobToken, bobID)
	// A row another actor wrote about alice, with her address in the details.
	e.exec(`INSERT INTO audit_logs (id, actor_type, actor_id, actor_label, action, entity_type, entity_id, details)
		VALUES (gen_random_uuid(), 'user', $1, 'bob@example.org', 'user.update', 'user', $2, '{"email": {"from": "Alice@Example.org", "to": "alice@example.org"}, "note": "x"}')`,
		bobID, aliceID.String())

	const mentionsAlice = `SELECT count(*) FROM audit_logs t WHERE lower(t::text) LIKE '%alice@example.org%'`
	if n := e.count(mentionsAlice); n < 5 {
		t.Fatalf("audit rows with alice's address before the deletion: %d", n)
	}
	bobAudit := e.count(`SELECT count(*) FROM audit_logs WHERE actor_label = 'bob@example.org'`)
	bobChannels, bobRules := e.snapshot("notification_channels", bobID.String()), e.snapshot("notification_rules", bobID.String())
	var bobNodeBefore string
	if err := e.pool.QueryRow(ctx, `SELECT n::text FROM nodes n WHERE id = $1`, bobNode).Scan(&bobNodeBefore); err != nil {
		t.Fatal(err)
	}

	rec, out := a.do("DELETE", "/me", map[string]any{"password": testPassword, "immediately": true})
	if rec.Code != 200 || data(out)["status"] != "deleted" || data(out)["scheduled_at"] != nil {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}

	// The account and everything that hangs on it is gone.
	for table, col := range map[string]string{"users": "id", "sessions": "user_id", "api_keys": "user_id", "notification_channels": "owner_user_id",
		"notification_rules": "owner_user_id", "saved_views": "user_id", "nodes": "owner_user_id", "enrollment_tokens": "owner_user_id"} {
		if n := e.count(`SELECT count(*) FROM `+table+` WHERE `+col+` = $1`, aliceID); n != 0 {
			t.Errorf("%s rows of the deleted account: %d", table, n)
		}
	}
	for _, c := range []*client{a, a2} {
		if rec, _ := c.do("GET", "/me/api-keys", nil); rec.Code != 401 {
			t.Errorf("a session of the deleted account still works: %d", rec.Code)
		}
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, alicePlain); err == nil {
		t.Error("an API key of the deleted account still authenticates")
	}
	if _, err := e.svc.Login(ctx, auth.LoginInput{Email: "alice@example.org", Password: testPassword, Scope: auth.ScopeWeb,
		IP: netip.MustParseAddr("198.51.100.20"), RateKey: "x"}); err == nil {
		t.Error("the deleted account can sign in")
	}

	// Nodes in service: detached, anonymized, retired, identity revoked,
	// revoked command queued, new plan version, one event.
	for _, id := range []uuid.UUID{n1, n2} {
		if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND owner_user_id IS NULL AND display_name = '' AND tags = '{}' AND paused_reason = ''
			AND status = 'retired' AND status_reason = 'owner account deleted' AND retired_at IS NOT NULL AND plan_version NOT IN ('', 'v0')
			AND pending_commands @> '[{"type": "revoked"}]' AND jsonb_array_length(pending_commands) = 1`, id); n != 1 {
			var row string
			_ = e.pool.QueryRow(ctx, `SELECT row_to_json(n)::text FROM (SELECT owner_user_id, display_name, tags, status, status_reason, retired_at, plan_version, pending_commands FROM nodes WHERE id = $1) n`, id).Scan(&row)
			t.Errorf("node %s after the deletion: %s", id, row)
		}
		if n := e.count(`SELECT count(*) FROM node_identities WHERE node_id = $1 AND revoked_at IS NULL`, id); n != 0 {
			t.Errorf("node %s still has a valid identity", id)
		}
		if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND kind = 'status_change' AND actor_user_id IS NULL
			AND details->>'to' = 'retired'`, id); n != 1 {
			t.Errorf("node %s: %d status events", id, n)
		}
	}
	// A node that was revoked before stays revoked, but loses its owner too.
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND owner_user_id IS NULL AND display_name = '' AND status = 'revoked'
		AND status_reason = 'key leaked' AND plan_version = 'v0' AND pending_commands = '[]'`, n3); n != 1 {
		t.Error("the revoked node was not left as it was")
	}
	if n := e.count(`SELECT count(*) FROM enrollment_tokens WHERE id = $1 AND revoked_at IS NOT NULL AND owner_user_id IS NULL`, aliceToken); n != 1 {
		t.Error("alice's enrollment token is still valid")
	}

	// The address is in no audit row. The rows themselves are still there.
	if n := e.count(mentionsAlice); n != 0 {
		var row string
		_ = e.pool.QueryRow(ctx, `SELECT t::text FROM audit_logs t WHERE lower(t::text) LIKE '%alice@example.org%' LIMIT 1`).Scan(&row)
		t.Errorf("%d audit rows still carry the address, e.g. %s", n, row)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE actor_id = $1 AND actor_label = 'deleted user' AND action = 'auth.login'`, aliceID); n != 2 {
		t.Errorf("alice's relabeled login rows: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'user.update' AND entity_id = $1 AND actor_label = 'bob@example.org'
		AND details->'email'->>'from' = 'deleted user' AND details->'email'->>'to' = 'deleted user' AND details->>'note' = 'x'`, aliceID.String()); n != 1 {
		t.Error("the row about alice was not scrubbed in place")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.delete' AND actor_id = $1 AND actor_label = 'deleted user' AND entity_type = 'user'
		AND entity_id = $2 AND details->>'nodes_detached' = '3' AND details->>'nodes_retired' = '2' AND details->>'enrollments_revoked' = '1'`,
		aliceID, aliceID.String()); n != 1 {
		t.Error("no audit row for the deletion")
	}

	// Bob is untouched.
	b.must(200, "GET", "/me/api-keys", nil)
	if _, err := e.svc.AuthenticateAPIKey(ctx, bobPlain); err != nil {
		t.Errorf("bob's key: %v", err)
	}
	var bobNodeAfter string
	if err := e.pool.QueryRow(ctx, `SELECT n::text FROM nodes n WHERE id = $1`, bobNode).Scan(&bobNodeAfter); err != nil || bobNodeAfter != bobNodeBefore {
		t.Errorf("bob's node changed (%v):\n%s\n%s", err, bobNodeBefore, bobNodeAfter)
	}
	if e.snapshot("notification_channels", bobID.String()) != bobChannels || e.snapshot("notification_rules", bobID.String()) != bobRules {
		t.Error("bob's channels or rules changed")
	}
	if n := e.count(`SELECT count(*) FROM node_identities WHERE node_id = $1 AND revoked_at IS NULL`, bobNode); n != 1 {
		t.Error("bob's node identity was revoked")
	}
	if n := e.count(`SELECT count(*) FROM enrollment_tokens WHERE id = $1 AND revoked_at IS NULL AND owner_user_id = $2`, bobToken, bobID); n != 1 {
		t.Error("bob's enrollment token was revoked")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE actor_label = 'bob@example.org'`); n != bobAudit {
		t.Errorf("bob's audit rows: %d, before %d", n, bobAudit)
	}
	if n := e.count(`SELECT count(*) FROM users`); n != 1 {
		t.Errorf("users left: %d", n)
	}
}
