package httpx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Cache is a small in-process TTL cache with request coalescing. It protects
// the databases from repeated identical public queries. Entries are bounded
// in number, and a key is only ever built from whitelisted parameters (see
// CacheKey).
type Cache struct {
	clock func() time.Time
	max   int

	mu      sync.Mutex
	entries map[string]cacheEntry
	group   singleflight.Group
}

type cacheEntry struct {
	value   any
	expires time.Time
}

// buildTimeout bounds one cache fill. The fill is detached from the request
// that triggered it, so a client that goes away does not fail the others.
const buildTimeout = 20 * time.Second

// NewCache returns a cache holding at most maxEntries values.
func NewCache(maxEntries int, clock func() time.Time) *Cache {
	if clock == nil {
		clock = time.Now
	}
	if maxEntries <= 0 {
		maxEntries = 2048
	}
	return &Cache{clock: clock, max: maxEntries, entries: map[string]cacheEntry{}}
}

// Do returns the cached value for key or builds it. Concurrent callers of the
// same key share one build. Errors are not cached.
func (c *Cache) Do(ctx context.Context, key string, ttl time.Duration, build func(ctx context.Context) (any, error)) (any, error) {
	now := c.clock()
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return e.value, nil
	}
	c.mu.Unlock()

	ch := c.group.DoChan(key, func() (any, error) {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
		defer cancel()
		v, err := build(bctx)
		if err != nil {
			return nil, err
		}
		c.put(key, v, ttl)
		return v, nil
	})
	select {
	case res := <-ch:
		return res.Val, res.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Cache) put(key string, v any, ttl time.Duration) {
	now := c.clock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.max {
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			}
		}
		// Still full: drop arbitrary entries. Map order is random, which is
		// good enough for a cache whose entries live for seconds.
		for k := range c.entries {
			if len(c.entries) < c.max {
				break
			}
			delete(c.entries, k)
		}
	}
	c.entries[key] = cacheEntry{value: v, expires: now.Add(ttl)}
}

// Len returns the number of stored entries (including expired ones not yet
// swept).
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Purge drops all entries.
func (c *Cache) Purge() {
	c.mu.Lock()
	c.entries = map[string]cacheEntry{}
	c.mu.Unlock()
}

// Body is an encoded response held in the cache.
type Body struct {
	Bytes       []byte
	ETag        string
	ContentType string
}

// NewBody wraps encoded bytes and computes the ETag.
func NewBody(b []byte, contentType string) *Body {
	sum := sha256.Sum256(b)
	return &Body{Bytes: b, ETag: `W/"` + hex.EncodeToString(sum[:12]) + `"`, ContentType: contentType}
}

// Result is what a cached builder returns.
type Result struct {
	Data any
	Meta contract.Meta
	Page *contract.Page
}

// Serve answers a public GET from the cache: it builds and encodes the
// envelope at most once per ttl and key, sets Cache-Control (public, max-age
// = ttl in seconds, clamped to 5..300) and ETag, and answers 304 when
// If-None-Match matches.
func (c *Cache) Serve(w http.ResponseWriter, r *http.Request, key string, ttl time.Duration, build func(ctx context.Context) (Result, error)) error {
	return c.ServeRaw(w, r, key, ttl, func(ctx context.Context) (*Body, error) {
		res, err := build(ctx)
		if err != nil {
			return nil, err
		}
		b, err := Encode(contract.Envelope{Data: res.Data, Meta: res.Meta, Page: res.Page})
		if err != nil {
			return nil, Internal(fmt.Errorf("httpx: encode response: %w", err))
		}
		return NewBody(b, "application/json; charset=utf-8"), nil
	})
}

// ServeRaw is Serve for bodies that are not JSON envelopes (CSV, RSS).
func (c *Cache) ServeRaw(w http.ResponseWriter, r *http.Request, key string, ttl time.Duration, build func(ctx context.Context) (*Body, error)) error {
	v, err := c.Do(r.Context(), key, ttl, func(ctx context.Context) (any, error) { return build(ctx) })
	if err != nil {
		return err
	}
	body := v.(*Body)
	maxAge := min(300, max(5, int(ttl.Seconds())))
	h := w.Header()
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(maxAge))
	h.Set("ETag", body.ETag)
	if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, body.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	h.Set("Content-Type", body.ContentType)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body.Bytes)
	}
	return nil
}

func etagMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(part), "W/") == want {
			return true
		}
	}
	return false
}
