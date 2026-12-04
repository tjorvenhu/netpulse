package geoip

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultUserAgent identifies this software to the data sources. PeeringDB
// asks for a User-Agent "that identifies the unique software you are using,
// rather than just a generic query library name".
const DefaultUserAgent = "netpulse-geoip/1"

// sleepFunc waits for d or until ctx is done. Tests replace it so that
// backoff and request spacing take no real time.
type sleepFunc func(ctx context.Context, d time.Duration) error

func realSleep(ctx context.Context, d time.Duration) error {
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

// httpStatusError is a response with a status the caller did not expect.
type httpStatusError struct {
	Status     int
	RetryAfter time.Duration
	Body       string
}

func (e *httpStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// retryable reports whether another attempt can succeed: the server is
// overloaded or broken, or the connection failed. A 4xx other than 408 and
// 429 is a definite answer.
func retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var se *httpStatusError
	if errors.As(err, &se) {
		return se.Status == http.StatusTooManyRequests || se.Status == http.StatusRequestTimeout || se.Status >= 500
	}
	return true
}

// parseRetryAfter reads a Retry-After header given in seconds or as a date.
func parseRetryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// backoff is the wait before retry number attempt (1 for the first retry):
// base doubled each time, capped, with up to 25 % random spread so that
// several processes do not retry in step. A Retry-After from the server wins
// when it is longer.
func backoff(base, limit time.Duration, attempt int, retryAfter time.Duration) time.Duration {
	d := base << (attempt - 1)
	if d > limit || d <= 0 {
		d = limit
	}
	d += time.Duration(rand.Int64N(int64(d)/4 + 1))
	if retryAfter > d {
		d = retryAfter
	}
	return d
}

// dailyBudget counts requests per UTC day.
type dailyBudget struct {
	mu    sync.Mutex
	limit int
	day   string
	used  int
}

// take reports whether one more request fits into today's budget and counts
// it. A limit of zero or less means no budget.
func (b *dailyBudget) take(now time.Time) bool {
	if b.limit <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	day := now.UTC().Format(time.DateOnly)
	if day != b.day {
		b.day, b.used = day, 0
	}
	if b.used >= b.limit {
		return false
	}
	b.used++
	return true
}

func (b *dailyBudget) usedToday(now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.UTC().Format(time.DateOnly) != b.day {
		return 0
	}
	return b.used
}

// redact removes a secret from a message. HTTP client errors contain the
// request URL, and the IPinfo token travels in the query string.
func redact(msg string, secrets ...string) string {
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "REDACTED")
		}
	}
	return msg
}
