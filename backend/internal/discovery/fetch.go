package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// FetchOptions configure the HTTP side of one source.
type FetchOptions struct {
	UserAgent string
	// CacheDir holds response bodies and validators. Empty: no conditional
	// requests, bodies go to temporary files.
	CacheDir string
	// MinInterval is the pause between two requests (per source).
	MinInterval time.Duration
	MaxBytes    int64         // response size cap, default 64 MiB
	Timeout     time.Duration // per attempt, default 60 s
	MaxRetries  int           // retries after the first attempt, default 3
	BaseBackoff time.Duration // default 2 s, doubled per retry
	// MaxRetryAfter is the longest Retry-After the fetcher waits for. A longer
	// one ends the request with a RateLimitedError. Default 2 min.
	MaxRetryAfter time.Duration
	Policy        safedial.Policy
	Sleep         func(ctx context.Context, d time.Duration) error
	Now           func() time.Time
	Client        *http.Client // tests
}

// Fetcher is the HTTP client of one source: identifying User-Agent, pacing,
// retry with backoff that honors Retry-After, conditional requests backed by
// an on-disk cache, and a response size cap.
type Fetcher struct {
	o      FetchOptions
	client *http.Client
	mu     sync.Mutex
	next   time.Time
	// Requests counts attempts that reached the network.
	Requests int
}

// HTTPError is a final non-success status.
type HTTPError struct {
	Status int
	URL    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("discovery: GET %s: status %d", e.URL, e.Status)
}

// RateLimitedError says the source asked to come back later than the fetcher
// is willing to wait inside one run.
type RateLimitedError struct {
	URL        string
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("discovery: GET %s: rate limited, retry after %s", e.URL, e.RetryAfter.Round(time.Second))
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// NewFetcher applies the defaults.
func NewFetcher(o FetchOptions) *Fetcher {
	if o.MaxBytes <= 0 {
		o.MaxBytes = 64 << 20
	}
	if o.Timeout <= 0 {
		o.Timeout = 60 * time.Second
	}
	if o.MaxRetries < 0 {
		o.MaxRetries = 0
	} else if o.MaxRetries == 0 {
		o.MaxRetries = 3
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = 2 * time.Second
	}
	if o.MaxRetryAfter <= 0 {
		o.MaxRetryAfter = 2 * time.Minute
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.UserAgent == "" {
		o.UserAgent = UserAgent("", "")
	}
	c := o.Client
	if c == nil {
		policy := o.Policy
		c = &http.Client{
			Transport: policy.Transport(15 * time.Second),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("discovery: too many redirects")
				}
				if _, err := policy.CheckURL(req.URL.String()); err != nil {
					return err
				}
				return nil
			},
		}
	}
	return &Fetcher{o: o, client: c}
}

// UserAgent builds the identifying User-Agent from the brand and the site URL.
func UserAgent(brand, siteURL string) string {
	brand = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return -1
	}, brand)
	if brand == "" {
		brand = "NetPulse"
	}
	ua := brand + "-discovery/1.0"
	if siteURL != "" {
		ua += " (+" + siteURL + ")"
	}
	return ua
}

// Request is one GET.
type Request struct {
	URL    string
	Header http.Header
	// MaxBytes overrides the size cap of the fetcher.
	MaxBytes int64
	// NoCache skips validators and does not keep the body.
	NoCache bool
}

// Response is a fetched or cached body.
type Response struct {
	Status int
	Header http.Header
	// Unchanged is true when the server answered 304 and the cached copy was
	// already processed successfully (see Commit). The body is still readable.
	Unchanged bool
	FromCache bool
	Body      io.ReadCloser
	commit    func() error
}

// Commit marks the cached copy as processed. Until then a 304 is served from
// the cache with Unchanged false, so a run that failed half way is repeated.
func (r *Response) Commit() error {
	if r.commit == nil {
		return nil
	}
	return r.commit()
}

