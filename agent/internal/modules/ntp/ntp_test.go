package ntp

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// toTimestamp is the inverse of timestamp.
func toTimestamp(t time.Time) uint64 {
	sec := uint64(t.Unix()+eraSeconds) & 0xffffffff
	frac := uint64(t.Nanosecond()) << 32 / uint64(time.Second)
	return sec<<32 | frac
}

// serverPacket describes a reply of the fake server.
type serverPacket struct {
	leap, version, mode, stratum int
	rootDelay, rootDisp          uint32 // NTP short format
	refID                        string
	origin                       []byte // nil: echo the request's transmit timestamp
	clock                        time.Time
	zeroTimes                    bool
	short                        bool
}

func (p serverPacket) encode(req []byte) []byte {
	b := make([]byte, packetSize)
	b[0] = byte(p.leap<<6 | p.version<<3 | p.mode)
	b[1] = byte(p.stratum)
	binary.BigEndian.PutUint32(b[4:8], p.rootDelay)
	binary.BigEndian.PutUint32(b[8:12], p.rootDisp)
	copy(b[12:16], p.refID)
	if p.origin != nil {
		copy(b[24:32], p.origin)
	} else {
		copy(b[24:32], req[40:48])
	}
	if !p.zeroTimes {
		ts := toTimestamp(p.clock)
		binary.BigEndian.PutUint64(b[16:24], ts)
		binary.BigEndian.PutUint64(b[32:40], ts)
		binary.BigEndian.PutUint64(b[40:48], ts)
	}
	if p.short {
		return b[:20]
	}
	return b
}

func good(clock time.Time) serverPacket {
	return serverPacket{version: 4, mode: modeServer, stratum: 2, rootDelay: 0x8000, rootDisp: 0x400,
		refID: string([]byte{192, 0, 2, 1}), clock: clock}
}

// fakeServer answers NTP requests on a random loopback port. behave returns
// the replies for the n-th request (1-based), each with a delay before it is
// sent.
type fakeServer struct {
	port     int
	requests atomic.Int64
}

type timedReply struct {
	after  time.Duration
	packet serverPacket
}

func startServer(t *testing.T, network, addr string, behave func(n int64) []timedReply) *fakeServer {
	t.Helper()
	pc, err := net.ListenPacket(network, addr)
	if err != nil {
		if network == "udp6" {
			t.Skipf("no IPv6 loopback: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	s := &fakeServer{port: pc.LocalAddr().(*net.UDPAddr).Port}
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < packetSize || buf[0]&0x7 != modeClient || buf[0]>>3&0x7 != version {
				continue
			}
			req := append([]byte(nil), buf[:n]...)
			count := s.requests.Add(1)
			for _, r := range behave(count) {
				time.Sleep(r.after)
				p := r.packet
				if p.clock.IsZero() {
					p.clock = time.Now()
				}
				_, _ = pc.WriteTo(p.encode(req), from)
			}
		}
	}()
	return s
}

func loopbackEnv() *measure.Env {
	return &measure.Env{
		Guard: netguard.New(netguard.Options{AllowPrivate: []netip.Prefix{
			netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		}, AllowLoopback: true, TestAnchorAnyPort: true}),
		HasIPv4: true, HasIPv6: true, Now: time.Now,
	}
}

func strictEnv() *measure.Env {
	return &measure.Env{Guard: netguard.New(netguard.Options{}), HasIPv4: true, HasIPv6: true, Now: time.Now}
}

func run(t *testing.T, env *measure.Env, target protocol.Target, samples int, timeout time.Duration) protocol.Result {
	t.Helper()
	raw, _ := json.Marshal(protocol.NTPParams{Samples: samples})
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res := (&Module{}).Run(ctx, env, measure.Request{Target: target, Params: raw, Timeout: timeout})
	if res.NTP == nil {
		t.Fatal("result without NTP detail")
	}
	if res.Success != (res.ErrorClass == protocol.ErrNone) {
		t.Fatalf("success=%v with class %q", res.Success, res.ErrorClass)
	}
	if len(res.ErrorDetail) > 200 {
		t.Fatalf("error detail has %d characters", len(res.ErrorDetail))
	}
	return res
}

func target(port int) protocol.Target {
	return protocol.Target{ID: "ntp1", Host: "127.0.0.1", Port: port, Anchor: true}
}

func TestExchange(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
		return []timedReply{{0, good(time.Now().Add(250 * time.Millisecond))}}
	})
	res := run(t, loopbackEnv(), target(srv.port), 0, 3*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	d := res.NTP
	if math.Abs(d.OffsetMs-250) > 60 {
		t.Errorf("offset %.3f ms, want about 250", d.OffsetMs)
	}
	if d.DelayMs < 0 || d.DelayMs > 200 {
		t.Errorf("delay %.3f ms", d.DelayMs)
	}
	if d.Stratum != 2 || d.Leap != 0 || d.Version != 4 || !d.Synchronized {
		t.Errorf("detail %+v", d)
	}
	if d.RootDelayMs != 500 || d.RootDispMs != 15.625 {
		t.Errorf("root delay %v ms, root dispersion %v ms, want 500 and 15.625", d.RootDelayMs, d.RootDispMs)
	}
	if d.ReferenceID != "192.0.2.1" {
		t.Errorf("reference id %q", d.ReferenceID)
	}
	if res.IPVersion != 4 || res.ResolvedIP != "127.0.0.1" {
		t.Errorf("ip version %d resolved %q", res.IPVersion, res.ResolvedIP)
	}
	if res.BytesSent != packetSize+28 || res.BytesReceived != packetSize+28 {
		t.Errorf("bytes sent %d received %d, want %d each", res.BytesSent, res.BytesReceived, packetSize+28)
	}
	if srv.requests.Load() != 1 {
		t.Errorf("%d requests for one sample", srv.requests.Load())
	}
}

