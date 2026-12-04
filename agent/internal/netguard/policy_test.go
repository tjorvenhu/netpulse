package netguard

import (
	"net/netip"
	"testing"
)

func TestCheckAddrBlocked(t *testing.T) {
	cases := []struct {
		name string
		addr string
		want Reason
	}{
		// RFC 1918
		{"rfc1918 10/8 first", "10.0.0.0", ReasonPrivate},
		{"rfc1918 10/8 last", "10.255.255.255", ReasonPrivate},
		{"rfc1918 172.16/12 first", "172.16.0.0", ReasonPrivate},
		{"rfc1918 172.16/12 last", "172.31.255.255", ReasonPrivate},
		{"rfc1918 192.168/16 first", "192.168.0.0", ReasonPrivate},
		{"rfc1918 192.168/16 last", "192.168.255.255", ReasonPrivate},
		{"rfc1918 typical gateway", "192.168.1.1", ReasonPrivate},
		// CGNAT, RFC 6598
		{"cgnat first", "100.64.0.0", ReasonCGNAT},
		{"cgnat last", "100.127.255.255", ReasonCGNAT},
		{"cgnat tailscale style", "100.101.102.103", ReasonCGNAT},
		// Loopback
		{"loopback", "127.0.0.1", ReasonLoopback},
		{"loopback first", "127.0.0.0", ReasonLoopback},
		{"loopback last", "127.255.255.255", ReasonLoopback},
		{"loopback other", "127.0.0.53", ReasonLoopback},
		{"loopback v6", "::1", ReasonLoopback},
		// "This network"
		{"unspecified v4", "0.0.0.0", ReasonUnspec},
		{"this network", "0.1.2.3", ReasonUnspec},
		{"unspecified v6", "::", ReasonUnspec},
		// Link-local
		{"link-local v4 first", "169.254.0.0", ReasonLinkLocal},
		{"link-local v4", "169.254.10.20", ReasonLinkLocal},
		{"link-local v4 last", "169.254.255.255", ReasonLinkLocal},
		{"link-local v6", "fe80::1", ReasonLinkLocal},
		{"link-local v6 last", "febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff", ReasonLinkLocal},
		// Cloud metadata
		{"metadata aws gcp azure oracle", "169.254.169.254", ReasonMetadata},
		{"metadata aws ecs", "169.254.170.2", ReasonMetadata},
		{"metadata aws ecs range", "169.254.170.23", ReasonMetadata},
		{"aws time sync", "169.254.169.123", ReasonMetadata},
		{"aws resolver", "169.254.169.253", ReasonMetadata},
		{"aws resolver v6", "fd00:ec2::253", ReasonMetadata},
		{"metadata tencent", "169.254.0.23", ReasonMetadata},
		{"metadata aws v6", "fd00:ec2::254", ReasonMetadata},
		{"metadata gcp v6", "fd20:ce::254", ReasonMetadata},
		{"metadata azure wire server", "168.63.129.16", ReasonMetadata},
		{"metadata alibaba", "100.100.100.200", ReasonMetadata},
		{"metadata oracle", "192.0.0.192", ReasonMetadata},
		{"metadata mapped", "::ffff:169.254.169.254", ReasonMetadata},
		{"metadata azure mapped", "::ffff:168.63.129.16", ReasonMetadata},
		// IPv4-mapped IPv6
		{"mapped loopback", "::ffff:127.0.0.1", ReasonLoopback},
		{"mapped loopback hex", "::ffff:7f00:1", ReasonLoopback},
		{"mapped loopback long form", "0:0:0:0:0:ffff:7f00:1", ReasonLoopback},
		{"mapped private", "::ffff:10.0.0.1", ReasonPrivate},
		{"mapped private 192.168", "::ffff:192.168.1.1", ReasonPrivate},
		{"mapped cgnat", "::ffff:100.64.0.1", ReasonCGNAT},
		{"mapped unspecified", "::ffff:0.0.0.0", ReasonUnspec},
		{"mapped broadcast", "::ffff:255.255.255.255", ReasonBroadcast},
		// IPv4-compatible (deprecated) and IPv4-translated
		{"v4-compatible loopback", "::127.0.0.1", ReasonEmbedded},
		{"v4-compatible private", "::10.0.0.1", ReasonEmbedded},
		{"v4-compatible public", "::8.8.8.8", ReasonEmbedded},
		{"v4-translated siit", "::ffff:0:10.0.0.1", ReasonReserved},
		// NAT64
		{"nat64 loopback", "64:ff9b::7f00:1", ReasonLoopback},
		{"nat64 private", "64:ff9b::a00:1", ReasonPrivate},
		{"nat64 private dotted", "64:ff9b::192.168.0.1", ReasonPrivate},
		{"nat64 metadata", "64:ff9b::a9fe:a9fe", ReasonMetadata},
		{"nat64 public", "64:ff9b::808:808", ReasonEmbedded},
		{"nat64 local-use private", "64:ff9b:1::a00:1", ReasonPrivate},
		{"nat64 local-use public", "64:ff9b:1::808:808", ReasonEmbedded},
		// 6to4
		{"6to4 loopback", "2002:7f00:1::1", ReasonLoopback},
		{"6to4 private 10", "2002:a00:1::1", ReasonPrivate},
		{"6to4 private 192.168", "2002:c0a8:101::", ReasonPrivate},
		{"6to4 metadata", "2002:a9fe:a9fe::1", ReasonMetadata},
		{"6to4 public", "2002:808:808::1", ReasonEmbedded},
		{"6to4 relay anycast v4", "192.88.99.1", ReasonReserved},
		// Teredo
		{"teredo", "2001::1", ReasonEmbedded},
		{"teredo with obfuscated private client", "2001:0:4136:e378:8000:63bf:f5ff:fffe", ReasonEmbedded},
		{"teredo last", "2001:0:ffff:ffff:ffff:ffff:ffff:ffff", ReasonEmbedded},
		// ULA
		{"ula fc", "fc00::1", ReasonULA},
		{"ula fd", "fd12:3456:789a::1", ReasonULA},
		{"ula last", "fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", ReasonULA},
		// Documentation
		{"doc test-net-1", "192.0.2.1", ReasonDoc},
		{"doc test-net-2", "198.51.100.7", ReasonDoc},
		{"doc test-net-3", "203.0.113.255", ReasonDoc},
		{"doc v6", "2001:db8::1", ReasonDoc},
		{"doc v6 last", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", ReasonDoc},
		{"doc v6 rfc9637", "3fff::1", ReasonDoc},
		{"doc v6 rfc9637 last", "3fff:fff:ffff:ffff:ffff:ffff:ffff:ffff", ReasonDoc},
		// Multicast and broadcast
		{"multicast v4 first", "224.0.0.0", ReasonMulticast},
		{"multicast v4 mdns", "224.0.0.251", ReasonMulticast},
		{"multicast v4 last", "239.255.255.255", ReasonMulticast},
		{"multicast v6 all nodes", "ff02::1", ReasonMulticast},
		{"multicast v6 global scope", "ff0e::1", ReasonMulticast},
		{"broadcast", "255.255.255.255", ReasonBroadcast},
		// Reserved and benchmarking
		{"class e first", "240.0.0.0", ReasonReserved},
		{"class e", "250.1.2.3", ReasonReserved},
		{"class e last before broadcast", "255.255.255.254", ReasonReserved},
		{"ietf protocol assignments", "192.0.0.1", ReasonReserved},
		{"ietf protocol assignments last", "192.0.0.255", ReasonReserved},
		{"benchmark first", "198.18.0.0", ReasonBenchmark},
		{"benchmark last", "198.19.255.255", ReasonBenchmark},
		{"v6 ietf protocol assignments", "2001:2::1", ReasonReserved},
		{"v6 orchidv2", "2001:20::1", ReasonReserved},
		{"v6 as112", "2001:4:112::1", ReasonReserved},
		{"v6 outside global unicast", "4000::1", ReasonReserved},
		{"v6 site-local deprecated", "fec0::1", ReasonReserved},
		{"v6 discard-only", "100::1", ReasonReserved},
		{"v6 srv6 sids", "5f00::1", ReasonReserved},
		{"v6 high space", "e000::1", ReasonReserved},
		// Zone identifiers
		{"zone on link-local", "fe80::1%eth0", ReasonLinkLocal},
		{"zone on global", "2606:4700:4700::1111%eth0", ReasonLinkLocal},
		{"zone numeric", "fe80::1%1", ReasonLinkLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := netip.ParseAddr(tc.addr)
			if err != nil {
				t.Fatalf("test address %q does not parse: %v", tc.addr, err)
			}
			if got := CheckAddr(a); got != tc.want {
				t.Errorf("CheckAddr(%s) = %q, want %q", tc.addr, got, tc.want)
			}
			if err := CheckAddrPort(netip.AddrPortFrom(a, 443)); !IsBlocked(err) {
				t.Errorf("CheckAddrPort(%s) = %v, want a BlockedError", tc.addr, err)
			}
		})
	}
}

