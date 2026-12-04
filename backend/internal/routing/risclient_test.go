package routing

import (
	"context"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testRISConfig(url string) risConfig {
	return risConfig{
		url:             url,
		client:          "netpulse-test",
		maxMessageBytes: 64 << 10,
		silenceTimeout:  5 * time.Second,
		pingInterval:    time.Second,
		dialTimeout:     5 * time.Second,
		backoffMin:      10 * time.Millisecond,
		backoffMax:      50 * time.Millisecond,
		backoffReset:    time.Minute,
	}
}

type clientHarness struct {
	c      *risClient
	cancel context.CancelFunc
	done   chan error

	mu       sync.Mutex
	messages []Message
	gaps     []time.Duration
}

func startClient(t *testing.T, cfg risConfig, subs []Subscription) *clientHarness {
	t.Helper()
	h := &clientHarness{done: make(chan error, 1)}
	h.c = newRISClient(cfg, testLogger(), risCallbacks{
		onMessage: func(m *Message) {
			h.mu.Lock()
			h.messages = append(h.messages, *m)
			h.mu.Unlock()
		},
		onConnect: func(gap time.Duration) {
			h.mu.Lock()
			h.gaps = append(h.gaps, gap)
			h.mu.Unlock()
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.c.SetSubscriptions(ctx, subs)
	go func() { h.done <- h.c.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(15 * time.Second):
			t.Error("client did not stop")
		}
	})
	return h
}

func (h *clientHarness) events() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.messages {
		n += len(m.Events)
	}
	return n
}

var watchSubs = []Subscription{
	{Type: "UPDATE", Prefix: "203.0.113.0/24", MoreSpecific: true},
	{Type: "UPDATE", Prefix: "2001:db8::/32", MoreSpecific: true},
	{Type: "UPDATE", Host: "rrc00"},
	{Type: "RIS_PEER_STATE"},
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestRISClientSubscribes(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), watchSubs)
	conn := srv.conn(0)
	waitUntil(t, 5*time.Second, "four acknowledged subscriptions", func() bool { return h.c.status().Acknowledged == 4 })

	// The client identifies itself in the URL, as the manual asks, and in
	// the User-Agent.
	if conn.client != "netpulse-test" || conn.userAgent != "netpulse-test" {
		t.Errorf("client %q, user agent %q", conn.client, conn.userAgent)
	}
	want := []string{
		`{"host":"rrc00","type":"UPDATE"}`,
		`{"lessSpecific":false,"moreSpecific":true,"prefix":"2001:db8::/32","type":"UPDATE"}`,
		`{"lessSpecific":false,"moreSpecific":true,"prefix":"203.0.113.0/24","type":"UPDATE"}`,
		`{"type":"RIS_PEER_STATE"}`,
	}
	if got := sorted(conn.subscribed()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("subscriptions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Every subscription asks for acknowledgements and no raw BGP message.
	for _, m := range conn.messages("ris_subscribe") {
		if !strings.Contains(string(m.Data), `"socketOptions":{"acknowledge":true,"includeRaw":false}`) {
			t.Errorf("socketOptions missing: %s", m.Data)
		}
	}
	st := h.c.status()
	if st.State != risConnected || st.Wanted != 4 || st.Sent != 4 || st.Connects != 1 || st.ConnectedSince.IsZero() {
		t.Errorf("status %+v", st)
	}
}

func TestRISClientDeliversMessages(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), watchSubs)
	conn := srv.conn(0)
	samples := loadSamples(t)
	want := 0
	for _, raw := range samples {
		msg, _ := ParseMessage(raw)
		want += len(msg.Events)
		if err := conn.send(string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 5*time.Second, "all sample events", func() bool { return h.events() == want })
	st := h.c.status()
	// ris_error is counted and remembered, and does not end the connection.
	if st.RISErrors != 3 || !strings.HasPrefix(st.LastError, "ris_error: ") || st.State != risConnected {
		t.Errorf("ris errors %d, last error %q, state %s", st.RISErrors, st.LastError, st.State)
	}
	if st.Messages < uint64(len(samples)) || st.Bytes == 0 || st.LastMessageAt.IsZero() || st.ParseErrors != 0 {
		t.Errorf("status %+v", st)
	}
	if err := conn.send("not json"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "a counted parse error", func() bool { return h.c.status().ParseErrors == 1 })
	if srv.connCount() != 1 {
		t.Errorf("%d connections, want 1", srv.connCount())
	}
}

func TestRISClientChangesSubscriptionsWithoutReconnect(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), watchSubs)
	conn := srv.conn(0)
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return h.c.status().Acknowledged == 4 })

	next := []Subscription{
		watchSubs[0], // kept
		watchSubs[2], // kept
		watchSubs[3], // kept
		{Type: "UPDATE", Prefix: "198.51.100.0/24", MoreSpecific: true}, // new
	}
	h.c.SetSubscriptions(context.Background(), next)
	waitUntil(t, 5*time.Second, "the new subscription", func() bool { return len(conn.messages("ris_subscribe")) == 5 })
	waitUntil(t, 5*time.Second, "the unsubscribe", func() bool { return len(conn.messages("ris_unsubscribe")) == 1 })

	// ris_unsubscribe must repeat the filter exactly as it was subscribed.
	unsub := string(conn.messages("ris_unsubscribe")[0].Data)
	if unsub != `{"lessSpecific":false,"moreSpecific":true,"prefix":"2001:db8::/32","type":"UPDATE"}` {
		t.Errorf("unsubscribe %s", unsub)
	}
	added := conn.subscribed()[4]
	if added != `{"lessSpecific":false,"moreSpecific":true,"prefix":"198.51.100.0/24","type":"UPDATE"}` {
		t.Errorf("added %s", added)
	}
	// Setting the same set again sends nothing.
	h.c.SetSubscriptions(context.Background(), next)
	time.Sleep(50 * time.Millisecond)
	if n := len(conn.messages("")); n != 6 {
		t.Errorf("%d client messages, want 6", n)
	}
	st := h.c.status()
	if srv.connCount() != 1 || st.Connects != 1 || st.Sent != 4 || st.Wanted != 4 {
		t.Errorf("connections %d, status %+v", srv.connCount(), st)
	}
}

