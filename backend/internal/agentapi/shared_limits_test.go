package agentapi

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// memCounters is a LimitStore that two limiters share, standing in for NATS.
type memCounters struct {
	mu sync.Mutex
	m  map[string]int
}

func (c *memCounters) Add(_ context.Context, key string, n, limit int) (int, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m[key]+n > limit {
		return c.m[key], false, nil
	}
	c.m[key] += n
	return c.m[key], true, nil
}

func (c *memCounters) Delete(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
	return nil
}

func TestSharedAgentLimits(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	store := &memCounters{m: map[string]int{}}
	newProcess := func(shared bool) *API {
		l := httpx.NewLimiter(clock)
		if shared {
			l.Share(store, nil)
		}
		return &API{d: Deps{Limiter: l}, enrollIP: newKeyedLimiter(), enrollWindow: newWindowCounter(time.Hour), resultRate: newKeyedLimiter()}
	}

	t.Run("enrollment requests per address count across processes", func(t *testing.T) {
		a, b := newProcess(true), newProcess(true)
		allowed := 0
		for i := 0; i < 10; i++ {
			p := a
			if i%2 == 1 {
				p = b
			}
			if ok, _ := p.allowEnrollRequest("192.0.2.1", 4, now); ok {
				allowed++
			}
		}
		if allowed != 4 {
			t.Fatalf("allowed %d requests over two processes, want 4", allowed)
		}
	})

	t.Run("new nodes: every limit or none", func(t *testing.T) {
		a, b := newProcess(true), newProcess(true)
		limits := func(ip string) []windowLimit {
			return []windowLimit{{"ip:" + ip, 1}, {"global", 2}}
		}
		if ok, _, refundable := a.takeNewNode(now, limits("192.0.2.10")); !ok || refundable {
			t.Fatalf("first node: ok=%v refundable=%v", ok, refundable)
		}
		if ok, _, _ := b.takeNewNode(now, limits("192.0.2.10")); ok {
			t.Fatal("second node from the same address passed the per-address limit in another process")
		}
		if ok, _, _ := b.takeNewNode(now, limits("192.0.2.11")); !ok {
			t.Fatal("node from another address refused, but the global limit was not reached")
		}
		if ok, _, _ := a.takeNewNode(now, limits("192.0.2.12")); ok {
			t.Fatal("global limit passed across processes")
		}
		if got := store.m["agent.enroll.new|ip:192.0.2.12"]; got != 0 {
			t.Fatalf("refused node was counted against its address: %d", got)
		}
	})

	t.Run("results of a node count across processes", func(t *testing.T) {
		a, b := newProcess(true), newProcess(true)
		if ok, _ := a.allowResults("node-1", 1, 100, 60, now); !ok {
			t.Fatal("first batch refused")
		}
		if ok, _ := b.allowResults("node-1", 1, 100, 60, now); ok {
			t.Fatal("second batch passed the shared budget of the node")
		}
	})

	t.Run("without a shared store each process counts alone", func(t *testing.T) {
		a, b := newProcess(false), newProcess(false)
		for _, p := range []*API{a, b} {
			if ok, _, refundable := p.takeNewNode(now, []windowLimit{{"ip:198.51.100.1", 1}}); !ok || !refundable {
				t.Fatalf("ok=%v refundable=%v", ok, refundable)
			}
		}
	})
}
