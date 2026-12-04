package httpx

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Limiter is an in-process fixed-window rate limiter. Each key gets `limit`
// requests per window. It is exact within one process. With several API
// processes the effective limit is the sum, which is acceptable for abuse
// protection (the reverse proxy is the place for a hard global limit).
type Limiter struct {
	clock func() time.Time

	mu      sync.Mutex
	entries map[string]*limitEntry
	calls   int
}

type limitEntry struct {
	windowEnd time.Time
	count     int
}

// limiterMaxKeys bounds memory: when exceeded, expired windows are swept and,
// if that is not enough, the map is reset (callers get a fresh window).
const limiterMaxKeys = 200_000

// NewLimiter returns a limiter that reads time from clock.
func NewLimiter(clock func() time.Time) *Limiter {
	if clock == nil {
		clock = time.Now
	}
	return &Limiter{clock: clock, entries: map[string]*limitEntry{}}
}

// Decision is the outcome of one Allow call.
type Decision struct {
	Allowed   bool
	Limit     int
	Remaining int
	// Reset is the time until the window ends.
	Reset time.Duration
}

// ResetSec returns Reset in whole seconds, at least 1.
func (d Decision) ResetSec() int {
	return int(math.Max(1, math.Ceil(d.Reset.Seconds())))
}

// SetHeaders writes the RateLimit-* headers.
func (d Decision) SetHeaders(h http.Header) {
	h.Set("RateLimit-Limit", strconv.Itoa(d.Limit))
	h.Set("RateLimit-Remaining", strconv.Itoa(d.Remaining))
	h.Set("RateLimit-Reset", strconv.Itoa(d.ResetSec()))
}

// Allow counts one request for key.
func (l *Limiter) Allow(key string, limit int, window time.Duration) Decision {
	return l.AllowN(key, 1, limit, window)
}

// AllowN counts n units for key. A request that does not fit is not counted.
func (l *Limiter) AllowN(key string, n, limit int, window time.Duration) Decision {
	now := l.clock()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.calls%4096 == 0 || len(l.entries) > limiterMaxKeys {
		for k, e := range l.entries {
			if !now.Before(e.windowEnd) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) > limiterMaxKeys {
			l.entries = map[string]*limitEntry{}
		}
	}
	e := l.entries[key]
	if e == nil || !now.Before(e.windowEnd) {
		e = &limitEntry{windowEnd: now.Add(window)}
		l.entries[key] = e
	}
	d := Decision{Limit: limit, Reset: e.windowEnd.Sub(now)}
	if e.count+n > limit {
		d.Remaining = max(0, limit-e.count)
		return d
	}
	e.count += n
	d.Allowed = true
	d.Remaining = limit - e.count
	return d
}

// Peek reports the state for key without counting.
func (l *Limiter) Peek(key string, limit int, window time.Duration) Decision {
	return l.AllowN(key, 0, limit, window)
}

// Reset forgets key (after a successful login, for example).
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.entries, key)
	l.mu.Unlock()
}

// RateLimit limits requests per key and sets the RateLimit-* headers. name
// separates the budgets of different route groups. keyFn returns the caller
// key and the limit that applies to it (per IP for anonymous callers, per API
// key otherwise).
func RateLimit(l *Limiter, name string, window time.Duration, keyFn func(r *http.Request) (key string, limit int)) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, limit := keyFn(r)
			d := l.Allow(name+"|"+key, limit, window)
			d.SetHeaders(w.Header())
			if !d.Allowed {
				WriteProblem(w, r, RateLimited(d.ResetSec()))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// PerIP is a keyFn with a fixed limit per client address.
func PerIP(limit int) func(r *http.Request) (string, int) {
	return func(r *http.Request) (string, int) { return RateKey(r), limit }
}
