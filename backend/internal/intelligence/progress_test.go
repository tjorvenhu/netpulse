package intelligence

import (
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

var noon = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

func clk(minute int) time.Time { return noon.Add(time.Duration(minute) * time.Minute) }

// minutes builds one MinuteCount of 40 measurements per entry, starting at
// 12:<first>. Each entry is the number of failures of that minute.
func minutes(first int, failed ...uint64) Perspective {
	var p Perspective
	for i, f := range failed {
		p.Minutes = append(p.Minutes, MinuteCount{At: clk(first + i), Total: 40, Failed: f})
	}
	return p
}

func availabilitySignal(baseline float64, total, failed uint64) Signal {
	return Signal{Family: anomaly.FamilyAvailability, State: StateFiring, Baseline: baseline,
		Obs: anomaly.Observed{Total: total, Failed: failed}}
}

func TestProgressOnset(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name      string
		family    string
		baseline  float64
		first     int
		failed    []uint64
		onset     int // minute past noon
		lastBad   int
		cumTotal  uint64
		cumFailed uint64
	}{
		// Three failures of 40 at 12:01 are above the per-minute threshold of 5 %,
		// but the outage starts at 12:05.
		{name: "a stray noise minute does not pull the onset forward", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 0, failed: []uint64{0, 3, 0, 0, 0, 28, 28, 28, 28, 28}, onset: 5, lastBad: 10, cumTotal: 200, cumFailed: 140},
		{name: "the same in a window of five minutes", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 1, failed: []uint64{3, 0, 0, 0, 28}, onset: 5, lastBad: 6, cumTotal: 40, cumFailed: 28},
		{name: "noise right before the onset", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 1, failed: []uint64{0, 0, 3, 28, 28}, onset: 4, lastBad: 6, cumTotal: 80, cumFailed: 56},
		{name: "a good minute inside the run does not cut it short", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 0, failed: []uint64{0, 0, 0, 0, 28, 28, 0, 28, 28, 28}, onset: 4, lastBad: 10, cumTotal: 240, cumFailed: 140},
		{name: "bad from the first minute", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 1, failed: []uint64{28, 28, 28, 28, 28}, onset: 1, lastBad: 6, cumTotal: 200, cumFailed: 140},
		{name: "a steady low failure rate", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 1, failed: []uint64{4, 4, 4, 4, 4}, onset: 1, lastBad: 6, cumTotal: 200, cumFailed: 20},
		// The counts end with the last bad minute: the good minutes after it are
		// not part of the problem.
		{name: "good minutes after the failure are not counted", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 3, failed: []uint64{0, 0, 28, 28, 28, 28, 28, 0, 0, 0}, onset: 5, lastBad: 10, cumTotal: 200, cumFailed: 140},
		// No single minute is bad (2.5 % each): the window stands for the anomaly.
		{name: "no bad minute at all", family: anomaly.FamilyAvailability, baseline: 0.99,
			first: 1, failed: []uint64{1, 1, 1, 1, 1}, onset: 1, lastBad: 6, cumTotal: 200, cumFailed: 5},
		// Baseline 90 %: a minute is bad above 20 % failures, 15 % is normal there.
		{name: "the minute threshold follows the baseline", family: anomaly.FamilyAvailability, baseline: 0.90,
			first: 1, failed: []uint64{6, 6, 6, 28, 28}, onset: 4, lastBad: 6, cumTotal: 80, cumFailed: 56},
		{name: "node failures count like availability", family: anomaly.FamilyNode, baseline: 0.99,
			first: 1, failed: []uint64{0, 3, 0, 28, 28}, onset: 4, lastBad: 6, cumTotal: 80, cumFailed: 56},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := minutes(tc.first, tc.failed...)
			sig := availabilitySignal(tc.baseline, 200, 140)
			sig.Family = tc.family
			start, end := clk(tc.first), clk(tc.first+len(tc.failed))
			onset, lastBad, cum, _ := Progress(nil, sig, p, anomaly.Independence{}, start, end, time.Time{}, cfg)
			if !onset.Equal(clk(tc.onset)) {
				t.Errorf("onset = %s, want %s", onset.Format("15:04"), clk(tc.onset).Format("15:04"))
			}
			if !lastBad.Equal(clk(tc.lastBad)) {
				t.Errorf("last bad = %s, want %s", lastBad.Format("15:04"), clk(tc.lastBad).Format("15:04"))
			}
			if !cum.From.Equal(clk(tc.onset)) || !cum.Through.Equal(clk(tc.lastBad)) || cum.Total != tc.cumTotal || cum.Failed != tc.cumFailed {
				t.Errorf("cumulative = %s to %s, %d of %d failed, want %s to %s, %d of %d",
					cum.From.Format("15:04"), cum.Through.Format("15:04"), cum.Failed, cum.Total,
					clk(tc.onset).Format("15:04"), clk(tc.lastBad).Format("15:04"), tc.cumFailed, tc.cumTotal)
			}
		})
	}
}

