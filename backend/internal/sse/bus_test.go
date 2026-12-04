package sse

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// fakeBus is NATS for unit tests: every subscriber of every broker that
// shares it receives every message.
type fakeBus struct {
	mu     sync.Mutex
	subs   map[int]fakeSub
	next   int
	claims map[string]bool
	down   atomic.Bool
}

type fakeSub struct {
	pattern string
	fn      func(string, []byte)
}

func newFakeBus() *fakeBus { return &fakeBus{subs: map[int]fakeSub{}, claims: map[string]bool{}} }

func matches(pattern, subject string) bool {
	if p, ok := strings.CutSuffix(pattern, ">"); ok {
		return strings.HasPrefix(subject, p)
	}
	return pattern == subject
}

func (f *fakeBus) Subscribe(_ context.Context, subject string, fn func(string, []byte)) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.next
	f.next++
	f.subs[id] = fakeSub{subject, fn}
	return func() {
		f.mu.Lock()
		delete(f.subs, id)
		f.mu.Unlock()
	}, nil
}

func (f *fakeBus) Publish(_ context.Context, subject string, data []byte) error {
	if f.down.Load() {
		return bus.ErrUnavailable
	}
	f.mu.Lock()
	var fns []func(string, []byte)
	for _, s := range f.subs {
		if matches(s.pattern, subject) {
			fns = append(fns, s.fn)
		}
	}
	f.mu.Unlock()
	for _, fn := range fns {
		fn(subject, data)
	}
	return nil
}

func (f *fakeBus) Claim(_ context.Context, key string) (bool, error) {
	if f.down.Load() {
		return false, bus.ErrUnavailable
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claims[key] {
		return false, nil
	}
	f.claims[key] = true
	return true, nil
}

func (f *fakeBus) Connected() bool { return !f.down.Load() }

func attach(t *testing.T, b *Broker, src Bus) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := b.Attach(ctx, src, "np.live"); err != nil {
		t.Fatal(err)
	}
	if err := b.Attach(ctx, src, "np.live"); err == nil {
		t.Fatal("a second Attach must fail")
	}
}

func TestTriggersReplaceFastPolling(t *testing.T) {
	b := NewBroker(Options{})
	var calls atomic.Int32
	var seen []string
	var mu sync.Mutex
	b.AddPoll(Poll{
		Name: "incident", Every: time.Second, Reconcile: time.Hour,
		Triggers: []string{"np.events.incident.>"}, Debounce: 20 * time.Millisecond,
		OnMessage: func(subject string, data []byte) {
			mu.Lock()
			seen = append(seen, subject+" "+string(data))
			mu.Unlock()
		},
		Fn: func(context.Context) ([]Event, error) {
			n := calls.Add(1)
			return []Event{ev("incident", fmt.Sprintf(`{"run":%d}`, n), false)}, nil
		},
	})
	fb := newFakeBus()
	attach(t, b, fb)
	pub, _ := serve(t, b)

	// Without clients a trigger does nothing.
	_ = fb.Publish(context.Background(), "np.events.incident.created", []byte(`{}`))
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("a trigger ran a poll without clients")
	}

	c, _, _ := stream(t, pub, nil)
	if m := next(t, c, "incident"); m.data != `{"run":1}` {
		t.Fatalf("first run when the client connects: %+v", m)
	}
	// The bus is up: the one second timer does not run the poll.
	time.Sleep(2200 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d runs on the timer while the bus is up", n)
	}
	// A burst of triggers is one run.
	for range 5 {
		_ = fb.Publish(context.Background(), "np.events.incident.updated", []byte(`{"id":"i1"}`))
	}
	if m := next(t, c, "incident"); m.data != `{"run":2}` {
		t.Fatalf("triggered run: %+v", m)
	}
	time.Sleep(100 * time.Millisecond)
	if n := calls.Load(); n != 2 {
		t.Fatalf("five triggers gave %d runs", n-1)
	}
	mu.Lock()
	if len(seen) != 5 || seen[0] != `np.events.incident.updated {"id":"i1"}` {
		t.Errorf("OnMessage saw %q", seen)
	}
	mu.Unlock()

	// The bus goes down: the poll falls back to its timer.
	fb.down.Store(true)
	next(t, c, "incident")
	next(t, c, "incident")
	if n := calls.Load(); n < 4 {
		t.Fatalf("%d runs after the bus went down", n)
	}
}

func TestReconcileTimer(t *testing.T) {
	b := NewBroker(Options{})
	var calls atomic.Int32
	b.AddPoll(Poll{Name: "nodes", Every: time.Second, Reconcile: 2 * time.Second,
		Fn: func(context.Context) ([]Event, error) { calls.Add(1); return nil, nil }})
	attach(t, b, newFakeBus())
	pub, _ := serve(t, b)
	c, _, _ := stream(t, pub, nil)
	next(t, c, "heartbeat")
	time.Sleep(4300 * time.Millisecond)
	// One run at connect, then every 2 s instead of every second.
	if n := calls.Load(); n < 2 || n > 4 {
		t.Fatalf("%d runs in 4.3 s with a reconcile interval of 2 s", n)
	}
}

