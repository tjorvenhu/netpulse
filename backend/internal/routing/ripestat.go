package routing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ripestat is a small client for the two RIPEstat data calls this package
// uses: network-info (covering announced prefix of an address) and
// looking-glass (current routes of a prefix at the RIS collectors).
//
// It is a polite client: one request at a time, a pause between requests, a
// User-Agent and the sourceapp parameter that RIPEstat asks for
// (https://stat.ripe.net/docs/02.data-api/).
type ripestat struct {
	base      string
	sourceApp string
	userAgent string
	client    *http.Client
	minGap    time.Duration

	mu   sync.Mutex
	last time.Time

	requests atomic.Uint64
	failures atomic.Uint64
}

func newRIPEstat(base, clientID, userAgent string, client *http.Client) *ripestat {
	// sourceapp may only hold letters, digits, hyphens and underscores.
	app := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '-'
	}, clientID)
	return &ripestat{
		base: strings.TrimRight(base, "/"), sourceApp: app, userAgent: userAgent,
		client: client, minGap: 250 * time.Millisecond,
	}
}

type ripestatEnvelope struct {
	Status   string          `json:"status"`
	Messages json.RawMessage `json:"messages"`
	Data     json.RawMessage `json:"data"`
}

func (r *ripestat) get(ctx context.Context, call string, resource string, out any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if wait := r.minGap - time.Since(r.last); wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	defer func() { r.last = time.Now() }()

	q := url.Values{"resource": {resource}}
	if r.sourceApp != "" {
		q.Set("sourceapp", r.sourceApp)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/data/"+call+"/data.json?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("routing: RIPEstat %s: %w", call, err)
	}
	req.Header.Set("User-Agent", r.userAgent)
	req.Header.Set("Accept", "application/json")
	r.requests.Add(1)
	resp, err := r.client.Do(req)
	if err != nil {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: %w", call, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: %w", call, err)
	}
	if resp.StatusCode != http.StatusOK {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: HTTP %d", call, resp.StatusCode)
	}
	var env ripestatEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: %w", call, err)
	}
	if env.Status != "ok" {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: status %q", call, env.Status)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		r.failures.Add(1)
		return fmt.Errorf("routing: RIPEstat %s: %w", call, err)
	}
	return nil
}

// NetworkInfo returns the most specific announced prefix that covers ip and
// the ASNs that originate it. A zero prefix without an error means that the
// address is not announced.
func (r *ripestat) NetworkInfo(ctx context.Context, ip netip.Addr) (netip.Prefix, []uint32, error) {
	var data struct {
		ASNs   []string `json:"asns"`
		Prefix string   `json:"prefix"`
	}
	if err := r.get(ctx, "network-info", ip.String(), &data); err != nil {
		return netip.Prefix{}, nil, err
	}
	return parseNetworkInfo(data.Prefix, data.ASNs)
}

func parseNetworkInfo(prefix string, asns []string) (netip.Prefix, []uint32, error) {
	if prefix == "" {
		return netip.Prefix{}, nil, nil
	}
	p, err := parsePrefix(prefix)
	if err != nil {
		return netip.Prefix{}, nil, fmt.Errorf("routing: RIPEstat network-info: prefix %q: %w", prefix, err)
	}
	var out []uint32
	for _, a := range asns {
		n, err := strconv.ParseUint(strings.TrimSpace(a), 10, 32)
		if err != nil {
			continue
		}
		out = append(out, uint32(n))
	}
	return p, out, nil
}

type lookingGlassData struct {
	RRCs []struct {
		RRC   string `json:"rrc"`
		Peers []struct {
			ASNOrigin string `json:"asn_origin"`
			ASPath    string `json:"as_path"`
			Peer      string `json:"peer"`
			Prefix    string `json:"prefix"`
		} `json:"peers"`
	} `json:"rrcs"`
}

// LookingGlass returns the routes that the peers of all RIS collectors
// currently hold for prefix and its more specifics, as RIPEstat reports them.
func (r *ripestat) LookingGlass(ctx context.Context, prefix netip.Prefix) ([]SeedRoute, error) {
	var data lookingGlassData
	if err := r.get(ctx, "looking-glass", prefix.String(), &data); err != nil {
		return nil, err
	}
	return parseLookingGlass(&data), nil
}

// parseLookingGlass converts the response. Entries that cannot be read are
// skipped. The peer AS is the first AS of the path; for a route server that
// does not add itself to the path this is the AS behind it, which is the
// network whose perspective the route represents.
func parseLookingGlass(data *lookingGlassData) []SeedRoute {
	var out []SeedRoute
	for _, rrc := range data.RRCs {
		collector := strings.ToLower(strings.TrimSpace(rrc.RRC))
		if collector == "" {
			continue
		}
		for _, p := range rrc.Peers {
			prefix, err := parsePrefix(p.Prefix)
			if err != nil {
				continue
			}
			peer, err := netip.ParseAddr(p.Peer)
			if err != nil {
				continue
			}
			var path []uint32
			bad := false
			for _, f := range strings.Fields(p.ASPath) {
				n, err := strconv.ParseUint(strings.Trim(f, "{}[],"), 10, 32)
				if err != nil {
					bad = true
					break
				}
				path = append(path, uint32(n))
			}
			if bad || len(path) == 0 {
				continue
			}
			origin, err := strconv.ParseUint(strings.TrimSpace(p.ASNOrigin), 10, 32)
			if err != nil {
				// An origin that is not a single AS (an AS_SET) is not
				// compared by the detectors.
				continue
			}
			out = append(out, SeedRoute{
				Prefix: prefix, Collector: collector, PeerIP: peer.Unmap(),
				PeerASN: path[0], OriginASN: uint32(origin), Path: path,
			})
		}
	}
	return out
}
