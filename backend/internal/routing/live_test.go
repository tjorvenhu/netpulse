package routing

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// The tests in this file talk to the real services of the RIPE NCC. They
// only run with NETPULSE_TEST_INTERNET=1 and are written to be polite: one
// connection, a narrow filter, a short run, an identifying client name.

const liveClientID = "netpulse-routing-dev"

func requireInternet(t *testing.T) {
	t.Helper()
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run tests against the real RIPE NCC services")
	}
}

var collectorRE = regexp.MustCompile(`^rrc\d\d$`)

// checkLiveEvent returns what is wrong with an event of the real stream, or
// "" if it is well formed.
func checkLiveEvent(e *Event, now time.Time) string {
	switch {
	case !collectorRE.MatchString(e.Collector):
		return "collector " + e.Collector
	case !e.PeerIP.IsValid():
		return "peer address missing"
	case e.PeerASN == 0:
		return "peer AS missing"
	case !e.Prefix.IsValid() || e.Prefix != e.Prefix.Masked():
		return "prefix " + e.Prefix.String()
	case e.At.Before(now.Add(-15*time.Minute)) || e.At.After(now.Add(15*time.Minute)):
		return "timestamp " + e.At.Format(time.RFC3339)
	}
	if e.Type == Withdrawal {
		if e.OriginASN != 0 {
			return "withdrawal with an origin"
		}
		return ""
	}
	switch {
	case len(e.Path) == 0:
		// An announcement with an empty AS path is legal (a route originated
		// by the peer's own AS over iBGP), but must then have no origin.
		if e.OriginASN != 0 {
			return "origin without a path"
		}
	case e.OriginIsSet && e.OriginASN != 0:
		return "AS_SET origin with an origin AS"
	case !e.OriginIsSet && e.OriginASN != e.Path[len(e.Path)-1]:
		return "origin is not the last AS of the path"
	case e.PathLen > len(e.Path) || e.PathLen == 0:
		return "path length " + strconv.Itoa(e.PathLen)
	}
	switch e.RPKI {
	case RPKIValid, RPKIInvalid, RPKINotFound, RPKIUnknown:
	default:
		return "rpki status " + string(e.RPKI)
	}
	return ""
}

