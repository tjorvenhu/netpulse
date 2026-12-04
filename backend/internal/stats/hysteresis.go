package stats

import (
	"math"
	"time"
)

// Condition is one observation as the hysteresis sees it.
type Condition int

const (
	// ConditionHold is a value inside the band between Exit and Enter, or
	// no usable data. It neither enters nor recovers.
	ConditionHold Condition = iota
	ConditionGood
	ConditionBad
)

// Transition is what an observation changed.
type Transition int

const (
	TransitionNone Transition = iota
	TransitionEntered
	TransitionExited
)

// HysteresisConfig holds the thresholds and the two timers.
type HysteresisConfig struct {
	Enter, Exit    float64       // value >= Enter is bad, value <= Exit is good, in between holds (Enter >= Exit)
	MinDuration    time.Duration // bad for at least this long before entering
	RecoveryWindow time.Duration // good for at least this long before exiting
}

// Classify maps a value to a condition. NaN holds.
func (c HysteresisConfig) Classify(v float64) Condition {
	switch {
	case math.IsNaN(v):
		return ConditionHold
	case v >= c.Enter:
		return ConditionBad
	case v <= c.Exit:
		return ConditionGood
	}
	return ConditionHold
}

// Hysteresis is plain data so callers can persist it.
type Hysteresis struct {
	Active       bool
	ActiveSince  time.Time
	PendingSince time.Time // zero when not pending
	ClearSince   time.Time // zero when not clearing
}

// Observe feeds one observation. Both timers need an unbroken run: a Hold
// (missing data, or a value inside the band) resets the pending timer and
// the recovery timer, so missing data is never a recovery.
func (h *Hysteresis) Observe(now time.Time, c Condition, cfg HysteresisConfig) Transition {
	if !h.Active {
		h.ClearSince = time.Time{}
		if c != ConditionBad {
			h.PendingSince = time.Time{}
			return TransitionNone
		}
		if h.PendingSince.IsZero() {
			h.PendingSince = now
		}
		if now.Sub(h.PendingSince) < cfg.MinDuration {
			return TransitionNone
		}
		h.Active = true
		h.ActiveSince = now
		h.PendingSince = time.Time{}
		return TransitionEntered
	}

	h.PendingSince = time.Time{}
	if c != ConditionGood {
		h.ClearSince = time.Time{}
		return TransitionNone
	}
	if h.ClearSince.IsZero() {
		h.ClearSince = now
	}
	if now.Sub(h.ClearSince) < cfg.RecoveryWindow {
		return TransitionNone
	}
	h.Active = false
	h.ActiveSince = time.Time{}
	h.ClearSince = time.Time{}
	return TransitionExited
}

// Update classifies v and feeds it to Observe.
func (h *Hysteresis) Update(now time.Time, v float64, cfg HysteresisConfig) Transition {
	return h.Observe(now, cfg.Classify(v), cfg)
}
