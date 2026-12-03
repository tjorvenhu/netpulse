package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

// RIPEstatConfig configures the RIPEstat Data API client.
//
// Facts behind the defaults (checked 2026-12-03, see
// docs/architecture/geolocation.md): no hard request limit, but RIPE NCC asks
// for registration above 1000 requests per day and allows 8 concurrent
// requests per address. network-info is based on RIS dumps taken every 8 h.
type RIPEstatConfig struct {
	BaseURL string // default https://stat.ripe.net
	// SourceApp identifies this installation to RIPE NCC. Letters, digits,
	// hyphen and underscore only.
	SourceApp  string
	HTTPClient *http.Client
	UserAgent  string
	Timeout    time.Duration // per attempt, default 8 s

	RatePerSecond float64 // default 2
	Burst         int     // default 4
	MaxConcurrent int     // default 4
	// DailyLimit is the number of requests per UTC day after which the
	// provider answers ErrUnavailable. Default 1000, negative for no limit.
	DailyLimit int

	CacheSize   int           // default 4096
	CacheTTL    time.Duration // default 8 h
	NegativeTTL time.Duration // default 1 h

	Retries     int           // retries after the first attempt, default 2
	BackoffBase time.Duration // default 500 ms
	BackoffMax  time.Duration // default 10 s

	Now    func() time.Time
	Logger *slog.Logger

	sleep sleepFunc
}

var sourceAppPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// RIPEstat is a Provider for ASN, announced prefix and AS holder name.
type RIPEstat struct {
	cfg     RIPEstatConfig
	limiter *rate.Limiter
	slots   chan struct{}
	budget  dailyBudget
	cache   *lru[string, ripeEntry]
	flight  singleflight.Group

	mu     sync.Mutex
	health healthTracker
}

type ripeEntry struct {
	value any
	err   error
}

// NewRIPEstat returns a client. It makes no request.
func NewRIPEstat(cfg RIPEstatConfig) (*RIPEstat, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://stat.ripe.net"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.SourceApp != "" && !sourceAppPattern.MatchString(cfg.SourceApp) {
		return nil, fmt.Errorf("geoip: ripestat sourceapp %q: only letters, digits, hyphen and underscore are allowed", cfg.SourceApp)
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 8 * time.Second
	}
	if cfg.RatePerSecond <= 0 {
		cfg.RatePerSecond = 2
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 4
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 4
	}
	if cfg.DailyLimit == 0 {
		cfg.DailyLimit = 1000
	}
	if cfg.CacheSize <= 0 {
		cfg.CacheSize = 4096
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 8 * time.Hour
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = time.Hour
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	} else if cfg.Retries == 0 {
		cfg.Retries = 2
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 500 * time.Millisecond
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = 10 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.sleep == nil {
		cfg.sleep = realSleep
	}
	return &RIPEstat{
		cfg:     cfg,
		limiter: rate.NewLimiter(rate.Limit(cfg.RatePerSecond), cfg.Burst),
		slots:   make(chan struct{}, cfg.MaxConcurrent),
		budget:  dailyBudget{limit: cfg.DailyLimit},
		cache:   newLRU[string, ripeEntry](cfg.CacheSize, cfg.Now),
	}, nil
}

// Name implements Provider.
func (r *RIPEstat) Name() string { return SourceRIPEstat }

// Attribution implements Attributor.
func (r *RIPEstat) Attribution() (Attribution, bool) { return AttributionFor(SourceRIPEstat) }

// Health implements Provider.
func (r *RIPEstat) Health() Health {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := Health{
		Provider:    SourceRIPEstat,
		Detail:      fmt.Sprintf("%s, %d requests today", r.cfg.BaseURL, r.budget.usedToday(r.cfg.Now())),
		LastSuccess: r.health.lastSuccess,
		LastFailure: r.health.lastFailure,
		LastError:   r.health.lastError,
	}
	switch {
	case r.health.failures >= 3:
		h.Status = HealthFailing
	case r.health.failures > 0:
		h.Status = HealthDegraded
	case r.health.lastSuccess.IsZero():
		h.Status = HealthUnknown
	default:
		h.Status = HealthOK
	}
	return h
}

// NetworkInfo is the answer of the network-info data call.
type NetworkInfo struct {
	Prefix netip.Prefix // announced prefix containing the address
	ASNs   []uint32     // origin ASNs, more than one for a multi-origin prefix
}

// ASOverview is the answer of the as-overview data call.
type ASOverview struct {
	ASN       uint32
	Holder    string // as RIPEstat gives it: "RIPE-NCC-AS Reseaux IP Europeens ..."
	Handle    string // AS name from the registry: "RIPE-NCC-AS"
	Name      string // description without the handle
	Announced bool
}

// PrefixOverview is the answer of the prefix-overview data call.
type PrefixOverview struct {
	Prefix         netip.Prefix
	Announced      bool
	IsLessSpecific bool // the answer is for an enclosing announced prefix
	Origins        []ASOverview
}