func TestProgressMinuteThresholdOfDivergence(t *testing.T) {
	// For a divergence the baseline field holds the other family's success
	// rate, so the minute threshold is the plain minimum drop.
	cfg := DefaultConfig()
	p := minutes(6, 6, 6, 6, 6, 6)
	prev := &anomaly.Details{OnsetAt: ptr(clk(2)), LastBadAt: ptr(clk(4)), Cumulative: &anomaly.Cumulative{From: clk(2), Through: clk(4)}}

	sig := availabilitySignal(0.90, 200, 30)
	_, lastBad, _, _ := Progress(prev, sig, p, anomaly.Independence{}, clk(6), clk(11), time.Time{}, cfg)
	if !lastBad.Equal(clk(4)) {
		t.Errorf("availability against a baseline of 90 %%: last bad = %s, want it to stay at 12:04", lastBad.Format("15:04"))
	}
	sig.Family = anomaly.FamilyDivergence
	_, lastBad, _, _ = Progress(prev, sig, p, anomaly.Independence{}, clk(6), clk(11), time.Time{}, cfg)
	if !lastBad.Equal(clk(11)) {
		t.Errorf("divergence: last bad = %s, want 12:11", lastBad.Format("15:04"))
	}
}

func TestProgressCarriesOver(t *testing.T) {
	cfg := DefaultConfig()
	ind := anomaly.Independence{NodesAffected: 28, NodesObserving: 40, ASNsAffected: 12}

	// Pass at 12:10 over 12:05 to 12:10.
	sig := availabilitySignal(0.99, 200, 140)
	onset, lastBad, cum, peak := Progress(nil, sig, minutes(5, 28, 28, 28, 28, 28), ind, clk(5), clk(10), time.Time{}, cfg)
	if !onset.Equal(clk(5)) || !lastBad.Equal(clk(10)) || cum.Total != 200 || cum.Failed != 140 {
		t.Fatalf("first pass: onset %s last bad %s cumulative %+v", onset.Format("15:04"), lastBad.Format("15:04"), cum)
	}
	if !peak.At.Equal(clk(10)) || !near(peak.FailedShare, 0.7, 1e-9) || peak.Total != 200 || peak.Failed != 140 ||
		peak.NodesAffected != 28 || peak.NodesObserving != 40 || peak.ASNsAffected != 12 {
		t.Fatalf("first pass: peak %+v", peak)
	}
	prev := &anomaly.Details{OnsetAt: &onset, LastBadAt: &lastBad, Cumulative: &cum, Peak: &peak}

	// One minute later the window overlaps four minutes: each minute counts once.
	sig = availabilitySignal(0.99, 200, 132)
	onset2, lastBad2, cum2, peak2 := Progress(prev, sig, minutes(6, 28, 28, 28, 28, 20), ind, clk(6), clk(11), time.Time{}, cfg)
	if !onset2.Equal(clk(5)) || !lastBad2.Equal(clk(11)) {
		t.Errorf("second pass: onset %s last bad %s, want 12:05 and 12:11", onset2.Format("15:04"), lastBad2.Format("15:04"))
	}
	if !cum2.From.Equal(clk(5)) || !cum2.Through.Equal(clk(11)) || cum2.Total != 240 || cum2.Failed != 160 {
		t.Errorf("second pass: cumulative %+v, want 160 of 240 through 12:11", cum2)
	}
	if peak2 != peak {
		t.Errorf("second pass: peak %+v, want the worse window of the first pass", peak2)
	}
	prev = &anomaly.Details{OnsetAt: &onset2, LastBadAt: &lastBad2, Cumulative: &cum2, Peak: &peak2}

	// The failure is over: nothing is added and the last bad minute stays.
	sig = availabilitySignal(0.99, 200, 48)
	sig.State = StateOK
	onset3, lastBad3, cum3, _ := Progress(prev, sig, minutes(9, 28, 20, 0, 0, 0), ind, clk(9), clk(14), time.Time{}, cfg)
	if !onset3.Equal(clk(5)) || !lastBad3.Equal(clk(11)) || cum3 != cum2 {
		t.Errorf("after the failure: onset %s last bad %s cumulative %+v, want %+v unchanged", onset3.Format("15:04"), lastBad3.Format("15:04"), cum3, cum2)
	}
	prev = &anomaly.Details{OnsetAt: &onset3, LastBadAt: &lastBad3, Cumulative: &cum3, Peak: &peak2}

	// It comes back before the anomaly closed: the good minutes in between
	// belong to the episode now.
	sig = availabilitySignal(0.99, 200, 160)
	ind.NodesAffected = 32
	_, lastBad4, cum4, peak4 := Progress(prev, sig, minutes(11, 0, 0, 32, 32, 32), ind, clk(11), clk(16), time.Time{}, cfg)
	if !lastBad4.Equal(clk(16)) || !cum4.Through.Equal(clk(16)) || cum4.Total != 440 || cum4.Failed != 256 {
		t.Errorf("after the return: last bad %s cumulative %+v, want 256 of 440 through 12:16", lastBad4.Format("15:04"), cum4)
	}
	if !peak4.At.Equal(clk(16)) || !near(peak4.FailedShare, 0.8, 1e-9) || peak4.NodesAffected != 32 {
		t.Errorf("after the return: peak %+v, want the new worst window", peak4)
	}
}

