package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Options configures a Guard.
type Options struct {
	// AllowPrivate lists prefixes that are exempt from the address policy.
	// It can only be set by the operator in the local agent configuration,
	// never by the controller. It exists for private measurement networks
	// and for tests against local infrastructure. Any entry is reported to
	// the controller so the node can be kept out of public data.
	AllowPrivate []netip.Prefix
	// Resolver is used for hostname lookups. nil selects the system resolver.
	Resolver *net.Resolver
}

// Guard enforces the destination policy for one agent process. It is safe for
// concurrent use.
type Guard struct {
	allow    []netip.Prefix
	resolver *net.Resolver

	mu         sync.RWMutex
	blockNets  []netip.Prefix
	blockHosts map[string]struct{}
	blockSufx  []string
}

// New returns a Guard.
func New(opts Options) *Guard {
	r := opts.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	return &Guard{allow: slices.Clone(opts.AllowPrivate), resolver: r, blockHosts: map[string]struct{}{}}
}

// SetBlocklist replaces the dynamic blocklist delivered with a plan. Entries
// are CIDRs, IP literals, exact hostnames, or domain suffixes written as
// ".example.org". Invalid entries are ignored.
func (g *Guard) SetBlocklist(entries []string) {
	nets := make([]netip.Prefix, 0, len(entries))
	hosts := make(map[string]struct{}, len(entries))
	var sufx []string
	for _, e := range entries {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if p, err := netip.ParsePrefix(e); err == nil {
			nets = append(nets, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(e); err == nil {
			nets = append(nets, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		if strings.HasPrefix(e, ".") {
			sufx = append(sufx, e)
			continue
		}
		hosts[strings.TrimSuffix(e, ".")] = struct{}{}
	}
	g.mu.Lock()
	g.blockNets, g.blockHosts, g.blockSufx = nets, hosts, sufx
	g.mu.Unlock()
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

// CheckHost refuses blocked hostnames and names that must never be measured
// regardless of what they resolve to.
func (g *Guard) CheckHost(host string) error {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return &BlockedError{Addr: host, Reason: ReasonHostname}
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return nil // literals are judged by CheckAddr
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".lan") || strings.HasSuffix(h, ".home.arpa") ||
		!strings.Contains(h, ".") {
		return &BlockedError{Addr: host, Reason: ReasonHostname}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if _, ok := g.blockHosts[h]; ok {
		return &BlockedError{Addr: host, Reason: ReasonBlocklist}
	}
	for _, s := range g.blockSufx {
		if strings.HasSuffix(h, s) || h == s[1:] {
			return &BlockedError{Addr: host, Reason: ReasonBlocklist}
		}
	}
	return nil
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
		for _, p := range g.allow {
			if p.Contains(addr) {
				return nil
			}
		}
		return &BlockedError{Addr: addr.String(), Reason: r}
	}
	return nil
}

// CheckPort enforces the closed port list of a measurement type. Anchors are
// NetPulse-operated endpoints and may use other ports.
func (g *Guard) CheckPort(t protocol.MeasurementType, port int, anchor bool) error {
	if port <= 0 || port > 65535 {
		return &BlockedError{Addr: "port", Reason: ReasonPort}
	}
	if anchor {
		return nil
	}
	if slices.Contains(protocol.AllowedPorts[t], port) {
		return nil
	}
	return &BlockedError{Addr: "port", Reason: ReasonPort}
}

// ErrNoAddress is returned by Resolve when the name has no address of the
// requested family.
var ErrNoAddress = errors.New("netguard: no address for the requested family")

// Resolve looks up host and returns only addresses that pass the policy, in
// resolver order. ipVersion is 4, 6 or 0 for both. If the name resolves but
// every address is refused, the error is a *BlockedError: a public name that
// points into private space is a rebinding attempt or a misconfiguration and
// must not be measured.
//
// Callers must connect to one of the returned addresses, not to the name.
// Dialer re-checks at connect time in any case.
func (g *Guard) Resolve(ctx context.Context, host string, ipVersion int) ([]netip.Addr, error) {
	if err := g.CheckHost(host); err != nil {
		return nil, err
	}
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		a = a.Unmap()
		if (ipVersion == 4 && !a.Is4()) || (ipVersion == 6 && !a.Is6()) {
			return nil, ErrNoAddress
		}
		if err := g.CheckAddr(a); err != nil {
			return nil, err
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
	addrs, err := g.resolver.LookupNetIP(ctx, network, host)
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	var blocked error
	for _, a := range addrs {
		a = a.Unmap()
		if err := g.CheckAddr(a); err != nil {
			blocked = err
			continue
		}
		out = append(out, a)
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
func (g *Guard) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{
		Timeout:   timeout,
		KeepAlive: -1,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return &BlockedError{Addr: address, Reason: ReasonInvalid}
			}
			return g.CheckAddr(ap.Addr())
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
