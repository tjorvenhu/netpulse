package geoip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"slices"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// RoutingMode says when the online routing source (RIPEstat) is asked.
type RoutingMode string

const (
	// RoutingOff never asks.
	RoutingOff RoutingMode = "off"
	// RoutingFallback asks only when no database knows the ASN.
	RoutingFallback RoutingMode = "fallback"
	// RoutingCrossCheck asks for every address that is not in the cache and
	// lets the routing data win over a database that names another ASN.
	RoutingCrossCheck RoutingMode = "crosscheck"
)

// Hints are facts the caller knows about a node that the address does not
// show. They only lower the confidence of the location; they never change
// the network type, because a node reports them about itself.
type Hints struct {
	// Mobile: the node reports a cellular uplink.
	Mobile bool
	// CGNAT: the node sits behind carrier-grade NAT, for example its own
	// WAN address is in 100.64.0.0/10. The public address then belongs to a
	// NAT gateway that can be far away.
	CGNAT bool
}

// ChainConfig configures the resolver.
type ChainConfig struct {
	// Providers are asked in this order. For each group of fields the first
	// provider that knows it wins; see Chain.
	Providers []Provider
	// Routing is the online source for ASN and announced prefix, normally a
	// *RIPEstat. Optional.
	Routing     Provider
	RoutingMode RoutingMode // default RoutingFallback
	// Classifier decides the network type. Optional: without it only
	// database flags and heuristics are used.
	Classifier *Classifier

	CacheSize   int           // default 8192 addresses
	CacheTTL    time.Duration // default 6 h
	NegativeTTL time.Duration // default 10 min
	// ProviderTimeout bounds one provider call. Default 3 s for databases;
	// the routing source gets RoutingTimeout, default 20 s, because it
	// retries.
	ProviderTimeout time.Duration
	RoutingTimeout  time.Duration

	Now    func() time.Time
	Logger *slog.Logger
}

// Chain is the Resolver of the controller. It asks the configured providers
// in order, merges their answers and rates the result.
//
// Merge rules:
//   - Location (country, region, city, coordinates, radius) comes as a whole
//     from one provider: the first in order with a city, else the first with
//     a region, else the first with a country. Fields are not mixed across
//     providers, with one exception: continent, time zone and subdivision
//     code are filled from another provider that names the same country and
//     city.
//   - ASN, AS name and ISP come from the first provider that knows the ASN.
//   - The prefix is the announced prefix from the routing source if it was
//     asked, otherwise the range of the ASN database record.
//   - Hosting and Anycast are set if any provider or the built-in lists say
//     so.
//
// The confidence rules are in rateLocation and documented in
// docs/architecture/geolocation.md.
type Chain struct {
	cfg   ChainConfig
	cache *lru[chainKey, chainEntry]
}

type chainKey struct {
	ip    netip.Addr
	hints Hints
}

type chainEntry struct {
	info Info
	err  error
}

