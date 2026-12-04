package quic

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil/testpki"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

const testServerName = "h3.test.example"

type h3Server struct {
	port      int
	rootHits  atomic.Int64
	userAgent atomic.Value // string
	host      atomic.Value // string
}

func startH3(t *testing.T, cert tls.Certificate) *h3Server {
	t.Helper()
	s := &h3Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		s.rootHits.Add(1)
		s.userAgent.Store(r.UserAgent())
		s.host.Store(r.Host)
		_, _ = w.Write([]byte("hello"))
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 32<<10)
		for range 64 { // 2 MiB
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/error", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	mux.HandleFunc("/slowbody", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("start"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	})

	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http3.Server{
		TLSConfig: http3.ConfigureTLSConfig(&tls.Config{Certificates: []tls.Certificate{cert}}),
		Handler:   mux,
	}
	go func() { _ = srv.Serve(pc) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = pc.Close()
	})
	s.port = pc.LocalAddr().(*net.UDPAddr).Port
	return s
}

// startALPNServer accepts QUIC connections that offer the given ALPN and
// does nothing with them.
func startALPNServer(t *testing.T, cert tls.Certificate, alpn string) int {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr := &quicgo.Transport{Conn: pc}
	ln, err := tr.Listen(&tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{alpn}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if _, err := ln.Accept(ctx); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		_ = tr.Close()
		_ = pc.Close()
	})
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// startSink is a UDP socket that swallows everything and counts it.
func startSink(t *testing.T) (port int, datagrams *atomic.Int64) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	datagrams = &atomic.Int64{}
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				return
			}
			datagrams.Add(1)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port, datagrams
}

func loopbackEnv() *measure.Env {
	return &measure.Env{
		Guard: netguard.New(netguard.Options{AllowPrivate: []netip.Prefix{
			netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		}, AllowLoopback: true, TestAnchorAnyPort: true}),
		HasIPv4: true, HasIPv6: true, UserAgent: "NetPulse-Agent/test (+https://example.org/about)", Now: time.Now,
	}
}

func strictEnv() *measure.Env {
	return &measure.Env{Guard: netguard.New(netguard.Options{}), HasIPv4: true, HasIPv6: true, Now: time.Now}
}

func target(port int) protocol.Target {
	return protocol.Target{ID: "q1", Host: "127.0.0.1", Port: port, Anchor: true}
}

func run(t *testing.T, m *Module, env *measure.Env, tg protocol.Target, p protocol.QUICParams, timeout time.Duration) protocol.Result {
	t.Helper()
	raw, _ := json.Marshal(p)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := m.Run(ctx, env, measure.Request{Target: tg, Params: raw, Timeout: timeout})
	if res.QUIC == nil {
		t.Fatal("result without QUIC detail")
	}
	if res.Success != (res.ErrorClass == protocol.ErrNone) {
		t.Fatalf("success=%v with class %q", res.Success, res.ErrorClass)
	}
	if len(res.ErrorDetail) > 200 {
		t.Fatalf("error detail has %d characters", len(res.ErrorDetail))
	}
	return res
}

