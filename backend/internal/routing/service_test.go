package routing

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/coder/websocket"
)

// risUpdate builds a RIS Live UPDATE message as the service sends it: peer i
// of the collector announces and withdraws the given prefixes. path is the
// AS path behind the peer.
func risUpdate(collector string, i int, at time.Time, path []uint32, announce, withdraw []string) string {
	full := append([]uint32{peerASN(i)}, path...)
	data := map[string]any{
		"timestamp": float64(at.UnixMilli()) / 1000,
		"peer":      peerIP(collector, i).String(),
		"peer_asn":  fmt.Sprint(peerASN(i)),
		"id":        fmt.Sprintf("%s-%d-%d", collector, i, at.UnixNano()),
		"host":      collector + ".ripe.net",
		"type":      "UPDATE",
		"path":      []uint32{},
		"community": [][2]uint32{},
	}
	if len(announce) > 0 {
		data["path"] = full
		data["origin"] = "IGP"
		data["community"] = [][2]uint32{{3356, 100}}
		data["announcements"] = []map[string]any{{"next_hop": peerIP(collector, i).String(), "prefixes": announce}}
	}
	if len(withdraw) > 0 {
		data["withdrawals"] = withdraw
	}
	b, _ := json.Marshal(map[string]any{"type": "ris_message", "data": data})
	return string(b)
}

