package routing

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The watchlist is the table routing_watchlist. Rows with origin 'manual'
// belong to the operators and are only read. Rows with origin 'auto' are
// maintained here from two sources:
//
//   - the networks of the nodes (nodes.prefix_v4, nodes.prefix_v6) with the
//     AS of the node as expected origin;
//   - the announced prefixes that cover the addresses of approved targets,
//     with the ASes that originate them as expected origins. The covering
//     prefix comes from RIPEstat (network-info).

const (
	// Prefixes shorter than these are not watched automatically: a
	// subscription to such a prefix and its more specifics is a large part of
	// the routing table.
	minAutoBits4 = 8
	minAutoBits6 = 16

	prefixCacheTTL = 24 * time.Hour
	// maxSeedsPerRefresh bounds the looking-glass requests of one refresh.
	maxSeedsPerRefresh = 100
	// reseedAfterGap: a stream interruption longer than this voids the state
	// of the watched prefixes; it is seeded again.
	reseedAfterGap = 5 * time.Minute
)

type coveringPrefix struct {
	prefix  netip.Prefix // zero: the address is not announced
	asns    []uint32
	fetched time.Time
}

// watchKeeper holds what the watchlist loop remembers between refreshes. It
// is only used by that loop (and by RefreshWatchlist, which is serialised
// with it).
type watchKeeper struct {
	covering map[netip.Addr]coveringPrefix
	seeded   map[netip.Prefix]bool
	adopted  bool
	orgsAt   time.Time
	settings string // last value of system_settings 'routing.detectors'

	lastRefresh  time.Time
	lastError    string
	lastComplete bool
	autoEntries  int
	lookups      uint64
	seeds        uint64
	seedErrors   uint64
	overLimit    int
}

type autoEntry struct {
	prefix     netip.Prefix
	origins    map[uint32]struct{}
	labels     []string
	entityType string
	entityID   string
}

// isGlobalUnicast reports whether an address can appear in the global
// routing table.
func isGlobalUnicast(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range nonGlobalPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// nonGlobalPrefixes are the special-purpose blocks of the IANA registries
// (RFC 6890 and updates) that netip does not know.
var nonGlobalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
}

func autoPrefixOK(p netip.Prefix) bool {
	if !p.IsValid() || !isGlobalUnicast(p.Addr()) {
		return false
	}
	if p.Addr().Is4() {
		return p.Bits() >= minAutoBits4
	}
	return p.Bits() >= minAutoBits6
}