func TestHandshakeOnly(t *testing.T) {
	pki := testpki.New(t, testServerName)
	srv := startH3(t, pki.Valid)
	res := run(t, &Module{rootCAs: pki.Pool}, loopbackEnv(), target(srv.port), protocol.QUICParams{}, 5*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	d := res.QUIC
	if d.Port != srv.port || d.QUICVersion != "v1" || d.ALPN != "h3" || d.HandshakeMs <= 0 {
		t.Errorf("detail %+v", d)
	}
	if d.H3Status != 0 || d.H3TTFBMs != 0 || d.H3TotalMs != 0 {
		t.Errorf("HTTP/3 fields set without a request: %+v", d)
	}
	if res.IPVersion != 4 || res.ResolvedIP != "127.0.0.1" {
		t.Errorf("ip version %d resolved %q", res.IPVersion, res.ResolvedIP)
	}
	// The first flight alone is a padded datagram of at least 1200 bytes.
	if res.BytesSent < 1200 || res.BytesReceived < 1200 {
		t.Errorf("bytes sent %d received %d", res.BytesSent, res.BytesReceived)
	}
	if srv.rootHits.Load() != 0 {
		t.Error("a request was sent although h3_path is empty")
	}
}

func TestHTTP3Get(t *testing.T) {
	pki := testpki.New(t, testServerName)
	srv := startH3(t, pki.Valid)
	m := &Module{rootCAs: pki.Pool}
	env := loopbackEnv()

	t.Run("200", func(t *testing.T) {
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/", ServerName: testServerName}, 5*time.Second)
		if !res.Success {
			t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
		}
		d := res.QUIC
		if d.H3Status != 200 || d.H3TTFBMs < 0 || d.H3TotalMs < d.H3TTFBMs {
			t.Errorf("detail %+v", d)
		}
		if ua := srv.userAgent.Load(); ua != env.UserAgent {
			t.Errorf("user agent %q", ua)
		}
		if host := srv.host.Load().(string); !strings.HasPrefix(host, testServerName+":") {
			t.Errorf("request host %q, want the server name", host)
		}
	})

	t.Run("ip target without server name", func(t *testing.T) {
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/"}, 5*time.Second)
		if !res.Success || res.QUIC.H3Status != 200 {
			t.Fatalf("status %d (%s %s)", res.QUIC.H3Status, res.ErrorClass, res.ErrorDetail)
		}
	})

	for path, status := range map[string]int{"/missing": 404, "/error": 503} {
		t.Run(path, func(t *testing.T) {
			res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: path}, 5*time.Second)
			if res.ErrorClass != protocol.ErrHTTPStatus || res.QUIC.H3Status != status {
				t.Fatalf("class %q status %d (%s)", res.ErrorClass, res.QUIC.H3Status, res.ErrorDetail)
			}
			if res.QUIC.HandshakeMs <= 0 || res.QUIC.QUICVersion == "" {
				t.Errorf("handshake data missing on an HTTP error: %+v", res.QUIC)
			}
		})
	}

	t.Run("redirect is not followed", func(t *testing.T) {
		before := srv.rootHits.Load()
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/redirect"}, 5*time.Second)
		if !res.Success || res.QUIC.H3Status != 302 {
			t.Fatalf("status %d (%s %s)", res.QUIC.H3Status, res.ErrorClass, res.ErrorDetail)
		}
		if srv.rootHits.Load() != before {
			t.Error("the redirect target was requested")
		}
	})

	t.Run("large body is cut off", func(t *testing.T) {
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/big?x=1"}, 5*time.Second)
		if !res.Success || res.QUIC.H3Status != 200 {
			t.Fatalf("status %d (%s %s)", res.QUIC.H3Status, res.ErrorClass, res.ErrorDetail)
		}
		// 2 MiB are on offer; flow control and the 64 KiB read limit keep
		// what actually crosses the wire far below that.
		if res.BytesReceived < maxBodyBytes || res.BytesReceived > 512<<10 {
			t.Errorf("received %d bytes", res.BytesReceived)
		}
	})

	t.Run("no response", func(t *testing.T) {
		start := time.Now()
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/slow"}, 700*time.Millisecond)
		if res.ErrorClass != protocol.ErrTimeout {
			t.Fatalf("class %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
		}
		if res.QUIC.HandshakeMs <= 0 {
			t.Error("handshake time lost on a request timeout")
		}
		if time.Since(start) > 3*time.Second {
			t.Errorf("deadline not honored: %v", time.Since(start))
		}
	})

	t.Run("body stalls", func(t *testing.T) {
		res := run(t, m, env, target(srv.port), protocol.QUICParams{H3Path: "/slowbody"}, 700*time.Millisecond)
		if res.ErrorClass != protocol.ErrTimeout || res.QUIC.H3Status != 200 || res.QUIC.H3TotalMs < 500 {
			t.Fatalf("class %q status %d total %v ms (%s)", res.ErrorClass, res.QUIC.H3Status, res.QUIC.H3TotalMs, res.ErrorDetail)
		}
	})
}

func TestTLSErrors(t *testing.T) {
	pki := testpki.New(t, testServerName)
	other := testpki.New(t, testServerName)
	srv := startH3(t, pki.Valid)
	expired := startH3(t, pki.Expired)
	doqOnly := startALPNServer(t, pki.Valid, "doq")
	env := loopbackEnv()

	cases := []struct {
		name   string
		module *Module
		port   int
		params protocol.QUICParams
		want   protocol.ErrorClass
	}{
		{"wrong server name", &Module{rootCAs: pki.Pool}, srv.port, protocol.QUICParams{ServerName: "other.example.net", H3Path: "/"}, protocol.ErrTLSHostname},
		{"unknown root", &Module{rootCAs: other.Pool}, srv.port, protocol.QUICParams{H3Path: "/"}, protocol.ErrTLSCertInvalid},
		{"system roots", &Module{}, srv.port, protocol.QUICParams{H3Path: "/"}, protocol.ErrTLSCertInvalid},
		{"expired certificate", &Module{rootCAs: pki.Pool}, expired.port, protocol.QUICParams{H3Path: "/"}, protocol.ErrTLSCertExpired},
		{"no common alpn", &Module{rootCAs: pki.Pool}, doqOnly, protocol.QUICParams{}, protocol.ErrTLSHandshake},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, tc.module, env, target(tc.port), tc.params, 5*time.Second)
			if res.ErrorClass != tc.want {
				t.Fatalf("class %q (%s), want %q", res.ErrorClass, res.ErrorDetail, tc.want)
			}
			if res.QUIC.H3Status != 0 {
				t.Error("a request went out over an unverified connection")
			}
		})
	}
	if srv.rootHits.Load() != 0 || expired.rootHits.Load() != 0 {
		t.Error("the server saw a request despite the failed verification")
	}
}

