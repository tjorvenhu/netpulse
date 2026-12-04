package http

import (
	"context"
	stdtls "crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/protocol"
)

const host = "web.example.org"

var names = map[string][]string{
	host:                  {"127.0.0.1"},
	"other.example.org":   {"127.0.0.1"},
	"private.example.org": {"10.0.0.1"},
	"meta.example.org":    {"169.254.169.254"},
}

// positive checks a measured duration. The Windows clock ticks too coarsely
// to resolve loopback timings, so 0 is accepted there.
func positive(ms float64) bool {
	if runtime.GOOS == "windows" {
		return ms >= 0
	}
	return ms > 0
}

type server struct {
	*httptest.Server
	port int
	mu   sync.Mutex
	reqs []*nethttp.Request
}

func (s *server) requests() []*nethttp.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*nethttp.Request(nil), s.reqs...)
}

// newServer starts a plain or TLS test server. tlsCfg nil means plain HTTP.
// Every request is recorded.
func newServer(t *testing.T, tlsCfg *stdtls.Config, protocols *nethttp.Protocols, h nethttp.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewUnstartedServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Clone(context.Background()))
		s.mu.Unlock()
		h(w, r)
	}))
	if protocols != nil {
		s.Config.Protocols = protocols
	}
	if tlsCfg != nil {
		s.TLS = tlsCfg
		s.EnableHTTP2 = protocols == nil
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	s.port = s.Listener.Addr().(*net.TCPAddr).Port
	return s
}

func run(t *testing.T, m Module, env *measure.Env, target protocol.Target, params string, timeout time.Duration) protocol.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := m.Run(ctx, env, measure.Request{Target: target, Params: json.RawMessage(params), Timeout: timeout})
	if res.HTTP == nil {
		t.Fatalf("typed detail missing: %+v", res)
	}
	return res
}

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeHTTP)
	if !ok || m.Type() != protocol.TypeHTTP {
		t.Fatal("http module is not registered")
	}
	if mod, isModule := m.(Module); !isModule || mod.Roots != nil {
		t.Fatal("the registered module must verify against the system roots")
	}
}

func TestValidate(t *testing.T) {
	tgt := protocol.Target{Host: "example.org"}
	cases := []struct {
		name        string
		target      protocol.Target
		params      string
		ok          bool
		unsupported bool
	}{
		{name: "defaults", target: tgt, params: ``, ok: true},
		{name: "http on 80", target: tgt, params: `{"scheme":"http"}`, ok: true},
		{name: "head", target: tgt, params: `{"method":"HEAD","path":"/health?x=1"}`, ok: true},
		{name: "http2", target: tgt, params: `{"http_version":"2"}`, ok: true},
		{name: "http1.1", target: tgt, params: `{"http_version":"1.1"}`, ok: true},
		{name: "no redirects", target: tgt, params: `{"max_redirects":-1}`, ok: true},
		{name: "max redirects", target: tgt, params: `{"max_redirects":5}`, ok: true},
		{name: "max body", target: tgt, params: `{"max_body_bytes":1048576}`, ok: true},
		{name: "expect", target: tgt, params: `{"expect_status":[200,404]}`, ok: true},
		{name: "8443", target: protocol.Target{Host: "example.org", Port: 8443}, params: ``, ok: true},
		{name: "anchor port", target: protocol.Target{Host: "example.org", Port: 9000, Anchor: true}, params: ``, ok: true},
		{name: "encoded path", target: tgt, params: `{"path":"/a%20b/c?q=%7B1%7D"}`, ok: true},

		{name: "http3 belongs to quic", target: tgt, params: `{"http_version":"3"}`, unsupported: true},
		{name: "post", target: tgt, params: `{"method":"POST"}`},
		{name: "put", target: tgt, params: `{"method":"PUT"}`},
		{name: "delete", target: tgt, params: `{"method":"DELETE"}`},
		{name: "connect", target: tgt, params: `{"method":"CONNECT"}`},
		{name: "lower case method", target: tgt, params: `{"method":"get"}`},
		{name: "ftp", target: tgt, params: `{"scheme":"ftp"}`},
		{name: "file", target: tgt, params: `{"scheme":"file"}`},
		{name: "relative path", target: tgt, params: `{"path":"index.html"}`},
		{name: "absolute url as path", target: tgt, params: `{"path":"http://evil.example.net/"}`},
		{name: "protocol relative path", target: tgt, params: `{"path":"//evil.example.net/"}`},
		{name: "path with space", target: tgt, params: `{"path":"/a b"}`},
		{name: "path with crlf", target: tgt, params: `{"path":"/a\r\nHost: evil"}`},
		{name: "path with fragment", target: tgt, params: `{"path":"/a#b"}`},
		{name: "path with backslash", target: tgt, params: `{"path":"/\\evil.example.net"}`},
		{name: "path non-ascii", target: tgt, params: `{"path":"/ü"}`},
		{name: "path too long", target: tgt, params: `{"path":"/` + strings.Repeat("a", 2100) + `"}`},
		{name: "http0.9", target: tgt, params: `{"http_version":"0.9"}`},
		{name: "too many redirects", target: tgt, params: `{"max_redirects":6}`},
		{name: "negative redirects", target: tgt, params: `{"max_redirects":-2}`},
		{name: "body too large", target: tgt, params: `{"max_body_bytes":1048577}`},
		{name: "negative body", target: tgt, params: `{"max_body_bytes":-1}`},
		{name: "expect out of range", target: tgt, params: `{"expect_status":[99]}`},
		{name: "port 22", target: protocol.Target{Host: "example.org", Port: 22}, params: ``},
		{name: "port 25", target: protocol.Target{Host: "example.org", Port: 25}, params: ``},
		{name: "headers are not a parameter", target: tgt, params: `{"headers":{"Authorization":"x"}}`},
		{name: "body is not a parameter", target: tgt, params: `{"body":"x"}`},
		{name: "cookies are not a parameter", target: tgt, params: `{"cookie":"a=b"}`},
		{name: "no host", target: protocol.Target{}, params: ``},
	}
	for _, tc := range cases {
		err := Module{}.Validate(tc.target, json.RawMessage(tc.params))
		switch {
		case tc.ok && err != nil:
			t.Errorf("%s: Validate = %v, want nil", tc.name, err)
		case !tc.ok && err == nil:
			t.Errorf("%s: Validate accepted", tc.name)
		case errors.Is(err, measure.ErrUnsupported) != tc.unsupported:
			t.Errorf("%s: unsupported = %v, want %v (%v)", tc.name, !tc.unsupported, tc.unsupported, err)
		}
	}
}

