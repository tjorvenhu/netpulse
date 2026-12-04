// Package netpolicy is the controller's copy of the agent's address policy
// (agent/internal/netguard) plus the matching rules of the target blocklist.
//
// The agent enforces its policy on its own at connect time. The controller
// applies the same rules earlier, when a target is registered and whenever it
// is revalidated, so that a target the agents would refuse never reaches a
// plan. The two rule sets must stay identical: netpolicy_test.go compares
// this file with the agent's source and runs a shared vector table.
package netpolicy

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Reason explains why an address or hostname is refused. The values are the
// ones the agent reports.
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
	ReasonHostname  Reason = "hostname_blocked"
)

type rule struct {
	prefix netip.Prefix
	reason Reason
}

func newRule(cidr string, reason Reason) rule { return rule{netip.MustParsePrefix(cidr), reason} }

// Blocked IPv4 space (IANA IPv4 Special-Purpose Address Registry). The
// ranges do not overlap.
var v4Rules = []rule{
	newRule("0.0.0.0/8", ReasonUnspec),
	newRule("10.0.0.0/8", ReasonPrivate),
	newRule("100.64.0.0/10", ReasonCGNAT),
	newRule("127.0.0.0/8", ReasonLoopback),
	newRule("169.254.0.0/16", ReasonLinkLocal),
	newRule("172.16.0.0/12", ReasonPrivate),
	newRule("192.0.0.0/24", ReasonReserved),
	newRule("192.0.2.0/24", ReasonDoc),
	newRule("192.88.99.0/24", ReasonReserved),
	newRule("192.168.0.0/16", ReasonPrivate),
	newRule("198.18.0.0/15", ReasonBenchmark),
	newRule("198.51.100.0/24", ReasonDoc),
	newRule("203.0.113.0/24", ReasonDoc),
	newRule("224.0.0.0/4", ReasonMulticast),
	newRule("240.0.0.0/4", ReasonReserved),
}

// Blocked IPv6 space inside 2000::/3. Everything outside 2000::/3 is refused
// before these rules are looked at; 6to4 and Teredo are handled separately.
var v6Rules = []rule{
	newRule("2001::/23", ReasonReserved),
	newRule("2001:db8::/32", ReasonDoc),
	newRule("3fff::/20", ReasonDoc),
}

// Cloud metadata and platform endpoints, by address and by network.
var metadataAddrs = map[netip.Addr]struct{}{
	netip.MustParseAddr("169.254.169.254"): {},
	netip.MustParseAddr("169.254.170.2"):   {},
	netip.MustParseAddr("169.254.0.23"):    {},
	netip.MustParseAddr("fd00:ec2::254"):   {},
	netip.MustParseAddr("fd20:ce::254"):    {},
	netip.MustParseAddr("168.63.129.16"):   {},
	netip.MustParseAddr("100.100.100.200"): {},
	netip.MustParseAddr("192.0.0.192"):     {},
}

var metadataNets = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.0/24"),
	netip.MustParsePrefix("169.254.170.0/24"),
	netip.MustParsePrefix("fd00:ec2::/64"),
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

