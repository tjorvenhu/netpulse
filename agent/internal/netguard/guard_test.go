package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/tjorvenhu/netpulse/protocol"
)

func prefixes(t *testing.T, s ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// staticLookup returns a LookupFunc that answers from a table and records
// which names were asked.
type staticLookup struct {
	mu      sync.Mutex
	answers map[string][]string
	asked   []string
}

func (s *staticLookup) lookup(_ context.Context, network, host string) ([]netip.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, network+":"+host)
	ans, ok := s.answers[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	out := make([]netip.Addr, 0, len(ans))
	for _, a := range ans {
		out = append(out, netip.MustParseAddr(a))
	}
	return out, nil
}

// Hosts that must be refused before any resolver sees them. The lookup
// function fails the test when it is called.
func TestHostsRefusedWithoutLookup(t *testing.T) {
	g := New(Options{Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
		t.Errorf("resolver was asked for %q", host)
		return nil, errors.New("must not be called")
	}})
	long := strings.Repeat("a", 64)
	hosts := []struct {
		name, host string
	}{
		// Notations a lax IPv4 parser (inet_aton, getaddrinfo) accepts.
		{"decimal dword loopback", "2130706433"},
		{"decimal dword private", "167772161"},
		{"decimal dword metadata", "2852039166"},
		{"octal dword", "017700000001"},
		{"hex dword", "0x7f000001"},
		{"hex dword upper", "0X7F000001"},
		{"hex octets", "0x7f.0x0.0x0.0x1"},
		{"hex first octet", "0x7f.0.0.1"},
		{"octal first octet", "0177.0.0.1"},
		{"octal all octets", "0177.0000.0000.0001"},
		{"leading zeros", "127.000.000.001"},
		{"two parts", "127.1"},
		{"three parts", "127.0.1"},
		{"three parts private", "10.0.1"},
		{"two parts metadata", "169.16689662"},
		{"mixed hex and decimal", "0xa9.254.169.254"},
		{"zero", "0"},
		{"hex zero", "0x0"},
		{"bare 0x label", "example.0x"},
		{"five numeric labels", "1.2.3.4.5"},
		{"numeric tld", "example.123"},
		{"trailing dot on lax form", "127.1."},
		{"octet overflow", "256.0.0.1"},
		// Unicode look-alikes.
		{"fullwidth digits", "１２７.0.0.1"},
		{"ideographic full stop", "127。0。0。1"},
		{"circled digits", "①②⑦.0.0.1"},
		{"idn u-label", "bücher.de"},
		// Special names.
		{"localhost", "localhost"},
		{"localhost upper", "LOCALHOST"},
		{"localhost fqdn", "localhost."},
		{"localhost subdomain", "foo.localhost"},
		{"localdomain", "localhost.localdomain"},
		{"mdns", "printer.local"},
		{"gcp metadata name", "metadata.google.internal"},
		{"aws internal name", "ip-10-0-0-1.ec2.internal"},
		{"kubernetes service", "kubernetes.default.svc.cluster.local"},
		{"lan", "router.lan"},
		{"home arpa", "nas.home.arpa"},
		{"corp", "intranet.corp"},
		{"home", "nas.home"},
		{"test tld", "foo.test"},
		{"invalid tld", "foo.invalid"},
		{"example tld", "foo.example"},
		{"onion", "abcdefghijklmnop.onion"},
		{"single label", "metadata"},
		{"single label aws", "instance-data"},
		{"single label fqdn", "intranet."},
		// Syntax.
		{"empty", ""},
		{"dot", "."},
		{"two dots", ".."},
		{"empty label", "example..org"},
		{"leading dot", ".example.org"},
		{"space inside", "exa mple.org"},
		{"leading space", " example.org"},
		{"trailing space", "example.org "},
		{"tab", "example.org\t"},
		{"newline", "example.org\n"},
		{"nul byte", "exa\x00mple.org"},
		{"path", "example.org/path"},
		{"userinfo", "user@example.org"},
		{"host and port", "example.org:80"},
		{"scheme", "http://example.org"},
		{"percent", "example%2eorg.com"},
		{"backslash", "example.org\\@evil.com"},
		{"hash", "example.org#frag"},
		{"query", "example.org?x"},
		{"hyphen start", "-bad.example.org"},
		{"hyphen end", "bad-.example.org"},
		{"label too long", long + ".example.org"},
		{"name too long", strings.Repeat("a.", 127) + "com"},
		{"brackets around name", "[example.org]"},
		{"brackets around v4", "[127.0.0.1]"},
		{"unbalanced bracket", "[::1"},
		{"wildcard", "*.example.org"},
	}
	for _, tc := range hosts {
		t.Run(tc.name, func(t *testing.T) {
			if err := g.CheckHost(tc.host); ReasonOf(err) != ReasonHostname {
				t.Errorf("CheckHost(%q) = %v, want hostname_blocked", tc.host, err)
			}
			for _, v := range []int{0, 4, 6} {
				addrs, err := g.Resolve(context.Background(), tc.host, v)
				if !IsBlocked(err) || len(addrs) != 0 {
					t.Errorf("Resolve(%q, %d) = %v, %v, want a BlockedError", tc.host, v, addrs, err)
				}
			}
		})
	}
}