func TestGetPlain(t *testing.T) {
	body := strings.Repeat("x", 1000)
	srv := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		nethttp.SetCookie(w, &nethttp.Cookie{Name: "session", Value: "secret"})
		fmt.Fprint(w, body)
	})
	env := modtest.Env(names)
	res := run(t, Module{}, env, protocol.Target{Host: host, Port: srv.port, Anchor: true},
		`{"scheme":"http","path":"/status?probe=1"}`, 5*time.Second)
	if !res.Success || res.ErrorClass != protocol.ErrNone {
		t.Fatalf("result: %+v detail: %+v", res, res.HTTP)
	}
	d := res.HTTP
	wantURL := fmt.Sprintf("http://%s:%d/status?probe=1", host, srv.port)
	checks := map[string]bool{
		"url":        d.URL == wantURL,
		"method":     d.Method == "GET",
		"status":     d.StatusCode == 200,
		"version":    d.HTTPVersion == "1.1",
		"body bytes": d.BodyBytes == int64(len(body)) && !d.BodyTruncated,
		"redirects":  d.Redirects == 0,
		"no tls":     d.TLSMs == 0 && d.TLSVersion == "" && d.ALPN == "",
		"no phase":   d.FailedPhase == "",
		"connect":    positive(d.ConnectMs),
		"ttfb":       positive(d.TTFBMs) && d.TTFBMs >= d.ConnectMs,
		"total":      positive(d.TotalMs) && d.TotalMs >= d.TTFBMs,
		"dns timed":  d.DNSMs >= 0,
		"ip":         res.IPVersion == 4 && res.ResolvedIP == "127.0.0.1",
		"bytes sent": res.BytesSent > 100,
		"bytes recv": res.BytesReceived > int64(len(body)),
		"duration":   res.DurationMs == d.TotalMs,
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("%s is wrong: %+v (result %+v)", name, d, res)
		}
	}

	// Exactly the fixed headers go out: no cookies, no credentials, no
	// compression, nothing else.
	reqs := srv.requests()
	if len(reqs) != 1 {
		t.Fatalf("server saw %d requests", len(reqs))
	}
	r := reqs[0]
	if r.Method != "GET" || r.URL.RequestURI() != "/status?probe=1" || r.Host != fmt.Sprintf("%s:%d", host, srv.port) {
		t.Errorf("request line: %s %s host %s", r.Method, r.URL.RequestURI(), r.Host)
	}
	if got := r.Header.Get("User-Agent"); got != modtest.UserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	if got := r.Header.Get("Accept"); got != "*/*" {
		t.Errorf("Accept = %q", got)
	}
	for name := range r.Header {
		switch name {
		case "User-Agent", "Accept", "Connection":
		default:
			t.Errorf("unexpected request header %s: %q", name, r.Header[name])
		}
	}
	if r.ContentLength > 0 {
		t.Errorf("request carried a body of %d bytes", r.ContentLength)
	}
}

