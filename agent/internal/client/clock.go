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
//
// The offset is bounded (DefaultMaxOffset unless the operator configured
// another bound): the controller, or anyone who can answer in its name, must
// not be able to move the agent's notion of time far enough to keep an
// expired plan or key alive or to make a plan look newer than it is. A
// sample beyond the bound is clamped, and Observe and Set report it.
type Clock struct {
	base func() time.Time

	mu        sync.Mutex
	offset    time.Duration
	known     bool
	maxOffset time.Duration
	// refused is the last sample that exceeded the bound, zero when the
	// last sample was inside it.
	refused time.Duration
}

// DefaultMaxOffset bounds the offset to the controller unless the operator
// sets NETPULSE_MAX_CLOCK_OFFSET.
const DefaultMaxOffset = 10 * time.Minute

// A sample that differs from the current estimate by more than this replaces
// it at once: the local clock was stepped.
const clockJump = 2 * time.Second

// NewClock returns a clock on top of base, starting with a saved offset. The
// saved offset is held to DefaultMaxOffset like every sample.
func NewClock(base func() time.Time, offset time.Duration, known bool) *Clock {
	if base == nil {
		base = time.Now
	}
	c := &Clock{base: base, known: known, maxOffset: DefaultMaxOffset}
	c.offset, _ = c.clamp(offset)
	return c
}

// SetMaxOffset changes the bound of the offset. It comes from the operator's
// configuration, never from the controller. Zero or less selects
// DefaultMaxOffset. The current offset is held to the new bound.
func (c *Clock) SetMaxOffset(d time.Duration) {
	if d <= 0 {
		d = DefaultMaxOffset
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxOffset = d
	c.offset, _ = c.clamp(c.offset)
}

// MaxOffset returns the bound of the offset.
func (c *Clock) MaxOffset() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxOffset
}

// clamp holds d to the bound. The caller holds mu or owns c alone.
func (c *Clock) clamp(d time.Duration) (time.Duration, bool) {
	switch {
	case d > c.maxOffset:
		return c.maxOffset, true
	case d < -c.maxOffset:
		return -c.maxOffset, true
	}
	return d, false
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

// Expiry returns the time deadlines are judged by: the later of the
// corrected and the uncorrected clock. Whoever moves the offset back cannot
// keep a plan or a key valid beyond what the system clock says, and whoever
// moves it forward only makes things expire sooner.
func (c *Clock) Expiry() time.Time {
	local := c.base()
	c.mu.Lock()
	off := c.offset
	c.mu.Unlock()
	if off > 0 {
		return local.Add(off)
	}
	return local
}

// Offset returns controller time minus local time, and whether it was ever
// measured.
func (c *Clock) Offset() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offset, c.known
}

// Refused returns the measured offset of the last sample if it exceeded the
// bound, and whether it did.
func (c *Clock) Refused() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refused, c.refused != 0
}

// Set replaces the offset, held to the bound. It reports whether the offset
// had to be clamped.
func (c *Clock) Set(offset time.Duration) (clamped bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset, clamped = c.clamp(offset)
	c.known, c.refused = true, 0
	if clamped {
		c.refused = offset
	}
	return clamped
}

// Observe feeds one server timestamp. sent and received are local times
// around the request; the server time is assumed to belong to the middle. It
// reports whether the sample lay beyond the bound and was clamped.
func (c *Clock) Observe(server, sent, received time.Time) (clamped bool) {
	if server.IsZero() || received.Before(sent) {
		return false
	}
	sample := server.Sub(sent.Add(received.Sub(sent) / 2))
	c.mu.Lock()
	defer c.mu.Unlock()
	if bounded, out := c.clamp(sample); out {
		c.offset, c.known, c.refused = bounded, true, sample
		return true
	}
	c.refused = 0
	diff := sample - c.offset
	if !c.known || diff > clockJump || diff < -clockJump {
		c.offset, c.known = sample, true
		return false
	}
	// Smooth the jitter of single round trips.
	c.offset += diff / 4
	return false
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
