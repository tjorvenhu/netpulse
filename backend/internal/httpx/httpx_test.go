package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func TestProblemBodies(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		retry  string
	}{
		{"validation", Validation("bad", Field("limit", "too big")), 400, "validation", ""},
		{"unauthenticated", Unauthenticated("no session"), 401, "unauthenticated", ""},
		{"mfa", MFARequired("verify"), 401, "mfa_required", ""},
		{"forbidden", Forbidden("no"), 403, "forbidden", ""},
		{"not found", NotFound("Node"), 404, "not_found", ""},
		{"no rows", pgx.ErrNoRows, 404, "not_found", ""},
		{"conflict", Conflict("exists"), 409, "conflict", ""},
		{"too large", TooLarge("big"), 413, "too_large", ""},
		{"rate limited", RateLimited(17), 429, "rate_limited", "17"},
		{"unavailable", Unavailable("scheduler not wired"), 503, "unavailable", ""},
		{"deadline", context.DeadlineExceeded, 503, "unavailable", ""},
		{"unexpected", errors.New("secret detail"), 500, "internal", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			WriteProblem(rec, httptest.NewRequest("GET", "/x", nil), tc.err)
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d", rec.Code, tc.status)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
				t.Fatalf("content type %q", ct)
			}
			if got := rec.Header().Get("Retry-After"); got != tc.retry {
				t.Fatalf("Retry-After %q, want %q", got, tc.retry)
			}
			var p contract.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if p.Code != tc.code || p.Status != tc.status || p.Title == "" || p.Type == "" {
				t.Fatalf("problem %+v", p)
			}
			if strings.Contains(rec.Body.String(), "secret detail") {
				t.Fatal("internal error text leaked into the response")
			}
		})
	}
}