func TestInjectedClock(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
		return []timedReply{{0, good(time.Time{})}}
	})
	env := loopbackEnv()
	env.Now = func() time.Time { return time.Now().Add(10 * time.Second) } // node clock runs 10 s fast
	res := run(t, env, target(srv.port), 1, 3*time.Second)
	if !res.Success || math.Abs(res.NTP.OffsetMs+10000) > 60 {
		t.Fatalf("offset %.3f ms, want about -10000 (%s)", res.NTP.OffsetMs, res.ErrorDetail)
	}
}

func TestStratumOneReferenceID(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
		p := good(time.Time{})
		p.stratum, p.refID = 1, "GPS"
		return []timedReply{{0, p}}
	})
	res := run(t, loopbackEnv(), target(srv.port), 1, 3*time.Second)
	if !res.Success || res.NTP.ReferenceID != "GPS" || res.NTP.Stratum != 1 {
		t.Fatalf("reference id %q stratum %d", res.NTP.ReferenceID, res.NTP.Stratum)
	}
}

func TestKissOfDeath(t *testing.T) {
	for _, code := range []string{"RATE", "DENY", "RSTR"} {
		t.Run(code, func(t *testing.T) {
			srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
				return []timedReply{{0, serverPacket{leap: 3, version: 4, mode: modeServer, stratum: 0, refID: code, zeroTimes: true}}}
			})
			res := run(t, loopbackEnv(), target(srv.port), 4, 5*time.Second)
			if res.ErrorClass != protocol.ErrNTPKissOfDeath {
				t.Fatalf("class %q (%s), want ntp_kiss_of_death", res.ErrorClass, res.ErrorDetail)
			}
			if res.NTP.ReferenceID != code || res.NTP.Stratum != 0 || res.NTP.Synchronized {
				t.Errorf("detail %+v", res.NTP)
			}
			if !strings.Contains(res.ErrorDetail, code) {
				t.Errorf("detail %q does not name the kiss code", res.ErrorDetail)
			}
			// Back off: nothing is sent after the kiss.
			time.Sleep(sampleGap + 100*time.Millisecond)
			if n := srv.requests.Load(); n != 1 {
				t.Errorf("%d requests, want 1: the module kept sending after the kiss", n)
			}
		})
	}
}

