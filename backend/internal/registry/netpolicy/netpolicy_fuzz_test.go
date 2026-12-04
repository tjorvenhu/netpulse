package netpolicy

import (
	"net/netip"
	"strconv"
	"strings"
	"testing"
)

// Fuzz tests of the controller's address policy and blocklist. Targets and
// blocklist rows come from operators, opt-out requests and imports; one row
// that the matcher cannot handle must not stop the scheduler. go test runs
// the seeds only; .github/workflows/fuzz.yml runs the fuzzers on a schedule.

func FuzzCheckAddr(f *testing.F) {
	for _, s := range []string{"8.8.8.8", "::ffff:10.0.0.1", "64:ff9b::a00:1", "2002:a00:1::", "2001::1", "fe80::1%eth0", "::1", "::", "::10.0.0.1",
		"169.254.169.254", "fd00:ec2::254", "255.255.255.255", "2001:db8::1", "2a00:1450::1", "3fff::1", "64:ff9b:1::808:808"} {
		a := netip.MustParseAddr(s)
		b := a.As16()
		f.Add(b[:], a.Zone())
	}
	f.Fuzz(func(t *testing.T, raw []byte, zone string) {
		var a netip.Addr
		switch len(raw) {
		case 4:
			a = netip.AddrFrom4([4]byte(raw))
		case 16:
			a = netip.AddrFrom16([16]byte(raw)).WithZone(zone)
		default:
			return
		}
		r := CheckAddr(a)
		if a.Is4() {
			if m := CheckAddr(netip.AddrFrom16(a.As16())); m != r {
				t.Fatalf("%s: %q, mapped %q", a, r, m)
			}
		}
		if r == Allowed {
			u := a.Unmap()
			if a.Zone() != "" || !u.IsGlobalUnicast() || u.IsPrivate() || u.IsLoopback() || u.IsMulticast() || isMetadata(u) {
				t.Fatalf("%s allowed", a)
			}
		}
		// The text form a target stores is judged the same way. A zone is
		// dropped with the IPv4 mapping, so zoned addresses are left out.
		if a.Zone() != "" {
			return
		}
		if p, err := netip.ParseAddr(CanonicalHost(a.String())); err != nil || CheckAddr(p) != r {
			t.Fatalf("%s: canonical %q judged %q, want %q", a, CanonicalHost(a.String()), CheckAddr(p), r)
		}
	})
}

func FuzzCheckHostname(f *testing.F) {
	for _, s := range []string{"example.org", "dns.google", "localhost", "a.local", "printer.home.arpa", "X.ONION.", "single", "", " ", ".", "a..b",
		"1.1.1.1", "::1", "kafeK.test", "a.KOCAL"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, host string) {
		r := CheckHostname(host)
		if r != Allowed && r != ReasonHostname {
			t.Fatalf("CheckHostname(%q) = %q", host, r)
		}
		// Only one trailing dot is removed: "a.org.." stays "a.org." and
		// "a. ." stays "a. ". Both are left to the syntax check
		// (params.ValidHostname).
		// A name that loses its dot becomes an IP literal ("::0." is "::0"):
		// the target is then checked as an address (registry.CheckHost).
		c := CanonicalHost(host)
		if strings.HasSuffix(c, ".") || strings.TrimSpace(c) != c || r != Allowed {
			return
		}
		if !strings.Contains(c, ".") {
			t.Fatalf("single label %q allowed", host)
		}
		if CanonicalHost(c) != c || CheckHostname(c) != Allowed {
			t.Fatalf("%q allowed, canonical %q -> %q: %q", host, c, CanonicalHost(c), CheckHostname(c))
		}
	})
}

// FuzzBlocklist checks that every value NormalizeEntry accepts is stable,
// can be loaded by NewBlocklist and matches what it names.
func FuzzBlocklist(f *testing.F) {
	for _, e := range [][2]string{{KindCIDR, "192.0.2.0/24"}, {KindCIDR, "2001:db8::/32"}, {KindCIDR, "::ffff:192.0.2.1"}, {KindCIDR, "10.1.2.3/8"},
		{KindCIDR, "::ffff:192.0.2.0/120"}, {KindCIDR, "fe80::1%eth0"}, {KindCIDR, "1.2.3.4/33"}, {KindHostname, "Example.ORG."},
		{KindHostname, "*.example.org"}, {KindHostname, "1.2.3.4"}, {KindDomainSuffix, "*.Blocked-Operator.org."}, {KindDomainSuffix, "org"},
		{KindDomainSuffix, "*..x.example"}, {KindASN, "AS13335"}, {KindASN, "as0"}, {KindASN, "4294967296"}, {KindASN, "+15169"}, {"other", "x"}} {
		f.Add(e[0], e[1], "web.example.org", int64(0))
	}
	f.Fuzz(func(t *testing.T, kind, value, host string, asn int64) {
		v, err := NormalizeEntry(kind, value)
		if err != nil {
			// A row that does not parse is reported, not loaded.
			list, bad := NewBlocklist([]Entry{{Kind: kind, Value: value}})
			if len(bad) != 1 || !list.Empty() {
				t.Fatalf("refused entry %s %q loaded", kind, value)
			}
			return
		}
		if again, err := NormalizeEntry(kind, v); err != nil || again != v {
			t.Fatalf("NormalizeEntry(%s, %q) = %q, again %q (%v)", kind, value, v, again, err)
		}
		list, bad := NewBlocklist([]Entry{{Kind: kind, Value: value}})
		if len(bad) != 0 || list.Empty() {
			t.Fatalf("entry %s %q (stored %q) not loaded", kind, value, v)
		}
		var probe string
		var probeASN int64
		var addr netip.Addr
		switch kind {
		case KindCIDR:
			p, err := netip.ParsePrefix(v)
			if err != nil || p != p.Masked() || p.Addr().Is4In6() {
				t.Fatalf("cidr %q stored as %q", value, v)
			}
			addr = p.Addr()
			probe = addr.String()
		case KindHostname:
			probe = strings.ToUpper(v) + "."
		case KindDomainSuffix:
			probe = "a." + v
		case KindASN:
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 || n > 4294967295 {
				t.Fatalf("asn %q stored as %q", value, v)
			}
			probe, probeASN = "web.example.org", n
		}
		if _, ok := list.Match(probe, probeASN); !ok && strings.ToLower(strings.ToUpper(v)) == v {
			t.Fatalf("entry %s %q does not match %q", kind, v, probe)
		}
		if addr.IsValid() {
			if _, ok := list.Match("web.example.org", 0, netip.AddrFrom16(addr.As16())); !ok {
				t.Fatalf("cidr %q does not match the mapped form of %s", v, addr)
			}
		}
		// A target that the list matches keeps matching in its canonical form.
		if e, ok := list.Match(host, asn); ok {
			if e2, ok2 := list.Match(CanonicalHost(host), asn); !ok2 || e2 != e {
				t.Fatalf("%q matched by %+v, canonical %q by %+v", host, e, CanonicalHost(host), e2)
			}
		}
	})
}