// Two processes share one bus. A shared poll runs in one of them per
// interval, and the clients of both receive every event.
func TestSharedPollRunsOncePerInterval(t *testing.T) {
	fb := newFakeBus()
	var runs atomic.Int32
	var streams []<-chan message
	for i := range 2 {
		b := NewBroker(Options{})
		b.AddPoll(Poll{Name: "stats", Every: time.Second, Shared: true, Fn: func(context.Context) ([]Event, error) {
			n := runs.Add(1)
			return []Event{ev("stats", fmt.Sprintf(`{"run":%d,"process":%d}`, n, i), false)}, nil
		}})
		attach(t, b, fb)
		pub, _ := serve(t, b)
		c, _, _ := stream(t, pub, nil)
		streams = append(streams, c)
	}
	start := time.Now()
	got := make([][]string, 2)
	for i, c := range streams {
		for range 3 {
			got[i] = append(got[i], next(t, c, "stats").data)
		}
	}
	elapsed := time.Since(start)
	intervals := int32(elapsed/time.Second) + 2
	if n := runs.Load(); n > intervals {
		t.Fatalf("%d runs in %v: the shared poll ran in both processes", n, elapsed)
	}
	if common(got[0], got[1]) < 2 {
		t.Fatalf("the processes forwarded different events: %v / %v", got[0], got[1])
	}

	// Without the bus each process runs the poll for itself.
	fb.down.Store(true)
	before := runs.Load()
	next(t, streams[0], "stats")
	next(t, streams[1], "stats")
	time.Sleep(1100 * time.Millisecond)
	if runs.Load()-before < 3 {
		t.Fatalf("%d local runs in about two intervals of two processes", runs.Load()-before)
	}
}

func TestDroppedClientGetsRetryHint(t *testing.T) {
	b := NewBroker(Options{RetryAfterDrop: 20 * time.Second})
	pub, _ := serve(t, b)
	resp, err := http.Get(pub)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Scan() // retry: 5000
	waitFor(t, "client", func() bool { return b.Clients() == 1 })
	b.Close()
	found := false
	for sc.Scan() {
		if sc.Text() == "retry: 20000" {
			found = true
		}
	}
	if !found {
		t.Fatal("no retry hint after the drop")
	}
}

func TestClientByteBound(t *testing.T) {
	b := NewBroker(Options{ClientBuffer: 100, ClientBytes: 100, MaxEventBytes: 64})
	slow := &client{ch: make(chan Event, 100), dropped: make(chan struct{})}
	b.mu.Lock()
	b.clients[slow] = struct{}{}
	b.mu.Unlock()
	b.Publish(ev("stats", `{"pad":"`+strings.Repeat("x", 80)+`"}`, false)) // larger than MaxEventBytes: dropped
	if len(slow.ch) != 0 {
		t.Fatal("an event above MaxEventBytes was queued")
	}
	for range 3 {
		b.Publish(ev("stats", `{"pad":"`+strings.Repeat("x", 30)+`"}`, false)) // 41 bytes each
	}
	select {
	case <-slow.dropped:
	default:
		t.Fatalf("a client with %d queued bytes must be dropped", slow.queued.Load())
	}
	if b.Dropped() != 1 || len(slow.ch) != 2 {
		t.Fatalf("dropped %d, queued %d events", b.Dropped(), len(slow.ch))
	}
}

// Integration: two API processes attached to one NATS (throwaway prefix).
// A trigger published by a producer reaches both, and a shared poll runs in
// one of them per interval while the clients of both receive its events.
func TestTwoProcessesOverNATS(t *testing.T) {
	url, prefix := testdb.NATS(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var producer *bus.Bus
	var shared atomic.Int32
	var triggered [2]atomic.Int32
	var streams []<-chan message
	for i := range 2 {
		bb, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: logger})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			bb.DeleteStreams(c)
			bb.Close()
		})
		if err := bb.EnsureStreams(ctx); err != nil {
			t.Fatal(err)
		}
		producer = bb
		live, err := bb.Live(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b := NewBroker(Options{})
		b.AddPoll(Poll{Name: "incident", Every: time.Second, Reconcile: time.Hour, Triggers: []string{bus.SubjectIncidentEvents + ".>"},
			Fn: func(context.Context) ([]Event, error) {
				n := triggered[i].Add(1)
				if n == 1 {
					return nil, nil // the run at connect
				}
				return []Event{ev("incident", fmt.Sprintf(`{"process":%d}`, i), false)}, nil
			}})
		b.AddPoll(Poll{Name: "stats", Every: time.Second, Shared: true, Fn: func(context.Context) ([]Event, error) {
			return []Event{ev("stats", fmt.Sprintf(`{"run":%d}`, shared.Add(1)), false)}, nil
		}})
		actx, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		if err := b.Attach(actx, live, bus.SubjectLive); err != nil {
			t.Fatal(err)
		}
		pub, _ := serve(t, b)
		c, _, _ := stream(t, pub, nil)
		next(t, c, "heartbeat")
		streams = append(streams, c)
	}
	waitFor(t, "first runs", func() bool { return triggered[0].Load() == 1 && triggered[1].Load() == 1 })

	// The incident engine publishes on the stored event stream.
	if err := producer.Publish(ctx, bus.SubjectIncidentEvents+".created", map[string]string{"id": "i1"}); err != nil {
		t.Fatal(err)
	}
	for i, c := range streams {
		if m := next(t, c, "incident"); m.data != fmt.Sprintf(`{"process":%d}`, i) {
			t.Fatalf("process %d: %+v", i, m)
		}
	}

	start := time.Now()
	var got [2][]string
	for i, c := range streams {
		for range 3 {
			got[i] = append(got[i], next(t, c, "stats").data)
		}
	}
	if n, limit := shared.Load(), int32(time.Since(start)/time.Second)+3; n > limit {
		t.Fatalf("%d shared runs in %v", n, time.Since(start))
	}
	// Both processes forward the same events.
	if common(got[0][:], got[1][:]) < 2 {
		t.Fatalf("the processes forwarded different events: %v / %v", got[0], got[1])
	}
}

func common(a, b []string) int {
	n := 0
	for _, x := range a {
		for _, y := range b {
			if x == y {
				n++
			}
		}
	}
	return n
}
