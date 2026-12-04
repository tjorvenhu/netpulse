package agentapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5"
)

// Blocklist entries of kind asn name a network, not addresses. The agent's
// guard has no routing table, so the controller writes the prefixes it knows
// for the AS into the plan as CIDR entries: the prefixes of routing_watchlist
// whose expected origins contain the AS, and the prefixes RIS Live showed
// announced by it within the retention of routing_events (ClickHouse, when
// connected). A prefix the AS starts to announce later is covered once the
// controller has seen it and the agent fetched its next plan.
const (
	// maxPrefixesPerASN bounds the expansion of one AS. Larger networks are
	// covered by the controller, which keeps their targets out of the plan,
	// and on the agent only as far as the bound reaches.
	maxPrefixesPerASN = 512
	// maxExpandedPrefixes bounds the expansion of all AS entries of a plan,
	// well below plan.MaxBlocklistEntries of the agent.
	maxExpandedPrefixes = 4096
	asnCacheTTL         = 10 * time.Minute
	asnLookupTimeout    = 3 * time.Second
)

// Shorter prefixes are not taken from routing data: an announcement that
// wide is a mistake or a hijack, and blocking it would silence a large part
// of the Internet.
const (
	minASNPrefixBits4 = 8
	minASNPrefixBits6 = 16
)

type asnCached struct {
	at       time.Time
	prefixes []netip.Prefix
}

// asnExpander turns AS numbers into prefixes. The ClickHouse part is cached,
// because plans are built often and routing data changes slowly.
type asnExpander struct {
	ch     driver.Conn // optional
	logger *slog.Logger

	mu    sync.Mutex
	cache map[int64]asnCached
}

func newASNExpander(ch driver.Conn, logger *slog.Logger) *asnExpander {
	return &asnExpander{ch: ch, logger: logger, cache: map[int64]asnCached{}}
}

func plausibleASNPrefix(p netip.Prefix) bool {
	if !p.IsValid() {
		return false
	}
	if p.Addr().Is4() {
		return p.Bits() >= minASNPrefixBits4
	}
	return p.Bits() >= minASNPrefixBits6
}

// expand returns the prefixes known for each AS, deduplicated, at most
// maxPrefixesPerASN each.
func (x *asnExpander) expand(ctx context.Context, tx pgx.Tx, asns []int64, now time.Time) (map[int64][]netip.Prefix, error) {
	out := make(map[int64][]netip.Prefix, len(asns))
	if len(asns) == 0 {
		return out, nil
	}
	add := func(asn int64, p netip.Prefix) {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
		if !plausibleASNPrefix(p) || len(out[asn]) >= maxPrefixesPerASN || slices.Contains(out[asn], p) {
			return
		}
		out[asn] = append(out[asn], p)
	}
	rows, err := tx.Query(ctx, `
		SELECT o, w.prefix::text FROM routing_watchlist w, unnest(w.expected_origins) AS o
		WHERE o = ANY($1) ORDER BY w.prefix`, asns)
	if err != nil {
		return nil, fmt.Errorf("expand asn blocklist entries: %w", err)
	}
	for rows.Next() {
		var asn int64
		var raw string
		if err := rows.Scan(&asn, &raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("expand asn blocklist entries: %w", err)
		}
		if p, err := netip.ParsePrefix(raw); err == nil {
			add(asn, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("expand asn blocklist entries: %w", err)
	}
	for asn, prefixes := range x.announced(ctx, asns, now) {
		for _, p := range prefixes {
			add(asn, p)
		}
	}
	return out, nil
}

// announced returns the prefixes routing_events saw announced by each AS. A
// failed lookup keeps what the cache had and is logged: the opt-out still
// removes the targets of the AS from the plan.
func (x *asnExpander) announced(ctx context.Context, asns []int64, now time.Time) map[int64][]netip.Prefix {
	if x.ch == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	var stale []uint32
	for _, asn := range asns {
		if c, ok := x.cache[asn]; (!ok || now.Sub(c.at) >= asnCacheTTL) && asn > 0 && asn <= 1<<32-1 {
			stale = append(stale, uint32(asn))
		}
	}
	if len(stale) > 0 {
		fresh, err := x.query(ctx, stale)
		if err != nil {
			x.logger.Warn("prefixes of blocked autonomous systems not refreshed from routing data", "error", err.Error())
		} else {
			for _, asn := range stale {
				x.cache[int64(asn)] = asnCached{at: now, prefixes: fresh[int64(asn)]}
			}
		}
	}
	out := make(map[int64][]netip.Prefix, len(asns))
	for _, asn := range asns {
		out[asn] = x.cache[asn].prefixes
	}
	return out
}

func (x *asnExpander) query(ctx context.Context, asns []uint32) (map[int64][]netip.Prefix, error) {
	ctx, cancel := context.WithTimeout(ctx, asnLookupTimeout)
	defer cancel()
	rows, err := x.ch.Query(ctx, `
		SELECT origin_asn, prefix FROM routing_events
		WHERE has(?, origin_asn) AND type = 'announcement'
		GROUP BY origin_asn, prefix
		ORDER BY origin_asn, max(at) DESC
		LIMIT ? BY origin_asn`, asns, maxPrefixesPerASN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]netip.Prefix{}
	for rows.Next() {
		var asn uint32
		var raw string
		if err := rows.Scan(&asn, &raw); err != nil {
			return nil, err
		}
		if p, err := netip.ParsePrefix(raw); err == nil {
			out[int64(asn)] = append(out[int64(asn)], p)
		}
	}
	return out, rows.Err()
}