// IP literals in every accepted spelling are judged by the address policy.
func TestLiteralHosts(t *testing.T) {
	g := New(Options{Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
		t.Errorf("resolver was asked for literal %q", host)
		return nil, errors.New("must not be called")
	}})
	blocked := []struct {
		host string
		want Reason
	}{
		{"127.0.0.1", ReasonLoopback},
		{"127.0.0.1.", ReasonLoopback},
		{"10.0.0.1", ReasonPrivate},
		{"169.254.169.254", ReasonMetadata},
		{"0.0.0.0", ReasonUnspec},
		{"::1", ReasonLoopback},
		{"[::1]", ReasonLoopback},
		{"::", ReasonUnspec},
		{"::ffff:127.0.0.1", ReasonLoopback},
		{"[::ffff:127.0.0.1]", ReasonLoopback},
		{"::FFFF:10.0.0.1", ReasonPrivate},
		{"0:0:0:0:0:ffff:a9fe:a9fe", ReasonMetadata},
		{"0000:0000:0000:0000:0000:0000:0000:0001", ReasonLoopback},
		{"::127.0.0.1", ReasonEmbedded},
		{"64:ff9b::10.0.0.1", ReasonPrivate},
		{"2002:7f00:1::", ReasonLoopback},
		{"2001::1", ReasonEmbedded},
		{"fd00::1", ReasonULA},
		{"fe80::1", ReasonLinkLocal},
		{"fe80::1%eth0", ReasonLinkLocal},
		{"[fe80::1%eth0]", ReasonLinkLocal},
		{"2606:4700:4700::1111%lo", ReasonLinkLocal},
		{"ff02::1", ReasonMulticast},
		{"224.0.0.1", ReasonMulticast},
		{"255.255.255.255", ReasonBroadcast},
		{"192.0.2.1", ReasonDoc},
		{"2001:db8::1", ReasonDoc},
	}
	for _, tc := range blocked {
		if err := g.CheckHost(tc.host); err != nil {
			t.Errorf("CheckHost(%q) = %v: literals are judged by CheckAddr", tc.host, err)
		}
		addrs, err := g.Resolve(context.Background(), tc.host, 0)
		if ReasonOf(err) != tc.want || len(addrs) != 0 {
			t.Errorf("Resolve(%q) = %v, %v, want reason %q", tc.host, addrs, err, tc.want)
		}
	}

	allowed := []struct {
		host string
		ver  int
		want string
	}{
		{"1.1.1.1", 0, "1.1.1.1"},
		{"1.1.1.1", 4, "1.1.1.1"},
		{"1.1.1.1.", 0, "1.1.1.1"},
		{"::ffff:1.1.1.1", 4, "1.1.1.1"},
		{"2606:4700:4700::1111", 0, "2606:4700:4700::1111"},
		{"2606:4700:4700::1111", 6, "2606:4700:4700::1111"},
		{"[2606:4700:4700::1111]", 6, "2606:4700:4700::1111"},
		{"2606:4700:4700:0:0:0:0:1111", 6, "2606:4700:4700::1111"},
	}
	for _, tc := range allowed {
		addrs, err := g.Resolve(context.Background(), tc.host, tc.ver)
		if err != nil || len(addrs) != 1 || addrs[0].String() != tc.want {
			t.Errorf("Resolve(%q, %d) = %v, %v, want [%s]", tc.host, tc.ver, addrs, err, tc.want)
		}
	}

	// Family mismatch on a literal is "no address", not a policy refusal.
	for _, tc := range []struct {
		host string
		ver  int
	}{{"1.1.1.1", 6}, {"2606:4700:4700::1111", 4}, {"::ffff:1.1.1.1", 6}} {
		if _, err := g.Resolve(context.Background(), tc.host, tc.ver); !errors.Is(err, ErrNoAddress) {
			t.Errorf("Resolve(%q, %d) error = %v, want ErrNoAddress", tc.host, tc.ver, err)
		}
	}
	if _, err := g.Resolve(context.Background(), "1.1.1.1", 5); !IsBlocked(err) {
		t.Errorf("Resolve with ip version 5 = %v, want a BlockedError", err)
	}
}

func TestResolveHostname(t *testing.T) {
	many := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		many = append(many, fmt.Sprintf("93.184.216.%d", i+1))
	}
	sl := &staticLookup{answers: map[string][]string{
		"public.example.org":      {"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"},
		"private.example.org":     {"10.0.0.5"},
		"loopback.example.org":    {"127.0.0.1", "::1"},
		"metadata.example.org":    {"169.254.169.254"},
		"mapped.example.org":      {"::ffff:192.168.1.1"},
		"mappedpub.example.org":   {"::ffff:93.184.216.34"},
		"nat64.example.org":       {"64:ff9b::a00:1"},
		"mixed.example.org":       {"10.0.0.5", "93.184.216.34", "fd00::1", "2606:2800:220:1:248:1893:25c8:1946"},
		"dup.example.org":         {"93.184.216.34", "::ffff:93.184.216.34", "93.184.216.34"},
		"many.example.org":        many,
		"empty.example.org":       {},
		"zoned.example.org":       {"fe80::1%eth0"},
		"wrongfamily.example.org": {"2606:2800:220:1:248:1893:25c8:1946"},
	}}
	g := New(Options{Lookup: sl.lookup})
	ctx := context.Background()

	cases := []struct {
		host    string
		ver     int
		want    []string
		reason  Reason
		noAddr  bool
		notFind bool
	}{
		{host: "public.example.org", want: []string{"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"}},
		{host: "PUBLIC.Example.ORG.", want: []string{"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"}},
		{host: "private.example.org", reason: ReasonPrivate},
		{host: "loopback.example.org", reason: ReasonLoopback},
		{host: "metadata.example.org", reason: ReasonMetadata},
		{host: "mapped.example.org", reason: ReasonPrivate},
		{host: "mappedpub.example.org", want: []string{"93.184.216.34"}},
		{host: "nat64.example.org", reason: ReasonPrivate},
		{host: "zoned.example.org", reason: ReasonLinkLocal},
		{host: "mixed.example.org", want: []string{"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"}},
		{host: "dup.example.org", want: []string{"93.184.216.34"}},
		{host: "empty.example.org", noAddr: true},
		{host: "wrongfamily.example.org", ver: 4, noAddr: true},
		{host: "missing.example.org", notFind: true},
	}
	for _, tc := range cases {
		addrs, err := g.Resolve(ctx, tc.host, tc.ver)
		switch {
		case tc.reason != Allowed:
			if ReasonOf(err) != tc.reason || len(addrs) != 0 {
				t.Errorf("Resolve(%q) = %v, %v, want reason %q", tc.host, addrs, err, tc.reason)
			}
		case tc.noAddr:
			if !errors.Is(err, ErrNoAddress) {
				t.Errorf("Resolve(%q) error = %v, want ErrNoAddress", tc.host, err)
			}
		case tc.notFind:
			var de *net.DNSError
			if !errors.As(err, &de) || !de.IsNotFound {
				t.Errorf("Resolve(%q) error = %v, want the resolver's not-found error", tc.host, err)
			}
		default:
			got := make([]string, len(addrs))
			for i, a := range addrs {
				got[i] = a.String()
			}
			if err != nil || strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("Resolve(%q) = %v, %v, want %v", tc.host, got, err, tc.want)
			}
		}
	}

	addrs, err := g.Resolve(ctx, "many.example.org", 0)
	if err != nil || len(addrs) != MaxResolvedAddrs {
		t.Errorf("Resolve(many) returned %d addresses (%v), want %d", len(addrs), err, MaxResolvedAddrs)
	}

	// The requested family is passed to the resolver.
	sl.mu.Lock()
	sl.asked = nil
	sl.mu.Unlock()
	_, _ = g.Resolve(ctx, "public.example.org", 4)
	_, _ = g.Resolve(ctx, "public.example.org", 6)
	_, _ = g.Resolve(ctx, "public.example.org", 0)
	want := "ip4:public.example.org,ip6:public.example.org,ip:public.example.org"
	if got := strings.Join(sl.asked, ","); got != want {
		t.Errorf("lookups = %s, want %s", got, want)
	}
}