func TestSpoofedReplies(t *testing.T) {
	forged := good(time.Time{})
	forged.origin = []byte{1, 2, 3, 4, 5, 6, 7, 8}
	forged.stratum = 1
	forged.refID = "EVIL"

	t.Run("forged reply before the real one", func(t *testing.T) {
		srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
			f := forged
			f.clock = time.Now().Add(time.Hour)
			return []timedReply{{0, f}, {20 * time.Millisecond, good(time.Time{})}}
		})
		res := run(t, loopbackEnv(), target(srv.port), 1, 3*time.Second)
		if !res.Success {
			t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
		}
		if res.NTP.ReferenceID != "192.0.2.1" || math.Abs(res.NTP.OffsetMs) > 200 {
			t.Errorf("the forged reply was used: refid %q offset %.1f ms", res.NTP.ReferenceID, res.NTP.OffsetMs)
		}
	})

	t.Run("only forged replies", func(t *testing.T) {
		srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
			return []timedReply{{0, forged}, {0, forged}}
		})
		res := run(t, loopbackEnv(), target(srv.port), 1, 500*time.Millisecond)
		if res.ErrorClass != protocol.ErrTimeout {
			t.Fatalf("class %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
		}
		if !strings.Contains(res.ErrorDetail, "2 invalid replies discarded") {
			t.Errorf("detail %q does not mention the discarded replies", res.ErrorDetail)
		}
		if res.NTP.Stratum != 0 || res.NTP.ReferenceID != "" {
			t.Errorf("data of a forged reply leaked into the result: %+v", res.NTP)
		}
	})

	t.Run("forged kiss of death cannot silence the node", func(t *testing.T) {
		srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
			kiss := serverPacket{leap: 3, version: 4, mode: modeServer, stratum: 0, refID: "DENY", zeroTimes: true,
				origin: []byte{9, 9, 9, 9, 9, 9, 9, 9}}
			return []timedReply{{0, kiss}, {20 * time.Millisecond, good(time.Time{})}}
		})
		res := run(t, loopbackEnv(), target(srv.port), 1, 3*time.Second)
		if !res.Success {
			t.Fatalf("class %q (%s): the forged kiss was believed", res.ErrorClass, res.ErrorDetail)
		}
	})
}

func TestInvalidReplies(t *testing.T) {
	cases := map[string]func(p *serverPacket){
		"short packet":      func(p *serverPacket) { p.short = true },
		"client mode":       func(p *serverPacket) { p.mode = modeClient },
		"broadcast mode":    func(p *serverPacket) { p.mode = 5 },
		"version 0":         func(p *serverPacket) { p.version = 0 },
		"zero timestamps":   func(p *serverPacket) { p.zeroTimes = true },
		"version 7 (bogus)": func(p *serverPacket) { p.version = 7 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
				p := good(time.Time{})
				mutate(&p)
				return []timedReply{{0, p}}
			})
			res := run(t, loopbackEnv(), target(srv.port), 1, 400*time.Millisecond)
			if res.ErrorClass != protocol.ErrTimeout || !strings.Contains(res.ErrorDetail, "1 invalid replies discarded") {
				t.Fatalf("class %q (%s), want timeout with one discarded reply", res.ErrorClass, res.ErrorDetail)
			}
		})
	}
}

func TestUnsynchronizedServer(t *testing.T) {
	cases := []struct {
		name          string
		leap, stratum int
	}{
		{"leap alarm", 3, 2},
		{"stratum 16", 0, 16},
		{"both", 3, 16},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
				p := good(time.Time{})
				p.leap, p.stratum = tc.leap, tc.stratum
				return []timedReply{{0, p}}
			})
			res := run(t, loopbackEnv(), target(srv.port), 1, 3*time.Second)
			// The exchange worked; what the server says about itself is data.
			if !res.Success || res.NTP.Synchronized {
				t.Fatalf("success=%v synchronized=%v (%s)", res.Success, res.NTP.Synchronized, res.ErrorDetail)
			}
			if res.NTP.Leap != tc.leap || res.NTP.Stratum != tc.stratum {
				t.Errorf("leap %d stratum %d", res.NTP.Leap, res.NTP.Stratum)
			}
		})
	}
}

