package localnode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// ripestat answers like the whats-my-ip data call with the value of answer;
// status 0 means 200.
type ripestat struct {
	srv    *httptest.Server
	calls  atomic.Int32
	mu     sync.Mutex
	answer string
	status int
	query  string
}

func newRIPEstat(t *testing.T) *ripestat {
	r := &ripestat{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.calls.Add(1)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.query = req.URL.RawQuery
		if r.status != 0 {
			w.WriteHeader(r.status)
			return
		}
		fmt.Fprintf(w, `{"status":"ok","status_code":200,"data":{"ip":%q}}`, r.answer)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *ripestat) set(answer string, status int) {
	r.mu.Lock()
	r.answer, r.status = answer, status
	r.mu.Unlock()
}

func TestEgressFixedAndOff(t *testing.T) {
	fixed := netip.MustParseAddr("198.51.100.7")
	if a, ok := NewEgress(EgressConfig{Fixed: fixed, URL: "http://127.0.0.1:1/never"}).Addr(context.Background()); !ok || a != fixed {
		t.Errorf("fixed: %v %v", a, ok)
	}
	if a, ok := NewEgress(EgressConfig{}).Addr(context.Background()); ok || a.IsValid() {
		t.Errorf("without URL and fixed address: %v %v", a, ok)
	}
}

func TestEgressAsks(t *testing.T) {
	ctx := context.Background()
	rs := newRIPEstat(t)
	clock := &fakeClock{t: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)}
	e := NewEgress(EgressConfig{URL: rs.srv.URL, SourceApp: "netpulse-test", HTTP: rs.srv.Client(), Now: clock.Now,
		Refresh: time.Hour, RetryMin: time.Minute, RetryMax: 4 * time.Minute})

	// A private or malformed answer is a failure, never an address.
	for _, bad := range []string{"10.0.0.1", "127.0.0.1", "192.0.2.1", "203.0.113.9", "not an address"} {
		rs.set(bad, 0)
		clock.add(10 * time.Minute)
		if a, ok := e.Addr(ctx); ok || a.IsValid() {
			t.Errorf("answer %q gave %v", bad, a)
		}
	}

	rs.set("1.2.3.4", 0)
	clock.add(10 * time.Minute)
	a, ok := e.Addr(ctx)
	if !ok || a.String() != "1.2.3.4" {
		t.Fatalf("Addr = %v %v", a, ok)
	}
	if rs.query != "sourceapp=netpulse-test" {
		t.Errorf("query %q", rs.query)
	}
	calls := rs.calls.Load()

	// Cached until the refresh age.
	clock.add(30 * time.Minute)
	if a, _ := e.Addr(ctx); a.String() != "1.2.3.4" || rs.calls.Load() != calls {
		t.Errorf("not cached: %v, %d calls", a, rs.calls.Load()-calls)
	}

	// After the refresh age it asks again. A failure keeps the known
	// address and waits before the next request, doubling up to RetryMax.
	rs.set("", http.StatusServiceUnavailable)
	clock.add(31 * time.Minute)
	if a, ok := e.Addr(ctx); !ok || a.String() != "1.2.3.4" {
		t.Errorf("failure lost the known address: %v %v", a, ok)
	}
	calls = rs.calls.Load()
	clock.add(30 * time.Second)
	e.Addr(ctx)
	if rs.calls.Load() != calls {
		t.Error("asked again before the retry time")
	}
	clock.add(31 * time.Second)
	e.Addr(ctx) // second failure: waits 2 min
	clock.add(time.Minute + 30*time.Second)
	e.Addr(ctx)
	if rs.calls.Load() != calls+1 {
		t.Errorf("%d requests, want %d", rs.calls.Load(), calls+1)
	}

	// A changed address is taken over.
	rs.set("5.6.7.8", 0)
	clock.add(time.Minute)
	if a, _ := e.Addr(ctx); a.String() != "5.6.7.8" {
		t.Errorf("changed address: %v", a)
	}
}