// A rebinding resolver answers with a public address first and a private one
// afterwards. Every resolution is judged on its own, so the second answer is
// refused even though the name was accepted a moment ago.
func TestResolveRebindingSequence(t *testing.T) {
	var calls atomic.Int32
	g := New(Options{Lookup: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		switch calls.Add(1) {
		case 1:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case 2:
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case 3:
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("::ffff:10.0.0.1")}, nil
		}
	}})
	ctx := context.Background()
	addrs, err := g.Resolve(ctx, "rebind.example.org", 0)
	if err != nil || len(addrs) != 1 || addrs[0].String() != "93.184.216.34" {
		t.Fatalf("first lookup = %v, %v, want the public address", addrs, err)
	}
	for i, want := range []Reason{ReasonLoopback, ReasonMetadata, ReasonPrivate} {
		addrs, err := g.Resolve(ctx, "rebind.example.org", 0)
		if ReasonOf(err) != want || len(addrs) != 0 {
			t.Errorf("lookup %d = %v, %v, want reason %q", i+2, addrs, err, want)
		}
	}
}

// fakeDNS is a local DNS server whose answers for a name follow a script, one
// entry per query round. It lets the tests drive a real net.Resolver.
type fakeDNS struct {
	addr string
	mu   sync.Mutex
	// script maps a lower-case FQDN to successive A answers. The last entry
	// repeats.
	script  map[string][]string
	queries map[string]int
}

func startFakeDNS(t *testing.T, script map[string][]string) *fakeDNS {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeDNS{addr: pc.LocalAddr().String(), script: script, queries: map[string]int{}}
	started := make(chan struct{})
	srv := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(f.handle), NotifyStartedFunc: func() { close(started) }}
	go func() { _ = srv.ActivateAndServe() }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("fake DNS server did not start")
	}
	t.Cleanup(func() { _ = srv.Shutdown() })
	return f
}

func (f *fakeDNS) handle(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.Authoritative = true
	if len(req.Question) == 1 {
		q := req.Question[0]
		name := strings.ToLower(q.Name)
		f.mu.Lock()
		answers, ok := f.script[name]
		var ip string
		if ok && q.Qtype == dns.TypeA {
			i := f.queries[name]
			f.queries[name] = i + 1
			if i >= len(answers) {
				i = len(answers) - 1
			}
			ip = answers[i]
		}
		f.mu.Unlock()
		switch {
		case !ok:
			m.Rcode = dns.RcodeNameError
		case ip != "":
			m.Answer = append(m.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 0},
				A:   net.ParseIP(ip).To4(),
			})
		}
	}
	_ = w.WriteMsg(m)
}

func (f *fakeDNS) resolver() *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "udp", f.addr)
		},
	}
}

func (f *fakeDNS) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries[name]
}

// acceptCounter is a TCP listener that counts accepted connections.
func acceptCounter(t *testing.T) (addr netip.AddrPort, accepted *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	accepted = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	return netip.MustParseAddrPort(ln.Addr().String()), accepted
}

// The full rebinding attack against a caller that validates the name and
// then dials by name: the first lookup (validation) is public, the second
// lookup (inside the dialer) is private. The Control hook judges the address
// the socket is about to connect to and refuses it, and nothing reaches the
// local service.
func TestDialerBlocksRebindingAtConnectTime(t *testing.T) {
	target, accepted := acceptCounter(t)
	const name = "rebind.example.org."
	fd := startFakeDNS(t, map[string][]string{name: {"93.184.216.34", "127.0.0.1"}})
	g := New(Options{Resolver: fd.resolver()})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	addrs, err := g.Resolve(ctx, name, 4)
	if err != nil || len(addrs) != 1 || addrs[0].String() != "93.184.216.34" {
		t.Fatalf("validation lookup = %v, %v, want the public address", addrs, err)
	}

	conn, err := g.Dialer(2*time.Second).DialContext(ctx, "tcp4", net.JoinHostPort(name, fmt.Sprint(target.Port())))
	if conn != nil {
		conn.Close()
	}
	if ReasonOf(err) != ReasonLoopback {
		t.Fatalf("dial by name after rebinding = %v, want a loopback refusal", err)
	}
	if fd.count(name) < 2 {
		t.Fatalf("the dialer did not resolve through the guard's resolver (queries: %d)", fd.count(name))
	}
	time.Sleep(50 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached the local service", n)
	}

	// The same sequence through Resolve alone is refused as well.
	if _, err := g.Resolve(ctx, name, 4); ReasonOf(err) != ReasonLoopback {
		t.Fatalf("second Resolve = %v, want a loopback refusal", err)
	}
}