func TestLowestDelaySampleWins(t *testing.T) {
	// The second of three replies is the fastest. Each carries its number
	// in the root delay field so the chosen one can be identified.
	delays := []time.Duration{120 * time.Millisecond, 5 * time.Millisecond, 60 * time.Millisecond}
	srv := startServer(t, "udp4", "127.0.0.1:0", func(n int64) []timedReply {
		p := good(time.Time{})
		p.rootDelay = uint32(n) << 16 // n seconds
		return []timedReply{{delays[(n-1)%3], p}}
	})
	res := run(t, loopbackEnv(), target(srv.port), 3, 10*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	if srv.requests.Load() != 3 {
		t.Errorf("%d requests, want 3", srv.requests.Load())
	}
	if res.NTP.RootDelayMs != 2000 {
		t.Errorf("sample %v was reported, want the second (lowest delay)", res.NTP.RootDelayMs/1000)
	}
	if res.NTP.DelayMs > 50 {
		t.Errorf("delay %.1f ms is not the lowest", res.NTP.DelayMs)
	}
	if res.BytesSent != 3*(packetSize+28) {
		t.Errorf("bytes sent %d", res.BytesSent)
	}
}

func TestOneLostSampleIsNotAFailure(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(n int64) []timedReply {
		if n == 1 {
			return nil
		}
		return []timedReply{{0, good(time.Time{})}}
	})
	res := run(t, loopbackEnv(), target(srv.port), 2, 2*time.Second)
	if !res.Success || srv.requests.Load() != 2 {
		t.Fatalf("success=%v requests=%d (%s)", res.Success, srv.requests.Load(), res.ErrorDetail)
	}
}

