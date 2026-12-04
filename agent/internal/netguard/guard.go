package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// LookupFunc resolves a hostname. network is "ip", "ip4" or "ip6".
type LookupFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// Options configures a Guard.
type Options struct {
	// AllowPrivate lists prefixes that are exempt from the address policy.
	// It can only be set by the operator in the local agent configuration,
	// never by the controller. It exists for private measurement networks
	// and for tests against local infrastructure. Any entry is reported to
	// the controller so the node can be kept out of public data.
	//
	// An exemption never unblocks cloud metadata endpoints, multicast,
	// broadcast or unspecified addresses, and it never overrides the
	// blocklist. Loopback needs AllowLoopback in addition.
	AllowPrivate []netip.Prefix
	// AllowLoopback lets an AllowPrivate entry open loopback addresses (the
	// host itself). It is a separate operator switch, so that exempting a
	// private network never opens services that listen on the host only.
	AllowLoopback bool
	// TestAnchorAnyPort lets anchor targets use any port, as a seam for
	// tests whose servers listen on random ports. Ordinary targets keep
	// the closed port lists. The agent configuration cannot set it.
	TestAnchorAnyPort bool
	// Resolver is used for hostname lookups. nil selects the system resolver.
	Resolver *net.Resolver
	// Lookup, if set, replaces Resolver in Resolve. Dialer still uses
	// Resolver when a caller dials by name.
	Lookup LookupFunc
}

// MaxResolvedAddrs bounds the addresses Resolve returns for one name.
const MaxResolvedAddrs = 16

// Guard enforces the destination policy for one agent process. It is safe for
// concurrent use.
type Guard struct {
	allow         []netip.Prefix
	allowLoopback bool
	anchorAnyPort bool
	resolver      *net.Resolver
	lookup        LookupFunc

	mu         sync.RWMutex
	blockNets  []netip.Prefix
	blockHosts map[string]struct{}
	blockSufx  []string
}

// New returns a Guard. Invalid exemption prefixes are dropped; use
// ParseAllowPrivate to reject them with an error when reading configuration.
func New(opts Options) *Guard {
	r := opts.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	allow := make([]netip.Prefix, 0, len(opts.AllowPrivate))
	for _, p := range opts.AllowPrivate {
		if p, ok := normalizePrefix(p); ok {
			allow = append(allow, p)
		}
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = r.LookupNetIP
	}
	return &Guard{
		allow: allow, allowLoopback: opts.AllowLoopback, anchorAnyPort: opts.TestAnchorAnyPort,
		resolver: r, lookup: lookup, blockHosts: map[string]struct{}{},
	}
}

// normalizePrefix masks a prefix and rewrites an IPv4-mapped IPv6 prefix as
// the IPv4 prefix it means, because addresses are compared in unmapped form.
func normalizePrefix(p netip.Prefix) (netip.Prefix, bool) {
	if !p.IsValid() {
		return netip.Prefix{}, false
	}
	a := p.Addr().WithZone("")
	bits := p.Bits()
	if a.Is4In6() {
		if bits < 96 {
			return netip.Prefix{}, false
		}
		a, bits = a.Unmap(), bits-96
	}
	return netip.PrefixFrom(a, bits).Masked(), true
}

// ParseAllowPrivate parses a comma or space separated list of CIDRs for
// Options.AllowPrivate. It refuses prefixes so short that they would exempt
// whole address families (shorter than /8 for IPv4, /7 for IPv6).
func ParseAllowPrivate(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil || a.Zone() != "" {
				return nil, fmt.Errorf("netguard: invalid CIDR %q", f)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p, ok := normalizePrefix(p)
		if !ok {
			return nil, fmt.Errorf("netguard: invalid CIDR %q", f)
		}
		minBits := 8
		if p.Addr().Is6() {
			minBits = 7
		}
		if p.Bits() < minBits {
			return nil, fmt.Errorf("netguard: CIDR %q is too wide for an exemption (minimum /%d)", f, minBits)
		}
		out = append(out, p)
	}
	return out, nil
}

