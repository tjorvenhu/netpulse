package geoip

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ripeFixtures maps "endpoint|resource" to a response recorded from
// stat.ripe.net on 2026-12-03.
var ripeFixtures = map[string]string{
	"network-info|193.0.6.139":               "ripestat/network-info_193.0.6.139.json",
	"network-info|2001:67c:2e8:22::c100:68b": "ripestat/network-info_ipv6.json",
	"network-info|10.1.2.3":                  "ripestat/network-info_not-routed.json",
	"network-info|198.51.100.77":             "ripestat/network-info_not-routed.json",
	"as-overview|AS3333":                     "ripestat/as-overview_AS3333.json",
	"prefix-overview|193.0.6.139":            "ripestat/prefix-overview_193.0.6.139.json",
}

// ripeServer is a stand-in for stat.ripe.net.
type ripeServer struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	requests []*http.Request
	// intercept may answer a request itself; n counts requests from 1.
	intercept func(w http.ResponseWriter, r *http.Request, n int) bool
}

func newRIPEServer(t *testing.T) *ripeServer {
	s := &ripeServer{t: t}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *ripeServer) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Clone(context.Background()))
	n := len(s.requests)
	intercept := s.intercept
	s.mu.Unlock()
	if intercept != nil && intercept(w, r, n) {
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "data" || parts[2] != "data.json" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	name, ok := ripeFixtures[parts[1]+"|"+r.URL.Query().Get("resource")]
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(fixture(s.t, "ripestat/network-info_error-400.json"))
		return
	}
	_, _ = w.Write(fixture(s.t, name))
}

func (s *ripeServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *ripeServer) request(i int) *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[i]
}

type ripeTest struct {
	server *ripeServer
	clock  *fakeClock
	sleeps []time.Duration
	client *RIPEstat
}