// A hostname that resolves to a private address through a real resolver.
func TestResolveHostnameToPrivateViaResolver(t *testing.T) {
	fd := startFakeDNS(t, map[string][]string{
		"intranet.example.org.": {"192.168.10.20"},
		"meta.example.org.":     {"169.254.169.254"},
		"cgnat.example.org.":    {"100.64.1.1"},
		"ok.example.org.":       {"93.184.216.34"},
	})
	g := New(Options{Resolver: fd.resolver()})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for host, want := range map[string]Reason{
		"intranet.example.org.": ReasonPrivate,
		"meta.example.org.":     ReasonMetadata,
		"cgnat.example.org.":    ReasonCGNAT,
	} {
		if addrs, err := g.Resolve(ctx, host, 4); ReasonOf(err) != want || len(addrs) != 0 {
			t.Errorf("Resolve(%q) = %v, %v, want reason %q", host, addrs, err, want)
		}
	}
	if addrs, err := g.Resolve(ctx, "ok.example.org.", 4); err != nil || len(addrs) != 1 {
		t.Errorf("Resolve(ok) = %v, %v", addrs, err)
	}
	var de *net.DNSError
	if _, err := g.Resolve(ctx, "nxdomain.example.org.", 4); !errors.As(err, &de) || !de.IsNotFound {
		t.Errorf("Resolve(nxdomain) = %v, want a not-found DNS error", err)
	}
}

// An HTTP client that follows redirects through the guard's dialer cannot be
// redirected to an address the policy refuses, whatever the redirect says.
func TestRedirectToPrivateAddressBlockedAtConnect(t *testing.T) {
	internal, accepted := acceptCounter(t)
	var redirectTo atomic.Value
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			return
		}
		http.Redirect(w, r, redirectTo.Load().(string), http.StatusFound)
	}))
	defer public.Close()
	publicAP := netip.MustParseAddrPort(public.Listener.Addr().String())

	// Only the exact address and port of the "public" test server are
	// exempt. Everything else on the host stays private.
	g := New(Options{AllowPrivate: []netip.Prefix{netip.PrefixFrom(publicAP.Addr(), 32)}, AllowLoopback: true})
	g.SetBlocklist([]string{"127.0.0.2"})
	client := &http.Client{
		Transport: &http.Transport{DialContext: g.DialContext, DisableKeepAlives: true, Proxy: nil},
		Timeout:   5 * time.Second,
	}
	defer client.CloseIdleConnections()

	targets := map[string]Reason{
		fmt.Sprintf("http://127.0.0.2:%d/", internal.Port()): ReasonBlocklist,
		fmt.Sprintf("http://127.0.0.3:%d/", internal.Port()): ReasonLoopback,
		"http://10.0.0.1/":                                            ReasonPrivate,
		"http://192.168.1.1:8080/admin":                               ReasonPrivate,
		"http://169.254.169.254/latest/meta-data/":                    ReasonMetadata,
		"http://[::1]:80/":                                            ReasonLoopback,
		"http://[::ffff:10.0.0.1]/":                                   ReasonPrivate,
		"http://[fd00:ec2::254]/latest/meta-data/":                    ReasonMetadata,
		"http://[64:ff9b::a9fe:a9fe]/":                                ReasonMetadata,
		"http://100.100.100.200/latest/meta-data/":                    ReasonMetadata,
		fmt.Sprintf("http://[::ffff:127.0.0.3]:%d/", internal.Port()): ReasonLoopback,
	}
	for target, want := range targets {
		redirectTo.Store(target)
		resp, err := client.Get(public.URL)
		if resp != nil {
			resp.Body.Close()
		}
		if ReasonOf(err) != want {
			t.Errorf("redirect to %s: error = %v, want reason %q", target, err, want)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections reached the internal service", n)
	}

	// Sanity check: without a redirect the exempt server is reachable, so the
	// refusals above are the policy and not a broken client.
	resp, err := client.Get(public.URL + "/ok")
	if err != nil {
		t.Fatalf("direct request to the exempt server failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("direct request status = %d", resp.StatusCode)
	}
}

func TestBlocklist(t *testing.T) {
	sl := &staticLookup{answers: map[string][]string{
		"blocked-by-ip.example.org": {"93.184.216.34"},
		"fine.example.org":          {"93.184.216.35"},
		"sub.blocked.example.net":   {"93.184.216.36"},
		"notblocked.example.net":    {"93.184.216.37"},
		"exact.example.com":         {"93.184.216.38"},
		"v6.example.org":            {"2606:2800:220::1"},
	}}
	g := New(Options{Lookup: sl.lookup, AllowPrivate: prefixes(t, "127.0.0.0/8", "10.0.0.0/8", "fd00::/8"), AllowLoopback: true})
	ctx := context.Background()

	// Operator exemptions work before the blocklist arrives.
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "fd00::1", "::ffff:127.0.0.1"} {
		if err := g.CheckAddr(netip.MustParseAddr(a)); err != nil {
			t.Fatalf("exempt address %s refused: %v", a, err)
		}
	}

	invalid := g.ReplaceBlocklist([]string{
		"127.0.0.1",            // exact address inside an exemption
		"10.1.0.0/16",          // CIDR inside an exemption
		"fd00:1::/32",          // IPv6 CIDR inside an exemption
		"93.184.216.34",        // public address
		"::ffff:93.184.216.40", // mapped literal means the IPv4 address
		"::ffff:93.184.217.0/120",
		"2606:2800:220::/48",
		".blocked.example.net",
		"*.wild.example.net",
		"Exact.Example.COM.",
		"  spaced.example.org  ",
		"",
		"not a host",
		"10.0.0.0/33",
		"http://example.org/",
	})
	if got := strings.Join(invalid, "|"); got != "not a host|10.0.0.0/33|http://example.org/" {
		t.Errorf("invalid entries = %q", got)
	}

	blockedAddrs := []string{
		"127.0.0.1", "::ffff:127.0.0.1", "10.1.2.3", "10.1.255.255", "fd00:1::5",
		"93.184.216.34", "93.184.216.40", "::ffff:93.184.216.40", "93.184.217.77", "2606:2800:220::1",
	}
	for _, a := range blockedAddrs {
		if err := g.CheckAddr(netip.MustParseAddr(a)); ReasonOf(err) != ReasonBlocklist {
			t.Errorf("CheckAddr(%s) = %v, want blocklist (it must win over exemptions)", a, err)
		}
	}
	stillAllowed := []string{"127.0.0.2", "10.2.0.1", "fd00:2::1", "93.184.216.35", "93.184.218.1", "2606:2800:221::1"}
	for _, a := range stillAllowed {
		if err := g.CheckAddr(netip.MustParseAddr(a)); err != nil {
			t.Errorf("CheckAddr(%s) = %v, want allowed", a, err)
		}
	}

	blockedHosts := []string{
		"exact.example.com", "EXACT.example.com.", "blocked.example.net", "sub.blocked.example.net",
		"a.b.blocked.example.net", "wild.example.net", "x.wild.example.net", "spaced.example.org",
	}
	for _, h := range blockedHosts {
		if err := g.CheckHost(h); ReasonOf(err) != ReasonBlocklist {
			t.Errorf("CheckHost(%q) = %v, want blocklist", h, err)
		}
		if _, err := g.Resolve(ctx, h, 0); ReasonOf(err) != ReasonBlocklist {
			t.Errorf("Resolve(%q) = %v, want blocklist", h, err)
		}
	}
	for _, h := range []string{"notblocked.example.net", "fine.example.org", "xblocked.example.net", "example.com"} {
		if err := g.CheckHost(h); err != nil {
			t.Errorf("CheckHost(%q) = %v, want allowed", h, err)
		}
	}
	// Query names of DNS measurements: the same entries, without the rules
	// for destinations (a single label or a special-use name is no
	// destination here, the resolver is).
	for _, n := range []string{"exact.example.com.", " Sub.Blocked.Example.NET ", "blocked.example.net."} {
		if err := g.CheckName(n); ReasonOf(err) != ReasonBlocklist {
			t.Errorf("CheckName(%q) = %v, want blocklist", n, err)
		}
	}
	for _, n := range []string{".", "", "com", "xblocked.example.net", "localhost", "fine.example.org"} {
		if err := g.CheckName(n); err != nil {
			t.Errorf("CheckName(%q) = %v, want allowed", n, err)
		}
	}
	// A name that is not listed but resolves into a listed address.
	if _, err := g.Resolve(ctx, "blocked-by-ip.example.org", 0); ReasonOf(err) != ReasonBlocklist {
		t.Errorf("Resolve(name with blocklisted address) = %v, want blocklist", err)
	}
	if _, err := g.Resolve(ctx, "v6.example.org", 0); ReasonOf(err) != ReasonBlocklist {
		t.Errorf("Resolve(name with blocklisted IPv6 address) = %v, want blocklist", err)
	}
	if _, err := g.Resolve(ctx, "127.0.0.1", 0); ReasonOf(err) != ReasonBlocklist {
		t.Errorf("Resolve(blocklisted exempt literal) = %v, want blocklist", err)
	}

	// The dialer refuses a blocklisted address although it is exempt.
	target, accepted := acceptCounter(t)
	conn, err := g.Dialer(time.Second).DialContext(ctx, "tcp", target.String())
	if conn != nil {
		conn.Close()
	}
	if ReasonOf(err) != ReasonBlocklist {
		t.Errorf("dial to a blocklisted exempt address = %v, want blocklist", err)
	}
	if accepted.Load() != 0 {
		t.Error("a connection reached the blocklisted address")
	}

	// Replacing the list removes old entries.
	g.SetBlocklist(nil)
	if err := g.CheckAddr(netip.MustParseAddr("127.0.0.1")); err != nil {
		t.Errorf("after clearing the blocklist: %v", err)
	}
	if err := g.CheckHost("exact.example.com"); err != nil {
		t.Errorf("after clearing the blocklist: %v", err)
	}
}

