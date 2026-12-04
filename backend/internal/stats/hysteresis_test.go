package stats

import (
	"math"
	"testing"
	"time"
)

func TestHysteresisClassify(t *testing.T) {
	cfg := HysteresisConfig{Enter: 4, Exit: 2}
	tests := []struct {
		v    float64
		want Condition
	}{
		{5, ConditionBad},
		{4, ConditionBad},
		{3.99, ConditionHold},
		{2.01, ConditionHold},
		{2, ConditionGood},
		{0, ConditionGood},
		{-7, ConditionGood},
		{math.NaN(), ConditionHold},
		{math.Inf(1), ConditionBad},
		{math.Inf(-1), ConditionGood},
	}
	for _, tt := range tests {
		if got := cfg.Classify(tt.v); got != tt.want {
			t.Errorf("Classify(%v) = %v, want %v", tt.v, got, tt.want)
		}
	}
	// With Enter == Exit there is no band, and the threshold itself is bad.
	single := HysteresisConfig{Enter: 3, Exit: 3}
	if single.Classify(3) != ConditionBad || single.Classify(2.9) != ConditionGood {
		t.Error("Enter == Exit: threshold must be bad, anything below good")
	}
}

type hStep struct {
	atSec      int
	c          Condition
	want       Transition
	wantActive bool
}

func TestHysteresisSequences(t *testing.T) {
	const (
		good = ConditionGood
		bad  = ConditionBad
		hold = ConditionHold
		none = TransitionNone
		in   = TransitionEntered
		out  = TransitionExited
	)
	cfg := HysteresisConfig{Enter: 1, Exit: 0, MinDuration: 60 * time.Second, RecoveryWindow: 180 * time.Second}
	tests := []struct {
		name  string
		cfg   HysteresisConfig
		steps []hStep
	}{
		{"good data never enters", cfg, []hStep{
			{0, good, none, false}, {60, good, none, false}, {120, hold, none, false}, {180, good, none, false},
		}},
		{"minimum duration", cfg, []hStep{
			{0, bad, none, false}, {30, bad, none, false}, {59, bad, none, false}, {60, bad, in, true}, {120, bad, none, true},
		}},
		{"a single bad observation does not enter", cfg, []hStep{
			{0, bad, none, false}, {60, good, none, false}, {120, bad, none, false}, {180, good, none, false},
		}},
		{"good resets the pending timer", cfg, []hStep{
			{0, bad, none, false}, {30, good, none, false}, {60, bad, none, false}, {119, bad, none, false}, {120, bad, in, true},
		}},
		{"hold resets the pending timer", cfg, []hStep{
			{0, bad, none, false}, {30, hold, none, false}, {60, bad, none, false}, {120, bad, in, true},
		}},
		{"recovery window", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {180, good, none, true}, {299, good, none, true}, {300, good, out, false},
			{360, good, none, false},
		}},
		{"bad resets the recovery timer", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {240, good, none, true}, {250, bad, none, true},
			{260, good, none, true}, {439, good, none, true}, {440, good, out, false},
		}},
		{"missing data is never a recovery", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, hold, none, true}, {600, hold, none, true}, {3600, hold, none, true}, {86400, hold, none, true},
		}},
		{"hold resets the recovery timer", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {240, good, none, true}, {299, hold, none, true},
			{300, good, none, true}, {479, good, none, true}, {480, good, out, false},
		}},
		{"one good observation after a long gap does not exit", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {180, hold, none, true}, {4000, good, none, true}, {4180, good, out, false},
		}},
		{"flapping faster than the recovery window stays one episode", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {180, bad, none, true}, {240, good, none, true}, {300, bad, none, true},
			{360, good, none, true}, {420, good, none, true}, {480, bad, none, true}, {540, bad, none, true},
		}},
		{"re-entry after an exit needs the minimum duration again", cfg, []hStep{
			{0, bad, none, false}, {60, bad, in, true},
			{120, good, none, true}, {300, good, out, false},
			{360, bad, none, false}, {419, bad, none, false}, {420, bad, in, true},
		}},
		{"zero minimum duration enters at once", HysteresisConfig{Enter: 1, RecoveryWindow: 60 * time.Second}, []hStep{
			{0, bad, in, true}, {10, good, none, true}, {70, good, out, false},
		}},
		{"zero recovery window exits at once", HysteresisConfig{Enter: 1, MinDuration: 60 * time.Second}, []hStep{
			{0, bad, none, false}, {60, bad, in, true}, {61, good, out, false},
		}},
	}
	start := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h Hysteresis
			for i, s := range tt.steps {
				now := start.Add(time.Duration(s.atSec) * time.Second)
				got := h.Observe(now, s.c, tt.cfg)
				if got != s.want || h.Active != s.wantActive {
					t.Fatalf("step %d (t=%ds, condition %v): transition %v active %v, want %v and %v",
						i, s.atSec, s.c, got, h.Active, s.want, s.wantActive)
				}
				if h.Active && h.ActiveSince.IsZero() || !h.Active && !h.ActiveSince.IsZero() {
					t.Fatalf("step %d: ActiveSince %v does not match Active %v", i, h.ActiveSince, h.Active)
				}
				if h.Active && !h.PendingSince.IsZero() || !h.Active && !h.ClearSince.IsZero() {
					t.Fatalf("step %d: stale timer in %+v", i, h)
				}
			}
		})
	}
}

