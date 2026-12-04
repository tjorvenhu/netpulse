package ingest

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

func TestQuality(t *testing.T) {
	cases := []struct {
		name string
		in   QualityInput
		want uint8
	}{
		{"trusted node, clean result", QualityInput{Trust: "trusted", Status: "online", Health: "ok"}, 100},
		{"health unknown costs nothing", QualityInput{Trust: "trusted", Status: "online", Health: "unknown"}, 100},
		{"pending trust", QualityInput{Trust: "pending", Status: "pending"}, 80},
		{"reduced trust", QualityInput{Trust: "reduced", Status: "online"}, 60},
		{"quarantined trust", QualityInput{Trust: "quarantined", Status: "online"}, 0},
		{"revoked trust", QualityInput{Trust: "revoked", Status: "online"}, 0},
		{"quarantined status", QualityInput{Trust: "trusted", Status: "quarantined"}, 0},
		{"revoked status", QualityInput{Trust: "trusted", Status: "revoked"}, 0},
		{"offset below 2 s", QualityInput{Trust: "trusted", ClockOffset: 1999 * time.Millisecond}, 100},
		{"offset 2 s", QualityInput{Trust: "trusted", ClockOffset: 2 * time.Second}, 90},
		{"offset -2 s", QualityInput{Trust: "trusted", ClockOffset: -2 * time.Second}, 90},
		{"offset 10 s", QualityInput{Trust: "trusted", ClockOffset: 10 * time.Second}, 75},
		{"offset -59 s", QualityInput{Trust: "trusted", ClockOffset: -59 * time.Second}, 75},
		{"offset 60 s", QualityInput{Trust: "trusted", ClockOffset: time.Minute}, 50},
		{"late below 10 min", QualityInput{Trust: "trusted", Lateness: 10*time.Minute - time.Second}, 100},
		{"late 10 min", QualityInput{Trust: "trusted", Lateness: 10 * time.Minute}, 95},
		{"late 1 h", QualityInput{Trust: "trusted", Lateness: time.Hour}, 85},
		{"late 6 h", QualityInput{Trust: "trusted", Lateness: 6 * time.Hour}, 70},
		{"negative lateness", QualityInput{Trust: "trusted", Lateness: -time.Minute}, 100},
		{"suspicious", QualityInput{Trust: "trusted", Health: "suspicious"}, 40},
		{"measurements failing", QualityInput{Trust: "trusted", Health: "measurements_failing"}, 70},
		{"overloaded", QualityInput{Trust: "trusted", Health: "overloaded"}, 85},
		{"stale config", QualityInput{Trust: "trusted", Health: "stale_config"}, 90},
		{"pending and failing stays in the rollups", QualityInput{Trust: "pending", Health: "measurements_failing"}, 50},
		{"pending, offset 10 s, late 1 h", QualityInput{Trust: "pending", ClockOffset: 10 * time.Second, Lateness: time.Hour}, 40},
		{"everything at once floors at 0", QualityInput{Trust: "reduced", Health: "suspicious", ClockOffset: time.Hour, Lateness: 24 * time.Hour}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Quality(c.in); got != c.want {
				t.Fatalf("Quality(%+v) = %d, want %d", c.in, got, c.want)
			}
		})
	}
}

func f32p(v float32) *float32 { return &v }