func TestExemptions(t *testing.T) {
	g := New(Options{AllowPrivate: prefixes(t,
		"10.20.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "192.0.0.0/24", "fd00::/8",
		"224.0.0.0/4", "255.255.255.255/32", "127.0.0.1/32", "::ffff:192.168.7.0/120",
	), AllowLoopback: true})
	if got := strings.Join(g.PolicyOverrides(), ","); !strings.Contains(got, "192.168.7.0/24") {
		t.Errorf("PolicyOverrides = %s, want the mapped prefix normalized to 192.168.7.0/24", got)
	}
	allowed := []string{
		"10.20.1.1", "::ffff:10.20.1.1", "169.254.1.1", "100.64.0.1", "fd12::1", "127.0.0.1",
		"192.168.7.9", "1.1.1.1",
	}
	for _, a := range allowed {
		if err := g.CheckAddr(netip.MustParseAddr(a)); err != nil {
			t.Errorf("CheckAddr(%s) = %v, want allowed by exemption", a, err)
		}
	}
	blocked := map[string]Reason{
		"10.21.0.1":              ReasonPrivate,   // outside the exemption
		"127.0.0.2":              ReasonLoopback,  // exemption is a /32
		"192.168.8.1":            ReasonPrivate,   //
		"169.254.169.254":        ReasonMetadata,  // never exemptible
		"::ffff:169.254.169.254": ReasonMetadata,  //
		"169.254.170.2":          ReasonMetadata,  //
		"169.254.170.23":         ReasonMetadata,  //
		"169.254.169.123":        ReasonMetadata,  //
		"169.254.169.253":        ReasonMetadata,  //
		"169.254.0.23":           ReasonMetadata,  //
		"fd00:ec2::253":          ReasonMetadata,  //
		"fd00:ec2::123":          ReasonMetadata,  //
		"64:ff9b::a9fe:a9fe":     ReasonMetadata,  // NAT64 form
		"2002:a9fe:a9fe::1":      ReasonMetadata,  // 6to4 form
		"100.100.100.200":        ReasonMetadata,  //
		"192.0.0.192":            ReasonMetadata,  //
		"fd00:ec2::254":          ReasonMetadata,  //
		"fd20:ce::254":           ReasonMetadata,  //
		"168.63.129.16":          ReasonMetadata,  //
		"224.0.0.251":            ReasonMulticast, // never exemptible
		"255.255.255.255":        ReasonBroadcast, // never exemptible
		"64:ff9b::a14:101":       ReasonPrivate,   // NAT64 form of an exempt address stays blocked
		"2002:a14:101::1":        ReasonPrivate,   // 6to4 form of an exempt address stays blocked
		"::10.20.1.1":            ReasonEmbedded,  // IPv4-compatible form stays blocked
		"fd12::1%eth0":           ReasonLinkLocal, // a zone is never exempt
		"fe80::1":                ReasonLinkLocal, //
	}
	for a, want := range blocked {
		if err := g.CheckAddr(netip.MustParseAddr(a)); ReasonOf(err) != want {
			t.Errorf("CheckAddr(%s) = %v, want reason %q", a, err, want)
		}
	}
	// The exemption applies to addresses, never to special hostnames.
	if err := g.CheckHost("localhost"); ReasonOf(err) != ReasonHostname {
		t.Errorf("CheckHost(localhost) with a loopback exemption = %v, want hostname_blocked", err)
	}
}

