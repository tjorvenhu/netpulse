package httpx

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Limiter is a fixed-window rate limiter. Each key gets `limit` requests per
// window.
//
// By default it counts in process memory: exact within one process, and with
// several API processes the effective limit is the sum. Share moves the
// counters to a store that all processes use (NATS), so the limit holds for
// the installation. When that store fails, the limiter counts in memory
// again until it answers.
type Limiter struct {
	clock func() time.Time

	mu      sync.Mutex
	entries map[string]*limitEntry
	calls   int

	store   LimitStore
	logger  *slog.Logger
	windows map[string]time.Duration // shared mode: the last window per key, for Reset
	warned  atomic.Int64
}

// LimitStore keeps counters for several processes (bus.Counters).
type LimitStore interface {
	// Add adds n to the counter under key unless the sum would exceed
	// limit, and returns the counter after the call and whether n was
	// added. n = 0 reads the counter. Counters expire on their own after
	// the longest window in use.
	Add(ctx context.Context, key string, n, limit int) (count int, added bool, err error)
	// Delete resets a counter.
	Delete(ctx context.Context, key string) error
}

// limitStoreTimeout bounds the wait for the shared store. Past it the request
// is counted in memory.
const limitStoreTimeout = 300 * time.Millisecond

// Share counts in store from now on. Windows are then aligned to multiples of
// their length instead of starting with the first request of a key, so that
// all processes agree on them.
func (l *Limiter) Share(store LimitStore, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	l.mu.Lock()
	l.store, l.logger, l.windows = store, logger, map[string]time.Duration{}
	l.mu.Unlock()
}

// Shared reports whether the limiter counts in a shared store.
func (l *Limiter) Shared() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.store != nil
}

// sharedKey names the counter of key in the window that contains now.
func sharedKey(key string, window time.Duration, now time.Time) (string, time.Time) {
	idx := now.UnixNano() / int64(window)
	return key + "|" + strconv.FormatInt(int64(window/time.Millisecond), 10) + "|" + strconv.FormatInt(idx, 10), time.Unix(0, (idx+1)*int64(window))
}

// allowShared counts in the store. ok is false when the store failed.
func (l *Limiter) allowShared(store LimitStore, key string, n, limit int, window time.Duration, now time.Time) (Decision, bool) {
	skey, end := sharedKey(key, window, now)
	ctx, cancel := context.WithTimeout(context.Background(), limitStoreTimeout)
	defer cancel()
	count, added, err := store.Add(ctx, skey, n, limit)
	if err != nil {
		if last := l.warned.Load(); now.Unix()-last >= 60 && l.warned.CompareAndSwap(last, now.Unix()) {
			l.logger.Warn("shared rate limits unavailable, counting in this process", "error", err)
		}
		return Decision{}, false
	}
	l.mu.Lock()
	if len(l.windows) > limiterMaxKeys {
		l.windows = map[string]time.Duration{}
	}
	l.windows[key] = window
	l.mu.Unlock()
	return Decision{Allowed: added, Limit: limit, Remaining: max(0, limit-count), Reset: end.Sub(now)}, true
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
	store := l.store
	l.mu.Unlock()
	if store != nil {
		if d, ok := l.allowShared(store, key, n, limit, window, now); ok {
			return d
		}
	}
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
	store, window := l.store, l.windows[key]
	delete(l.windows, key)
	l.mu.Unlock()
	if store != nil && window > 0 {
		skey, _ := sharedKey(key, window, l.clock())
		ctx, cancel := context.WithTimeout(context.Background(), limitStoreTimeout)
		defer cancel()
		_ = store.Delete(ctx, skey)
	}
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