func TestRISClientReconnectsAndResubscribes(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), watchSubs)
	first := srv.conn(0)
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return h.c.status().Acknowledged == 4 })

	first.drop()
	second := srv.conn(1)
	waitUntil(t, 5*time.Second, "resubscription", func() bool { return len(second.subscribed()) == 4 })
	if a, b := strings.Join(sorted(first.subscribed()), "\n"), strings.Join(sorted(second.subscribed()), "\n"); a != b {
		t.Errorf("subscriptions differ after reconnect:\n%s\n---\n%s", a, b)
	}
	waitUntil(t, 5*time.Second, "connected state", func() bool { return h.c.status().State == risConnected })
	st := h.c.status()
	if st.Connects != 2 || st.Disconnects != 1 || st.LastError == "" {
		t.Errorf("status %+v", st)
	}
	h.mu.Lock()
	gaps := append([]time.Duration(nil), h.gaps...)
	h.mu.Unlock()
	if len(gaps) != 2 || gaps[0] != 0 || gaps[1] <= 0 {
		t.Errorf("gaps %v: the first connection has no gap, the second one has", gaps)
	}

	// Messages flow on the new connection.
	if err := second.send(string(sampleByID(t, "89.234.186.6-01a23de683d20004"))); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "an event after the reconnect", func() bool { return h.events() == 1 })
}

func TestRISClientKeepsRetryingWhileServerIsDown(t *testing.T) {
	// A port that was free a moment ago and has no listener now.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	h := startClient(t, testRISConfig("ws://"+addr+"/v1/ws/"), watchSubs)
	waitUntil(t, 10*time.Second, "several failed attempts", func() bool { return h.c.status().Disconnects >= 3 })
	st := h.c.status()
	if st.State != risReconnecting && st.State != risConnecting {
		t.Errorf("state %s", st.State)
	}
	if st.Connects != 0 || !strings.Contains(st.LastError, "dial RIS Live") {
		t.Errorf("status %+v", st)
	}
}

func TestRISClientDetectsSilentConnection(t *testing.T) {
	srv := newFakeRIS(t)
	cfg := testRISConfig(srv.URL())
	cfg.silenceTimeout = 300 * time.Millisecond
	cfg.pingInterval = 80 * time.Millisecond
	h := startClient(t, cfg, watchSubs)
	first := srv.conn(0)
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return h.c.status().Acknowledged == 4 })

	// A quiet but healthy connection: pings are answered, nothing is reset.
	time.Sleep(700 * time.Millisecond)
	st := h.c.status()
	if st.SilentResets != 0 || srv.connCount() != 1 || st.PingsSent == 0 || st.Pongs == 0 {
		t.Fatalf("healthy quiet connection: resets %d, connections %d, pings %d, pongs %d", st.SilentResets, srv.connCount(), st.PingsSent, st.Pongs)
	}
	if len(first.messages("ping")) == 0 {
		t.Error("server saw no ping")
	}

	// Now the server stops answering: the TCP connection stays open, but
	// nothing arrives any more.
	srv.setMute(true)
	waitUntil(t, 5*time.Second, "a reset of the silent connection", func() bool { return h.c.status().SilentResets == 1 })
	srv.setMute(false)
	second := srv.conn(1)
	waitUntil(t, 5*time.Second, "resubscription", func() bool { return len(second.subscribed()) == 4 })
	if got := h.c.status().LastError; !strings.Contains(got, "silence timeout") {
		t.Errorf("last error %q", got)
	}
}