func TestParseAllowPrivate(t *testing.T) {
	good := map[string]string{
		"":                                  "",
		"127.0.0.0/8":                       "127.0.0.0/8",
		"10.0.0.0/8, 192.168.0.0/16":        "10.0.0.0/8,192.168.0.0/16",
		"10.1.2.3/8":                        "10.0.0.0/8",
		"127.0.0.1":                         "127.0.0.1/32",
		"fd00::/8 ::1":                      "fd00::/8,::1/128",
		"fc00::/7":                          "fc00::/7",
		"::ffff:10.0.0.0/104;172.16.0.0/12": "10.0.0.0/8,172.16.0.0/12",
	}
	for in, want := range good {
		got, err := ParseAllowPrivate(in)
		if err != nil {
			t.Errorf("ParseAllowPrivate(%q): %v", in, err)
			continue
		}
		parts := make([]string, len(got))
		for i, p := range got {
			parts[i] = p.String()
		}
		if strings.Join(parts, ",") != want {
			t.Errorf("ParseAllowPrivate(%q) = %v, want %s", in, parts, want)
		}
	}
	for _, in := range []string{
		"0.0.0.0/0", "::/0", "0.0.0.0/1", "10.0.0.0/7", "::/6", "fc00::/6", "::ffff:0.0.0.0/96",
		"::ffff:0.0.0.0/64", "nonsense", "10.0.0.0/33", "fe80::1%eth0", "10.0.0.0/8,bad",
	} {
		if got, err := ParseAllowPrivate(in); err == nil {
			t.Errorf("ParseAllowPrivate(%q) = %v, want an error", in, got)
		}
	}
	// New drops invalid prefixes instead of exempting something unintended.
	g := New(Options{AllowPrivate: []netip.Prefix{{}, netip.MustParsePrefix("::ffff:0.0.0.0/64")}})
	if len(g.PolicyOverrides()) != 0 {
		t.Errorf("invalid prefixes were kept: %v", g.PolicyOverrides())
	}
}

func TestCheckPort(t *testing.T) {
	g := New(Options{})
	cases := []struct {
		typ    protocol.MeasurementType
		port   int
		anchor bool
		ok     bool
	}{
		{protocol.TypeHTTP, 80, false, true},
		{protocol.TypeHTTP, 443, false, true},
		{protocol.TypeHTTP, 8080, false, true},
		{protocol.TypeHTTP, 8443, false, true},
		{protocol.TypeHTTP, 22, false, false},
		{protocol.TypeHTTP, 25, false, false},
		{protocol.TypeHTTP, 3306, false, false},
		{protocol.TypeHTTP, 6379, false, false},
		{protocol.TypeHTTP, 9200, false, false},
		{protocol.TypeTCP, 53, false, true},
		{protocol.TypeTCP, 853, false, true},
		{protocol.TypeTCP, 22, false, false},
		{protocol.TypeTCP, 23, false, false},
		{protocol.TypeTCP, 445, false, false},
		{protocol.TypeTCP, 3389, false, false},
		{protocol.TypeTLS, 443, false, true},
		{protocol.TypeTLS, 853, false, true},
		{protocol.TypeTLS, 8443, false, true},
		{protocol.TypeTLS, 80, false, false},
		{protocol.TypeTLS, 993, false, false},
		{protocol.TypeDNS, 53, false, true},
		{protocol.TypeDNS, 5353, false, false},
		{protocol.TypeNTP, 123, false, true},
		{protocol.TypeNTP, 124, false, false},
		{protocol.TypeQUIC, 443, false, true},
		{protocol.TypeQUIC, 80, false, false},
		{protocol.TypeTraceroute, 33434, false, true},
		{protocol.TypeTraceroute, 33435, false, false},
		{protocol.TypePing, 80, false, false}, // ping has no ports
		{protocol.TypeThroughput, 443, false, false},
		{protocol.MeasurementType("unknown"), 443, false, false},
		{protocol.TypeTCP, 0, false, false},
		{protocol.TypeTCP, -1, false, false},
		{protocol.TypeTCP, 65536, false, false},
		{protocol.TypeTCP, 0, true, false},
		{protocol.TypeTCP, 65536, true, false},
		// The anchor flag comes from the controller. It does not open
		// ports outside the lists.
		{protocol.TypeTCP, 443, true, true},
		{protocol.TypeTCP, 22, true, false},
		{protocol.TypeTCP, 65535, true, false},
		{protocol.TypeHTTP, 6379, true, false},
		{protocol.TypeDNS, 5353, true, false},
		{protocol.TypeNTP, 1234, true, false},
		{protocol.TypeThroughput, 5201, true, false},
	}
	for _, tc := range cases {
		err := g.CheckPort(tc.typ, tc.port, tc.anchor)
		if tc.ok && err != nil {
			t.Errorf("CheckPort(%s, %d, anchor=%v) = %v, want nil", tc.typ, tc.port, tc.anchor, err)
		}
		if !tc.ok && ReasonOf(err) != ReasonPort {
			t.Errorf("CheckPort(%s, %d, anchor=%v) = %v, want port_not_allowed", tc.typ, tc.port, tc.anchor, err)
		}
		if PortAllowed(tc.typ, tc.port, tc.anchor) != tc.ok {
			t.Errorf("PortAllowed(%s, %d, anchor=%v) != %v", tc.typ, tc.port, tc.anchor, tc.ok)
		}
	}
}

