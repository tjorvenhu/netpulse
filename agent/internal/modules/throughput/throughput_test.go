package throughput

import (
	"context"
	stdtls "crypto/tls"
	"encoding/json"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

const host = "speed.example.org"

var names = map[string][]string{
	host:                  {"127.0.0.1"},
	"other.example.org":   {"127.0.0.1"},
	"private.example.org": {"10.0.0.1"},
}

// gate is a measure.ThroughputGate that admits with a fixed cap and records
// what the module reports.
type gate struct {
	mu         sync.Mutex
	cap        int64
	refuse     string
	admitted   int
	done       int
	used       int64
	failed     bool
	retryAfter time.Duration
	hosts      []string
}

func (g *gate) Admit(h string, want int64) (measure.ThroughputAdmission, protocol.ErrorClass, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hosts = append(g.hosts, h)
	if g.refuse != "" {
		return measure.ThroughputAdmission{}, protocol.ErrLocalLimit, g.refuse
	}
	g.admitted++
	return measure.ThroughputAdmission{MaxBytes: min(want, g.cap), Token: "test-token"}, protocol.ErrNone, ""
}

func (g *gate) Done(used int64, failed bool, retryAfter time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.done++
	g.used, g.failed, g.retryAfter = used, failed, retryAfter
}

// endpoint is a test double of the throughput role of netpulse-server.
type endpoint struct {
	mu       sync.Mutex
	paths    []string
	auth     []string
	uploaded int64
	// Behaviour switches.
	noMarker   bool
	wrongNonce bool
	busy       bool
	slow       time.Duration // pause between 64 KiB chunks of a download
	short      bool          // end a download after half the bytes
}

func (e *endpoint) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	e.mu.Lock()
	e.paths = append(e.paths, r.URL.Path)
	e.auth = append(e.auth, r.Header.Get("Authorization"))
	noMarker, wrongNonce, busy, slow, short := e.noMarker, e.wrongNonce, e.busy, e.slow, e.short
	e.mu.Unlock()
	if !noMarker {
		w.Header().Set(protocol.HeaderThroughput, protocol.ThroughputMarker)
	}
	nonce := r.Header.Get(protocol.HeaderThroughputNonce)
	if wrongNonce {
		nonce = "AAAAAAAAAAAAAAAAAAAAAAAA"
	}
	w.Header().Set(protocol.HeaderThroughputNonce, nonce)
	if busy {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(nethttp.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case protocol.ThroughputPathHello:
		w.WriteHeader(nethttp.StatusNoContent)
	case protocol.ThroughputPathDownload:
		n, err := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
		if err != nil || n < 1 || n > protocol.ThroughputMaxBytes {
			w.WriteHeader(nethttp.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(nethttp.StatusOK)
		chunk := make([]byte, 64<<10)
		limit := n
		if short {
			limit = n / 2
		}
		for sent := int64(0); sent < limit; {
			k := min(int64(len(chunk)), limit-sent)
			if _, err := w.Write(chunk[:k]); err != nil {
				return
			}
			sent += k
			if slow > 0 {
				w.(nethttp.Flusher).Flush()
				select {
				case <-time.After(slow):
				case <-r.Context().Done():
					return
				}
			}
		}
		if short {
			// Close the connection mid-body.
			if hj, ok := w.(nethttp.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					c.Close()
				}
			} else {
				panic(nethttp.ErrAbortHandler)
			}
		}
	case protocol.ThroughputPathUpload:
		n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, protocol.ThroughputMaxBytes))
		e.mu.Lock()
		e.uploaded += n
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.ThroughputUploadAnswer{Bytes: n})
	default:
		w.WriteHeader(nethttp.StatusNotFound)
	}
}

func (e *endpoint) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.paths...)
}

type fixture struct {
	srv  *httptest.Server
	ep   *endpoint
	port int
	m    Module
}