func TestHeadAndStatus(t *testing.T) {
	srv := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		switch r.URL.Path {
		case "/missing":
			w.WriteHeader(404)
		case "/broken":
			w.WriteHeader(503)
		default:
			w.Header().Set("Content-Length", "5000")
			if r.Method != nethttp.MethodHead {
				fmt.Fprint(w, strings.Repeat("y", 5000))
			}
		}
	})
	env := modtest.Env(names)
	target := protocol.Target{Host: host, Port: srv.port, Anchor: true}
	cases := []struct {
		name   string
		params string
		ok     bool
		class  protocol.ErrorClass
		status int
		body   int64
	}{
		{"head reads no body", `{"scheme":"http","method":"HEAD"}`, true, protocol.ErrNone, 200, 0},
		{"get reads the body", `{"scheme":"http"}`, true, protocol.ErrNone, 200, 5000},
		{"404 fails by default", `{"scheme":"http","path":"/missing"}`, false, protocol.ErrHTTPStatus, 404, 0},
		{"404 can be expected", `{"scheme":"http","path":"/missing","expect_status":[404]}`, true, protocol.ErrNone, 404, 0},
		{"503", `{"scheme":"http","path":"/broken"}`, false, protocol.ErrHTTPStatus, 503, 0},
		{"200 not in the expected list", `{"scheme":"http","expect_status":[204]}`, false, protocol.ErrHTTPStatus, 200, 5000},
	}
	for _, tc := range cases {
		res := run(t, Module{}, env, target, tc.params, 5*time.Second)
		if res.Success != tc.ok || res.ErrorClass != tc.class || res.HTTP.StatusCode != tc.status || res.HTTP.BodyBytes != tc.body {
			t.Errorf("%s: success=%v class=%q status=%d body=%d (%s)", tc.name, res.Success, res.ErrorClass,
				res.HTTP.StatusCode, res.HTTP.BodyBytes, res.ErrorDetail)
		}
		if res.HTTP.FailedPhase != "" {
			t.Errorf("%s: failed_phase=%q for a completed exchange", tc.name, res.HTTP.FailedPhase)
		}
	}
	if got := srv.requests()[0].Method; got != "HEAD" {
		t.Errorf("first request method = %s", got)
	}
}

func TestBodyCap(t *testing.T) {
	sizes := map[string]int{"/small": 100, "/exact": 4096, "/big": 300000, "/default": protocol.HTTPDefaultBodyBytes + 1}
	srv := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		_, _ = w.Write([]byte(strings.Repeat("z", sizes[r.URL.Path])))
	})
	env := modtest.Env(names)
	target := protocol.Target{Host: host, Port: srv.port, Anchor: true}
	cases := []struct {
		path      string
		cap       int
		wantBytes int64
		truncated bool
	}{
		{"/small", 4096, 100, false},
		{"/exact", 4096, 4096, false},
		{"/big", 4096, 4096, true},
		{"/big", 0, protocol.HTTPDefaultBodyBytes, true},
		{"/default", 0, protocol.HTTPDefaultBodyBytes, true},
		{"/big", protocol.HTTPMaxBodyBytes, 300000, false},
	}
	for _, tc := range cases {
		params := fmt.Sprintf(`{"scheme":"http","path":%q,"max_body_bytes":%d}`, tc.path, tc.cap)
		res := run(t, Module{}, env, target, params, 10*time.Second)
		if !res.Success || res.HTTP.BodyBytes != tc.wantBytes || res.HTTP.BodyTruncated != tc.truncated {
			t.Errorf("%s cap %d: success=%v body=%d truncated=%v (%s %s)", tc.path, tc.cap, res.Success,
				res.HTTP.BodyBytes, res.HTTP.BodyTruncated, res.ErrorClass, res.ErrorDetail)
		}
		// The traffic counter must not grow far beyond the cap.
		if limit := tc.wantBytes + 512<<10; res.BytesReceived > limit {
			t.Errorf("%s cap %d: received %d bytes on the wire", tc.path, tc.cap, res.BytesReceived)
		}
	}
}

