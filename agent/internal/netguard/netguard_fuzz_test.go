package netguard

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// Fuzz tests of the address guard. go test runs the seeds only;
// .github/workflows/fuzz.yml runs the fuzzers on a schedule.

func fuzzGuard() *Guard {
	g := New(Options{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16"), netip.MustParsePrefix("::ffff:192.168.7.0/120")}})
	g.LoadBlocklist([]string{"8.8.4.0/24", "2001:4860:4860::8844/128", "::ffff:9.9.9.9", "blocked.example.org", ".opted-out.example.net", "*.wild.example.com", "AS64500"})
	return g
}

// FuzzCheckAddr: an IPv4 address and its IPv4-mapped IPv6 form get the same
// verdict, from the static policy and from a Guard with exemptions and a
// blocklist. Exemptions never open metadata, multicast, broadcast or
// unspecified addresses.
func FuzzCheckAddr(f *testing.F) {
	for _, s := range []string{
		"127.0.0.1", "169.254.169.254", "10.20.1.1", "192.168.7.9", "8.8.4.4", "9.9.9.9", "1.1.1.1", "255.255.255.255",
		"0.0.0.0", "100.64.0.1", "224.0.0.251", "64:ff9b::7f00:1", "64:ff9b::808:808", "2002:7f00:1::", "2001:0:4136:e378:8000:63bf:3fff:fdd2",
		"fd00:ec2::254", "fe80::1", "::1", "::", "2001:db8::1", "2606:4700:4700::1111", "::ffff:127.0.0.1", "::127.0.0.1", "2001:4860:4860::8844",
	} {
		a := netip.MustParseAddr(s)
		b := a.As16()
		f.Add(b[:])
	}
	f.Add([]byte{8, 8, 8, 8})
	f.Add([]byte{169, 254, 170, 2})
	g := fuzzGuard()
	f.Fuzz(func(t *testing.T, raw []byte) {
		var a netip.Addr
		switch len(raw) {
		case 4:
			a = netip.AddrFrom4([4]byte(raw))
		case 16:
			a = netip.AddrFrom16([16]byte(raw))
		default:
			return
		}
		static, guarded := CheckAddr(a), g.CheckAddr(a)
		if a.Is4In6() || a.Is4() {
			v4 := a.Unmap()
			mapped := netip.AddrFrom16(v4.As16())
			if CheckAddr(v4) != CheckAddr(mapped) {
				t.Fatalf("policy: %s is %q, %s is %q", v4, CheckAddr(v4), mapped, CheckAddr(mapped))
			}
			if ReasonOf(g.CheckAddr(v4)) != ReasonOf(g.CheckAddr(mapped)) {
				t.Fatalf("guard: %s is %v, %s is %v", v4, g.CheckAddr(v4), mapped, g.CheckAddr(mapped))
			}
			if g.DisclosedClass(v4) != g.DisclosedClass(mapped) {
				t.Fatalf("disclosure: %s is %q, %s is %q", v4, g.DisclosedClass(v4), mapped, g.DisclosedClass(mapped))
			}
		}
		if guarded == nil && static != Allowed {
			switch static {
			case ReasonMetadata, ReasonMulticast, ReasonBroadcast, ReasonUnspec, ReasonInvalid, ReasonLoopback:
				t.Fatalf("%s (%q) opened by an exemption", a, static)
			}
			ok := false
			for _, p := range g.allow {
				ok = ok || p.Contains(a.Unmap())
			}
			if !ok {
				t.Fatalf("%s (%q) allowed outside the exemptions", a, static)
			}
		}
		for _, p := range g.blockNets {
			if p.Contains(a.Unmap()) && ReasonOf(guarded) != ReasonBlocklist {
				t.Fatalf("%s is on the blocklist (%s) but got %v", a, p, guarded)
			}
		}
		// The dialer hook sees "addr:port" and must agree with CheckAddr.
		hook := g.Dialer(0).Control
		herr := hook("tcp", netip.AddrPortFrom(a, 443).String(), nil)
		if (herr == nil) != (guarded == nil) {
			t.Fatalf("dialer hook %v, CheckAddr %v for %s", herr, guarded, a)
		}
	})
}

// laxIPv4 is the IPv4 parser of the WHATWG URL standard, which accepts what
// inet_aton accepts: one to four parts, each decimal, octal with a leading
// 0 or hex with 0x, the last part filling the remaining bytes.
func laxIPv4(s string) bool {
	s = strings.TrimSuffix(s, ".")
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		base := 10
		switch {
		case strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X"):
			p, base = p[2:], 16
			if p == "" {
				p = "0"
			}
		case len(p) > 1 && p[0] == '0':
			p, base = p[1:], 8
		}
		if p == "" {
			return false
		}
		// Only the digits matter: a value out of range is still read as a
		// number (and then refused) by such a parser.
		for i := 0; i < len(p); i++ {
			if _, err := strconv.ParseUint(p[i:i+1], base, 8); err != nil {
				return false
			}
		}
	}
	return true
}

// FuzzCheckHost: a host that passes CheckHost as a name is a plain DNS name
// that no lax address parser reads as an IP address, is not special-use and
// not blocklisted, whatever its case or trailing dot. A literal that passes
// CheckHost is judged by CheckAddr, and Resolve applies exactly that
// verdict. A name that resolves only to refused addresses is refused.
func FuzzCheckHost(f *testing.F) {
	for _, s := range []string{
		"www.example.org", "WWW.Example.ORG.", "127.0.0.1", "127.1", "0x7f.1", "0x7F.0.0.1", "0177.0.0.1", "2130706433", "017700000001",
		"[::1]", "[::ffff:127.0.0.1]", "::ffff:7f00:1", "fe80::1%eth0", "[fe80::1%25eth0]", "localhost", "foo.localhost", "printer.local",
		"xn--bcher-kva.example.org", "bücher.example.org", "BLOCKED.example.org.", "a.opted-out.example.net", "opted-out.example.net",
		"x.wild.example.com", "1.2.3.4.nip.io", "example.org..", "exa mple.org", "example.org:443", "user@example.org", "a_b.example.org",
		"-a.example.org", "1e100.net", "0x.example", "8.8.4.4", "9.9.9.9.", "[2001:4860:4860::8844]", "%0a.example.org", "例え.テスト", "Kexample.org",
	} {
		f.Add(s, s, byte(0))
	}
	g := fuzzGuard()
	f.Fuzz(func(t *testing.T, host, resolved string, ipv byte) {
		err := g.CheckHost(host)
		name, lit, nerr := normalizeHost(host)
		if (err == nil) && nerr != nil {
			t.Fatalf("CheckHost passed %q, normalizeHost refused it: %v", host, nerr)
		}
		if err == nil && name != "" {
			switch {
			case !validHostnameSyntax(name) || !strings.Contains(name, "."):
				t.Fatalf("%q passed as name %q", host, name)
			case laxIPv4(name):
				t.Fatalf("%q passed as a name, a lax parser reads it as IPv4", host)
			case !utf8.ValidString(name) || strings.ToLower(name) != name || strings.HasSuffix(name, "."):
				t.Fatalf("%q passed as unnormalized name %q", host, name)
			case g.CheckName(name) != nil:
				t.Fatalf("%q passed CheckHost although CheckName blocks it", host)
			}
			if _, err := netip.ParseAddr(name); err == nil {
				t.Fatalf("%q passed as a name but is a literal", host)
			}
			for _, s := range specialUseSuffixes {
				if name == s || strings.HasSuffix(name, "."+s) {
					t.Fatalf("special-use name %q passed", host)
				}
			}
			if !strings.HasSuffix(host, ".") && asciiOnly(host) {
				if other := g.CheckHost(strings.ToUpper(host) + "."); other != nil {
					t.Fatalf("%q passes, its upper-case form with a dot does not: %v", host, other)
				}
			}
			for i := 0; i < len(host); i++ {
				if host[i] >= 0x80 {
					t.Fatalf("non-ASCII host %q passed as name %q", host, name)
				}
			}
		}
		if err == nil && name == "" {
			if !lit.IsValid() {
				t.Fatalf("%q passed without a name or an address", host)
			}
		}

		// Resolve through a fake resolver that answers with the fuzzed
		// address: whatever comes back passes CheckAddr and has the
		// requested family.
		want := []int{0, 4, 6}[int(ipv)%3]
		var answer []netip.Addr
		if a, err := netip.ParseAddr(resolved); err == nil {
			answer = append(answer, a, a, netip.MustParseAddr("127.0.0.1"))
		}
		rg := New(Options{Lookup: func(context.Context, string, string) ([]netip.Addr, error) { return answer, nil }})
		rg.LoadBlocklist([]string{"8.8.4.0/24", "blocked.example.org", ".opted-out.example.net"})
		addrs, rerr := rg.Resolve(context.Background(), host, want)
		if rerr == nil {
			if rg.CheckHost(host) != nil {
				t.Fatalf("Resolve passed %q, CheckHost refuses it", host)
			}
			if len(addrs) == 0 || len(addrs) > MaxResolvedAddrs {
				t.Fatalf("%d addresses for %q", len(addrs), host)
			}
			for i, a := range addrs {
				if rg.CheckAddr(a) != nil || a.Is4In6() || a.Zone() != "" {
					t.Fatalf("Resolve(%q) returned refused or unnormalized %s", host, a)
				}
				if (want == 4 && !a.Is4()) || (want == 6 && !a.Is6()) {
					t.Fatalf("Resolve(%q, %d) returned %s", host, want, a)
				}
				for _, b := range addrs[:i] {
					if a == b {
						t.Fatalf("Resolve(%q) returned %s twice", host, a)
					}
				}
			}
		}
	})
}

// FuzzBlocklist: every entry is enforced, reported as invalid, or reported
// as unsupported (AS numbers); none is dropped silently. An enforced host
// or suffix blocks the name in every case and with a trailing dot.
func FuzzBlocklist(f *testing.F) {
	for _, s := range []string{
		"192.0.2.0/24", "8.8.8.8", "[2001:db8::1]", "::ffff:1.2.3.0/120", "::ffff:0:0/80", "example.org", "Example.ORG.", ".example.net",
		"*.example.com", "AS64500", "asn:as1", "asn:", "as", "fe80::1%eth0", "300.1.1.1/8", "bücher.example", "xn--bcher-kva.example", " ", "*.", ".",
		"1.2.3.4/33", "0x7f.1", "a..b",
	} {
		f.Add(s, "www."+strings.TrimLeft(s, "*."))
	}
	f.Fuzz(func(t *testing.T, entry, probe string) {
		g := New(Options{})
		res := g.LoadBlocklist([]string{entry})
		e := strings.ToLower(strings.TrimSpace(entry))
		enforced := len(g.blockNets) + len(g.blockHosts) + len(g.blockSufx)
		reported := len(res.Invalid) + len(res.Unsupported)
		switch {
		case e == "" && enforced+reported != 0:
			t.Fatalf("empty entry %q enforced or reported", entry)
		case e != "" && enforced+reported != 1:
			t.Fatalf("entry %q: %d enforced, %d reported", entry, enforced, reported)
		}
		for h := range g.blockHosts {
			for _, v := range []string{h, strings.ToUpper(h), h + ".", " " + h} {
				if g.CheckName(v) == nil {
					t.Fatalf("entry %q does not block the name %q", entry, v)
				}
			}
		}
		for _, s := range g.blockSufx {
			if g.CheckName("x"+s) == nil || g.CheckName(s[1:]) == nil || g.CheckName(strings.ToUpper("y"+s)+".") == nil {
				t.Fatalf("suffix entry %q does not block names below it", entry)
			}
		}
		for _, p := range g.blockNets {
			if g.CheckAddr(p.Addr()) == nil || g.CheckAddr(netip.AddrFrom16(p.Addr().As16())) == nil {
				t.Fatalf("prefix entry %q does not block %s", entry, p.Addr())
			}
		}
		// A probe is blocked as a name exactly when the list names it.
		n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(probe)), ".")
		_, exact := g.blockHosts[n]
		below := false
		for _, s := range g.blockSufx {
			below = below || strings.HasSuffix(n, s) || n == s[1:]
		}
		if (g.CheckName(probe) != nil) != (n != "" && (exact || below)) {
			t.Fatalf("CheckName(%q) = %v with list %q", probe, g.CheckName(probe), entry)
		}
	})
}

