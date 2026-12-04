package httpx

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// memLimits is a shared store in memory.
type memLimits struct {
	mu   sync.Mutex
	n    map[string]int
	fail bool
}

func (m *memLimits) Add(_ context.Context, key string, n, limit int) (int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return 0, false, errors.New("store down")
	}
	if m.n[key]+n > limit {
		return m.n[key], false, nil
	}
	m.n[key] += n
	return m.n[key], true, nil
}

func (m *memLimits) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.n, key)
	m.mu.Unlock()
	return nil
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSharedLimiterTwoProcesses(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)
	clock := func() time.Time { return now }
	store := &memLimits{n: map[string]int{}}
	p1, p2 := NewLimiter(clock), NewLimiter(clock)
	p1.Share(store, quiet)
	p2.Share(store, quiet)
	if !p1.Shared() || NewLimiter(clock).Shared() {
		t.Fatal("Shared reports the wrong mode")
	}
	// Five requests per minute for the installation, not per process.
	allowed := 0
	for i := range 8 {
		l := p1
		if i%2 == 1 {
			l = p2
		}
		if d := l.Allow("login|198.51.100.7", 5, time.Minute); d.Allowed {
			allowed++
		} else if d.Remaining != 0 || d.ResetSec() != 50 {
			t.Fatalf("refused request %d: %+v", i, d)
		}
	}
	if allowed != 5 {
		t.Fatalf("%d of 8 allowed against a shared limit of 5", allowed)
	}
	if d := p2.Peek("login|198.51.100.7", 5, time.Minute); d.Remaining != 0 {
		t.Fatalf("peek: %+v", d)
	}
	// The windows are aligned: a new minute starts a new budget.
	now = now.Add(50 * time.Second)
	if d := p1.Allow("login|198.51.100.7", 5, time.Minute); !d.Allowed || d.Remaining != 4 || d.ResetSec() != 60 {
		t.Fatalf("new window: %+v", d)
	}
	// Reset forgets the key in the store, for every process.
	p1.Reset("login|198.51.100.7")
	if d := p2.Allow("login|198.51.100.7", 5, time.Minute); !d.Allowed || d.Remaining != 4 {
		t.Fatalf("after reset: %+v", d)
	}
	// The same key with another window is another counter.
	if d := p2.Allow("login|198.51.100.7", 1, time.Hour); !d.Allowed {
		t.Fatalf("other window: %+v", d)
	}
}

func TestSharedLimiterFallsBackToMemory(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &memLimits{n: map[string]int{}, fail: true}
	l := NewLimiter(func() time.Time { return now })
	l.Share(store, quiet)
	for i := range 3 {
		if d := l.Allow("a", 2, time.Minute); d.Allowed != (i < 2) {
			t.Fatalf("request %d with the store down: %+v", i, d)
		}
	}
}

// Integration: two limiters, each with its own NATS connection, count in one
// throwaway counter stream.
func TestSharedLimiterOverNATS(t *testing.T) {
	url, prefix := testdb.NATS(t)
	ctx := context.Background()
	var limiters []*Limiter
	for range 2 {
		b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: quiet})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			b.DeleteStreams(c)
			b.Close()
		})
		c, err := b.Counters(ctx, bus.StoreOptions{TTL: 2 * time.Hour, Memory: true})
		if err != nil {
			t.Fatal(err)
		}
		l := NewLimiter(nil)
		l.Share(c, quiet)
		limiters = append(limiters, l)
	}
	allowed := 0
	for i := range 10 {
		if limiters[i%2].Allow("public|2001:db8::1", 6, time.Hour).Allowed {
			allowed++
		}
	}
	if allowed != 6 {
		t.Fatalf("%d of 10 allowed against a shared limit of 6", allowed)
	}
	limiters[0].Reset("public|2001:db8::1")
	if d := limiters[1].Allow("public|2001:db8::1", 6, time.Hour); !d.Allowed || d.Remaining != 5 {
		t.Fatalf("after reset: %+v", d)
	}
}
