package tcp

import (
	"context"
	"encoding/json"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/protocol"
)

func run(t *testing.T, env *measure.Env, target protocol.Target, timeout time.Duration) protocol.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return Module{}.Run(ctx, env, measure.Request{Target: target, Timeout: timeout})
}

func TestRegistered(t *testing.T) {
	m, ok := measure.Lookup(protocol.TypeTCP)
	if !ok || m.Type() != protocol.TypeTCP {
		t.Fatal("tcp module is not registered")
	}
	if ok, reason := m.Available(context.Background(), modtest.Env(nil)); !ok || reason != "" {
		t.Errorf("Available = %v, %q", ok, reason)
	}
	if c := m.Cost(protocol.Target{}, nil); c.Bytes <= 0 || c.Packets <= 0 {
		t.Errorf("Cost = %+v", c)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name   string
		target protocol.Target
		params string
		ok     bool
	}{
		{"443", protocol.Target{Host: "example.org", Port: 443}, ``, true},
		{"53 with empty object", protocol.Target{Host: "example.org", Port: 53}, `{}`, true},
		{"null params", protocol.Target{Host: "1.1.1.1", Port: 853}, `null`, true},
		{"anchor on any port", protocol.Target{Host: "anchor.example.org", Port: 5201, Anchor: true}, ``, true},
		{"ssh", protocol.Target{Host: "example.org", Port: 22}, ``, false},
		{"smtp", protocol.Target{Host: "example.org", Port: 25}, ``, false},
		{"rdp", protocol.Target{Host: "example.org", Port: 3389}, ``, false},
		{"no port", protocol.Target{Host: "example.org"}, ``, false},
		{"port out of range", protocol.Target{Host: "example.org", Port: 70000, Anchor: true}, ``, false},
		{"no host", protocol.Target{Port: 443}, ``, false},
		{"bad ip version", protocol.Target{Host: "example.org", Port: 443, IPVersion: 7}, ``, false},
		{"unknown param", protocol.Target{Host: "example.org", Port: 443}, `{"payload":"GET /"}`, false},
		{"params not an object", protocol.Target{Host: "example.org", Port: 443}, `[]`, false},
	}
	for _, tc := range cases {
		err := Module{}.Validate(tc.target, json.RawMessage(tc.params))
		if (err == nil) != tc.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

// elapsed reports whether a duration measured against a loopback listener is
// plausible. On Windows the monotonic clock of Go advances in steps of up to a
// millisecond, so a loopback handshake can measure as 0 ms there. Everywhere
// else it must be above zero.
func elapsed(ms float64) bool {
	if runtime.GOOS == "windows" {
		return ms >= 0
	}
	return ms > 0
}

func TestConnectSuccess(t *testing.T) {
	ln := modtest.Listen(t, nil)
	env := modtest.Env(map[string][]string{"svc.example.org": {"127.0.0.1"}})
	for _, host := range []string{"127.0.0.1", "svc.example.org"} {
		res := run(t, env, protocol.Target{Host: host, Port: ln.Port(), Anchor: true}, 5*time.Second)
		if !res.Success || res.ErrorClass != protocol.ErrNone {
			t.Fatalf("%s: %+v", host, res)
		}
		if res.TCP == nil || res.TCP.Port != ln.Port() || !elapsed(res.TCP.ConnectMs) {
			t.Errorf("%s: detail = %+v", host, res.TCP)
		}
		if res.IPVersion != 4 || res.ResolvedIP != "127.0.0.1" {
			t.Errorf("%s: ip = %d %q", host, res.IPVersion, res.ResolvedIP)
		}
		if res.BytesSent <= 0 || res.BytesReceived <= 0 || !elapsed(res.DurationMs) {
			t.Errorf("%s: counters = %d/%d, duration %v", host, res.BytesSent, res.BytesReceived, res.DurationMs)
		}
		if res.DurationMs < res.TCP.ConnectMs {
			t.Errorf("%s: duration %v shorter than connect %v", host, res.DurationMs, res.TCP.ConnectMs)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for ln.Accepted.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := ln.Accepted.Load(); n != 2 {
		t.Errorf("listener accepted %d connections, want 2", n)
	}
}

func TestConnectIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	res := run(t, modtest.Env(nil), protocol.Target{Host: "::1", Port: port, Anchor: true, IPVersion: 6}, 5*time.Second)
	if !res.Success || res.IPVersion != 6 || res.ResolvedIP != "::1" {
		t.Fatalf("%+v", res)
	}
}

func TestConnectRefused(t *testing.T) {
	port := modtest.ClosedPort(t)
	// Windows retries the SYN for about two seconds before it reports a
	// refusal, so the budget is generous.
	res := run(t, modtest.Env(nil), protocol.Target{Host: "127.0.0.1", Port: port, Anchor: true}, 10*time.Second)
	if res.Success || res.ErrorClass != protocol.ErrConnRefused {
		t.Fatalf("class = %q (%s), want connection_refused", res.ErrorClass, res.ErrorDetail)
	}
	if res.TCP == nil || res.TCP.ConnectMs != 0 || res.ResolvedIP != "127.0.0.1" {
		t.Errorf("detail = %+v, ip %q", res.TCP, res.ResolvedIP)
	}
}

func TestConnectTimeout(t *testing.T) {
	ln := modtest.Listen(t, nil)
	// The deadline has already passed when the dial starts: the connect is
	// abandoned and reported as a timeout, whatever the peer would have said.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	res := Module{}.Run(ctx, modtest.Env(nil), measure.Request{Target: protocol.Target{Host: "127.0.0.1", Port: ln.Port(), Anchor: true}})
	if res.Success || res.ErrorClass != protocol.ErrTimeout {
		t.Fatalf("class = %q (%s), want timeout", res.ErrorClass, res.ErrorDetail)
	}
}

func TestBlocked(t *testing.T) {
	ln := modtest.Listen(t, nil)
	strict := modtest.StrictEnv(map[string][]string{
		"rebind.example.org": {"127.0.0.1"},
		"meta.example.org":   {"169.254.169.254"},
	})
	cases := []struct {
		name   string
		env    *measure.Env
		target protocol.Target
		want   protocol.ErrorClass
	}{
		{"loopback literal", strict, protocol.Target{Host: "127.0.0.1", Port: ln.Port(), Anchor: true}, protocol.ErrBlockedByPolicy},
		{"name resolving to loopback", strict, protocol.Target{Host: "rebind.example.org", Port: ln.Port(), Anchor: true}, protocol.ErrBlockedByPolicy},
		{"name resolving to metadata", strict, protocol.Target{Host: "meta.example.org", Port: 80}, protocol.ErrBlockedByPolicy},
		{"private literal", strict, protocol.Target{Host: "10.0.0.1", Port: 443}, protocol.ErrBlockedByPolicy},
		{"mapped loopback", strict, protocol.Target{Host: "::ffff:127.0.0.1", Port: ln.Port(), Anchor: true}, protocol.ErrBlockedByPolicy},
		{"localhost", strict, protocol.Target{Host: "localhost", Port: 443}, protocol.ErrBlockedByPolicy},
		{"decimal notation", strict, protocol.Target{Host: "2130706433", Port: 443}, protocol.ErrBlockedByPolicy},
		{"port outside the list", modtest.Env(nil), protocol.Target{Host: "127.0.0.1", Port: ln.Port()}, protocol.ErrInvalidParams},
		{"nxdomain", strict, protocol.Target{Host: "missing.example.org", Port: 443}, protocol.ErrDNSNXDomain},
	}
	for _, tc := range cases {
		res := run(t, tc.env, tc.target, 3*time.Second)
		if res.Success || res.ErrorClass != tc.want {
			t.Errorf("%s: class = %q (%s), want %q", tc.name, res.ErrorClass, res.ErrorDetail, tc.want)
		}
		if res.TCP == nil {
			t.Errorf("%s: typed detail missing", tc.name)
		}
		if res.BytesSent != 0 || res.BytesReceived != 0 {
			t.Errorf("%s: a refused measurement reports traffic (%d/%d)", tc.name, res.BytesSent, res.BytesReceived)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := ln.Accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached the listener", n)
	}

	// The plan blocklist wins over the operator exemption.
	env := modtest.Env(nil)
	env.Guard.SetBlocklist([]string{"127.0.0.1/32"})
	res := run(t, env, protocol.Target{Host: "127.0.0.1", Port: ln.Port(), Anchor: true}, 3*time.Second)
	if res.ErrorClass != protocol.ErrBlockedByPolicy {
		t.Errorf("blocklisted exempt address: class = %q", res.ErrorClass)
	}
}

// Without a route in the local routing table the connect fails before any
// packet leaves the host. That is reported as no_route, not as an answer of
// the network. The test only runs where the machine has no IPv6 route, so
// that it never sends a packet to the address it uses.
func TestNoRoute(t *testing.T) {
	const addr = "2606:4700:4700::1111"
	c, err := net.DialTimeout("udp6", net.JoinHostPort(addr, "9"), time.Second)
	if err == nil {
		c.Close()
		t.Skip("this machine has an IPv6 route")
	}
	if class := measure.ClassifyNetError(err); class != protocol.ErrNetUnreachable && class != protocol.ErrHostUnreachable {
		t.Skipf("IPv6 is unavailable in another way: %v", err)
	}
	res := run(t, modtest.StrictEnv(nil), protocol.Target{Host: addr, Port: 443, IPVersion: 6}, 3*time.Second)
	if res.Success || res.ErrorClass != protocol.ErrNoRoute {
		t.Fatalf("class = %q (%s), want no_route", res.ErrorClass, res.ErrorDetail)
	}
	if res.BytesSent != 0 {
		t.Errorf("no_route reports %d bytes sent", res.BytesSent)
	}
}

func TestFailedConnectBytes(t *testing.T) {
	if s, r := failedConnectBytes(4, protocol.ErrConnRefused, time.Millisecond); s != 60 || r != 40 {
		t.Errorf("refused v4 = %d/%d", s, r)
	}
	if s, r := failedConnectBytes(6, protocol.ErrBlockedByPolicy, time.Second); s != 0 || r != 0 {
		t.Errorf("blocked = %d/%d", s, r)
	}
	// 1 SYN at once, retransmits after 1 s and 3 s: three within 3.5 s.
	if s, r := failedConnectBytes(4, protocol.ErrTimeout, 3500*time.Millisecond); s != 180 || r != 0 {
		t.Errorf("timeout after 3.5 s = %d/%d, want 180/0", s, r)
	}
	if s, _ := failedConnectBytes(6, protocol.ErrTimeout, 100*time.Millisecond); s != 80 {
		t.Errorf("timeout after 100 ms v6 = %d, want 80", s)
	}
}
