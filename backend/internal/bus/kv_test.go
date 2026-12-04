package bus_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// twoProcesses connects twice with the same prefix: two server processes of
// one installation.
func twoProcesses(t *testing.T) (*bus.Bus, *bus.Bus) {
	t.Helper()
	url, prefix := testdb.NATS(t)
	return connect(t, url, prefix, bus.Options{}), connect(t, url, prefix, bus.Options{})
}

func TestStoreKey(t *testing.T) {
	a, b := bus.StoreKey("node", "nonce-1"), bus.StoreKey("node", "nonce-2")
	if a == b || len(a) != 22 || bus.StoreKey("node", "nonce-1") != a {
		t.Fatalf("keys %q %q", a, b)
	}
	// The separator keeps the parts apart.
	if bus.StoreKey("ab", "c") == bus.StoreKey("a", "bc") {
		t.Fatal("parts run into each other")
	}
}

func TestStoreClaimAcrossProcesses(t *testing.T) {
	p1, p2 := twoProcesses(t)
	ctx := context.Background()
	s1, err := p1.Store(ctx, bus.BucketNonces, bus.StoreOptions{TTL: 2 * time.Second, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := p2.Store(ctx, bus.BucketNonces, bus.StoreOptions{TTL: 2 * time.Second, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	key := bus.StoreKey("n1", "abc")
	won, _, err := s1.Claim(ctx, key, []byte("p1"))
	if err != nil || !won {
		t.Fatalf("first claim: %v %v", won, err)
	}
	won, holder, err := s2.Claim(ctx, key, []byte("p2"))
	if err != nil || won || string(holder) != "p1" {
		t.Fatalf("second claim from another process: won=%v holder=%q err=%v", won, holder, err)
	}

	// Many processes racing for one key: exactly one wins.
	var wins atomic.Int32
	var wg sync.WaitGroup
	race := bus.StoreKey("race")
	for i := range 20 {
		s := s1
		if i%2 == 1 {
			s = s2
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _, err := s.Claim(ctx, race, []byte{byte(i)}); err == nil && ok {
				wins.Add(1)
			} else if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d winners", wins.Load())
	}

	// The claim expires with the bucket TTL.
	deadline := time.Now().Add(15 * time.Second)
	for {
		won, _, err := s2.Claim(ctx, key, []byte("p2"))
		if err != nil {
			t.Fatal(err)
		}
		if won {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("claim did not expire")
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err := s1.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if won, _, err := s1.Claim(ctx, key, []byte("again")); err != nil || !won {
		t.Fatalf("claim after delete: %v %v", won, err)
	}
	if err := s1.Delete(ctx, bus.StoreKey("never")); err != nil {
		t.Fatalf("deleting a missing key: %v", err)
	}
}

func TestStoreCounterAcrossProcesses(t *testing.T) {
	p1, p2 := twoProcesses(t)
	ctx := context.Background()
	s1, err := p1.Counters(ctx, bus.StoreOptions{TTL: time.Minute, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := p2.Counters(ctx, bus.StoreOptions{TTL: time.Minute, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	key := "public|2001:db8::7|60000|29000000" // any text: the store hashes it
	if n, ok, err := s1.Add(ctx, key, 0, 10); err != nil || !ok || n != 0 {
		t.Fatalf("peek on a new key: %d %v %v", n, ok, err)
	}
	// 40 concurrent requests from two processes against a limit of 25. The
	// refund of a refused request can make a concurrent one fail that would
	// have fit, so the result is at most 25 and close to it.
	var granted atomic.Int32
	var wg sync.WaitGroup
	for i := range 40 {
		s := s1
		if i%2 == 1 {
			s = s2
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.Add(ctx, key, 1, 25)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				granted.Add(1)
			}
		}()
	}
	wg.Wait()
	if g := granted.Load(); g > 25 || g < 20 {
		t.Fatalf("granted %d of 40 against a shared limit of 25", g)
	}
	if n, _, err := s2.Add(ctx, key, 0, 25); err != nil || n != int(granted.Load()) {
		t.Fatalf("counter = %d, granted %d, %v", n, granted.Load(), err)
	}
	// Sequential requests fill the budget exactly.
	seq := "sequential"
	for i := 1; i <= 5; i++ {
		s := s1
		if i%2 == 0 {
			s = s2
		}
		if n, ok, err := s.Add(ctx, seq, 1, 4); err != nil || ok != (i <= 4) || (i <= 4 && n != i) {
			t.Fatalf("request %d: %d %v %v", i, n, ok, err)
		}
	}
	// A request that does not fit is not counted.
	if n, ok, _ := s1.Add(ctx, bus.StoreKey("other"), 3, 2); ok || n != 0 {
		t.Fatalf("oversized first request: %d %v", n, ok)
	}
	if err := s1.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if n, ok, err := s2.Add(ctx, key, 1, 25); err != nil || !ok || n != 1 {
		t.Fatalf("after reset: %d %v %v", n, ok, err)
	}
}

func TestStoreUnavailable(t *testing.T) {
	// The second connection stays open, so the cleanup removes the buckets.
	b, _ := twoProcesses(t)
	ctx := context.Background()
	s, err := b.Store(ctx, bus.BucketTicks, bus.StoreOptions{TTL: time.Minute, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Counters(ctx, bus.StoreOptions{TTL: time.Minute, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Store(ctx, bus.BucketTicks, bus.StoreOptions{}); err == nil {
		t.Fatal("a bucket without TTL must be refused")
	}
	b.Close()
	if _, _, err := s.Claim(ctx, bus.StoreKey("x"), nil); err == nil {
		t.Fatal("claim on a closed connection succeeded")
	}
	if _, _, err := c.Add(ctx, bus.StoreKey("x"), 1, 1); err == nil {
		t.Fatal("add on a closed connection succeeded")
	}
}
