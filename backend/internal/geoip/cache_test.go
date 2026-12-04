package geoip

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// fakeClock is a manually advanced clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// sleeper returns a sleepFunc that advances the clock instead of waiting and
// records every wait longer than zero.
func (c *fakeClock) sleeper(record *[]time.Duration) sleepFunc {
	var mu sync.Mutex
	return func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d > 0 {
			mu.Lock()
			*record = append(*record, d)
			mu.Unlock()
			c.Advance(d)
		}
		return nil
	}
}

func TestLRUEvictsLeastRecentlyUsed(t *testing.T) {
	clock := newFakeClock()
	c := newLRU[string, int](3, clock.Now)
	c.Put("a", 1, time.Hour)
	c.Put("b", 2, time.Hour)
	c.Put("c", 3, time.Hour)
	if _, ok := c.Get("a"); !ok { // a is now the most recently used
		t.Fatal("a missing")
	}
	c.Put("d", 4, time.Hour)
	if _, ok := c.Get("b"); ok {
		t.Error("b should have been evicted")
	}
	for key, want := range map[string]int{"a": 1, "c": 3, "d": 4} {
		if got, ok := c.Get(key); !ok || got != want {
			t.Errorf("Get(%q) = %d, %v", key, got, ok)
		}
	}
	if c.Len() != 3 {
		t.Errorf("Len() = %d, want 3", c.Len())
	}
}

func TestLRUExpiry(t *testing.T) {
	clock := newFakeClock()
	c := newLRU[netip.Addr, string](10, clock.Now)
	ip := netip.MustParseAddr("193.0.6.139")
	c.Put(ip, "positive", time.Hour)
	c.Put(netip.MustParseAddr("192.0.2.1"), "negative", time.Minute)

	clock.Advance(59 * time.Second)
	if _, ok := c.Get(netip.MustParseAddr("192.0.2.1")); !ok {
		t.Error("entry expired too early")
	}
	clock.Advance(time.Second)
	if _, ok := c.Get(netip.MustParseAddr("192.0.2.1")); ok {
		t.Error("entry with the short TTL should be gone at its expiry time")
	}
	if got, ok := c.Get(ip); !ok || got != "positive" {
		t.Error("entry with the long TTL should still be there")
	}
	clock.Advance(time.Hour)
	if _, ok := c.Get(ip); ok {
		t.Error("entry with the long TTL should be gone")
	}
	if c.Len() != 0 {
		t.Errorf("expired entries should be removed on access, Len() = %d", c.Len())
	}
}

func TestLRUUpdateAndPurge(t *testing.T) {
	clock := newFakeClock()
	c := newLRU[string, int](2, clock.Now)
	c.Put("a", 1, time.Minute)
	c.Put("a", 2, time.Hour) // replaces value and TTL
	clock.Advance(2 * time.Minute)
	if got, ok := c.Get("a"); !ok || got != 2 {
		t.Errorf("Get(a) = %d, %v; want 2, true", got, ok)
	}
	c.Put("zero", 1, 0)
	if _, ok := c.Get("zero"); ok {
		t.Error("a zero TTL must not store anything")
	}
	hits, misses := c.Stats()
	if hits != 1 || misses != 1 {
		t.Errorf("Stats() = %d hits, %d misses; want 1, 1", hits, misses)
	}
	c.Purge()
	if c.Len() != 0 {
		t.Errorf("Len() after Purge = %d", c.Len())
	}
}

func TestLRUConcurrent(t *testing.T) {
	c := newLRU[int, int](64, nil)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				c.Put(i%100, g, time.Minute)
				c.Get((i + g) % 100)
			}
		}(g)
	}
	wg.Wait()
	if c.Len() > 64 {
		t.Errorf("Len() = %d exceeds the maximum", c.Len())
	}
}
