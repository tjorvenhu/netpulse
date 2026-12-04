package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/mcp"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

// TestEndpointHTTP covers what the endpoint answers before and around the
// JSON-RPC layer (which jsonrpc_test.go covers on its own).
func TestEndpointHTTP(t *testing.T) {
	e := newEnv(t)
	tok := e.tokens[auth.RoleAnalyst]

	init := e.post(tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if init.status != 200 || !strings.HasPrefix(init.header.Get("Content-Type"), "application/json") ||
		!strings.Contains(string(init.raw), `"protocolVersion":"2025-06-18"`) || !strings.Contains(string(init.raw), `"version":"1.2.3"`) {
		t.Fatalf("initialize: %d %s %s", init.status, init.header.Get("Content-Type"), init.raw)
	}
	if got := e.post(tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); got.status != 202 || len(got.raw) != 0 {
		t.Errorf("notification: %d %q", got.status, got.raw)
	}
	if got := e.post(tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); got.status != 200 || !strings.Contains(string(got.raw), `"get_overview"`) {
		t.Errorf("tools/list: %d %s", got.status, got.raw)
	}
	if got := e.post(tok, `{nope`); got.status != 400 || !strings.Contains(string(got.raw), `-32700`) {
		t.Errorf("bad JSON: %d %s", got.status, got.raw)
	}
	if got := e.post(tok, ping, "MCP-Protocol-Version", "2024-01-01"); got.status != 400 {
		t.Errorf("unsupported protocol version header: %d %s", got.status, got.raw)
	}
	if got := e.post(tok, ping, "MCP-Protocol-Version", "2025-06-18"); got.status != 200 {
		t.Errorf("supported protocol version header: %d %s", got.status, got.raw)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut} {
		r := e.admin(method, "/mcp", "", nil, "Authorization", "Bearer "+tok)
		if r.status != http.StatusMethodNotAllowed || r.header.Get("Allow") != "POST" {
			t.Errorf("%s /mcp: %d %s, want 405 with Allow: POST", method, r.status, r.raw)
		}
	}

	// DNS rebinding protection: an Origin must be the operations center.
	if got := e.post(tok, ping, "Origin", "https://evil.example"); got.status != 403 {
		t.Errorf("foreign origin: %d %s", got.status, got.raw)
	}
	if got := e.post(tok, ping, "Origin", testOrigin); got.status != 200 {
		t.Errorf("own origin: %d %s", got.status, got.raw)
	}
}

func TestAuthentication(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	expiring := e.token(auth.RoleAnalyst, 1)
	revoked := e.token(auth.RoleAnalyst, 30)
	if _, err := e.pool.Exec(ctx, `UPDATE operator_tokens SET revoked_at = now() WHERE prefix = $1`, strings.Split(revoked, "_")[1]); err != nil {
		t.Fatal(err)
	}
	disabledUser := e.createUser("disabled@example.org", auth.RoleOperator)
	disabled := e.tokenFor(disabledUser, 30)
	e.exec(`UPDATE users SET status = 'disabled' WHERE id = $1`, disabledUser)
	deletedUser := e.createUser("deleted@example.org", auth.RoleOperator)
	deleted := e.tokenFor(deletedUser, 30)
	e.exec(`UPDATE users SET deleted_at = now() WHERE id = $1`, deletedUser)
	leavingUser := e.createUser("leaving@example.org", auth.RoleOperator)
	leaving := e.tokenFor(leavingUser, 30)
	e.exec(`UPDATE users SET deletion_requested_at = now(), deletion_scheduled_at = now() + interval '30 days' WHERE id = $1`, leavingUser)
	// An administrator without a second factor: the role requires one.
	noMFAUser := e.createUser("nomfa-admin@example.org", auth.RoleAdministrator)
	noMFA := e.tokenFor(noMFAUser, 30)
	contributorUser := e.createUser("contributor@example.org", auth.RoleContributor)
	contributor := e.tokenFor(contributorUser, 30)
	passwordUser := e.createUser("password@example.org", auth.RoleAnalyst)
	password := e.tokenFor(passwordUser, 30)
	e.exec(`UPDATE users SET must_change_password = true WHERE id = $1`, passwordUser)
	good := e.tokens[auth.RoleAnalyst]
	forged := strings.Join(append(strings.Split(good, "_")[:2], "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), "_")

	e.advance(25 * time.Hour) // the one-day token has expired, the others not

	cases := []struct {
		name, header string
		status       int
		code         string
	}{
		{"no header", "", 401, "unauthenticated"},
		{"basic auth", "Basic dXNlcjpwYXNz", 401, "unauthenticated"},
		{"api key of the public API", "Bearer np_abcdefgh_secret", 401, "unauthenticated"},
		{"garbage", "Bearer npo_x", 401, "unauthenticated"},
		{"unknown prefix", "Bearer npo_zzzzzzzz_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 401, "unauthenticated"},
		{"wrong secret", "Bearer " + forged, 401, "unauthenticated"},
		{"expired", "Bearer " + expiring, 401, "unauthenticated"},
		{"revoked", "Bearer " + revoked, 401, "unauthenticated"},
		{"disabled account", "Bearer " + disabled, 401, "unauthenticated"},
		{"deleted account", "Bearer " + deleted, 401, "unauthenticated"},
		{"account scheduled for deletion", "Bearer " + leaving, 401, "unauthenticated"},
		{"contributor", "Bearer " + contributor, 401, "unauthenticated"},
		{"administrator without second factor", "Bearer " + noMFA, 401, "mfa_required"},
		{"password change pending", "Bearer " + password, 403, "password_change_required"},
		{"valid", "Bearer " + good, 200, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r response
			if c.header == "" {
				r = e.post("", ping)
			} else {
				r = e.post("", ping, "Authorization", c.header)
			}
			if r.status != c.status {
				t.Fatalf("%d %s, want %d", r.status, r.raw, c.status)
			}
			if c.code != "" && r.problemCode() != c.code {
				t.Errorf("code %q, want %q (%s)", r.problemCode(), c.code, r.raw)
			}
			if c.status == 401 && !strings.HasPrefix(r.header.Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("401 without WWW-Authenticate: Bearer")
			}
		})
	}

	var lastUsed *time.Time
	if err := e.pool.QueryRow(ctx, `SELECT last_used_at FROM operator_tokens WHERE prefix = $1`, strings.Split(good, "_")[1]).Scan(&lastUsed); err != nil || lastUsed == nil {
		t.Errorf("last_used_at not set after a request: %v %v", lastUsed, err)
	}
}

// TestTokenOnlyOnMCP proves that a token opens nothing but the MCP endpoint:
// the rest of the admin API, reading or writing, refuses it, and the
// identity it gives cannot pass a write permission even where it is placed
// in a request directly.
func TestTokenOnlyOnMCP(t *testing.T) {
	e := newEnv(t)
	tok := e.tokens[auth.RoleSuperAdmin]
	bearer := []string{"Authorization", "Bearer " + tok}
	routes := []struct{ method, path string }{
		{"GET", "/overview"},
		{"GET", "/session"},
		{"GET", "/operator-tokens"},
		{"POST", "/operator-tokens"},
		{"POST", "/scheduler/run"},
		{"POST", "/scheduler/emergency-stop"},
		{"PATCH", "/settings"},
		{"POST", "/nodes/" + uuid.NewString() + "/actions"},
		{"DELETE", "/operator-tokens/" + uuid.NewString()},
	}
	for _, rt := range routes {
		var body any
		if rt.method != "GET" {
			body = map[string]any{}
		}
		if r := e.admin(rt.method, rt.path, "", body, bearer...); r.status != 401 {
			t.Errorf("%s %s with an access token: %d %s, want 401", rt.method, rt.path, r.status, r.raw)
		}
	}

	// The identity of a token, placed in a request as if a middleware had
	// resolved it, holds only read permissions.
	id, err := e.svc.AuthenticateOperatorToken(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if !id.ReadOnly || !id.Can(auth.PermNodesRead) || id.Can(auth.PermNodesWrite) || id.Can(auth.PermViewsWrite) || id.Can(auth.PermKeysRotate) {
		t.Fatalf("token identity: read-only %v, can nodes.read %v nodes.write %v", id.ReadOnly, id.Can(auth.PermNodesRead), id.Can(auth.PermNodesWrite))
	}
	for _, p := range id.Info().Permissions {
		if !auth.IsReadPermission(p) {
			t.Errorf("the token identity lists %s", p)
		}
	}
	for _, rt := range []struct{ method, path string }{{"POST", "/scheduler/run"}, {"PATCH", "/settings"}, {"POST", "/scheduler/emergency-stop"}} {
		r := httpRequestWithIdentity(e, rt.method, rt.path, id)
		if r.status != 403 {
			t.Errorf("%s %s with the token identity: %d %s, want 403", rt.method, rt.path, r.status, r.raw)
		}
	}
	if r := httpRequestWithIdentity(e, "GET", "/settings", id); r.status != 200 {
		t.Errorf("GET /settings with the token identity: %d %s", r.status, r.raw)
	}
}

func httpRequestWithIdentity(e *env, method, path string, id *auth.Identity) response {
	e.t.Helper()
	var body any
	if method != "GET" {
		body = map[string]any{}
	}
	raw, _ := json.Marshal(body)
	r, err := http.NewRequestWithContext(auth.WithIdentity(context.Background(), id), method, mcpPath[:len(mcpPath)-len("/mcp")]+path, strings.NewReader(string(raw)))
	if err != nil {
		e.t.Fatal(err)
	}
	r.RemoteAddr = "198.51.100.77:4000"
	r.Header.Set("X-NP-CSRF", "1")
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	return e.serve(r)
}

func TestRateLimitPerToken(t *testing.T) {
	e := newEnv(t)
	tok := e.tokens[auth.RoleOperator]
	for i := 0; i < mcp.RatePerTokenPerMin; i++ {
		if r := e.post(tok, ping); r.status != 200 {
			t.Fatalf("request %d: %d %s", i+1, r.status, r.raw)
		}
	}
	r := e.post(tok, ping)
	if r.status != 429 || r.header.Get("Retry-After") == "" {
		t.Fatalf("request over the limit: %d %s", r.status, r.raw)
	}
	// Another token has its own budget.
	if r := e.post(e.tokens[auth.RoleAnalyst], ping); r.status != 200 {
		t.Errorf("another token: %d %s", r.status, r.raw)
	}
	e.advance(time.Minute)
	if r := e.post(tok, ping); r.status != 200 {
		t.Errorf("after the window: %d %s", r.status, r.raw)
	}
}
