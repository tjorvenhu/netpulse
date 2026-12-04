package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

func readAll(t *testing.T, r *Response) string {
	t.Helper()
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUserAgent(t *testing.T) {
	cases := []struct{ brand, site, want string }{
		{"NetPulse", "https://netpulse.example", "NetPulse-discovery/1.0 (+https://netpulse.example)"},
		{"My Brand (x)", "", "MyBrandx-discovery/1.0"},
		{"", "", "NetPulse-discovery/1.0"},
	}
	for _, c := range cases {
		if got := UserAgent(c.brand, c.site); got != c.want {
			t.Errorf("UserAgent(%q,%q) = %q, want %q", c.brand, c.site, got, c.want)
		}
	}
}

func TestFetcherSendsUserAgentAndPacesRequests(t *testing.T) {
	var ua atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.Header.Get("User-Agent"))
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	clock := newClock()
	f, rec := testFetcher(t, FetchOptions{MinInterval: 3 * time.Second, Now: clock.Now})
	rec.clock = clock
	for i := 0; i < 3; i++ {
		r, err := f.Get(context.Background(), Request{URL: srv.URL + "/a", NoCache: true})
		if err != nil {
			t.Fatal(err)
		}
		readAll(t, r)
	}
	if got := ua.Load(); got != "NetPulse-discovery/1.0 (+https://netpulse.example)" {
		t.Errorf("User-Agent = %v", got)
	}
	calls := rec.Calls()
	if len(calls) != 2 || calls[0] != 3*time.Second || calls[1] != 3*time.Second {
		t.Errorf("pacing sleeps = %v, want two of 3s", calls)
	}
	if f.Requests != 3 {
		t.Errorf("Requests = %d", f.Requests)
	}
}

func TestFetcherHonorsRetryAfter(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.Header().Set("Retry-After", "11")
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			io.WriteString(w, "done")
		}
	}))
	defer srv.Close()
	f, rec := testFetcher(t, FetchOptions{})
	r, err := f.Get(context.Background(), Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, r); got != "done" {
		t.Errorf("body %q", got)
	}
	calls := rec.Calls()
	if len(calls) != 2 || calls[0] != 7*time.Second || calls[1] != 11*time.Second {
		t.Errorf("sleeps = %v, want [7s 11s]", calls)
	}
}

func TestFetcherGivesUpOnLongRetryAfter(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	f, rec := testFetcher(t, FetchOptions{})
	_, err := f.Get(context.Background(), Request{URL: srv.URL})
	var rl *RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != time.Hour {
		t.Fatalf("err = %v, want RateLimitedError of 1h", err)
	}
	if n.Load() != 1 || len(rec.Calls()) != 0 {
		t.Errorf("requests=%d sleeps=%v, want one request and no sleep", n.Load(), rec.Calls())
	}
}

func TestFetcherBacksOffExponentiallyAndFails(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	f, rec := testFetcher(t, FetchOptions{MaxRetries: 3, BaseBackoff: 2 * time.Second})
	_, err := f.Get(context.Background(), Request{URL: srv.URL})
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusBadGateway {
		t.Fatalf("err = %v", err)
	}
	if n.Load() != 4 {
		t.Errorf("requests = %d, want 4", n.Load())
	}
	calls := rec.Calls()
	if len(calls) != 3 {
		t.Fatalf("sleeps = %v", calls)
	}
	for i, min := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
		if calls[i] < min || calls[i] > min+min/4+time.Millisecond {
			t.Errorf("sleep %d = %v, want %v plus at most a quarter", i, calls[i], min)
		}
	}
}

func TestFetcherDoesNotRetryClientErrors(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	f, _ := testFetcher(t, FetchOptions{})
	_, err := f.Get(context.Background(), Request{URL: srv.URL + "/x?api_key=s3cret&limit=5"})
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 404 || n.Load() != 1 {
		t.Fatalf("err = %v, requests = %d", err, n.Load())
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks a query secret: %v", err)
	}
}

