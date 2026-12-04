package platform

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is the set of networks whose X-Forwarded-For is believed
// (NETPULSE_TRUSTED_PROXIES).
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// ParseTrustedProxies parses a comma separated list of CIDRs or addresses.
func ParseTrustedProxies(s string) (TrustedProxies, error) {
	var t TrustedProxies
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			t.prefixes = append(t.prefixes, netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return TrustedProxies{}, fmt.Errorf("trusted proxy %q is neither a CIDR nor an address", part)
		}
		a = a.Unmap()
		t.prefixes = append(t.prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return t, nil
}

// Contains reports whether addr belongs to a trusted proxy network.
func (t TrustedProxies) Contains(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range t.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Empty reports whether no proxy is trusted.
func (t TrustedProxies) Empty() bool { return len(t.prefixes) == 0 }

// ClientIP returns the public source address of a request. See ClientIPFrom.
func ClientIP(r *http.Request, trusted TrustedProxies) netip.Addr {
	return ClientIPFrom(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), trusted)
}

// ClientIPFrom derives the client address from the direct peer and the
// X-Forwarded-For header lines.
//
// The header is only read when the direct peer is a trusted proxy. The chain
// is then walked from the right (the entry appended by the proxy closest to
// us) and the walk stops at the first hop that is not a trusted proxy: that
// hop is the client. Everything left of it was supplied by the client and is
// ignored, so a forged header never wins. An entry that does not parse ends
// the walk as well, and the last address that could be verified is returned.
// The zero Addr is returned when the peer address itself is unusable.
func ClientIPFrom(remoteAddr string, forwardedFor []string, trusted TrustedProxies) netip.Addr {
	peer, ok := parseHop(remoteAddr)
	if !ok {
		return netip.Addr{}
	}
	if !trusted.Contains(peer) {
		return peer
	}
	client := peer
	hops := strings.Split(strings.Join(forwardedFor, ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := parseHop(hops[i])
		if !ok {
			return client
		}
		client = addr
		if !trusted.Contains(addr) {
			return client
		}
	}
	return client
}

// parseHop accepts "ip", "ip:port" and "[ip6]:port". Zones are dropped.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone(""), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		if a, err := netip.ParseAddr(host); err == nil {
			return a.Unmap().WithZone(""), true
		}
	}
	return netip.Addr{}, false
}

// RateLimitPrefix returns the network an address is counted under for
// per-network limits: /24 for IPv4, /48 for IPv6.
func RateLimitPrefix(addr netip.Addr) netip.Prefix {
	addr = addr.Unmap()
	bits := 48
	if addr.Is4() {
		bits = 24
	}
	p, err := addr.Prefix(bits)
	if err != nil {
		return netip.Prefix{}
	}
	return p
}
