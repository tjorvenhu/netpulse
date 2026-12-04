package intel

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

// env is this part of the admin API mounted the way adminapi mounts it, on
// throwaway databases.
type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	ch     driver.Conn
	world  *testworld.World
	now    time.Time
	svc    *auth.Service
	mux    *http.ServeMux
	routes []httpx.Route

	analyst, operator, admin *client
}

type envOption func(e *env, d *core.Deps)

// withWorld seeds the fixture world into both databases.
func withWorld() envOption {
	return func(e *env, d *core.Deps) {
		e.ch = testdb.ClickHouse(e.t)
		e.world = testworld.Seed(e.t, e.pool, e.ch, e.now)
		d.CH = e.ch
	}
}

// withClickHouse connects an empty measurement store.
func withClickHouse() envOption {
	return func(e *env, d *core.Deps) {
		e.ch = testdb.ClickHouse(e.t)
		d.CH = e.ch
	}
}

func withDeps(mod func(d *core.Deps)) envOption {
	return func(_ *env, d *core.Deps) { mod(d) }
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
	d := core.Deps{Pool: e.pool, Auth: svc, Clock: func() time.Time { return e.now }}
	for _, o := range opts {
		o(e, &d)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	rt := svc.Router(e.mux, core.Prefix, auth.ScopeAdmin, auth.RouterOptions{Logger: quiet})
	svc.Handlers(auth.ScopeAdmin).Mount(rt)
	New(d).Mount(rt)
	rt.Fallback()
	e.routes = rt.Routes()
	e.analyst = e.signIn("analyst@example.org", auth.RoleAnalyst)
	e.operator = e.signIn("operator@example.org", auth.RoleOperator)
	e.admin = e.signIn("admin@example.org", auth.RoleAdministrator)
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
// body may be a string, which is sent as it is.
func (c *client) do(method, path string, body any) (int, map[string]any, string) {
	c.e.t.Helper()
	var b []byte
	switch v := body.(type) {
	case nil:
	case string:
		b = []byte(v)
	default:
		var err error
		if b, err = json.Marshal(body); err != nil {
			c.e.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, core.Prefix+path, bytes.NewReader(b))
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

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// nextCursor returns page.next_cursor, "" on the last page.
func nextCursor(m map[string]any) string {
	s, _ := obj(m["page"])["next_cursor"].(string)
	return s
}

// problemFields returns the field names of a validation problem.
func problemFields(m map[string]any) string {
	var names []string
	errs, _ := m["errors"].([]any)
	for _, e := range errs {
		names = append(names, obj(e)["field"].(string))
	}
	return strings.Join(names, ",")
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

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

var pathParam = regexp.MustCompile(`\{[a-z_]+\}`)

func TestMountWithoutDependencies(t *testing.T) {
	mux := http.NewServeMux()
	rt := httpx.NewRouter(mux, core.Prefix)
	New(core.Deps{}).Mount(rt)
	for _, r := range rt.Routes() {
		if r.Summary == "" || r.Tag == "" || r.Auth != httpx.AuthPermission || r.Permission == "" {
			t.Errorf("%s %s: incomplete documentation %+v", r.Method, r.Path, r.Doc)
		}
		if _, ok := auth.MinRole(r.Permission); !ok {
			t.Errorf("%s %s: unknown permission %q", r.Method, r.Path, r.Permission)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodDelete && r.Body == nil {
			t.Errorf("%s %s: no body documented", r.Method, r.Path)
		}
		if r.Method == http.MethodDelete && r.Status != 204 || r.Method == http.MethodPost && r.Status != 201 {
			t.Errorf("%s %s: status %d", r.Method, r.Path, r.Status)
		}
	}
}