func TestFetcherConditionalRequests(t *testing.T) {
	etag := `"v1"`
	body := "first"
	var conditional atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == etag {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 18:47:00 GMT")
		io.WriteString(w, body)
	}))
	defer srv.Close()
	f, _ := testFetcher(t, FetchOptions{})
	ctx := context.Background()

	r1, err := f.Get(ctx, Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Unchanged || r1.FromCache || readAll(t, r1) != "first" {
		t.Fatalf("first response: %+v", r1)
	}
	// Not committed: a 304 must still hand out the body so a failed run is repeated.
	r2, err := f.Get(ctx, Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Unchanged || !r2.FromCache || readAll(t, r2) != "first" {
		t.Fatalf("second response: unchanged=%v cache=%v", r2.Unchanged, r2.FromCache)
	}
	if err := r2.Commit(); err != nil {
		t.Fatal(err)
	}
	r3, err := f.Get(ctx, Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if !r3.Unchanged || readAll(t, r3) != "first" {
		t.Fatalf("third response: unchanged=%v", r3.Unchanged)
	}
	if conditional.Load() != 2 {
		t.Errorf("conditional requests = %d, want 2", conditional.Load())
	}
	etag, body = `"v2"`, "second"
	r4, err := f.Get(ctx, Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if r4.Unchanged || r4.FromCache || readAll(t, r4) != "second" {
		t.Fatalf("fourth response: unchanged=%v cache=%v", r4.Unchanged, r4.FromCache)
	}
}

func TestFetcherSizeCap(t *testing.T) {
	big := strings.Repeat("x", 5000)
	for _, chunked := range []bool{false, true} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			if chunked {
				w.(http.Flusher).Flush()
			}
			io.WriteString(w, big)
		}))
		f, _ := testFetcher(t, FetchOptions{MaxBytes: 4096})
		_, err := f.Get(context.Background(), Request{URL: srv.URL})
		if !errors.Is(err, ErrResponseTooBig) {
			t.Errorf("chunked=%v: err = %v, want ErrResponseTooBig", chunked, err)
		}
		if n.Load() != 1 {
			t.Errorf("chunked=%v: %d requests, an oversized body must not be retried", chunked, n.Load())
		}
		r, err := f.Get(context.Background(), Request{URL: srv.URL, MaxBytes: 5000})
		if err != nil {
			t.Errorf("chunked=%v: exact cap refused: %v", chunked, err)
		} else {
			r.Body.Close()
		}
		srv.Close()
	}
}

func TestFetcherRefusesPlainHTTPAndPrivateAddresses(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1) }))
	defer srv.Close()
	rec := &sleepRecorder{}

	strict := NewFetcher(FetchOptions{Sleep: rec.Sleep})
	if _, err := strict.Get(context.Background(), Request{URL: srv.URL}); !errors.Is(err, safedial.ErrBlockedURL) {
		t.Errorf("http with default policy: %v", err)
	}
	httpOnly := NewFetcher(FetchOptions{Sleep: rec.Sleep, Policy: safedial.Policy{AllowHTTP: true}})
	if _, err := httpOnly.Get(context.Background(), Request{URL: srv.URL}); !errors.Is(err, safedial.ErrBlockedAddress) {
		t.Errorf("loopback with public-only policy: %v", err)
	}
	if n.Load() != 0 {
		t.Errorf("local server reached %d times", n.Load())
	}
	if len(rec.Calls()) != 0 {
		t.Errorf("a refused address must not be retried: %v", rec.Calls())
	}
}

func TestGetJSONReportsMalformedInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data": [`)
	}))
	defer srv.Close()
	f, _ := testFetcher(t, FetchOptions{})
	var v map[string]any
	if _, err := f.GetJSON(context.Background(), Request{URL: srv.URL}, &v); !errors.Is(err, ErrMalformedSource) {
		t.Fatalf("err = %v, want ErrMalformedSource", err)
	}
}

// In the server container the root file system is read-only and /tmp is not
// writable. Responses must be buffered in the cache directory, also the ones
// fetched without the cache.
func TestFetcherBuffersInCacheDirWithoutWritableTemp(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(v, missing)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	f, _ := testFetcher(t, FetchOptions{CacheDir: filepath.Join(t.TempDir(), "cache")})
	for _, noCache := range []bool{true, false} {
		r, err := f.Get(context.Background(), Request{URL: srv.URL + "/a", NoCache: noCache})
		if err != nil {
			t.Fatalf("NoCache=%v: %v", noCache, err)
		}
		readAll(t, r)
	}
}
