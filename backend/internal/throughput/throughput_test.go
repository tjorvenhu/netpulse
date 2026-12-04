package throughput

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	node  = "0193b5f0-7d2a-7c4e-9a51-3f0e8b2c6d11"
	other = "0193b5f0-7d2a-7c4e-9a51-3f0e8b2c6d22"
	nonce = "abcdefghijklmnop_-12"
	mib   = 1 << 20
)

var key = bytes.Repeat([]byte{9}, 32)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type fixture struct {
	srv *httptest.Server
	svc *Service
	clk *clock
	reg *prometheus.Registry
	log *bytes.Buffer
}

func newFixture(t *testing.T, cfg Config) *fixture {
	t.Helper()
	if cfg.TokenKey == nil {
		cfg.TokenKey = key
	}
	if cfg.MaxStreams == 0 {
		cfg.MaxStreams = 16
	}
	if cfg.NodeBytesDay == 0 {
		cfg.NodeBytesDay = 1024 * mib
	}
	f := &fixture{clk: &clock{t: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}, reg: prometheus.NewRegistry(), log: &bytes.Buffer{}}
	svc, err := New(cfg, Deps{Logger: slog.New(slog.NewJSONHandler(f.log, nil)), Now: f.clk.now, Metrics: f.reg})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	svc.Mount(mux)
	f.svc, f.srv = svc, httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) token(nodeID string) string {
	return protocol.MintThroughputToken(key, nodeID, f.clk.now().Add(time.Hour))
}

func (f *fixture) do(t *testing.T, method, path, token, nonceValue string, body io.Reader) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if nonceValue != "" {
		req.Header.Set(protocol.HeaderThroughputNonce, nonceValue)
	}
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestRequests(t *testing.T) {
	f := newFixture(t, Config{})
	good := f.token(node)
	cases := []struct {
		name   string
		method string
		path   string
		token  string
		nonce  string
		body   string
		status int
	}{
		{"hello", http.MethodGet, protocol.ThroughputPathHello, good, nonce, "", http.StatusNoContent},
		{"hello without nonce", http.MethodGet, protocol.ThroughputPathHello, good, "", "", http.StatusBadRequest},
		{"hello with a short nonce", http.MethodGet, protocol.ThroughputPathHello, good, "short", "", http.StatusBadRequest},
		{"hello without token", http.MethodGet, protocol.ThroughputPathHello, "", nonce, "", http.StatusUnauthorized},
		{"token of another key", http.MethodGet, protocol.ThroughputPathHello, protocol.MintThroughputToken(bytes.Repeat([]byte{1}, 32), node, f.clk.now().Add(time.Hour)), nonce, "", http.StatusUnauthorized},
		{"expired token", http.MethodGet, protocol.ThroughputPathHello, protocol.MintThroughputToken(key, node, f.clk.now().Add(-time.Hour)), nonce, "", http.StatusUnauthorized},
		{"download", http.MethodGet, protocol.ThroughputPathDownload + "?bytes=1000", good, nonce, "", http.StatusOK},
		{"download of nothing", http.MethodGet, protocol.ThroughputPathDownload + "?bytes=0", good, nonce, "", http.StatusBadRequest},
		{"download beyond the cap", http.MethodGet, protocol.ThroughputPathDownload + "?bytes=" + strconv.Itoa(protocol.ThroughputMaxBytes+1), good, nonce, "", http.StatusBadRequest},
		{"download without bytes", http.MethodGet, protocol.ThroughputPathDownload, good, nonce, "", http.StatusBadRequest},
		{"upload", http.MethodPost, protocol.ThroughputPathUpload, good, nonce, "payload", http.StatusOK},
		{"upload by GET", http.MethodGet, protocol.ThroughputPathUpload, good, nonce, "", http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := f.do(t, c.method, c.path, c.token, c.nonce, strings.NewReader(c.body))
			if resp.StatusCode != c.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, c.status)
			}
			if c.status == http.StatusMethodNotAllowed {
				return
			}
			if resp.Header.Get(protocol.HeaderThroughput) != protocol.ThroughputMarker || resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("headers = %v", resp.Header)
			}
			if protocol.ValidThroughputNonce(c.nonce) && resp.Header.Get(protocol.HeaderThroughputNonce) != c.nonce {
				t.Errorf("nonce echo = %q", resp.Header.Get(protocol.HeaderThroughputNonce))
			}
		})
	}
}

