package modutil

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tjorvenhu/netpulse/agent/internal/measure"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

func loopbackGuard() *netguard.Guard {
	return netguard.New(netguard.Options{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, AllowLoopback: true, TestAnchorAnyPort: true})
}

func udpListener(t *testing.T) (*net.UDPConn, netip.AddrPort) {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, c.LocalAddr().(*net.UDPAddr).AddrPort()
}

func TestDecodeParams(t *testing.T) {
	type params struct {
		A int    `json:"a"`
		B string `json:"b,omitempty"`
	}
	cases := []struct {
		raw     string
		wantErr bool
		want    params
	}{
		{``, false, params{}},
		{`  `, false, params{}},
		{`null`, false, params{}},
		{`{}`, false, params{}},
		{`{"a":3,"b":"x"}`, false, params{3, "x"}},
		{`{"a":3,"c":1}`, true, params{}},
		{`{"a":"3"}`, true, params{}},
		{`{"a":3} {"a":4}`, true, params{}},
		{`[1]`, true, params{}},
		{`{"a":3`, true, params{}},
	}
	for _, tc := range cases {
		var p params
		err := DecodeParams([]byte(tc.raw), &p)
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err %v, wantErr %v", tc.raw, err, tc.wantErr)
		}
		if err == nil && p != tc.want {
			t.Errorf("%q: %+v, want %+v", tc.raw, p, tc.want)
		}
	}
}