func TestEncodeReplacesNil(t *testing.T) {
	type inner struct {
		Tags []string       `json:"tags"`
		M    map[string]int `json:"m"`
	}
	type outer struct {
		List  []inner          `json:"list"`
		Ptr   *inner           `json:"ptr"`
		Nil   *inner           `json:"nil"`
		Any   any              `json:"any"`
		ByKey map[string]inner `json:"by_key"`
		Obj   contract.Object  `json:"obj"`
		At    *contract.Time   `json:"at"`
	}
	b, err := Encode(contract.Envelope{Data: outer{
		List: []inner{{}}, Ptr: &inner{}, Any: []inner(nil), ByKey: map[string]inner{"a": {}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"data":{"list":[{"tags":[],"m":{}}],"ptr":{"tags":[],"m":{}},"nil":null,"any":[],"by_key":{"a":{"tags":[],"m":{}}},"obj":{},"at":null},"meta":{"generated_at":"0001-01-01T00:00:00Z"}}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	if b, _ := Encode(contract.Envelope{Data: []string(nil)}); !strings.HasPrefix(string(b), `{"data":[]`) {
		t.Fatalf("nil list as data: %s", b)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	at := time.Date(2026, 5, 1, 12, 0, 0, 123000000, time.UTC)
	c := EncodeCursor(at, id, 42)
	var gotAt time.Time
	var gotID uuid.UUID
	var gotN int
	if err := DecodeCursor(c, &gotAt, &gotID, &gotN); err != nil {
		t.Fatal(err)
	}
	if !gotAt.Equal(at) || gotID != id || gotN != 42 {
		t.Fatalf("round trip: %v %v %v", gotAt, gotID, gotN)
	}
	for _, bad := range []string{"!!!", "e30", EncodeCursor("only one"), EncodeCursor("x", "y", "z"), strings.Repeat("a", 2000)} {
		err := DecodeCursor(bad, &gotAt, &gotID, &gotN)
		var e *Error
		if !errors.As(err, &e) || e.Code != "validation" {
			t.Fatalf("cursor %q: want validation error, got %v", bad, err)
		}
	}
}

func TestQueryParsing(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	v := url.Values{
		"status":  {"online,offline", "degraded"},
		"limit":   {"500"},
		"asn":     {"AS3320,64512"},
		"country": {"de,AT"},
		"ipv6":    {"true"},
		"sort":    {"-name"},
		"range":   {"7d"},
	}
	q := QueryOf(v)
	if got := q.Enums("status", "online", "offline", "degraded"); len(got) != 3 {
		t.Fatalf("status: %v", got)
	}
	if got := q.Int64s("asn", 1, 4294967295); len(got) != 2 || got[0] != 3320 {
		t.Fatalf("asn: %v", got)
	}
	if got := q.Countries("country"); len(got) != 2 || got[0] != "DE" {
		t.Fatalf("country: %v", got)
	}
	if b := q.Bool("ipv6"); b == nil || !*b {
		t.Fatal("ipv6")
	}
	field, expr, desc := q.Sort("registered_at", map[string]string{"name": "n.name", "registered_at": "n.registered_at"})
	if field != "name" || expr != "n.name" || !desc {
		t.Fatalf("sort: %s %s %v", field, expr, desc)
	}
	tr := q.Range(now, "24h")
	if tr.Label != "7d" || tr.Span() != 7*24*time.Hour {
		t.Fatalf("range: %+v", tr)
	}
	if q.Err() != nil {
		t.Fatalf("unexpected error: %v", q.Err())
	}
	if limit, _ := q.Page(); limit != DefaultLimit {
		t.Fatalf("limit over the maximum must fall back, got %d", limit)
	}
	if q.Err() == nil {
		t.Fatal("limit=500 must be a validation error")
	}

	bad := QueryOf(url.Values{"sort": {"password_hash"}, "status": {"x"}, "from": {"yesterday"}})
	bad.Enums("status", "online")
	_, expr, _ = bad.Sort("-registered_at", map[string]string{"registered_at": "n.registered_at"})
	bad.Range(now, "24h")
	var e *Error
	if !errors.As(bad.Err(), &e) || len(e.Fields) != 3 {
		t.Fatalf("want three field errors, got %v", bad.Err())
	}
	if expr != "n.registered_at" {
		t.Fatalf("an unknown sort field must never reach SQL, got %q", expr)
	}

	custom := QueryOf(url.Values{"from": {"2026-05-30T00:00:00Z"}, "to": {"2026-05-31T12:00:00Z"}})
	if tr := custom.Range(now, "24h"); tr.Label != "7d" || custom.Err() != nil {
		t.Fatalf("custom range: %+v %v", tr, custom.Err())
	}
	tooLong := QueryOf(url.Values{"from": {"2025-01-01T00:00:00Z"}})
	tooLong.Range(now, "24h")
	if tooLong.Err() == nil {
		t.Fatal("a window over 90 days must be rejected")
	}
}

func TestCacheKeyIgnoresUnknownParameters(t *testing.T) {
	a := CacheKey(httptest.NewRequest("GET", "/api/v1/x?country=DE,AT&range=24h&junk=1", nil), "range", "country")
	b := CacheKey(httptest.NewRequest("GET", "/api/v1/x?range=24h&country=AT&country=DE&other=2", nil), "country", "range")
	if a != b {
		t.Fatalf("keys differ: %q %q", a, b)
	}
}

func TestCSRF(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }),
		CSRF("https://netpulse.example/", "https://ops.netpulse.example"))
	cases := []struct {
		name            string
		method          string
		csrf            string
		origin, referer string
		want            int
	}{
		{"GET needs nothing", "GET", "", "", "", 204},
		{"POST without header", "POST", "", "https://netpulse.example", "", 403},
		{"POST without origin", "POST", "1", "", "", 403},
		{"POST foreign origin", "POST", "1", "https://evil.example", "", 403},
		{"POST lookalike origin", "POST", "1", "https://netpulse.example.evil.test", "", 403},
		{"POST null origin", "POST", "1", "null", "", 403},
		{"POST public origin", "POST", "1", "https://netpulse.example", "", 204},
		{"POST admin origin", "POST", "1", "https://ops.netpulse.example", "", 204},
		{"POST referer fallback", "POST", "1", "", "https://netpulse.example/account/nodes", 204},
		{"POST foreign referer", "POST", "1", "", "https://evil.example/?https://netpulse.example", 403},
		{"DELETE wrong header value", "DELETE", "true", "https://netpulse.example", "", 403},
		{"PATCH ok", "PATCH", "1", "https://netpulse.example", "", 204},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/x", nil)
			if tc.csrf != "" {
				r.Header.Set(HeaderCSRF, tc.csrf)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestRateLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := NewLimiter(func() time.Time { return now })
	for i := 0; i < 3; i++ {
		d := l.Allow("a", 3, time.Minute)
		if !d.Allowed || d.Remaining != 2-i {
			t.Fatalf("call %d: %+v", i, d)
		}
	}
	d := l.Allow("a", 3, time.Minute)
	if d.Allowed || d.Remaining != 0 || d.ResetSec() != 60 {
		t.Fatalf("over limit: %+v", d)
	}
	if !l.Allow("b", 3, time.Minute).Allowed {
		t.Fatal("keys must be independent")
	}
	now = now.Add(61 * time.Second)
	if d := l.Allow("a", 3, time.Minute); !d.Allowed || d.Remaining != 2 {
		t.Fatalf("new window: %+v", d)
	}

	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }),
		RateLimit(l, "test", time.Minute, PerIP(2)))
	var last *httptest.ResponseRecorder
	for i := 0; i < 3; i++ {
		last = httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/x", nil)
		r.RemoteAddr = "198.51.100.7:1234"
		h.ServeHTTP(last, r)
	}
	if last.Code != 429 || last.Header().Get("Retry-After") == "" || last.Header().Get("RateLimit-Limit") != "2" ||
		last.Header().Get("RateLimit-Remaining") != "0" || last.Header().Get("RateLimit-Reset") == "" {
		t.Fatalf("third request: %d %v", last.Code, last.Header())
	}
}

func TestRealIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	cases := []struct {
		name, remote, xff, want string
	}{
		{"direct client ignores header", "203.0.113.9:1", "1.2.3.4", "203.0.113.9"},
		{"proxy passes client", "10.0.0.2:1", "198.51.100.1", "198.51.100.1"},
		{"spoofed left entry is ignored", "10.0.0.2:1", "6.6.6.6, 198.51.100.1", "198.51.100.1"},
		{"chain of trusted proxies", "10.0.0.2:1", "198.51.100.1, 10.0.0.3", "198.51.100.1"},
		{"garbage keeps the proxy address", "10.0.0.2:1", "not-an-ip", "10.0.0.2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = ClientIPString(r) }), RealIP(trusted))
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("X-Forwarded-For", tc.xff)
			h.ServeHTTP(httptest.NewRecorder(), r)
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCache(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	c := NewCache(4, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	var builds atomic.Int32
	build := func(ctx context.Context) (Result, error) {
		builds.Add(1)
		time.Sleep(20 * time.Millisecond)
		return Result{Data: map[string]int{"n": 1}, Meta: NewMeta(now)}, nil
	}
	serve := func(etag string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/x", nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		if err := c.Serve(rec, r, "k", 10*time.Second, build); err != nil {
			t.Error(err)
		}
		return rec
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); serve("") }()
	}
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatalf("concurrent identical requests must share one build, got %d", builds.Load())
	}
	rec := serve("")
	if rec.Header().Get("Cache-Control") != "public, max-age=10" || rec.Header().Get("ETag") == "" {
		t.Fatalf("headers: %v", rec.Header())
	}
	if got := serve(rec.Header().Get("ETag")); got.Code != http.StatusNotModified || got.Body.Len() != 0 {
		t.Fatalf("If-None-Match: %d", got.Code)
	}
	mu.Lock()
	now = now.Add(11 * time.Second)
	mu.Unlock()
	serve("")
	if builds.Load() != 2 {
		t.Fatalf("expired entry must be rebuilt, builds=%d", builds.Load())
	}

	if _, err := c.Do(context.Background(), "err", time.Minute, func(context.Context) (any, error) { return nil, errors.New("boom") }); err == nil {
		t.Fatal("want error")
	}
	if v, _ := c.Do(context.Background(), "err", time.Minute, func(context.Context) (any, error) { return 7, nil }); v != 7 {
		t.Fatal("errors must not be cached")
	}
	for i := 0; i < 50; i++ {
		_, _ = c.Do(context.Background(), "k"+string(rune('a'+i)), time.Minute, func(context.Context) (any, error) { return i, nil })
	}
	if c.Len() > 4 {
		t.Fatalf("cache grew to %d entries, limit is 4", c.Len())
	}
}

func TestRouterRecordsRoutesAndFallback(t *testing.T) {
	mux := http.NewServeMux()
	var order []string
	mark := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { order = append(order, name); next.ServeHTTP(w, r) })
		}
	}
	rt := NewRouter(mux, "/api/v1", mark("outer"))
	rt.Get("/meta", func(w http.ResponseWriter, r *http.Request) error { return OK(w, "x", NewMeta(time.Now())) }, Doc{Summary: "Meta"})
	rt.With(mark("inner")).Post("/things/{id}", func(w http.ResponseWriter, r *http.Request) error {
		return NotFound("Thing " + r.PathValue("id"))
	}, Doc{Summary: "Thing", Auth: AuthPermission, Permission: "things.write"})
	rt.Fallback()

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/things/7", nil))
	if rec.Code != 404 || strings.Join(order, ",") != "outer,inner" {
		t.Fatalf("status %d, middleware order %v", rec.Code, order)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/nope", nil))
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("fallback: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	routes := rt.Routes()
	if len(routes) != 2 || routes[0].Path != "/api/v1/meta" || routes[1].Permission != "things.write" {
		t.Fatalf("routes: %+v", routes)
	}
}

func TestCORS(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }),
		CORS(CORSOptions{Origins: []string{"https://netpulse.example"}, AnyOriginRead: true}))
	do := func(method, origin, reqMethod string) http.Header {
		r := httptest.NewRequest(method, "/x", nil)
		r.Header.Set("Origin", origin)
		if reqMethod != "" {
			r.Header.Set("Access-Control-Request-Method", reqMethod)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Header()
	}
	if hd := do("GET", "https://netpulse.example", ""); hd.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("site origin: %v", hd)
	}
	if hd := do("GET", "https://other.example", ""); hd.Get("Access-Control-Allow-Origin") != "*" || hd.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("foreign origin must not get credentials: %v", hd)
	}
	if hd := do("OPTIONS", "https://other.example", "POST"); strings.Contains(hd.Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("foreign origin must not be allowed to POST: %v", hd)
	}
}