// SetBlocklist replaces the dynamic blocklist delivered with a plan. Entries
// are CIDRs, IP literals, exact hostnames, or domain suffixes written as
// ".example.org" or "*.example.org". Invalid entries are ignored; use
// LoadBlocklist to learn about them.
func (g *Guard) SetBlocklist(entries []string) {
	g.LoadBlocklist(entries)
}

// ReplaceBlocklist replaces the dynamic blocklist like SetBlocklist and
// returns the entries it could not interpret, so the caller can log them. A
// blocklist entry that is silently dropped is a destination that stays
// reachable.
func (g *Guard) ReplaceBlocklist(entries []string) (invalid []string) {
	return g.LoadBlocklist(entries).Invalid
}

// BlocklistResult describes the entries of a blocklist the Guard does not
// enforce.
type BlocklistResult struct {
	// Invalid entries could not be interpreted at all.
	Invalid []string
	// Unsupported entries are well formed but of a kind the agent cannot
	// enforce: autonomous system numbers ("AS64500", "asn:64500"). The agent
	// does not know which AS an address belongs to. The controller keeps
	// targets of a blocked AS out of the plan; for the agent such an entry
	// blocks nothing and opens nothing.
	Unsupported []string
}

// LoadBlocklist replaces the dynamic blocklist and reports the entries it
// does not enforce. The other entries take effect whatever the rest of the
// list contains.
func (g *Guard) LoadBlocklist(entries []string) BlocklistResult {
	var res BlocklistResult
	nets := make([]netip.Prefix, 0, len(entries))
	hosts := make(map[string]struct{}, len(entries))
	var sufx []string
	for _, raw := range entries {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		if isASNEntry(e) {
			res.Unsupported = append(res.Unsupported, raw)
			continue
		}
		if p, err := netip.ParsePrefix(e); err == nil {
			if p, ok := normalizePrefix(p); ok {
				nets = append(nets, p)
			} else {
				res.Invalid = append(res.Invalid, raw)
			}
			continue
		}
		if a, err := netip.ParseAddr(strings.Trim(e, "[]")); err == nil {
			a = a.WithZone("").Unmap()
			nets = append(nets, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		suffix := false
		switch {
		case strings.HasPrefix(e, "*."):
			e, suffix = e[2:], true
		case strings.HasPrefix(e, "."):
			e, suffix = e[1:], true
		}
		e = strings.TrimSuffix(e, ".")
		if !validHostnameSyntax(e) {
			res.Invalid = append(res.Invalid, raw)
			continue
		}
		if suffix {
			sufx = append(sufx, "."+e)
		} else {
			hosts[e] = struct{}{}
		}
	}
	g.mu.Lock()
	g.blockNets, g.blockHosts, g.blockSufx = nets, hosts, sufx
	g.mu.Unlock()
	return res
}

// isASNEntry recognizes the spellings of an autonomous system number in a
// blocklist: "as64500", "asn64500", "asn:64500", "asn:as64500" (lower case,
// trimmed). The number itself is not interpreted, so an absurd value cannot
// fail anything.
func isASNEntry(e string) bool {
	switch {
	case strings.HasPrefix(e, "asn:"):
		e = strings.TrimPrefix(strings.TrimSpace(e[4:]), "as")
	case strings.HasPrefix(e, "asn"):
		e = e[3:]
	case strings.HasPrefix(e, "as"):
		e = e[2:]
	default:
		return false
	}
	if e == "" {
		return false
	}
	for i := 0; i < len(e); i++ {
		if e[i] < '0' || e[i] > '9' {
			return false
		}
	}
	return true
}

// PolicyOverrides reports the operator exemptions in effect, for the
// heartbeat. Empty in normal operation.
func (g *Guard) PolicyOverrides() []string {
	out := make([]string, len(g.allow))
	for i, p := range g.allow {
		out[i] = p.String()
	}
	return out
}

// Names that never denote a public measurement target (RFC 6761, RFC 6762,
// RFC 8375, RFC 9476, ICANN's reserved .internal, and suffixes that are in
// common use on private networks).
var specialUseSuffixes = []string{
	"localhost", "local", "localdomain", "internal", "intranet", "private",
	"lan", "home", "corp", "home.arpa", "test", "invalid", "example", "onion", "alt",
}

// validHostnameSyntax reports whether h (lower case, no trailing dot) is a
// syntactically valid DNS hostname: at most 253 bytes, labels of 1 to 63
// letters, digits, hyphens or underscores that do not start or end with a
// hyphen. Anything else (spaces, control characters, '%', '/', '@', ':',
// non-ASCII) is refused, so nothing but a plain name ever reaches a resolver.
func validHostnameSyntax(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

// ValidHostname reports whether h is a syntactically valid DNS hostname. Case
// and one trailing dot are ignored. It says nothing about policy: use
// CheckHost for that. Modules use it for names that are sent but not
// resolved, such as a TLS server name.
func ValidHostname(h string) bool {
	return asciiOnly(h) && validHostnameSyntax(strings.TrimSuffix(strings.ToLower(h), "."))
}

// asciiOnly reports whether s has no byte above 0x7f. It runs before
// strings.ToLower, which folds a few non-ASCII letters into ASCII ones (the
// Kelvin sign U+212A becomes "k"), so that such a name cannot pass as the
// ASCII name and then be sent as it was written.
func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// endsInNumber reports whether the last label of h looks like a number to a
// lax IPv4 parser: all digits, or "0x" followed by hex digits. Such names
// ("2130706433", "127.1", "0x7f.0.0.1", "0177.0.0.1") are IPv4 addresses for
// inet_aton and therefore for getaddrinfo on several platforms, while a real
// top-level domain is never numeric. The rule is the "ends in a number" check
// of the WHATWG URL standard.
func endsInNumber(h string) bool {
	last := h
	if i := strings.LastIndexByte(h, '.'); i >= 0 {
		last = h[i+1:]
	}
	if last == "" {
		return false
	}
	digits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			digits = false
			break
		}
	}
	if digits {
		return true
	}
	if strings.HasPrefix(last, "0x") {
		for i := 2; i < len(last); i++ {
			c := last[i]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
		return true
	}
	return false
}

// normalizeHost splits a target host into an IP literal or a normalized
// hostname. Exactly one of the results is set when err is nil.
func normalizeHost(host string) (name string, addr netip.Addr, err error) {
	blocked := func(r Reason) (string, netip.Addr, error) {
		return "", netip.Addr{}, &BlockedError{Addr: host, Reason: r}
	}
	h := host
	if len(h) >= 2 && h[0] == '[' && h[len(h)-1] == ']' {
		a, perr := netip.ParseAddr(h[1 : len(h)-1])
		if perr != nil || !a.Is6() {
			return blocked(ReasonHostname)
		}
		return "", a, nil
	}
	if a, perr := netip.ParseAddr(h); perr == nil {
		return "", a, nil
	}
	if !asciiOnly(h) {
		return blocked(ReasonHostname)
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if a, perr := netip.ParseAddr(h); perr == nil {
		return "", a, nil // "192.0.2.1." is the literal, not a name
	}
	if !validHostnameSyntax(h) || endsInNumber(h) || !strings.Contains(h, ".") {
		return blocked(ReasonHostname)
	}
	for _, s := range specialUseSuffixes {
		if h == s || strings.HasSuffix(h, "."+s) {
			return blocked(ReasonHostname)
		}
	}
	return h, netip.Addr{}, nil
}

// CheckHost refuses blocked hostnames and names that must never be measured
// regardless of what they resolve to: single-label names, special-use
// domains, names that a lax parser would read as an IPv4 address, and
// anything that is not a plain DNS name. IP literals pass here and are judged
// by CheckAddr.
func (g *Guard) CheckHost(host string) error {
	name, _, err := normalizeHost(host)
	if err != nil {
		return err
	}
	if name == "" {
		return nil // literal
	}
	if g.blockedName(name) {
		return &BlockedError{Addr: host, Reason: ReasonBlocklist}
	}
	return nil
}

// CheckName refuses a DNS name that the plan blocklist names, exactly or
// below a blocked suffix. It is for names that are not destinations, such as
// the query name of a DNS measurement: a resolver asked for a blocked name
// sends traffic to the name servers of whoever asked not to be measured.
// The rules of CheckHost for destinations (single labels, special-use
// domains) do not apply here.
func (g *Guard) CheckName(name string) error {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if n != "" && g.blockedName(n) {
		return &BlockedError{Addr: name, Reason: ReasonBlocklist}
	}
	return nil
}

// blockedName reports whether a lower-case name without trailing dot is on
// the blocklist.
func (g *Guard) blockedName(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if _, ok := g.blockHosts[name]; ok {
		return true
	}
	for _, s := range g.blockSufx {
		if strings.HasSuffix(name, s) || name == s[1:] {
			return true
		}
	}
	return false
}

// DisclosedClass tells whether an address the agent saw (a traceroute hop,
// not a destination) may be reported. It returns Allowed for a global
// address and for one inside the operator's exemptions, and otherwise the
// class of the address, such as ReasonPrivate. The blocklist plays no part:
// it says where not to send, not what may be reported.
func (g *Guard) DisclosedClass(addr netip.Addr) Reason {
	addr = addr.Unmap()
	r := CheckAddr(addr)
	if r == Allowed || !exemptible(r, g.allowLoopback) {
		return r
	}
	for _, p := range g.allow {
		if p.Contains(addr) {
			return Allowed
		}
	}
	return r
}

// CheckAddr applies the static address policy, the operator exemptions and
// the dynamic blocklist. The blocklist always wins, also over exemptions.
func (g *Guard) CheckAddr(addr netip.Addr) error {
	addr = addr.Unmap()
	g.mu.RLock()
	for _, p := range g.blockNets {
		if p.Contains(addr) {
			g.mu.RUnlock()
			return &BlockedError{Addr: addr.String(), Reason: ReasonBlocklist}
		}
	}
	g.mu.RUnlock()
	if r := CheckAddr(addr); r != Allowed {
		if exemptible(r, g.allowLoopback) {
			for _, p := range g.allow {
				if p.Contains(addr) {
					return nil
				}
			}
		}
		return &BlockedError{Addr: addr.String(), Reason: r}
	}
	return nil
}

// anchorPorts are the ports an anchor target may use beyond
// protocol.AllowedPorts. The anchor flag comes from the controller, so it
// must not unlock arbitrary ports: a hostile controller could mark any host as
// an anchor. The list is fixed in the agent. Throughput has no port on
// ordinary targets at all; on an anchor it may use HTTPS.
var anchorPorts = map[protocol.MeasurementType][]int{
	protocol.TypeThroughput: {protocol.ThroughputPort},
}

// AnchorPorts returns the ports an anchor target may use for a measurement
// type in addition to protocol.AllowedPorts.
func AnchorPorts(t protocol.MeasurementType) []int {
	return slices.Clone(anchorPorts[t])
}

// PortAllowed reports whether port is on the closed list of a measurement
// type. Anchors (NetPulse-operated endpoints) may also use the few ports of
// AnchorPorts, never any port.
func PortAllowed(t protocol.MeasurementType, port int, anchor bool) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	return slices.Contains(protocol.AllowedPorts[t], port) || (anchor && slices.Contains(anchorPorts[t], port))
}

// PortPlausible is the port check of a module's Validate, which runs without
// a Guard: an ordinary target must use a port of the closed list, an anchor a
// port in range. The anchor port list is enforced by Guard.CheckPort and the
// dialer of DialerFor at run time, so an anchor on another port is refused
// with blocked_by_policy before any packet leaves.
func PortPlausible(t protocol.MeasurementType, port int, anchor bool) bool {
	if anchor {
		return port > 0 && port <= 65535
	}
	return PortAllowed(t, port, false)
}

// CheckPort enforces the closed port list of a measurement type, see
// PortAllowed.
func (g *Guard) CheckPort(t protocol.MeasurementType, port int, anchor bool) error {
	if anchor && g.anchorAnyPort && port > 0 && port <= 65535 {
		return nil
	}
	if !PortAllowed(t, port, anchor) {
		return &BlockedError{Addr: fmt.Sprintf("port %d", port), Reason: ReasonPort}
	}
	return nil
}

// ErrNoAddress is returned by Resolve when the name has no address of the
// requested family.
var ErrNoAddress = errors.New("netguard: no address for the requested family")

// Resolve looks up host and returns only addresses that pass the policy, in
// resolver order, without duplicates and at most MaxResolvedAddrs of them.
// ipVersion is 4, 6 or 0 for both. If the name resolves but every address is
// refused, the error is a *BlockedError: a public name that points into
// private space is a rebinding attempt or a misconfiguration and must not be
// measured.
//
// Callers must connect to one of the returned addresses, not to the name.
// Dialer re-checks at connect time in any case.
func (g *Guard) Resolve(ctx context.Context, host string, ipVersion int) ([]netip.Addr, error) {
	if ipVersion != 0 && ipVersion != 4 && ipVersion != 6 {
		return nil, &BlockedError{Addr: host, Reason: ReasonInvalid}
	}
	if err := g.CheckHost(host); err != nil {
		return nil, err
	}
	name, a, err := normalizeHost(host)
	if err != nil {
		return nil, err
	}
	if name == "" {
		a = a.Unmap()
		if err := g.CheckAddr(a); err != nil {
			return nil, err
		}
		if (ipVersion == 4 && !a.Is4()) || (ipVersion == 6 && !a.Is6()) {
			return nil, ErrNoAddress
		}
		return []netip.Addr{a}, nil
	}
	network := "ip"
	switch ipVersion {
	case 4:
		network = "ip4"
	case 6:
		network = "ip6"
	}
	addrs, err := g.lookup(ctx, network, name)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, min(len(addrs), MaxResolvedAddrs))
	var blocked error
	for _, a := range addrs {
		a = a.Unmap()
		if err := g.CheckAddr(a); err != nil {
			blocked = err
			continue
		}
		// A resolver that ignores the requested family must not widen it.
		if (ipVersion == 4 && !a.Is4()) || (ipVersion == 6 && !a.Is6()) {
			continue
		}
		if len(out) < MaxResolvedAddrs && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		if blocked != nil {
			return nil, blocked
		}
		return nil, ErrNoAddress
	}
	return out, nil
}

// Dialer returns a net.Dialer whose Control hook validates the address the
// socket is about to connect to. The hook runs after any name resolution, so
// it also covers callers that dial by name, and it closes the gap between
// "validated" and "connected" that DNS rebinding relies on.
//
// The hook does not know the measurement type, so it cannot check the port.
// Prefer DialerFor, which does.
func (g *Guard) Dialer(timeout time.Duration) *net.Dialer {
	return g.dialer(timeout, nil)
}

// DialerFor returns a Dialer that additionally enforces the port list of a
// measurement type at connect time. A redirect or a rebinding answer can
// therefore change neither the address nor the port to something the policy
// refuses.
func (g *Guard) DialerFor(t protocol.MeasurementType, anchor bool, timeout time.Duration) *net.Dialer {
	return g.dialer(timeout, func(port int) error { return g.CheckPort(t, port, anchor) })
}

func (g *Guard) dialer(timeout time.Duration, checkPort func(int) error) *net.Dialer {
	return &net.Dialer{
		Timeout:   timeout,
		KeepAlive: -1,
		Resolver:  g.resolver,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return &BlockedError{Addr: address, Reason: ReasonInvalid}
			}
			if err := g.CheckAddr(ap.Addr()); err != nil {
				return err
			}
			if checkPort != nil {
				return checkPort(int(ap.Port()))
			}
			return nil
		},
	}
}

// DialContext dials through Dialer with the context's deadline.
func (g *Guard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return g.Dialer(0).DialContext(ctx, network, address)
}

// IsBlocked reports whether err is, or wraps, a policy refusal.
func IsBlocked(err error) bool {
	var b *BlockedError
	return errors.As(err, &b)
}

// ReasonOf returns the reason of a policy refusal, or Allowed if err is not
// one.
func ReasonOf(err error) Reason {
	var b *BlockedError
	if errors.As(err, &b) {
		return b.Reason
	}
	return Allowed
}
