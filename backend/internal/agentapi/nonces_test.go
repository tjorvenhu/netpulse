package agentapi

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

// memNonces is a shared store in memory: several API instances of one test
// hold the same value.
type memNonces struct {
	mu   sync.Mutex
	seen map[string]bool
	err  error
}

func (m *memNonces) Claim(_ context.Context, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	if m.seen[key] {
		return false, nil
	}
	m.seen[key] = true
	return true, nil
}

// busNonces is the store the server wires: a JetStream bucket.
type busNonces struct{ s *bus.Store }

func (b busNonces) Claim(ctx context.Context, key string) (bool, error) {
	won, _, err := b.s.Claim(ctx, bus.StoreKey(key), nil)
	return won, err
}

// twoControllers returns two API instances that accept the same node, each
// with its own process-local nonce cache.
func twoControllers(t *testing.T, store func(i int) NonceStore) (*authFixture, *authFixture) {
	f1, f2 := newAuthFixture(t), newAuthFixture(t)
	f2.nodeID, f2.priv, f2.node, f2.keys = f1.nodeID, f1.priv, f1.node, f1.keys
	f2.clock = f1.clock
	f2.api.clock = f1.clock
	f1.api.d.Nonces, f2.api.d.Nonces = store(0), store(1)
	return f1, f2
}

func TestReplayRefusedByAnotherController(t *testing.T) {
	shared := &memNonces{seen: map[string]bool{}}
	f1, f2 := twoControllers(t, func(int) NonceStore { return shared })

	first := reqOpts{body: []byte(`{"seq":1}`)}
	first.nonce = newNonce()
	if status, _, _ := f1.do(t, f1.request(first)); status != 200 {
		t.Fatalf("first request: %d", status)
	}
	// The captured request is replayed against the other process.
	if status, code, _ := f2.do(t, f2.request(first)); status != 401 || code != CodeReplay {
		t.Fatalf("replay at the second controller: %d %s", status, code)
	}
	if f2.calls != 0 {
		t.Fatal("the replay reached the handler")
	}
	// The same nonce of another node is no replay: the scope is the node.
	other := newAuthFixture(t)
	other.api.d.Nonces = shared
	if status, _, _ := other.do(t, other.request(reqOpts{body: []byte(`{}`), nonce: first.nonce})); status != 200 {
		t.Fatalf("another node with the same nonce: %d", status)
	}

	// Without the shared store, each process only knows its own nonces.
	g1, g2 := twoControllers(t, func(int) NonceStore { return nil })
	again := reqOpts{body: []byte(`{}`), nonce: newNonce()}
	if status, _, _ := g1.do(t, g1.request(again)); status != 200 {
		t.Fatal(status)
	}
	if status, _, _ := g2.do(t, g2.request(again)); status != 200 {
		t.Fatalf("without a shared store the second process cannot know the nonce: %d", status)
	}
}

func TestNonceStoreFailureFallsBackToLocal(t *testing.T) {
	shared := &memNonces{seen: map[string]bool{}, err: errors.New("nats down")}
	f := newAuthFixture(t)
	f.api.d.Nonces = shared
	req := reqOpts{body: []byte(`{}`), nonce: newNonce()}
	if status, _, _ := f.do(t, f.request(req)); status != 200 {
		t.Fatalf("a failing shared store must not refuse requests: %d", status)
	}
	// The local cache still refuses the replay in this process.
	if status, code, _ := f.do(t, f.request(req)); status != 401 || code != CodeReplay {
		t.Fatalf("local replay: %d %s", status, code)
	}
}

// Integration: two controllers, each with its own NATS connection to the
// same throwaway bucket.
func TestReplayRefusedAcrossControllersOverNATS(t *testing.T) {
	url, prefix := testdb.NATS(t)
	ctx := context.Background()
	stores := make([]NonceStore, 2)
	for i := range stores {
		b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			b.DeleteStores(c)
			b.Close()
		})
		s, err := b.Store(ctx, bus.BucketNonces, bus.StoreOptions{TTL: NonceTTL})
		if err != nil {
			t.Fatal(err)
		}
		stores[i] = busNonces{s}
	}
	f1, f2 := twoControllers(t, func(i int) NonceStore { return stores[i] })
	for i := range 3 {
		req := reqOpts{body: []byte(`{}`), nonce: newNonce()}
		a, b := f1, f2
		if i%2 == 1 {
			a, b = f2, f1
		}
		if status, _, _ := a.do(t, a.request(req)); status != 200 {
			t.Fatalf("request %d: %d", i, status)
		}
		if status, code, _ := b.do(t, b.request(req)); status != 401 || code != CodeReplay {
			t.Fatalf("replay %d at the other controller: %d %s", i, status, code)
		}
	}
}
