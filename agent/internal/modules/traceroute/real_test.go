package traceroute

import (
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// These tests send real probes with the platform prober.

// localEnv returns an Env whose Guard exempts loopback and the given
// prefixes.
func localEnv(extra ...netip.Prefix) *measure.Env {
	allow := append([]netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}, extra...)
	return &measure.Env{Guard: netguard.New(netguard.Options{AllowPrivate: allow, AllowLoopback: true, TestAnchorAnyPort: true}), HasIPv4: true, HasIPv6: true, Now: time.Now}
}

func hasIPv6Loopback() bool {
	pc, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		return false
	}
	pc.Close()
	return true
}

func logTrace(t *testing.T, label string, res protocol.Result) {
	t.Helper()
	d := res.Traceroute
	t.Logf("%s: success=%v class=%q detail=%q reached=%v hop_count=%d hash=%s sent=%dB received=%dB in %.0f ms",
		label, res.Success, res.ErrorClass, res.ErrorDetail, d.Reached, d.HopCount, d.PathHash, res.BytesSent, res.BytesReceived, res.DurationMs)
	for _, h := range d.Hops {
		t.Logf("  %2d  %v  rtts=%v ms  replies=%d  %s", h.TTL, h.Addrs, h.RTTsMs, h.Replies, h.ICMPErr)
	}
}

// expectOneHop checks a trace whose destination is the first hop.
func expectOneHop(t *testing.T, res protocol.Result, dst string, probes int) {
	t.Helper()
	if !res.Success {
		t.Fatalf("failed: %s %s", res.ErrorClass, res.ErrorDetail)
	}
	d := res.Traceroute
	if !d.Reached || d.HopCount != 1 || len(d.Hops) != 1 {
		t.Fatalf("reached=%v hop count %d hops %d, want the destination at hop 1", d.Reached, d.HopCount, len(d.Hops))
	}
	h := d.Hops[0]
	if h.TTL != 1 || len(h.Addrs) != 1 || h.Addrs[0] != dst || h.Replies != probes || len(h.RTTsMs) != probes {
		t.Errorf("hop %+v, want %d replies from %s", h, probes, dst)
	}
	for _, rtt := range h.RTTsMs {
		if rtt < 0 || rtt > 500 {
			t.Errorf("rtt %v ms", rtt)
		}
	}
	if len(d.PathHash) != 32 || d.PathHash != pathHash(d.Hops) {
		t.Errorf("path hash %q", d.PathHash)
	}
	if res.BytesSent <= 0 || res.BytesReceived <= 0 {
		t.Errorf("bytes sent %d received %d", res.BytesSent, res.BytesReceived)
	}
}

func TestLoopbackICMP(t *testing.T) {
	caps := Capabilities()
	if !caps.ICMP {
		t.Skipf("icmp not available: %s", caps.Missing[methodICMP])
	}
	for _, paris := range []bool{true, false} {
		res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: "127.0.0.1"},
			protocol.TracerouteParams{ProbesPerHop: 3, HopTimeoutMs: 1000, Paris: &paris}, 20*time.Second)
		logTrace(t, "icmp 127.0.0.1 via "+caps.ICMPMode, res)
		expectOneHop(t, res, "127.0.0.1", 3)
		if res.IPVersion != 4 || res.ResolvedIP != "127.0.0.1" || res.Traceroute.Method != "icmp" {
			t.Errorf("ip version %d resolved %q method %q", res.IPVersion, res.ResolvedIP, res.Traceroute.Method)
		}
	}
}

func TestLoopbackICMPv6(t *testing.T) {
	caps := Capabilities()
	if !caps.ICMP {
		t.Skipf("icmp not available: %s", caps.Missing[methodICMP])
	}
	if !hasIPv6Loopback() {
		t.Skip("no IPv6 loopback")
	}
	res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: "::1", IPVersion: 6},
		protocol.TracerouteParams{HopTimeoutMs: 1000}, 20*time.Second)
	logTrace(t, "icmp ::1 via "+caps.ICMPMode, res)
	expectOneHop(t, res, "::1", 2)
	if res.IPVersion != 6 {
		t.Errorf("ip version %d", res.IPVersion)
	}
}

// TestLoopbackWithoutExemption runs the platform prober against the real
// Guard: nothing may be sent.
func TestLoopbackWithoutExemption(t *testing.T) {
	for _, method := range []string{"icmp", "udp", "tcp"} {
		res := runModule(t, &Module{}, publicEnv(), protocol.Target{Host: "127.0.0.1"},
			protocol.TracerouteParams{Method: method}, 5*time.Second)
		if res.ErrorClass != protocol.ErrBlockedByPolicy || res.BytesSent != 0 || len(res.Traceroute.Hops) != 0 {
			t.Errorf("%s: class %q, %d bytes sent, %d hops", method, res.ErrorClass, res.BytesSent, len(res.Traceroute.Hops))
		}
	}
}

// TestUnavailableMethod checks that a method this host cannot run is
// reported as unsupported with the reason.
func TestUnavailableMethod(t *testing.T) {
	caps := Capabilities()
	for method, works := range map[string]bool{"icmp": caps.ICMP, "udp": caps.UDP, "tcp": caps.TCP} {
		if works {
			continue
		}
		res := runModule(t, &Module{}, localEnv(), protocol.Target{Host: "127.0.0.1"},
			protocol.TracerouteParams{Method: method}, 5*time.Second)
		if res.ErrorClass != protocol.ErrUnsupported || res.ErrorDetail == "" || res.BytesSent != 0 {
			t.Errorf("%s: class %q detail %q", method, res.ErrorClass, res.ErrorDetail)
		}
		t.Logf("%s: %s", method, res.ErrorDetail)
	}
}

// TestInternet traces to public addresses. Only with
// NETPULSE_TEST_INTERNET=1.
func TestInternet(t *testing.T) {
	if os.Getenv("NETPULSE_TEST_INTERNET") != "1" {
		t.Skip("set NETPULSE_TEST_INTERNET=1 to run")
	}
	caps := Capabilities()
	for method, works := range map[string]bool{"icmp": caps.ICMP, "udp": caps.UDP, "tcp": caps.TCP} {
		if !works {
			t.Logf("%s: not available: %s", method, caps.Missing[method])
			continue
		}
		target := protocol.Target{Host: "1.1.1.1", IPVersion: 4}
		if method == "tcp" {
			target.Port = 443
		}
		res := runModule(t, &Module{}, publicEnv(), target,
			protocol.TracerouteParams{Method: method, HopTimeoutMs: 1000, MaxSilentHops: 5}, 60*time.Second)
		logTrace(t, method+" 1.1.1.1", res)
		if res.ErrorClass != protocol.ErrNone && res.ErrorClass != protocol.ErrNoICMPReply && res.ErrorClass != protocol.ErrTimeout {
			t.Errorf("%s: class %q (%s)", method, res.ErrorClass, res.ErrorDetail)
		}
	}
}