func TestHTTPSVersions(t *testing.T) {
	ca := modtest.NewCA(t)
	cert := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host}})
	handler := func(w nethttp.ResponseWriter, r *nethttp.Request) { fmt.Fprint(w, r.Proto) }
	both := newServer(t, &stdtls.Config{Certificates: []stdtls.Certificate{cert}}, nil, handler)
	var h1 nethttp.Protocols
	h1.SetHTTP1(true)
	only1 := newServer(t, &stdtls.Config{Certificates: []stdtls.Certificate{cert}}, &h1, handler)
	var h2c nethttp.Protocols
	h2c.SetUnencryptedHTTP2(true)
	h2c.SetHTTP1(true)
	clear := newServer(t, nil, &h2c, handler)

	env := modtest.Env(names)
	m := Module{Roots: ca.Pool}
	cases := []struct {
		name    string
		srv     *server
		params  string
		ok      bool
		class   protocol.ErrorClass
		version string
		alpn    string
		phase   string
	}{
		{name: "negotiate picks h2", srv: both, params: `{}`, ok: true, version: "2", alpn: "h2"},
		{name: "forced 1.1", srv: both, params: `{"http_version":"1.1"}`, ok: true, version: "1.1"},
		{name: "forced 2", srv: both, params: `{"http_version":"2"}`, ok: true, version: "2", alpn: "h2"},
		{name: "negotiate against an http/1.1 server", srv: only1, params: `{}`, ok: true, version: "1.1"},
		{name: "forced 2 against an http/1.1 server", srv: only1, params: `{"http_version":"2"}`, class: protocol.ErrHTTPProtocol, phase: "tls"},
		{name: "h2c with prior knowledge", srv: clear, params: `{"scheme":"http","http_version":"2"}`, ok: true, version: "2"},
		{name: "plain http/1.1 on the same server", srv: clear, params: `{"scheme":"http","http_version":"1.1"}`, ok: true, version: "1.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, m, env, protocol.Target{Host: host, Port: tc.srv.port, Anchor: true}, tc.params, 5*time.Second)
			d := res.HTTP
			if res.Success != tc.ok || res.ErrorClass != tc.class {
				t.Fatalf("success=%v class=%q (%s) detail=%+v", res.Success, res.ErrorClass, res.ErrorDetail, d)
			}
			if tc.ok && (d.HTTPVersion != tc.version || d.StatusCode != 200) {
				t.Errorf("version=%q status=%d, want version %q", d.HTTPVersion, d.StatusCode, tc.version)
			}
			if tc.alpn != "" && d.ALPN != tc.alpn {
				t.Errorf("alpn=%q, want %q", d.ALPN, tc.alpn)
			}
			if d.FailedPhase != tc.phase {
				t.Errorf("failed_phase=%q, want %q", d.FailedPhase, tc.phase)
			}
			if tc.ok && tc.srv != clear {
				if d.TLSVersion != "TLS1.3" || !positive(d.TLSMs) {
					t.Errorf("tls_version=%q tls_ms=%v", d.TLSVersion, d.TLSMs)
				}
				if d.TTFBMs < d.TLSMs || d.TotalMs < d.TTFBMs {
					t.Errorf("timings out of order: %+v", d)
				}
			}
		})
	}
}

