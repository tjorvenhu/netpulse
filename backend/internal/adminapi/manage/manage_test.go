package manage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/backend/internal/trust"
)

const (
	adminOrigin = "https://admin.netpulse.example"
	password    = "a good password"
)

type captureMailer struct {
	mu   sync.Mutex
	sent []auth.Message
}

func (m *captureMailer) Send(_ context.Context, msg auth.Message) error {
	m.mu.Lock()
	m.sent = append(m.sent, msg)
	m.mu.Unlock()
	return nil
}

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	svc    *auth.Service
	mail   *captureMailer
	mux    *http.ServeMux
	routes []httpx.Route
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := testdb.Postgres(t)
	e := &env{t: t, pool: pool, mail: &captureMailer{}, mux: http.NewServeMux()}
	key := bytes.Repeat([]byte{9}, 32)
	svc, err := auth.New(auth.Deps{Pool: pool, Mailer: e.mail, Options: auth.Options{
		PublicURL: "https://netpulse.example", AdminURL: adminOrigin, SecretKey: key,
		Argon2: auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	rt := svc.Router(e.mux, core.Prefix, auth.ScopeAdmin, auth.RouterOptions{Logger: quiet})
	svc.Handlers(auth.ScopeAdmin).Mount(rt)
	New(core.Deps{Pool: pool, Auth: svc, Options: core.Options{SecretKey: key}}).Mount(rt)
	rt.Fallback()
	e.routes = rt.Routes()
	return e
}

type client struct {
	e     *env
	id    uuid.UUID
	email string
	token string
}

// signIn creates an account and returns a client with an admin session that
// has presented its second factor where the role needs one.
func (e *env) signIn(email string, role auth.Role) *client {
	e.t.Helper()
	ctx := context.Background()
	id, err := e.svc.CreateUser(ctx, e.pool, auth.CreateUserInput{Email: email, Password: password, Role: role, EmailVerified: true})
	if err != nil {
		e.t.Fatal(err)
	}
	c := &client{e: e, id: id, email: email}
	// A contributor has no access to the operations center: no session.
	if role != auth.RoleContributor {
		c.login()
	}
	return c
}

func (c *client) login() {
	c.e.t.Helper()
	ctx := context.Background()
	res, err := c.e.svc.Login(ctx, auth.LoginInput{Email: c.email, Password: password, Scope: auth.ScopeAdmin,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
	if err != nil {
		c.e.t.Fatal(err)
	}
	c.token = res.Token
	if res.Identity.Role.RequiresMFA() {
		setup, err := c.e.svc.SetupTOTP(ctx, res.Identity, netip.Addr{})
		if err != nil {
			c.e.t.Fatal(err)
		}
		code, err := totp.GenerateCode(setup.Secret, time.Now())
		if err != nil {
			c.e.t.Fatal(err)
		}
		if _, c.token, err = c.e.svc.EnableTOTP(ctx, res.Identity, code, netip.Addr{}); err != nil {
			c.e.t.Fatal(err)
		}
	}
}

// do sends a request and returns status, the decoded body and the raw body.
func (c *client) do(method, path string, body any) (int, map[string]any, string) {
	c.e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, core.Prefix+path, rd)
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: c.token})
	}
	if method != http.MethodGet {
		req.Header.Set(httpx.HeaderCSRF, "1")
		req.Header.Set("Origin", adminOrigin)
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c.e.mux.ServeHTTP(rec, req)
	raw := rec.Body.String()
	var out map[string]any
	if raw != "" {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec.Code, out, raw
}

// must is do with an expected status.
func (c *client) must(want int, method, path string, body any) map[string]any {
	c.e.t.Helper()
	status, out, raw := c.do(method, path, body)
	if status != want {
		c.e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, raw)
	}
	return out
}

func data(m map[string]any) map[string]any {
	d, _ := m["data"].(map[string]any)
	return d
}

func list(m map[string]any) []any {
	l, _ := m["data"].([]any)
	return l
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) audits(action, entityID string) int {
	return e.count(`SELECT count(*) FROM audit_logs WHERE action = $1 AND ($2 = '' OR entity_id = $2)`, action, entityID)
}

func (e *env) node(name string, cols map[string]any) uuid.UUID {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	names, marks, args := "id, name, public_id, plan_version", "$1, $2, $3, 'v0'", []any{id, name, "np-" + id.String()[24:]}
	for k, v := range cols {
		args = append(args, v)
		names += ", " + k
		marks += fmt.Sprintf(", $%d", len(args))
	}
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO nodes (`+names+`) VALUES (`+marks+`)`, args...); err != nil {
		e.t.Fatal(err)
	}
	return id
}

var pathParam = regexp.MustCompile(`\{[a-z_]+\}`)

func TestMountWithoutDependencies(t *testing.T) {
	mux := http.NewServeMux()
	rt := httpx.NewRouter(mux, core.Prefix)
	New(core.Deps{}).Mount(rt)
	if len(rt.Routes()) < 30 {
		t.Fatalf("only %d routes", len(rt.Routes()))
	}
	for _, r := range rt.Routes() {
		if r.Summary == "" || r.Tag == "" || r.Auth != httpx.AuthPermission || r.Permission == "" {
			t.Errorf("%s %s: incomplete documentation %+v", r.Method, r.Path, r.Doc)
		}
		if _, ok := auth.MinRole(r.Permission); !ok {
			t.Errorf("%s %s: unknown permission %q", r.Method, r.Path, r.Permission)
		}
	}
}

// Without a database a handler answers 503, it does not panic.
func TestHandlersWithoutDatabase(t *testing.T) {
	a := New(core.Deps{})
	for name, h := range map[string]httpx.HandlerFunc{"users": a.listUsers, "settings": a.getSettings, "logs": a.logs, "trust": a.trust,
		"channels": a.listChannels, "audit": a.listAudit} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != 503 {
			t.Errorf("%s: status %d", name, rec.Code)
		}
	}
}

func TestAccessByRole(t *testing.T) {
	e := newEnv(t)
	anon := &client{e: e}
	analyst := e.signIn("analyst@example.org", auth.RoleAnalyst)
	operator := e.signIn("operator@example.org", auth.RoleOperator)
	contributor := e.signIn("contributor@example.org", auth.RoleContributor)
	own := 0
	for _, r := range e.routes {
		if r.Auth != httpx.AuthPermission {
			continue // session endpoints of auth
		}
		own++
		path := pathParam.ReplaceAllString(strings.TrimPrefix(r.Path, core.Prefix), uuid.NewString())
		name := r.Method + " " + r.Path
		if status, _, _ := anon.do(r.Method, path, map[string]any{}); status != 401 {
			t.Errorf("%s without session: %d, want 401", name, status)
		}
		// A contributor cannot sign in to the admin scope at all (tested in
		// auth), so its requests are anonymous here.
		if status, _, _ := contributor.do(r.Method, path, map[string]any{}); status != 401 {
			t.Errorf("%s as contributor: %d, want 401", name, status)
		}
		for _, c := range []struct {
			who  *client
			role auth.Role
		}{{analyst, auth.RoleAnalyst}, {operator, auth.RoleOperator}} {
			status, _, raw := c.who.do(r.Method, path, map[string]any{})
			allowed := c.role.Can(r.Permission)
			if allowed && (status == 401 || status == 403) {
				t.Errorf("%s as %s: %d, the role holds %s: %s", name, c.role, status, r.Permission, raw)
			}
			if !allowed && status != 403 {
				t.Errorf("%s as %s: %d, want 403", name, c.role, status)
			}
			if allowed && r.Method == http.MethodGet && !strings.Contains(r.Path, "{") && status != 200 {
				t.Errorf("%s as %s: %d, want 200: %s", name, c.role, status, raw)
			}
		}
		// An analyst changes nothing but its own saved views.
		if r.Method != http.MethodGet && r.Permission != auth.PermViewsWrite && auth.RoleAnalyst.Can(r.Permission) {
			t.Errorf("%s: a mutating route must not be open to analysts (%s)", name, r.Permission)
		}
		// Users, settings, API keys and notifications are changed by administrators.
		if r.Method != http.MethodGet && auth.RoleOperator.Can(r.Permission) {
			for _, area := range []string{"/users", "/settings", "/api-keys", "/notifications"} {
				if strings.HasPrefix(path, area) {
					t.Errorf("%s: must not be open to operators (%s)", name, r.Permission)
				}
			}
		}
	}
	if own < 30 {
		t.Fatalf("walked only %d routes", own)
	}
	// A mutating request without the CSRF header is refused before the handler.
	req := httptest.NewRequest("POST", core.Prefix+"/saved-views", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: analyst.token})
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("POST without CSRF header: %d", rec.Code)
	}
}

func TestUsers(t *testing.T) {
	e := newEnv(t)
	root := e.signIn("root@example.org", auth.RoleSuperAdmin)
	admin := e.signIn("admin@example.org", auth.RoleAdministrator)

	// Invitation: account without password, mail with a link.
	out := admin.must(201, "POST", "/users", map[string]any{"email": "New.Operator@Example.org", "display_name": "New Operator", "role": "operator"})
	u := data(out)
	if u["email"] != "new.operator@example.org" || u["has_password"] != false || u["role"] != "operator" {
		t.Fatalf("invited user: %v", u)
	}
	opID := u["id"].(string)
	e.svc.Flush()
	if len(e.mail.sent) != 1 || e.mail.sent[0].To != "new.operator@example.org" || !strings.Contains(e.mail.sent[0].Text, adminOrigin) {
		t.Fatalf("invitation mail: %+v", e.mail.sent)
	}
	if e.audits("user.create", opID) != 1 {
		t.Fatal("no audit row for the invitation")
	}
	admin.must(409, "POST", "/users", map[string]any{"email": "new.operator@example.org", "role": "analyst"})
	admin.must(400, "POST", "/users", map[string]any{"email": "not an address", "role": "analyst"})
	admin.must(400, "POST", "/users", map[string]any{"email": "x@example.org", "role": "emperor"})

	// An administrator manages accounts below administrator only.
	admin.must(403, "POST", "/users", map[string]any{"email": "a2@example.org", "role": "administrator"})
	admin.must(403, "POST", "/users", map[string]any{"email": "s2@example.org", "role": "super_administrator"})
	admin.must(403, "PATCH", "/users/"+opID, map[string]any{"role": "administrator"})
	admin.must(403, "PATCH", "/users/"+root.id.String(), map[string]any{"display_name": "x"})
	admin.must(403, "PATCH", "/users/"+root.id.String(), map[string]any{"status": "disabled"})
	admin.must(403, "DELETE", "/users/"+root.id.String(), nil)
	admin.must(403, "POST", "/users/"+root.id.String()+"/reset-mfa", nil)
	other := e.signIn("admin2@example.org", auth.RoleAdministrator)
	admin.must(403, "DELETE", "/users/"+other.id.String(), nil)
	// Nobody changes the own role or status, or deletes the own account here.
	admin.must(403, "PATCH", "/users/"+admin.id.String(), map[string]any{"role": "operator"})
	admin.must(403, "PATCH", "/users/"+admin.id.String(), map[string]any{"status": "disabled"})
	admin.must(403, "DELETE", "/users/"+admin.id.String(), nil)
	admin.must(200, "PATCH", "/users/"+admin.id.String(), map[string]any{"display_name": "Ada Admin", "locale": "de"})
	admin.must(400, "PATCH", "/users/"+admin.id.String(), map[string]any{"locale": "german"})

	// The super administrator can do all of it.
	root.must(200, "PATCH", "/users/"+opID, map[string]any{"role": "administrator"})
	if e.audits("user.role_change", opID) != 1 {
		t.Fatal("no audit row for the role change")
	}
	// The last active super administrator stays.
	root.must(403, "PATCH", "/users/"+root.id.String(), map[string]any{"role": "administrator"})
	root2 := e.signIn("root2@example.org", auth.RoleSuperAdmin)
	root.must(200, "PATCH", "/users/"+root2.id.String(), map[string]any{"status": "disabled"})
	// root2 is disabled: its session is gone, and it does not count as active.
	if status, _, _ := root2.do("GET", "/users", nil); status != 401 {
		t.Fatalf("disabled account still has a session: %d", status)
	}
	// With root2 disabled, root is the last one. Over HTTP this state cannot
	// be reached by one request (the actor is itself an active super
	// administrator and cannot act on itself); the check guards against two
	// concurrent demotions, so it is exercised directly.
	lastOne := func() error {
		tx, err := e.pool.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background()) //nolint:errcheck
		return keepSuperAdmin(context.Background(), tx, target{id: root.id, role: auth.RoleSuperAdmin, status: "active"})
	}
	if err := lastOne(); httpx.AsError(err).Status != 409 {
		t.Fatalf("last super administrator: %v", err)
	}
	root.must(200, "PATCH", "/users/"+root2.id.String(), map[string]any{"status": "active"})
	if err := lastOne(); err != nil {
		t.Fatalf("with a second super administrator: %v", err)
	}

	// A role change ends the sessions of the account.
	analyst := e.signIn("analyst@example.org", auth.RoleAnalyst)
	analyst.must(200, "GET", "/users", nil)
	admin.must(200, "PATCH", "/users/"+analyst.id.String(), map[string]any{"role": "operator"})
	if status, _, _ := analyst.do("GET", "/users", nil); status != 401 {
		t.Fatalf("session survived a role change: %d", status)
	}
	// Reset MFA and revoke sessions.
	root.must(204, "POST", "/users/"+other.id.String()+"/reset-mfa", nil)
	if e.count(`SELECT count(*) FROM users WHERE id = $1 AND totp_enabled_at IS NULL AND totp_secret_enc IS NULL`, other.id) != 1 {
		t.Fatal("second factor not removed")
	}
	if status, _, _ := other.do("GET", "/users", nil); status != 401 {
		t.Fatalf("session survived an MFA reset: %d", status)
	}
	admin.must(204, "POST", "/users/"+analyst.id.String()+"/send-password-reset", nil)
	admin.must(204, "POST", "/users/"+analyst.id.String()+"/revoke-sessions", nil)

	// Detail, list, filters, pagination. No secret in any of them.
	detail := data(root.must(200, "GET", "/users/"+admin.id.String(), nil))
	if detail["mfa_enabled"] != true || detail["active_sessions"].(float64) < 1 {
		t.Fatalf("detail: %v", detail)
	}
	root.must(404, "GET", "/users/"+uuid.NewString(), nil)
	root.must(404, "GET", "/users/not-a-uuid", nil)
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		status, out, raw := root.do("GET", "/users?limit=2&cursor="+cursor, nil)
		if status != 200 {
			t.Fatalf("list: %d %s", status, raw)
		}
		for _, secret := range []string{"password_hash", "argon2", "totp_secret", "recovery", "token_hash"} {
			if strings.Contains(raw, secret) {
				t.Fatalf("user list leaks %q: %s", secret, raw)
			}
		}
		for _, v := range list(out) {
			id := v.(map[string]any)["id"].(string)
			if seen[id] {
				t.Fatalf("user %s returned twice", id)
			}
			seen[id] = true
		}
		next, _ := out["page"].(map[string]any)["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if want := e.count(`SELECT count(*) FROM users`); len(seen) != want {
		t.Fatalf("pagination returned %d of %d users", len(seen), want)
	}
	if got := list(root.must(200, "GET", "/users?role=super_administrator", nil)); len(got) != 2 {
		t.Fatalf("role filter: %d", len(got))
	}
	if got := list(root.must(200, "GET", "/users?q=new.op", nil)); len(got) != 1 {
		t.Fatalf("search: %d", len(got))
	}
	if got := list(root.must(200, "GET", "/users?q=%25", nil)); len(got) != 0 {
		t.Fatalf("a %% in the search term must be literal: %d", len(got))
	}
	root.must(400, "GET", "/users?role=emperor", nil)
	roles := list(root.must(200, "GET", "/roles", nil))
	if len(roles) != 5 || roles[4].(map[string]any)["requires_mfa"] != true {
		t.Fatalf("roles: %v", roles)
	}

	// Delete: refused while the account owns nodes in service.
	contributor := e.signIn("owner@example.org", auth.RoleContributor)
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO audit_logs (id, actor_type, actor_id, actor_label, action) VALUES ($1, 'user', $2, $3, 'test.action')`,
		uuid.Must(uuid.NewV7()), contributor.id, contributor.email); err != nil {
		t.Fatal(err)
	}
	nodeID := e.node("DE-FRA-RES-001", map[string]any{"owner_user_id": contributor.id, "status": "online"})
	admin.must(409, "DELETE", "/users/"+contributor.id.String(), nil)
	if _, err := e.pool.Exec(context.Background(), `UPDATE nodes SET status = 'retired' WHERE id = $1`, nodeID); err != nil {
		t.Fatal(err)
	}
	admin.must(204, "DELETE", "/users/"+contributor.id.String(), nil)
	if e.count(`SELECT count(*) FROM users WHERE id = $1`, contributor.id) != 0 || e.count(`SELECT count(*) FROM sessions WHERE user_id = $1`, contributor.id) != 0 {
		t.Fatal("account or sessions remain")
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE actor_label = $1`, contributor.email) != 0 {
		t.Fatal("the address of a deleted contributor remains in the audit log")
	}
	if e.audits("user.delete", contributor.id.String()) != 1 {
		t.Fatal("no audit row for the deletion")
	}
}

func TestAPIKeysAndAuditLog(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("admin@example.org", auth.RoleAdministrator)
	owner := e.signIn("owner@example.org", auth.RoleContributor)

	admin.must(400, "POST", "/api-keys", map[string]any{"user_id": "nope", "name": "x"})
	admin.must(400, "POST", "/api-keys", map[string]any{"user_id": uuid.NewString(), "name": "x"})
	admin.must(400, "POST", "/api-keys", map[string]any{"user_id": owner.id.String(), "name": "x", "scopes": []string{"admin"}})
	admin.must(400, "POST", "/api-keys", map[string]any{"user_id": owner.id.String(), "name": "x", "rate_limit_per_min": 1000000})
	out := admin.must(201, "POST", "/api-keys", map[string]any{"user_id": owner.id.String(), "name": "Dashboard", "scopes": []string{"read", "explore"}, "rate_limit_per_min": 600})
	created := data(out)
	plain, id := created["key"].(string), created["id"].(string)
	if !strings.HasPrefix(plain, "np_") || created["rate_limit_per_min"].(float64) != 600 {
		t.Fatalf("created key: %v", created)
	}
	if _, err := e.svc.AuthenticateAPIKey(context.Background(), plain); err != nil {
		t.Fatalf("the new key does not authenticate: %v", err)
	}
	_, listed, raw := admin.do("GET", "/api-keys?user="+owner.id.String(), nil)
	if len(list(listed)) != 1 || strings.Contains(raw, plain) || strings.Contains(raw, "key_hash") {
		t.Fatalf("key list: %s", raw)
	}
	if list(listed)[0].(map[string]any)["owner_email"] != "owner@example.org" {
		t.Fatalf("owner missing: %s", raw)
	}

	rotated := data(admin.must(201, "POST", "/api-keys/"+id+"/rotate", nil))
	if rotated["key"] == plain || rotated["name"] != "Dashboard" {
		t.Fatalf("rotated key: %v", rotated)
	}
	if _, err := e.svc.AuthenticateAPIKey(context.Background(), plain); err == nil {
		t.Fatal("the old key still authenticates after rotation")
	}
	admin.must(404, "POST", "/api-keys/"+id+"/rotate", nil)
	newID := rotated["id"].(string)
	admin.must(204, "DELETE", "/api-keys/"+newID, nil)
	admin.must(404, "DELETE", "/api-keys/"+newID, nil)
	if _, err := e.svc.AuthenticateAPIKey(context.Background(), rotated["key"].(string)); err == nil {
		t.Fatal("a revoked key still authenticates")
	}
	if got := list(admin.must(200, "GET", "/api-keys?revoked=false", nil)); len(got) != 0 {
		t.Fatalf("active keys: %d", len(got))
	}
	for action, entity := range map[string]string{"api_key.create": id, "api_key.rotate": newID, "api_key.revoke": newID} {
		if e.audits(action, entity) != 1 {
			t.Errorf("audit row %s missing", action)
		}
	}
	// No audit row carries a key.
	if e.count(`SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%' OR details::text LIKE '%' || $2 || '%'`,
		plain, rotated["key"]) != 0 {
		t.Fatal("an API key was written to the audit log")
	}

	// Audit log: filters and pagination.
	found := list(admin.must(200, "GET", "/audit-logs?action=api_key.&entity_type=api_key", nil))
	if len(found) != 3 {
		t.Fatalf("audit filter by action prefix: %d", len(found))
	}
	first := found[0].(map[string]any)
	if first["actor_label"] != "admin@example.org" || first["actor_type"] != "user" || first["ip"] == nil {
		t.Fatalf("audit row: %v", first)
	}
	if got := list(admin.must(200, "GET", "/audit-logs?entity_id="+id, nil)); len(got) != 1 {
		t.Fatalf("audit filter by entity: %d", len(got))
	}
	if got := list(admin.must(200, "GET", "/audit-logs?actor="+admin.id.String()+"&action=api_key.revoke", nil)); len(got) != 1 {
		t.Fatalf("audit filter by actor: %d", len(got))
	}
	if got := list(admin.must(200, "GET", "/audit-logs?action=api_key_", nil)); len(got) != 0 {
		t.Fatalf("an underscore in the action filter must be literal: %d", len(got))
	}
	if got := list(admin.must(200, "GET", "/audit-logs?to=2000-01-01T00:00:00Z", nil)); len(got) != 0 {
		t.Fatalf("time filter: %d", len(got))
	}
	admin.must(400, "GET", "/audit-logs?ip=not-an-ip", nil)
	admin.must(400, "GET", "/audit-logs?cursor=garbage", nil)
	total := e.count(`SELECT count(*) FROM audit_logs`)
	seen, cursor := map[string]bool{}, ""
	for {
		out := admin.must(200, "GET", "/audit-logs?limit=3&cursor="+cursor, nil)
		for _, v := range list(out) {
			seen[v.(map[string]any)["id"].(string)] = true
		}
		next, _ := out["page"].(map[string]any)["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != total {
		t.Fatalf("audit pagination returned %d of %d rows", len(seen), total)
	}
}

func TestNotifications(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("admin@example.org", auth.RoleAdministrator)
	const hook = "https://hooks.example.org/in/path-is-the-credential"

	admin.must(400, "POST", "/notifications/channels", map[string]any{"name": "Ops", "kind": "webhook", "config": map[string]any{"url": "http://insecure.example"}})
	admin.must(400, "POST", "/notifications/channels", map[string]any{"name": "Ops", "kind": "pager", "config": map[string]any{}})
	admin.must(400, "POST", "/notifications/channels", map[string]any{"name": "", "kind": "email", "config": map[string]any{"address": "ops@example.org"}})
	_, out, raw := admin.do("POST", "/notifications/channels", map[string]any{"name": "Ops webhook", "kind": "webhook",
		"config": map[string]any{"url": hook, "secret": "bearer-secret-value"}})
	ch := data(out)
	if ch["config_summary"] != "hooks.example.org" || ch["config_readable"] != true || ch["enabled"] != true {
		t.Fatalf("channel: %s", raw)
	}
	chID := ch["id"].(string)
	var enc []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT config_enc FROM notification_channels WHERE id = $1 AND owner_user_id IS NULL`, chID).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("hooks.example.org")) || bytes.Contains(enc, []byte("bearer-secret")) {
		t.Fatal("channel config is stored in clear")
	}

	// A user's own channel is not a platform channel.
	user := e.signIn("user@example.org", auth.RoleContributor)
	userCh := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc) VALUES ($1, $2, 'mine', 'email', '\x00')`,
		userCh, user.id); err != nil {
		t.Fatal(err)
	}
	admin.must(404, "PATCH", "/notifications/channels/"+userCh.String(), map[string]any{"name": "taken"})
	admin.must(404, "DELETE", "/notifications/channels/"+userCh.String(), nil)
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": userCh.String(), "name": "reach into a user channel"})

	// Rules.
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "r", "filter": map[string]any{"evnts": []string{"incident.created"}}})
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "r", "filter": map[string]any{"min_severity": "huge"}})
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "r", "filter": map[string]any{"categories": []string{"alien_invasion"}}})
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "r", "cooldown_sec": 5})
	admin.must(400, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "r", "digest": "weekly"})
	rule := data(admin.must(201, "POST", "/notifications/rules", map[string]any{"channel_id": chID, "name": "Major incidents",
		"filter": map[string]any{"events": []string{"incident.created", "incident.resolved"}, "min_severity": "major", "countries": []string{"de"}}}))
	filter := rule["filter"].(map[string]any)
	if rule["cooldown_sec"].(float64) != 900 || rule["digest"] != "immediate" || filter["countries"].([]any)[0] != "DE" || len(filter["asns"].([]any)) != 0 {
		t.Fatalf("rule: %v", rule)
	}
	ruleID := rule["id"].(string)
	patched := data(admin.must(200, "PATCH", "/notifications/rules/"+ruleID, map[string]any{"enabled": false, "cooldown_sec": 3600}))
	if patched["enabled"] != false || patched["cooldown_sec"].(float64) != 3600 || patched["filter"].(map[string]any)["min_severity"] != "major" {
		t.Fatalf("patched rule: %v", patched)
	}
	if got := list(admin.must(200, "GET", "/notifications/rules?channel="+chID, nil)); len(got) != 1 {
		t.Fatalf("rules: %d", len(got))
	}

	// Replacing the config clears the verification; the summary follows.
	if _, err := e.pool.Exec(context.Background(), `UPDATE notification_channels SET verified_at = now() WHERE id = $1`, chID); err != nil {
		t.Fatal(err)
	}
	upd := data(admin.must(200, "PATCH", "/notifications/channels/"+chID, map[string]any{"name": "Ops hook", "config": map[string]any{"url": "https://other.example.net/x/y"}}))
	if upd["config_summary"] != "other.example.net" || upd["verified_at"] != nil || upd["name"] != "Ops hook" {
		t.Fatalf("updated channel: %v", upd)
	}
	admin.must(400, "PATCH", "/notifications/channels/"+chID, map[string]any{"config": map[string]any{"url": "https://127.0.0.1/x"}})

	// Deliveries of platform channels only.
	for i, c := range []any{chID, userCh} {
		if _, err := e.pool.Exec(context.Background(), `INSERT INTO notification_deliveries (id, channel_id, event_type, dedup_key, subject, status)
			VALUES ($1, $2, 'incident.created', $3, 'Subject', 'sent')`, uuid.Must(uuid.NewV7()), c, fmt.Sprint("k", i)); err != nil {
			t.Fatal(err)
		}
	}
	if got := list(admin.must(200, "GET", "/notifications/deliveries", nil)); len(got) != 1 || got[0].(map[string]any)["channel_id"] != chID {
		t.Fatalf("deliveries: %v", got)
	}

	// No response and no audit row carries a secret of a config.
	for _, path := range []string{"/notifications/channels", "/notifications/rules", "/notifications/deliveries", "/audit-logs"} {
		_, _, raw := admin.do("GET", path, nil)
		for _, secret := range []string{"path-is-the-credential", "bearer-secret-value", "/x/y"} {
			if strings.Contains(raw, secret) {
				t.Fatalf("GET %s leaks %q", path, secret)
			}
		}
	}
	if e.audits("notification_channel.create", chID) != 1 || e.audits("notification_channel.update", chID) != 1 || e.audits("notification_rule.create", ruleID) != 1 {
		t.Fatal("audit rows missing")
	}

	admin.must(204, "DELETE", "/notifications/rules/"+ruleID, nil)
	admin.must(404, "DELETE", "/notifications/rules/"+ruleID, nil)
	admin.must(204, "DELETE", "/notifications/channels/"+chID, nil)
	if e.count(`SELECT count(*) FROM notification_channels WHERE owner_user_id IS NULL`) != 0 || e.count(`SELECT count(*) FROM notification_channels`) != 1 {
		t.Fatal("delete removed the wrong channels")
	}

	// Without a secret key the channel routes that store a config answer 503.
	if err := New(core.Deps{Pool: e.pool}).createChannel(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(`{}`))); httpx.AsError(err).Status != 503 {
		t.Fatalf("without secret key: %v", err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("admin@example.org", auth.RoleAdministrator)
	n1 := e.node("DE-FRA-DC-001", map[string]any{"status": "online"})
	n2 := e.node("DE-FRA-DC-002", map[string]any{"status": "revoked"})
	version := func(id uuid.UUID) string {
		var v string
		if err := e.pool.QueryRow(context.Background(), `SELECT plan_version FROM nodes WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	all := list(admin.must(200, "GET", "/settings", nil))
	if len(all) != len(settingDefs) {
		t.Fatalf("%d settings", len(all))
	}
	byKey := func(l []any, key string) map[string]any {
		for _, v := range l {
			if m := v.(map[string]any); m["key"] == key {
				return m
			}
		}
		t.Fatalf("setting %s missing", key)
		return nil
	}
	if s := byKey(all, "public.min_cell_nodes"); s["value"] != nil || s["default"].(float64) != 3 || s["editable"] != true {
		t.Fatalf("min_cell_nodes: %v", s)
	}
	if s := byKey(all, "scheduler.emergency_stop"); s["editable"] != false || !strings.Contains(s["read_only_reason"].(string), "/scheduler/emergency-stop") {
		t.Fatalf("emergency_stop: %v", s)
	}
	if s := byKey(all, "retention.raw_days"); s["editable"] != false || !strings.Contains(s["read_only_reason"].(string), "/storage/retention") {
		t.Fatalf("retention: %v", s)
	}

	shares := map[string]any{"regional": 0.5, "global_reference": 0.2, "supra_regional": 0.15, "diagnostic": 0.1, "node_to_node": 0.05}
	invalid := []map[string]any{
		{},
		{"no.such.key": true},
		{"scheduler.emergency_stop": true},
		{"retention.raw_days": 10},
		{"public.min_cell_nodes": 1}, // would publish single nodes
		{"public.min_cell_nodes": 51},
		{"public.min_cell_nodes": 3.5},
		{"public.min_cell_nodes": "3"},
		{"public.min_cell_nodes": nil},
		{"scheduler.enabled": "yes"},
		{"scheduler.enabled": nil},
		{"scheduler.enabled": 1},
		{"scheduler.interval_sec": 5},
		{"scheduler.interval_sec": 29}, // the scheduler would ignore it and plan every 300 s
		{"agent.heartbeat_interval_sec": 601},
		{"scheduler.bucket_shares": map[string]any{"regional": 1}},
		{"scheduler.bucket_shares": map[string]any{"regional": 0.6, "global_reference": 0.2, "supra_regional": 0.15, "diagnostic": 0.1, "node_to_node": 0.05}},
		{"scheduler.bucket_shares": map[string]any{"regional": 1.5, "global_reference": -0.5, "supra_regional": 0, "diagnostic": 0, "node_to_node": 0}},
		{"scheduler.bucket_shares": map[string]any{"regional": 0.5, "global_reference": 0.2, "supra_regional": 0.15, "diagnostic": 0.1, "other": 0.05}},
		// One valid and one invalid key: nothing is stored.
		{"public.min_cell_nodes": 4, "scheduler.interval_sec": 1},
	}
	for _, body := range invalid {
		if status, _, raw := admin.do("PATCH", "/settings", body); status != 400 {
			t.Errorf("PATCH %v: %d %s", body, status, raw)
		}
	}
	if e.count(`SELECT count(*) FROM system_settings`) != 0 || version(n1) != "v0" || e.audits("settings.update", "") != 0 {
		t.Fatal("a refused change left traces")
	}

	// A setting that does not concern plans leaves the plan versions alone.
	out := list(admin.must(200, "PATCH", "/settings", map[string]any{"public.min_cell_nodes": 5, "enrollment.public_enabled": false}))
	if s := byKey(out, "public.min_cell_nodes"); s["value"].(float64) != 5 || s["updated_by"] != admin.id.String() || s["updated_at"] == nil {
		t.Fatalf("after change: %v", s)
	}
	if version(n1) != "v0" {
		t.Fatal("plan version changed for a setting that does not affect plans")
	}
	// A scheduler setting reaches every node that still fetches a plan.
	admin.must(200, "PATCH", "/settings", map[string]any{"scheduler.interval_sec": 120, "scheduler.bucket_shares": shares, "scheduler.enabled": true})
	if v := version(n1); v == "v0" || uuid.Validate(v) != nil {
		t.Fatalf("plan version after a scheduler change: %q", v)
	}
	if version(n2) != "v0" {
		t.Fatal("a revoked node got a new plan version")
	}
	var details string
	if err := e.pool.QueryRow(context.Background(), `SELECT details::text FROM audit_logs WHERE action = 'settings.update' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "scheduler.interval_sec") || !strings.Contains(details, "120") {
		t.Fatalf("audit details: %s", details)
	}
	// Writing the same value again changes nothing for the nodes.
	before := version(n1)
	admin.must(200, "PATCH", "/settings", map[string]any{"scheduler.interval_sec": 120})
	if version(n1) != before {
		t.Fatal("an unchanged setting bumped the plan versions")
	}
	if e.audits("settings.update", "") != 3 {
		t.Fatalf("audit rows: %d", e.audits("settings.update", ""))
	}
}

func TestSavedViews(t *testing.T) {
	e := newEnv(t)
	a := e.signIn("analyst.a@example.org", auth.RoleAnalyst)
	b := e.signIn("analyst.b@example.org", auth.RoleAnalyst)

	a.must(400, "POST", "/saved-views", map[string]any{"scope": "admin.secrets", "name": "x"})
	a.must(400, "POST", "/saved-views", map[string]any{"scope": "admin.nodes", "name": ""})
	a.must(400, "POST", "/saved-views", map[string]any{"scope": "admin.nodes", "name": "x", "query": []int{1}})
	a.must(400, "POST", "/saved-views", map[string]any{"scope": "admin.nodes", "name": "x", "query": map[string]any{"big": strings.Repeat("x", 17000)}})
	private := data(a.must(201, "POST", "/saved-views", map[string]any{"scope": "admin.nodes", "name": "Offline in DE", "query": map[string]any{"status": "offline", "country": "DE"}}))
	shared := data(a.must(201, "POST", "/saved-views", map[string]any{"scope": "explore", "name": "DNS latency", "shared": true}))
	if private["own"] != true || private["query"].(map[string]any)["country"] != "DE" || shared["shared"] != true {
		t.Fatalf("views: %v %v", private, shared)
	}
	pid, sid := private["id"].(string), shared["id"].(string)

	// B sees the shared view, not the private one, and can change neither.
	got := list(b.must(200, "GET", "/saved-views", nil))
	if len(got) != 1 || got[0].(map[string]any)["id"] != sid || got[0].(map[string]any)["own"] != false {
		t.Fatalf("views of B: %v", got)
	}
	for _, id := range []string{pid, sid} {
		b.must(404, "PATCH", "/saved-views/"+id, map[string]any{"name": "taken"})
		b.must(404, "DELETE", "/saved-views/"+id, nil)
	}
	if e.count(`SELECT count(*) FROM saved_views WHERE name IN ('Offline in DE', 'DNS latency')`) != 2 {
		t.Fatal("a foreign view was changed")
	}
	if got := list(a.must(200, "GET", "/saved-views?scope=admin.nodes", nil)); len(got) != 1 {
		t.Fatalf("scope filter: %d", len(got))
	}
	upd := data(a.must(200, "PATCH", "/saved-views/"+pid, map[string]any{"name": "Offline", "shared": true}))
	if upd["name"] != "Offline" || upd["shared"] != true || upd["query"].(map[string]any)["status"] != "offline" {
		t.Fatalf("updated view: %v", upd)
	}
	a.must(204, "DELETE", "/saved-views/"+sid, nil)
	a.must(404, "DELETE", "/saved-views/"+sid, nil)
	if e.audits("saved_view.create", pid) != 1 || e.audits("saved_view.update", pid) != 1 || e.audits("saved_view.delete", sid) != 1 {
		t.Fatal("audit rows missing")
	}

	// Cap per user.
	for i := 0; i < maxViewsPerUser; i++ {
		if _, err := e.pool.Exec(context.Background(), `INSERT INTO saved_views (id, user_id, scope, name) VALUES ($1, $2, 'explore', $3)`,
			uuid.Must(uuid.NewV7()), b.id, fmt.Sprint("v", i)); err != nil {
			t.Fatal(err)
		}
	}
	b.must(409, "POST", "/saved-views", map[string]any{"scope": "explore", "name": "one too many"})
}

func TestCommunityAndLogs(t *testing.T) {
	e := newEnv(t)
	op := e.signIn("operator@example.org", auth.RoleOperator)
	analyst := e.signIn("analyst@example.org", auth.RoleAnalyst)
	owner := e.signIn("owner@example.org", auth.RoleContributor)
	ctx := context.Background()

	// Registration queue.
	token := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO enrollment_tokens (id, token_hash, label) VALUES ($1, '\x01', 'Community 2026')`, token); err != nil {
		t.Fatal(err)
	}
	pend := make([]uuid.UUID, 3)
	for i := range pend {
		pend[i] = e.node(fmt.Sprintf("FR-PAR-RES-%03d", i+1), map[string]any{"status": "pending", "ownership": "community", "country": "FR",
			"city": "Paris", "asn": 3215, "as_name": "Orange", "network_type": "RES", "agent_version": "1.2.0", "enrollment_token_id": token,
			"registered_at": time.Now().Add(-time.Duration(i) * time.Minute)})
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO node_claims (id, node_id, code_hash, expires_at) VALUES ($1, $2, '\x02', now() + interval '1 hour'),
		($3, $4, '\x03', now() - interval '1 hour')`, uuid.Must(uuid.NewV7()), pend[0], uuid.Must(uuid.NewV7()), pend[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateUser(ctx, e.pool, auth.CreateUserInput{Email: "waiting@example.org", Password: password, Role: auth.RoleContributor, Status: "pending_verification"}); err != nil {
		t.Fatal(err)
	}
	e.node("DE-BER-RES-001", map[string]any{"status": "online"})
	out := analyst.must(200, "GET", "/registrations?limit=2", nil)
	reg := data(out)
	nodes := reg["nodes"].([]any)
	if len(nodes) != 2 || len(reg["accounts"].([]any)) != 1 {
		t.Fatalf("registrations: %v", reg)
	}
	first := nodes[0].(map[string]any)
	if first["name"] != "FR-PAR-RES-001" || first["claim_state"] != "open" || first["enrollment_token_label"] != "Community 2026" || first["asn"].(float64) != 3215 {
		t.Fatalf("pending node: %v", first)
	}
	if nodes[1].(map[string]any)["claim_state"] != "expired" {
		t.Fatalf("claim state: %v", nodes[1])
	}
	next := out["page"].(map[string]any)["next_cursor"].(string)
	page2 := data(analyst.must(200, "GET", "/registrations?limit=2&cursor="+next, nil))
	if n := page2["nodes"].([]any); len(n) != 1 || n[0].(map[string]any)["claim_state"] != "none" {
		t.Fatalf("second page: %v", page2)
	}

	// Reports.
	rid := uuid.Must(uuid.NewV7())
	if _, err := e.pool.Exec(ctx, `INSERT INTO abuse_reports (id, kind, contact, subject, message) VALUES ($1, 'opt_out', 'noc@example.net', '203.0.113.0/24', 'Please stop measuring us.')`, rid); err != nil {
		t.Fatal(err)
	}
	if got := list(analyst.must(200, "GET", "/reports?status=open&kind=opt_out&q=203.0.113", nil)); len(got) != 1 {
		t.Fatalf("reports: %d", len(got))
	}
	analyst.must(403, "PATCH", "/reports/"+rid.String(), map[string]any{"status": "resolved", "resolution": "x"})
	op.must(400, "PATCH", "/reports/"+rid.String(), map[string]any{"status": "done"})
	op.must(400, "PATCH", "/reports/"+rid.String(), map[string]any{"status": "resolved"})
	op.must(404, "PATCH", "/reports/"+uuid.NewString(), map[string]any{"status": "in_progress"})
	done := data(op.must(200, "PATCH", "/reports/"+rid.String(), map[string]any{"status": "resolved", "resolution": "Prefix added to the blocklist."}))
	if done["status"] != "resolved" || done["handled_by"] != op.id.String() || done["handler_name"] != "operator@example.org" {
		t.Fatalf("report: %v", done)
	}
	var details string
	if err := e.pool.QueryRow(ctx, `SELECT details::text FROM audit_logs WHERE action = 'report.update'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(details, "noc@example.net") || !strings.Contains(details, "resolved") {
		t.Fatalf("audit details of a report: %s", details)
	}

	// Trust: three community nodes of one owner in one /24, of 3215.
	var farm []uuid.UUID
	for i := 0; i < 6; i++ {
		cols := map[string]any{"status": "online", "ownership": "community", "asn": 64500 + i, "as_name": "Various", "trust_level": "trusted", "trust_score": 85}
		if i < 5 {
			cols["ipv4"] = fmt.Sprintf("198.51.100.%d", 10+i)
			cols["asn"], cols["as_name"], cols["owner_user_id"] = 64496, "Example Net", owner.id
			cols["trust_level"], cols["trust_score"] = "reduced", 35
		} else {
			cols["ipv4"] = "203.0.113.9"
		}
		id := e.node(fmt.Sprintf("US-NYC-RES-%03d", i+1), cols)
		if i < 5 {
			farm = append(farm, id)
		}
	}
	// The trust engine flagged the five as one group: every member's state
	// holds the whole group.
	sort.Slice(farm, func(i, j int) bool { return farm[i].String() < farm[j].String() })
	group := trust.SybilResult{Flag: trust.SybilHard, Score: 3, Indicators: []string{"I1", "I4", "I5"}, Members: farm,
		Evidence: []trust.SybilEvidence{
			{Indicator: "I1", Members: farm, Prefix: "198.51.100.0/24"},
			{Indicator: "I4", Members: farm, Fingerprint: "ab12"},
			{Indicator: "I5", Members: farm[:2], Pairs: []trust.CorrelatedPair{{A: farm[0], B: farm[1], OfflineJaccard: 0.9, OfflinePeriods: 4}}},
		}}
	sybilJSON, err := json.Marshal(map[string]any{"sybil": group})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range farm {
		if _, err := e.pool.Exec(ctx, `INSERT INTO node_trust_state (node_id, evaluated_at, score, sybil, inputs) VALUES ($1, now(), 35, 'hard', $2)`,
			id, sybilJSON); err != nil {
			t.Fatal(err)
		}
	}
	e.node("US-NYC-DC-001", map[string]any{"status": "online", "ownership": "platform", "ipv4": "198.51.100.200", "trust_level": "trusted", "trust_score": 100})
	tr := data(analyst.must(200, "GET", "/trust", nil))
	clusters := tr["shared_prefixes"].([]any)
	if len(clusters) != 1 {
		t.Fatalf("clusters: %v", clusters)
	}
	cl := clusters[0].(map[string]any)
	if cl["prefix"] != "198.51.100.0/24" || cl["nodes"].(float64) != 5 || cl["owners"].(float64) != 1 || len(cl["names"].([]any)) != 5 {
		t.Fatalf("cluster (the platform node in the same /24 must not count): %v", cl)
	}
	asn := tr["asn_concentration"].([]any)
	if len(asn) != 1 || asn[0].(map[string]any)["key"] != "64496" || asn[0].(map[string]any)["nodes"].(float64) != 5 {
		t.Fatalf("asn concentration: %v", asn)
	}
	own := tr["owner_concentration"].([]any)
	if len(own) != 1 || own[0].(map[string]any)["label"] != "owner@example.org" {
		t.Fatalf("owner concentration: %v", own)
	}
	levels := map[string]float64{}
	for _, l := range tr["levels"].([]any) {
		levels[l.(map[string]any)["level"].(string)] = l.(map[string]any)["nodes"].(float64)
	}
	if levels["reduced"] != 5 || levels["trusted"] != 2 || levels["pending"] != 4 {
		t.Fatalf("levels: %v", levels)
	}
	hist := tr["score_histogram"].([]any)
	if len(hist) != 10 || hist[3].(map[string]any)["nodes"].(float64) != 5 || hist[9].(map[string]any)["nodes"].(float64) != 1 || hist[8].(map[string]any)["nodes"].(float64) != 1 {
		t.Fatalf("histogram: %v", hist)
	}
	if tr["newest_score_at"] != nil || tr["thresholds"].(map[string]any)["concentration_min_nodes"].(float64) != 5 {
		t.Fatalf("trust: %v", tr)
	}
	groups := tr["sybil_groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("sybil groups (one group, listed once): %v", groups)
	}
	sg := groups[0].(map[string]any)
	members := sg["members"].([]any)
	evidence := sg["evidence"].([]any)
	if sg["id"] != farm[0].String() || sg["flag"] != "hard" || len(members) != 5 || len(evidence) != 3 ||
		members[0].(map[string]any)["trust_level"] != "reduced" || members[0].(map[string]any)["name"] == "" {
		t.Fatalf("sybil group: %v", sg)
	}
	i1, i5 := evidence[0].(map[string]any), evidence[2].(map[string]any)
	pair := i5["pairs"].([]any)[0].(map[string]any)
	if i1["prefix"] != "198.51.100.0/24" || i1["asn"] != nil || pair["offline_jaccard"].(float64) != 0.9 || pair["start_occasions"].(float64) != 0 {
		t.Fatalf("evidence: %v", evidence)
	}

	// Logs: audit rows and node events merged by time.
	if _, err := e.pool.Exec(ctx, `INSERT INTO node_events (id, node_id, at, kind, severity, message, actor_user_id) VALUES
		($1, $2, now() + interval '1 second', 'security', 'critical', 'Signature check failed', NULL),
		($3, $2, now() - interval '1 day', 'status_change', 'info', 'Came online', $4)`,
		uuid.Must(uuid.NewV7()), pend[0], uuid.Must(uuid.NewV7()), op.id); err != nil {
		t.Fatal(err)
	}
	logs := data(analyst.must(200, "GET", "/logs", nil))
	entries := logs["entries"].([]any)
	if len(entries) < 3 || entries[0].(map[string]any)["source"] != "node" || entries[0].(map[string]any)["node_name"] != "FR-PAR-RES-001" {
		t.Fatalf("logs: %v", entries)
	}
	if !strings.Contains(logs["notes"].([]any)[0].(string), "Application logs") {
		t.Fatalf("notes: %v", logs["notes"])
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].(map[string]any)["at"].(string) < entries[i].(map[string]any)["at"].(string) {
			t.Fatalf("logs are not ordered by time: %v then %v", entries[i-1], entries[i])
		}
	}
	crit := data(analyst.must(200, "GET", "/logs?severity=critical", nil))["entries"].([]any)
	if len(crit) != 1 || crit[0].(map[string]any)["kind"] != "security" {
		t.Fatalf("severity filter: %v", crit)
	}
	if got := data(analyst.must(200, "GET", "/logs?source=audit", nil))["entries"].([]any); len(got) == 0 || got[0].(map[string]any)["source"] != "audit" {
		t.Fatalf("source filter: %v", got)
	}
	if got := data(analyst.must(200, "GET", "/logs?node="+pend[0].String(), nil))["entries"].([]any); len(got) != 2 || got[1].(map[string]any)["actor"] != "operator@example.org" {
		t.Fatalf("node filter: %v", got)
	}
	total := e.count(`SELECT (SELECT count(*) FROM audit_logs) + (SELECT count(*) FROM node_events)`)
	seen, cursor := map[string]bool{}, ""
	for {
		out := analyst.must(200, "GET", "/logs?limit=4&cursor="+cursor, nil)
		for _, v := range data(out)["entries"].([]any) {
			id := v.(map[string]any)["id"].(string)
			if seen[id] {
				t.Fatalf("log entry %s returned twice", id)
			}
			seen[id] = true
		}
		next, _ := out["page"].(map[string]any)["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	// The walk itself adds no rows: reading is not audited.
	if len(seen) != total {
		t.Fatalf("log pagination returned %d of %d entries", len(seen), total)
	}
}