func newRIPETest(t *testing.T, mutate func(*RIPEstatConfig)) *ripeTest {
	t.Helper()
	rt := &ripeTest{server: newRIPEServer(t), clock: newFakeClock()}
	cfg := RIPEstatConfig{
		BaseURL:       rt.server.srv.URL,
		SourceApp:     "netpulse-test",
		RatePerSecond: 1000,
		Burst:         1000,
		Now:           rt.clock.Now,
		sleep:         rt.clock.sleeper(&rt.sleeps),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := NewRIPEstat(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rt.client = client
	return rt
}

func TestRIPEstatNetworkInfo(t *testing.T) {
	rt := newRIPETest(t, nil)
	ctx := context.Background()

	got, err := rt.client.NetworkInfo(ctx, addr("193.0.6.139"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Prefix != netip.MustParsePrefix("193.0.0.0/21") || len(got.ASNs) != 1 || got.ASNs[0] != 3333 {
		t.Errorf("NetworkInfo = %+v", got)
	}
	req := rt.server.request(0)
	if req.URL.Path != "/data/network-info/data.json" {
		t.Errorf("path = %q", req.URL.Path)
	}
	if q := req.URL.Query(); q.Get("resource") != "193.0.6.139" || q.Get("sourceapp") != "netpulse-test" {
		t.Errorf("query = %v", q)
	}
	if ua := req.Header.Get("User-Agent"); ua != DefaultUserAgent {
		t.Errorf("User-Agent = %q", ua)
	}

	v6, err := rt.client.NetworkInfo(ctx, addr("2001:67c:2e8:22::c100:68b"))
	if err != nil || v6.Prefix != netip.MustParsePrefix("2001:67c:2e8::/48") || v6.ASNs[0] != 3333 {
		t.Errorf("IPv6 NetworkInfo = %+v, %v", v6, err)
	}
}

func TestRIPEstatASAndPrefixOverview(t *testing.T) {
	rt := newRIPETest(t, nil)
	ctx := context.Background()

	as, err := rt.client.ASOverview(ctx, 3333)
	if err != nil {
		t.Fatal(err)
	}
	want := ASOverview{
		ASN: 3333, Announced: true,
		Holder: "RIPE-NCC-AS Reseaux IP Europeens Network Coordination Centre (RIPE NCC)",
		Handle: "RIPE-NCC-AS",
		Name:   "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)",
	}
	if as != want {
		t.Errorf("ASOverview = %+v", as)
	}
	if got := rt.server.request(0).URL.Query().Get("resource"); got != "AS3333" {
		t.Errorf("as-overview resource = %q", got)
	}

	po, err := rt.client.PrefixOverview(ctx, "193.0.6.139")
	if err != nil {
		t.Fatal(err)
	}
	if po.Prefix != netip.MustParsePrefix("193.0.0.0/21") || !po.Announced || !po.IsLessSpecific ||
		len(po.Origins) != 1 || po.Origins[0].ASN != 3333 || po.Origins[0].Handle != "RIPE-NCC-AS" {
		t.Errorf("PrefixOverview = %+v", po)
	}
}

func TestRIPEstatLookup(t *testing.T) {
	rt := newRIPETest(t, nil)
	rec, err := rt.client.Lookup(context.Background(), addr("193.0.6.139"))
	if err != nil {
		t.Fatal(err)
	}
	want := Record{
		ASN: 3333, ASName: "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)",
		Prefix: netip.MustParsePrefix("193.0.0.0/21"), PrefixAnnounced: true,
	}
	if rec != want {
		t.Errorf("Lookup = %+v", rec)
	}
	if rt.server.count() != 2 {
		t.Errorf("%d requests, want 2 (network-info and as-overview)", rt.server.count())
	}
	if h := rt.client.Health(); h.Status != HealthOK || h.Provider != SourceRIPEstat {
		t.Errorf("Health = %+v", h)
	}
	if a, ok := rt.client.Attribution(); !ok || a.Source != SourceRIPEstat {
		t.Errorf("Attribution = %+v, %v", a, ok)
	}

	// The holder lookup is best effort.
	rt.server.mu.Lock()
	rt.server.intercept = func(w http.ResponseWriter, r *http.Request, _ int) bool {
		if strings.Contains(r.URL.Path, "as-overview") {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	rt.server.mu.Unlock()
	rt.clock.Advance(24 * time.Hour) // let the cache expire
	rec, err = rt.client.Lookup(context.Background(), addr("193.0.6.139"))
	if err != nil || rec.ASN != 3333 || rec.ASName != "" {
		t.Errorf("Lookup with failing as-overview = %+v, %v", rec, err)
	}
}

func TestRIPEstatCache(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) {
		c.CacheTTL = 8 * time.Hour
		c.NegativeTTL = time.Hour
	})
	ctx := context.Background()
	ip := addr("193.0.6.139")

	for i := 0; i < 5; i++ {
		if _, err := rt.client.NetworkInfo(ctx, ip); err != nil {
			t.Fatal(err)
		}
	}
	if rt.server.count() != 1 {
		t.Fatalf("%d requests for 5 lookups, want 1", rt.server.count())
	}
	rt.clock.Advance(8*time.Hour - time.Second)
	_, _ = rt.client.NetworkInfo(ctx, ip)
	if rt.server.count() != 1 {
		t.Errorf("cache expired early")
	}
	rt.clock.Advance(time.Second)
	_, _ = rt.client.NetworkInfo(ctx, ip)
	if rt.server.count() != 2 {
		t.Errorf("%d requests after the TTL, want 2", rt.server.count())
	}
}

func TestRIPEstatNegativeCache(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) { c.NegativeTTL = time.Hour })
	ctx := context.Background()

	// Not routed: HTTP 200 with an empty answer.
	for i := 0; i < 3; i++ {
		if _, err := rt.client.NetworkInfo(ctx, addr("198.51.100.77")); !errors.Is(err, ErrNotFound) {
			t.Fatalf("not routed: %v, want ErrNotFound", err)
		}
	}
	if rt.server.count() != 1 {
		t.Errorf("%d requests for a not routed address, want 1", rt.server.count())
	}
	// Refused resource: HTTP 400, no retry, cached as well.
	for i := 0; i < 3; i++ {
		_, err := rt.client.PrefixOverview(ctx, "notanip")
		if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "unsupported resource type") {
			t.Fatalf("refused resource: %v", err)
		}
	}
	if rt.server.count() != 2 {
		t.Errorf("%d requests, want 2", rt.server.count())
	}
	if len(rt.sleeps) != 0 {
		t.Errorf("a refused resource must not be retried, sleeps: %v", rt.sleeps)
	}
	// Neither is a failure of the service.
	if h := rt.client.Health(); h.Status != HealthOK {
		t.Errorf("Health = %+v", h)
	}

	rt.clock.Advance(time.Hour)
	_, _ = rt.client.NetworkInfo(ctx, addr("198.51.100.77"))
	if rt.server.count() != 3 {
		t.Errorf("%d requests after the negative TTL, want 3", rt.server.count())
	}
}

func TestRIPEstatRetryWithBackoff(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) {
		c.Retries = 3
		c.BackoffBase = time.Second
		c.BackoffMax = 30 * time.Second
	})
	rt.server.intercept = func(w http.ResponseWriter, _ *http.Request, n int) bool {
		switch n {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
		case 2:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case 3:
			// "maintenance" comes with HTTP 200.
			_, _ = w.Write([]byte(`{"status":"maintenance","status_code":200,"messages":[],"data":{}}`))
		default:
			return false
		}
		return true
	}
	got, err := rt.client.NetworkInfo(context.Background(), addr("193.0.6.139"))
	if err != nil || got.ASNs[0] != 3333 {
		t.Fatalf("NetworkInfo = %+v, %v", got, err)
	}
	if rt.server.count() != 4 {
		t.Errorf("%d requests, want 4", rt.server.count())
	}
	if len(rt.sleeps) != 3 {
		t.Fatalf("sleeps = %v, want 3 waits", rt.sleeps)
	}
	// 1 s, 2 s, 4 s plus up to 25 %; the second is raised by Retry-After.
	bounds := []struct{ min, max time.Duration }{
		{time.Second, 1250 * time.Millisecond},
		{7 * time.Second, 7 * time.Second},
		{4 * time.Second, 5 * time.Second},
	}
	for i, b := range bounds {
		if rt.sleeps[i] < b.min || rt.sleeps[i] > b.max {
			t.Errorf("wait %d = %v, want between %v and %v", i+1, rt.sleeps[i], b.min, b.max)
		}
	}
	if h := rt.client.Health(); h.Status != HealthOK {
		t.Errorf("Health after recovery = %+v", h)
	}
}