func TestCheckAddrAllowed(t *testing.T) {
	addrs := []string{
		"1.1.1.1", "8.8.8.8", "9.9.9.9", "93.184.216.34",
		// Neighbours of every blocked IPv4 range.
		"1.0.0.0", "9.255.255.255", "11.0.0.0",
		"100.63.255.255", "100.128.0.0",
		"126.255.255.255", "128.0.0.0",
		"169.253.255.255", "169.255.0.0",
		"172.15.255.255", "172.32.0.0",
		"191.255.255.255", "192.0.1.0", "192.0.3.0",
		"192.88.98.255", "192.88.100.0",
		"192.167.255.255", "192.169.0.0",
		"198.17.255.255", "198.20.0.0",
		"198.51.99.255", "198.51.101.0",
		"203.0.112.255", "203.0.114.0",
		"223.255.255.255",
		"168.63.129.15", "168.63.129.17",
		"100.100.100.199", // CGNAT neighbour is blocked, this one is tested below
		// IPv6 global unicast.
		"2606:4700:4700::1111", "2001:4860:4860::8888", "2620:fe::fe",
		"2001:200::1", "2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", "2001:db9::",
		"2003::1", "2a00:1450:4001::1", "2400:cb00::1",
		"3ffe::1", "3fff:1000::1", "2000::1",
	}
	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		got := CheckAddr(a)
		if s == "100.100.100.199" {
			if got != ReasonCGNAT {
				t.Errorf("CheckAddr(%s) = %q, want %q", s, got, ReasonCGNAT)
			}
			continue
		}
		if got != Allowed {
			t.Errorf("CheckAddr(%s) = %q, want allowed", s, got)
		}
		if err := CheckAddrPort(netip.AddrPortFrom(a, 443)); err != nil {
			t.Errorf("CheckAddrPort(%s) = %v, want nil", s, err)
		}
	}
}

