package http

import (
	"bufio"
	"context"
	"encoding/json"
	"math"
	"net"
	nethttp "net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Fuzz tests of the HTTP module: the params of a plan, the Location of a
// redirect and the raw bytes a server answers with. go test runs the seeds
// only; .github/workflows/fuzz.yml runs the fuzzers on a schedule.

func FuzzDecodeParams(f *testing.F) {
	for _, p := range []string{``, `{}`, `{"scheme":"http","path":"/","method":"HEAD"}`, `{"path":"/a b"}`, `{"path":"//evil.example/"}`,
		`{"path":"/x?y=1&z=%41#frag"}`, `{"path":"/ä"}`, `{"max_redirects":-1,"max_body_bytes":1048576,"expect_status":[200,301]}`,
		`{"http_version":"3"}`, `{"scheme":"ftp"}`, `{"method":"POST"}`, `{"same_host_redirects_only":false,"http_version":"2"}`, `{"path":"/@evil.example"}`,
		`{"path":"/..%2f..%2fetc"}`, `{"extra":1}`} {
		f.Add([]byte(p), "www.example.org", 443, false)
	}
	f.Add([]byte(`{}`), "2001:db8::1", 8443, false)
	f.Add([]byte(`{}`), "anchor.example.org", 9000, true)
	f.Fuzz(func(t *testing.T, raw []byte, host string, port int, anchor bool) {
		target := protocol.Target{ID: "tg", Host: host, Port: port, Anchor: anchor}
		c, err := decode(target, json.RawMessage(raw))
		if (err == nil) != (Module{}.Validate(target, json.RawMessage(raw)) == nil) {
			t.Fatal("decode and Validate disagree")
		}
		if err != nil {
			return
		}
		switch {
		case c.scheme != "http" && c.scheme != "https":
			t.Fatalf("scheme %q", c.scheme)
		case c.method != nethttp.MethodGet && c.method != nethttp.MethodHead:
			t.Fatalf("method %q", c.method)
		case c.maxRedirects < 0 || c.maxRedirects > protocol.HTTPMaxRedirects:
			t.Fatalf("redirects %d", c.maxRedirects)
		case c.maxBody < 1 || c.maxBody > protocol.HTTPMaxBodyBytes:
			t.Fatalf("body limit %d", c.maxBody)
		case !anchor && !slices.Contains(protocol.AllowedPorts[protocol.TypeHTTP], c.port):
			t.Fatalf("port %d", c.port)
		}
		// The first URL keeps the target as its host: nothing in the path
		// can move the request to another authority.
		th := hostOnly(host)
		first := &url.URL{Scheme: c.scheme, Host: hostPort(th, c.port, c.scheme), Path: c.path.Path, RawPath: c.path.RawPath, RawQuery: c.path.RawQuery}
		back, err := url.Parse(first.String())
		if err != nil {
			return // an invalid target host fails at run time, not here
		}
		if back.Host != first.Host || back.User != nil || back.Fragment != "" {
			t.Fatalf("path %q turns %q into %q", c.path.String(), first.Host, back.Host)
		}
		if strings.ContainsAny(first.RequestURI(), " \r\n\t#") {
			t.Fatalf("request URI %q", first.RequestURI())
		}
	})
}

func FuzzNextHop(f *testing.F) {
	for _, l := range []string{"/next", "https://web.example.org/x", "http://other.example.org/", "//other.example.org:8080/p",
		"https://user:pw@web.example.org/", "ftp://web.example.org/", "http://127.0.0.1/", "http://[::1]:80/", "http://web.example.org:22/",
		"http://WEB.EXAMPLE.ORG./", "http://web.example.org:0/", "http://0x7f.1/", "javascript:alert(1)", "http://web.example.org#frag",
		"http://meta.example.org/", "http://localhost/", "\x00", "http://web.example.org:99999999999999999999/", "http://Kexample.org/"} {
		f.Add(l, true, false)
		f.Add(l, false, true)
	}
	env := modtest.Env(names)
	f.Fuzz(func(t *testing.T, location string, sameHost, anchor bool) {
		cfg := config{scheme: "http", sameHost: sameHost}
		first, _ := url.Parse("http://" + host + ":8080/start")
		cur := hop{url: first, host: host, port: 8080, anchor: anchor}
		next, class, why := nextHop(env, cfg, cur, host, anchor, location)
		if class != protocol.ErrNone {
			if why == "" {
				t.Fatal("refusal without reason")
			}
			return
		}
		u := next.url
		switch {
		case u.Scheme != "http" && u.Scheme != "https":
			t.Fatalf("scheme %q followed", u.Scheme)
		case u.User != nil:
			t.Fatal("credentials followed")
		case u.Fragment != "" || u.RawFragment != "":
			t.Fatal("fragment kept")
		case next.host == "" || env.Guard.CheckHost(next.host) != nil:
			t.Fatalf("host %q followed", next.host)
		case sameHost && next.host != host:
			t.Fatalf("redirect to %q followed although only the same host is allowed", next.host)
		case next.anchor && (!anchor || next.host != host):
			t.Fatal("redirect target became an anchor")
		case env.Guard.CheckPort(protocol.TypeHTTP, next.port, next.anchor) != nil:
			t.Fatalf("port %d followed", next.port)
		}
		if p := u.Port(); p != "" && p != strconv.Itoa(next.port) {
			if n, err := strconv.Atoi(p); err != nil || n != next.port {
				t.Fatalf("URL port %q, hop port %d", p, next.port)
			}
		}
	})
}

// FuzzResponse lets a loopback server answer every request with the fuzzed
// bytes and runs the module against it. Whatever the server sends, the
// result stays within the bounds the controller accepts, the body read
// stays within the limit, and no more requests are made than redirects
// allow.
func FuzzResponse(f *testing.F) {
	for _, r := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhello",
		"HTTP/1.1 301 Moved\r\nLocation: /next\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 302 Found\r\nLocation: http://other.example.org/\r\n\r\n",
		"HTTP/1.1 302 Found\r\nLocation: http://meta.example.org/\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\nFFFFFFFFFFFFFFFF\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 99999999999\r\n\r\nshort",
		"HTTP/1.0 204 No Content\r\n\r\n",
		"HTTP/1.1 999 Weird\r\n\r\n",
		"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
		"HTTP/2.0 200 OK\r\n\r\n",
		"garbage\r\n\r\n",
		"",
		"HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\nContent-Length: 4\r\n\r\n\x1f\x8b\x08\x00",
		"HTTP/1.1 308 Permanent\r\nLocation: http://web.example.org:22/\r\n\r\n",
	} {
		f.Add([]byte(r), `{"scheme":"http","max_body_bytes":4096}`)
	}
	f.Add([]byte("HTTP/1.1 301 Moved\r\nLocation: /again\r\n\r\n"), `{"scheme":"http","max_redirects":2}`)
	f.Add([]byte("HTTP/1.1 200 OK\r\n\r\n"+strings.Repeat("x", 9000)), `{"scheme":"http","method":"HEAD","max_body_bytes":100}`)

	f.Fuzz(func(t *testing.T, answer []byte, params string) {
		if len(answer) > 64<<10 {
			return
		}
		ln := modtest.Listen(t, func(c net.Conn) {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			// Read the request head, then answer and close.
			br := bufio.NewReader(c)
			for {
				line, err := br.ReadString('\n')
				if err != nil || line == "\r\n" || line == "\n" {
					break
				}
			}
			_, _ = c.Write(answer)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		target := protocol.Target{ID: "tg", Host: host, Port: ln.Port(), Anchor: true}
		res := Module{}.Run(ctx, modtest.Env(names), measure.Request{Target: target, Params: json.RawMessage(params), Timeout: 3 * time.Second})
		h := res.HTTP
		if h == nil {
			t.Fatal("result without HTTP detail")
		}
		cfg, derr := decode(target, json.RawMessage(params))
		if derr != nil {
			if res.Success {
				t.Fatal("invalid params measured")
			}
			return
		}
		for _, v := range []float64{h.DNSMs, h.ConnectMs, h.TLSMs, h.TTFBMs, h.TotalMs, res.DurationMs} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e9 {
				t.Fatalf("duration %v", v)
			}
		}
		switch {
		case h.StatusCode < 0 || h.StatusCode > 999:
			t.Fatalf("status %d", h.StatusCode)
		case h.BodyBytes < 0 || h.BodyBytes > cfg.maxBody:
			t.Fatalf("body %d bytes read with limit %d", h.BodyBytes, cfg.maxBody)
		case h.Redirects < 0 || h.Redirects > cfg.maxRedirects:
			t.Fatalf("%d redirects with limit %d", h.Redirects, cfg.maxRedirects)
		case int(ln.Accepted.Load()) > 2*(cfg.maxRedirects+1):
			t.Fatalf("%d connections for at most %d requests", ln.Accepted.Load(), cfg.maxRedirects+1)
		case res.Success && res.ErrorClass != "":
			t.Fatalf("success with error class %s", res.ErrorClass)
		case !res.Success && res.ErrorClass == "":
			t.Fatal("failure without error class")
		case len(res.ErrorDetail) > 400:
			t.Fatalf("error detail of %d bytes", len(res.ErrorDetail))
		}
		if res.Success && !statusExpected(cfg.expect, h.StatusCode) {
			t.Fatalf("status %d counted as success", h.StatusCode)
		}
	})
}