func eq(a, b *float32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// TestFillLatencyAndLoss pins the rules for the two columns every rollup is
// built on: a failed measurement has no latency (never 0 ms) and loss exists
// for ping only.
func TestFillLatencyAndLoss(t *testing.T) {
	cases := []struct {
		name    string
		res     protocol.Result
		latency *float32
		loss    *float32
	}{
		{"ping, all replies", protocol.Result{Success: true, Ping: &protocol.PingResult{Sent: 4, Received: 4, AvgMs: 12.5}}, f32p(12.5), f32p(0)},
		{"ping, one lost", protocol.Result{Success: true, Ping: &protocol.PingResult{Sent: 4, Received: 3, AvgMs: 20}}, f32p(20), f32p(25)},
		{"ping, all lost", protocol.Result{Ping: &protocol.PingResult{Sent: 4}}, nil, f32p(100)},
		{"ping, nothing sent", protocol.Result{Ping: &protocol.PingResult{}}, nil, nil},
		{"ping, failed but with replies", protocol.Result{Ping: &protocol.PingResult{Sent: 10, Received: 2, AvgMs: 30}}, f32p(30), f32p(80)},
		{"dns ok", protocol.Result{Success: true, DNS: &protocol.DNSResult{ResolveMs: 8}}, f32p(8), nil},
		{"dns failed", protocol.Result{DNS: &protocol.DNSResult{ResolveMs: 5000}}, nil, nil},
		{"http ok", protocol.Result{Success: true, HTTP: &protocol.HTTPResult{TotalMs: 120, TTFBMs: 80}}, f32p(120), nil},
		{"http failed", protocol.Result{HTTP: &protocol.HTTPResult{TotalMs: 30000}}, nil, nil},
		{"tcp ok", protocol.Result{Success: true, TCP: &protocol.TCPResult{ConnectMs: 4}}, f32p(4), nil},
		{"tcp refused", protocol.Result{TCP: &protocol.TCPResult{ConnectMs: 1}}, nil, nil},
		{"tls ok", protocol.Result{Success: true, TLS: &protocol.TLSResult{HandshakeMs: 33, ConnectMs: 5}}, f32p(33), nil},
		{"ntp ok", protocol.Result{Success: true, NTP: &protocol.NTPResult{DelayMs: 18, OffsetMs: -3}}, f32p(18), nil},
		{"quic ok", protocol.Result{Success: true, QUIC: &protocol.QUICResult{HandshakeMs: 27}}, f32p(27), nil},
		{"traceroute", protocol.Result{Success: true, Traceroute: &protocol.TracerouteResult{HopCount: 2}}, nil, nil},
		{"zero duration is not a latency", protocol.Result{Success: true, TCP: &protocol.TCPResult{}}, nil, nil},
		{"failed without detail", protocol.Result{ErrorClass: protocol.ErrBlockedByPolicy}, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r row
			r.fill(&c.res, nil)
			if !eq(r.latencyMs, c.latency) {
				t.Errorf("latency = %v, want %v", deref(r.latencyMs), deref(c.latency))
			}
			if !eq(r.lossPct, c.loss) {
				t.Errorf("loss = %v, want %v", deref(r.lossPct), deref(c.loss))
			}
			if r.dnsAnswers == nil {
				t.Error("dns_answers must be an empty array, not NULL")
			}
			if r.tlsNotAfter.Before(minDateTime) {
				t.Errorf("tls_not_after %s is outside the DateTime range", r.tlsNotAfter)
			}
		})
	}
}

func deref(p *float32) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestFillDetails(t *testing.T) {
	match := true
	var r row
	r.fill(&protocol.Result{Success: true, DNS: &protocol.DNSResult{
		Transport: "udp", QName: "example.com", QType: "A", RCode: "NOERROR", ResolveMs: 9, Answers: []string{"192.0.2.1"},
		MinTTL: 300, ResponseSz: 70000, AD: true, ExpectedMatch: &match, NSID: "fra1",
	}}, nil)
	if r.dnsRCode != "NOERROR" || r.dnsMinTTL != 300 || r.dnsResponseSize != 65535 || r.dnsAD != 1 || r.dnsExpectedMatch == nil || *r.dnsExpectedMatch != 1 || len(r.dnsAnswers) != 1 {
		t.Fatalf("dns row: %+v", r)
	}

	notAfter := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	r = row{}
	r.fill(&protocol.Result{Success: true, TLS: &protocol.TLSResult{
		Version: "TLS1.3", CipherSuite: "TLS_AES_128_GCM_SHA256", ChainValid: true, HostnameValid: false,
		DaysRemaining: 28, NotAfter: notAfter, Issuer: "Example CA", LeafFingerprint: "ab12",
	}}, nil)
	if r.tlsVersion != "TLS1.3" || r.tlsChainValid != 1 || r.tlsHostnameValid != 0 || r.tlsDaysRemaining != 28 || !r.tlsNotAfter.Equal(notAfter) || r.tlsFingerprint != "ab12" {
		t.Fatalf("tls row: %+v", r)
	}

	r = row{}
	r.fill(&protocol.Result{HTTP: &protocol.HTTPResult{StatusCode: 503, HTTPVersion: "2", DNSMs: 3, ConnectMs: 10, TLSMs: 0, TTFBMs: 40, Redirects: 2, BodyBytes: 1 << 40, FailedPhase: "response"}}, nil)
	if r.httpStatus != 503 || r.httpDNSMs == nil || *r.httpDNSMs != 3 || r.httpTLSMs != nil || r.httpRedirects != 2 || r.httpBodyBytes != 1<<32-1 || r.failedPhase != "response" {
		t.Fatalf("http row: %+v", r)
	}
}

