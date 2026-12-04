package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

const (
	adminOrigin = "https://admin.netpulse.example"
	password    = "a good password"
)

// env is this package mounted as the parent mounts it, on throwaway databases.
type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	ch     driver.Conn
	world  *testworld.World
	now    time.Time
	svc    *auth.Service
	api    *API
	mux    *http.ServeMux
	routes []httpx.Route
}

type envOption func(e *env, d *core.Deps)

// withWorld seeds the fixture world (needs ClickHouse).
func withWorld() envOption {
	return func(e *env, d *core.Deps) {
		e.ch = testdb.ClickHouse(e.t)
		e.world = testworld.Seed(e.t, e.pool, e.ch, e.now)
		d.CH = e.ch
	}
}

func withDeps(mod func(d *core.Deps)) envOption {
	return func(e *env, d *core.Deps) { mod(d) }
}

func newEnv(t *testing.T, opts ...envOption) *env {
	t.Helper()
	e := &env{t: t, pool: testdb.Postgres(t), now: time.Now().UTC().Truncate(time.Second), mux: http.NewServeMux()}
	key := bytes.Repeat([]byte{9}, 32)
	svc, err := auth.New(auth.Deps{Pool: e.pool, Options: auth.Options{
		PublicURL: "https://netpulse.example", AdminURL: adminOrigin, SecretKey: key,
		Argon2: auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	d := core.Deps{Pool: e.pool, Auth: svc, Clock: func() time.Time { return e.now }, Options: core.Options{SecretKey: key}}
	for _, o := range opts {
		o(e, &d)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	rt := svc.Router(e.mux, core.Prefix, auth.ScopeAdmin, auth.RouterOptions{Logger: quiet})
	svc.Handlers(auth.ScopeAdmin).Mount(rt)
	e.api = New(d)
	e.api.Mount(rt)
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
func (e *env) signIn(role auth.Role) *client {
	e.t.Helper()
	ctx := context.Background()
	email := string(role) + "@example.org"
	id, err := e.svc.CreateUser(ctx, e.pool, auth.CreateUserInput{Email: email, Password: password, Role: role, EmailVerified: true})
	if err != nil {
		e.t.Fatal(err)
	}
	c := &client{e: e, id: id, email: email}
	res, err := e.svc.Login(ctx, auth.LoginInput{Email: email, Password: password, Scope: auth.ScopeAdmin,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
	if err != nil {
		e.t.Fatal(err)
	}
	c.token = res.Token
	if res.Identity.Role.RequiresMFA() {
		setup, err := e.svc.SetupTOTP(ctx, res.Identity, netip.Addr{})
		if err != nil {
			e.t.Fatal(err)
		}
		code, err := totp.GenerateCode(setup.Secret, time.Now())
		if err != nil {
			e.t.Fatal(err)
		}
		if _, c.token, err = e.svc.EnableTOTP(ctx, res.Identity, code, netip.Addr{}); err != nil {
			e.t.Fatal(err)
		}
	}
	return c
}

// do sends a request and returns status, the decoded body and the raw body.
func (c *client) do(method, path string, body any) (int, map[string]any, string) {
	c.e.t.Helper()
	rd := bytes.NewReader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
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

func nextCursor(m map[string]any) string {
	page, _ := m["page"].(map[string]any)
	s, _ := page["next_cursor"].(string)
	return s
}

// problemFields returns the distinct field names of a validation problem.
func problemFields(m map[string]any) string {
	errs, _ := m["errors"].([]any)
	var names []string
	for _, e := range errs {
		f, _ := e.(map[string]any)
		if name := f["field"].(string); len(names) == 0 || names[len(names)-1] != name {
			names = append(names, name)
		}
	}
	return strings.Join(names, ",")
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) text(sql string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) audits(action, entityID string) int {
	return e.count(`SELECT count(*) FROM audit_logs WHERE action = $1 AND ($2 = '' OR entity_id = $2)`, action, entityID)
}

// auditTotal counts the audit rows of this package's mutations (the sign-in
// rows of auth are left out).
func (e *env) auditTotal() int {
	return e.count(`SELECT count(*) FROM audit_logs WHERE action NOT LIKE 'auth.%' AND action NOT LIKE 'user.%'`)
}

// planVersions returns plan_version by node ID.
func (e *env) planVersions() map[uuid.UUID]string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT id, plan_version FROM nodes`)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[uuid.UUID]string{}
	var id uuid.UUID
	var v string
	if _, err := pgx.ForEachRow(rows, []any{&id, &v}, func() error {
		out[id] = v
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) ids(sql string, args ...any) map[uuid.UUID]bool {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), sql, args...)
	if err != nil {
		e.t.Fatal(err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[uuid.UUID]bool{}
	for _, id := range list {
		out[id] = true
	}
	return out
}

// bumped asserts that exactly the nodes in want got a new plan version since
// before, and returns the current versions.
func (e *env) bumped(what string, before map[uuid.UUID]string, want map[uuid.UUID]bool) map[uuid.UUID]string {
	e.t.Helper()
	after := e.planVersions()
	if len(want) == 0 {
		e.t.Fatalf("%s: no node is expected to change, the check would prove nothing", what)
	}
	for id, v := range after {
		if changed := v != before[id]; changed != want[id] {
			e.t.Fatalf("%s: node %s changed=%v, want %v", what, id, changed, want[id])
		}
	}
	return after
}

var pathParam = regexp.MustCompile(`\{[a-z_]+\}`)

func TestMountWithoutDependencies(t *testing.T) {
	mux := http.NewServeMux()
	rt := httpx.NewRouter(mux, core.Prefix)
	New(core.Deps{}).Mount(rt)
	if len(rt.Routes()) < 17 {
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
	for name, h := range map[string]httpx.HandlerFunc{"targets": a.listTargets, "pending": a.pendingTargets, "providers": a.listProviders,
		"entities": a.listEntities, "blocklist": a.listBlocklist, "sources": a.listSources, "runs": a.listRuns,
		"plans": a.listPlans, "scheduler": a.getScheduler, "assignments": a.listAssignments,
		"measurements": a.listMeasurements, "jobs": a.listJobs, "campaigns": a.listCampaigns} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != 503 {
			t.Errorf("%s: status %d", name, rec.Code)
		}
	}
	for name, c := range map[string]struct {
		h    httpx.HandlerFunc
		body string
	}{
		"create target":   {a.createTarget, `{"name":"X","slug":"xx","category":"service","host":"www.example.org","protocols":["ping"]}`},
		"create provider": {a.createProvider, `{"name":"X","slug":"xx"}`},
		"create block":    {a.createBlock, `{"kind":"hostname","value":"www.example.org","reason":"test"}`},
		"create plan":     {a.createPlan, `{"name":"X","measurement_type":"ping","target_selector":{"tags":["x"]}}`},
		"emergency stop":  {a.emergencyStop, `{"reason":"test of the stop"}`},
		"resume":          {a.emergencyResume, ``},
		"create job":      {a.createJobs, `{"node_ids":["01890000-0000-7000-8000-000000000001"],"target_id":"01890000-0000-7000-8000-000000000002","measurement_type":"ping"}`},
		"create campaign": {a.createCampaign, `{"name":"X","measurement_type":"ping","target_ids":["01890000-0000-7000-8000-000000000002"],"ends_at":"2999-01-01T00:00:00Z"}`},
	} {
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(c.body)))
		if rec.Code != 503 {
			t.Errorf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
	}
}

// An analyst reads everything and changes nothing; the emergency stop is
// lifted by super administrators only.
func TestAccessByRole(t *testing.T) {
	e := newEnv(t)
	anon := &client{e: e}
	analyst := e.signIn(auth.RoleAnalyst)
	operator := e.signIn(auth.RoleOperator)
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
		status, _, raw := analyst.do(r.Method, path, map[string]any{})
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.Path, "{"):
			// A random ID: the analyst passes the permission check and finds nothing.
			if status != 404 {
				t.Errorf("%s as analyst: %d, want 404: %s", name, status, raw)
			}
		case r.Method == http.MethodGet:
			// ClickHouse is not connected in this environment.
			if want := map[bool]int{true: 503, false: 200}[r.Path == core.Prefix+"/measurements"]; status != want {
				t.Errorf("%s as analyst: %d, want %d: %s", name, status, want, raw)
			}
		default:
			if status != 403 {
				t.Errorf("%s as analyst: %d, want 403", name, status)
			}
			if auth.RoleAnalyst.Can(r.Permission) {
				t.Errorf("%s: a mutating route must not be open to analysts (%s)", name, r.Permission)
			}
		}
		status, _, raw = operator.do(r.Method, path, map[string]any{})
		if allowed := auth.RoleOperator.Can(r.Permission); allowed == (status == 403) || status == 401 {
			t.Errorf("%s as operator: %d, the role holds the permission %s: %v: %s", name, status, r.Permission, allowed, raw)
		}
	}
	if own < 17 {
		t.Fatalf("walked only %d routes", own)
	}
	// A mutating request without the CSRF header is refused before the handler.
	req := httptest.NewRequest("POST", core.Prefix+"/targets", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: operator.token})
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("POST without CSRF header: %d", rec.Code)
	}
}