// start runs the endpoint over TLS with a certificate for certHost. h1only
// switches HTTP/2 off.
func start(t *testing.T, ep *endpoint, certHost string, h1only bool) *fixture {
	t.Helper()
	ca := modtest.NewCA(t)
	cert := ca.Issue(t, modtest.CertOptions{CommonName: certHost, DNSNames: []string{certHost}})
	srv := httptest.NewUnstartedServer(ep)
	srv.TLS = &stdtls.Config{Certificates: []stdtls.Certificate{cert}}
	if h1only {
		var p nethttp.Protocols
		p.SetHTTP1(true)
		srv.Config.Protocols = &p
	} else {
		srv.EnableHTTP2 = true
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return &fixture{srv: srv, ep: ep, port: srv.Listener.Addr().(*net.TCPAddr).Port, m: Module{Roots: ca.Pool}}
}

func (f *fixture) target() protocol.Target {
	return protocol.Target{ID: "t1", Host: host, Port: f.port, Category: "throughput", Anchor: true}
}

func run(t *testing.T, m Module, env *measure.Env, target protocol.Target, params string) protocol.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := m.Validate(target, json.RawMessage(params)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	return m.Run(ctx, env, measure.Request{Target: target, Params: json.RawMessage(params), Timeout: 20 * time.Second})
}

func TestTransfers(t *testing.T) {
	cases := []struct {
		name      string
		params    string
		h1only    bool
		cap       int64
		version   string
		streams   int
		limitedBy string
		slow      time.Duration
	}{
		{name: "download over HTTP/2", params: `{"direction":"download","max_bytes":2097152}`, cap: 1 << 30, version: "2", streams: 1, limitedBy: "bytes"},
		{name: "download over HTTP/1.1, two streams", params: `{"direction":"download","max_bytes":2097152,"streams":2,"http_version":"1.1"}`, h1only: true, cap: 1 << 30, version: "1.1", streams: 2, limitedBy: "bytes"},
		{name: "upload over HTTP/2", params: `{"direction":"upload","max_bytes":1048576}`, cap: 1 << 30, version: "2", streams: 1, limitedBy: "bytes"},
		{name: "upload over HTTP/1.1, four streams", params: `{"direction":"upload","max_bytes":1048576,"streams":4}`, h1only: true, cap: 1 << 30, version: "1.1", streams: 4, limitedBy: "bytes"},
		{name: "the gate lowers the cap", params: `{"direction":"download","max_bytes":209715200}`, cap: 1 << 20, version: "2", streams: 1, limitedBy: "bytes"},
		{name: "time cap ends a slow download", params: `{"direction":"download","max_bytes":104857600,"duration_sec":1}`, cap: 1 << 30, version: "2", streams: 1, limitedBy: "time", slow: 50 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ep := &endpoint{slow: c.slow}
			f := start(t, ep, host, c.h1only)
			g := &gate{cap: c.cap}
			env := modtest.Env(names)
			env.Throughput = g
			began := time.Now()
			r := run(t, f.m, env, f.target(), c.params)
			if !r.Success {
				t.Fatalf("result = %+v %+v", r, r.Throughput)
			}
			d := r.Throughput
			if d == nil || d.HTTPVersion != c.version || d.Streams != c.streams || d.LimitedBy != c.limitedBy || d.Bytes <= 0 || d.Mbps <= 0 || d.TransferMs <= 0 {
				t.Fatalf("detail = %+v", d)
			}
			var p protocol.ThroughputParams
			_ = json.Unmarshal([]byte(c.params), &p)
			if limit := min(p.MaxBytes, c.cap); c.limitedBy == "bytes" && d.Bytes != limit/int64(c.streams)*int64(c.streams) {
				t.Errorf("bytes = %d, want %d", d.Bytes, limit)
			}
			if c.limitedBy == "time" && time.Since(began) > 5*time.Second {
				t.Errorf("the time cap of 1 s took %s", time.Since(began))
			}
			if r.BytesSent+r.BytesReceived < d.Bytes || r.ResolvedIP != "127.0.0.1" || r.IPVersion != 4 {
				t.Errorf("accounting: sent %d received %d payload %d, ip %s", r.BytesSent, r.BytesReceived, d.Bytes, r.ResolvedIP)
			}
			if g.admitted != 1 || g.done != 1 || g.failed || g.used != r.BytesSent+r.BytesReceived {
				t.Errorf("gate: admitted %d done %d failed %v used %d", g.admitted, g.done, g.failed, g.used)
			}
			paths := ep.seen()
			hellos := strings.Count(strings.Join(paths, " "), protocol.ThroughputPathHello)
			if hellos != c.streams || len(paths) != 2*c.streams {
				t.Errorf("requests = %v, want one hello and one transfer per stream", paths)
			}
			for _, a := range ep.auth {
				if a != "Bearer test-token" {
					t.Errorf("Authorization = %q", a)
				}
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	cases := []struct {
		name       string
		ep         *endpoint
		certHost   string
		gate       *gate
		strict     bool
		target     func(protocol.Target) protocol.Target
		class      protocol.ErrorClass
		phase      string
		requests   int
		retryAfter time.Duration
		failed     bool
	}{
		{name: "far end without marker", ep: &endpoint{noMarker: true}, certHost: host, gate: &gate{cap: 1 << 20}, class: protocol.ErrBlockedByPolicy, phase: "hello", requests: 1, failed: true},
		{name: "far end with a wrong nonce", ep: &endpoint{wrongNonce: true}, certHost: host, gate: &gate{cap: 1 << 20}, class: protocol.ErrBlockedByPolicy, phase: "hello", requests: 1, failed: true},
		{name: "endpoint busy", ep: &endpoint{busy: true}, certHost: host, gate: &gate{cap: 1 << 20}, class: protocol.ErrHTTPStatus, phase: "hello", requests: 1, retryAfter: 600 * time.Second, failed: true},
		{name: "gate refuses", certHost: host, gate: &gate{refuse: "budget used up"}, class: protocol.ErrLocalLimit, requests: 0},
		{name: "certificate for another name", certHost: "other.example.org", gate: &gate{cap: 1 << 20}, class: protocol.ErrTLSHostname, phase: "tls", requests: 0, failed: true},
		{name: "download cut short", ep: &endpoint{short: true}, certHost: host, gate: &gate{cap: 4 << 20}, class: "", phase: "transfer", requests: 2, failed: true},
		{name: "private address under the production policy", certHost: host, gate: &gate{cap: 1 << 20}, strict: true,
			target: func(t protocol.Target) protocol.Target { t.Host = "private.example.org"; t.Port = 443; return t },
			class:  protocol.ErrBlockedByPolicy, phase: "dns", requests: 0, failed: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ep := c.ep
			if ep == nil {
				ep = &endpoint{}
			}
			f := start(t, ep, c.certHost, false)
			env := modtest.Env(names)
			if c.strict {
				env = modtest.StrictEnv(names)
			}
			env.Throughput = c.gate
			target := f.target()
			if c.target != nil {
				target = c.target(target)
			}
			r := run(t, f.m, env, target, `{"direction":"download","max_bytes":4194304}`)
			if r.Success {
				t.Fatalf("succeeded: %+v", r.Throughput)
			}
			if c.class != "" && r.ErrorClass != c.class {
				t.Fatalf("class = %s (%s), want %s", r.ErrorClass, r.ErrorDetail, c.class)
			}
			if c.phase != "" && (r.Throughput == nil || r.Throughput.FailedPhase != c.phase) {
				t.Errorf("detail = %+v, want failed phase %s", r.Throughput, c.phase)
			}
			if r.Throughput != nil && r.Throughput.Mbps != 0 {
				t.Errorf("failed test reports %v Mbit/s", r.Throughput.Mbps)
			}
			if got := len(ep.seen()); got != c.requests {
				t.Errorf("requests = %v, want %d", ep.seen(), c.requests)
			}
			if c.gate.refuse == "" && (c.gate.done != 1 || c.gate.failed != c.failed || c.gate.retryAfter != c.retryAfter) {
				t.Errorf("gate: done %d failed %v retry %s", c.gate.done, c.gate.failed, c.gate.retryAfter)
			}
			if c.gate.refuse != "" && c.gate.done != 0 {
				t.Error("a refused test was booked")
			}
		})
	}
}

func TestNoGate(t *testing.T) {
	f := start(t, &endpoint{}, host, false)
	r := run(t, f.m, modtest.Env(names), f.target(), `{"direction":"download"}`)
	if r.Success || r.ErrorClass != protocol.ErrLocalLimit || len(f.ep.seen()) != 0 {
		t.Fatalf("result = %+v, requests %v", r, f.ep.seen())
	}
}

func TestValidate(t *testing.T) {
	anchor := protocol.Target{ID: "t", Host: host, Category: "throughput", Anchor: true}
	cases := []struct {
		name   string
		target protocol.Target
		params string
		ok     bool
	}{
		{"defaults", anchor, `{"direction":"download"}`, true},
		{"upload, all fields", anchor, `{"direction":"upload","duration_sec":15,"max_bytes":209715200,"streams":4,"http_version":"2"}`, true},
		{"not an anchor", protocol.Target{ID: "t", Host: host}, `{"direction":"download"}`, false},
		{"address literal", protocol.Target{ID: "t", Host: "192.0.2.1", Anchor: true}, `{"direction":"download"}`, false},
		{"no direction", anchor, `{}`, false},
		{"too long", anchor, `{"direction":"download","duration_sec":16}`, false},
		{"too large", anchor, `{"direction":"download","max_bytes":209715201}`, false},
		{"too many streams", anchor, `{"direction":"download","streams":5}`, false},
		{"http 3", anchor, `{"direction":"download","http_version":"3"}`, false},
		{"unknown field", anchor, `{"direction":"download","url":"https://victim.example.net/"}`, false},
	}
	for _, c := range cases {
		err := Module{}.Validate(c.target, json.RawMessage(c.params))
		if (err == nil) != c.ok {
			t.Errorf("%s: Validate = %v, want ok %v", c.name, err, c.ok)
		}
	}
	if cost := (Module{}).Cost(anchor, json.RawMessage(`{"direction":"download","max_bytes":1048576,"streams":2}`)); cost.Bytes < 1<<20 {
		t.Errorf("cost = %+v", cost)
	}
}

// TestPortOutsideTheAnchorList checks that a plan cannot send a throughput
// test to another port than 443 under the production policy.
func TestPortOutsideTheAnchorList(t *testing.T) {
	f := start(t, &endpoint{}, host, false)
	g := &gate{cap: 1 << 20}
	env := modtest.EnvWith(netguard.Options{AllowPrivate: modtest.Loopback, AllowLoopback: true, Lookup: modtest.Lookup(names)})
	env.Throughput = g
	r := run(t, f.m, env, f.target(), `{"direction":"download"}`)
	if r.Success || r.ErrorClass != protocol.ErrBlockedByPolicy || len(f.ep.seen()) != 0 {
		t.Fatalf("result = %s %s, requests %v", r.ErrorClass, r.ErrorDetail, f.ep.seen())
	}
}
