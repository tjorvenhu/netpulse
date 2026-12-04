package agentapi

import (
	"errors"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

var (
	errReplay     = errors.New("nonce already used")
	errNonceLimit = errors.New("too many requests in the replay window")
)

// nonceCache remembers the nonces of accepted requests for the time a replay
// of the same request would still pass the timestamp check. It is bounded per
// scope (one node) and in total, so neither a single node nor a flood can
// exhaust memory. When a bound is hit the request is refused: the cache never
// forgets a nonce early to make room.
type nonceCache struct {
	ttl      time.Duration
	perScope int
	total    int

	mu     sync.Mutex
	scopes map[string]map[string]time.Time // scope -> nonce -> expiry
	count  int
}

func newNonceCache(ttl time.Duration, perScope, total int) *nonceCache {
	return &nonceCache{ttl: ttl, perScope: perScope, total: total, scopes: map[string]map[string]time.Time{}}
}

// add records a nonce. It returns errReplay when the nonce was seen within
// the TTL and errNonceLimit when a bound is reached.
func (c *nonceCache) add(scope, nonce string, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.scopes[scope]
	if exp, ok := s[nonce]; ok && exp.After(now) {
		return errReplay
	}
	if len(s) >= c.perScope {
		c.pruneScope(scope, now)
		s = c.scopes[scope]
		if len(s) >= c.perScope {
			return errNonceLimit
		}
	}
	if c.count >= c.total {
		c.pruneLocked(now)
		if c.count >= c.total {
			return errNonceLimit
		}
		s = c.scopes[scope]
	}
	if s == nil {
		s = map[string]time.Time{}
		c.scopes[scope] = s
	}
	if _, existed := s[nonce]; !existed {
		c.count++
	}
	s[nonce] = now.Add(c.ttl)
	return nil
}

func (c *nonceCache) pruneScope(scope string, now time.Time) {
	s := c.scopes[scope]
	for n, exp := range s {
		if !exp.After(now) {
			delete(s, n)
			c.count--
		}
	}
	if len(s) == 0 {
		delete(c.scopes, scope)
	}
}

func (c *nonceCache) pruneLocked(now time.Time) {
	for scope := range c.scopes {
		c.pruneScope(scope, now)
	}
}

func (c *nonceCache) prune(now time.Time) {
	c.mu.Lock()
	c.pruneLocked(now)
	c.mu.Unlock()
}

func (c *nonceCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

// keyedLimiter is a set of token buckets, one per key.
type keyedLimiter struct {
	mu sync.Mutex
	m  map[string]*limiterEntry
}

type limiterEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

func newKeyedLimiter() *keyedLimiter { return &keyedLimiter{m: map[string]*limiterEntry{}} }

// allowN takes n tokens from the bucket of key. The bucket refills with
// perSec tokens per second up to burst. When the tokens are not available it
// reports how long to wait.
func (k *keyedLimiter) allowN(key string, perSec float64, burst, n int, now time.Time) (ok bool, retryAfter time.Duration) {
	k.mu.Lock()
	e := k.m[key]
	if e == nil {
		e = &limiterEntry{lim: rate.NewLimiter(rate.Limit(perSec), burst)}
		k.m[key] = e
	} else if e.lim.Limit() != rate.Limit(perSec) || e.lim.Burst() != burst {
		e.lim.SetLimitAt(now, rate.Limit(perSec))
		e.lim.SetBurstAt(now, burst)
	}
	e.seen = now
	lim := e.lim
	k.mu.Unlock()

	if n > burst {
		n = burst // a full batch is always admissible on an idle bucket
	}
	res := lim.ReserveN(now, n)
	if !res.OK() {
		return false, time.Minute
	}
	if d := res.DelayFrom(now); d > 0 {
		res.CancelAt(now)
		return false, d
	}
	return true, 0
}

func (k *keyedLimiter) prune(now time.Time, idle time.Duration) {
	k.mu.Lock()
	for key, e := range k.m {
		if now.Sub(e.seen) > idle {
			delete(k.m, key)
		}
	}
	k.mu.Unlock()
}

// windowCounter counts events per key in fixed windows. It backs the
// per-address, per-network and global caps on new nodes per hour.
type windowCounter struct {
	window time.Duration
	mu     sync.Mutex
	m      map[string]*windowEntry
}

type windowEntry struct {
	start time.Time
	n     int
}

func newWindowCounter(window time.Duration) *windowCounter {
	return &windowCounter{window: window, m: map[string]*windowEntry{}}
}

type windowLimit struct {
	key   string
	limit int
}

// take counts one event against every key, or against none when any of them
// is at its limit. retryAfter is the time until the blocking window ends.
func (c *windowCounter) take(now time.Time, limits ...windowLimit) (ok bool, retryAfter time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range limits {
		e := c.m[l.key]
		if e != nil && now.Sub(e.start) >= c.window {
			delete(c.m, l.key)
			e = nil
		}
		if e != nil && e.n >= l.limit {
			return false, c.window - now.Sub(e.start)
		}
	}
	for _, l := range limits {
		e := c.m[l.key]
		if e == nil {
			e = &windowEntry{start: now}
			c.m[l.key] = e
		}
		e.n++
	}
	return true, 0
}

// refund gives back an event that did not lead to a new node.
func (c *windowCounter) refund(limits ...windowLimit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range limits {
		if e := c.m[l.key]; e != nil && e.n > 0 {
			e.n--
		}
	}
}

func (c *windowCounter) prune(now time.Time) {
	c.mu.Lock()
	for key, e := range c.m {
		if now.Sub(e.start) >= c.window {
			delete(c.m, key)
		}
	}
	c.mu.Unlock()
}
