package localnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/geoip"
)

// DefaultEgressURL is the RIPEstat data call that answers with the address a
// request comes from. RIPEstat is already a source of the server
// (docs/data-sources.md).
const DefaultEgressURL = "https://stat.ripe.net/data/whats-my-ip/data.json"

// EgressConfig configures Egress.
type EgressConfig struct {
	// Fixed is the address set by the operator
	// (NETPULSE_AGENT_INTERNAL_PUBLIC_IP). When valid, nothing is asked.
	Fixed netip.Addr
	// URL of the whats-my-ip data call. Empty: nothing is asked, and without
	// Fixed the address stays unknown (NETPULSE_RIPESTAT_MODE=off).
	URL string
	// SourceApp identifies the installation to RIPE NCC, as in
	// geoip.RIPEstatConfig.
	SourceApp string
	// HTTP is the client for the request. Nil: a client that prefers IPv4,
	// the family the containers of the stack leave the host with.
	HTTP *http.Client

	Refresh  time.Duration // age at which a known address is asked again, default 6 h
	RetryMin time.Duration // wait after the first failure, default 1 min
	RetryMax time.Duration // longest wait between failures, default 30 min
	Timeout  time.Duration // per request, default 5 s

	Now    func() time.Time
	Logger *slog.Logger
}

// Egress knows the public address this host leaves the Internet with. The
// built-in node connects from a private address of the compose network, so
// GeoIP learns nothing from it. Server and node share the host and its
// address translation, so the address the server is seen with is the node's
// as well.
//
// The address is used for location and network of the node only. It is never
// logged and never leaves the server.
type Egress struct {
	cfg EgressConfig

	fetching sync.Mutex // held while a request runs

	mu       sync.Mutex
	addr     netip.Addr
	at       time.Time // when addr was learned
	next     time.Time // earliest next request after a failure
	failures int
}

// NewEgress returns an Egress. It makes no request.
func NewEgress(cfg EgressConfig) *Egress {
	if cfg.Refresh <= 0 {
		cfg.Refresh = 6 * time.Hour
	}
	if cfg.RetryMin <= 0 {
		cfg.RetryMin = time.Minute
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 30 * time.Minute
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Transport: preferIPv4Transport()}
	}
	return &Egress{cfg: cfg}
}

// preferIPv4Transport dials IPv4 first and falls back to any family. The
// compose network has no IPv6 unless the operator configured it, and an
// IPv4 answer keeps the node on its primary address family (nodes.Observe).
func preferIPv4Transport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	d := &net.Dialer{Timeout: 5 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "tcp" {
			if c, err := d.DialContext(ctx, "tcp4", addr); err == nil {
				return c, nil
			}
		}
		return d.DialContext(ctx, network, addr)
	}
	return tr
}

// Addr returns the public address of the host, if known. A missing or old
// address is asked for within ctx; while another request runs, or after a
// failure until the retry time, the last known address is returned at once.
func (e *Egress) Addr(ctx context.Context) (netip.Addr, bool) {
	if e.cfg.Fixed.IsValid() {
		return e.cfg.Fixed, true
	}
	if e.cfg.URL == "" {
		return netip.Addr{}, false
	}
	now := e.cfg.Now()
	e.mu.Lock()
	addr, fresh, due := e.addr, e.addr.IsValid() && now.Sub(e.at) < e.cfg.Refresh, !now.Before(e.next)
	e.mu.Unlock()
	if fresh || !due || !e.fetching.TryLock() {
		return addr, addr.IsValid()
	}
	defer e.fetching.Unlock()

	got, err := e.fetch(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	now = e.cfg.Now()
	if err != nil {
		e.failures++
		wait := e.cfg.RetryMin << min(e.failures-1, 16)
		if wait > e.cfg.RetryMax || wait <= 0 {
			wait = e.cfg.RetryMax
		}
		e.next = now.Add(wait)
		e.cfg.Logger.Warn("public address of this host unknown: the built-in node gets no location until it is known",
			"error", err.Error(), "retry_in", wait.String())
		return e.addr, e.addr.IsValid()
	}
	if e.failures > 0 || !e.addr.IsValid() {
		e.cfg.Logger.Info("public address of this host determined for the built-in node")
	}
	e.addr, e.at, e.next, e.failures = got, now, time.Time{}, 0
	return got, true
}

var errNotPublic = errors.New("the answer is not a public address")

func (e *Egress) fetch(ctx context.Context) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()
	target := e.cfg.URL
	if e.cfg.SourceApp != "" {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + "sourceapp=" + url.QueryEscape(e.cfg.SourceApp)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", geoip.DefaultUserAgent)
	resp, err := e.cfg.HTTP.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return netip.Addr{}, err
	}
	var env struct {
		Status string `json:"status"`
		Data   struct {
			IP string `json:"ip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return netip.Addr{}, fmt.Errorf("decode answer: %w", err)
	}
	if env.Status != "" && env.Status != "ok" {
		return netip.Addr{}, fmt.Errorf("status %q", env.Status)
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(env.Data.IP))
	if err != nil {
		return netip.Addr{}, errNotPublic
	}
	addr = addr.Unmap()
	if !geoip.IsPublic(addr) {
		return netip.Addr{}, errNotPublic
	}
	return addr, nil
}