func TestRIPEstatGivesUp(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) { c.Retries = 2 })
	rt.server.intercept = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	ctx := context.Background()
	_, err := rt.client.NetworkInfo(ctx, addr("193.0.6.139"))
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
	if rt.server.count() != 3 {
		t.Errorf("%d requests, want 3 (one attempt, two retries)", rt.server.count())
	}
	if h := rt.client.Health(); h.Status != HealthDegraded || h.LastError == "" {
		t.Errorf("Health = %+v", h)
	}
	// An outage is not cached: the next lookup tries again.
	_, _ = rt.client.NetworkInfo(ctx, addr("193.0.6.139"))
	_, _ = rt.client.NetworkInfo(ctx, addr("193.0.6.139"))
	if rt.server.count() != 9 {
		t.Errorf("%d requests, want 9", rt.server.count())
	}
	if h := rt.client.Health(); h.Status != HealthFailing {
		t.Errorf("Health after three failed lookups = %+v", h)
	}
}

func TestRIPEstatRateLimit(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) {
		c.RatePerSecond = 1
		c.Burst = 2
	})
	rt.server.intercept = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		_, _ = w.Write(fixture(t, "ripestat/network-info_193.0.6.139.json"))
		return true
	}
	start := rt.clock.Now()
	for i := 0; i < 6; i++ {
		ip := netip.AddrFrom4([4]byte{193, 0, 6, byte(i + 1)})
		if _, err := rt.client.NetworkInfo(context.Background(), ip); err != nil {
			t.Fatal(err)
		}
	}
	// Two requests pass at once, the other four wait one second each.
	if len(rt.sleeps) != 4 {
		t.Fatalf("sleeps = %v, want 4 waits", rt.sleeps)
	}
	for _, d := range rt.sleeps {
		if d < 990*time.Millisecond || d > 1010*time.Millisecond {
			t.Errorf("wait of %v, want about 1 s", d)
		}
	}
	if elapsed := rt.clock.Now().Sub(start); elapsed < 3900*time.Millisecond || elapsed > 4100*time.Millisecond {
		t.Errorf("six requests took %v of clock time, want about 4 s", elapsed)
	}
}