func TestTimeout(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply { return nil })
	start := time.Now()
	res := run(t, loopbackEnv(), target(srv.port), 2, 600*time.Millisecond)
	if res.ErrorClass != protocol.ErrTimeout {
		t.Fatalf("class %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("deadline not honored: %v", elapsed)
	}
	if res.BytesSent == 0 || res.BytesReceived != 0 {
		t.Errorf("bytes sent %d received %d", res.BytesSent, res.BytesReceived)
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start = time.Now()
	res = (&Module{}).Run(ctx, loopbackEnv(), measure.Request{Target: target(srv.port), Timeout: 30 * time.Second})
	if res.Success || time.Since(start) > 2*time.Second {
		t.Errorf("cancel not honored: success=%v after %v", res.Success, time.Since(start))
	}
}

func TestClosedPort(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	pc.Close()
	res := run(t, loopbackEnv(), target(port), 2, time.Second)
	// ICMP port unreachable normally arrives at once.
	if res.ErrorClass != protocol.ErrConnRefused && res.ErrorClass != protocol.ErrTimeout {
		t.Fatalf("class %q (%s), want connection_refused or timeout", res.ErrorClass, res.ErrorDetail)
	}
}

func TestBlockedDestinations(t *testing.T) {
	srv := startServer(t, "udp4", "127.0.0.1:0", func(int64) []timedReply {
		return []timedReply{{0, good(time.Time{})}}
	})
	cases := []protocol.Target{
		{Host: "127.0.0.1", Port: srv.port, Anchor: true},
		{Host: "10.0.0.1"},
		{Host: "192.168.178.1", Port: 123},
		{Host: "169.254.169.254"},
		{Host: "100.100.100.200"},
		{Host: "fe80::1"},
		{Host: "fd12:3456::1"},
		{Host: "::ffff:10.0.0.1"},
		{Host: "ntp.internal"},
		{Host: "localhost", Port: srv.port, Anchor: true},
	}
	for _, tc := range cases {
		t.Run(tc.Host, func(t *testing.T) {
			res := run(t, strictEnv(), tc, 1, time.Second)
			if res.ErrorClass != protocol.ErrBlockedByPolicy {
				t.Fatalf("class %q (%s), want blocked_by_policy", res.ErrorClass, res.ErrorDetail)
			}
			if res.BytesSent != 0 {
				t.Errorf("%d bytes sent to a blocked destination", res.BytesSent)
			}
		})
	}
	if n := srv.requests.Load(); n != 0 {
		t.Errorf("%d requests reached the server", n)
	}
}

func TestIPv6(t *testing.T) {
	srv := startServer(t, "udp6", "[::1]:0", func(int64) []timedReply {
		return []timedReply{{0, good(time.Time{})}}
	})
	res := run(t, loopbackEnv(), protocol.Target{Host: "::1", Port: srv.port, Anchor: true}, 1, 3*time.Second)
	if !res.Success || res.IPVersion != 6 || res.ResolvedIP != "::1" {
		t.Fatalf("success=%v version=%d ip=%q (%s)", res.Success, res.IPVersion, res.ResolvedIP, res.ErrorDetail)
	}
	if res.BytesSent != packetSize+48 {
		t.Errorf("bytes sent %d, want %d", res.BytesSent, packetSize+48)
	}
}

func TestValidate(t *testing.T) {
	m := &Module{}
	valid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"defaults", protocol.Target{Host: "time.cloudflare.com"}, ``},
		{"null params", protocol.Target{Host: "time.cloudflare.com"}, `null`},
		{"explicit port", protocol.Target{Host: "162.159.200.1", Port: 123}, `{"samples":4}`},
		{"anchor on another port", protocol.Target{Host: "198.51.100.1", Port: 11123, Anchor: true}, `{"samples":2}`},
		{"ipv6", protocol.Target{Host: "2606:4700:f1::1", IPVersion: 6}, `{}`},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err != nil {
				t.Fatalf("rejected: %v", err)
			}
		})
	}
	invalid := []struct {
		name   string
		target protocol.Target
		params string
	}{
		{"too many samples", protocol.Target{Host: "time.cloudflare.com"}, `{"samples":5}`},
		{"negative samples", protocol.Target{Host: "time.cloudflare.com"}, `{"samples":-1}`},
		{"unknown field", protocol.Target{Host: "time.cloudflare.com"}, `{"samples":1,"version":3}`},
		{"wrong type", protocol.Target{Host: "time.cloudflare.com"}, `{"samples":"2"}`},
		{"port not allowed", protocol.Target{Host: "time.cloudflare.com", Port: 53}, `{}`},
		{"port out of range", protocol.Target{Host: "time.cloudflare.com", Port: 65536, Anchor: true}, `{}`},
		{"empty host", protocol.Target{}, `{}`},
		{"bad host", protocol.Target{Host: "time server"}, `{}`},
		{"ip version", protocol.Target{Host: "time.cloudflare.com", IPVersion: 7}, `{}`},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if err := m.Validate(tc.target, json.RawMessage(tc.params)); err == nil {
				t.Fatal("accepted")
			}
			res := m.Run(context.Background(), strictEnv(), measure.Request{Target: tc.target, Params: json.RawMessage(tc.params), Timeout: time.Second})
			if res.ErrorClass != protocol.ErrInvalidParams || res.NTP == nil || res.BytesSent != 0 {
				t.Errorf("run: class %q, bytes sent %d", res.ErrorClass, res.BytesSent)
			}
		})
	}
}

func TestCost(t *testing.T) {
	m := &Module{}
	for samples := 1; samples <= protocol.NTPMaxSamples; samples++ {
		raw, _ := json.Marshal(protocol.NTPParams{Samples: samples})
		c := m.Cost(protocol.Target{Host: "time.cloudflare.com"}, raw)
		if c.Packets != samples || c.Bytes != int64(samples)*2*(packetSize+48) {
			t.Errorf("samples %d: cost %+v", samples, c)
		}
	}
	if c := m.Cost(protocol.Target{Host: "time.cloudflare.com"}, json.RawMessage(`{"samples":99}`)); c != (measure.Cost{}) {
		t.Errorf("cost of invalid params: %+v", c)
	}
}