// CheckAddr reports whether addr may be a measurement destination. The logic
// follows netguard.CheckAddr line by line.
func CheckAddr(addr netip.Addr) Reason {
	if !addr.IsValid() {
		return ReasonInvalid
	}
	if addr.Zone() != "" {
		return ReasonLinkLocal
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
		for _, rl := range v4Rules {
			if rl.prefix.Contains(addr) {
				return rl.reason
			}
		}
		return Allowed
	}

	b := addr.As16()
	if nat64WellKnown.Contains(addr) || nat64Local.Contains(addr) {
		if rs := CheckAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})); rs != Allowed {
			return rs
		}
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
		if rs := CheckAddr(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})); rs != Allowed {
			return rs
		}
		return ReasonEmbedded
	}
	if teredo.Contains(addr) {
		return ReasonEmbedded
	}
	for _, rl := range v6Rules {
		if rl.prefix.Contains(addr) {
			return rl.reason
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

// Names that never resolve to a public service. A target with such a host is
// refused without a DNS lookup.
var blockedSuffixes = []string{
	"localhost", "local", "localdomain", "internal", "intranet", "lan", "home", "corp", "private",
	"home.arpa", "in-addr.arpa", "ip6.arpa", "onion", "test", "invalid", "example",
}

// CanonicalHost lowercases a hostname and removes one trailing dot. IP
// literals are returned in their canonical text form.
func CanonicalHost(host string) string {
	host = strings.TrimSpace(host)
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// CheckHostname refuses hostnames that cannot name a public endpoint: single
// labels and special-use names. It does not check the syntax (see
// params.ValidHostname) and does not resolve the name.
func CheckHostname(host string) Reason {
	h := CanonicalHost(host)
	if h == "" || !strings.Contains(h, ".") {
		return ReasonHostname
	}
	for _, s := range blockedSuffixes {
		if h == s || strings.HasSuffix(h, "."+s) {
			return ReasonHostname
		}
	}
	return Allowed
}

// ---------------------------------------------------------------------------
// Blocklist
// ---------------------------------------------------------------------------

// Blocklist entry kinds (target_blocklist.kind).
const (
	KindCIDR         = "cidr"
	KindHostname     = "hostname"
	KindDomainSuffix = "domain_suffix"
	KindASN          = "asn"
)

// Entry is one row of target_blocklist.
type Entry struct {
	ID    string
	Kind  string
	Value string
}

// NormalizeEntry validates a blocklist value and returns its canonical form:
// a masked CIDR (a single address becomes /32 or /128), a lowercase hostname
// or suffix without leading or trailing dots, or a decimal AS number.
func NormalizeEntry(kind, value string) (string, error) {
	value = strings.TrimSpace(value)
	switch kind {
	case KindCIDR:
		if p, err := netip.ParsePrefix(value); err == nil {
			// An IPv4-mapped prefix longer than /32 has no IPv4 form: it is
			// refused rather than stored as "invalid Prefix".
			if p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked(); !p.IsValid() {
				return "", fmt.Errorf("%q is not a CIDR or an IP address", value)
			}
			return p.String(), nil
		}
		if a, err := netip.ParseAddr(value); err == nil {
			a = a.Unmap()
			return netip.PrefixFrom(a, a.BitLen()).String(), nil
		}
		return "", fmt.Errorf("%q is not a CIDR or an IP address", value)
	case KindHostname, KindDomainSuffix:
		// Dots are trimmed again after "*.", so that the stored value is
		// already in this form ("*..a.org" is "a.org", not ".a.org").
		v := strings.Trim(strings.TrimPrefix(strings.Trim(strings.ToLower(value), "."), "*."), ".")
		// Whitespace and control characters inside the value are refused:
		// trimmed off by the next normalization, they would turn a stored
		// value into a different one ("..org" into "org").
		if v == "" || strings.ContainsAny(v, " /:@*") || strings.ContainsFunc(v, func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
			return "", fmt.Errorf("%q is not a hostname", value)
		}
		if _, err := netip.ParseAddr(v); err == nil {
			return "", fmt.Errorf("%q is an IP address: use kind cidr", value)
		}
		if kind == KindDomainSuffix && !strings.Contains(v, ".") {
			// A whole top-level domain is almost certainly a typo and would
			// switch off a large part of the registry.
			return "", fmt.Errorf("%q is a top-level domain: a suffix needs at least two labels", value)
		}
		return v, nil
	case KindASN:
		v := strings.TrimPrefix(strings.ToUpper(value), "AS")
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 || n > 4294967295 {
			return "", fmt.Errorf("%q is not an AS number", value)
		}
		return strconv.FormatInt(n, 10), nil
	}
	return "", fmt.Errorf("unknown blocklist kind %q", kind)
}

// Blocklist answers whether a target is covered by any entry.
type Blocklist struct {
	cidrs    []cidrEntry
	hosts    map[string]Entry
	suffixes []Entry
	asns     map[int64]Entry
}

type cidrEntry struct {
	prefix netip.Prefix
	entry  Entry
}

// NewBlocklist builds a matcher. Entries that do not parse are skipped and
// returned, so that one bad row cannot disable the list.
func NewBlocklist(entries []Entry) (*Blocklist, []Entry) {
	b := &Blocklist{hosts: map[string]Entry{}, asns: map[int64]Entry{}}
	var bad []Entry
	for _, e := range entries {
		v, err := NormalizeEntry(e.Kind, e.Value)
		if err != nil {
			bad = append(bad, e)
			continue
		}
		switch e.Kind {
		case KindCIDR:
			b.cidrs = append(b.cidrs, cidrEntry{netip.MustParsePrefix(v), e})
		case KindHostname:
			b.hosts[v] = e
		case KindDomainSuffix:
			e.Value = v
			b.suffixes = append(b.suffixes, e)
		case KindASN:
			n, _ := strconv.ParseInt(v, 10, 64)
			b.asns[n] = e
		}
	}
	sort.Slice(b.suffixes, func(i, j int) bool { return b.suffixes[i].Value < b.suffixes[j].Value })
	return b, bad
}

// Empty reports whether the list has no usable entry.
func (b *Blocklist) Empty() bool {
	return b == nil || len(b.cidrs)+len(b.hosts)+len(b.suffixes)+len(b.asns) == 0
}

// Match reports the first entry that covers a target with the given host and
// AS number (0: unknown). addrs are addresses the host is known to resolve
// to; they are matched against CIDR entries. A hostname target whose
// addresses are not known is not matched by CIDR entries here: the agents
// enforce those at connect time.
func (b *Blocklist) Match(host string, asn int64, addrs ...netip.Addr) (Entry, bool) {
	if b.Empty() {
		return Entry{}, false
	}
	h := CanonicalHost(host)
	if addr, err := netip.ParseAddr(h); err == nil {
		addrs = append([]netip.Addr{addr}, addrs...)
	} else {
		if e, ok := b.hosts[h]; ok {
			return e, true
		}
		for _, e := range b.suffixes {
			if h == e.Value || strings.HasSuffix(h, "."+e.Value) {
				return e, true
			}
		}
	}
	for _, a := range addrs {
		a = a.Unmap()
		for _, c := range b.cidrs {
			if c.prefix.Contains(a) {
				return c.entry, true
			}
		}
	}
	if asn > 0 {
		if e, ok := b.asns[asn]; ok {
			return e, true
		}
	}
	return Entry{}, false
}