// collectAutoEntries builds the automatic entries. complete is false if a
// source could not be read or a lookup failed or was postponed; stale rows
// are then kept.
func (s *Service) collectAutoEntries(ctx context.Context) (entries []*autoEntry, complete bool, err error) {
	byPrefix := map[netip.Prefix]*autoEntry{}
	add := func(p netip.Prefix, origins []uint32, label, entityType, entityID string) {
		p = p.Masked()
		if !autoPrefixOK(p) {
			return
		}
		e, ok := byPrefix[p]
		if !ok {
			e = &autoEntry{prefix: p, origins: map[uint32]struct{}{}, entityType: entityType, entityID: entityID}
			byPrefix[p] = e
		}
		for _, o := range origins {
			if o != 0 {
				e.origins[o] = struct{}{}
			}
		}
		if label != "" && len(e.labels) < 50 {
			e.labels = append(e.labels, label)
		}
	}
	complete = true

	// Node networks.
	rows, err := s.pg.Query(ctx, `
		SELECT id::text, name, COALESCE(prefix_v4::text, ''), COALESCE(prefix_v6::text, ''), COALESCE(asn, 0)
		  FROM nodes
		 WHERE status NOT IN ('revoked', 'retired') AND (prefix_v4 IS NOT NULL OR prefix_v6 IS NOT NULL)
		 ORDER BY name`)
	if err != nil {
		return nil, false, fmt.Errorf("routing: read node networks: %w", err)
	}
	for rows.Next() {
		var id, name, p4, p6 string
		var asn int64
		if err := rows.Scan(&id, &name, &p4, &p6, &asn); err != nil {
			rows.Close()
			return nil, false, fmt.Errorf("routing: read node networks: %w", err)
		}
		var origins []uint32
		if asn > 0 && asn <= 0xffffffff {
			origins = []uint32{uint32(asn)}
		}
		for _, raw := range []string{p4, p6} {
			if raw == "" {
				continue
			}
			if p, err := netip.ParsePrefix(raw); err == nil {
				add(p, origins, "Node "+name, "node", id)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("routing: read node networks: %w", err)
	}

	// Approved targets.
	type target struct {
		id, name string
		ips      []netip.Addr
	}
	var targets []*target
	byID := map[string]*target{}
	rows, err = s.pg.Query(ctx, `
		SELECT id::text, name, host FROM targets
		 WHERE status = 'approved' AND enabled AND merged_into IS NULL
		 ORDER BY priority DESC, name`)
	if err != nil {
		return nil, false, fmt.Errorf("routing: read targets: %w", err)
	}
	needResolved := false
	for rows.Next() {
		t := &target{}
		var host string
		if err := rows.Scan(&t.id, &t.name, &host); err != nil {
			rows.Close()
			return nil, false, fmt.Errorf("routing: read targets: %w", err)
		}
		if ip, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(host), "[]")); err == nil {
			t.ips = []netip.Addr{ip.Unmap()}
		} else {
			needResolved = true
		}
		targets = append(targets, t)
		byID[t.id] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("routing: read targets: %w", err)
	}

	// Targets given by host name: the addresses the nodes actually measured.
	if needResolved {
		if s.ch == nil {
			complete = false
		} else {
			chRows, err := s.ch.Query(ctx, fmt.Sprintf(`
				SELECT toString(target_id) AS target, resolved_ip, count() AS c
				  FROM measurements
				 WHERE started_at > now() - INTERVAL 1 DAY AND resolved_ip != ''
				 GROUP BY target, resolved_ip
				 ORDER BY target, c DESC
				 LIMIT %d BY target`, s.opt.WatchlistTargetIPs))
			if err != nil {
				complete = false
				s.log.Warn("routing: reading resolved target addresses from ClickHouse failed, automatic entries of host-name targets are kept as they are", "error", err)
			} else {
				for chRows.Next() {
					var id, ip string
					var c uint64
					if err := chRows.Scan(&id, &ip, &c); err != nil {
						complete = false
						break
					}
					t, ok := byID[id]
					if !ok || len(t.ips) >= s.opt.WatchlistTargetIPs {
						continue
					}
					if a, err := netip.ParseAddr(ip); err == nil {
						t.ips = append(t.ips, a.Unmap())
					}
				}
				if err := chRows.Err(); err != nil {
					complete = false
				}
				chRows.Close()
			}
		}
	}

	now := s.clock.Now()
	lookups := 0
	for _, t := range targets {
		for _, ip := range t.ips {
			if !isGlobalUnicast(ip) {
				continue
			}
			cov, ok := s.keeper.lookupCovering(ip, now)
			if !ok {
				if s.stat == nil || lookups >= s.opt.WatchlistMaxLookups {
					complete = false
					continue
				}
				lookups++
				s.keeper.lookups++
				p, asns, err := s.stat.NetworkInfo(ctx, ip)
				if err != nil {
					if ctx.Err() != nil {
						return nil, false, ctx.Err()
					}
					complete = false
					s.log.Warn("routing: covering prefix lookup failed", "target", t.name, "error", err)
					continue
				}
				cov = coveringPrefix{prefix: p, asns: asns, fetched: now}
				s.keeper.covering[ip] = cov
			}
			if !cov.prefix.IsValid() || len(cov.asns) == 0 {
				continue // not announced: nothing to watch
			}
			add(cov.prefix, cov.asns, t.name, "target", t.id)
		}
	}

	for _, e := range byPrefix {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].prefix.String() < entries[j].prefix.String() })
	return entries, complete, nil
}

// lookupCovering answers from the cache if the address was looked up within
// prefixCacheTTL.
func (k *watchKeeper) lookupCovering(ip netip.Addr, now time.Time) (coveringPrefix, bool) {
	if c, ok := k.covering[ip]; ok {
		if now.Sub(c.fetched) < prefixCacheTTL {
			return c, true
		}
		delete(k.covering, ip)
	}
	return coveringPrefix{}, false
}

func (e *autoEntry) label() string {
	switch len(e.labels) {
	case 0:
		return ""
	case 1:
		return e.labels[0]
	}
	return fmt.Sprintf("%s (+%d more)", e.labels[0], len(e.labels)-1)
}