func TestProgressPeakTie(t *testing.T) {
	cfg := DefaultConfig()
	old := anomaly.Peak{At: clk(10), Total: 200, Failed: 140, FailedShare: 0.7, NodesAffected: 28}
	prev := &anomaly.Details{OnsetAt: ptr(clk(5)), Peak: &old}
	sig := availabilitySignal(0.99, 200, 140)
	_, _, _, same := Progress(prev, sig, minutes(6, 28, 28, 28, 28, 28), anomaly.Independence{NodesAffected: 28}, clk(6), clk(11), time.Time{}, cfg)
	if same != old {
		t.Errorf("an equal window replaced the peak: %+v", same)
	}
	_, _, _, more := Progress(prev, sig, minutes(6, 28, 28, 28, 28, 28), anomaly.Independence{NodesAffected: 30}, clk(6), clk(11), time.Time{}, cfg)
	if !more.At.Equal(clk(11)) || more.NodesAffected != 30 {
		t.Errorf("same share with more nodes: peak %+v, want the newer window", more)
	}
}

func TestProgressLatency(t *testing.T) {
	cfg := DefaultConfig()
	p := minutes(5, 0, 0, 0, 0, 0)
	sig := Signal{Family: anomaly.FamilyLatency, State: StateFiring, Baseline: 20, Obs: anomaly.Observed{Total: 200, P50Ms: ptr(31.0)}}

	onset, lastBad, cum, peak := Progress(nil, sig, p, anomaly.Independence{}, clk(5), clk(10), clk(7), cfg)
	if !onset.Equal(clk(7)) || !lastBad.Equal(clk(10)) {
		t.Errorf("with a hint: onset %s last bad %s, want 12:07 and 12:10", onset.Format("15:04"), lastBad.Format("15:04"))
	}
	if cum.Total != 120 || !cum.From.Equal(clk(7)) || !cum.Through.Equal(clk(10)) {
		t.Errorf("with a hint: cumulative %+v, want the three minutes since the onset", cum)
	}
	if peak.P50Ms == nil || *peak.P50Ms != 31 {
		t.Errorf("peak %+v", peak)
	}
	if onset, _, _, _ := Progress(nil, sig, p, anomaly.Independence{}, clk(5), clk(10), time.Time{}, cfg); !onset.Equal(clk(5)) {
		t.Errorf("without a hint: onset %s, want the start of the window", onset.Format("15:04"))
	}

	prev := &anomaly.Details{OnsetAt: &onset, LastBadAt: &lastBad, Cumulative: &cum, Peak: &peak}
	slower := sig
	slower.Obs.P50Ms = ptr(40.0)
	if _, _, _, pk := Progress(prev, slower, minutes(6, 0, 0, 0, 0, 0), anomaly.Independence{}, clk(6), clk(11), time.Time{}, cfg); pk.P50Ms == nil || *pk.P50Ms != 40 {
		t.Errorf("a slower window must become the peak: %+v", pk)
	}
	faster := sig
	faster.Obs.P50Ms = ptr(25.0)
	faster.State = StateOK
	on, lb, _, pk := Progress(prev, faster, minutes(6, 0, 0, 0, 0, 0), anomaly.Independence{}, clk(6), clk(11), time.Time{}, cfg)
	if pk.P50Ms == nil || *pk.P50Ms != 31 || !lb.Equal(clk(10)) || !on.Equal(clk(7)) {
		t.Errorf("recovering: onset %s last bad %s peak %+v, want everything kept", on.Format("15:04"), lb.Format("15:04"), pk)
	}
}