// TestLiveRISLive runs the service for 30 seconds against RIS Live.
//
// By default only the watch tier is used, with a few prefixes: the narrow
// filter. To measure the configured default (global tier with rrc00), set
// NETPULSE_TEST_RIS_COLLECTORS=rrc00. NETPULSE_TEST_RIS_WATCH replaces the
// watched prefixes, NETPULSE_TEST_RIS_SECONDS the duration, and
// NETPULSE_TEST_RIS_CLICKHOUSE=1 writes into a throwaway ClickHouse database
// to measure rows and bytes.
func TestLiveRISLive(t *testing.T) {
	requireInternet(t)
	seconds := 30
	if v, err := strconv.Atoi(os.Getenv("NETPULSE_TEST_RIS_SECONDS")); err == nil && v > 0 && v <= 600 {
		seconds = v
	}
	// A /8 of RIPE NCC space and a /16 of IPv6: specific enough to be a
	// small part of the stream, busy enough to see updates within seconds.
	watch := "193.0.0.0/8,2a00::/16"
	if v := os.Getenv("NETPULSE_TEST_RIS_WATCH"); v != "" {
		watch = v
	}
	var entries []WatchEntry
	for _, p := range strings.Split(watch, ",") {
		entries = append(entries, WatchEntry{ID: p, Prefix: netip.MustParsePrefix(strings.TrimSpace(p)), Origin: "manual"})
	}

	opt := DefaultOptions()
	opt.RISClient = liveClientID
	opt.RISCollectors = nil
	if v := os.Getenv("NETPULSE_TEST_RIS_COLLECTORS"); v != "" {
		opt.RISCollectors = strings.Split(v, ",")
	}
	opt.RPKIURL = "off"
	opt.RIPEstatURL = "off"
	var ch driver.Conn
	if os.Getenv("NETPULSE_TEST_RIS_CLICKHOUSE") == "1" {
		ch = testdb.ClickHouse(t)
		opt.AggFlushInterval = 5 * time.Second
	}

	s, err := New(Deps{Options: opt, ClickHouse: ch, Log: testLogger()})
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu        sync.Mutex
		malformed []string
		peers     = map[peerKey]struct{}{}
		byTier    = map[string]*[3]int{"watched": {}, "global": {}}
		outside   int
		withSet   int
	)
	ws := newWatchSet(entries)
	s.tap = func(e *Event) {
		mu.Lock()
		defer mu.Unlock()
		if msg := checkLiveEvent(e, time.Now()); msg != "" && len(malformed) < 20 {
			malformed = append(malformed, msg+" in "+e.Collector+" "+e.Prefix.String())
		}
		peers[peerKey{collector: e.Collector, peer: e.PeerIP}] = struct{}{}
		tier := "global"
		if e.Watched {
			tier = "watched"
			if _, ok := ws.Lookup(e.Prefix); !ok {
				outside++
			}
		}
		byTier[tier][e.Type]++
		if e.PathHasSet {
			withSet++
		}
	}
	s.keeperMu.Lock()
	s.setWatch(context.Background(), entries)
	s.keeperMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("Run did not return")
		}
	}()

	waitUntil(t, 30*time.Second, "the connection to RIS Live", func() bool { return s.Status().Connection == "connected" })
	start := time.Now()
	startStatus := s.Status()
	time.Sleep(time.Duration(seconds) * time.Second)
	st := s.Status()
	elapsed := time.Since(start).Seconds()

	if st.Connection != "connected" || st.Disconnects != 0 {
		t.Errorf("connection %q after %d s, %d disconnects, last error %q", st.Connection, seconds, st.Disconnects, st.LastError)
	}
	if st.SubscriptionsAcknowledged != st.SubscriptionsSent || st.SubscriptionsSent == 0 {
		t.Errorf("%d subscriptions sent, %d acknowledged", st.SubscriptionsSent, st.SubscriptionsAcknowledged)
	}
	if st.ParseErrors != 0 || st.RISErrors != 0 || st.Events.SkippedPrefixes != 0 {
		t.Errorf("parse errors %d, ris_error messages %d, skipped prefixes %d", st.ParseErrors, st.RISErrors, st.Events.SkippedPrefixes)
	}
	if st.Events.Watched+st.Events.Global == 0 {
		t.Errorf("no events in %d s", seconds)
	}
	if st.Drops.WatchedQueue+st.Drops.GlobalQueue+st.Drops.PeerStateQueue != 0 {
		t.Errorf("the reader dropped events: %+v", st.Drops)
	}
	mu.Lock()
	if len(malformed) > 0 {
		t.Errorf("malformed events: %s", strings.Join(malformed, "; "))
	}
	if outside != 0 {
		t.Errorf("%d events classified as watched lie outside the watched prefixes", outside)
	}
	w, g := *byTier["watched"], *byTier["global"]
	nPeers := len(peers)
	mu.Unlock()

	messages := float64(st.Messages - startStatus.Messages)
	bytes := float64(st.Bytes - startStatus.Bytes)
	t.Logf("RIS Live, %d s, %d subscriptions (%s), collectors %v", seconds, st.SubscriptionsSent, watch, opt.RISCollectors)
	t.Logf("messages: %.0f = %.1f/s, %.1f kB/s; %d peers; %d session messages; %d events with an AS_SET",
		messages, messages/elapsed, bytes/elapsed/1000, nPeers, st.Events.PeerStates, withSet)
	t.Logf("watch tier: %d announcements + %d withdrawals = %.1f events/s", w[Announcement], w[Withdrawal], float64(w[Announcement]+w[Withdrawal])/elapsed)
	t.Logf("global tier: %d announcements + %d withdrawals = %.1f events/s; raw rows over budget %d",
		g[Announcement], g[Withdrawal], float64(g[Announcement]+g[Withdrawal])/elapsed, st.Drops.GlobalOverBudget)
	t.Logf("unmatched prefixes delivered with matching UPDATEs: %d = %.1f/s", st.Events.Unmatched, float64(st.Events.Unmatched)/elapsed)
	t.Logf("state: %d prefixes, %d routes; aggregate tuples buffered %d", st.State.Prefixes, st.State.Routes, st.Writer.BufferedAggregate)

	if ch != nil {
		cancel()
		<-done
		done <- nil
		ctx := context.Background()
		_ = ch.Exec(ctx, `OPTIMIZE TABLE routing_events FINAL`)
		_ = ch.Exec(ctx, `OPTIMIZE TABLE routing_stats_1m FINAL`)
		for _, table := range []string{"routing_events", "routing_stats_1m"} {
			var rows, compressed, uncompressed uint64
			err := ch.QueryRow(ctx, `
				SELECT sum(rows), sum(data_compressed_bytes), sum(data_uncompressed_bytes)
				  FROM system.parts WHERE database = currentDatabase() AND table = ? AND active`, table).Scan(&rows, &compressed, &uncompressed)
			if err != nil {
				t.Errorf("system.parts: %v", err)
				continue
			}
			perRow := 0.0
			if rows > 0 {
				perRow = float64(compressed) / float64(rows)
			}
			t.Logf("%s: %d rows, %d bytes compressed (%.1f per row), %d uncompressed", table, rows, compressed, perRow, uncompressed)
		}
		var watchedRows, globalRows uint64
		if err := ch.QueryRow(ctx, `SELECT countIf(watched = 1), countIf(watched = 0) FROM routing_events`).Scan(&watchedRows, &globalRows); err == nil {
			t.Logf("routing_events: %d watched rows = %.1f/s, %d global rows = %.1f/s", watchedRows, float64(watchedRows)/elapsed, globalRows, float64(globalRows)/elapsed)
		}
		var ann, wd uint64
		if err := ch.QueryRow(ctx, `SELECT sum(announcements), sum(withdrawals) FROM routing_stats_1m`).Scan(&ann, &wd); err == nil {
			final := s.Status()
			t.Logf("routing_stats_1m: %d announcements + %d withdrawals; events received %d", ann, wd, final.Events.Watched+final.Events.Global)
			if ann+wd != final.Events.Watched+final.Events.Global {
				t.Errorf("routing_stats_1m counts %d events, the service received %d", ann+wd, final.Events.Watched+final.Events.Global)
			}
		}
	}
}