// FuzzParseAllowPrivate: what parses is masked, unmapped, without zone and
// not wider than /8 (IPv4) or /7 (IPv6).
func FuzzParseAllowPrivate(f *testing.F) {
	for _, s := range []string{"10.0.0.0/8", "192.168.1.5", "fd00::/8, 203.0.113.0/24", "::ffff:10.0.0.0/104", "0.0.0.0/0", "::/0", "fe80::1%eth0",
		"10.0.0.0/7", "::ffff:0:0/95", "1.2.3.4/32;5.6.7.8"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ps, err := ParseAllowPrivate(s)
		if err != nil {
			return
		}
		for _, p := range ps {
			min := 8
			if p.Addr().Is6() {
				min = 7
			}
			if !p.IsValid() || p != p.Masked() || p.Addr().Is4In6() || p.Addr().Zone() != "" || p.Bits() < min {
				t.Fatalf("ParseAllowPrivate(%q) gave %s", s, p)
			}
		}
		// The Guard takes them unchanged.
		g := New(Options{AllowPrivate: ps})
		if len(g.PolicyOverrides()) != len(ps) {
			t.Fatalf("guard dropped exemptions of %q", s)
		}
	})
}

// FuzzValidHostname:ValidHostname ignores case and one trailing dot, and
// what it accepts is plain ASCII without separators a URL or a shell would
// read.
func FuzzValidHostname(f *testing.F) {
	for _, s := range []string{"example.org", "EXAMPLE.org.", "a", "-a", "a-", "xn--bcher-kva.example", "bücher", "a..b", "a.b..", "K.example", strings.Repeat("a.", 127) + "a"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		ok := ValidHostname(h)
		if ok != ValidHostname(strings.ToUpper(h)) && utf8.ValidString(h) && strings.ToLower(strings.ToUpper(h)) == strings.ToLower(h) {
			t.Fatalf("ValidHostname(%q) depends on case", h)
		}
		if !ok {
			return
		}
		if strings.ContainsAny(strings.TrimSuffix(h, "."), " /\\:@%?#[]\x00\n\r\t") || len(strings.TrimSuffix(h, ".")) > 253 {
			t.Fatalf("ValidHostname accepted %q", h)
		}
		for i := 0; i < len(h); i++ {
			if h[i] >= 0x80 {
				t.Fatalf("ValidHostname accepted non-ASCII %q", h)
			}
		}
	})
}