func (e *autoEntry) expected() []int64 {
	out := make([]int64, 0, len(e.origins))
	for o := range e.origins {
		out = append(out, int64(o))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// syncAutoWatchlist writes the automatic entries. Manual rows are never
// touched, not even when an automatic entry has the same prefix.
func (s *Service) syncAutoWatchlist(ctx context.Context) (complete bool, err error) {
	entries, complete, err := s.collectAutoEntries(ctx)
	if err != nil {
		return false, err
	}
	keep := make([]string, 0, len(entries))
	for _, e := range entries {
		id, err := uuid.NewV7()
		if err != nil {
			return false, err
		}
		keep = append(keep, e.prefix.String())
		_, err = s.pg.Exec(ctx, `
			INSERT INTO routing_watchlist (id, prefix, expected_origins, label, origin, entity_type, entity_id)
			VALUES ($1, $2::cidr, $3, $4, 'auto', $5, $6)
			ON CONFLICT (prefix) DO UPDATE
			   SET expected_origins = EXCLUDED.expected_origins, label = EXCLUDED.label,
			       entity_type = EXCLUDED.entity_type, entity_id = EXCLUDED.entity_id, updated_at = now()
			 WHERE routing_watchlist.origin = 'auto'
			   AND (routing_watchlist.expected_origins, routing_watchlist.label, routing_watchlist.entity_type, routing_watchlist.entity_id)
			       IS DISTINCT FROM (EXCLUDED.expected_origins, EXCLUDED.label, EXCLUDED.entity_type, EXCLUDED.entity_id)`,
			id.String(), e.prefix.String(), e.expected(), e.label(), e.entityType, e.entityID)
		if err != nil {
			return false, fmt.Errorf("routing: write watchlist entry %s: %w", e.prefix, err)
		}
	}
	s.keeper.autoEntries = len(entries)
	if !complete {
		// Something could not be determined this time. Removing rows now
		// could drop a prefix that is still in use.
		return false, nil
	}
	if _, err := s.pg.Exec(ctx, `
		DELETE FROM routing_watchlist WHERE origin = 'auto' AND NOT (prefix = ANY($1::cidr[]))`, keep); err != nil {
		return false, fmt.Errorf("routing: remove stale watchlist entries: %w", err)
	}
	return true, nil
}

func (s *Service) loadWatchlist(ctx context.Context) ([]WatchEntry, error) {
	rows, err := s.pg.Query(ctx, `
		SELECT id::text, prefix::text, expected_origins, label, origin, entity_type, entity_id
		  FROM routing_watchlist ORDER BY prefix`)
	if err != nil {
		return nil, fmt.Errorf("routing: read watchlist: %w", err)
	}
	defer rows.Close()
	var out []WatchEntry
	for rows.Next() {
		var e WatchEntry
		var prefix string
		var origins []int64
		if err := rows.Scan(&e.ID, &prefix, &origins, &e.Label, &e.Origin, &e.EntityType, &e.EntityID); err != nil {
			return nil, fmt.Errorf("routing: read watchlist: %w", err)
		}
		p, err := netip.ParsePrefix(prefix)
		if err != nil {
			continue
		}
		e.Prefix = p.Masked()
		for _, o := range origins {
			if o > 0 && o <= 0xffffffff {
				e.ExpectedOrigins = append(e.ExpectedOrigins, uint32(o))
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// buildSubscriptions derives the RIS Live subscriptions from the watchlist
// and the configuration.
//
//   - one UPDATE subscription per watched prefix that no other watched prefix
//     covers, with more specifics;
//   - one unfiltered UPDATE subscription per collector of the global tier;
//   - session messages of all collectors (RIS_PEER_STATE, OPEN, NOTIFICATION)
//     while there is a watched prefix, to tell a session reset from a loss of
//     visibility.
//
// A message that matches several subscriptions is delivered once (observed,
// see docs/architecture/routing.md).
func buildSubscriptions(ws *watchSet, opt *Options) (subs []Subscription, overLimit int) {
	for _, c := range opt.RISCollectors {
		subs = append(subs, Subscription{Host: c, Type: "UPDATE"})
	}
	roots := ws.Roots()
	if len(roots) > opt.RISMaxWatchSubscriptions {
		overLimit = len(roots) - opt.RISMaxWatchSubscriptions
		roots = roots[:opt.RISMaxWatchSubscriptions]
	}
	for _, p := range roots {
		subs = append(subs, Subscription{Type: "UPDATE", Prefix: p.String(), MoreSpecific: true})
	}
	if len(roots) > 0 && opt.RISPeerState {
		for _, t := range []string{"RIS_PEER_STATE", "OPEN", "NOTIFICATION"} {
			subs = append(subs, Subscription{Type: t})
		}
	}
	return subs, overLimit
}

// setWatch installs a watchlist: classifier, detectors and subscriptions.
func (s *Service) setWatch(ctx context.Context, entries []WatchEntry) {
	ws := newWatchSet(entries)
	s.watch.Store(ws)
	s.control(ctx, func(g *engine, now time.Time) []Notable { return g.SetWatch(now, ws) })
	s.applySubscriptions(ctx)
	for p := range s.keeper.seeded {
		if _, ok := ws.Get(p); !ok {
			delete(s.keeper.seeded, p)
		}
	}
}

// applySubscriptions sends the subscriptions that follow from the current
// watchlist and the configuration to the client. It is also called when the
// watchlist could not be read, so that the global tier runs without
// PostgreSQL.
func (s *Service) applySubscriptions(ctx context.Context) {
	subs, over := buildSubscriptions(s.watch.Load(), &s.opt)
	if over > 0 && over != s.keeper.overLimit {
		s.log.Warn("routing: more watched prefixes than NETPULSE_RIS_MAX_WATCH_SUBSCRIPTIONS, the rest is not subscribed",
			"not_subscribed", over, "limit", s.opt.RISMaxWatchSubscriptions)
	}
	s.keeper.overLimit = over
	s.overLimit.Store(int64(over))
	if s.client != nil {
		s.client.SetSubscriptions(ctx, subs)
	}
}

// RefreshWatchlist runs one maintenance pass now: it updates the automatic
// entries, reads the watchlist, adjusts the subscriptions on the live
// connection and seeds the state of new prefixes. Run calls it periodically.
func (s *Service) RefreshWatchlist(ctx context.Context) error {
	s.keeperMu.Lock()
	defer s.keeperMu.Unlock()
	err := s.refreshWatchlist(ctx)
	k := s.keeper
	k.lastRefresh = s.clock.Now()
	if err != nil {
		k.lastError = err.Error()
	} else {
		k.lastError = ""
	}
	s.publishKeeper()
	return err
}

func (s *Service) refreshWatchlist(ctx context.Context) error {
	k := s.keeper
	if s.pg == nil {
		// Without PostgreSQL the watchlist is whatever setWatch was given.
		s.applySubscriptions(ctx)
		s.seedNew(ctx)
		return nil
	}
	var errs []error

	if now := s.clock.Now(); now.Sub(k.orgsAt) >= time.Hour {
		if err := s.orgs.load(ctx, s.pg); err != nil {
			errs = append(errs, err)
		} else {
			k.orgsAt = now
		}
	}
	if err := s.loadDetectorSettings(ctx); err != nil {
		errs = append(errs, err)
	}

	k.lastComplete = false
	if s.opt.WatchlistAuto {
		complete, err := s.syncAutoWatchlist(ctx)
		if err != nil {
			errs = append(errs, err)
		}
		k.lastComplete = complete
	}
	entries, err := s.loadWatchlist(ctx)
	if err != nil {
		// Keep working with the previous watchlist.
		s.applySubscriptions(ctx)
		return errors.Join(append(errs, err)...)
	}
	s.setWatch(ctx, entries)

	if !k.adopted {
		open, err := loadOpenFindings(ctx, s.pg)
		if err != nil {
			errs = append(errs, fmt.Errorf("routing: read open anomalies: %w", err))
		} else {
			k.adopted = true
			if len(open) > 0 {
				s.control(ctx, func(g *engine, now time.Time) []Notable { return g.Adopt(now, open) })
			}
		}
	}
	s.seedNew(ctx)
	return errors.Join(errs...)
}

// seedNew fetches a RIB snapshot for watched prefixes that have none yet.
func (s *Service) seedNew(ctx context.Context) {
	k := s.keeper
	if s.reseed.Swap(false) {
		k.seeded = map[netip.Prefix]bool{}
	}
	if !s.opt.Seed || s.stat == nil {
		return
	}
	done := 0
	for _, p := range s.watch.Load().Prefixes() {
		if k.seeded[p] {
			continue
		}
		if done >= maxSeedsPerRefresh || ctx.Err() != nil {
			return
		}
		done++
		routes, err := s.stat.LookingGlass(ctx, p)
		if err != nil {
			k.seedErrors++
			s.log.Warn("routing: RIB snapshot for a watched prefix failed, visibility of it is judged from the stream only", "prefix", p.String(), "error", err)
			continue
		}
		k.seeded[p] = true
		k.seeds++
		watch := p
		s.control(ctx, func(g *engine, now time.Time) []Notable { return g.Seed(now, watch, routes) })
	}
}

// loadDetectorSettings applies the system_settings key "routing.detectors"
// on top of the configured thresholds.
func (s *Service) loadDetectorSettings(ctx context.Context) error {
	var raw string
	err := s.pg.QueryRow(ctx, `SELECT value::text FROM system_settings WHERE key = 'routing.detectors'`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		raw = ""
	} else if err != nil {
		return fmt.Errorf("routing: read detector settings: %w", err)
	}
	if raw == s.keeper.settings {
		return nil
	}
	opt := s.opt.Detect
	if raw != "" {
		if err := applyDetectorJSON(&opt, []byte(raw)); err != nil {
			s.keeper.settings = raw // do not report the same mistake every refresh
			return err
		}
	}
	s.keeper.settings = raw
	s.control(ctx, func(g *engine, _ time.Time) []Notable { g.setOptions(opt); return nil })
	s.log.Info("routing: detector thresholds updated from system_settings")
	return nil
}