func TestDownloadIsIncompressible(t *testing.T) {
	f := newFixture(t, Config{})
	read := func() []byte {
		resp := f.do(t, http.MethodGet, protocol.ThroughputPathDownload+"?bytes=300000", f.token(node), nonce, nil)
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || len(b) != 300000 || resp.ContentLength != 300000 {
			t.Fatalf("download: %d bytes, status %d, length %d, %v", len(b), resp.StatusCode, resp.ContentLength, err)
		}
		return b
	}
	a, b := read(), read()
	if bytes.Equal(a, b) {
		t.Error("two downloads carried the same bytes")
	}
	var counts [256]int
	for _, c := range a {
		counts[c]++
	}
	for v, n := range counts {
		// 300000/256 ≈ 1172 per value for random bytes.
		if n < 900 || n > 1450 {
			t.Fatalf("byte %d occurs %d times: not uniform", v, n)
		}
	}
}

func TestUpload(t *testing.T) {
	f := newFixture(t, Config{})
	for _, chunked := range []bool{false, true} {
		var body io.Reader = bytes.NewReader(make([]byte, 3*mib+5))
		if chunked {
			body = io.MultiReader(body) // hides the length: chunked encoding
		}
		resp := f.do(t, http.MethodPost, protocol.ThroughputPathUpload, f.token(node), nonce, body)
		var ans protocol.ThroughputUploadAnswer
		if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil || resp.StatusCode != http.StatusOK || ans.Bytes != 3*mib+5 {
			t.Errorf("chunked %v: status %d, answer %+v, %v", chunked, resp.StatusCode, ans, err)
		}
	}
}

func TestNodeDailyVolume(t *testing.T) {
	f := newFixture(t, Config{NodeBytesDay: 2 * mib})
	tok := f.token(node)
	get := func(n int, token string) *http.Response {
		resp := f.do(t, http.MethodGet, protocol.ThroughputPathDownload+"?bytes="+strconv.Itoa(n), token, nonce, nil)
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp
	}
	if resp := get(mib+mib/2, tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("first download: %d", resp.StatusCode)
	}
	resp := get(mib, tok)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("download over the daily volume: %d", resp.StatusCode)
	}
	if ra, _ := strconv.Atoi(resp.Header.Get("Retry-After")); ra < 13*3600 || ra > 14*3600+1 {
		t.Errorf("Retry-After = %q, want the rest of the UTC day", resp.Header.Get("Retry-After"))
	}
	if resp := get(mib, f.token(other)); resp.StatusCode != http.StatusOK {
		t.Errorf("another node was refused: %d", resp.StatusCode)
	}
	// A chunked upload stops being counted at the volume.
	up := f.do(t, http.MethodPost, protocol.ThroughputPathUpload, tok, nonce, io.MultiReader(bytes.NewReader(make([]byte, mib))))
	var ans protocol.ThroughputUploadAnswer
	_ = json.NewDecoder(up.Body).Decode(&ans)
	if up.StatusCode != http.StatusOK || ans.Bytes > mib/2 {
		t.Errorf("upload over the volume: status %d, counted %d", up.StatusCode, ans.Bytes)
	}
	f.clk.add(24 * time.Hour)
	if resp := get(mib, f.token(node)); resp.StatusCode != http.StatusOK {
		t.Errorf("the next day is still refused: %d", resp.StatusCode)
	}
	if n := strings.Count(f.log.String(), "daily throughput volume"); n != 1 {
		t.Errorf("logged the node %d times, want once:\n%s", n, f.log)
	}
}

func TestAddressRateLimit(t *testing.T) {
	f := newFixture(t, Config{})
	tok := f.token(node)
	for i := range RequestsPerAddressMinute {
		if resp := f.do(t, http.MethodGet, protocol.ThroughputPathHello, tok, nonce, nil); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("request %d: %d", i, resp.StatusCode)
		}
	}
	resp := f.do(t, http.MethodGet, protocol.ThroughputPathHello, tok, nonce, nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" || resp.Header.Get(protocol.HeaderThroughput) != protocol.ThroughputMarker {
		t.Fatalf("request over the rate: %d %v", resp.StatusCode, resp.Header)
	}
	f.clk.add(time.Minute)
	if resp := f.do(t, http.MethodGet, protocol.ThroughputPathHello, tok, nonce, nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("a minute later: %d", resp.StatusCode)
	}
}