type cacheMeta struct {
	URL          string    `json:"url"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"last_modified,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
	Processed    bool      `json:"processed"`
}

func (f *Fetcher) cachePaths(rawURL string) (meta, body string) {
	sum := sha256.Sum256([]byte(rawURL))
	base := filepath.Join(f.o.CacheDir, hex.EncodeToString(sum[:16]))
	return base + ".json", base + ".body"
}

func readMeta(path string) (cacheMeta, bool) {
	var m cacheMeta
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	return m, true
}

func writeMeta(path string, m cacheMeta) error {
	b, _ := json.Marshal(m)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// redact removes query values from a URL for logs and errors.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(unparsable url)"
	}
	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "key") || strings.Contains(lk, "secret") {
			q.Set(k, "REDACTED")
		}
	}
	u.RawQuery = q.Encode()
	u.User = nil
	return u.String()
}

// SetMinInterval changes the pause between requests, for a connector whose
// limit depends on whether it has a key.
func (f *Fetcher) SetMinInterval(d time.Duration) {
	f.mu.Lock()
	f.o.MinInterval = d
	f.mu.Unlock()
}

func (f *Fetcher) pace(ctx context.Context) error {
	f.mu.Lock()
	now := f.o.Now()
	wait := f.next.Sub(now)
	if wait < 0 {
		wait = 0
	}
	f.next = now.Add(wait + f.o.MinInterval)
	f.Requests++
	f.mu.Unlock()
	if wait > 0 {
		return f.o.Sleep(ctx, wait)
	}
	return ctx.Err()
}

func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// Get fetches a URL. The caller closes the body.
func (f *Fetcher) Get(ctx context.Context, req Request) (*Response, error) {
	if _, err := f.o.Policy.CheckURL(req.URL); err != nil {
		return nil, fmt.Errorf("discovery: %s: %w", redact(req.URL), err)
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = f.o.MaxBytes
	}
	useCache := f.o.CacheDir != "" && !req.NoCache
	var metaPath, bodyPath string
	var meta cacheMeta
	var haveCache bool
	if useCache {
		if err := os.MkdirAll(f.o.CacheDir, 0o700); err != nil {
			return nil, fmt.Errorf("discovery: cache dir: %w", err)
		}
		metaPath, bodyPath = f.cachePaths(req.URL)
		meta, haveCache = readMeta(metaPath)
		if haveCache {
			if _, err := os.Stat(bodyPath); err != nil {
				haveCache = false
			}
		}
	}

	var lastErr error
	for attempt := 0; attempt <= f.o.MaxRetries; attempt++ {
		if err := f.pace(ctx); err != nil {
			return nil, err
		}
		actx, cancel := context.WithTimeout(ctx, f.o.Timeout)
		hreq, err := http.NewRequestWithContext(actx, http.MethodGet, req.URL, nil)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("discovery: request %s: %w", redact(req.URL), err)
		}
		for k, vs := range req.Header {
			for _, v := range vs {
				hreq.Header.Add(k, v)
			}
		}
		hreq.Header.Set("User-Agent", f.o.UserAgent)
		if hreq.Header.Get("Accept") == "" {
			hreq.Header.Set("Accept", "*/*")
		}
		if haveCache {
			if meta.ETag != "" {
				hreq.Header.Set("If-None-Match", meta.ETag)
			}
			if meta.LastModified != "" {
				hreq.Header.Set("If-Modified-Since", meta.LastModified)
			}
		}
		resp, err := f.client.Do(hreq)
		if err != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, safedial.ErrBlockedAddress) || errors.Is(err, safedial.ErrBlockedURL) {
				return nil, fmt.Errorf("discovery: GET %s: %w", redact(req.URL), err)
			}
			lastErr = fmt.Errorf("discovery: GET %s: %w", redact(req.URL), stripURL(err))
			if attempt < f.o.MaxRetries {
				if err := f.o.Sleep(ctx, f.backoff(attempt)); err != nil {
					return nil, err
				}
			}
			continue
		}

		switch {
		case resp.StatusCode == http.StatusNotModified && haveCache:
			safedial.Drain(resp.Body, 1<<16)
			cancel()
			body, err := os.Open(bodyPath)
			if err != nil {
				return nil, fmt.Errorf("discovery: cached body: %w", err)
			}
			m := meta
			return &Response{Status: resp.StatusCode, Header: resp.Header, Unchanged: meta.Processed, FromCache: true, Body: body,
				commit: func() error { m.Processed = true; return writeMeta(metaPath, m) }}, nil

		case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
			r, err := f.store(resp, req.URL, useCache, metaPath, bodyPath, maxBytes)
			cancel()
			if err != nil {
				if errors.Is(err, ErrResponseTooBig) {
					return nil, err
				}
				lastErr = err
				if attempt < f.o.MaxRetries {
					if err := f.o.Sleep(ctx, f.backoff(attempt)); err != nil {
						return nil, err
					}
				}
				continue
			}
			return r, nil

		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			ra, has := parseRetryAfter(resp.Header.Get("Retry-After"), f.o.Now())
			safedial.Drain(resp.Body, 1<<16)
			cancel()
			lastErr = &HTTPError{Status: resp.StatusCode, URL: redact(req.URL)}
			if has && ra > f.o.MaxRetryAfter {
				return nil, &RateLimitedError{URL: redact(req.URL), RetryAfter: ra}
			}
			if attempt < f.o.MaxRetries {
				wait := f.backoff(attempt)
				if has {
					wait = ra
				}
				if err := f.o.Sleep(ctx, wait); err != nil {
					return nil, err
				}
			}
			continue

		default:
			safedial.Drain(resp.Body, 1<<16)
			cancel()
			return nil, &HTTPError{Status: resp.StatusCode, URL: redact(req.URL)}
		}
	}
	return nil, lastErr
}

// stripURL drops the *url.Error wrapper, whose text repeats the full URL.
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func (f *Fetcher) backoff(attempt int) time.Duration {
	d := f.o.BaseBackoff << uint(attempt)
	if d > 5*time.Minute || d <= 0 {
		d = 5 * time.Minute
	}
	return d + time.Duration(rand.Int64N(int64(d)/4+1))
}

type tempBody struct {
	*os.File
	remove bool
}

func (t *tempBody) Close() error {
	err := t.File.Close()
	if t.remove {
		_ = os.Remove(t.File.Name())
	}
	return err
}

func (f *Fetcher) store(resp *http.Response, rawURL string, useCache bool, metaPath, bodyPath string, maxBytes int64) (*Response, error) {
	defer resp.Body.Close()
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: %s announces %d bytes, cap is %d", ErrResponseTooBig, redact(rawURL), resp.ContentLength, maxBytes)
	}
	// The server container has a read-only root file system: /tmp is not
	// writable there, the cache directory on the data volume is.
	dir := os.TempDir()
	if f.o.CacheDir != "" {
		if err := os.MkdirAll(f.o.CacheDir, 0o700); err != nil {
			return nil, fmt.Errorf("discovery: cache dir: %w", err)
		}
		dir = f.o.CacheDir
	}
	tmp, err := os.CreateTemp(dir, "fetch-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("discovery: temp file: %w", err)
	}
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxBytes+1))
	if err == nil && n > maxBytes {
		err = fmt.Errorf("%w: %s, cap is %d bytes", ErrResponseTooBig, redact(rawURL), maxBytes)
	}
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		if errors.Is(err, ErrResponseTooBig) {
			return nil, err
		}
		return nil, fmt.Errorf("discovery: read %s: %w", redact(rawURL), err)
	}
	out := &Response{Status: resp.StatusCode, Header: resp.Header}
	if !useCache || resp.StatusCode != http.StatusOK {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return nil, err
		}
		out.Body = &tempBody{File: tmp, remove: true}
		return out, nil
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return nil, err
	}
	if err := os.Rename(tmp.Name(), bodyPath); err != nil {
		os.Remove(tmp.Name())
		return nil, fmt.Errorf("discovery: cache body: %w", err)
	}
	m := cacheMeta{URL: redact(rawURL), ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), FetchedAt: f.o.Now().UTC()}
	if err := writeMeta(metaPath, m); err != nil {
		return nil, fmt.Errorf("discovery: cache meta: %w", err)
	}
	body, err := os.Open(bodyPath)
	if err != nil {
		return nil, err
	}
	out.Body = body
	out.commit = func() error { m.Processed = true; return writeMeta(metaPath, m) }
	return out, nil
}

// GetJSON fetches and decodes a JSON document. It returns the response for
// Unchanged and Commit; the body is already closed.
func (f *Fetcher) GetJSON(ctx context.Context, req Request, v any) (*Response, error) {
	if req.Header == nil {
		req.Header = http.Header{}
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := f.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrMalformedSource, redact(req.URL), err)
	}
	return resp, nil
}
