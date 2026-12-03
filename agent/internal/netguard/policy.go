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
	Allowed          Reason = ""
	ReasonInvalid    Reason = "invalid_address"
	ReasonUnspec     Reason = "unspecified"
	ReasonLoopback   Reason = "loopback"
	ReasonPrivate    Reason = "private"
	ReasonLinkLocal  Reason = "link_local"
	ReasonCGNAT      Reason = "cgnat"
	ReasonMulticast  Reason = "multicast"
	ReasonBroadcast  Reason = "broadcast"
	ReasonReserved   Reason = "reserved"
	ReasonDoc        Reason = "documentation"
	ReasonMetadata   Reason = "cloud_metadata"
	ReasonULA        Reason = "unique_local"
	ReasonEmbedded   Reason = "embedded_ipv4_blocked"
	ReasonBenchmark  Reason = "benchmarking"
	ReasonBlocklist  Reason = "blocklist"
	ReasonPort       Reason = "port_not_allowed"
	ReasonHostname   Reason = "hostname_blocked"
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

func mustRules(in map[string]Reason) []rule {
	out := make([]rule, 0, len(in))
	for cidr, r := range in {
		out = append(out, rule{netip.MustParsePrefix(cidr), r})
	}
	return out
}

// Blocked IPv4 space, following the IANA IPv4 Special-Purpose Address
// Registry (RFC 6890 and updates).
var v4Rules = mustRules(map[string]Reason{
	"0.0.0.0/8":          ReasonUnspec,    // "this network"
	"10.0.0.0/8":         ReasonPrivate,   // RFC 1918
	"100.64.0.0/10":      ReasonCGNAT,     // RFC 6598
	"127.0.0.0/8":        ReasonLoopback,  //
	"169.254.0.0/16":     ReasonLinkLocal, // includes 169.254.169.254 metadata
	"172.16.0.0/12":      ReasonPrivate,   // RFC 1918
	"192.0.0.0/24":       ReasonReserved,  // IETF protocol assignments
	"192.0.2.0/24":       ReasonDoc,       // TEST-NET-1
	"192.88.99.0/24":     ReasonReserved,  // deprecated 6to4 relay anycast
	"192.168.0.0/16":     ReasonPrivate,   // RFC 1918
	"198.18.0.0/15":      ReasonBenchmark, // RFC 2544
	"198.51.100.0/24":    ReasonDoc,       // TEST-NET-2
	"203.0.113.0/24":     ReasonDoc,       // TEST-NET-3
	"224.0.0.0/4":        ReasonMulticast, //
	"240.0.0.0/4":        ReasonReserved,  // includes 255.255.255.255
})

// Blocked IPv6 space, following the IANA IPv6 Special-Purpose Address
// Registry. Only 2000::/3 is global unicast, so everything outside it is
// refused first; these rules carve the special ranges out of 2000::/3.
var v6Rules = mustRules(map[string]Reason{
	"2001::/23":      ReasonReserved, // IETF protocol assignments incl. Teredo 2001::/32, ORCHID
	"2001:db8::/32":  ReasonDoc,      //
	"2002::/16":      ReasonEmbedded, // 6to4, checked separately for the embedded IPv4
	"3fff::/20":      ReasonDoc,      // RFC 9637
	"2001:20::/28":   ReasonReserved, // ORCHIDv2
})

// Cloud metadata endpoints that are not covered by the ranges above.
var metadataAddrs = map[netip.Addr]struct{}{
	netip.MustParseAddr("fd00:ec2::254"):   {}, // AWS IMDS over IPv6 (also ULA)
	netip.MustParseAddr("168.63.129.16"):   {}, // Azure wire server
	netip.MustParseAddr("100.100.100.200"): {}, // Alibaba Cloud (also CGNAT)
	netip.MustParseAddr("192.0.0.192"):     {}, // Oracle Cloud (also reserved)
}

var (
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local     = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour      = netip.MustParsePrefix("2002::/16")
	teredo         = netip.MustParsePrefix("2001::/32")
	globalUnicast6 = netip.MustParsePrefix("2000::/3")
)

// CheckAddr reports whether addr may be a measurement destination. It returns
// Allowed or the reason the address is refused.
//
// The check is deliberately strict: IPv4-mapped, IPv4-compatible, NAT64, 6to4
// and Teredo addresses are unwrapped and the embedded IPv4 address is checked
// too, so none of them can be used to smuggle a private IPv4 destination past
// the policy.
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
	if _, ok := metadataAddrs[addr]; ok {
		return ReasonMetadata
	}
	if addr.Is4() {
		for _, r := range v4Rules {
			if r.prefix.Contains(addr) {
				if addr == netip.MustParseAddr("169.254.169.254") {
					return ReasonMetadata
				}
				if addr == netip.MustParseAddr("255.255.255.255") {
					return ReasonBroadcast
				}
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
