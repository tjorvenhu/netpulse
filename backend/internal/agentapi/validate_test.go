package agentapi

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

func validPing() protocol.Result {
	return protocol.Result{
		ID: uuid.NewString(), TaskID: uuid.NewString(), Target: uuid.NewString(), Type: protocol.TypePing,
		StartedAt: time.Now(), DurationMs: 1200, IPVersion: 4, ResolvedIP: "192.0.2.1", Success: true,
		Ping: &protocol.PingResult{Method: "icmp_datagram", Sent: 5, Received: 5, AvgMs: 12.5, MinMs: 11, MaxMs: 14, MedianMs: 12},
	}
}

// goodThroughput is 25 MiB in 2 s: 104.858 Mbit/s.
func goodThroughput() *protocol.ThroughputResult {
	retrans := int64(3)
	return &protocol.ThroughputResult{
		Direction: "download", HTTPVersion: "2", Streams: 1, Bytes: 25 << 20, TransferMs: 2000, Mbps: 104.858,
		TTFBMs: 12.5, ConnectMs: 4.2, TLSMs: 8.1, TCPRetransmits: &retrans, LimitedBy: "bytes",
	}
}

func TestValidateResult(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(r *protocol.Result)
		want   string
	}{
		{"valid ping", func(*protocol.Result) {}, ""},
		{"failed without detail", func(r *protocol.Result) {
			r.Success, r.Ping, r.ErrorClass = false, nil, protocol.ErrBlockedByPolicy
		}, ""},
		{"failed with matching detail", func(r *protocol.Result) {
			r.Success, r.ErrorClass = false, protocol.ErrPacketLoss
			r.Ping.Received = 0
		}, ""},
		{"throughput", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
		}, ""},
		{"throughput refused without detail", func(r *protocol.Result) {
			r.Type, r.Ping, r.Success, r.ErrorClass = protocol.TypeThroughput, nil, false, protocol.ErrLocalLimit
		}, ""},
		{"throughput without detail", func(r *protocol.Result) { r.Type, r.Ping = protocol.TypeThroughput, nil }, RejectSchema},
		{"throughput detail on a ping", func(r *protocol.Result) { r.Throughput = goodThroughput() }, RejectSchema},
		{"throughput rate its numbers deny", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			r.Throughput.Mbps *= 2
		}, RejectSchema},
		{"throughput rate without transfer time", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			r.Throughput.TransferMs = 0
		}, RejectSchema},
		{"throughput beyond the byte cap", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			r.Throughput.Bytes = protocol.ThroughputMaxBytes + 1
		}, RejectSchema},
		{"throughput with five streams", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			r.Throughput.Streams = 5
		}, RejectSchema},
		{"throughput sideways", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			r.Throughput.Direction = "sideways"
		}, RejectSchema},
		{"throughput negative retransmits", func(r *protocol.Result) {
			r.Type, r.Ping, r.Throughput = protocol.TypeThroughput, nil, goodThroughput()
			n := int64(-1)
			r.Throughput.TCPRetransmits = &n
		}, RejectSchema},
		{"lost probes as -1", func(r *protocol.Result) { r.Ping.RTTsMs = []float64{12, -1, 13} }, ""},
		{"id not a uuid", func(r *protocol.Result) { r.ID = "1" }, RejectSchema},
		{"target not a uuid", func(r *protocol.Result) { r.Target = "example.org" }, RejectSchema},
		{"unknown type", func(r *protocol.Result) { r.Type = "portscan" }, RejectSchema},
		{"success without detail", func(r *protocol.Result) { r.Ping = nil }, RejectSchema},
		{"detail of another type", func(r *protocol.Result) { r.Ping, r.DNS = nil, &protocol.DNSResult{} }, RejectSchema},
		{"two details", func(r *protocol.Result) { r.DNS = &protocol.DNSResult{} }, RejectSchema},
		{"failed with detail of another type", func(r *protocol.Result) {
			r.Success, r.Ping, r.TCP = false, nil, &protocol.TCPResult{}
		}, RejectSchema},
		{"ip version 5", func(r *protocol.Result) { r.IPVersion = 5 }, RejectSchema},
		{"resolved ip is a hostname", func(r *protocol.Result) { r.ResolvedIP = "example.org" }, RejectSchema},
		{"negative duration", func(r *protocol.Result) { r.DurationMs = -1 }, RejectSchema},
		{"infinite duration", func(r *protocol.Result) { r.DurationMs = math.Inf(1) }, RejectSchema},
		{"negative bytes", func(r *protocol.Result) { r.BytesSent = -5 }, RejectSchema},
		{"more received than sent", func(r *protocol.Result) { r.Ping.Received = 9 }, RejectSchema},
		{"loss above 100", func(r *protocol.Result) { r.Ping.LossPct = 140 }, RejectSchema},
		{"absurd rtt", func(r *protocol.Result) { r.Ping.AvgMs = 1e12 }, RejectSchema},
		{"too many hops", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: make([]protocol.TracerouteHop, 65)}
		}, RejectSchema},
		{"hop address is not an ip", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{{TTL: 1, Addrs: []string{"router.example"}}}}
		}, RejectSchema},
		{"silent hop is fine", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{{TTL: 1}, {TTL: 2, Addrs: []string{"2001:db8::1"}, RTTsMs: []float64{3}, Replies: 1}}}
		}, ""},
		{"masked hop is fine", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{{TTL: 1, Masked: []string{"private"}, RTTsMs: []float64{1}, Replies: 1}}}
		}, ""},
		{"masked class is free text", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{{TTL: 1, Masked: []string{"192.168.1.1"}, Replies: 1}}}
		}, RejectSchema},
		{"too many responders at one hop", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeTraceroute, nil
			r.Traceroute = &protocol.TracerouteResult{Hops: []protocol.TracerouteHop{{TTL: 1, Addrs: []string{"2001:db8::1"}, Masked: slices.Repeat([]string{"private"}, 16), Replies: 1}}}
		}, RejectSchema},
		{"http status out of range", func(r *protocol.Result) {
			r.Type, r.Ping = protocol.TypeHTTP, nil
			r.HTTP = &protocol.HTTPResult{StatusCode: 70000}
		}, RejectSchema},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := validPing()
			tc.mutate(&r)
			if got := validateResult(&r); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSanitizeResult(t *testing.T) {
	r := validPing()
	r.Type, r.Ping = protocol.TypeDNS, nil
	r.ErrorDetail = strings.Repeat("ä", 300)
	r.DNS = &protocol.DNSResult{QName: strings.Repeat("a", 400), Answers: make([]string, 40)}
	sanitizeResult(&r)
	if len(r.ErrorDetail) > 200 || !strings.HasSuffix(r.ErrorDetail, "ä") {
		t.Fatalf("error detail not clipped on a character boundary: %d bytes", len(r.ErrorDetail))
	}
	if len(r.DNS.QName) != 255 || len(r.DNS.Answers) != 16 {
		t.Fatalf("dns fields not clipped: %d %d", len(r.DNS.QName), len(r.DNS.Answers))
	}
}