// failingClickHouse is a real ClickHouse client that points at a port where
// nothing listens: every write fails the way it does when ClickHouse is down.
func failingClickHouse(t testing.TB) driver.Conn {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, DialTimeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func testOptions(ris *fakeRIS) Options {
	o := DefaultOptions()
	o.RISURL = "off"
	if ris != nil {
		o.RISURL = ris.URL()
	}
	o.RISClient = "netpulse-test"
	o.RPKIURL = "off"
	o.RIPEstatURL = "off"
	o.RISBackoffMin, o.RISBackoffMax = 10*time.Millisecond, 50*time.Millisecond
	o.RISSilenceTimeout, o.RISPingInterval = 5*time.Second, time.Second
	o.WriteInterval = 20 * time.Millisecond
	o.AggFlushInterval = 50 * time.Millisecond
	o.HealthInterval = 100 * time.Millisecond
	o.WatchlistRefresh = 200 * time.Millisecond
	return o
}

type testService struct {
	*Service
	t      *testing.T
	cancel context.CancelFunc
	done   chan error
}

// startService builds a service and runs it until the test ends.
func startService(t *testing.T, deps Deps) *testService {
	t.Helper()
	if deps.Log == nil {
		deps.Log = testLogger()
	}
	s, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testService{Service: s, t: t, cancel: cancel, done: make(chan error, 1)}
	go func() { ts.done <- s.Run(ctx) }()
	t.Cleanup(func() { ts.stop() })
	return ts
}

// stop cancels Run and waits for the orderly shutdown.
func (ts *testService) stop() {
	ts.t.Helper()
	ts.cancel()
	select {
	case err := <-ts.done:
		ts.done <- err
		if err != nil {
			ts.t.Errorf("Run returned %v", err)
		}
	case <-time.After(20 * time.Second):
		ts.t.Fatal("Run did not return within 20 s after cancel")
	}
}

// watchManually installs a watchlist without PostgreSQL.
func (ts *testService) watchManually(entries []WatchEntry) {
	ts.keeperMu.Lock()
	defer ts.keeperMu.Unlock()
	ts.setWatch(context.Background(), entries)
}

// blockProcessor stops the processor goroutine until the returned function
// is called, as a slow consumer would.
func (ts *testService) blockProcessor() (release func()) {
	ts.t.Helper()
	entered, gate := make(chan struct{}), make(chan struct{})
	ts.control(context.Background(), func(*engine, time.Time) []Notable {
		close(entered)
		<-gate
		return nil
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		ts.t.Fatal("processor did not pick up the control function")
	}
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	ts.t.Cleanup(release)
	return release
}

func manualWatch(prefix string, expected ...uint32) WatchEntry {
	return WatchEntry{ID: prefix, Prefix: netip.MustParsePrefix(prefix), ExpectedOrigins: expected, Origin: "manual", Label: "test"}
}

func TestServiceRunsWithoutWatchlistAndWithClickHouseDown(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.RISRawRowsPerSec = 1000
	opt.WriterGlobalRows = 50
	s := startService(t, Deps{Options: opt, ClickHouse: failingClickHouse(t)})

	conn := ris.conn(0)
	waitUntil(t, 5*time.Second, "the subscription of the global tier", func() bool { return len(conn.subscribed()) == 1 })
	if got := conn.subscribed()[0]; got != `{"host":"rrc00","type":"UPDATE"}` {
		t.Errorf("subscription %s", got)
	}
	if conn.client != "netpulse-test" || conn.userAgent != "netpulse-test" {
		t.Errorf("client identification: client=%q user-agent=%q", conn.client, conn.userAgent)
	}

	// 30 UPDATEs with five prefixes each: 150 events of the global tier.
	now := time.Now().Add(-2 * time.Minute)
	for m := 0; m < 30; m++ {
		var prefixes []string
		for p := 0; p < 5; p++ {
			prefixes = append(prefixes, fmt.Sprintf("198.%d.%d.0/24", 20+m, p))
		}
		if err := conn.send(risUpdate("rrc00", m%7, now, []uint32{3356, 64496}, prefixes, nil)); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 10*time.Second, "all events processed and the writer failing", func() bool {
		st := s.Status()
		return st.Events.Global == 150 && st.Writer.BufferedGlobal == 50 && st.Drops.GlobalWriter == 100 && st.Writer.Errors > 0
	})
	st := s.Status()
	if st.Connection != "connected" || st.Writer.LastError == "" || st.Writer.RowsGlobal != 0 {
		t.Errorf("connection %q, writer error %q, rows %d", st.Connection, st.Writer.LastError, st.Writer.RowsGlobal)
	}
	if st.WatchedPrefixes != 0 || st.Events.Watched != 0 || st.Drops.WatchedQueue != 0 {
		t.Errorf("watch tier is empty: %+v", st.Events)
	}
	// The rows the writer refused are kept as counts and retried.
	if st.Drops.AggregateLost != 0 || s.agg.events.Load() != 100 {
		t.Errorf("aggregate: lost %d, events %d", st.Drops.AggregateLost, s.agg.events.Load())
	}
	if st.MessagesPerSec < 0 || st.Messages < 31 || st.LastMessageAt.IsZero() || st.ConnectedSince.IsZero() {
		t.Errorf("status: %+v", st)
	}
	if st.RPKI.State != "disabled" || !st.State.Warmup {
		t.Errorf("rpki %q, warm-up %v", st.RPKI.State, st.State.Warmup)
	}

	// Orderly shutdown with ClickHouse still down: Run returns, the
	// WebSocket is closed with a normal close frame.
	s.stop()
	waitUntil(t, 5*time.Second, "the close frame", func() bool { return conn.status() == websocket.StatusNormalClosure })
	if got := s.Status().Connection; got != "stopped" {
		t.Errorf("connection after stop: %q", got)
	}
}

func TestServiceBackpressureDropsGlobalFirstAndCountsEverything(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.QueueGlobal = 4
	opt.QueueWatched = 64
	opt.RISRawRowsPerSec = 10
	s := startService(t, Deps{Options: opt}) // no ClickHouse: rows stay in the writer's buffer
	s.watchManually([]WatchEntry{manualWatch("193.0.0.0/21", 3333)})
	conn := ris.conn(0)
	waitUntil(t, 5*time.Second, "subscriptions", func() bool { return len(conn.subscribed()) == 5 })

	at := time.Now().Add(-2 * time.Minute)
	release := s.blockProcessor()
	// While the processor is stuck: 20 UPDATEs of the global tier with
	// three prefixes each, 10 UPDATEs of the watched prefix from a collector
	// outside the global tier, and one UPDATE that carries the watched
	// prefix together with two prefixes nobody asked for.
	for m := 0; m < 20; m++ {
		prefixes := []string{fmt.Sprintf("198.%d.0.0/24", 20+m), fmt.Sprintf("198.%d.1.0/24", 20+m), fmt.Sprintf("2a00:%x::/32", 0x1000+m)}
		if err := conn.send(risUpdate("rrc00", m, at, []uint32{3356, 64496}, prefixes, nil)); err != nil {
			t.Fatal(err)
		}
	}
	for m := 0; m < 10; m++ {
		if err := conn.send(risUpdate("rrc01", m, at, []uint32{3356, 3333}, []string{"193.0.0.0/21"}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.send(risUpdate("rrc01", 99, at, []uint32{3356, 3333}, []string{"193.0.0.0/21", "198.99.0.0/24"}, []string{"198.99.1.0/24"})); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the reader to classify everything", func() bool {
		st := s.Status()
		return st.Events.Global == 60 && st.Events.Watched == 11 && st.Events.Unmatched == 2
	})
	st := s.Status()
	// The global queue holds 4 UPDATEs. The other 16 (48 events) are
	// dropped; nothing of the watch tier is.
	if st.Drops.GlobalQueue != 48 || st.Drops.WatchedQueue != 0 {
		t.Fatalf("drops while stuck: global %d (want 48), watched %d (want 0)", st.Drops.GlobalQueue, st.Drops.WatchedQueue)
	}

	release()
	waitUntil(t, 10*time.Second, "the processor to catch up", func() bool {
		st := s.Status()
		return st.Writer.BufferedWatched == 11 && st.Writer.BufferedGlobal+int(st.Drops.GlobalOverBudget) == 12
	})
	st = s.Status()
	// Of the 12 global events that got through, the budget of 10 raw rows
	// per second lets 10 pass (the initial burst); 2 are only counted.
	if st.Writer.BufferedGlobal != 10 || st.Drops.GlobalOverBudget != 2 {
		t.Errorf("budget: %d raw rows, %d over budget", st.Writer.BufferedGlobal, st.Drops.GlobalOverBudget)
	}
	// Every event is accounted for: stored raw, or counted in the aggregate.
	if got := uint64(st.Writer.BufferedGlobal) + st.Drops.GlobalOverBudget + st.Drops.GlobalQueue; got != st.Events.Global {
		t.Errorf("global events: %d accounted, %d received", got, st.Events.Global)
	}
	if got := s.agg.events.Load(); got != st.Drops.GlobalQueue+st.Drops.GlobalOverBudget {
		t.Errorf("aggregate holds %d events, want %d", got, st.Drops.GlobalQueue+st.Drops.GlobalOverBudget)
	}
	if st.Drops.AggregateFolded != 0 || st.Drops.AggregateLost != 0 || st.Drops.Findings != 0 {
		t.Errorf("drops %+v", st.Drops)
	}

	// Only if the processor stays stuck for longer than the large watch
	// queue can absorb are watched events dropped. They are counted.
	release = s.blockProcessor()
	for m := 0; m < 70; m++ {
		if err := conn.send(risUpdate("rrc01", m, at, []uint32{3356, 3333}, []string{"193.0.0.0/21"}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 10*time.Second, "the reader", func() bool { return s.Status().Events.Watched == 81 })
	if got := s.Status().Drops.WatchedQueue; got != 6 {
		t.Errorf("watched events dropped: %d, want 6 (70 sent, queue of 64)", got)
	}
	release()
	waitUntil(t, 10*time.Second, "the watched rows", func() bool { return s.Status().Writer.BufferedWatched == 11+64 })
}

func TestServiceWriterBuffersAreBounded(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.RISCollectors = nil
	opt.WriterWatchedRows = 20
	s := startService(t, Deps{Options: opt, ClickHouse: failingClickHouse(t)})
	s.watchManually([]WatchEntry{manualWatch("193.0.0.0/21", 3333)})
	conn := ris.conn(0)
	at := time.Now().Add(-2 * time.Minute)
	for m := 0; m < 50; m++ {
		if err := conn.send(risUpdate("rrc01", m, at, []uint32{3356, 3333}, []string{"193.0.0.0/21"}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 10*time.Second, "the writer buffer to fill", func() bool {
		st := s.Status()
		return st.Events.Watched == 50 && st.Writer.BufferedWatched == 20 && st.Drops.WatchedWriter == 30
	})
	// The detectors saw all 50 events even though 30 rows were not stored.
	waitUntil(t, 5*time.Second, "the state", func() bool { st := s.Status(); return st.State.Prefixes == 1 && st.State.Routes == 50 })
}

func TestServiceSubscriptionsFollowTheWatchlist(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.RISCollectors = nil // watch tier only
	s := startService(t, Deps{Options: opt})

	// Nothing to subscribe to: no connection is opened.
	time.Sleep(150 * time.Millisecond)
	if ris.connCount() != 0 || s.Status().Connection != "idle" {
		t.Fatalf("connections %d, state %q: an empty watchlist needs no connection", ris.connCount(), s.Status().Connection)
	}

	s.watchManually([]WatchEntry{
		manualWatch("193.0.0.0/21", 3333),
		manualWatch("193.0.4.0/24", 3333), // covered by the /21: no subscription of its own
		manualWatch("2001:67c:2e8::/48", 3333),
	})
	conn := ris.conn(0)
	waitUntil(t, 5*time.Second, "subscriptions", func() bool { return len(conn.subscribed()) == 5 })
	want := []string{
		`{"lessSpecific":false,"moreSpecific":true,"prefix":"193.0.0.0/21","type":"UPDATE"}`,
		`{"lessSpecific":false,"moreSpecific":true,"prefix":"2001:67c:2e8::/48","type":"UPDATE"}`,
		`{"type":"NOTIFICATION"}`,
		`{"type":"OPEN"}`,
		`{"type":"RIS_PEER_STATE"}`,
	}
	if got := sorted(conn.subscribed()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("subscriptions\n got %s\nwant %s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	waitUntil(t, 5*time.Second, "acknowledgements", func() bool { return s.Status().SubscriptionsAcknowledged == 5 })
	if st := s.Status(); st.WatchedPrefixes != 3 || len(st.Subscriptions) != 5 || st.SubscriptionsSent != 5 {
		t.Errorf("status: %d watched, %d subscriptions, %d sent", st.WatchedPrefixes, len(st.Subscriptions), st.SubscriptionsSent)
	}

	// A prefix is replaced: one unsubscribe, one subscribe, same connection.
	s.watchManually([]WatchEntry{manualWatch("193.0.0.0/21", 3333), manualWatch("2a00:1450::/32", 15169)})
	waitUntil(t, 5*time.Second, "the changed subscription", func() bool {
		return len(conn.subscribed()) == 6 && len(conn.messages("ris_unsubscribe")) == 1
	})
	if !strings.Contains(string(conn.messages("ris_unsubscribe")[0].Data), `"2001:67c:2e8::/48"`) {
		t.Errorf("unsubscribe %s", conn.messages("ris_unsubscribe")[0].Data)
	}
	if ris.connCount() != 1 {
		t.Errorf("%d connections: a watchlist change must not drop the connection", ris.connCount())
	}

	// A session message reaches the detectors.
	for _, raw := range loadSamples(t) {
		if strings.Contains(string(raw), `"type":"NOTIFICATION"`) {
			if err := conn.send(string(raw)); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	waitUntil(t, 5*time.Second, "the session message", func() bool { return s.Status().Events.PeerStates == 1 })
}

func TestServiceWatchSubscriptionLimit(t *testing.T) {
	opt := DefaultOptions()
	opt.RISMaxWatchSubscriptions = 2
	ws := newWatchSet([]WatchEntry{manualWatch("193.0.0.0/21"), manualWatch("194.0.0.0/24"), manualWatch("195.0.0.0/24"), manualWatch("2001:67c:2e8::/48")})
	subs, over := buildSubscriptions(ws, &opt)
	// rrc00 + 2 prefixes + 3 session message types.
	if over != 2 || len(subs) != 6 {
		t.Errorf("%d subscriptions, %d over the limit", len(subs), over)
	}
	opt.RISPeerState = false
	opt.RISCollectors = nil
	if subs, _ := buildSubscriptions(ws, &opt); len(subs) != 2 {
		t.Errorf("%d subscriptions without global tier and session messages", len(subs))
	}
	if subs, over := buildSubscriptions(newWatchSet(nil), &opt); len(subs) != 0 || over != 0 {
		t.Errorf("empty watchlist: %v", subs)
	}
}

func TestServiceWarmupAfterStartAndReconnect(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.Warmup = 400 * time.Millisecond
	opt.ReconnectWarmup = 400 * time.Millisecond
	s := startService(t, Deps{Options: opt})
	conn := ris.conn(0)
	if st := s.Status(); !st.State.Warmup {
		t.Fatal("no warm-up right after the start")
	}
	waitUntil(t, 5*time.Second, "the end of the warm-up", func() bool { return !s.Status().State.Warmup })

	conn.drop()
	ris.conn(1)
	waitUntil(t, 5*time.Second, "the warm-up after the reconnect", func() bool { return s.Status().State.Warmup })
	st := s.Status()
	if st.Connects != 2 || st.Disconnects != 1 || st.State.WarmupUntil.Before(st.At) {
		t.Errorf("connects %d, disconnects %d, warm-up until %s", st.Connects, st.Disconnects, st.State.WarmupUntil)
	}
	waitUntil(t, 5*time.Second, "the end of the second warm-up", func() bool { return !s.Status().State.Warmup })
}

// fakeClock runs at the speed of the wall clock from a chosen start, and
// can be moved forward.
type fakeClock struct{ offset atomic.Int64 }

func newFakeClock(start time.Time) *fakeClock {
	c := &fakeClock{}
	c.offset.Store(int64(time.Until(start)))
	return c
}

func (c *fakeClock) Now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *fakeClock) advance(d time.Duration) { c.offset.Add(int64(d)) }

func TestServiceRPKIAnnotatesEventsAndNeverGuesses(t *testing.T) {
	var fail atomic.Bool
	var requests atomic.Int64
	fixture := fixtureBytes(t, "vrps_routinator.json")
	vrps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "netpulse-test") {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		if fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(fixture)
	}))
	defer vrps.Close()

	ris := newFakeRIS(t)
	// The fixture says when the validator produced it. The test runs one
	// hour after that, whenever it is run.
	_, stats, err := ParseVRPs(strings.NewReader(string(fixture)), 1<<20)
	if err != nil || stats.Generated.IsZero() {
		t.Fatalf("fixture: %v, generated %s", err, stats.Generated)
	}
	clock := newFakeClock(stats.Generated.Add(time.Hour))
	opt := testOptions(ris)
	opt.RPKIURL = vrps.URL + "/json"
	opt.RPKIMinVRPs = 100
	opt.RPKIRefresh = time.Hour
	opt.RISRawRowsPerSec = 1000
	s := startService(t, Deps{Options: opt, Clock: clock})
	conn := ris.conn(0)

	// Before the first download finished nothing is known.
	waitUntil(t, 5*time.Second, "the VRP set", func() bool { return s.Status().RPKI.State == "ok" })
	info := s.Status().RPKI
	if info.VRPs != 196 || info.IPv4+info.IPv6 != 196 || info.Format == "" || !info.DataTime.Equal(stats.Generated) || info.Source != vrps.URL+"/json" ||
		info.DataAge < time.Hour || info.DataAge > time.Hour+time.Minute {
		t.Errorf("rpki info %+v", info)
	}

	at := time.Now().Add(-2 * time.Minute)
	send := func(i int, prefix string, origin uint32) {
		t.Helper()
		if err := conn.send(risUpdate("rrc00", i, at, []uint32{3356, origin}, []string{prefix}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	send(1, "193.0.0.0/21", 3333)    // the ROA of the fixture
	send(2, "193.0.0.0/21", 64500)   // another origin
	send(3, "193.0.0.0/24", 3333)    // more specific than the ROA allows
	send(4, "198.51.100.0/24", 3333) // no ROA
	if err := conn.send(risUpdate("rrc00", 5, at, nil, nil, []string{"193.0.0.0/21"})); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the events", func() bool { return s.Status().Writer.BufferedGlobal == 5 })
	rows := func() map[string]RPKIStatus {
		s.writer.mu.Lock()
		defer s.writer.mu.Unlock()
		out := map[string]RPKIStatus{}
		for _, e := range s.writer.global {
			out[fmt.Sprintf("%s %s AS%d", e.Type, e.Prefix, e.OriginASN)] = e.RPKI
		}
		return out
	}
	want := map[string]RPKIStatus{
		"announcement 193.0.0.0/21 AS3333":    RPKIValid,
		"announcement 193.0.0.0/21 AS64500":   RPKIInvalid,
		"announcement 193.0.0.0/24 AS3333":    RPKIInvalid,
		"announcement 198.51.100.0/24 AS3333": RPKINotFound,
		"withdrawal 193.0.0.0/21 AS0":         "",
	}
	got := rows()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: rpki %q, want %q", k, got[k], v)
		}
	}

	// The source fails. The set in use stays valid until it is too old.
	fail.Store(true)
	if err := s.RefreshRPKI(context.Background(), false); err == nil {
		t.Fatal("refresh against a failing source reported success")
	}
	info = s.Status().RPKI
	if info.State != "ok" || info.LastError == "" || info.Failures != 1 || info.VRPs != 196 {
		t.Errorf("after a failed refresh: %+v", info)
	}
	st := s.Status()
	if h := s.rpkiHealth(&st); h.health != "degraded" {
		t.Errorf("health %q, want degraded", h.health)
	}

	// 25 hours later the set is older than NETPULSE_RPKI_MAX_AGE (24h).
	// From then on the answer is "unknown", not the last known status.
	clock.advance(25 * time.Hour)
	send(6, "193.0.0.0/21", 64501)
	waitUntil(t, 5*time.Second, "the event", func() bool { return s.Status().Writer.BufferedGlobal == 6 })
	if got := rows()["announcement 193.0.0.0/21 AS64501"]; got != RPKIUnknown {
		t.Errorf("rpki with a stale set: %q, want unknown", got)
	}
	st = s.Status()
	if st.RPKI.State != "stale" || st.RPKI.DataAge < 24*time.Hour {
		t.Errorf("state %q, age %s", st.RPKI.State, st.RPKI.DataAge)
	}
	if h := s.rpkiHealth(&st); h.health != "failing" {
		t.Errorf("health %q, want failing", h.health)
	}
}

func TestServiceRPKIUnknownWithoutSource(t *testing.T) {
	ris := newFakeRIS(t)
	opt := testOptions(ris)
	opt.RISRawRowsPerSec = 1000
	s := startService(t, Deps{Options: opt})
	conn := ris.conn(0)
	if err := conn.send(risUpdate("rrc00", 1, time.Now(), []uint32{3356, 3333}, []string{"193.0.0.0/21"}, nil)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the event", func() bool { return s.Status().Writer.BufferedGlobal == 1 })
	s.writer.mu.Lock()
	got := s.writer.global[0].RPKI
	s.writer.mu.Unlock()
	if got != RPKIUnknown {
		t.Errorf("rpki %q without a VRP source, want unknown", got)
	}
	if err := s.RefreshRPKI(context.Background(), true); err != ErrRPKIDisabled {
		t.Errorf("RefreshRPKI: %v", err)
	}
}

func TestServiceRejectsBadOptionsAndSecondRun(t *testing.T) {
	opt := testOptions(nil)
	opt.RISURL = "https://ris-live.ripe.net/v1/ws/"
	if _, err := New(Deps{Options: opt, Log: testLogger()}); err == nil {
		t.Error("an https RIS URL was accepted")
	}
	// The zero value of Options switches everything off and still runs.
	s := startService(t, Deps{})
	waitUntil(t, 5*time.Second, "Run", func() bool { return s.running.Load() })
	st := s.Status()
	if st.Connection != "disabled" || st.RPKI.State != "disabled" || st.GlobalCollectors != nil {
		t.Errorf("status %+v", st)
	}
	if err := s.Run(context.Background()); err == nil {
		t.Error("a second Run was accepted")
	}
}

func TestTokenBucket(t *testing.T) {
	now := t0
	b := tokenBucket{rate: 100, burst: 100}
	allowed := 0
	// 10 seconds at 1000 events per second.
	for i := 0; i < 10_000; i++ {
		if b.allow(now) {
			allowed++
		}
		now = now.Add(time.Millisecond)
	}
	// The initial burst plus 100 per second.
	if allowed < 1090 || allowed > 1110 {
		t.Errorf("allowed %d of 10000 in 10 s at 100/s", allowed)
	}
	off := tokenBucket{}
	if off.allow(now) {
		t.Error("a budget of zero allowed a row")
	}
}

func TestAggregator(t *testing.T) {
	a := newAggregator(3)
	minute := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ev := func(at time.Time, collector, prefix string, typ EventType, origin uint32) *Event {
		return &Event{At: at, Collector: collector, PeerASN: 65001, Type: typ, Prefix: netip.MustParsePrefix(prefix), OriginASN: origin}
	}
	a.add(ev(minute.Add(5*time.Second), "rrc00", "198.51.100.0/24", Announcement, 64496))
	a.add(ev(minute.Add(50*time.Second), "rrc00", "198.51.100.0/24", Announcement, 64496))
	a.add(ev(minute.Add(55*time.Second), "rrc00", "198.51.100.0/24", Withdrawal, 0))
	a.add(ev(minute.Add(70*time.Second), "rrc00", "198.51.100.0/24", Announcement, 64496))
	if a.len() != 3 {
		t.Fatalf("%d tuples, want 3 (announcements, withdrawal, next minute)", a.len())
	}
	// The table is full. Further prefixes of a known minute, collector and
	// IP version are added to an existing tuple: totals stay exact.
	a.add(ev(minute.Add(10*time.Second), "rrc00", "203.0.113.0/24", Announcement, 64497))
	a.add(ev(minute.Add(11*time.Second), "rrc00", "203.0.113.0/24", Withdrawal, 0))
	if a.len() != 3 || a.folded.Load() != 2 {
		t.Errorf("%d tuples, %d folded", a.len(), a.folded.Load())
	}
	// A new minute, collector or IP version always gets one tuple.
	a.add(ev(minute.Add(12*time.Second), "rrc00", "2001:db8::/32", Announcement, 64497))
	if a.len() != 4 {
		t.Errorf("%d tuples", a.len())
	}

	// Only closed minutes are taken.
	rows := a.take(minute.Add(time.Minute))
	var ann, wd uint64
	for _, r := range rows {
		if r.minute != minute.Unix() {
			t.Errorf("row of minute %d taken", r.minute)
		}
		ann += r.ann
		wd += r.wd
	}
	if ann != 4 || wd != 2 || a.len() != 1 {
		t.Errorf("taken: %d announcements, %d withdrawals, %d tuples left", ann, wd, a.len())
	}
	// A failed write puts them back; an hour later they are given up.
	a.maxTuples = 10
	a.putBack(rows, minute.Add(2*time.Minute), time.Hour)
	if a.len() != 4 || a.lost.Load() != 0 {
		t.Errorf("after putBack: %d tuples, %d lost", a.len(), a.lost.Load())
	}
	rows = a.take(minute.Add(time.Minute))
	a.putBack(rows, minute.Add(2*time.Hour), time.Hour)
	if a.lost.Load() != 6 || a.events.Load() != 7 {
		t.Errorf("lost %d of %d events", a.lost.Load(), a.events.Load())
	}
}

func TestRIPEstatClient(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery+" ua="+r.Header.Get("User-Agent"))
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/data/network-info/"):
			switch r.URL.Query().Get("resource") {
			case "193.0.0.1":
				_, _ = w.Write(fixtureBytes(t, "ripestat_network_info.json"))
			case "192.0.2.1":
				_, _ = w.Write([]byte(`{"status":"ok","data":{"asns":[],"prefix":""}}`))
			default:
				_, _ = w.Write([]byte(`{"status":"error","messages":[["error","bad resource"]],"data":{}}`))
			}
		case strings.HasPrefix(r.URL.Path, "/data/looking-glass/"):
			_, _ = w.Write(fixtureBytes(t, "ripestat_looking_glass.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	r := newRIPEstat(srv.URL+"/", "netpulse-observatory.example.org", "netpulse-test (+https://example.org)", srv.Client())
	r.minGap = time.Millisecond
	ctx := context.Background()

	p, asns, err := r.NetworkInfo(ctx, netip.MustParseAddr("193.0.0.1"))
	if err != nil || p.String() != "193.0.0.0/21" || len(asns) != 1 || asns[0] != 3333 {
		t.Errorf("network-info: %v %v %v", p, asns, err)
	}
	if p, asns, err := r.NetworkInfo(ctx, netip.MustParseAddr("192.0.2.1")); err != nil || p.IsValid() || len(asns) != 0 {
		t.Errorf("unannounced address: %v %v %v", p, asns, err)
	}
	if _, _, err := r.NetworkInfo(ctx, netip.MustParseAddr("10.0.0.1")); err == nil {
		t.Error("status error was not reported")
	}

	routes, err := r.LookingGlass(ctx, netip.MustParsePrefix("193.0.0.0/21"))
	if err != nil {
		t.Fatal(err)
	}
	// The fixture holds four peers of each of three collectors.
	collectors := map[string]int{}
	for _, s := range routes {
		collectors[s.Collector]++
		if s.Prefix.String() != "193.0.0.0/21" || s.OriginASN != 3333 || !s.PeerIP.IsValid() || len(s.Path) == 0 ||
			s.Path[len(s.Path)-1] != 3333 || s.PeerASN != s.Path[0] {
			t.Errorf("route %+v", s)
		}
	}
	if len(routes) != 12 || collectors["rrc00"] != 4 || collectors["rrc01"] != 4 || collectors["rrc24"] != 4 {
		t.Errorf("%d routes: %v", len(routes), collectors)
	}
	if routes[0].Collector != "rrc01" || routes[0].PeerIP.String() != "5.57.80.113" || fmt.Sprint(routes[0].Path) != "[15692 2914 12859 3333]" {
		t.Errorf("first route %+v", routes[0])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 || r.requests.Load() != 4 || r.failures.Load() != 1 {
		t.Fatalf("%d requests seen, %d counted, %d failures", len(seen), r.requests.Load(), r.failures.Load())
	}
	// The client identifies itself; sourceapp may not contain dots.
	if seen[0] != "/data/network-info/data.json?resource=193.0.0.1&sourceapp=netpulse-observatory-example-org ua=netpulse-test (+https://example.org)" {
		t.Errorf("request %q", seen[0])
	}
	if !strings.HasPrefix(seen[3], "/data/looking-glass/data.json?resource=193.0.0.0%2F21&sourceapp=") {
		t.Errorf("request %q", seen[3])
	}
}

func TestAutoWatchPrefixRules(t *testing.T) {
	tests := []struct {
		prefix string
		ok     bool
	}{
		{"193.0.0.0/21", true},
		{"1.1.1.0/24", true},
		{"2001:67c:2e8::/48", true},
		{"8.0.0.0/8", true},
		{"0.0.0.0/0", false},      // the default route
		{"128.0.0.0/1", false},    // too broad to subscribe to
		{"2000::/3", false},       // too broad
		{"10.1.0.0/16", false},    // private
		{"100.64.0.0/10", false},  // shared address space
		{"192.168.1.0/24", false}, // private
		{"203.0.113.0/24", false}, // documentation
		{"2001:db8::/32", false},  // documentation
		{"fe80::/64", false},      // link local
		{"fd00:1234::/48", false}, // unique local
		{"169.254.0.0/16", false}, // link local
		{"224.0.0.0/24", false},   // multicast
		{"::ffff:10.0.0.0/104", false},
	}
	for _, tc := range tests {
		if got := autoPrefixOK(netip.MustParsePrefix(tc.prefix)); got != tc.ok {
			t.Errorf("autoPrefixOK(%s) = %v, want %v", tc.prefix, got, tc.ok)
		}
	}
}

func TestServiceRPKIDoesNotTrustNotModifiedForever(t *testing.T) {
	// A source that keeps answering "not modified" although its set gets
	// older must not freeze the data: after three refresh intervals the
	// request is sent without cache validators.
	fixture := fixtureBytes(t, "vrps.csv")
	var conditional, full atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full.Add(1)
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(fixture)
	}))
	defer srv.Close()
	clock := newFakeClock(time.Now())
	opt := testOptions(nil)
	opt.RPKIURL = srv.URL
	opt.RPKIMinVRPs = 100
	opt.RPKIRefresh = time.Hour
	s, err := New(Deps{Options: opt, Clock: clock, Log: testLogger()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i, step := range []struct {
		advance           time.Duration
		conditional, full int64
	}{
		{0, 0, 1},         // first download
		{time.Hour, 1, 1}, // not modified
		{time.Hour, 2, 1}, // not modified
		{time.Hour, 2, 2}, // the set is older than three intervals: unconditional
		{time.Hour, 3, 2}, // fresh again: conditional
	} {
		clock.advance(step.advance)
		if err := s.RefreshRPKI(ctx, false); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if conditional.Load() != step.conditional || full.Load() != step.full {
			t.Fatalf("step %d: %d conditional and %d full requests, want %d and %d", i, conditional.Load(), full.Load(), step.conditional, step.full)
		}
	}
	if info := s.Status().RPKI; info.State != "ok" || info.NotModified != 3 || info.DataAge > time.Hour+time.Minute {
		t.Errorf("rpki info %+v", info)
	}
}
