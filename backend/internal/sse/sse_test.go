package sse

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type message struct{ id, event, data string }

// stream opens an SSE connection and delivers parsed messages.
func stream(t *testing.T, url string, header map[string]string) (<-chan message, context.CancelFunc, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out := make(chan message, 256)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var m message
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if m.event != "" {
					out <- m
				}
				m = message{}
			case strings.HasPrefix(line, "id: "):
				m.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				m.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				m.data += line[6:]
			}
		}
	}()
	t.Cleanup(cancel)
	return out, cancel, resp
}

func next(t *testing.T, ch <-chan message, event string) message {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed while waiting for %q", event)
			}
			if m.event == event {
				return m
			}
		case <-timeout:
			t.Fatalf("no %q event within 5 s", event)
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func serve(t *testing.T, b *Broker) (public, admin string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("GET /public", b.Handler(HandlerOptions{}))
	mux.Handle("GET /admin", b.Handler(HandlerOptions{Internal: true}))
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { b.Close(); srv.Close() })
	return srv.URL + "/public", srv.URL + "/admin"
}

func ev(typ, data string, internal bool) Event {
	return Event{Type: typ, Data: json.RawMessage(data), Internal: internal}
}

func TestFanOutAndAudience(t *testing.T) {
	b := NewBroker(Options{})
	pub, adm := serve(t, b)
	pc, _, resp := stream(t, pub, nil)
	ac, _, _ := stream(t, adm, nil)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	// Both streams start with a heartbeat.
	if hb := next(t, pc, "heartbeat"); !strings.Contains(hb.data, `"at":"`) {
		t.Fatalf("heartbeat: %+v", hb)
	}
	next(t, ac, "heartbeat")
	waitFor(t, "two clients", func() bool { return b.Clients() == 2 })

	b.Publish(ev("node", `{"id":"n1","name":"DE-FRA-RES-001"}`, true))
	b.Publish(ev("stats", `{"nodes_online":3}`, false))
	b.Publish(ev("bad\nevent: stats", `{}`, false)) // must be ignored

	if m := next(t, ac, "node"); !strings.Contains(m.data, "DE-FRA-RES-001") || m.id == "" {
		t.Fatalf("admin stream: %+v", m)
	}
	next(t, ac, "stats")
	// The public stream gets the stats event and never the node event.
	m := next(t, pc, "stats")
	if m.data != `{"nodes_online":3}` {
		t.Fatalf("public stats: %+v", m)
	}
	b.Publish(ev("incident", `{"id":"i1"}`, false))
	for {
		m := next(t, pc, "incident")
		if strings.Contains(m.data, "DE-FRA") {
			t.Fatal("internal event reached the public stream")
		}
		break
	}
	select {
	case m := <-pc:
		if m.event == "node" {
			t.Fatal("internal event reached the public stream")
		}
	default:
	}
}

func TestEventFilterAndReplay(t *testing.T) {
	b := NewBroker(Options{})
	pub, _ := serve(t, b)
	c1, cancel, _ := stream(t, pub+"?events=incident", nil)
	next(t, c1, "heartbeat")
	b.Publish(ev("stats", `{"n":1}`, false))
	b.Publish(ev("incident", `{"n":2}`, false))
	first := next(t, c1, "incident")
	if first.data != `{"n":2}` {
		t.Fatalf("filtered stream: %+v", first)
	}
	cancel()
	waitFor(t, "client gone", func() bool { return b.Clients() == 0 })

	// Events published while the client is away are replayed on reconnect.
	b.Publish(ev("incident", `{"n":3}`, false))
	b.Publish(ev("node", `{"n":4}`, true))
	b.Publish(ev("incident", `{"n":5}`, false))
	c2, _, _ := stream(t, pub, map[string]string{"Last-Event-ID": first.id})
	if m := next(t, c2, "incident"); m.data != `{"n":3}` {
		t.Fatalf("replay: %+v", m)
	}
	if m := next(t, c2, "incident"); m.data != `{"n":5}` {
		t.Fatalf("replay: %+v", m)
	}
	// An ID of another process run is ignored without error.
	c3, _, resp := stream(t, pub, map[string]string{"Last-Event-ID": "zzz-1"})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	next(t, c3, "heartbeat")
}