// NewChain returns a resolver.
func NewChain(cfg ChainConfig) *Chain {
	if cfg.RoutingMode == "" {
		cfg.RoutingMode = RoutingFallback
	}
	if cfg.Routing == nil {
		cfg.RoutingMode = RoutingOff
	}
	if cfg.CacheSize <= 0 {
		cfg.CacheSize = 8192
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 6 * time.Hour
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = 10 * time.Minute
	}
	if cfg.ProviderTimeout <= 0 {
		cfg.ProviderTimeout = 3 * time.Second
	}
	if cfg.RoutingTimeout <= 0 {
		cfg.RoutingTimeout = 20 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Chain{cfg: cfg, cache: newLRU[chainKey, chainEntry](cfg.CacheSize, cfg.Now)}
}

// Lookup implements Resolver.
func (c *Chain) Lookup(ctx context.Context, ip netip.Addr) (Info, error) {
	return c.LookupWithHints(ctx, ip, Hints{})
}

// LookupWithHints is Lookup with facts about the node that lower the
// confidence of the location.
//
// An address that is not public (private, loopback, link-local, CGNAT shared
// space, documentation, reserved) returns ErrNotFound without any provider
// being asked. ErrNotFound is also returned when no provider knows the
// address; when that is because no provider could answer at all, the error
// additionally wraps ErrUnavailable and is not cached.
func (c *Chain) LookupWithHints(ctx context.Context, ip netip.Addr, hints Hints) (Info, error) {
	ip = ip.Unmap()
	empty := Info{IP: ip, NetworkType: protocol.NetUnknown}
	if !IsPublic(ip) {
		return empty, ErrNotFound
	}
	key := chainKey{ip: ip, hints: hints}
	if e, ok := c.cache.Get(key); ok {
		return cloneInfo(e.info), e.err
	}

	answers, unavailable := c.ask(ctx, ip)
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	var routing *Record
	if c.wantRouting(answers) {
		rctx, cancel := context.WithTimeout(ctx, c.cfg.RoutingTimeout)
		rec, err := c.cfg.Routing.Lookup(rctx, ip)
		cancel()
		switch {
		case err == nil:
			routing = &rec
		case errors.Is(err, ErrNotFound):
		default:
			unavailable++
			c.cfg.Logger.Debug("geoip routing lookup failed", "provider", c.cfg.Routing.Name(), "error", err)
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
	}

	if len(answers) == 0 && routing == nil {
		if unavailable > 0 {
			return empty, fmt.Errorf("%w: %w (%d of %d providers could not answer)",
				ErrNotFound, ErrUnavailable, unavailable, c.providerCount())
		}
		c.cache.Put(key, chainEntry{info: empty, err: ErrNotFound}, c.cfg.NegativeTTL)
		return empty, ErrNotFound
	}

	info := merge(ip, answers, routing, c.cfg.Routing)
	c.classify(ctx, &info, answers)
	rateLocation(&info, answers, hints)

	ttl := c.cfg.CacheTTL
	if unavailable > 0 {
		// The answer is incomplete. Keep it only briefly so that the missing
		// provider gets another chance soon.
		ttl = c.cfg.NegativeTTL
	}
	c.cache.Put(key, chainEntry{info: info}, ttl)
	return cloneInfo(info), nil
}

func cloneInfo(info Info) Info {
	info.Sources = slices.Clone(info.Sources)
	return info
}

func (c *Chain) providerCount() int {
	n := len(c.cfg.Providers)
	if c.cfg.RoutingMode != RoutingOff {
		n++
	}
	return n
}

// answer is the record of one provider.
type answer struct {
	source string
	rec    Record
}

func (c *Chain) ask(ctx context.Context, ip netip.Addr) (answers []answer, unavailable int) {
	for _, p := range c.cfg.Providers {
		pctx, cancel := context.WithTimeout(ctx, c.cfg.ProviderTimeout)
		rec, err := p.Lookup(pctx, ip)
		cancel()
		switch {
		case err == nil:
			answers = append(answers, answer{source: p.Name(), rec: rec})
		case errors.Is(err, ErrNotFound):
		default:
			unavailable++
			if !errors.Is(err, ErrUnavailable) {
				c.cfg.Logger.Warn("geoip provider failed", "provider", p.Name(), "error", err)
			}
		}
	}
	return answers, unavailable
}

func (c *Chain) wantRouting(answers []answer) bool {
	switch c.cfg.RoutingMode {
	case RoutingCrossCheck:
		return true
	case RoutingFallback:
		for _, a := range answers {
			if a.rec.HasNetwork() {
				return false
			}
		}
		return true
	}
	return false
}

// granularity ranks how precise a location record is.
func granularity(r Record) int {
	switch {
	case r.Country == "":
		return 0
	case r.City != "":
		return 3
	case r.RegionCode != "" || r.RegionName != "":
		return 2
	default:
		return 1
	}
}

// primaryLocation picks the answer the location is taken from: the most
// precise one, the earlier provider on a tie.
func primaryLocation(answers []answer) int {
	best, bestRank := -1, 0
	for i, a := range answers {
		if g := granularity(a.rec); g > bestRank {
			best, bestRank = i, g
		}
	}
	return best
}

func merge(ip netip.Addr, answers []answer, routing *Record, routingProvider Provider) Info {
	info := Info{IP: ip, NetworkType: protocol.NetUnknown}
	addSource := func(s string) {
		if s != "" && !slices.Contains(info.Sources, s) {
			info.Sources = append(info.Sources, s)
		}
	}

	if p := primaryLocation(answers); p >= 0 {
		loc := answers[p].rec
		info.Country, info.Continent = loc.Country, loc.Continent
		info.RegionCode, info.RegionName, info.City = loc.RegionCode, loc.RegionName, loc.City
		info.Timezone = loc.Timezone
		info.HasCoordinates, info.Latitude, info.Longitude = loc.HasCoordinates, loc.Latitude, loc.Longitude
		info.AccuracyKm = loc.AccuracyKm
		info.Source = answers[p].source
		addSource(answers[p].source)

		for i, a := range answers {
			if i == p || a.rec.Country != info.Country {
				continue
			}
			if info.Continent == "" && a.rec.Continent != "" {
				info.Continent = a.rec.Continent
				addSource(a.source)
			}
			if info.City == "" || NormalizePlace(a.rec.City) != NormalizePlace(info.City) {
				continue
			}
			if info.Timezone == "" && a.rec.Timezone != "" {
				info.Timezone = a.rec.Timezone
				addSource(a.source)
			}
			if info.RegionCode == "" && a.rec.RegionCode != "" {
				info.RegionCode = a.rec.RegionCode
				if info.RegionName == "" {
					info.RegionName = a.rec.RegionName
				}
				addSource(a.source)
			}
		}
	}

	for _, a := range answers {
		if !a.rec.HasNetwork() {
			continue
		}
		info.ASN, info.ASName, info.ISP, info.Prefix = a.rec.ASN, a.rec.ASName, a.rec.ISP, a.rec.Prefix
		addSource(a.source)
		break
	}
	if routing != nil && routing.HasNetwork() {
		name := routingProvider.Name()
		if info.ASN != routing.ASN {
			// Routing data is hours old, a database up to a month. On
			// disagreement the routing data is right more often.
			info.ASN, info.ASName, info.ISP = routing.ASN, routing.ASName, ""
		} else if info.ASName == "" {
			info.ASName = routing.ASName
		}
		if routing.Prefix.IsValid() {
			info.Prefix = routing.Prefix
		}
		addSource(name)
	}
	if info.ASN != 0 && info.ASName == "" {
		// Another database may know the name of the same AS.
		for _, a := range answers {
			if a.rec.ASN == info.ASN && a.rec.ASName != "" {
				info.ASName = a.rec.ASName
				addSource(a.source)
				break
			}
		}
	}

	for _, a := range answers {
		if a.rec.Hosting {
			info.Hosting = true
		}
		if a.rec.Anycast {
			info.Anycast = true
		}
	}
	if IsKnownAnycast(ip) {
		info.Anycast = true
	}
	return info
}

func (c *Chain) classify(ctx context.Context, info *Info, answers []answer) {
	ev := Evidence{ASN: info.ASN, ASName: info.ASName, ISP: info.ISP}
	for _, a := range answers {
		ev.Hosting = ev.Hosting || a.rec.Hosting
		ev.Mobile = ev.Mobile || a.rec.Mobile
		if ev.ProviderType == "" && a.rec.NetworkType != "" {
			ev.ProviderType = a.rec.NetworkType
		}
	}
	cl := c.cfg.Classifier.Classify(ctx, ev)
	info.NetworkType, info.NetworkTypeSource = cl.Type, cl.Source
	if info.NetworkType == "" {
		info.NetworkType = protocol.NetUnknown
	}
	if cl.Type == protocol.NetUnknown {
		info.NetworkTypeSource = ""
	}
	if cl.Source == TypeSourcePeeringDB && !slices.Contains(info.Sources, SourcePeeringDB) {
		info.Sources = append(info.Sources, SourcePeeringDB)
	}
	if cl.Type == protocol.NetDatacenter && cl.Source != TypeSourceHeuristic || IsKnownHostingASN(info.ASN) {
		info.Hosting = true
	}
}

// sameRegion compares two records of one country by subdivision code if both
// have one, else by normalized name.
func sameRegion(a, b Record) bool {
	if a.RegionCode != "" && b.RegionCode != "" {
		return a.RegionCode == b.RegionCode
	}
	return a.RegionName != "" && NormalizePlace(a.RegionName) == NormalizePlace(b.RegionName)
}

// Thresholds of the agreement test between two databases.
const (
	agreeKm    = 50  // two city answers this close are the same place
	disagreeKm = 100 // two city answers this far apart contradict each other
)

// Confidence values. They are fixed priors that order the cases, chosen from
// the accuracy the database vendors publish for themselves. They are not
// measured on this platform.
const (
	baseCountry     = 0.80
	baseRegion      = 0.60
	baseCityNoRange = 0.50 // city without a radius from the database
	boostAgree      = 0.20 // first independent database that agrees
	boostAgreeMore  = 0.10 // every further one
	boostCountry    = 0.05 // a database that only confirms the country of a city answer
	penaltyCity     = 0.20 // another database puts the address in a different city
	capCountryClash = 0.30 // another database puts the address in a different country
	capMobile       = 0.25 // city-level answer for a mobile network
	capCGNAT        = 0.30 // city-level answer behind carrier-grade NAT
	capAnycast      = 0.10
	minConfidence   = 0.05
	maxConfidence   = 0.95
)

// cityBase is the starting confidence of a city answer by the radius the
// database states.
func cityBase(radiusKm int) float64 {
	switch {
	case radiusKm <= 0:
		return baseCityNoRange
	case radiusKm <= 10:
		return 0.70
	case radiusKm <= 25:
		return 0.65
	case radiusKm <= 50:
		return 0.55
	case radiusKm <= 100:
		return 0.45
	case radiusKm <= 250:
		return 0.35
	default:
		return 0.25
	}
}

// rateLocation sets Confidence and adjusts AccuracyKm. Confidence is about
// the most specific place the Info names: the city if there is one, else the
// region, else the country.
//
//  1. Start: country only 0.80, region 0.60, city 0.50, or by the database
//     radius for a city: up to 10 km 0.70, 25 km 0.65, 50 km 0.55, 100 km
//     0.45, 250 km 0.35, more 0.25.
//  2. Compare with every other vendor (two databases of one vendor count
//     once). Same place: +0.20 for the first, +0.10 for each further one.
//     For a city, "same place" is the same normalized name in the same
//     country or coordinates within 50 km; for a region the same
//     subdivision code or name. A vendor that is less precise and agrees on
//     the country adds +0.05, once.
//  3. A vendor that names a different city more than 100 km away (or, when
//     coordinates are missing, just a different city, or a different
//     region): -0.20, once, and AccuracyKm grows to that distance.
//  4. A vendor that names a different country: confidence at most 0.30, and
//     AccuracyKm grows to the distance if both have coordinates.
//  5. City-level answers are capped at 0.25 for mobile networks and at 0.30
//     behind carrier-grade NAT.
//  6. Anycast: at most 0.10 and AccuracyKm 0, because there is no single
//     place.
//  7. The result stays between 0.05 and 0.95. No location, no confidence.
//
// AccuracyKm is only ever a radius a database stated or a distance observed
// between two databases. Without either it stays 0, which means unknown.
func rateLocation(info *Info, answers []answer, hints Hints) {
	p := primaryLocation(answers)
	if p < 0 {
		info.Confidence, info.AccuracyKm = 0, 0
		return
	}
	primary := answers[p]
	level := granularity(primary.rec)
	var conf float64
	switch level {
	case 3:
		conf = cityBase(primary.rec.AccuracyKm)
	case 2:
		conf = baseRegion
	default:
		conf = baseCountry
	}

	type verdict struct{ agree, countryOnly, cityClash, countryClash bool }
	byVendor := map[string]*verdict{}
	var order []string
	clashKm := 0.0
	for i, a := range answers {
		if i == p || a.source == primary.source || !a.rec.HasLocation() {
			continue
		}
		v := byVendor[a.source]
		if v == nil {
			v = &verdict{}
			byVendor[a.source] = v
			order = append(order, a.source)
		}
		dist, haveDist := -1.0, primary.rec.HasCoordinates && a.rec.HasCoordinates
		if haveDist {
			dist = DistanceKm(primary.rec.Latitude, primary.rec.Longitude, a.rec.Latitude, a.rec.Longitude)
		}
		if a.rec.Country != primary.rec.Country {
			v.countryClash = true
			clashKm = math.Max(clashKm, dist)
			continue
		}
		switch level {
		case 3:
			if a.rec.City == "" {
				v.countryOnly = true
				continue
			}
			sameName := NormalizePlace(a.rec.City) == NormalizePlace(primary.rec.City)
			switch {
			case sameName || haveDist && dist <= agreeKm:
				v.agree = true
			case haveDist && dist > disagreeKm, !haveDist:
				v.cityClash = true
				clashKm = math.Max(clashKm, dist)
			}
		case 2:
			switch {
			case granularity(a.rec) < 2:
				v.countryOnly = true
			case sameRegion(primary.rec, a.rec):
				v.agree = true
			default:
				v.cityClash = true
				clashKm = math.Max(clashKm, dist)
			}
		default:
			v.agree = true
		}
	}

	agreed, countryOnly, cityClash, countryClash := 0, false, false, false
	for _, name := range order {
		v := byVendor[name]
		switch {
		case v.countryClash:
			countryClash = true
		case v.cityClash:
			cityClash = true
		case v.agree:
			agreed++
		case v.countryOnly:
			countryOnly = true
		}
	}
	if agreed > 0 {
		conf += boostAgree + float64(agreed-1)*boostAgreeMore
	}
	if countryOnly {
		conf += boostCountry
	}
	if cityClash {
		conf -= penaltyCity
	}
	conf = math.Min(conf, maxConfidence)
	if countryClash {
		conf = math.Min(conf, capCountryClash)
	}
	if (cityClash || countryClash) && clashKm > float64(info.AccuracyKm) {
		info.AccuracyKm = int(math.Ceil(clashKm))
	}

	if level == 3 {
		if hints.Mobile || info.NetworkType == protocol.NetMobile {
			conf = math.Min(conf, capMobile)
		}
		if hints.CGNAT {
			conf = math.Min(conf, capCGNAT)
		}
	}
	if info.Anycast {
		conf = math.Min(conf, capAnycast)
		info.AccuracyKm = 0
	}
	info.Confidence = math.Round(math.Max(conf, minConfidence)*100) / 100
}

// Health returns the state of every provider, the routing source last.
func (c *Chain) Health() []Health {
	out := make([]Health, 0, len(c.cfg.Providers)+1)
	for _, p := range c.cfg.Providers {
		out = append(out, p.Health())
	}
	if c.cfg.Routing != nil {
		h := c.cfg.Routing.Health()
		if c.cfg.RoutingMode == RoutingOff {
			h.Status = HealthDisabled
		}
		out = append(out, h)
	}
	return out
}

// Attributions returns the credits required by the sources in use.
func (c *Chain) Attributions() []Attribution {
	providers := slices.Clone(c.cfg.Providers)
	if c.cfg.Routing != nil && c.cfg.RoutingMode != RoutingOff {
		providers = append(providers, c.cfg.Routing)
	}
	return collectAttributions(providers)
}

// Purge empties the cache, for example after a database was replaced.
func (c *Chain) Purge() { c.cache.Purge() }