func TestConcurrentTransfers(t *testing.T) {
	cases := []struct {
		name   string
		max    int
		first  caller
		second caller
		status int
	}{
		{"process full", 1, caller{node: node, addr: "192.0.2.1"}, caller{node: other, addr: "192.0.2.2"}, http.StatusServiceUnavailable},
		{"node full", 16, caller{node: node, addr: "192.0.2.1"}, caller{node: node, addr: "192.0.2.2"}, http.StatusTooManyRequests},
		{"address full", 16, caller{node: node, addr: "192.0.2.1"}, caller{node: other, addr: "192.0.2.1"}, http.StatusTooManyRequests},
		{"room left", 16, caller{node: node, addr: "192.0.2.1"}, caller{node: other, addr: "192.0.2.2"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{MaxStreams: c.max})
			req := httptest.NewRequest(http.MethodGet, protocol.ThroughputPathDownload, nil)
			fill := 1
			if c.max > 1 {
				fill = StreamsPerAddress
			}
			var held []*ticket
			for range fill {
				tk := f.svc.admit(httptest.NewRecorder(), req, c.first, mib)
				if tk == nil {
					t.Fatal("first transfers refused")
				}
				held = append(held, tk)
			}
			rec := httptest.NewRecorder()
			tk := f.svc.admit(rec, req, c.second, mib)
			if c.status == 0 {
				if tk == nil {
					t.Fatalf("refused with %d", rec.Code)
				}
				tk.release()
			} else if tk != nil || rec.Code != c.status || rec.Header().Get("Retry-After") == "" {
				t.Fatalf("admitted %v, status %d, want %d with Retry-After", tk != nil, rec.Code, c.status)
			}
			for _, h := range held {
				h.release()
			}
			if f.svc.active != 0 || len(f.svc.perAddr) != 0 || len(f.svc.perNode) != 0 || f.svc.dayBytes[node] != 0 {
				t.Errorf("slots not given back: active %d, addresses %v, nodes %v, day %v", f.svc.active, f.svc.perAddr, f.svc.perNode, f.svc.dayBytes)
			}
		})
	}
}

// TestNoClientAddresses checks that neither the log nor the metrics carry
// the address of a caller.
func TestNoClientAddresses(t *testing.T) {
	f := newFixture(t, Config{NodeBytesDay: mib})
	tok := f.token(node)
	for _, path := range []string{protocol.ThroughputPathHello, protocol.ThroughputPathDownload + "?bytes=1000", protocol.ThroughputPathDownload + "?bytes=2000000"} {
		resp := f.do(t, http.MethodGet, path, tok, nonce, nil)
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	f.do(t, http.MethodGet, protocol.ThroughputPathHello, "", nonce, nil)
	families, err := f.reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, mf := range families {
		for _, m := range mf.GetMetric() {
			fmt.Fprintf(&out, "%s", mf.GetName())
			for _, l := range m.GetLabel() {
				fmt.Fprintf(&out, " %s=%s", l.GetName(), l.GetValue())
			}
			fmt.Fprintf(&out, " %g%g\n", m.GetCounter().GetValue(), m.GetGauge().GetValue())
		}
	}
	if !strings.Contains(out.String(), "netpulse_throughput_bytes_total direction=download 1000") ||
		!strings.Contains(out.String(), "netpulse_throughput_refused_total reason=token 1") {
		t.Errorf("metrics:\n%s", out.String())
	}
	for _, text := range []string{out.String(), f.log.String()} {
		if strings.Contains(text, "127.0.0.1") || strings.Contains(text, "::1") {
			t.Errorf("a client address leaked:\n%s", text)
		}
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	for _, cfg := range []Config{
		{TokenKey: []byte("short"), MaxStreams: 1, NodeBytesDay: mib},
		{TokenKey: key, MaxStreams: 0, NodeBytesDay: mib},
		{TokenKey: key, MaxStreams: 1, NodeBytesDay: 1},
	} {
		if _, err := New(cfg, Deps{}); err == nil {
			t.Errorf("New(%+v) accepted", cfg)
		}
	}
}
