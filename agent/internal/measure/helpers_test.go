package measure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func opErr(errno syscall.Errno) error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestClassifyNetError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want protocol.ErrorClass
	}{
		{"nil", nil, protocol.ErrNone},
		{"refused", opErr(ErrnoConnRefused), protocol.ErrConnRefused},
		{"reset", opErr(ErrnoConnReset), protocol.ErrConnReset},
		{"network unreachable", opErr(ErrnoNetUnreach), protocol.ErrNetUnreachable},
		{"host unreachable", opErr(ErrnoHostUnreach), protocol.ErrHostUnreachable},
		{"kernel timeout", opErr(ErrnoTimedOut), protocol.ErrTimeout},
		{"network down", opErr(ErrnoNetDown), protocol.ErrLocalNetwork},
		{"context deadline", fmt.Errorf("dial: %w", context.DeadlineExceeded), protocol.ErrTimeout},
		{"io deadline", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, protocol.ErrTimeout},
		{"net timeout", &net.OpError{Op: "dial", Err: timeoutErr{}}, protocol.ErrTimeout},
		{"eof", io.EOF, protocol.ErrConnReset},
		{"unexpected eof", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), protocol.ErrConnReset},
		{"policy", &net.OpError{Op: "dial", Err: &netguard.BlockedError{Addr: "10.0.0.1", Reason: netguard.ReasonPrivate}}, protocol.ErrBlockedByPolicy},
		{"unknown", errors.New("something else"), protocol.ErrNone},
	}
	for _, tc := range cases {
		if got := ClassifyNetError(tc.err); got != tc.want {
			t.Errorf("%s: ClassifyNetError = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestClassifyResolveError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want protocol.ErrorClass
	}{
		{"nil", nil, protocol.ErrNone},
		{"blocked", &netguard.BlockedError{Addr: "x", Reason: netguard.ReasonPrivate}, protocol.ErrBlockedByPolicy},
		{"no address", netguard.ErrNoAddress, protocol.ErrNoAddress},
		{"nxdomain", &net.DNSError{Err: "no such host", IsNotFound: true}, protocol.ErrDNSNXDomain},
		{"dns timeout", &net.DNSError{Err: "i/o timeout", IsTimeout: true}, protocol.ErrDNSTimeout},
		{"servfail", &net.DNSError{Err: "server misbehaving"}, protocol.ErrDNSServFail},
		{"other dns", &net.DNSError{Err: "cannot unmarshal DNS message"}, protocol.ErrDNSOther},
		{"deadline", context.DeadlineExceeded, protocol.ErrDNSTimeout},
		{"unknown", errors.New("boom"), protocol.ErrDNSOther},
	}
	for _, tc := range cases {
		if got := ClassifyResolveError(tc.err); got != tc.want {
			t.Errorf("%s: ClassifyResolveError = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func testEnv(opts netguard.Options) *Env {
	return &Env{Guard: netguard.New(opts), Now: time.Now}
}

// hasRouteTo asks the routing table directly, without a Guard: a connected
// UDP socket selects a route but sends nothing.
func hasRouteTo(addr string) bool {
	c, err := net.DialTimeout("udp", net.JoinHostPort(addr, "9"), time.Second)
	if err != nil {
		class := ClassifyNetError(err)
		return class != protocol.ErrNetUnreachable && class != protocol.ErrHostUnreachable
	}
	c.Close()
	return true
}

func TestClassifyDialError(t *testing.T) {
	env := testEnv(netguard.Options{})
	ctx := context.Background()

	// Errors that are not about reachability keep their class.
	pub := netip.MustParseAddr("93.184.216.34")
	if got := ClassifyDialError(ctx, env, pub, opErr(ErrnoConnRefused)); got != protocol.ErrConnRefused {
		t.Errorf("refused = %q", got)
	}
	if got := ClassifyDialError(ctx, env, pub, context.DeadlineExceeded); got != protocol.ErrTimeout {
		t.Errorf("deadline = %q", got)
	}
	if got := ClassifyDialError(ctx, env, pub, errors.New("too many open files")); got != protocol.ErrInternal {
		t.Errorf("unknown = %q, want internal", got)
	}

	// "Unreachable" is the network's answer when the node has a route, and
	// "no route" when the local routing table has none. Which of the two
	// applies depends on the machine the test runs on, so the expectation
	// is derived from the routing table.
	for _, addr := range []string{"93.184.216.34", "2606:4700:4700::1111"} {
		wantNet, wantHost := protocol.ErrNetUnreachable, protocol.ErrHostUnreachable
		if !hasRouteTo(addr) {
			wantNet, wantHost = protocol.ErrNoRoute, protocol.ErrNoRoute
		}
		a := netip.MustParseAddr(addr)
		if got := ClassifyDialError(ctx, env, a, opErr(ErrnoNetUnreach)); got != wantNet {
			t.Errorf("%s: network unreachable classified as %q, want %q", addr, got, wantNet)
		}
		if got := ClassifyDialError(ctx, env, a, opErr(ErrnoHostUnreach)); got != wantHost {
			t.Errorf("%s: host unreachable classified as %q, want %q", addr, got, wantHost)
		}
		if HasLocalRoute(env, a) != hasRouteTo(addr) {
			t.Errorf("%s: HasLocalRoute disagrees with the routing table", addr)
		}
		t.Logf("%s: local route present: %v", addr, hasRouteTo(addr))
	}
}

func TestDecodeParams(t *testing.T) {
	type params struct {
		Count int    `json:"count,omitempty"`
		Name  string `json:"name,omitempty"`
	}
	good := map[string]params{
		``:                         {},
		`null`:                     {},
		`  `:                       {},
		`{}`:                       {},
		`{"count":3}`:              {Count: 3},
		` {"count":3,"name":"x"} `: {Count: 3, Name: "x"},
	}
	for in, want := range good {
		var p params
		if err := DecodeParams(json.RawMessage(in), &p); err != nil || p != want {
			t.Errorf("DecodeParams(%q) = %+v, %v, want %+v", in, p, err, want)
		}
	}
	for _, in := range []string{
		`{"count":3,"command":"rm -rf /"}`, // unknown field
		`{"count":"3"}`,                    // wrong type
		`{"count":3}{"count":4}`,           // trailing data
		`[1,2]`,
		`{"count":`,
		`"x"`,
	} {
		var p params
		if err := DecodeParams(json.RawMessage(in), &p); err == nil {
			t.Errorf("DecodeParams(%q) accepted", in)
		}
	}
}

func TestCheckTarget(t *testing.T) {
	ok := []protocol.Target{
		{Host: "example.org"},
		{Host: "1.1.1.1", Port: 443, IPVersion: 4},
		{Host: "example.org", Port: 65535, IPVersion: 6},
	}
	for _, tg := range ok {
		if err := CheckTarget(tg); err != nil {
			t.Errorf("CheckTarget(%+v) = %v", tg, err)
		}
	}
	bad := []protocol.Target{
		{},
		{Host: strings.Repeat("a", 256)},
		{Host: "example.org", IPVersion: 5},
		{Host: "example.org", Port: -1},
		{Host: "example.org", Port: 65536},
	}
	for _, tg := range bad {
		if err := CheckTarget(tg); err == nil {
			t.Errorf("CheckTarget(%+v) accepted", tg)
		}
	}
}

func TestResolveTarget(t *testing.T) {
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		all := map[string][]string{
			"dual.example.org": {"2606:2800:220::1", "93.184.216.34"},
			"v4.example.org":   {"93.184.216.34"},
			"v6.example.org":   {"2606:2800:220::1"},
			"priv.example.org": {"10.0.0.1"},
		}
		ans, ok := all[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		var out []netip.Addr
		for _, s := range ans {
			a := netip.MustParseAddr(s)
			if network == "ip4" && !a.Is4() || network == "ip6" && !a.Is6() {
				continue
			}
			out = append(out, a)
		}
		return out, nil
	}
	cases := []struct {
		name       string
		v4, v6     bool
		host       string
		ipVersion  int
		wantAddr   string
		wantClass  protocol.ErrorClass
		wantLookup bool
	}{
		{name: "unknown families take resolver order", host: "dual.example.org", wantAddr: "2606:2800:220::1", wantLookup: true},
		{name: "node without v6 picks v4", v4: true, host: "dual.example.org", wantAddr: "93.184.216.34", wantLookup: true},
		{name: "node without v4 picks v6", v6: true, host: "dual.example.org", wantAddr: "2606:2800:220::1", wantLookup: true},
		{name: "pinned v4", v4: true, v6: true, host: "dual.example.org", ipVersion: 4, wantAddr: "93.184.216.34", wantLookup: true},
		{name: "pinned v6", v4: true, v6: true, host: "dual.example.org", ipVersion: 6, wantAddr: "2606:2800:220::1", wantLookup: true},
		{name: "pinned v6 on a v4-only node", v4: true, host: "dual.example.org", ipVersion: 6, wantClass: protocol.ErrLocalNetwork},
		{name: "pinned v4 on a v6-only node", v6: true, host: "dual.example.org", ipVersion: 4, wantClass: protocol.ErrLocalNetwork},
		{name: "v6-only name on a v4-only node", v4: true, host: "v6.example.org", wantClass: protocol.ErrNoAddress},
		{name: "pinned family without record", v4: true, v6: true, host: "v4.example.org", ipVersion: 6, wantClass: protocol.ErrNoAddress},
		{name: "nxdomain", host: "missing.example.org", wantClass: protocol.ErrDNSNXDomain},
		{name: "private answer", host: "priv.example.org", wantClass: protocol.ErrBlockedByPolicy},
		{name: "blocked literal", host: "127.0.0.1", wantClass: protocol.ErrBlockedByPolicy},
		{name: "blocked name", host: "localhost", wantClass: protocol.ErrBlockedByPolicy},
		{name: "literal", host: "93.184.216.34", wantAddr: "93.184.216.34"},
		{name: "literal v6 in brackets", host: "[2606:2800:220::1]", wantAddr: "2606:2800:220::1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testEnv(netguard.Options{Lookup: lookup})
			env.HasIPv4, env.HasIPv6 = tc.v4, tc.v6
			res, failed := ResolveTarget(context.Background(), env, protocol.Target{Host: tc.host, IPVersion: tc.ipVersion})
			if tc.wantClass != protocol.ErrNone {
				if failed == nil || failed.ErrorClass != tc.wantClass || failed.Success {
					t.Fatalf("got %+v, %+v, want class %q", res, failed, tc.wantClass)
				}
				return
			}
			if failed != nil {
				t.Fatalf("unexpected failure: %+v", failed)
			}
			if res.Addr.String() != tc.wantAddr {
				t.Errorf("addr = %s, want %s", res.Addr, tc.wantAddr)
			}
			wantVer := 4
			if res.Addr.Is6() {
				wantVer = 6
			}
			if res.IPVersion != wantVer || res.Network("tcp") != fmt.Sprintf("tcp%d", wantVer) {
				t.Errorf("ip version = %d, network = %s", res.IPVersion, res.Network("tcp"))
			}
			if !tc.wantLookup && res.DNSMs != 0 {
				t.Errorf("DNSMs = %v for a literal", res.DNSMs)
			}
		})
	}
}

func TestFailAndDetail(t *testing.T) {
	long := strings.Repeat("x", 500)
	r := Fail(protocol.ErrTimeout, long)
	if r.Success || r.ErrorClass != protocol.ErrTimeout || len(r.ErrorDetail) != 200 {
		t.Errorf("Fail: %+v", r)
	}
	if got := ErrorDetail(errors.New("line one\nline two\ttab\x00nul")); strings.ContainsAny(got, "\n\t\x00") {
		t.Errorf("ErrorDetail kept control characters: %q", got)
	}
	if got := ErrorDetail(errors.New(long)); len(got) != 200 {
		t.Errorf("ErrorDetail length = %d", len(got))
	}
	if ErrorDetail(nil) != "" {
		t.Error("ErrorDetail(nil) not empty")
	}
	if Ms(1500*time.Microsecond) != 1.5 || Ms(1234567*time.Nanosecond) != 1.235 {
		t.Errorf("Ms rounding: %v %v", Ms(1500*time.Microsecond), Ms(1234567*time.Nanosecond))
	}
}

func TestCountingConn(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := NewCountingConn(a)
	go func() {
		buf := make([]byte, 5)
		_, _ = io.ReadFull(b, buf)
		_, _ = b.Write([]byte("abc"))
	}()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	if c.Sent() != 5 || c.Received() != 3 {
		t.Errorf("sent=%d received=%d", c.Sent(), c.Received())
	}
}

type fakeModule struct{ t protocol.MeasurementType }

func (f fakeModule) Type() protocol.MeasurementType                   { return f.t }
func (fakeModule) Validate(protocol.Target, json.RawMessage) error    { return nil }
func (fakeModule) Cost(protocol.Target, json.RawMessage) Cost         { return Cost{} }
func (fakeModule) Available(context.Context, *Env) (bool, string)     { return true, "" }
func (fakeModule) Run(context.Context, *Env, Request) protocol.Result { return protocol.Result{} }

func TestRegistry(t *testing.T) {
	a, b := protocol.MeasurementType("zz_test_a"), protocol.MeasurementType("zz_test_b")
	// The registry is global: without this, a second run (-count) panics on
	// the first Register.
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		delete(registry, a)
		delete(registry, b)
	})
	Register(fakeModule{b})
	Register(fakeModule{a})
	if m, ok := Lookup(a); !ok || m.Type() != a {
		t.Fatal("Lookup did not find a registered module")
	}
	if _, ok := Lookup("zz_missing"); ok {
		t.Fatal("Lookup found a module that was never registered")
	}
	var order []protocol.MeasurementType
	for _, m := range All() {
		if strings.HasPrefix(string(m.Type()), "zz_test_") {
			order = append(order, m.Type())
		}
	}
	if len(order) != 2 || order[0] != a || order[1] != b {
		t.Errorf("All() order = %v, want sorted by type", order)
	}
	defer func() {
		if recover() == nil {
			t.Error("registering a type twice did not panic")
		}
	}()
	Register(fakeModule{a})
}