// TestLiveRPKISource downloads the default VRP export once and validates a
// few well-known routes with it.
func TestLiveRPKISource(t *testing.T) {
	requireInternet(t)
	opt := DefaultOptions()
	src := &vrpSource{
		url: opt.RPKIURL, client: &http.Client{}, userAgent: liveClientID,
		maxBytes: opt.RPKIMaxBytes, minVRPs: opt.RPKIMinVRPs, maxShrink: opt.RPKIMaxShrink,
	}
	ctx, cancel := context.WithTimeout(context.Background(), opt.RPKITimeout)
	defer cancel()
	start := time.Now()
	load, err := src.Fetch(ctx, time.Now(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	v4, v6 := load.Table.Counts()
	t.Logf("%s: %d VRPs (%d IPv4, %d IPv6), format %s, %d bytes, %d skipped, generated %s (%s ago), fetched and parsed in %s",
		opt.RPKIURL, load.Table.Len(), v4, v6, load.Stats.Format, load.Stats.Bytes, load.Stats.Skipped,
		load.DataTime.Format(time.RFC3339), time.Since(load.DataTime).Round(time.Second), time.Since(start).Round(time.Millisecond))
	if load.Table.Len() < 500_000 || v4 == 0 || v6 == 0 {
		t.Errorf("implausibly small VRP set: %d", load.Table.Len())
	}
	if age := time.Since(load.DataTime); age > 6*time.Hour || age < -time.Minute {
		t.Errorf("VRP set is %s old", age)
	}
	tests := []struct {
		prefix string
		origin uint32
		want   RPKIStatus
		reason string
	}{
		{"193.0.0.0/21", 3333, RPKIValid, ""},
		{"1.1.1.0/24", 13335, RPKIValid, ""},
		{"2001:67c:2e8::/48", 3333, RPKIValid, ""},
		{"193.0.0.0/21", 64500, RPKIInvalid, RPKIReasonASN},
		{"193.0.0.0/24", 3333, RPKIInvalid, RPKIReasonLength},
	}
	for _, tc := range tests {
		v := load.Table.Validate(netip.MustParsePrefix(tc.prefix), tc.origin)
		if v.Status != tc.want || v.Reason != tc.reason {
			t.Errorf("%s AS%d: %s %s, want %s %s", tc.prefix, tc.origin, v.Status, v.Reason, tc.want, tc.reason)
		}
	}
	// A second request is conditional. Either nothing changed, or the
	// validator published a new set in the meantime.
	again, err := src.Fetch(ctx, time.Now(), load.Table.Len(), false)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	t.Logf("second, conditional request: not modified = %v", again.NotModified)
}

// TestLiveRIPEstat makes one network-info and one looking-glass request.
func TestLiveRIPEstat(t *testing.T) {
	requireInternet(t)
	r := newRIPEstat(DefaultRIPEstatURL, liveClientID, liveClientID, &http.Client{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p, asns, err := r.NetworkInfo(ctx, netip.MustParseAddr("193.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if p.String() != "193.0.0.0/21" || len(asns) != 1 || asns[0] != 3333 {
		t.Errorf("network-info for 193.0.0.1: %s %v", p, asns)
	}
	routes, err := r.LookingGlass(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	collectors := map[string]struct{}{}
	peerASNs := map[uint32]struct{}{}
	for _, s := range routes {
		collectors[s.Collector] = struct{}{}
		peerASNs[s.PeerASN] = struct{}{}
		if s.OriginASN != 3333 || !collectorRE.MatchString(s.Collector) || !s.PeerIP.IsValid() {
			t.Errorf("route %+v", s)
		}
	}
	t.Logf("looking-glass for %s: %d routes on %d collectors from %d peer networks", p, len(routes), len(collectors), len(peerASNs))
	if len(routes) < 100 || len(collectors) < 10 {
		t.Errorf("implausibly few routes: %d on %d collectors", len(routes), len(collectors))
	}
}