func TestLatencyOnset(t *testing.T) {
	cfg := DefaultConfig()
	series := func(shiftAt int, before, after float64) []MinuteCount {
		var out []MinuteCount
		for i := 0; i < 30; i++ {
			v := before
			if i >= shiftAt {
				v = after
			}
			// A little jitter, so the scale of the series is not zero.
			v += float64(i%3) * 0.2
			out = append(out, MinuteCount{At: clk(i), Total: 10, LatencySum: v * 10, LatencyCount: 10})
		}
		return out
	}
	if got := LatencyOnset(series(22, 20, 40), cfg); !got.Equal(clk(22)) {
		t.Errorf("onset = %v, want 12:22", got)
	}
	if got := LatencyOnset(series(99, 20, 40), cfg); !got.IsZero() {
		t.Errorf("no shift: onset = %v, want none", got)
	}
	if got := LatencyOnset(series(0, 20, 40), cfg); !got.IsZero() {
		t.Errorf("shift before the series: onset = %v, want none", got)
	}
	gaps := series(22, 20, 40)
	gaps[10].LatencyCount, gaps[23].LatencyCount = 0, 0
	if got := LatencyOnset(gaps, cfg); !got.Equal(clk(22)) {
		t.Errorf("with gaps: onset = %v, want 12:22", got)
	}
	if got := LatencyOnset(nil, cfg); !got.IsZero() {
		t.Errorf("empty: onset = %v", got)
	}
}

// The engine opens and closes anomalies with stats.Hysteresis and the two
// timers of the configuration. This pins the timing at the default cadence.
func TestOpenAndCloseTiming(t *testing.T) {
	cfg := DefaultConfig()
	hcfg := stats.HysteresisConfig{MinDuration: cfg.OpenMinDuration, RecoveryWindow: cfg.Recovery}
	pass := func(i int) time.Time { return noon.Add(time.Duration(i) * cfg.Interval) }

	var h stats.Hysteresis
	if h.Observe(pass(0), stats.ConditionBad, hcfg) != stats.TransitionNone {
		t.Fatal("an anomaly opened on the first firing pass")
	}
	if h.Observe(pass(1), stats.ConditionBad, hcfg) != stats.TransitionEntered {
		t.Fatal("no anomaly after two firing passes in a row")
	}

	// A signal that fires in one pass only never opens anything: the engine
	// forgets the pending state as soon as the candidate is gone.
	h = stats.Hysteresis{}
	h.Observe(pass(0), stats.ConditionBad, hcfg)
	h = stats.Hysteresis{}
	if h.Observe(pass(2), stats.ConditionBad, hcfg) != stats.TransitionNone {
		t.Fatal("two firing passes with a quiet one in between opened an anomaly")
	}

	// Closing: the engine rebuilds the state from the row in every pass.
	observe := func(clear *time.Time, at time.Time, c stats.Condition) (stats.Transition, *time.Time) {
		h := stats.Hysteresis{Active: true, ActiveSince: noon}
		if clear != nil {
			h.ClearSince = *clear
		}
		tr := h.Observe(at, c, hcfg)
		if h.ClearSince.IsZero() {
			return tr, nil
		}
		return tr, ptr(h.ClearSince)
	}
	var clear *time.Time
	var tr stats.Transition
	for i := 10; i <= 12; i++ {
		if tr, clear = observe(clear, pass(i), stats.ConditionGood); tr != stats.TransitionNone || clear == nil || !clear.Equal(pass(10)) {
			t.Fatalf("pass %d: transition %v clear since %v", i, tr, clear)
		}
	}
	// Insufficient data in between is not a recovery: the timer starts again.
	if tr, clear = observe(clear, pass(13), stats.ConditionHold); tr != stats.TransitionNone || clear != nil {
		t.Fatalf("hold: transition %v clear since %v", tr, clear)
	}
	for i := 14; i <= 16; i++ {
		if tr, clear = observe(clear, pass(i), stats.ConditionGood); tr != stats.TransitionNone {
			t.Fatalf("pass %d closed the anomaly after %s", i, pass(i).Sub(pass(14)))
		}
	}
	if tr, _ = observe(clear, pass(17), stats.ConditionGood); tr != stats.TransitionExited {
		t.Fatalf("not closed after %s within bounds", cfg.Recovery)
	}
}
