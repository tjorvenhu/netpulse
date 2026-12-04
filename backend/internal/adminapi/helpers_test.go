package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

const (
	testOrigin   = "https://admin.netpulse.example"
	testPassword = "a good test password"
)

var fastArgon = auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

// env is the admin API mounted on throwaway databases with one signed-in
// user per role.
type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	ch     driver.Conn
	world  *testworld.World
	now    time.Time
	svc    *auth.Service
	api    *API
	mux    *http.ServeMux
	tokens map[auth.Role]string
	users  map[auth.Role]uuid.UUID
}

type envOption func(e *env, d *Deps)

// withWorld seeds the fixture world (needs ClickHouse).
func withWorld() envOption {
	return func(e *env, d *Deps) {
		e.ch = testdb.ClickHouse(e.t)
		e.world = testworld.Seed(e.t, e.pool, e.ch, e.now)
		d.CH = e.ch
	}
}

func withDeps(mod func(d *Deps)) envOption {
	return func(e *env, d *Deps) { mod(d) }
}

func newEnv(t *testing.T, opts ...envOption) *env {
	t.Helper()
	e := &env{t: t, pool: testdb.Postgres(t), now: time.Now().UTC().Truncate(time.Second),
		tokens: map[auth.Role]string{}, users: map[auth.Role]uuid.UUID{}}
	clock := func() time.Time { return e.now }
	svc, err := auth.New(auth.Deps{Pool: e.pool, Clock: clock, Options: auth.Options{PublicURL: "https://netpulse.example",
		AdminURL: testOrigin, SecretKey: bytes.Repeat([]byte{7}, 32), Argon2: fastArgon}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	d := Deps{Pool: e.pool, Clock: clock, Auth: svc, Options: Options{PublicURL: "https://netpulse.example", AdminURL: testOrigin,
		SecretKey: bytes.Repeat([]byte{7}, 32), Version: "1.2.3", Commit: "abc1234", StartedAt: e.now.Add(-time.Hour)}}
	for _, o := range opts {
		o(e, &d)
	}
	e.api = New(d)
	t.Cleanup(e.api.d.Broker.Close)
	e.mux = http.NewServeMux()
	e.api.Mount(e.mux)
	for _, role := range auth.Roles {
		e.users[role] = e.createUser(string(role)+"@example.org", role)
		// A contributor cannot hold a session of scope admin at all.
		if role.AtLeast(auth.RoleAnalyst) {
			e.tokens[role] = e.signIn(string(role)+"@example.org", role.RequiresMFA())
		}
	}
	return e
}

func (e *env) createUser(email string, role auth.Role) uuid.UUID {
	e.t.Helper()
	id, err := e.svc.CreateUser(context.Background(), e.pool, auth.CreateUserInput{Email: email, Password: testPassword, Role: role, EmailVerified: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// login returns a fresh admin session token that has not presented a second
// factor.
func (e *env) login(email string) *auth.LoginResult {
	e.t.Helper()
	res, err := e.svc.Login(context.Background(), auth.LoginInput{Email: email, Password: testPassword, Scope: auth.ScopeAdmin,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

// signIn returns a session token that may use the API. With mfa it sets up
// TOTP on first use and presents a code.
func (e *env) signIn(email string, mfa bool) string {
	e.t.Helper()
	ctx := context.Background()
	res := e.login(email)
	if !mfa {
		return res.Token
	}
	if res.Identity.MFAEnabled {
		e.t.Fatal("signIn: the account has a second factor already; its secret is not known to the test")
	}
	setup, err := e.svc.SetupTOTP(ctx, res.Identity, netip.Addr{})
	if err != nil {
		e.t.Fatal(err)
	}
	code, err := totp.GenerateCode(setup.Secret, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	_, token, err := e.svc.EnableTOTP(ctx, res.Identity, code, netip.Addr{})
	if err != nil {
		e.t.Fatal(err)
	}
	return token
}

type response struct {
	status int
	header http.Header
	raw    []byte
	// body is the decoded JSON object (envelope or problem), nil otherwise.
	body map[string]any
}

func (r response) code() string {
	s, _ := r.body["code"].(string)
	return s
}

// data decodes the data field of the envelope into dst.
func (r response) data(t *testing.T, dst any) {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(r.raw, &env); err != nil || env.Data == nil {
		t.Fatalf("no envelope in %d %s", r.status, r.raw)
	}
	if err := json.Unmarshal(env.Data, dst); err != nil {
		t.Fatalf("decode data: %v in %s", err, env.Data)
	}
}

func (r response) page(t *testing.T) (next string, total *int64) {
	t.Helper()
	var env struct {
		Page *struct {
			NextCursor *string `json:"next_cursor"`
			Total      *int64  `json:"total"`
		} `json:"page"`
	}
	if err := json.Unmarshal(r.raw, &env); err != nil || env.Page == nil {
		t.Fatalf("no page block in %s", r.raw)
	}
	if env.Page.NextCursor != nil {
		next = *env.Page.NextCursor
	}
	return next, env.Page.Total
}

// request sends one request with the session token ("" for anonymous).
func (e *env) request(method, path, token string, body any) response {
	e.t.Helper()
	return e.send(method, path, token, nil, body)
}

// send is request with an identity placed in the request context, as if a
// session middleware had resolved it.
func (e *env) send(method, path, token string, identity *auth.Identity, body any) response {
	e.t.Helper()
	return e.sendCtx(context.Background(), method, Prefix+path, token, identity, body)
}

// sendCtx is send with a request context and the full path.
func (e *env) sendCtx(ctx context.Context, method, fullPath, token string, identity *auth.Identity, body any) response {
	e.t.Helper()
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, fullPath, rd).WithContext(ctx)
	r.RemoteAddr = "198.51.100.77:4000"
	if method != http.MethodGet {
		r.Header.Set(httpx.HeaderCSRF, "1")
		r.Header.Set("Origin", testOrigin)
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: token})
	}
	if identity != nil {
		r = r.WithContext(auth.WithIdentity(r.Context(), identity))
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	out := response{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
	if strings.Contains(rec.Header().Get("Content-Type"), "json") {
		_ = json.Unmarshal(out.raw, &out.body)
	}
	return out
}

// do sends a request as the user of a role.
func (e *env) do(method, path string, role auth.Role, body any) response {
	e.t.Helper()
	return e.request(method, path, e.tokens[role], body)
}

// get sends a GET as an analyst and requires 200.
func (e *env) get(path string) response {
	e.t.Helper()
	res := e.do("GET", path, auth.RoleAnalyst, nil)
	if res.status != 200 {
		e.t.Fatalf("GET %s: %d %s", path, res.status, res.raw)
	}
	return res
}

func (e *env) queryInt(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}
