package community

// Local HTTP helpers: envelope, RFC 9457 problems, CSRF header, body decoding,
// a small response cache and a small rate limiter. Everything that the shared
// HTTP package of the server may later replace lives in this one file.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

type envelope struct {
	Data any       `json:"data"`
	Meta meta      `json:"meta"`
	Page *pageInfo `json:"page,omitempty"`
}

type meta struct {
	GeneratedAt time.Time `json:"generated_at"`
}

type pageInfo struct {
	NextCursor *string `json:"next_cursor"`
	Total      *int    `json:"total"`
	Limit      int     `json:"limit"`
}

type fieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// codedFieldError is a field error with a stable code, for messages that
// clients translate (contract.ProblemField.code).
type codedFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

type problem struct {
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Status        int               `json:"status"`
	Detail        string            `json:"detail,omitempty"`
	Code          string            `json:"code"`
	Errors        []codedFieldError `json:"errors,omitempty"`
	RetryAfterSec int               `json:"retry_after_sec,omitempty"`
}

var problemTitles = map[string]string{
	"validation":      "The request is not valid",
	"unauthenticated": "Sign in required",
	"forbidden":       "Not allowed",
	"not_found":       "Not found",
	"disabled":        "Not available",
	"conflict":        "Conflict",
	"too_large":       "Request too large",
	"rate_limited":    "Too many requests",
	"unavailable":     "Temporarily unavailable",
	"internal":        "Internal error",
}

func (s *Service) writeJSON(w http.ResponseWriter, status int, data any, page *pageInfo) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(envelope{Data: utc(data), Meta: meta{GeneratedAt: s.now()}, Page: page})
}

var timeType = reflect.TypeFor[time.Time]()

// utc returns v with every time in it converted to UTC. Times read from
// PostgreSQL carry the zone of the server process; the API always answers in
// UTC, whatever that zone is.
func utc(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	c := reflect.New(rv.Type()).Elem()
	c.Set(rv)
	utcWalk(c)
	return c.Interface()
}

func utcWalk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			utcWalk(v.Elem())
		}
	case reflect.Interface:
		if !v.IsNil() && v.CanSet() {
			c := reflect.New(v.Elem().Type()).Elem()
			c.Set(v.Elem())
			utcWalk(c)
			v.Set(c)
		}
	case reflect.Struct:
		if v.Type() == timeType {
			if v.CanSet() {
				v.Set(reflect.ValueOf(v.Interface().(time.Time).UTC()))
			}
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				utcWalk(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		if k := v.Type().Elem().Kind(); k == reflect.Uint8 || k == reflect.String {
			return
		}
		for i := 0; i < v.Len(); i++ {
			utcWalk(v.Index(i))
		}
	case reflect.Map:
		switch v.Type().Elem().Kind() {
		case reflect.Interface, reflect.Struct, reflect.Pointer, reflect.Slice, reflect.Map:
		default:
			return
		}
		for _, k := range v.MapKeys() {
			c := reflect.New(v.Type().Elem()).Elem()
			c.Set(v.MapIndex(k))
			utcWalk(c)
			v.SetMapIndex(k, c)
		}
	}
}

func writeProblem(w http.ResponseWriter, status int, code, detail string, errs ...fieldError) {
	coded := make([]codedFieldError, 0, len(errs))
	for _, e := range errs {
		coded = append(coded, codedFieldError{Field: e.Field, Message: e.Message})
	}
	writeCodedProblem(w, status, code, detail, coded...)
}

func writeCodedProblem(w http.ResponseWriter, status int, code, detail string, errs ...codedFieldError) {
	p := problem{
		Type:   "about:blank",
		Title:  problemTitles[code],
		Status: status,
		Detail: detail,
		Code:   code,
		Errors: errs,
	}
	if p.Title == "" {
		p.Title = http.StatusText(status)
	}
	if ra := w.Header().Get("Retry-After"); ra != "" {
		p.RetryAfterSec, _ = strconv.Atoi(ra)
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "error", err)
	writeProblem(w, http.StatusInternalServerError, "internal", "The request could not be completed.")
}

func notFound(w http.ResponseWriter) {
	writeProblem(w, http.StatusNotFound, "not_found", "The resource does not exist.")
}

func invalid(w http.ResponseWriter, detail string, errs ...fieldError) {
	writeProblem(w, http.StatusBadRequest, "validation", detail, errs...)
}

// requireCSRF enforces the custom header that every mutation must carry.
func requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-NP-CSRF") != "1" {
			writeProblem(w, http.StatusForbidden, "forbidden", "The header X-NP-CSRF is missing.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

const maxBodyBytes = 64 << 10

// decodeBody reads a JSON object with unknown fields rejected.
func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "too_large", "The request body is too large.")
			return false
		}
		invalid(w, "The request body is not valid JSON for this route.")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		invalid(w, "The request body must contain one JSON object.")
		return false
	}
	return true
}

