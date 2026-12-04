package client

import (
	"math/rand/v2"
	"sync"
	"time"
)

// Clock is the local clock corrected by the offset to the controller. The
// correction keeps request timestamps inside the controller's replay window
// and makes result timestamps comparable between nodes. It never touches the
// system clock.
type Clock struct {
	base func() time.Time

	mu     sync.Mutex
	offset time.Duration
	known  bool
}

// A sample that differs from the current estimate by more than this replaces
// it at once: the local clock was stepped.
const clockJump = 2 * time.Second

// NewClock returns a clock on top of base, starting with a saved offset.
func NewClock(base func() time.Time, offset time.Duration, known bool) *Clock {
	if base == nil {
		base = time.Now
	}
	return &Clock{base: base, offset: offset, known: known}
}

// Local returns the uncorrected local time.
func (c *Clock) Local() time.Time { return c.base() }

// Now returns the local time corrected by the known offset.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	off := c.offset
	c.mu.Unlock()
	return c.base().Add(off)
}

// Offset returns controller time minus local time, and whether it was ever
// measured.
func (c *Clock) Offset() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offset, c.known
}

// Set replaces the offset.
func (c *Clock) Set(offset time.Duration) {
	c.mu.Lock()
	c.offset, c.known = offset, true
	c.mu.Unlock()
}

// Observe feeds one server timestamp. sent and received are local times
// around the request; the server time is assumed to belong to the middle.
func (c *Clock) Observe(server, sent, received time.Time) {
	if server.IsZero() || received.Before(sent) {
		return
	}
	sample := server.Sub(sent.Add(received.Sub(sent) / 2))
	c.mu.Lock()
	defer c.mu.Unlock()
	diff := sample - c.offset
	if !c.known || diff > clockJump || diff < -clockJump {
		c.offset, c.known = sample, true
		return
	}
	// Smooth the jitter of single round trips.
	c.offset += diff / 4
}

// Backoff computes retry delays: exponential growth with full jitter, capped.
type Backoff struct {
	Base time.Duration // ceiling of the first delay
	Max  time.Duration // ceiling of every delay
	Min  time.Duration // floor, so that a retry is never immediate

	attempt int
}

// Next returns the delay before the next attempt.
func (b *Backoff) Next() time.Duration {
	ceiling := b.Max
	if b.attempt < 30 {
		if c := b.Base << b.attempt; c > 0 && c < b.Max {
			ceiling = c
		}
	}
	b.attempt++
	d := b.Min
	if ceiling > 0 {
		d = max(d, rand.N(ceiling+1))
	}
	return d
}

// Reset is called after a success.
func (b *Backoff) Reset() { b.attempt = 0 }

// Attempt returns how many delays were handed out since the last Reset.
func (b *Backoff) Attempt() int { return b.attempt }