func TestBuildTrace(t *testing.T) {
	asns := map[string]uint32{"198.51.100.1": 64500, "198.51.100.2": 64500, "203.0.113.9": 64501, "192.0.2.1": 64502}
	lookup := func(a netip.Addr) uint32 { return asns[a.String()] }
	in := &protocol.TracerouteResult{
		Method: "icmp", Reached: true, HopCount: 5, PathHash: "p1",
		Hops: []protocol.TracerouteHop{
			{TTL: 1, Addrs: []string{"198.51.100.1"}, RTTsMs: []float64{1, 3}, Replies: 2},
			{TTL: 2, Addrs: []string{"198.51.100.2", "198.51.100.3"}, RTTsMs: []float64{2, -1, 4}, Replies: 2},
			{TTL: 3},
			{TTL: 4, Addrs: []string{"203.0.113.9"}, RTTsMs: []float64{10}, Replies: 1},
			{TTL: 5, Addrs: []string{"192.0.2.1"}, RTTsMs: []float64{12}, Replies: 1},
		},
	}
	tr := buildTrace(in, lookup)
	if tr.reached != 1 || tr.hopCount != 5 || len(tr.ttl) != 5 || len(tr.addr) != 5 || len(tr.asn) != 5 || len(tr.rtt) != 5 || len(tr.replies) != 5 || len(tr.country) != 5 {
		t.Fatalf("nested columns must have one entry per hop: %+v", tr)
	}
	if tr.addr[1] != "198.51.100.2" || tr.addr[2] != "" || tr.rtt[0] != 2 || tr.rtt[1] != 3 || tr.rtt[2] != 0 || tr.replies[2] != 0 {
		t.Fatalf("hops: addr=%v rtt=%v replies=%v", tr.addr, tr.rtt, tr.replies)
	}
	// Consecutive hops in the same AS collapse, a silent hop does not break the path.
	if len(tr.asPath) != 3 || tr.asPath[0] != 64500 || tr.asPath[1] != 64501 || tr.asPath[2] != 64502 || tr.asPathHash == "" {
		t.Fatalf("as path = %v (%q)", tr.asPath, tr.asPathHash)
	}
	if again := buildTrace(in, lookup); again.asPathHash != tr.asPathHash {
		t.Fatal("as path hash is not stable")
	}

	// Agents mask the private first hop. The AS path is the one an older
	// agent produced with the address (the lookup knows no AS for it), so
	// path change detection does not fire on the update.
	asns["192.168.1.1"] = 0
	old := &protocol.TracerouteResult{Hops: append([]protocol.TracerouteHop{{TTL: 1, Addrs: []string{"192.168.1.1"}, RTTsMs: []float64{0.5}, Replies: 1}}, in.Hops...)}
	masked := &protocol.TracerouteResult{Hops: append([]protocol.TracerouteHop{{TTL: 1, Masked: []string{"private"}, RTTsMs: []float64{0.5}, Replies: 1}}, in.Hops...)}
	before, after := buildTrace(old, lookup), buildTrace(masked, lookup)
	if !slices.Equal(before.asPath, after.asPath) || before.asPathHash != after.asPathHash || after.addr[0] != "" || after.replies[0] != 1 || after.rtt[0] != 0.5 {
		t.Fatalf("masked hop: as path %v (%q), before %v (%q), addr %q replies %d", after.asPath, after.asPathHash, before.asPath, before.asPathHash, after.addr[0], after.replies[0])
	}

	// Without an ASN source nothing is invented.
	plain := buildTrace(in, nil)
	if len(plain.asPath) != 0 || plain.asPathHash != "" || plain.asn[0] != 0 {
		t.Fatalf("without lookup: as_path=%v hash=%q", plain.asPath, plain.asPathHash)
	}
}

