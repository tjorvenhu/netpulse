// Package netguard is the agent's address policy. Every measurement module
// must pass every destination address through it, at connect time, not only
// when a job is accepted. The agent enforces this independently of the
// controller: a compromised or buggy controller must not be able to point the
// measurement network at private networks, cloud metadata services or the
// host itself.
package netguard

import (
	"fmt"
	"net/netip"
)

// Reason explains why an address is blocked.
type Reason string

const (
	Allowed         Reason = ""
	ReasonInvalid   Reason = "invalid_address"
	ReasonUnspec    Reason = "unspecified"
	ReasonLoopback  Reason = "loopback"
	ReasonPrivate   Reason = "private"
	ReasonLinkLocal Reason = "link_local"
	ReasonCGNAT     Reason = "cgnat"
	ReasonMulticast Reason = "multicast"
	ReasonBroadcast Reason = "broadcast"
	ReasonReserved  Reason = "reserved"
	ReasonDoc       Reason = "documentation"
	ReasonMetadata  Reason = "cloud_metadata"
	ReasonULA       Reason = "unique_local"
	ReasonEmbedded  Reason = "embedded_ipv4_blocked"
	ReasonBenchmark Reason = "benchmarking"
	ReasonBlocklist Reason = "blocklist"
	ReasonPort      Reason = "port_not_allowed"
	ReasonHostname  Reason = "hostname_blocked"
)

// BlockedError is returned when the policy refuses a destination.
type BlockedError struct {
	Addr   string
	Reason Reason
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("netguard: destination %s blocked (%s)", e.Addr, e.Reason)
}

type rule struct {
	prefix netip.Prefix
	reason Reason
}

func newRule(cidr string, reason Reason) rule {
	return rule{netip.MustParsePrefix(cidr), reason}
}

// Blocked IPv4 space, following the IANA IPv4 Special-Purpose Address
// Registry (RFC 6890 and updates). The ranges do not overlap, so the order
// carries no meaning.
var v4Rules = []rule{
	newRule("0.0.0.0/8", ReasonUnspec),         // "this network"
	newRule("10.0.0.0/8", ReasonPrivate),       // RFC 1918
	newRule("100.64.0.0/10", ReasonCGNAT),      // RFC 6598
	newRule("127.0.0.0/8", ReasonLoopback),     //
	newRule("169.254.0.0/16", ReasonLinkLocal), // includes the 169.254.169.254 metadata address
	newRule("172.16.0.0/12", ReasonPrivate),    // RFC 1918
	newRule("192.0.0.0/24", ReasonReserved),    // IETF protocol assignments
	newRule("192.0.2.0/24", ReasonDoc),         // TEST-NET-1
	newRule("192.88.99.0/24", ReasonReserved),  // deprecated 6to4 relay anycast
	newRule("192.168.0.0/16", ReasonPrivate),   // RFC 1918
	newRule("198.18.0.0/15", ReasonBenchmark),  // RFC 2544
	newRule("198.51.100.0/24", ReasonDoc),      // TEST-NET-2
	newRule("203.0.113.0/24", ReasonDoc),       // TEST-NET-3
	newRule("224.0.0.0/4", ReasonMulticast),    //
	newRule("240.0.0.0/4", ReasonReserved),     // includes 255.255.255.255
}

// Blocked IPv6 space inside 2000::/3, following the IANA IPv6 Special-Purpose
// Address Registry. Only 2000::/3 is global unicast, so everything outside it
// is refused before these rules are consulted. 6to4 (2002::/16) and Teredo
// (2001::/32) are handled separately because they embed an IPv4 address.
var v6Rules = []rule{
	newRule("2001::/23", ReasonReserved), // IETF protocol assignments: ORCHID, ORCHIDv2, benchmarking, AMT, AS112, DRIP
	newRule("2001:db8::/32", ReasonDoc),  // RFC 3849
	newRule("3fff::/20", ReasonDoc),      // RFC 9637
}

// Cloud metadata and platform endpoints. Most of them also fall into a blocked
// range, but they are listed by address for two reasons: the reason reported
// is precise, and an operator exemption (Options.AllowPrivate) can never
// unblock them.
var metadataAddrs = map[netip.Addr]struct{}{
	netip.MustParseAddr("169.254.169.254"): {}, // AWS, GCP, Azure, Oracle, DigitalOcean, OpenStack IMDS
	netip.MustParseAddr("169.254.170.2"):   {}, // AWS ECS task metadata and credentials
	netip.MustParseAddr("169.254.0.23"):    {}, // Tencent Cloud
	netip.MustParseAddr("fd00:ec2::254"):   {}, // AWS IMDS over IPv6
	netip.MustParseAddr("fd20:ce::254"):    {}, // GCP metadata over IPv6
	netip.MustParseAddr("168.63.129.16"):   {}, // Azure wire server (inside public space)
	netip.MustParseAddr("100.100.100.200"): {}, // Alibaba Cloud
	netip.MustParseAddr("192.0.0.192"):     {}, // Oracle Cloud
}