func TestRISClientOrderlyShutdown(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), watchSubs)
	conn := srv.conn(0)
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return h.c.status().Acknowledged == 4 })

	start := time.Now()
	h.cancel()
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("Run returned %v", err)
		}
		h.done <- nil // for the cleanup
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("shutdown took %s", d)
	}
	select {
	case <-conn.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not see the connection close")
	}
	// A close frame with "normal closure", not a dropped TCP connection.
	if got := conn.status(); got != websocket.StatusNormalClosure {
		t.Errorf("close status %d, want %d", got, websocket.StatusNormalClosure)
	}
	if st := h.c.status(); st.State != risStopped {
		t.Errorf("state %s", st.State)
	}
	if srv.connCount() != 1 {
		t.Errorf("%d connections", srv.connCount())
	}
}

func TestRISClientStaysIdleWithoutSubscriptions(t *testing.T) {
	srv := newFakeRIS(t)
	h := startClient(t, testRISConfig(srv.URL()), nil)
	time.Sleep(100 * time.Millisecond)
	if srv.connCount() != 0 || h.c.status().State != risIdle {
		t.Fatalf("connections %d, state %s: no connection is held without subscriptions", srv.connCount(), h.c.status().State)
	}
	h.c.SetSubscriptions(context.Background(), watchSubs[:1])
	conn := srv.conn(0)
	waitUntil(t, 5*time.Second, "subscription", func() bool { return len(conn.subscribed()) == 1 })
}

func TestRISClientBoundsMessageSize(t *testing.T) {
	srv := newFakeRIS(t)
	cfg := testRISConfig(srv.URL())
	cfg.maxMessageBytes = 4096
	h := startClient(t, cfg, watchSubs)
	first := srv.conn(0)
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return h.c.status().Acknowledged == 4 })
	_ = first.send(`{"type":"ris_message","data":{"padding":"` + strings.Repeat("x", 8192) + `"}}`)
	// The oversized message is never buffered: the connection is dropped
	// and a new one is made.
	second := srv.conn(1)
	waitUntil(t, 5*time.Second, "resubscription", func() bool { return len(second.subscribed()) == 4 })
	if h.events() != 0 {
		t.Error("events from an oversized message")
	}
}

func TestBackoffDelay(t *testing.T) {
	min, max := time.Second, 5*time.Minute
	prevUpper := time.Duration(0)
	for attempt := 0; attempt < 14; attempt++ {
		upper := min << attempt
		if upper > max {
			upper = max
		}
		lowSeen, highSeen := upper, time.Duration(0)
		for i := 0; i < 200; i++ {
			d := backoffDelay(min, max, attempt)
			if d < upper/2 || d > upper {
				t.Fatalf("attempt %d: delay %s outside [%s, %s]", attempt, d, upper/2, upper)
			}
			if d < lowSeen {
				lowSeen = d
			}
			if d > highSeen {
				highSeen = d
			}
		}
		if highSeen == lowSeen {
			t.Errorf("attempt %d: no jitter", attempt)
		}
		if upper < prevUpper {
			t.Errorf("attempt %d: upper bound shrank", attempt)
		}
		prevUpper = upper
	}
	if d := backoffDelay(min, max, 1000); d > max {
		t.Errorf("delay %s above the maximum", d)
	}
}

func TestSubscriptionJSON(t *testing.T) {
	tests := []struct {
		sub  Subscription
		want string
	}{
		{Subscription{}, `{}`},
		{Subscription{Host: "rrc01", Type: "UPDATE", Require: "announcements", Path: "64496,64497$"}, `{"host":"rrc01","path":"64496,64497$","require":"announcements","type":"UPDATE"}`},
		{Subscription{Prefix: "203.0.113.0/24", MoreSpecific: true, LessSpecific: true}, `{"lessSpecific":true,"moreSpecific":true,"prefix":"203.0.113.0/24"}`},
		{Subscription{Peer: "192.0.2.1", MoreSpecific: true}, `{"peer":"192.0.2.1"}`},
	}
	for _, tc := range tests {
		if got := tc.sub.String(); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}