func TestHysteresisTimestamps(t *testing.T) {
	cfg := HysteresisConfig{Enter: 1, Exit: 0, MinDuration: time.Minute, RecoveryWindow: 3 * time.Minute}
	t0 := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	var h Hysteresis

	h.Observe(t0, ConditionBad, cfg)
	if !h.PendingSince.Equal(t0) {
		t.Fatalf("PendingSince = %v, want %v", h.PendingSince, t0)
	}
	h.Observe(t0.Add(30*time.Second), ConditionBad, cfg)
	if !h.PendingSince.Equal(t0) {
		t.Fatalf("PendingSince moved to %v", h.PendingSince)
	}
	h.Observe(t0.Add(time.Minute), ConditionBad, cfg)
	if !h.Active || !h.ActiveSince.Equal(t0.Add(time.Minute)) {
		t.Fatalf("ActiveSince = %v, want the time of entry", h.ActiveSince)
	}
	h.Observe(t0.Add(2*time.Minute), ConditionGood, cfg)
	h.Observe(t0.Add(3*time.Minute), ConditionGood, cfg)
	if !h.ClearSince.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("ClearSince = %v, want the first good observation", h.ClearSince)
	}

	// The state is plain data: a copy continues where the original stopped.
	restored := h
	if got := restored.Observe(t0.Add(5*time.Minute), ConditionGood, cfg); got != TransitionExited {
		t.Fatalf("restored state: transition %v, want exit", got)
	}
	if restored != (Hysteresis{}) {
		t.Errorf("after an exit the state should be zero, got %+v", restored)
	}
	if !h.Active {
		t.Error("the original must not change when the copy is used")
	}
}

func TestHysteresisUpdate(t *testing.T) {
	cfg := HysteresisConfig{Enter: 4, Exit: 2, MinDuration: time.Minute, RecoveryWindow: 2 * time.Minute}
	t0 := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	steps := []struct {
		atMin      int
		v          float64
		want       Transition
		wantActive bool
	}{
		{0, 1, TransitionNone, false},
		{1, 5, TransitionNone, false},
		{2, 6, TransitionEntered, true},
		{3, 3, TransitionNone, true}, // inside the band: stays active, no recovery timer
		{4, 1, TransitionNone, true},
		{5, 3, TransitionNone, true}, // band again: recovery timer reset
		{6, 1, TransitionNone, true},
		{7, math.NaN(), TransitionNone, true}, // no data: reset
		{8, 1, TransitionNone, true},
		{9, 2, TransitionNone, true},
		{10, 0, TransitionExited, false},
		{11, 3, TransitionNone, false}, // band while inactive: does not start a pending timer
		{12, 4, TransitionNone, false},
		{13, 3.5, TransitionNone, false}, // band resets the pending timer
		{14, 4, TransitionNone, false},
		{15, 9, TransitionEntered, true},
	}
	var h Hysteresis
	for i, s := range steps {
		got := h.Update(t0.Add(time.Duration(s.atMin)*time.Minute), s.v, cfg)
		if got != s.want || h.Active != s.wantActive {
			t.Fatalf("step %d (minute %d, value %v): transition %v active %v, want %v and %v",
				i, s.atMin, s.v, got, h.Active, s.want, s.wantActive)
		}
	}
}