func TestCheckHostSyntax(t *testing.T) {
	valid := []string{"example.org", "example.org.", "a-b.example.org", "_dns.resolver.arpa", "xn--bcher-kva.example", "192.0.2.1", "2001:db8::1", "localhost"}
	for _, h := range valid {
		if err := CheckHostSyntax(h); err != nil {
			t.Errorf("%q rejected: %v", h, err)
		}
	}
	invalid := []string{"", ".", "a..b", "-a.example", "a-.example", "exa mple.org", "example.org/path", "example.org:53", "bücher.example",
		"fe80::1%eth0", strings.Repeat("a", 64) + ".example", strings.Repeat("abcdefgh.", 32) + "org", "http://example.org", "[2001:db8::1]"}
	for _, h := range invalid {
		if err := CheckHostSyntax(h); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestDetail(t *testing.T) {
	cases := map[string]string{
		"plain":                    "plain",
		"two\nlines\r\n and\ttabs": "two lines and tabs",
		"  leading and trailing  ": "leading and trailing",
		"nul\x00byte\x1b[31m":      "nul byte [31m",
		"bad\xff\xfeutf8":          "bad utf8",
	}
	for in, want := range cases {
		if got := Detail(in); got != want {
			t.Errorf("Detail(%q) = %q, want %q", in, got, want)
		}
	}
	long := Detail(strings.Repeat("ä", 300))
	if len(long) > MaxDetail || !utf8.ValidString(long) || len(long) < MaxDetail-1 {
		t.Errorf("long detail: %d bytes, valid UTF-8 %v", len(long), utf8.ValidString(long))
	}
	if ErrDetail(nil) != "" {
		t.Error("ErrDetail(nil) is not empty")
	}
}

func TestMs(t *testing.T) {
	if got := Ms(1500 * time.Microsecond); got != 1.5 {
		t.Errorf("Ms = %v", got)
	}
	if got := Ms(1234567 * time.Nanosecond); got != 1.235 {
		t.Errorf("Ms = %v, want 1.235", got)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want protocol.ErrorClass
	}{
		{"nil", nil, protocol.ErrNone},
		{"blocked", fmt.Errorf("dial: %w", &netguard.BlockedError{Addr: "10.0.0.1", Reason: netguard.ReasonPrivate}), protocol.ErrBlockedByPolicy},
		{"no address", fmt.Errorf("resolve: %w", netguard.ErrNoAddress), protocol.ErrNoAddress},
		{"deadline", fmt.Errorf("read: %w", context.DeadlineExceeded), protocol.ErrTimeout},
		{"net timeout", &net.OpError{Op: "read", Err: timeoutErr{}}, protocol.ErrTimeout},
		{"eof", io.EOF, protocol.ErrConnReset},
		{"unexpected eof", fmt.Errorf("x: %w", io.ErrUnexpectedEOF), protocol.ErrConnReset},
		{"nxdomain", &net.DNSError{Err: "no such host", IsNotFound: true}, protocol.ErrDNSNXDomain},
		{"dns timeout", &net.DNSError{Err: "timeout", IsTimeout: true}, protocol.ErrDNSTimeout},
		{"dns other", &net.DNSError{Err: "server misbehaving"}, protocol.ErrDNSOther},
		{"expired", fmt.Errorf("tls: %w", x509.CertificateInvalidError{Reason: x509.Expired}), protocol.ErrTLSCertExpired},
		{"not authorized", x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign}, protocol.ErrTLSCertInvalid},
		{"hostname", x509.HostnameError{Certificate: &x509.Certificate{}, Host: "a"}, protocol.ErrTLSHostname},
		{"unknown authority", x509.UnknownAuthorityError{}, protocol.ErrTLSCertInvalid},
		{"something else", errors.New("something else"), protocol.ErrInternal},
	}
	for _, tc := range cases {
		if got := Classify(tc.err, protocol.ErrInternal); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestClassifySocketErrors(t *testing.T) {
	g := loopbackGuard()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ap := ln.Addr().(*net.TCPAddr).AddrPort()
	ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = DialTCP(ctx, g, ap)
	if got := Classify(err, protocol.ErrInternal); got != protocol.ErrConnRefused {
		t.Errorf("connect to a closed port: %v classified as %q", err, got)
	}
}

func TestPickAddr(t *testing.T) {
	ctx := context.Background()
	guard := loopbackGuard()
	cases := []struct {
		name      string
		env       *measure.Env
		target    protocol.Target
		want      string
		wantClass protocol.ErrorClass
	}{
		{"v4 literal", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "127.0.0.1"}, "127.0.0.1", protocol.ErrNone},
		{"mapped literal is unmapped", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "::ffff:127.0.0.1"}, "127.0.0.1", protocol.ErrNone},
		{"connectivity unknown", &measure.Env{Guard: guard}, protocol.Target{Host: "127.0.0.1"}, "127.0.0.1", protocol.ErrNone},
		{"public v6 literal", &measure.Env{Guard: guard, HasIPv6: true}, protocol.Target{Host: "2606:4700:4700::1111", IPVersion: 6}, "2606:4700:4700::1111", protocol.ErrNone},
		{"blocked literal", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "10.0.0.1"}, "", protocol.ErrBlockedByPolicy},
		{"blocked name", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "db.internal"}, "", protocol.ErrBlockedByPolicy},
		{"family mismatch", &measure.Env{Guard: guard, HasIPv4: true, HasIPv6: true}, protocol.Target{Host: "127.0.0.1", IPVersion: 6}, "", protocol.ErrNoAddress},
		{"node without v6, pinned", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "2606:4700:4700::1111", IPVersion: 6}, "", protocol.ErrLocalNetwork},
		{"node without v6, unpinned", &measure.Env{Guard: guard, HasIPv4: true}, protocol.Target{Host: "2606:4700:4700::1111"}, "", protocol.ErrNoAddress},
		{"node without v4, pinned", &measure.Env{Guard: guard, HasIPv6: true}, protocol.Target{Host: "127.0.0.1", IPVersion: 4}, "", protocol.ErrLocalNetwork},
		{"no guard", &measure.Env{}, protocol.Target{Host: "127.0.0.1"}, "", protocol.ErrInternal},
	}
	for _, tc := range cases {
		addr, class, err := PickAddr(ctx, tc.env, tc.target)
		if class != tc.wantClass || (err == nil) != (tc.wantClass == protocol.ErrNone) {
			t.Errorf("%s: class %q err %v, want %q", tc.name, class, err, tc.wantClass)
			continue
		}
		if err == nil && addr.String() != tc.want {
			t.Errorf("%s: addr %s, want %s", tc.name, addr, tc.want)
		}
	}
	if _, class, _ := PickAddr(ctx, nil, protocol.Target{Host: "127.0.0.1"}); class != protocol.ErrInternal {
		t.Errorf("nil env: class %q", class)
	}
}