// NetworkInfo returns the announced prefix and origin ASNs of an address.
// ErrNotFound means the address is not routed.
func (r *RIPEstat) NetworkInfo(ctx context.Context, ip netip.Addr) (NetworkInfo, error) {
	v, err := r.call(ctx, "network-info", ip.Unmap().String(), func(raw json.RawMessage) (any, error) {
		var d struct {
			ASNs   []string `json:"asns"`
			Prefix string   `json:"prefix"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if d.Prefix == "" || len(d.ASNs) == 0 {
			return nil, ErrNotFound
		}
		prefix, err := netip.ParsePrefix(d.Prefix)
		if err != nil {
			return nil, fmt.Errorf("prefix %q: %w", d.Prefix, err)
		}
		out := NetworkInfo{Prefix: prefix}
		for _, s := range d.ASNs {
			n, err := strconv.ParseUint(s, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("asn %q: %w", s, err)
			}
			out.ASNs = append(out.ASNs, uint32(n))
		}
		return out, nil
	})
	if err != nil {
		return NetworkInfo{}, err
	}
	return v.(NetworkInfo), nil
}

// ASOverview returns the holder of an AS.
func (r *RIPEstat) ASOverview(ctx context.Context, asn uint32) (ASOverview, error) {
	v, err := r.call(ctx, "as-overview", "AS"+strconv.FormatUint(uint64(asn), 10), func(raw json.RawMessage) (any, error) {
		var d struct {
			Holder    string `json:"holder"`
			Announced bool   `json:"announced"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if d.Holder == "" && !d.Announced {
			return nil, ErrNotFound
		}
		out := ASOverview{ASN: asn, Holder: d.Holder, Announced: d.Announced}
		out.Handle, out.Name = splitHolder(d.Holder)
		return out, nil
	})
	if err != nil {
		return ASOverview{}, err
	}
	return v.(ASOverview), nil
}

// PrefixOverview returns the announced prefix for an address or prefix
// together with its origins and their holders, in one request.
func (r *RIPEstat) PrefixOverview(ctx context.Context, resource string) (PrefixOverview, error) {
	v, err := r.call(ctx, "prefix-overview", resource, func(raw json.RawMessage) (any, error) {
		var d struct {
			Resource       string `json:"resource"`
			Announced      bool   `json:"announced"`
			IsLessSpecific bool   `json:"is_less_specific"`
			ASNs           []struct {
				ASN    uint32 `json:"asn"`
				Holder string `json:"holder"`
			} `json:"asns"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if !d.Announced || len(d.ASNs) == 0 {
			return nil, ErrNotFound
		}
		prefix, err := netip.ParsePrefix(d.Resource)
		if err != nil {
			return nil, fmt.Errorf("resource %q: %w", d.Resource, err)
		}
		out := PrefixOverview{Prefix: prefix, Announced: d.Announced, IsLessSpecific: d.IsLessSpecific}
		for _, a := range d.ASNs {
			o := ASOverview{ASN: a.ASN, Holder: a.Holder, Announced: true}
			o.Handle, o.Name = splitHolder(a.Holder)
			out.Origins = append(out.Origins, o)
		}
		return out, nil
	})
	if err != nil {
		return PrefixOverview{}, err
	}
	return v.(PrefixOverview), nil
}

// Lookup implements Provider: announced prefix and origin from network-info,
// holder name from as-overview. A multi-origin prefix yields its first
// origin. A failing as-overview call does not fail the lookup, the name just
// stays empty.
func (r *RIPEstat) Lookup(ctx context.Context, ip netip.Addr) (Record, error) {
	ni, err := r.NetworkInfo(ctx, ip)
	if err != nil {
		return Record{}, err
	}
	rec := Record{ASN: ni.ASNs[0], Prefix: ni.Prefix, PrefixAnnounced: true}
	if as, err := r.ASOverview(ctx, rec.ASN); err == nil {
		rec.ASName = as.Name
	}
	return rec, nil
}

var handlePattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]*$`)

// splitHolder separates the registry handle from the description in a
// RIPEstat holder string. The two forms seen are "HANDLE Description" (RIPE,
// APNIC, AFRINIC, LACNIC) and "HANDLE - Description" (ARIN). A holder that is
// a single word is both handle and name.
func splitHolder(holder string) (handle, name string) {
	holder = strings.TrimSpace(holder)
	if holder == "" {
		return "", ""
	}
	first, rest, found := strings.Cut(holder, " ")
	if !found || !handlePattern.MatchString(first) {
		return "", holder
	}
	rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "- "))
	if rest == "" {
		return first, first
	}
	return first, rest
}

// call runs one data call through cache, deduplication, budget, rate limit
// and retries. parse turns the data member into the cached value and returns
// ErrNotFound for an empty answer, which is cached for NegativeTTL.
func (r *RIPEstat) call(ctx context.Context, endpoint, resource string, parse func(json.RawMessage) (any, error)) (any, error) {
	key := endpoint + "|" + resource
	if e, ok := r.cache.Get(key); ok {
		return e.value, e.err
	}
	v, err, _ := r.flight.Do(key, func() (any, error) {
		if e, ok := r.cache.Get(key); ok {
			return e.value, e.err
		}
		raw, err := r.fetch(ctx, endpoint, resource)
		if err != nil {
			var se *httpStatusError
			if errors.As(err, &se) && !retryable(err) {
				// The API refused the resource itself. Asking again within
				// the hour gives the same answer.
				err = fmt.Errorf("%w: ripestat %s: %v", ErrNotFound, endpoint, err)
				r.cache.Put(key, ripeEntry{err: err}, r.cfg.NegativeTTL)
			}
			return nil, err
		}
		value, err := parse(raw)
		switch {
		case errors.Is(err, ErrNotFound):
			r.cache.Put(key, ripeEntry{err: ErrNotFound}, r.cfg.NegativeTTL)
			return nil, ErrNotFound
		case err != nil:
			err = fmt.Errorf("geoip: ripestat %s: unexpected response: %w", endpoint, err)
			r.noteFailure(err)
			return nil, err
		}
		r.cache.Put(key, ripeEntry{value: value}, r.cfg.CacheTTL)
		return value, nil
	})
	return v, err
}

type ripeEnvelope struct {
	Status     string          `json:"status"`
	StatusCode int             `json:"status_code"`
	Messages   [][]string      `json:"messages"`
	Data       json.RawMessage `json:"data"`
}

// errorText joins the messages of type "error" of a response.
func (e ripeEnvelope) errorText() string {
	var parts []string
	for _, m := range e.Messages {
		if len(m) == 2 && m[0] == "error" {
			parts = append(parts, m[1])
		}
	}
	return strings.Join(parts, "; ")
}

func (r *RIPEstat) fetch(ctx context.Context, endpoint, resource string) (json.RawMessage, error) {
	q := url.Values{"resource": {resource}}
	if r.cfg.SourceApp != "" {
		q.Set("sourceapp", r.cfg.SourceApp)
	}
	target := r.cfg.BaseURL + "/data/" + endpoint + "/data.json?" + q.Encode()

	var lastErr error
	for attempt := 0; attempt <= r.cfg.Retries; attempt++ {
		if attempt > 0 {
			var retryAfter time.Duration
			var se *httpStatusError
			if errors.As(lastErr, &se) {
				retryAfter = se.RetryAfter
			}
			if err := r.cfg.sleep(ctx, backoff(r.cfg.BackoffBase, r.cfg.BackoffMax, attempt, retryAfter)); err != nil {
				return nil, err
			}
		}
		if !r.budget.take(r.cfg.Now()) {
			err := fmt.Errorf("%w: ripestat daily budget of %d requests is used up", ErrUnavailable, r.cfg.DailyLimit)
			r.noteFailure(err)
			return nil, err
		}
		now := r.cfg.Now()
		if err := r.cfg.sleep(ctx, r.limiter.ReserveN(now, 1).DelayFrom(now)); err != nil {
			return nil, err
		}
		raw, err := r.attempt(ctx, target)
		if err == nil {
			r.mu.Lock()
			r.health.ok(r.cfg.Now())
			r.mu.Unlock()
			return raw, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retryable(err) {
			break
		}
		r.cfg.Logger.Debug("ripestat request failed", "endpoint", endpoint, "attempt", attempt+1, "error", err)
	}
	var se *httpStatusError
	if errors.As(lastErr, &se) && !retryable(lastErr) {
		// A refused resource is not a failure of the service.
		return nil, lastErr
	}
	err := fmt.Errorf("%w: ripestat %s: %w", ErrUnavailable, endpoint, lastErr)
	r.noteFailure(err)
	return nil, err
}

func (r *RIPEstat) attempt(ctx context.Context, target string) (json.RawMessage, error) {
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", r.cfg.UserAgent)
	resp, err := r.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var env ripeEnvelope
	decodeErr := json.Unmarshal(body, &env)
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{
			Status:     resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), r.cfg.Now()),
			Body:       env.errorText(),
		}
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode response: %w", decodeErr)
	}
	switch env.Status {
	case "ok":
		return env.Data, nil
	case "maintenance":
		return nil, &httpStatusError{Status: http.StatusServiceUnavailable, Body: "maintenance"}
	default:
		status := env.StatusCode
		if status < 400 {
			status = http.StatusBadGateway
		}
		return nil, &httpStatusError{Status: status, Body: env.errorText()}
	}
}

func (r *RIPEstat) noteFailure(err error) {
	r.mu.Lock()
	r.health.fail(r.cfg.Now(), err)
	r.mu.Unlock()
}