func TestBuildTraceUnknownHops(t *testing.T) {
	asns := map[string]uint32{"198.51.100.1": 64500, "203.0.113.9": 64501}
	lookup := func(a netip.Addr) uint32 { return asns[a.String()] }
	hops := func(addrs ...string) *protocol.TracerouteResult {
		tr := &protocol.TracerouteResult{Method: "udp"}
		for i, a := range addrs {
			h := protocol.TracerouteHop{TTL: i + 1}
			if a != "" {
				h.Addrs = []string{a}
			}
			tr.Hops = append(tr.Hops, h)
		}
		return tr
	}
	reference := buildTrace(hops("198.51.100.1", "203.0.113.9"), lookup)
	cases := []struct {
		name     string
		in       *protocol.TracerouteResult
		wantPath []uint32
		sameHash bool
	}{
		{"home router in front", hops("192.168.1.1", "198.51.100.1", "203.0.113.9"), []uint32{64500, 64501}, true},
		{"unknown hop in between", hops("198.51.100.1", "100.64.0.1", "203.0.113.9"), []uint32{64500, 64501}, true},
		{"unknown hop splits the same AS", hops("198.51.100.1", "192.0.2.77", "198.51.100.1", "203.0.113.9"), []uint32{64500, 64501}, true},
		{"only unknown hops", hops("10.0.0.1", "192.0.2.1"), []uint32{}, false},
		{"other AS", hops("203.0.113.9", "198.51.100.1"), []uint32{64501, 64500}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := buildTrace(tc.in, lookup)
			if len(tr.asPath) != len(tc.wantPath) {
				t.Fatalf("as path = %v, want %v", tr.asPath, tc.wantPath)
			}
			for i := range tc.wantPath {
				if tr.asPath[i] != tc.wantPath[i] {
					t.Fatalf("as path = %v, want %v", tr.asPath, tc.wantPath)
				}
			}
			if len(tr.asn) != len(tc.in.Hops) {
				t.Fatalf("hop asns = %v, want one per hop", tr.asn)
			}
			if (tr.asPathHash == reference.asPathHash) != tc.sameHash {
				t.Fatalf("hash %q vs reference %q, same wanted: %v", tr.asPathHash, reference.asPathHash, tc.sameHash)
			}
			if len(tc.wantPath) == 0 && tr.asPathHash != "" {
				t.Fatalf("an empty path must have no hash, got %q", tr.asPathHash)
			}
		})
	}
}

func TestClampDateTime(t *testing.T) {
	if got := clampDateTime(time.Time{}); !got.Equal(minDateTime) {
		t.Fatalf("zero time -> %s", got)
	}
	if got := clampDateTime(time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); !got.Equal(maxDateTime) {
		t.Fatalf("far future -> %s", got)
	}
	in := time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	if got := clampDateTime(in); !got.Equal(in) || got.Location() != time.UTC {
		t.Fatalf("normal time -> %s", got)
	}
}

func TestRecentIDs(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	s := newRecentIDs(10 * time.Minute)
	nodeA, nodeB := [16]byte{9}, [16]byte{8}
	a, b := resultKey{nodeA, [16]byte{1}}, resultKey{nodeA, [16]byte{2}}
	s.add(a, now)
	if !s.has(a) || s.has(b) {
		t.Fatal("membership wrong after add")
	}
	// The same result ID from another node is another result.
	if s.has(resultKey{nodeB, a.result}) {
		t.Fatal("a result ID of one node hides the same ID of another")
	}
	s.rotate(now.Add(5 * time.Minute))
	s.add(b, now.Add(5*time.Minute))
	s.rotate(now.Add(10 * time.Minute)) // a moves to the previous generation
	if !s.has(a) || !s.has(b) {
		t.Fatal("an ID must survive one rotation")
	}
	s.rotate(now.Add(20 * time.Minute))
	if s.has(a) {
		t.Fatal("an ID must be forgotten after two rotations")
	}
}