func TestHandshakeTimeout(t *testing.T) {
	port, datagrams := startSink(t)
	start := time.Now()
	res := run(t, &Module{}, loopbackEnv(), target(port), protocol.QUICParams{}, 600*time.Millisecond)
	if res.ErrorClass != protocol.ErrTimeout {
		t.Fatalf("class %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("deadline not honored: %v", time.Since(start))
	}
	if datagrams.Load() == 0 || res.BytesSent < 1200 {
		t.Errorf("sink saw %d datagrams, result says %d bytes sent", datagrams.Load(), res.BytesSent)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start = time.Now()
	res = (&Module{}).Run(ctx, loopbackEnv(), measure.Request{Target: target(port), Timeout: 30 * time.Second})
	if res.Success || time.Since(start) > 3*time.Second {
		t.Errorf("cancel not honored: success=%v after %v", res.Success, time.Since(start))
	}
}

func TestClosedPort(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	pc.Close()
	start := time.Now()
	res := run(t, &Module{}, loopbackEnv(), target(port), protocol.QUICParams{}, 2*time.Second)
	// ICMP port unreachable normally ends the attempt at once.
	if res.ErrorClass != protocol.ErrConnRefused && res.ErrorClass != protocol.ErrTimeout {
		t.Fatalf("class %q (%s), want connection_refused or timeout", res.ErrorClass, res.ErrorDetail)
	}
	t.Logf("closed port: %s after %v", res.ErrorClass, time.Since(start).Round(time.Millisecond))
}

func TestBlockedDestinations(t *testing.T) {
	port, datagrams := startSink(t)
	cases := []protocol.Target{
		{Host: "127.0.0.1", Port: port, Anchor: true},
		{Host: "10.1.2.3"},
		{Host: "172.16.0.1", Port: 443},
		{Host: "192.168.0.1", Port: 853},
		{Host: "169.254.169.254"},
		{Host: "fd00::1"},
		{Host: "::1", Port: port, Anchor: true},
		{Host: "::ffff:192.168.0.1"},
		{Host: "64:ff9b::a00:1"},
		{Host: "gateway.lan"},
		{Host: "localhost", Port: port, Anchor: true},
	}
	for _, tc := range cases {
		t.Run(tc.Host, func(t *testing.T) {
			res := run(t, &Module{}, strictEnv(), tc, protocol.QUICParams{H3Path: "/"}, time.Second)
			if tc.Port == 853 {
				res = run(t, &Module{}, strictEnv(), tc, protocol.QUICParams{}, time.Second)
			}
			if res.ErrorClass != protocol.ErrBlockedByPolicy {
				t.Fatalf("class %q (%s), want blocked_by_policy", res.ErrorClass, res.ErrorDetail)
			}
			if res.BytesSent != 0 || res.BytesReceived != 0 {
				t.Errorf("bytes sent %d received %d", res.BytesSent, res.BytesReceived)
			}
		})
	}
	if n := datagrams.Load(); n != 0 {
		t.Errorf("%d datagrams reached the socket", n)
	}
}

func TestValidate(t *testing.T) {
	m := &Module{}
	valid := []struct {
		name   string
		target protocol.Target
		params string
		alpn   string
	}{
		{"defaults", protocol.Target{Host: "cloudflare.com"}, ``, "h3"},
		{"port 443", protocol.Target{Host: "cloudflare.com", Port: 443}, `{"h3_path":"/cdn-cgi/trace"}`, "h3"},
		{"path with query", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/a/b.txt?x=1&y=%20"}`, "h3"},
		{"doq port", protocol.Target{Host: "dns.adguard-dns.com", Port: 853}, `{}`, "doq"},
		{"server name for an ip", protocol.Target{Host: "1.1.1.1", Port: 443}, `{"server_name":"one.one.one.one"}`, "h3"},
		{"anchor port", protocol.Target{Host: "198.51.100.7", Port: 4433, Anchor: true}, `{"h3_path":"/"}`, "h3"},
		{"ipv6", protocol.Target{Host: "2606:4700::6810:84e5", IPVersion: 6}, `{}`, "h3"},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err != nil {
				t.Fatalf("rejected: %v", err)
			}
			c, _ := parse(tc.target, []byte(tc.params))
			if c.alpn != tc.alpn {
				t.Errorf("alpn %q, want %q", c.alpn, tc.alpn)
			}
			if cost := m.Cost(tc.target, json.RawMessage(tc.params)); cost.Bytes <= 0 || cost.Packets <= 0 {
				t.Errorf("cost %+v", cost)
			}
		})
	}
	invalid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"unknown field", protocol.Target{Host: "cloudflare.com"}, `{"alpn":"h3-29"}`},
		{"insecure flag", protocol.Target{Host: "cloudflare.com"}, `{"insecure_skip_verify":true}`},
		{"wrong type", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":1}`},
		{"port not allowed", protocol.Target{Host: "cloudflare.com", Port: 8443}, `{}`},
		{"port 53", protocol.Target{Host: "cloudflare.com", Port: 53}, `{}`},
		{"port out of range", protocol.Target{Host: "cloudflare.com", Port: 99999, Anchor: true}, `{}`},
		{"h3 path on doq port", protocol.Target{Host: "dns.adguard-dns.com", Port: 853}, `{"h3_path":"/"}`},
		{"relative path", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"index.html"}`},
		{"absolute url", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"https://example.org/"}`},
		{"scheme relative", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"//example.org/"}`},
		{"space in path", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/a b"}`},
		{"newline in path", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/a\r\nHost: x"}`},
		{"fragment", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/a#b"}`},
		{"non-ascii path", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/ä"}`},
		{"path too long", protocol.Target{Host: "cloudflare.com"}, `{"h3_path":"/` + strings.Repeat("a", 1100) + `"}`},
		{"server name is an ip", protocol.Target{Host: "1.1.1.1"}, `{"server_name":"1.1.1.1"}`},
		{"server name with slash", protocol.Target{Host: "1.1.1.1"}, `{"server_name":"a/b"}`},
		{"empty host", protocol.Target{}, `{}`},
		{"host with port", protocol.Target{Host: "cloudflare.com:443"}, `{}`},
		{"ip version", protocol.Target{Host: "cloudflare.com", IPVersion: 3}, `{}`},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err == nil {
				t.Fatal("accepted")
			}
			res := m.Run(context.Background(), strictEnv(), measure.Request{Target: tc.target, Params: json.RawMessage(tc.params), Timeout: time.Second})
			if res.ErrorClass != protocol.ErrInvalidParams || res.QUIC == nil || res.BytesSent != 0 {
				t.Errorf("run: class %q, bytes sent %d", res.ErrorClass, res.BytesSent)
			}
		})
	}
}

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeQUIC)
	if !ok || m.Type() != protocol.TypeQUIC {
		t.Fatal("quic module is not registered")
	}
	if ok, reason := m.Available(context.Background(), loopbackEnv()); !ok || reason != "" {
		t.Errorf("available=%v reason=%q", ok, reason)
	}
}

// TestInternet runs against a public HTTP/3 server. Only with
// NETPULSE_TEST_INTERNET=1.
func TestInternet(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run")
	}
	env := strictEnv()
	env.UserAgent = "NetPulse-Agent/test"
	for _, p := range []protocol.QUICParams{{}, {H3Path: "/cdn-cgi/trace"}} {
		res := run(t, &Module{}, env, protocol.Target{Host: "cloudflare.com", Port: 443, IPVersion: 4}, p, 15*time.Second)
		d := res.QUIC
		t.Logf("cloudflare.com:443 path=%q (%s): success=%v class=%q handshake %.1f ms, version %s, alpn %s, status %d, ttfb %.1f ms, total %.1f ms, sent %d B, received %d B",
			p.H3Path, res.ResolvedIP, res.Success, res.ErrorClass, d.HandshakeMs, d.QUICVersion, d.ALPN, d.H3Status, d.H3TTFBMs, d.H3TotalMs, res.BytesSent, res.BytesReceived)
		if !res.Success {
			t.Errorf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
		}
	}
}