func TestRedirects(t *testing.T) {
	internal := modtest.Listen(t, nil) // must never be contacted
	var srv *server
	srv = newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		self := fmt.Sprintf("http://%s:%d", host, srv.port)
		switch r.URL.Path {
		case "/a":
			w.Header().Set("Set-Cookie", "track=1")
			nethttp.Redirect(w, r, "/b", nethttp.StatusFound)
		case "/b":
			nethttp.Redirect(w, r, self+"/c#fragment", nethttp.StatusMovedPermanently)
		case "/c":
			fmt.Fprint(w, "done")
		case "/loop":
			nethttp.Redirect(w, r, "/loop", nethttp.StatusTemporaryRedirect)
		case "/other-host":
			nethttp.Redirect(w, r, fmt.Sprintf("http://other.example.org:%d/c", srv.port), nethttp.StatusFound)
		case "/private-name":
			nethttp.Redirect(w, r, "http://private.example.org/", nethttp.StatusFound)
		case "/metadata":
			nethttp.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", nethttp.StatusFound)
		case "/metadata-name":
			nethttp.Redirect(w, r, "http://meta.example.org/latest/meta-data/", nethttp.StatusFound)
		case "/loopback-other-port":
			nethttp.Redirect(w, r, fmt.Sprintf("http://127.0.0.2:%d/", internal.Port()), nethttp.StatusFound)
		case "/mapped":
			nethttp.Redirect(w, r, fmt.Sprintf("http://[::ffff:10.0.0.1]:%d/", 80), nethttp.StatusFound)
		case "/decimal":
			nethttp.Redirect(w, r, "http://2130706433/", nethttp.StatusFound)
		case "/localhost":
			nethttp.Redirect(w, r, fmt.Sprintf("http://localhost:%d/", internal.Port()), nethttp.StatusFound)
		case "/bad-port":
			nethttp.Redirect(w, r, "http://other.example.org:22/", nethttp.StatusFound)
		case "/userinfo":
			nethttp.Redirect(w, r, fmt.Sprintf("http://user:pass@%s:%d/c", host, srv.port), nethttp.StatusFound)
		case "/ftp":
			w.Header().Set("Location", "ftp://web.example.org/file")
			w.WriteHeader(nethttp.StatusFound)
		case "/file":
			w.Header().Set("Location", "file:///etc/passwd")
			w.WriteHeader(nethttp.StatusFound)
		case "/gopher":
			w.Header().Set("Location", "gopher://127.0.0.1:6379/_FLUSHALL")
			w.WriteHeader(nethttp.StatusFound)
		case "/no-location":
			w.WriteHeader(nethttp.StatusFound)
		}
	})
	// Loopback is exempt for the test server itself, but 127.0.0.2 is on
	// the plan blocklist, like an internal service would be.
	env := modtest.Env(names)
	env.Guard.SetBlocklist([]string{"127.0.0.2"})
	anchor := protocol.Target{Host: host, Port: srv.port, Anchor: true}

	cases := []struct {
		name      string
		params    string
		ok        bool
		class     protocol.ErrorClass
		status    int
		redirects int
		phase     string
	}{
		{name: "two hops on the same host", params: `{"scheme":"http","path":"/a"}`, ok: true, status: 200, redirects: 2},
		{name: "limit of one", params: `{"scheme":"http","path":"/a","max_redirects":1}`, class: protocol.ErrTooManyRedirects, status: 301, redirects: 1},
		{name: "loop hits the default limit", params: `{"scheme":"http","path":"/loop"}`, class: protocol.ErrTooManyRedirects, status: 307, redirects: 3},
		{name: "loop hits the maximum", params: `{"scheme":"http","path":"/loop","max_redirects":5}`, class: protocol.ErrTooManyRedirects, status: 307, redirects: 5},
		{name: "redirects off: the 302 is the answer", params: `{"scheme":"http","path":"/a","max_redirects":-1}`, ok: true, status: 302},
		{name: "redirect without location is the answer", params: `{"scheme":"http","path":"/no-location"}`, ok: true, status: 302},
		{name: "other host refused by default", params: `{"scheme":"http","path":"/other-host"}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "other host allowed by parameter", params: `{"scheme":"http","path":"/other-host","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "name resolving to private space", params: `{"scheme":"http","path":"/private-name","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302, redirects: 1, phase: "dns"},
		{name: "metadata literal", params: `{"scheme":"http","path":"/metadata","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302, redirects: 1, phase: "dns"},
		{name: "name resolving to metadata", params: `{"scheme":"http","path":"/metadata-name","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302, redirects: 1, phase: "dns"},
		{name: "blocklisted loopback address", params: `{"scheme":"http","path":"/loopback-other-port","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "mapped private literal", params: `{"scheme":"http","path":"/mapped","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302, redirects: 1, phase: "dns"},
		{name: "decimal ip", params: `{"scheme":"http","path":"/decimal","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "localhost", params: `{"scheme":"http","path":"/localhost","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "port outside the list on another host", params: `{"scheme":"http","path":"/bad-port","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "credentials in the location", params: `{"scheme":"http","path":"/userinfo"}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "ftp", params: `{"scheme":"http","path":"/ftp","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "file", params: `{"scheme":"http","path":"/file","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
		{name: "gopher", params: `{"scheme":"http","path":"/gopher","same_host_redirects_only":false}`, class: protocol.ErrBlockedByPolicy, status: 302},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, Module{}, env, anchor, tc.params, 5*time.Second)
			d := res.HTTP
			if res.Success != tc.ok || res.ErrorClass != tc.class {
				t.Fatalf("success=%v class=%q (%s) detail=%+v", res.Success, res.ErrorClass, res.ErrorDetail, d)
			}
			if d.StatusCode != tc.status || d.Redirects != tc.redirects || d.FailedPhase != tc.phase {
				t.Errorf("status=%d redirects=%d phase=%q, want %d %d %q", d.StatusCode, d.Redirects, d.FailedPhase,
					tc.status, tc.redirects, tc.phase)
			}
			if !strings.HasPrefix(d.URL, "http://"+host) || strings.Contains(d.URL, "169.254") {
				t.Errorf("url=%q: the result must name the requested URL, not a redirect target", d.URL)
			}
		})
	}
	if n := internal.Accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached the internal service", n)
	}

	// No cookie set by one hop is sent on the next.
	for _, r := range srv.requests() {
		if c := r.Header.Get("Cookie"); c != "" {
			t.Errorf("request to %s carried a cookie: %q", r.URL.Path, c)
		}
		if a := r.Header.Get("Authorization"); a != "" {
			t.Errorf("request to %s carried credentials", r.URL.Path)
		}
	}
}

func TestFailedPhases(t *testing.T) {
	ca := modtest.NewCA(t)
	otherCA := modtest.NewCA(t)
	expired := ca.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(-24 * time.Hour)})
	wrongName := ca.Issue(t, modtest.CertOptions{CommonName: "elsewhere.example.org", DNSNames: []string{"elsewhere.example.org"}})
	untrusted := otherCA.Issue(t, modtest.CertOptions{CommonName: host, DNSNames: []string{host}})
	ok := func(w nethttp.ResponseWriter, r *nethttp.Request) { fmt.Fprint(w, "ok") }
	tlsServer := func(c stdtls.Certificate) int {
		return newServer(t, &stdtls.Config{Certificates: []stdtls.Certificate{c}}, nil, ok).port
	}
	plain := newServer(t, nil, nil, ok)

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	silent := modtest.Listen(t, func(c net.Conn) {
		<-release
		c.Close()
	})
	closing := modtest.Listen(t, func(c net.Conn) {
		buf := make([]byte, 4096)
		_, _ = c.Read(buf)
		c.Close()
	})
	garbage := modtest.Listen(t, func(c net.Conn) {
		buf := make([]byte, 4096)
		_, _ = c.Read(buf)
		_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
		_, _ = c.Read(buf)
		c.Close()
	})
	stalling := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("partial"))
		w.(nethttp.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	hugeHeaders := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) {
		for i := 0; i < 100; i++ {
			w.Header().Add(fmt.Sprintf("X-Pad-%d", i), strings.Repeat("h", 1024))
		}
		fmt.Fprint(w, "ok")
	})

	m := Module{Roots: ca.Pool}
	env := modtest.Env(names)
	cases := []struct {
		name    string
		target  protocol.Target
		params  string
		timeout time.Duration
		class   protocol.ErrorClass
		phase   string
	}{
		{name: "nxdomain", target: protocol.Target{Host: "missing.example.org"}, class: protocol.ErrDNSNXDomain, phase: "dns"},
		{name: "blocked at resolution", target: protocol.Target{Host: "private.example.org"}, class: protocol.ErrBlockedByPolicy, phase: "dns"},
		{name: "connection refused", target: protocol.Target{Host: host, Port: modtest.ClosedPort(t), Anchor: true},
			timeout: 10 * time.Second, class: protocol.ErrConnRefused, phase: "connect"},
		{name: "expired certificate", target: protocol.Target{Host: host, Port: tlsServer(expired), Anchor: true},
			class: protocol.ErrTLSCertExpired, phase: "tls"},
		{name: "certificate for another name", target: protocol.Target{Host: host, Port: tlsServer(wrongName), Anchor: true},
			class: protocol.ErrTLSHostname, phase: "tls"},
		{name: "untrusted issuer", target: protocol.Target{Host: host, Port: tlsServer(untrusted), Anchor: true},
			class: protocol.ErrTLSCertInvalid, phase: "tls"},
		{name: "https to a plain http server", target: protocol.Target{Host: host, Port: plain.port, Anchor: true},
			class: protocol.ErrTLSHandshake, phase: "tls"},
		{name: "tls handshake never answered", target: protocol.Target{Host: host, Port: silent.Port(), Anchor: true},
			timeout: 400 * time.Millisecond, class: protocol.ErrTimeout, phase: "tls"},
		{name: "request never answered", target: protocol.Target{Host: host, Port: silent.Port(), Anchor: true},
			params: `{"scheme":"http"}`, timeout: 400 * time.Millisecond, class: protocol.ErrTimeout, phase: "request"},
		{name: "peer closes without answering", target: protocol.Target{Host: host, Port: closing.Port(), Anchor: true},
			params: `{"scheme":"http"}`, class: protocol.ErrConnReset, phase: "request"},
		{name: "peer is not an http server", target: protocol.Target{Host: host, Port: garbage.Port(), Anchor: true},
			params: `{"scheme":"http"}`, class: protocol.ErrHTTPProtocol, phase: "response"},
		{name: "response headers too large", target: protocol.Target{Host: host, Port: hugeHeaders.port, Anchor: true},
			params: `{"scheme":"http"}`, class: protocol.ErrResponseTooLarge, phase: "response"},
		{name: "body stalls", target: protocol.Target{Host: host, Port: stalling.port, Anchor: true},
			params: `{"scheme":"http"}`, timeout: 500 * time.Millisecond, class: protocol.ErrTimeout, phase: "response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			timeout := tc.timeout
			if timeout == 0 {
				timeout = 5 * time.Second
			}
			started := time.Now()
			res := run(t, m, env, tc.target, tc.params, timeout)
			if res.Success || res.ErrorClass != tc.class || res.HTTP.FailedPhase != tc.phase {
				t.Fatalf("class=%q phase=%q (%s), want %q %q", res.ErrorClass, res.HTTP.FailedPhase, res.ErrorDetail, tc.class, tc.phase)
			}
			if elapsed := time.Since(started); elapsed > timeout+3*time.Second {
				t.Errorf("run took %v with a budget of %v", elapsed, timeout)
			}
			if tc.name == "body stalls" && res.HTTP.StatusCode != 200 {
				t.Errorf("status=%d: the headers had arrived", res.HTTP.StatusCode)
			}
		})
	}
	// A request is never sent to a server that failed verification.
	if n := len(plain.requests()); n != 0 {
		t.Errorf("the plain server received %d requests over a failed handshake", n)
	}
}

