package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

const (
	testOrigin   = "https://admin.netpulse.example"
	testPassword = "a good test password"
	mcpPath      = adminapi.Prefix + "/mcp"
)

var fastArgon = auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

// env is the admin API with the MCP endpoint on throwaway databases, one
// staff account per role with a session and an operator access token.
type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	world *testworld.World
	svc   *auth.Service

	mu  sync.Mutex
	now time.Time

	mux      *http.ServeMux
	users    map[auth.Role]uuid.UUID
	sessions map[auth.Role]string
	tokens   map[auth.Role]string
}

type envOption func(e *env, d *adminapi.Deps)

// withWorld seeds the fixture world (needs ClickHouse).
func withWorld() envOption {
	return func(e *env, d *adminapi.Deps) {
		ch := testdb.ClickHouse(e.t)
		e.world = testworld.Seed(e.t, e.pool, ch, e.clock())
		d.CH = ch
	}
}

func withDeps(mod func(d *adminapi.Deps)) envOption {
	return func(e *env, d *adminapi.Deps) { mod(d) }
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

var staff = []auth.Role{auth.RoleAnalyst, auth.RoleOperator, auth.RoleAdministrator, auth.RoleSuperAdmin}

func newEnv(t *testing.T, opts ...envOption) *env {
	t.Helper()
	e := &env{t: t, pool: testdb.Postgres(t), now: time.Now().UTC().Truncate(time.Second),
		users: map[auth.Role]uuid.UUID{}, sessions: map[auth.Role]string{}, tokens: map[auth.Role]string{}}
	svc, err := auth.New(auth.Deps{Pool: e.pool, Clock: e.clock, Options: auth.Options{PublicURL: "https://netpulse.example",
		AdminURL: testOrigin, SecretKey: bytes.Repeat([]byte{7}, 32), Argon2: fastArgon}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	d := adminapi.Deps{Pool: e.pool, Clock: e.clock, Auth: svc, Options: adminapi.Options{PublicURL: "https://netpulse.example",
		AdminURL: testOrigin, SecretKey: bytes.Repeat([]byte{7}, 32), Version: "1.2.3", Commit: "abc1234", StartedAt: e.now.Add(-time.Hour)}}
	for _, o := range opts {
		o(e, &d)
	}
	api := adminapi.New(d)
	e.mux = http.NewServeMux()
	api.Mount(e.mux)
	for _, role := range staff {
		email := string(role) + "@example.org"
		e.users[role] = e.createUser(email, role)
		e.sessions[role] = e.signIn(email, role.RequiresMFA())
		e.tokens[role] = e.token(role, 30)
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

// signIn returns an admin session token. With mfa it sets up TOTP and
// presents a code.
func (e *env) signIn(email string, mfa bool) string {
	e.t.Helper()
	ctx := context.Background()
	res, err := e.svc.Login(ctx, auth.LoginInput{Email: email, Password: testPassword, Scope: auth.ScopeAdmin,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
	if err != nil {
		e.t.Fatal(err)
	}
	if !mfa {
		return res.Token
	}
	setup, err := e.svc.SetupTOTP(ctx, res.Identity, netip.Addr{})
	if err != nil {
		e.t.Fatal(err)
	}
	code, err := totp.GenerateCode(setup.Secret, e.clock())
	if err != nil {
		e.t.Fatal(err)
	}
	_, token, err := e.svc.EnableTOTP(ctx, res.Identity, code, netip.Addr{})
	if err != nil {
		e.t.Fatal(err)
	}
	return token
}

// token creates an operator access token for the account of a role.
func (e *env) token(role auth.Role, days int) string {
	e.t.Helper()
	return e.tokenFor(e.users[role], days)
}

func (e *env) tokenFor(user uuid.UUID, days int) string {
	e.t.Helper()
	var created *auth.CreatedOperatorToken
	err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		var err error
		created, err = e.svc.CreateOperatorToken(context.Background(), tx, user, auth.OperatorTokenCreate{Name: "test", ExpiresInDays: days})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return created.Token
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

type response struct {
	status int
	header http.Header
	raw    []byte
}

func (r response) problemCode() string {
	var p contract.Problem
	_ = json.Unmarshal(r.raw, &p)
	return p.Code
}

// post sends a JSON-RPC body to the MCP endpoint with a bearer token.
func (e *env) post(token, body string, headers ...string) response {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodPost, mcpPath, strings.NewReader(body))
	r.RemoteAddr = "198.51.100.77:4000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return e.serve(r)
}

// admin sends a request to another admin route, with the session cookie of
// the role (empty: none) and any extra headers.
func (e *env) admin(method, path, session string, body any, headers ...string) response {
	e.t.Helper()
	var rd *bytes.Reader
	if body == nil {
		rd = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, adminapi.Prefix+path, rd)
	r.RemoteAddr = "198.51.100.77:4000"
	if method != http.MethodGet {
		r.Header.Set(httpx.HeaderCSRF, "1")
		r.Header.Set("Origin", testOrigin)
		r.Header.Set("Content-Type", "application/json")
	}
	if session != "" {
		r.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: session})
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return e.serve(r)
}

func (e *env) serve(r *http.Request) response {
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	return response{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
}

// toolResult is the result of tools/call.
type toolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
}

// call runs tools/call with the token of the role and returns the result and
// the raw HTTP body.
func (e *env) call(role auth.Role, name string, args any) (toolResult, string) {
	e.t.Helper()
	params, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	if err != nil {
		e.t.Fatal(err)
	}
	res := e.post(e.tokens[role], `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`)
	if res.status != 200 {
		e.t.Fatalf("tools/call %s: %d %s", name, res.status, res.raw)
	}
	var resp struct {
		Result *toolResult    `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal(res.raw, &resp); err != nil || resp.Result == nil {
		e.t.Fatalf("tools/call %s: %s", name, res.raw)
	}
	if len(resp.Result.Content) != 1 || resp.Result.Content[0].Type != "text" {
		e.t.Fatalf("tools/call %s: content %s", name, res.raw)
	}
	return *resp.Result, string(res.raw)
}

// mustCall is call that requires a result without isError and checks that
// text and structured content agree.
func (e *env) mustCall(role auth.Role, name string, args any) (map[string]any, string) {
	e.t.Helper()
	r, raw := e.call(role, name, args)
	if r.IsError {
		e.t.Fatalf("%s failed: %s", name, r.Content[0].Text)
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(r.Content[0].Text), &fromText); err != nil {
		e.t.Fatalf("%s: text is not JSON: %v", name, err)
	}
	a, _ := json.Marshal(fromText)
	b, _ := json.Marshal(r.StructuredContent)
	if !bytes.Equal(a, b) {
		e.t.Errorf("%s: text and structuredContent differ", name)
	}
	return r.StructuredContent, raw
}