// TestUDPConnIsPinned is the property the QUIC and DoQ code relies on: the
// socket reaches the approved address and no other.
func TestUDPConnIsPinned(t *testing.T) {
	g := loopbackGuard()
	approved, approvedAddr := udpListener(t)
	other, otherAddr := udpListener(t)
	ctx := context.Background()

	u, err := DialUDP(ctx, g, approvedAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	pc := u.PacketConn()

	if _, err := pc.WriteTo([]byte("hello"), net.UDPAddrFromAddrPort(approvedAddr)); err != nil {
		t.Fatalf("write to the approved address: %v", err)
	}
	buf := make([]byte, 64)
	_ = approved.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, from, err := approved.ReadFromUDPAddrPort(buf)
	if err != nil || string(buf[:n]) != "hello" {
		t.Fatalf("approved socket: %q %v", buf[:n], err)
	}

	for _, dst := range []net.Addr{
		net.UDPAddrFromAddrPort(otherAddr),
		&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(approvedAddr.Port()) + 1},
		&net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: int(approvedAddr.Port())},
		&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(approvedAddr.Port())},
	} {
		if _, err := pc.WriteTo([]byte("leak"), dst); !netguard.IsBlocked(err) {
			t.Errorf("write to %v: err %v, want a policy refusal", dst, err)
		}
	}
	_ = other.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if n, _, err := other.ReadFromUDPAddrPort(buf); err == nil {
		t.Errorf("the other socket received %q", buf[:n])
	}

	// Replies come back through ReadFrom with the approved address; a
	// datagram from a third socket never shows up.
	if _, err := other.WriteToUDPAddrPort([]byte("spoof"), from); err != nil {
		t.Fatal(err)
	}
	if _, err := approved.WriteToUDPAddrPort([]byte("reply"), from); err != nil {
		t.Fatal(err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, addr, err := pc.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "reply" || addr.String() != approvedAddr.String() {
		t.Errorf("ReadFrom: %q from %v, err %v", buf[:n], addr, err)
	}

	if u.PacketsSent() != 1 || u.BytesSent() != 5+28 || u.BytesReceived() != 5+28 {
		t.Errorf("counters: %d packets, %d bytes sent, %d received", u.PacketsSent(), u.BytesSent(), u.BytesReceived())
	}
}

func TestDialRefusesBlockedAddresses(t *testing.T) {
	strict := netguard.New(netguard.Options{})
	ctx := context.Background()
	for _, s := range []string{"127.0.0.1:53", "10.0.0.1:53", "[::1]:53", "169.254.169.254:80", "[::ffff:10.0.0.1]:53", "[fd00::1]:853"} {
		ap := netip.MustParseAddrPort(s)
		if _, err := DialUDP(ctx, strict, ap); !netguard.IsBlocked(err) {
			t.Errorf("DialUDP(%s): %v, want a policy refusal", s, err)
		}
		if _, err := DialTCP(ctx, strict, ap); !netguard.IsBlocked(err) {
			t.Errorf("DialTCP(%s): %v, want a policy refusal", s, err)
		}
	}
}

func TestBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	want, _ := ctx.Deadline()
	if got := Budget(ctx, time.Second, time.Minute); !got.Equal(want) {
		t.Errorf("context deadline not used: %v", got)
	}
	if got := time.Until(Budget(context.Background(), 2*time.Second, time.Minute)); got > 2*time.Second || got < time.Second {
		t.Errorf("timeout not used: %v", got)
	}
	if got := time.Until(Budget(context.Background(), 0, time.Minute)); got > time.Minute || got < 59*time.Second {
		t.Errorf("fallback not used: %v", got)
	}
}