func TestBlocklist(t *testing.T) {
	b := &blocklist{hosts: map[string]bool{}, asns: map[int64]bool{}}
	b.add("cidr", "198.51.100.0/24")
	b.add("cidr", "2001:db8:dead::/48")
	b.add("cidr", "203.0.113.9")
	b.add("hostname", "Blocked.Example.")
	b.add("domain_suffix", ".optout.example")
	b.add("asn", "AS64500")
	b.add("cidr", "nonsense")
	b.add("unknown_kind", "x")

	asn := func(n int64) *int64 { return &n }
	tests := []struct {
		host string
		asn  *int64
		want bool
	}{
		{"198.51.100.77", nil, true},
		{"198.51.101.1", nil, false},
		{"2001:db8:dead:1::5", nil, true},
		{"[2001:db8:dead:1::5]", nil, true},
		{"2001:db8:beef::1", nil, false},
		{"203.0.113.9", nil, true},
		{"203.0.113.10", nil, false},
		{"blocked.example", nil, true},
		{"BLOCKED.example.", nil, true},
		{"sub.blocked.example", nil, false},
		{"optout.example", nil, true},
		{"deep.sub.optout.example", nil, true},
		{"notoptout.example", nil, false},
		{"fine.example", asn(64500), true},
		{"fine.example", asn(64501), false},
		{"fine.example", nil, false},
	}
	for _, tc := range tests {
		if got := b.blocks(tc.host, tc.asn); got != tc.want {
			t.Errorf("blocks(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
	want := []string{"198.51.100.0/24", "2001:db8:dead::/48", "203.0.113.9/32", "blocked.example", ".optout.example"}
	if strings.Join(b.wire, ",") != strings.Join(want, ",") {
		t.Errorf("wire list = %v, want %v", b.wire, want)
	}

	qnames := []struct {
		mtype, params string
		want          bool
	}{
		{"dns", `{"qname":"blocked.example"}`, true},
		{"dns", `{"qname":"Blocked.Example."}`, true},
		{"dns", `{"qname":"www.optout.example","qtype":"AAAA"}`, true},
		{"dns", `{"qname":"optout.example."}`, true},
		{"dns", `{"qname":"sub.blocked.example"}`, false},
		{"dns", `{"qname":"fine.example"}`, false},
		{"dns", `{"qname":"."}`, false},
		{"dns", `{}`, false},
		{"dns", `not json`, false},
		{"http", `{"qname":"blocked.example"}`, false},
	}
	for _, tc := range qnames {
		if got := b.blocksQName(tc.mtype, []byte(tc.params)); got != tc.want {
			t.Errorf("blocksQName(%s, %s) = %v, want %v", tc.mtype, tc.params, got, tc.want)
		}
	}
}

func TestPlanTargetPort(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name   string
		target planTarget
		mtype  string
		params string
		port   int // the port column of the assignment
		want   int
	}{
		{"first allowed port of the target", planTarget{id: id, ports: []int32{25, 853, 443}}, "tls", `{}`, 0, 853},
		{"port in params wins", planTarget{id: id, ports: []int32{443}}, "tcp", `{"port": 8443}`, 80, 8443},
		{"no usable port: module default", planTarget{id: id, ports: []int32{25}}, "http", `{}`, 0, 0},
		{"anchor may use any port", planTarget{id: id, ports: []int32{5201}, anchor: true}, "tcp", ``, 0, 5201},
		{"ping has no port", planTarget{id: id, ports: []int32{443}}, "ping", `{}`, 0, 0},
		{"nonsense port in params ignored", planTarget{id: id, ports: []int32{443}}, "tcp", `{"port": 700000}`, 0, 443},
		{"scheduler's port wins over the target's first", planTarget{id: id, ports: []int32{53, 853, 443}}, "dns", `{}`, 853, 853},
		{"UDP traceroute base port", planTarget{id: id, ports: []int32{443}}, "traceroute", `{"method": "udp"}`, 33434, 33434},
		{"scheduler's port not allowed for the type", planTarget{id: id, ports: []int32{443}}, "tls", `{}`, 53, 443},
		{"anchor takes the scheduler's port", planTarget{id: id, ports: []int32{5201, 5202}, anchor: true}, "tcp", `{}`, 5202, 5202},
	}
	for _, tc := range tests {
		if got := tc.target.target(tc.mtype, 0, []byte(tc.params), tc.port).Port; got != tc.want {
			t.Errorf("%s: port %d, want %d", tc.name, got, tc.want)
		}
	}
	// The target's own address family applies when the assignment leaves it open.
	if v := (planTarget{id: id, ipVersion: 6}).target("ping", 0, nil, 0).IPVersion; v != 6 {
		t.Errorf("ip version = %d, want 6", v)
	}
	if v := (planTarget{id: id, ipVersion: 6}).target("ping", 4, nil, 0).IPVersion; v != 4 {
		t.Errorf("ip version = %d, want 4", v)
	}
}

func TestLimiters(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	k := newKeyedLimiter()
	for i := 0; i < 3; i++ {
		if ok, _ := k.allowN("ip", 3.0/60, 3, 1, now); !ok {
			t.Fatalf("request %d inside the burst refused", i)
		}
	}
	ok, wait := k.allowN("ip", 3.0/60, 3, 1, now)
	if ok || wait < 15*time.Second || wait > 25*time.Second {
		t.Fatalf("fourth request: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := k.allowN("other", 3.0/60, 3, 1, now); !ok {
		t.Fatal("another key must have its own bucket")
	}
	// A refused request must not consume tokens.
	if ok, _ := k.allowN("ip", 3.0/60, 3, 1, now.Add(21*time.Second)); !ok {
		t.Fatal("token not refilled after the announced wait")
	}
	k.prune(now.Add(time.Hour), time.Minute)
	if len(k.m) != 0 {
		t.Fatal("idle buckets not pruned")
	}

	c := newWindowCounter(time.Hour)
	limits := []windowLimit{{"ip:a", 2}, {"net:a", 3}, {"global", 4}}
	for i := 0; i < 2; i++ {
		if ok, _ := c.take(now, limits...); !ok {
			t.Fatalf("take %d refused", i)
		}
	}
	ok, wait = c.take(now.Add(10*time.Minute), limits...)
	if ok || wait != 50*time.Minute {
		t.Fatalf("third take: ok=%v wait=%v", ok, wait)
	}
	// A refused take counts nowhere: another address of the network still fits.
	if ok, _ := c.take(now, windowLimit{"ip:b", 2}, windowLimit{"net:a", 3}, windowLimit{"global", 4}); !ok {
		t.Fatal("second address refused although the network has room")
	}
	if ok, _ := c.take(now, windowLimit{"ip:c", 2}, windowLimit{"net:a", 3}, windowLimit{"global", 4}); ok {
		t.Fatal("network limit not enforced")
	}
	// A refund frees the slot, a new window resets the count.
	c.refund(windowLimit{"ip:b", 2}, windowLimit{"net:a", 3}, windowLimit{"global", 4})
	if ok, _ := c.take(now, windowLimit{"ip:c", 2}, windowLimit{"net:a", 3}, windowLimit{"global", 4}); !ok {
		t.Fatal("refund did not free the slot")
	}
	if ok, _ := c.take(now.Add(61*time.Minute), limits...); !ok {
		t.Fatal("new window refused")
	}
}
