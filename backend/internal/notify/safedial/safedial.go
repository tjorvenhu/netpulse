// Package safedial guards outbound HTTP requests to URLs that a user or an
// external data set supplied (webhooks, status page addresses). The address is
// checked at connect time, on the socket that is about to be used, so a DNS
// answer that changes between validation and connect (rebinding) is refused.
package safedial

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrBlockedAddress is wrapped by every refusal that concerns an address.
var ErrBlockedAddress = errors.New("safedial: address not allowed")

// ErrBlockedURL is wrapped by every refusal that concerns the URL itself.
var ErrBlockedURL = errors.New("safedial: url not allowed")

// Policy describes what an outbound connection may reach.
type Policy struct {
	AllowHTTP    bool     // development only: permit http://
	AllowPrivate bool     // development and tests only: skip the address checks
	AllowedHosts []string // exact hostnames or ".example.org" suffixes; empty: any public host
	// Lookup resolves a hostname. Nil uses the system resolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// blocked lists every special-purpose block (IANA IPv4 and IPv6 special
// registries, checked 2026-12-03) plus multicast and reserved space.
var blocked = mustPrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24",
	"192.168.0.0/16", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4",
	// Azure wire server: cloud metadata inside public space.
	"168.63.129.16/32",
	"::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64",
	"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fc00::/7", "fe80::/10", "ff00::/8",
)

var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

func mustPrefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// CheckAddr refuses private, loopback, link-local, CGNAT, cloud metadata, multicast,
// documentation and every other special-purpose address. IPv4-mapped IPv6
// addresses are unmapped first.
func CheckAddr(ip netip.Addr) error {
	if !ip.IsValid() {
		return fmt.Errorf("%w: invalid address", ErrBlockedAddress)
	}
	ip = ip.Unmap().WithZone("")
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return fmt.Errorf("%w: %s is not a public address", ErrBlockedAddress, ip)
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return fmt.Errorf("%w: %s is in special-purpose block %s", ErrBlockedAddress, ip, p)
		}
	}
	if ip.Is6() && !globalUnicastV6.Contains(ip) {
		return fmt.Errorf("%w: %s is outside global unicast space", ErrBlockedAddress, ip)
	}
	return nil
}

func (p Policy) hostAllowed(host string) bool {
	if len(p.AllowedHosts) == 0 {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range p.AllowedHosts {
		a = strings.ToLower(a)
		if strings.HasPrefix(a, ".") {
			if strings.HasSuffix(host, a) {
				return true
			}
		} else if host == a {
			return true
		}
	}
	return false
}

// CheckURL validates scheme, host and port. IP literals are checked with
// CheckAddr. It does not resolve names: see Resolve and the dialer.
func (p Policy) CheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: cannot parse", ErrBlockedURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !p.AllowHTTP {
			return nil, fmt.Errorf("%w: only https is allowed", ErrBlockedURL)
		}
	default:
		return nil, fmt.Errorf("%w: scheme %q", ErrBlockedURL, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: credentials in the url", ErrBlockedURL)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: no host", ErrBlockedURL)
	}
	if port := u.Port(); port != "" {
		if n, err := net.LookupPort("tcp", port); err != nil || n <= 0 {
			return nil, fmt.Errorf("%w: port %q", ErrBlockedURL, port)
		}
	}
	if !p.hostAllowed(host) {
		return nil, fmt.Errorf("%w: host %q is not on the allow list", ErrBlockedURL, host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !p.AllowPrivate {
			if err := CheckAddr(ip); err != nil {
				return nil, err
			}
		}
	} else if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		if !p.AllowPrivate {
			return nil, fmt.Errorf("%w: localhost", ErrBlockedAddress)
		}
	}
	return u, nil
}

func (p Policy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, nil
	}
	if p.Lookup != nil {
		return p.Lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// Resolve looks the host up and returns the addresses that may be reached. It
// fails when the name resolves to nothing but refused addresses.
func (p Policy) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	addrs, err := p.lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("safedial: resolve %s: %w", host, err)
	}
	if p.AllowPrivate {
		return addrs, nil
	}
	var ok []netip.Addr
	var last error
	for _, a := range addrs {
		if err := CheckAddr(a); err != nil {
			last = err
			continue
		}
		ok = append(ok, a.Unmap())
	}
	if len(ok) == 0 {
		if last == nil {
			last = fmt.Errorf("%w: %s has no address", ErrBlockedAddress, host)
		}
		return nil, last
	}
	return ok, nil
}

// Control is a net.Dialer.Control hook. It sees the literal address of the
// socket and is therefore the authoritative check.
func (p Policy) Control(network, address string, _ syscall.RawConn) error {
	if p.AllowPrivate {
		return nil
	}
	if !strings.HasPrefix(network, "tcp") {
		return fmt.Errorf("%w: network %s", ErrBlockedAddress, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
	}
	if ap.Port() == 0 {
		return fmt.Errorf("%w: port 0", ErrBlockedAddress)
	}
	return CheckAddr(ap.Addr())
}

// Dialer returns a net.Dialer with Control installed.
func (p Policy) Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: p.Control}
}

// DialContext resolves the host itself, keeps only permitted addresses and
// connects to those literals through the guarded dialer.
func (p Policy) DialContext(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := p.Dialer(timeout)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("safedial: %w", err)
		}
		addrs, err := p.Resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		var last error
		for _, a := range addrs {
			c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(a.String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}

// Transport returns an http.Transport that ignores proxy settings from the
// environment and dials through the policy.
func (p Policy) Transport(timeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            p.DialContext(timeout),
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           8,
		IdleConnTimeout:        30 * time.Second,
		ForceAttemptHTTP2:      true,
	}
}

// NewClient returns an http.Client for webhook delivery: guarded dialer, no
// redirects followed, the given overall timeout.
func NewClient(p Policy, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport:     p.Transport(timeout),
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Drain reads at most limit bytes of the body, discards them and closes it.
func Drain(body io.ReadCloser, limit int64) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, limit))
	_ = body.Close()
}
