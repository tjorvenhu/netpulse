package geoip

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

// LookupASN returns the origin AS of an address from the local databases
// only. Unlike Lookup it never asks the online routing source and never
// classifies the network: it is meant for hot paths such as the hops of a
// traceroute, where a slow or budgeted remote call would stall the caller and
// an answer that depends on the remaining request budget would make AS paths
// of the same route differ.
//
// It returns ErrNotFound for an address that is not public or that no
// database knows, wrapped together with ErrUnavailable when a database could
// not answer (for example while it is still downloading).
func (s *Service) LookupASN(ctx context.Context, ip netip.Addr) (uint32, error) {
	return lookupASN(ctx, s.Chain.cfg.Providers, ip)
}

func lookupASN(ctx context.Context, providers []Provider, ip netip.Addr) (uint32, error) {
	ip = ip.Unmap()
	if !IsPublic(ip) {
		return 0, ErrNotFound
	}
	unavailable := false
	for _, p := range providers {
		rec, err := p.Lookup(ctx, ip)
		switch {
		case err == nil && rec.HasNetwork():
			return rec.ASN, nil
		case err == nil, errors.Is(err, ErrNotFound):
		default:
			unavailable = true
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	if unavailable {
		return 0, errors.Join(ErrNotFound, ErrUnavailable)
	}
	return 0, ErrNotFound
}

// ASNCacheConfig tunes an ASNCache. Zero values select the defaults.
type ASNCacheConfig struct {
	Size        int           // addresses kept, default 65536
	TTL         time.Duration // a known ASN, default 6 h
	NegativeTTL time.Duration // an address no database knows, default 30 min
	Timeout     time.Duration // one lookup, default 2 s
	Now         func() time.Time
}

// ASNCache is a synchronous, cached ASN lookup. Its ASN method has the shape
// of ingest.Deps.ASNLookup.
type ASNCache struct {
	lookup func(context.Context, netip.Addr) (uint32, error)
	cache  *lru[netip.Addr, uint32]
	cfg    ASNCacheConfig
}

// NewASNCache wraps lookup, normally Service.LookupASN.
func NewASNCache(lookup func(context.Context, netip.Addr) (uint32, error), cfg ASNCacheConfig) *ASNCache {
	if cfg.Size <= 0 {
		cfg.Size = 1 << 16
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 6 * time.Hour
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = 30 * time.Minute
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Second
	}
	return &ASNCache{lookup: lookup, cache: newLRU[netip.Addr, uint32](cfg.Size, cfg.Now), cfg: cfg}
}

// ASN returns the origin AS of ip, 0 when it is not known. Addresses that are
// not public are 0 without a lookup. An answer that could not be given
// because a database was unavailable is not cached, so the next traceroute
// asks again.
func (c *ASNCache) ASN(ip netip.Addr) uint32 {
	ip = ip.Unmap()
	if !IsPublic(ip) {
		return 0
	}
	if asn, ok := c.cache.Get(ip); ok {
		return asn
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.cfg.Timeout)
	defer cancel()
	asn, err := c.lookup(ctx, ip)
	switch {
	case err == nil && asn != 0:
		c.cache.Put(ip, asn, c.cfg.TTL)
	case errors.Is(err, ErrUnavailable), err != nil && !errors.Is(err, ErrNotFound):
		return 0
	default:
		c.cache.Put(ip, 0, c.cfg.NegativeTTL)
	}
	return asn
}

// Stats returns the hits and misses of the cache.
func (c *ASNCache) Stats() (hits, misses uint64) { return c.cache.Stats() }
