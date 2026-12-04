package account

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

const (
	testOrigin   = "https://netpulse.example"
	testPassword = "a good password"
	testPrefix   = "/api/v1"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	svc   *auth.Service
	mux   *http.ServeMux
	rt    *httpx.Router
	clock *fakeClock
	mail  *mailbox
}

// mailbox keeps the mails the auth service sends.
type mailbox struct {
	mu   sync.Mutex
	sent []auth.Message
}

func (m *mailbox) Send(_ context.Context, msg auth.Message) error {
	m.mu.Lock()
	m.sent = append(m.sent, msg)
	m.mu.Unlock()
	return nil
}

// mailsTo returns the mails sent to an address so far.
func (e *env) mailsTo(addr string) []auth.Message {
	e.svc.Flush()
	e.mail.mu.Lock()
	defer e.mail.mu.Unlock()
	var out []auth.Message
	for _, m := range e.mail.sent {
		if m.To == addr {
			out = append(out, m)
		}
	}
	return out
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// newEnv builds the router the way publicapi.Mount does.
func newEnv(t *testing.T, mod func(*Deps)) *env {
	t.Helper()
	pool := testdb.Postgres(t)
	e := &env{t: t, pool: pool, clock: &fakeClock{t: time.Now().UTC().Truncate(time.Second)}, mux: http.NewServeMux(), mail: &mailbox{}}
	secret := bytes.Repeat([]byte{7}, 32)
	svc, err := auth.New(auth.Deps{Pool: pool, Logger: quiet, Clock: e.clock.Now, Mailer: e.mail, OnSignIn: datarights.CancelOnSignIn(e.clock.Now), Options: auth.Options{
		PublicURL: testOrigin, AdminURL: "https://admin.netpulse.example", SecretKey: secret,
		Argon2: auth.Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	e.rt = svc.Router(e.mux, testPrefix, auth.ScopeWeb, auth.RouterOptions{Logger: quiet, Clock: e.clock.Now, APIKeys: true})
	svc.Handlers(auth.ScopeWeb).Mount(e.rt)
	d := Deps{Pool: pool, Logger: quiet, Clock: e.clock.Now, Auth: svc, SecretKey: secret}
	if mod != nil {
		mod(&d)
	}
	New(d).Mount(e.rt)
	e.rt.Fallback()
	return e
}

func (e *env) user(email string, role auth.Role) uuid.UUID {
	e.t.Helper()
	id, err := e.svc.CreateUser(context.Background(), e.pool, auth.CreateUserInput{Email: email, Password: testPassword, Role: role, EmailVerified: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// client is one browser: a session cookie, the CSRF header and the origin.
// It keeps every response body it has seen, for the leak checks.
type client struct {
	e      *env
	cookie *http.Cookie
	addr   string
	bearer string
	noCSRF bool
	seen   bytes.Buffer
}

func (e *env) anonymous() *client { return &client{e: e, addr: "198.51.100.77:4000"} }

func (e *env) login(email string) *client {
	e.t.Helper()
	res, err := e.svc.Login(context.Background(), auth.LoginInput{Email: email, Password: testPassword, Scope: auth.ScopeWeb,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()})
	if err != nil {
		e.t.Fatal(err)
	}
	c := e.anonymous()
	c.cookie = &http.Cookie{Name: auth.CookieName, Value: res.Token}
	return c
}

func (c *client) do(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	c.e.t.Helper()
	var rd io.Reader = bytes.NewReader(nil)
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			c.e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, testPrefix+path, rd)
	r.RemoteAddr = c.addr
	if method != http.MethodGet && !c.noCSRF {
		r.Header.Set(httpx.HeaderCSRF, "1")
		r.Header.Set("Origin", testOrigin)
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	if c.bearer != "" {
		r.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	rec := httptest.NewRecorder()
	c.e.mux.ServeHTTP(rec, r)
	c.seen.Write(rec.Body.Bytes())
	c.seen.WriteByte('\n')
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

// must runs a request and fails the test unless it answers with status.
func (c *client) must(status int, method, path string, body any) map[string]any {
	c.e.t.Helper()
	rec, out := c.do(method, path, body)
	if rec.Code != status {
		c.e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
	}
	return out
}

func data(body map[string]any) map[string]any {
	m, _ := body["data"].(map[string]any)
	return m
}

func list(body map[string]any) []any {
	l, _ := body["data"].([]any)
	return l
}

func problemCode(body map[string]any) string {
	s, _ := body["code"].(string)
	return s
}

func problemFields(body map[string]any) string {
	var names []string
	errs, _ := body["errors"].([]any)
	for _, e := range errs {
		if m, ok := e.(map[string]any); ok {
			names = append(names, m["field"].(string))
		}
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

func withID(path string) string {
	return strings.ReplaceAll(path, "{id}", uuid.NewString())
}

func TestMountWithoutDependencies(t *testing.T) {
	mux := http.NewServeMux()
	rt := (*auth.Service)(nil).Router(mux, testPrefix, auth.ScopeWeb, auth.RouterOptions{Logger: quiet, APIKeys: true})
	New(Deps{}).Mount(rt)
	routes := rt.Routes()
	if len(routes) == 0 {
		t.Fatal("no routes")
	}
	for _, r := range routes {
		if r.Summary == "" || r.Tag == "" {
			t.Errorf("route without documentation: %s %s", r.Method, r.Path)
		}
		if strings.HasPrefix(r.Path, testPrefix+"/me") != (r.Auth == httpx.AuthUser) {
			t.Errorf("%s %s: auth level %q", r.Method, r.Path, r.Auth)
		}
		// Without a database nothing panics: /me routes stop at the session
		// check, anonymous routes answer 503.
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(r.Method, withID(r.Path), strings.NewReader(`{"kind":"abuse","message":"x"}`)))
		want := http.StatusUnauthorized
		if r.Auth == httpx.AuthNone {
			want = http.StatusServiceUnavailable
		}
		if rec.Code != want {
			t.Errorf("%s %s without dependencies: %d, want %d", r.Method, r.Path, rec.Code, want)
		}
	}
}

func TestAccessLevels(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", auth.RoleContributor)
	anon := e.anonymous()
	signedIn := e.login("alice@example.org")
	signedIn.noCSRF = true
	foreign := e.login("alice@example.org")

	var protected, mutating int
	for _, r := range e.rt.Routes() {
		path := strings.TrimPrefix(withID(r.Path), testPrefix)
		if r.Auth != httpx.AuthNone {
			protected++
			if rec, body := anon.do(r.Method, path, nil); rec.Code != 401 || problemCode(body) != "unauthenticated" {
				t.Errorf("anonymous %s %s: %d %v", r.Method, r.Path, rec.Code, body)
			}
		}
		if r.Method == http.MethodGet {
			continue
		}
		mutating++
		if rec, body := signedIn.do(r.Method, path, nil); rec.Code != 403 || problemCode(body) != "forbidden" {
			t.Errorf("%s %s without the CSRF header: %d %v", r.Method, r.Path, rec.Code, body)
		}
		// The header alone is not enough: the origin must be a site URL.
		req := httptest.NewRequest(r.Method, r.Path, nil)
		req.Header.Set(httpx.HeaderCSRF, "1")
		req.Header.Set("Origin", "https://evil.example")
		req.AddCookie(foreign.cookie)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("%s %s from a foreign origin: %d", r.Method, r.Path, rec.Code)
		}
	}
	if protected < 5 || mutating < 5 {
		t.Fatalf("walked %d protected and %d mutating routes", protected, mutating)
	}
}