func TestCheckAddrInvalid(t *testing.T) {
	if got := CheckAddr(netip.Addr{}); got != ReasonInvalid {
		t.Errorf("CheckAddr(zero) = %q, want %q", got, ReasonInvalid)
	}
}

// Every address inside a blocked IPv4 rule must be refused, and the rules
// must not overlap (the order would matter otherwise).
func TestV4RulesConsistent(t *testing.T) {
	for i, a := range v4Rules {
		for j, b := range v4Rules {
			if i != j && a.prefix.Overlaps(b.prefix) {
				t.Errorf("rules %s and %s overlap", a.prefix, b.prefix)
			}
		}
		first := a.prefix.Addr()
		if CheckAddr(first) == Allowed {
			t.Errorf("first address of %s is allowed", a.prefix)
		}
	}
	for _, a := range v6Rules {
		if !globalUnicast6.Contains(a.prefix.Addr()) {
			t.Errorf("IPv6 rule %s lies outside 2000::/3 and is dead", a.prefix)
		}
		if CheckAddr(a.prefix.Addr()) == Allowed {
			t.Errorf("first address of %s is allowed", a.prefix)
		}
	}
}

// Every metadata address must be reported as metadata in every encoding that
// reaches the policy.
func TestMetadataAddrsAllEncodings(t *testing.T) {
	for a := range metadataAddrs {
		if got := CheckAddr(a); got != ReasonMetadata {
			t.Errorf("CheckAddr(%s) = %q, want %q", a, got, ReasonMetadata)
		}
		if !a.Is4() {
			continue
		}
		b := a.As4()
		mapped := netip.AddrFrom16(a.As16())
		if got := CheckAddr(mapped); got != ReasonMetadata {
			t.Errorf("CheckAddr(mapped %s) = %q, want %q", mapped, got, ReasonMetadata)
		}
		nat64 := netip.AddrFrom16([16]byte{0x00, 0x64, 0xff, 0x9b, 12: b[0], 13: b[1], 14: b[2], 15: b[3]})
		if got := CheckAddr(nat64); got != ReasonMetadata {
			t.Errorf("CheckAddr(nat64 %s) = %q, want %q", nat64, got, ReasonMetadata)
		}
		sixToFour := netip.AddrFrom16([16]byte{0x20, 0x02, b[0], b[1], b[2], b[3]})
		if got := CheckAddr(sixToFour); got != ReasonMetadata {
			t.Errorf("CheckAddr(6to4 %s) = %q, want %q", sixToFour, got, ReasonMetadata)
		}
	}
}