// metadataNets are whole networks that cloud platforms reserve for their
// metadata, DNS, time and credential services next to the addresses above.
// Like those, no operator exemption opens them.
var metadataNets = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.0/24"), // AWS IMDS, Route 53 resolver (.253), time sync (.123)
	netip.MustParsePrefix("169.254.170.0/24"), // AWS ECS and EKS Pod Identity credentials
	netip.MustParsePrefix("fd00:ec2::/64"),    // AWS IMDS, resolver and time sync over IPv6
}

func isMetadata(addr netip.Addr) bool {
	if _, ok := metadataAddrs[addr]; ok {
		return true
	}
	for _, p := range metadataNets {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

var (
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local     = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour      = netip.MustParsePrefix("2002::/16")
	teredo         = netip.MustParsePrefix("2001::/32")
	globalUnicast6 = netip.MustParsePrefix("2000::/3")
	broadcast4     = netip.MustParseAddr("255.255.255.255")
)

// CheckAddr reports whether addr may be a measurement destination. It returns
// Allowed or the reason the address is refused.
//
// The check is deliberately strict: IPv4-mapped, IPv4-compatible, NAT64, 6to4
// and Teredo addresses are refused, and where they embed an IPv4 address the
// reason of that address is reported, so none of them can be used to smuggle
// a private IPv4 destination past the policy.
func CheckAddr(addr netip.Addr) Reason {
	if !addr.IsValid() {
		return ReasonInvalid
	}
	if addr.Zone() != "" {
		return ReasonLinkLocal // scoped addresses are never global
	}
	if addr.Is4In6() {
		return CheckAddr(addr.Unmap())
	}
	if isMetadata(addr) {
		return ReasonMetadata
	}
	if addr.Is4() {
		if addr == broadcast4 {
			return ReasonBroadcast
		}
		for _, r := range v4Rules {
			if r.prefix.Contains(addr) {
				return r.reason
			}
		}
		return Allowed
	}

	// IPv6.
	b := addr.As16()
	if nat64WellKnown.Contains(addr) || nat64Local.Contains(addr) {
		// A NAT64 gateway would translate this to the embedded IPv4 address.
		if r := CheckAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})); r != Allowed {
			return r
		}
		// Even with a public embedded address NAT64 is refused: the result
		// would describe the translator, not the target.
		return ReasonEmbedded
	}
	if !globalUnicast6.Contains(addr) {
		switch {
		case addr.IsUnspecified():
			return ReasonUnspec
		case addr.IsLoopback():
			return ReasonLoopback
		case addr.IsLinkLocalUnicast():
			return ReasonLinkLocal
		case addr.IsMulticast():
			return ReasonMulticast
		case b[0]&0xfe == 0xfc:
			return ReasonULA
		case isV4Compatible(b):
			return ReasonEmbedded
		default:
			return ReasonReserved
		}
	}
	if sixToFour.Contains(addr) {
		if r := CheckAddr(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})); r != Allowed {
			return r
		}
		return ReasonEmbedded
	}
	if teredo.Contains(addr) {
		return ReasonEmbedded
	}
	for _, r := range v6Rules {
		if r.prefix.Contains(addr) {
			return r.reason
		}
	}
	return Allowed
}

// isV4Compatible reports the deprecated ::a.b.c.d form (RFC 4291, 2.5.5.1).
func isV4Compatible(b [16]byte) bool {
	for i := 0; i < 12; i++ {
		if b[i] != 0 {
			return false
		}
	}
	return true
}

// CheckAddrPort validates an address and returns a *BlockedError if refused.
func CheckAddrPort(ap netip.AddrPort) error {
	if r := CheckAddr(ap.Addr()); r != Allowed {
		return &BlockedError{Addr: ap.String(), Reason: r}
	}
	return nil
}

// exemptible reports whether an operator exemption may unblock an address
// that was refused for the given reason. Cloud metadata endpoints, multicast,
// broadcast and the unspecified address stay blocked whatever the operator
// configured: none of them is a private measurement network, and each is a
// classic abuse target (credential theft, amplification, a connection to
// 0.0.0.0 reaching the host itself). Loopback is the host itself and opens
// only with its own operator switch (Options.AllowLoopback).
func exemptible(reason Reason, allowLoopback bool) bool {
	switch reason {
	case ReasonMetadata, ReasonMulticast, ReasonBroadcast, ReasonInvalid, ReasonUnspec:
		return false
	case ReasonLoopback:
		return allowLoopback
	}
	return true
}