// listParams reads ?limit= and ?cursor= (an offset encoded as a number).
func listParams(r *http.Request) (limit, offset int, ok bool) {
	limit = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, 0, false
		}
		limit = min(n, 200)
	}
	if v := r.URL.Query().Get("cursor"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 1_000_000 {
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

// pageOf builds the page block for an offset list that fetched limit+1 rows.
func pageOf(limit, offset, fetched int, total *int) *pageInfo {
	p := &pageInfo{Limit: limit, Total: total}
	if fetched > limit {
		next := strconv.Itoa(offset + limit)
		p.NextCursor = &next
	}
	return p
}

// ---------------------------------------------------------------------------
// Response cache for public GET routes
// ---------------------------------------------------------------------------

type cachedResponse struct {
	body    []byte
	etag    string
	expires time.Time
}

type responseCache struct {
	ttl time.Duration
	mu  sync.Mutex
	m   map[string]cachedResponse
}

func newResponseCache(ttl time.Duration) *responseCache {
	return &responseCache{ttl: ttl, m: map[string]cachedResponse{}}
}

func (c *responseCache) clear() {
	c.mu.Lock()
	c.m = map[string]cachedResponse{}
	c.mu.Unlock()
}

// servePublic answers a public GET from the cache or from build. Responses
// carry Cache-Control and an ETag as the API contract asks.
func (s *Service) servePublic(w http.ResponseWriter, r *http.Request, key string, build func() (any, *pageInfo, error)) {
	now := s.now()
	ttl := s.cache.ttl
	var entry cachedResponse
	hit := false
	if ttl > 0 {
		s.cache.mu.Lock()
		entry, hit = s.cache.m[key]
		s.cache.mu.Unlock()
		hit = hit && now.Before(entry.expires)
	}
	if !hit {
		data, page, err := build()
		if err != nil {
			var he *httpError
			if errors.As(err, &he) {
				writeProblem(w, he.status, he.code, he.detail)
				return
			}
			s.fail(w, r, err)
			return
		}
		body, err := json.Marshal(envelope{Data: utc(data), Meta: meta{GeneratedAt: now}, Page: page})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		sum := sha256.Sum256(body)
		entry = cachedResponse{body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`, expires: now.Add(ttl)}
		if ttl > 0 {
			s.cache.mu.Lock()
			if len(s.cache.m) > 2000 {
				s.cache.m = map[string]cachedResponse{}
			}
			s.cache.m[key] = entry
			s.cache.mu.Unlock()
		}
	}
	maxAge := int(max(ttl, 5*time.Second) / time.Second)
	w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", min(maxAge, 300)))
	w.Header().Set("ETag", entry.etag)
	if strings.Contains(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(entry.body)
}

// httpError lets a builder answer with a problem instead of data.
type httpError struct {
	status int
	code   string
	detail string
}

func (e *httpError) Error() string { return e.code + ": " + e.detail }

var errNotFound = &httpError{http.StatusNotFound, "not_found", "The resource does not exist."}

// ---------------------------------------------------------------------------
// Fallback rate limiter (fixed window per key)
// ---------------------------------------------------------------------------

type limiter struct {
	mu sync.Mutex
	m  map[string]*window
}

type window struct {
	start time.Time
	count int
}

func newLimiter() *limiter { return &limiter{m: map[string]*window{}} }

// allow reports whether one more event fits into the current minute of key,
// and otherwise the seconds until the window ends.
func (l *limiter) allow(key string, perMinute int, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.m) > 10000 {
		for k, w := range l.m {
			if now.Sub(w.start) >= time.Minute {
				delete(l.m, k)
			}
		}
	}
	w := l.m[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.m[key] = &window{start: now, count: 1}
		return true, 0
	}
	if w.count >= perMinute {
		return false, int(time.Minute-now.Sub(w.start))/int(time.Second) + 1
	}
	w.count++
	return true, 0
}

// rateLimited wraps a signed-in handler with the injected limiter or with the
// fallback, which counts per account.
func (s *Service) rateLimited(key string, perMinute int, next http.Handler) http.Handler {
	if s.deps.RateLimit != nil {
		return s.deps.RateLimit(key, perMinute, next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := r.RemoteAddr
		if s.deps.CurrentUser != nil {
			if u, ok := s.deps.CurrentUser(r); ok {
				who = u.ID
			}
		}
		ok, retry := s.claims.allow(key+"|"+who, perMinute, s.now())
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			writeProblem(w, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