func TestProxyEnvironmentIsIgnored(t *testing.T) {
	proxy := modtest.Listen(t, nil)
	t.Setenv("HTTP_PROXY", fmt.Sprintf("http://127.0.0.1:%d", proxy.Port()))
	t.Setenv("HTTPS_PROXY", fmt.Sprintf("http://127.0.0.1:%d", proxy.Port()))
	t.Setenv("NO_PROXY", "")
	srv := newServer(t, nil, nil, func(w nethttp.ResponseWriter, r *nethttp.Request) { fmt.Fprint(w, "direct") })
	res := run(t, Module{}, modtest.Env(names), protocol.Target{Host: host, Port: srv.port, Anchor: true}, `{"scheme":"http"}`, 5*time.Second)
	if !res.Success {
		t.Fatalf("%+v", res)
	}
	if n := proxy.Accepted.Load(); n != 0 {
		t.Fatalf("the measurement went through the proxy from the environment (%d connections)", n)
	}
}

func TestCost(t *testing.T) {
	m := Module{}
	tgt := protocol.Target{Host: "example.org"}
	def := m.Cost(tgt, nil)
	if def.Bytes < protocol.HTTPDefaultBodyBytes || def.Packets <= 0 {
		t.Errorf("default cost = %+v", def)
	}
	big := m.Cost(tgt, json.RawMessage(`{"max_body_bytes":1048576}`))
	if big.Bytes <= def.Bytes || big.Bytes < protocol.HTTPMaxBodyBytes {
		t.Errorf("cost with 1 MiB cap = %+v, default %+v", big, def)
	}
	if bad := m.Cost(tgt, json.RawMessage(`{"method":"POST"}`)); bad.Bytes <= 0 {
		t.Errorf("cost of invalid params = %+v", bad)
	}
}