func TestPerIPCap(t *testing.T) {
	b := NewBroker(Options{MaxPerIP: 2})
	pub, _ := serve(t, b)
	a, _, _ := stream(t, pub, nil)
	c, cancel, _ := stream(t, pub, nil)
	next(t, a, "heartbeat")
	next(t, c, "heartbeat")
	resp, err := http.Get(pub)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" || resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("third stream: %d %v", resp.StatusCode, resp.Header)
	}
	cancel()
	waitFor(t, "slot freed", func() bool { return b.Clients() == 1 })
	d, _, resp2 := stream(t, pub, nil)
	if resp2.StatusCode != 200 {
		t.Fatalf("after one stream closed: %d", resp2.StatusCode)
	}
	next(t, d, "heartbeat")
}

func TestSlowClientIsDropped(t *testing.T) {
	b := NewBroker(Options{ClientBuffer: 4})
	// A client that never reads: register it directly.
	slow := &client{ch: make(chan Event, 4), dropped: make(chan struct{})}
	fast := &client{ch: make(chan Event, 4), dropped: make(chan struct{})}
	b.mu.Lock()
	b.clients[slow] = struct{}{}
	b.clients[fast] = struct{}{}
	b.mu.Unlock()
	for i := 0; i < 10; i++ {
		b.Publish(ev("stats", `{}`, false))
		<-fast.ch
	}
	select {
	case <-slow.dropped:
	default:
		t.Fatal("a client with a full buffer must be dropped")
	}
	select {
	case <-fast.dropped:
		t.Fatal("a client that keeps up must stay")
	default:
	}
	if b.Clients() != 1 {
		t.Fatalf("%d clients", b.Clients())
	}
}

func TestHeartbeatAndPollers(t *testing.T) {
	b := NewBroker(Options{Heartbeat: 50 * time.Millisecond})
	var calls atomic.Int32
	b.AddPoller("stats", time.Second, func(ctx context.Context) ([]Event, error) {
		n := calls.Add(1)
		return []Event{ev("stats", `{"poll":`+string(rune('0'+n))+`}`, false)}, nil
	})
	b.AddPoller("broken", time.Second, func(ctx context.Context) ([]Event, error) { panic("boom") })
	pub, _ := serve(t, b)
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("pollers must not run without clients")
	}
	c, cancel, _ := stream(t, pub, nil)
	next(t, c, "heartbeat")
	if m := next(t, c, "stats"); m.data != `{"poll":1}` {
		t.Fatalf("polled event: %+v", m)
	}
	next(t, c, "heartbeat")
	next(t, c, "heartbeat")
	if m := next(t, c, "stats"); m.data != `{"poll":2}` {
		t.Fatalf("second poll: %+v", m)
	}
	cancel()
	waitFor(t, "client gone", func() bool { return b.Clients() == 0 })
	n := calls.Load()
	time.Sleep(1200 * time.Millisecond)
	if calls.Load() > n+1 {
		t.Fatal("pollers must stop when the last client leaves")
	}
}

type chanSource chan Event

func (c chanSource) Subscribe(ctx context.Context, subjects ...string) (<-chan Event, error) {
	return c, nil
}

func TestExternalSource(t *testing.T) {
	b := NewBroker(Options{})
	pub, _ := serve(t, b)
	src := make(chanSource, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := b.Attach(ctx, src, "np.events.>"); err != nil {
		t.Fatal(err)
	}
	c, _, _ := stream(t, pub, nil)
	next(t, c, "heartbeat")
	src <- ev("routing", `{"kind":"origin_change"}`, false)
	if m := next(t, c, "routing"); m.data != `{"kind":"origin_change"}` {
		t.Fatalf("event from the source: %+v", m)
	}
}