func TestDialer(t *testing.T) {
	target, accepted := acceptCounter(t)
	ctx := context.Background()

	// Without an exemption loopback is refused and nothing connects.
	strict := New(Options{})
	for _, addr := range []string{
		target.String(),
		fmt.Sprintf("[::ffff:127.0.0.1]:%d", target.Port()),
		fmt.Sprintf("[::1]:%d", target.Port()),
		fmt.Sprintf("0.0.0.0:%d", target.Port()),
		fmt.Sprintf("[::]:%d", target.Port()),
		fmt.Sprintf("localhost:%d", target.Port()),
	} {
		conn, err := strict.Dialer(time.Second).DialContext(ctx, "tcp", addr)
		if conn != nil {
			conn.Close()
		}
		if !IsBlocked(err) {
			t.Errorf("strict dial to %s = %v, want a BlockedError", addr, err)
		}
		conn, err = strict.DialContext(ctx, "tcp", addr)
		if conn != nil {
			conn.Close()
		}
		if !IsBlocked(err) {
			t.Errorf("strict DialContext to %s = %v, want a BlockedError", addr, err)
		}
	}
	// UDP sockets are covered by the same hook.
	if conn, err := strict.Dialer(time.Second).DialContext(ctx, "udp", "127.0.0.1:53"); !IsBlocked(err) {
		if conn != nil {
			conn.Close()
		}
		t.Errorf("strict UDP dial = %v, want a BlockedError", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections got through the strict guard", n)
	}

	lax := New(Options{AllowPrivate: prefixes(t, "127.0.0.0/8"), AllowLoopback: true})
	conn, err := lax.Dialer(2*time.Second).DialContext(ctx, "tcp", target.String())
	if err != nil {
		t.Fatalf("exempt dial failed: %v", err)
	}
	conn.Close()

	// DialerFor adds the port list of the measurement type. The listener's
	// random port is not on any list.
	conn, err = lax.DialerFor(protocol.TypeTCP, false, time.Second).DialContext(ctx, "tcp", target.String())
	if conn != nil {
		conn.Close()
	}
	if ReasonOf(err) != ReasonPort {
		t.Errorf("DialerFor on a port outside the list = %v, want port_not_allowed", err)
	}
	// The anchor flag does not open the random port either.
	conn, err = lax.DialerFor(protocol.TypeTCP, true, time.Second).DialContext(ctx, "tcp", target.String())
	if conn != nil {
		conn.Close()
	}
	if ReasonOf(err) != ReasonPort {
		t.Errorf("DialerFor(anchor) on a port outside the lists = %v, want port_not_allowed", err)
	}
	// The test seam does.
	seam := New(Options{AllowPrivate: prefixes(t, "127.0.0.0/8"), AllowLoopback: true, TestAnchorAnyPort: true})
	conn, err = seam.DialerFor(protocol.TypeTCP, true, 2*time.Second).DialContext(ctx, "tcp", target.String())
	if err != nil {
		t.Fatalf("DialerFor with an anchor target and TestAnchorAnyPort failed: %v", err)
	}
	conn.Close()
	// The address policy still applies to anchors.
	conn, err = strict.DialerFor(protocol.TypeTCP, true, time.Second).DialContext(ctx, "tcp", target.String())
	if conn != nil {
		conn.Close()
	}
	if ReasonOf(err) != ReasonLoopback {
		t.Errorf("DialerFor(anchor) to loopback without exemption = %v, want loopback", err)
	}
}

// The blocklist is replaced while other goroutines check addresses. Run with
// -race.
func TestConcurrentBlocklistUpdates(t *testing.T) {
	g := New(Options{AllowPrivate: prefixes(t, "127.0.0.0/8"), AllowLoopback: true})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := netip.MustParseAddr("127.0.0.1")
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = g.CheckAddr(a)
				_ = g.CheckHost("a.blocked.example.org")
			}
		}()
	}
	for i := 0; i < 200; i++ {
		g.SetBlocklist([]string{"127.0.0.1", ".blocked.example.org", fmt.Sprintf("10.0.%d.0/24", i%250)})
		g.SetBlocklist(nil)
	}
	close(stop)
	wg.Wait()
}

func TestBlockedErrorMessage(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &BlockedError{Addr: "10.0.0.1", Reason: ReasonPrivate})
	if !IsBlocked(err) || ReasonOf(err) != ReasonPrivate {
		t.Errorf("wrapped BlockedError not recognized: %v", err)
	}
	if IsBlocked(errors.New("other")) || ReasonOf(nil) != Allowed {
		t.Error("non-policy errors must not be reported as blocked")
	}
	if !strings.Contains(err.Error(), "10.0.0.1") || !strings.Contains(err.Error(), "private") {
		t.Errorf("unexpected message: %v", err)
	}
}

func TestAnchorPortSeamAndPlausibility(t *testing.T) {
	seam := New(Options{TestAnchorAnyPort: true})
	if err := seam.CheckPort(protocol.TypeTCP, 22, true); err != nil {
		t.Errorf("TestAnchorAnyPort: anchor on port 22 = %v, want nil", err)
	}
	if ReasonOf(seam.CheckPort(protocol.TypeTCP, 22, false)) != ReasonPort {
		t.Error("TestAnchorAnyPort opened port 22 for an ordinary target")
	}
	for _, p := range []int{0, -1, 65536} {
		if ReasonOf(seam.CheckPort(protocol.TypeTCP, p, true)) != ReasonPort {
			t.Errorf("TestAnchorAnyPort accepted port %d", p)
		}
	}
	for _, typ := range protocol.AllTypes {
		for _, p := range AnchorPorts(typ) {
			if p <= 0 || p > 65535 || !PortAllowed(typ, p, true) || PortAllowed(typ, p, false) && !slices.Contains(protocol.AllowedPorts[typ], p) {
				t.Errorf("anchor port %d of %s is inconsistent", p, typ)
			}
		}
	}
	plain := New(Options{})
	if err := plain.CheckPort(protocol.TypeThroughput, 443, true); err != nil {
		t.Errorf("throughput on an anchor, port 443 = %v, want nil", err)
	}
	for _, tc := range []struct {
		port   int
		anchor bool
	}{{443, false}, {80, true}, {8443, true}} {
		if ReasonOf(plain.CheckPort(protocol.TypeThroughput, tc.port, tc.anchor)) != ReasonPort {
			t.Errorf("throughput on port %d (anchor %v) was not refused", tc.port, tc.anchor)
		}
	}
	cases := []struct {
		port   int
		anchor bool
		ok     bool
	}{
		{443, false, true}, {22, false, false}, {22, true, true}, {0, true, false}, {65536, true, false},
	}
	for _, tc := range cases {
		if got := PortPlausible(protocol.TypeTCP, tc.port, tc.anchor); got != tc.ok {
			t.Errorf("PortPlausible(tcp, %d, %v) = %v, want %v", tc.port, tc.anchor, got, tc.ok)
		}
	}
}

