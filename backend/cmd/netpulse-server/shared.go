package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// envSharedState selects where the API keeps replay protection and rate
// limits: "memory" (default, one process) or "nats" (several API processes
// share them through JetStream).
const envSharedState = "NETPULSE_SHARED_STATE"

// limitsTTL outlives the longest rate limit window in use (one hour).
const limitsTTL = 2 * time.Hour

// sharedState reports whether replay protection and rate limits are shared.
func (a *app) sharedState() (bool, error) {
	v := ""
	if a.cfg.Getenv != nil {
		v = strings.ToLower(strings.TrimSpace(a.cfg.Getenv(envSharedState)))
	}
	switch v {
	case "", "memory":
		return false, nil
	case "nats":
		return true, nil
	}
	return false, fmt.Errorf("%s must be memory or nats, not %q", envSharedState, v)
}

// nonceStore returns the shared nonce store, nil in memory mode.
func (a *app) nonceStore(ctx context.Context) (agentapi.NonceStore, error) {
	shared, err := a.sharedState()
	if err != nil || !shared {
		return nil, err
	}
	s, err := a.bus.Store(ctx, bus.BucketNonces, bus.StoreOptions{TTL: agentapi.NonceTTL, MaxBytes: 256 << 20})
	if err != nil {
		return nil, err
	}
	return busNonces{s}, nil
}

type busNonces struct{ s *bus.Store }

func (b busNonces) Claim(ctx context.Context, key string) (bool, error) {
	won, _, err := b.s.Claim(ctx, bus.StoreKey(key), nil)
	return won, err
}

// limiter returns the rate limiter of the accounts, public and admin API,
// counting in NATS in shared mode.
func (a *app) limiter(ctx context.Context) (*httpx.Limiter, error) {
	l := httpx.NewLimiter(a.clock.Now)
	shared, err := a.sharedState()
	if err != nil || !shared {
		return l, err
	}
	c, err := a.bus.Counters(ctx, bus.StoreOptions{TTL: limitsTTL, Memory: true, MaxBytes: 128 << 20})
	if err != nil {
		return nil, err
	}
	l.Share(c, a.logger.With("module", "ratelimit"))
	return l, nil
}