func TestRIPEstatDailyBudget(t *testing.T) {
	rt := newRIPETest(t, func(c *RIPEstatConfig) { c.DailyLimit = 3 })
	rt.server.intercept = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		_, _ = w.Write(fixture(t, "ripestat/network-info_193.0.6.139.json"))
		return true
	}
	ctx := context.Background()
	lookup := func(last byte) error {
		_, err := rt.client.NetworkInfo(ctx, netip.AddrFrom4([4]byte{193, 0, 6, last}))
		return err
	}
	for i := byte(1); i <= 3; i++ {
		if err := lookup(i); err != nil {
			t.Fatal(err)
		}
	}
	if err := lookup(4); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "daily budget") {
		t.Fatalf("fourth request: %v, want ErrUnavailable", err)
	}
	if rt.server.count() != 3 {
		t.Errorf("%d requests reached the server, want 3", rt.server.count())
	}
	if err := lookup(1); err != nil {
		t.Errorf("a cached answer must not need budget: %v", err)
	}
	if !strings.Contains(rt.client.Health().Detail, "3 requests today") {
		t.Errorf("Health detail = %q", rt.client.Health().Detail)
	}

	rt.clock.Advance(13 * time.Hour) // next UTC day
	if err := lookup(4); err != nil {
		t.Errorf("first request of the next day: %v", err)
	}
}

func TestRIPEstatDeduplicatesConcurrentCalls(t *testing.T) {
	rt := newRIPETest(t, nil)
	release := make(chan struct{})
	rt.server.intercept = func(http.ResponseWriter, *http.Request, int) bool {
		<-release
		return false
	}
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = rt.client.NetworkInfo(context.Background(), addr("193.0.6.139"))
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := rt.server.count(); n > 2 {
		t.Errorf("%d requests for 8 concurrent lookups of one address", n)
	}
}

func TestRIPEstatContextCancelled(t *testing.T) {
	rt := newRIPETest(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rt.client.NetworkInfo(ctx, addr("193.0.6.139")); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if rt.server.count() != 0 {
		t.Errorf("%d requests with a cancelled context", rt.server.count())
	}
}

func TestRIPEstatSourceApp(t *testing.T) {
	for _, bad := range []string{"net pulse", "netpulse!", "näme", strings.Repeat("a", 65)} {
		if _, err := NewRIPEstat(RIPEstatConfig{SourceApp: bad}); err == nil {
			t.Errorf("sourceapp %q accepted", bad)
		}
	}
	for _, good := range []string{"netpulse", "netpulse-example_org", "NP1", ""} {
		if _, err := NewRIPEstat(RIPEstatConfig{SourceApp: good}); err != nil {
			t.Errorf("sourceapp %q rejected: %v", good, err)
		}
	}
	// Without a sourceapp the parameter is left out.
	rt := newRIPETest(t, func(c *RIPEstatConfig) { c.SourceApp = "" })
	_, _ = rt.client.NetworkInfo(context.Background(), addr("193.0.6.139"))
	if rt.server.request(0).URL.Query().Has("sourceapp") {
		t.Error("empty sourceapp was sent")
	}
}

func TestSplitHolder(t *testing.T) {
	tests := []struct{ holder, handle, name string }{
		{"RIPE-NCC-AS Reseaux IP Europeens Network Coordination Centre (RIPE NCC)", "RIPE-NCC-AS", "Reseaux IP Europeens Network Coordination Centre (RIPE NCC)"},
		{"GOOGLE - Google LLC", "GOOGLE", "Google LLC"},
		{"CLOUDFLARENET - Cloudflare, Inc.", "CLOUDFLARENET", "Cloudflare, Inc."},
		{"DTAG Internet service provider operations", "DTAG", "Internet service provider operations"},
		{"HETZNER-AS", "HETZNER-AS", "HETZNER-AS"},
		{"Some lowercase description", "", "Some lowercase description"},
		{"", "", ""},
	}
	for _, tt := range tests {
		handle, name := splitHolder(tt.holder)
		if handle != tt.handle || name != tt.name {
			t.Errorf("splitHolder(%q) = %q, %q; want %q, %q", tt.holder, handle, name, tt.handle, tt.name)
		}
	}
}