func TestPacketFormat(t *testing.T) {
	nonce := [8]byte{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4}
	req := buildRequest(nonce)
	if len(req) != 48 || req[0] != 0x23 {
		t.Fatalf("request header %#x, length %d: want LI 0, VN 4, mode 3", req[0], len(req))
	}
	for i, b := range req[1:40] {
		if b != 0 {
			t.Fatalf("byte %d of the request is %#x, want zero", i+1, b)
		}
	}
	if [8]byte(req[40:48]) != nonce {
		t.Error("transmit timestamp does not carry the nonce")
	}

	// A reply as chrony sends it, taken apart by hand.
	wire := []byte{
		0x24, 0x02, 0x06, 0xe8, // LI 0, VN 4, mode 4, stratum 2, poll 6, precision -24
		0x00, 0x00, 0x01, 0x4a, // root delay 330/65536 s
		0x00, 0x00, 0x00, 0x7b, // root dispersion 123/65536 s
		0x0a, 0x14, 0x1e, 0x28, // reference ID 10.20.30.40
		0xec, 0xf8, 0x2a, 0x00, 0x00, 0x00, 0x00, 0x00, // reference timestamp
		0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04, // origin
		0xec, 0xf8, 0x2a, 0x10, 0x80, 0x00, 0x00, 0x00, // receive
		0xec, 0xf8, 0x2a, 0x10, 0xc0, 0x00, 0x00, 0x00, // transmit
	}
	r, err := parseReply(wire)
	if err != nil {
		t.Fatal(err)
	}
	if r.leap != 0 || r.version != 4 || r.mode != 4 || r.stratum != 2 || r.origin != nonce {
		t.Errorf("header %+v", r)
	}
	if r.referenceID() != "10.20.30.40" {
		t.Errorf("reference id %q", r.referenceID())
	}
	if got := r.rootDelay; got != time.Duration(330)*time.Second/65536 {
		t.Errorf("root delay %v", got)
	}
	wantReceive := time.Unix(0xecf82a10-eraSeconds, 500_000_000).UTC()
	if !r.receive.Equal(wantReceive) || r.transmit.Sub(r.receive) != 250*time.Millisecond {
		t.Errorf("receive %v (want %v), transmit-receive %v", r.receive, wantReceive, r.transmit.Sub(r.receive))
	}
	if _, err := parseReply(wire[:47]); err == nil {
		t.Error("47-byte packet accepted")
	}
}

func TestTimestampEras(t *testing.T) {
	if !timestamp(0).IsZero() {
		t.Error("zero timestamp is not 'unset'")
	}
	// Era 0: one second before the rollover.
	if got, want := timestamp(0xffffffff<<32), time.Date(2036, 2, 7, 6, 28, 15, 0, time.UTC); !got.Equal(want) {
		t.Errorf("end of era 0: %v, want %v", got, want)
	}
	// Era 1: the top bit is clear again.
	if got, want := timestamp(1<<32), time.Date(2036, 2, 7, 6, 28, 17, 0, time.UTC); !got.Equal(want) {
		t.Errorf("start of era 1: %v, want %v", got, want)
	}
	for _, ts := range []time.Time{
		time.Date(2026, 12, 3, 12, 0, 0, 123_456_000, time.UTC),
		time.Date(2040, 1, 1, 0, 0, 0, 999_000_000, time.UTC),
	} {
		if got := timestamp(toTimestamp(ts)); got.Sub(ts).Abs() > time.Microsecond {
			t.Errorf("round trip of %v gives %v", ts, got)
		}
	}
}

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeNTP)
	if !ok || m.Type() != protocol.TypeNTP {
		t.Fatal("ntp module is not registered")
	}
	if ok, reason := m.Available(context.Background(), loopbackEnv()); !ok || reason != "" {
		t.Errorf("available=%v reason=%q", ok, reason)
	}
}

// TestInternet talks to a public NTP server. It runs only with
// NETPULSE_TEST_INTERNET=1.
func TestInternet(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run")
	}
	res := run(t, strictEnv(), protocol.Target{Host: "time.cloudflare.com", IPVersion: 4}, 2, 10*time.Second)
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	d := res.NTP
	t.Logf("time.cloudflare.com (%s): stratum %d, offset %.3f ms, delay %.3f ms, root delay %.3f ms, root dispersion %.3f ms, refid %q, leap %d, version %d",
		res.ResolvedIP, d.Stratum, d.OffsetMs, d.DelayMs, d.RootDelayMs, d.RootDispMs, d.ReferenceID, d.Leap, d.Version)
	if !d.Synchronized || d.Stratum < 1 || d.Stratum > 15 || d.DelayMs <= 0 {
		t.Errorf("implausible result %+v", d)
	}
}