func TestLoopbackNeedsItsOwnSwitch(t *testing.T) {
	exempt := prefixes(t, "127.0.0.0/8", "::1/128", "0.0.0.0/8", "10.0.0.0/8")
	without := New(Options{AllowPrivate: exempt})
	with := New(Options{AllowPrivate: exempt, AllowLoopback: true})
	for _, a := range []string{"127.0.0.1", "127.1.2.3", "::1", "::ffff:127.0.0.1"} {
		addr := netip.MustParseAddr(a)
		if ReasonOf(without.CheckAddr(addr)) != ReasonLoopback {
			t.Errorf("without AllowLoopback: CheckAddr(%s) = %v, want loopback", a, without.CheckAddr(addr))
		}
		if err := with.CheckAddr(addr); err != nil {
			t.Errorf("with AllowLoopback: CheckAddr(%s) = %v, want allowed", a, err)
		}
	}
	// The private network of the same exemption is open either way.
	if err := without.CheckAddr(netip.MustParseAddr("10.1.1.1")); err != nil {
		t.Errorf("CheckAddr(10.1.1.1) = %v, want allowed", err)
	}
	// A connection to the unspecified address reaches the host itself on
	// most systems. No switch opens it.
	for _, a := range []string{"0.0.0.0", "0.1.2.3", "::"} {
		if err := with.CheckAddr(netip.MustParseAddr(a)); ReasonOf(err) != ReasonUnspec {
			t.Errorf("CheckAddr(%s) = %v, want unspecified", a, err)
		}
	}
	// The switch alone opens nothing.
	only := New(Options{AllowLoopback: true})
	if ReasonOf(only.CheckAddr(netip.MustParseAddr("127.0.0.1"))) != ReasonLoopback {
		t.Error("AllowLoopback without an exemption opened 127.0.0.1")
	}
}

func TestMetadataNeverExempt(t *testing.T) {
	g := New(Options{AllowLoopback: true, AllowPrivate: prefixes(t,
		"169.254.0.0/16", "100.64.0.0/10", "192.0.0.0/24", "168.63.0.0/16", "fd00::/8", "64:ff9b::/96", "2002::/16",
		"169.254.169.254/32", "fd00:ec2::254/128",
	)})
	for _, a := range []string{
		"169.254.169.254", "169.254.169.253", "169.254.169.123", "169.254.170.2", "169.254.0.23",
		"100.100.100.200", "192.0.0.192", "168.63.129.16", "fd00:ec2::254", "fd00:ec2::1", "fd20:ce::254",
		"::ffff:169.254.169.254", "64:ff9b::a9fe:a9fe", "2002:a9fe:a9fe::", "64:ff9b::6464:64c8",
	} {
		if err := g.CheckAddr(netip.MustParseAddr(a)); ReasonOf(err) != ReasonMetadata {
			t.Errorf("CheckAddr(%s) with every exemption = %v, want cloud_metadata", a, err)
		}
	}
	// Neighbours of the metadata addresses follow the exemption.
	for _, a := range []string{"169.254.1.1", "100.100.100.201", "fd00:ec3::254"} {
		if err := g.CheckAddr(netip.MustParseAddr(a)); err != nil {
			t.Errorf("CheckAddr(%s) = %v, want allowed by exemption", a, err)
		}
	}
}

func TestBlocklistASNEntries(t *testing.T) {
	sl := &staticLookup{answers: map[string][]string{"www.example.net": {"93.184.216.40"}}}
	g := New(Options{Lookup: sl.lookup})
	res := g.LoadBlocklist([]string{
		"AS13335", "asn:64500", "asn64501", " ASN:AS1 ", "asn:99999999999999999999999999",
		"93.184.216.0/30", "blocked.example.org", "asn:", "asn:abc",
	})
	if len(res.Unsupported) != 5 {
		t.Errorf("Unsupported = %q, want the five ASN entries", res.Unsupported)
	}
	if strings.Join(res.Invalid, ",") != "asn:,asn:abc" {
		t.Errorf("Invalid = %q", res.Invalid)
	}
	// The other entries are in force.
	if ReasonOf(g.CheckAddr(netip.MustParseAddr("93.184.216.1"))) != ReasonBlocklist {
		t.Error("the CIDR next to the ASN entries is not enforced")
	}
	if ReasonOf(g.CheckHost("blocked.example.org")) != ReasonBlocklist {
		t.Error("the hostname next to the ASN entries is not enforced")
	}
	// ASN entries block nothing else and open nothing.
	if err := g.CheckAddr(netip.MustParseAddr("93.184.216.40")); err != nil {
		t.Errorf("an address outside the list = %v, want allowed", err)
	}
	if _, err := g.Resolve(context.Background(), "www.example.net", 0); err != nil {
		t.Errorf("Resolve(www.example.net) = %v, want allowed", err)
	}
	if ReasonOf(g.CheckAddr(netip.MustParseAddr("10.0.0.1"))) != ReasonPrivate {
		t.Error("the static policy is not in force next to ASN entries")
	}
	if invalid := g.ReplaceBlocklist([]string{"as64500"}); len(invalid) != 0 {
		t.Errorf("ReplaceBlocklist reports an ASN entry as invalid: %q", invalid)
	}
}
