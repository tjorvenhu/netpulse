package intelligence

import (
	"math"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

func est(loc, scale float64, n int) stats.Estimate {
	return stats.Estimate{Location: loc, Scale: scale, N: n, Level: stats.LevelHourOfWeek}
}

// win is a window with counts only: no latency, no loss.
func win(total, ok uint64) WindowStats {
	w := EmptyWindow()
	w.Total, w.OK = total, ok
	return w
}

func withRecent(w WindowStats, total, ok uint64) WindowStats {
	w.RecentTotal, w.RecentOK = total, ok
	return w
}

func targetKey(typ string) SeriesKey {
	return SeriesKey{Kind: KindTarget, TargetID: uuid.MustParse("018f0000-0000-7000-8000-000000000001"), Type: typ}
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestEvaluateAvailability(t *testing.T) {
	cfg := DefaultConfig()
	healthy := SeriesBaseline{Known: true, Success: est(0.99, 0, 3)}
	noisy := SeriesBaseline{Known: true, Success: est(0.90, 0.05, 3)}
	steady := SeriesBaseline{Known: true, Success: est(0.90, 0, 3)}
	warm := SeriesBaseline{Known: true, Success: est(0.99, 0, 3), WarmUp: true}

	tests := []struct {
		name   string
		typ    string
		w      WindowStats
		b      SeriesBaseline
		state  State
		reason string
		rule   string
		kind   string
		impact string
		hard   bool
	}{
		{name: "seven samples are not judged", typ: "icmp", w: win(7, 0), b: healthy, state: StateInsufficient, reason: "too_few_samples"},
		{name: "eight samples are judged", typ: "icmp", w: win(8, 0), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindUnreachable, impact: anomaly.ImpactOutage},
		{name: "all good", typ: "icmp", w: win(100, 100), b: healthy, state: StateOK,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		{name: "clear drop", typ: "icmp", w: win(100, 60), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		// 93 % is below the bound of 94 %, but the Wilson interval reaches 97 %.
		{name: "below the bound only by point estimate", typ: "icmp", w: win(100, 93), b: healthy, state: StateOK,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		// Baseline 90 %: the bound is 85 % for a steady series and 75 % for one
		// with a robust scale of 5 points. The Wilson interval of 70 of 100 ends at 80 %.
		{name: "steady baseline, drop beyond min drop", typ: "icmp", w: win(100, 70), b: steady, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		{name: "noisy baseline widens the bound", typ: "icmp", w: win(100, 70), b: noisy, state: StateOK,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		{name: "half failed is an outage", typ: "icmp", w: win(100, 50), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactOutage},
		{name: "five percent success is unreachable", typ: "dns", w: win(100, 5), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindUnreachable, impact: anomaly.ImpactOutage},
		{name: "dns kind", typ: "dns", w: win(100, 60), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindDNSFailure, impact: anomaly.ImpactDegraded},
		{name: "tls kind", typ: "tls", w: win(100, 60), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindTLSFailure, impact: anomaly.ImpactDegraded},
		{name: "recent part recovered", typ: "icmp", w: withRecent(win(100, 60), 40, 40), b: healthy, state: StateOK,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		{name: "recent part still bad", typ: "icmp", w: withRecent(win(100, 60), 40, 20), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		// One failure among five recent measurements is 80 % by point estimate,
		// which is below the bound. It must not keep the signal alive.
		{name: "one noise failure in a small recent part", typ: "icmp", w: withRecent(win(100, 60), 5, 4), b: healthy, state: StateOK,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},
		{name: "recent part too small to be consulted", typ: "icmp", w: withRecent(win(100, 60), 2, 2), b: healthy, state: StateFiring,
			rule: "success_rate_below_baseline", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded},

		{name: "warm-up, near total failure", typ: "icmp", w: win(100, 5), b: warm, state: StateFiring,
			rule: "hard_failure", kind: anomaly.KindUnreachable, impact: anomaly.ImpactOutage, hard: true},
		{name: "warm-up, a drop that a baseline would catch", typ: "icmp", w: win(100, 60), b: warm, state: StateOK,
			rule: "hard_failure", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded, hard: true},
		{name: "warm-up, mostly failing but not near total", typ: "icmp", w: win(100, 30), b: warm, state: StateInsufficient, reason: "no_baseline",
			rule: "hard_failure", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactOutage, hard: true},
		{name: "warm-up, failure already over", typ: "icmp", w: withRecent(win(100, 5), 10, 8), b: warm, state: StateOK,
			rule: "hard_failure", kind: anomaly.KindUnreachable, impact: anomaly.ImpactOutage, hard: true},
		{name: "no baseline, near total failure", typ: "icmp", w: win(100, 0), b: SeriesBaseline{}, state: StateFiring,
			rule: "hard_failure", kind: anomaly.KindUnreachable, impact: anomaly.ImpactOutage, hard: true},
		{name: "no baseline, drop", typ: "icmp", w: win(100, 80), b: SeriesBaseline{}, state: StateOK,
			rule: "hard_failure", kind: anomaly.KindSuccessRateDrop, impact: anomaly.ImpactDegraded, hard: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := EvaluateSeries(targetKey(tc.typ), tc.w, tc.b, cfg)
			sig := ev.Availability
			if sig.State != tc.state || sig.Reason != tc.reason {
				t.Fatalf("state %s reason %q, want %s %q (%s)", sig.State, sig.Reason, tc.state, tc.reason, sig.Explanation)
			}
			if sig.Family != anomaly.FamilyAvailability || sig.Metric != "success_rate" {
				t.Errorf("family %q metric %q", sig.Family, sig.Metric)
			}
			if tc.rule == "" {
				return
			}
			if sig.Rule != tc.rule || sig.Kind != tc.kind || sig.Impact != tc.impact || sig.HardFailure != tc.hard {
				t.Errorf("rule %q kind %q impact %q hard %v, want %q %q %q %v", sig.Rule, sig.Kind, sig.Impact, sig.HardFailure, tc.rule, tc.kind, tc.impact, tc.hard)
			}
			if sig.Explanation == "" || len(sig.Thresholds) == 0 {
				t.Errorf("not explainable: %q %v", sig.Explanation, sig.Thresholds)
			}
			if sig.Obs.Total != tc.w.Total || sig.Obs.Failed != tc.w.Total-tc.w.OK || sig.Obs.SuccessRate == nil {
				t.Errorf("observed block: %+v", sig.Obs)
			}
		})
	}
}

func TestEvaluateAvailabilityNumbers(t *testing.T) {
	cfg := DefaultConfig()
	w := win(100, 60)
	w.Errors = map[string]uint64{"": 60, "timeout": 30, "dns_servfail": 10}
	sig := EvaluateSeries(targetKey("dns"), w, SeriesBaseline{Known: true, Success: est(0.90, 0.02, 4)}, cfg).Availability

	// bound = 0.90 - max(0.05, 3 * 0.02) = 0.84
	if got := sig.Thresholds["bound"]; !near(got, 0.84, 1e-9) {
		t.Errorf("bound = %v, want 0.84", got)
	}
	if !near(sig.Observed, 0.6, 1e-9) || !near(sig.Baseline, 0.9, 1e-9) {
		t.Errorf("observed %v baseline %v", sig.Observed, sig.Baseline)
	}
	// Robust z with the scale of the baseline: (0.6 - 0.9) / 0.02.
	if !near(sig.Deviation, -15, 1e-6) {
		t.Errorf("deviation = %v, want -15", sig.Deviation)
	}
	if !near(sig.Effect, 1.0/3, 1e-9) {
		t.Errorf("effect = %v, want one third of the baseline lost", sig.Effect)
	}
	lo, hi := stats.Wilson(60, 100, cfg.WilsonZ)
	if sig.Obs.SuccessLow == nil || sig.Obs.SuccessHigh == nil || *sig.Obs.SuccessLow != lo || *sig.Obs.SuccessHigh != hi {
		t.Errorf("wilson interval in the observed block: %+v, want %v %v", sig.Obs, lo, hi)
	}
	if !near(hi, 0.7163, 5e-4) {
		t.Errorf("upper end of the interval = %v, want about 0.716", hi)
	}
	if sig.Base == nil || sig.Base.Level != "hour_of_week" || sig.Base.Samples != 4 || !near(sig.Base.Scale, 0.02, 1e-9) {
		t.Errorf("baseline reference: %+v", sig.Base)
	}
	if len(sig.ErrorClasses) != 2 || sig.ErrorClasses["timeout"] != 30 || sig.ErrorClasses["dns_servfail"] != 10 {
		t.Errorf("error classes: %v (the empty class is success and must be dropped)", sig.ErrorClasses)
	}

	// A baseline without spread gets the scale floor of half a point, not zero.
	sig = EvaluateSeries(targetKey("dns"), w, SeriesBaseline{Known: true, Success: est(0.99, 0, 3)}, cfg).Availability
	if !near(sig.Thresholds["bound"], 0.94, 1e-9) || !near(sig.Base.Scale, successScaleFloor, 1e-12) || !near(sig.Deviation, -0.39/successScaleFloor, 1e-6) {
		t.Errorf("floored scale: bound %v scale %v z %v", sig.Thresholds["bound"], sig.Base.Scale, sig.Deviation)
	}
}

func TestAvailabilityKindHTTP(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name string
		errs map[string]uint64
		want string
	}{
		{"mostly tls errors", map[string]uint64{"tls_handshake": 30, "http_5xx": 10}, anomaly.KindTLSFailure},
		{"half tls errors", map[string]uint64{"tls_cert_expired": 20, "timeout": 20}, anomaly.KindTLSFailure},
		{"mostly http errors", map[string]uint64{"tls_handshake": 10, "http_5xx": 30}, anomaly.KindHTTPFailure},
		{"no classes", nil, anomaly.KindHTTPFailure},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := win(100, 60)
			w.Errors = tc.errs
			sig := EvaluateSeries(targetKey("http"), w, SeriesBaseline{Known: true, Success: est(0.99, 0, 3)}, cfg).Availability
			if sig.Kind != tc.want {
				t.Errorf("kind = %s, want %s", sig.Kind, tc.want)
			}
		})
	}
}

func TestEvaluateCoverage(t *testing.T) {
	cfg := DefaultConfig()
	// 20 per minute: 100 expected in the window of five minutes.
	b := SeriesBaseline{Known: true, Success: est(0.99, 0, 3), P50: est(20, 1, 3), P95: est(40, 2, 3), Loss: est(0.5, 0, 3), VolumePerMin: 20}
	full := func(total, ok uint64) WindowStats {
		w := win(total, ok)
		w.LatencyN, w.P50, w.P95, w.Loss = total, 20, 40, 0.5
		return w
	}

	t.Run("collapsed", func(t *testing.T) {
		ev := EvaluateSeries(targetKey("icmp"), full(24, 0), b, cfg)
		if ev.Coverage.State != StateFiring || ev.Coverage.Kind != anomaly.KindCoverageDrop || ev.Coverage.Rule != "volume_collapse" {
			t.Fatalf("coverage: %s %s %s", ev.Coverage.State, ev.Coverage.Kind, ev.Coverage.Rule)
		}
		if !near(ev.Coverage.Effect, 0.76, 1e-9) || !near(ev.Coverage.Baseline, 100, 1e-9) || ev.Coverage.Observed != 24 {
			t.Errorf("coverage numbers: effect %v baseline %v observed %v", ev.Coverage.Effect, ev.Coverage.Baseline, ev.Coverage.Observed)
		}
		// All 24 measurements failed, but a collapsed series says nothing about the target.
		for name, sig := range map[string]Signal{"availability": ev.Availability, "latency": ev.Latency, "loss": ev.Loss} {
			if sig.State != StateInsufficient || sig.Reason != "volume_collapsed" {
				t.Errorf("%s: %s %q, want insufficient volume_collapsed", name, sig.State, sig.Reason)
			}
		}
	})
	t.Run("a quarter of the volume is enough", func(t *testing.T) {
		ev := EvaluateSeries(targetKey("icmp"), full(25, 25), b, cfg)
		if ev.Coverage.State != StateOK || ev.Availability.State != StateOK {
			t.Errorf("coverage %s availability %s", ev.Coverage.State, ev.Availability.State)
		}
	})
	t.Run("small series are never reported as collapsed", func(t *testing.T) {
		small := b
		small.VolumePerMin = 3.8 // 19 expected, below coverage_min_expected
		ev := EvaluateSeries(targetKey("icmp"), full(0, 0), small, cfg)
		if ev.Coverage.State != StateInsufficient || ev.Coverage.Reason != "expected_volume_unknown" {
			t.Errorf("coverage %s %q", ev.Coverage.State, ev.Coverage.Reason)
		}
		if ev.Availability.Reason != "too_few_samples" {
			t.Errorf("availability reason %q", ev.Availability.Reason)
		}
	})
	t.Run("unknown series", func(t *testing.T) {
		ev := EvaluateSeries(targetKey("icmp"), full(0, 0), SeriesBaseline{VolumePerMin: 20}, cfg)
		if ev.Coverage.State != StateInsufficient {
			t.Errorf("coverage %s for a series without a model", ev.Coverage.State)
		}
	})
}

func TestEvaluateLatency(t *testing.T) {
	cfg := DefaultConfig()
	lat := func(p50, p95 float64) WindowStats {
		w := win(100, 100)
		w.LatencyN, w.P50, w.P95 = 100, p50, p95
		return w
	}
	recent := func(w WindowStats, p50, p95 float64) WindowStats {
		w.RecentTotal, w.RecentOK, w.RecentP50, w.RecentP95 = 40, 40, p50, p95
		return w
	}
	base := func(p50, s50, p95, s95 float64) SeriesBaseline {
		return SeriesBaseline{Known: true, Success: est(0.99, 0, 3), P50: est(p50, s50, 3), P95: est(p95, s95, 3)}
	}
	few := lat(30, 60)
	few.LatencyN = 7
	nan := lat(math.NaN(), math.NaN())
	warm := base(20, 0, 40, 0)
	warm.WarmUp = true

	tests := []struct {
		name   string
		w      WindowStats
		b      SeriesBaseline
		state  State
		reason string
		metric string
		z      float64 // expected deviation, NaN to skip
	}{
		// Scale floor: max(0.5 ms, 5 % of 20 ms) = 1 ms.
		{name: "median up by half", w: lat(30, 40), b: base(20, 0, 40, 0), state: StateFiring, metric: "latency_p50", z: 10},
		{name: "relative change too small", w: lat(25, 40), b: base(20, 0, 40, 0), state: StateOK, metric: "latency_p50", z: 5},
		{name: "relative change exactly at the minimum", w: lat(26, 40), b: base(20, 0, 40, 0), state: StateFiring, metric: "latency_p50", z: 6},
		// Baseline 4 ms: floor 0.5 ms, doubling is 4 ms, below the absolute minimum of 5 ms.
		{name: "absolute change too small", w: lat(8, 10), b: base(4, 0, 10, 0), state: StateOK, metric: "latency_p50", z: 8},
		{name: "absolute change large enough", w: lat(9, 10), b: base(4, 0, 10, 0), state: StateFiring, metric: "latency_p50", z: 10},
		{name: "within the usual spread", w: lat(30, 40), b: base(20, 5, 40, 5), state: StateOK, metric: "latency_p50", z: 2},
		// Without the relative floor a scale of 0.1 ms would give z 310.
		{name: "floor keeps z finite and modest", w: lat(131, 150), b: base(100, 0.1, 150, 0.1), state: StateFiring, metric: "latency_p50", z: 6.2},
		{name: "only the tail moved", w: lat(21, 80), b: base(20, 0, 40, 0), state: StateFiring, metric: "latency_p95", z: 20},
		{name: "median recovered in the recent part", w: recent(lat(30, 40), 21, 40), b: base(20, 0, 40, 0), state: StateOK, metric: "latency_p50", z: 10},
		{name: "median still high in the recent part", w: recent(lat(30, 40), 29, 40), b: base(20, 0, 40, 0), state: StateFiring, metric: "latency_p50", z: 10},
		{name: "tail recovered in the recent part", w: recent(lat(21, 80), 21, 42), b: base(20, 0, 40, 0), state: StateOK, metric: "latency_p95", z: 20},
		{name: "faster is not an anomaly", w: lat(10, 20), b: base(20, 0, 40, 0), state: StateOK, metric: "latency_p50", z: -10},
		{name: "too few latency values", w: few, b: base(20, 0, 40, 0), state: StateInsufficient, reason: "too_few_samples"},
		{name: "no latency in the window", w: nan, b: base(20, 0, 40, 0), state: StateInsufficient, reason: "too_few_samples"},
		{name: "no baseline", w: lat(30, 40), b: SeriesBaseline{Known: true}, state: StateInsufficient, reason: "no_baseline"},
		{name: "warm-up", w: lat(30, 40), b: warm, state: StateInsufficient, reason: "no_baseline"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig := EvaluateSeries(targetKey("icmp"), tc.w, tc.b, cfg).Latency
			if sig.State != tc.state || sig.Reason != tc.reason {
				t.Fatalf("state %s reason %q, want %s %q (%s)", sig.State, sig.Reason, tc.state, tc.reason, sig.Explanation)
			}
			if tc.metric == "" {
				return
			}
			if sig.Metric != tc.metric || sig.Latency == nil || sig.Latency.Metric != tc.metric || sig.Rule != "latency_level_shift" {
				t.Errorf("metric %q details %+v rule %q", sig.Metric, sig.Latency, sig.Rule)
			}
			if !near(sig.Deviation, tc.z, 1e-6) {
				t.Errorf("deviation = %v, want %v", sig.Deviation, tc.z)
			}
			if sig.Kind != anomaly.KindLatencyShift || sig.Impact != anomaly.ImpactDegraded || sig.Explanation == "" {
				t.Errorf("kind %q impact %q explanation %q", sig.Kind, sig.Impact, sig.Explanation)
			}
		})
	}

	sig := EvaluateSeries(targetKey("icmp"), lat(131, 150), base(100, 0.1, 150, 0.1), cfg).Latency
	if !near(sig.Base.Scale, 5, 1e-9) || !near(sig.Latency.RelChange, 0.31, 1e-9) || !near(sig.Latency.AbsChangeMs, 31, 1e-9) || !near(sig.Effect, 0.31, 1e-9) {
		t.Errorf("scale %v rel %v abs %v effect %v", sig.Base.Scale, sig.Latency.RelChange, sig.Latency.AbsChangeMs, sig.Effect)
	}
}

func TestEvaluateLoss(t *testing.T) {
	cfg := DefaultConfig()
	loss := func(total, ok uint64, pct float64) WindowStats {
		w := win(total, ok)
		w.Loss = pct
		return w
	}
	base := func(loc, scale float64) SeriesBaseline {
		return SeriesBaseline{Known: true, Success: est(0.99, 0, 3), Loss: est(loc, scale, 3)}
	}
	warm := base(0.5, 0)
	warm.WarmUp = true

	tests := []struct {
		name   string
		w      WindowStats
		b      SeriesBaseline
		state  State
		reason string
		z      float64
	}{
		// Scale floor of one percentage point.
		{name: "loss up by 7.5 points", w: loss(100, 100, 8), b: base(0.5, 0), state: StateFiring, z: 7.5},
		{name: "increase below five points", w: loss(100, 100, 5), b: base(0.5, 0), state: StateOK, z: 4.5},
		{name: "increase of exactly five points", w: loss(100, 100, 5.5), b: base(0.5, 0), state: StateFiring, z: 5},
		{name: "within the usual spread", w: loss(100, 100, 9), b: base(2, 3), state: StateOK, z: 7.0 / 3},
		{name: "less loss than usual", w: loss(100, 100, 0), b: base(3, 0), state: StateOK, z: -3},
		{name: "no loss value", w: win(100, 100), b: base(0.5, 0), state: StateInsufficient, reason: "too_few_samples"},
		{name: "too few samples", w: loss(7, 7, 30), b: base(0.5, 0), state: StateInsufficient, reason: "too_few_samples"},
		{name: "no baseline", w: loss(100, 100, 8), b: SeriesBaseline{Known: true, Success: est(0.99, 0, 3)}, state: StateInsufficient, reason: "no_baseline"},
		{name: "warm-up", w: loss(100, 100, 8), b: warm, state: StateInsufficient, reason: "no_baseline"},
		// The availability rule fires: the loss of failed pings is the same finding.
		{name: "masked by availability", w: loss(100, 60, 30), b: base(0.5, 0), state: StateInsufficient, reason: "masked_by_availability"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig := EvaluateSeries(targetKey("icmp"), tc.w, tc.b, cfg).Loss
			if sig.State != tc.state || sig.Reason != tc.reason {
				t.Fatalf("state %s reason %q, want %s %q (%s)", sig.State, sig.Reason, tc.state, tc.reason, sig.Explanation)
			}
			if tc.state == StateInsufficient {
				return
			}
			if !near(sig.Deviation, tc.z, 1e-6) || sig.Rule != "packet_loss_increase" || sig.Kind != anomaly.KindLoss || sig.Obs.LossPct == nil {
				t.Errorf("deviation %v (want %v) rule %q kind %q obs %+v", sig.Deviation, tc.z, sig.Rule, sig.Kind, sig.Obs)
			}
		})
	}
}

func TestEvaluateDivergence(t *testing.T) {
	cfg := DefaultConfig()
	b := SeriesBaseline{Known: true, Success: est(0.99, 0, 3)}
	id := uuid.MustParse("018f0000-0000-7000-8000-000000000001")
	eval := func(ipv uint8, total, ok uint64, base SeriesBaseline) Evaluation {
		return EvaluateSeries(SeriesKey{Kind: KindTargetIPV, TargetID: id, Type: "http", IPVersion: ipv}, win(total, ok), base, cfg)
	}

	tests := []struct {
		name      string
		bad, good Evaluation
		state     State
		reason    string
		kind      string
	}{
		{name: "ipv6 fails, ipv4 is fine", bad: eval(6, 100, 60, b), good: eval(4, 100, 99, b), state: StateFiring, kind: anomaly.KindIPv6Divergence},
		{name: "ipv4 fails, ipv6 is fine", bad: eval(4, 100, 60, b), good: eval(6, 100, 99, b), state: StateFiring, kind: anomaly.KindIPv4Divergence},
		{name: "both families fail", bad: eval(6, 100, 60, b), good: eval(4, 100, 55, b), state: StateOK, kind: anomaly.KindIPv6Divergence},
		{name: "the family is within its bounds", bad: eval(6, 100, 97, b), good: eval(4, 100, 99, b), state: StateOK, kind: anomaly.KindIPv6Divergence},
		{name: "other family has too few samples", bad: eval(6, 100, 60, b), good: eval(4, 7, 7, b), state: StateOK, kind: anomaly.KindIPv6Divergence},
		// 900 of 1000 is below its own baseline beyond doubt, but only 7 points under IPv4.
		{name: "difference below the minimum", bad: eval(6, 1000, 900, b), good: eval(4, 100, 97, b), state: StateOK, kind: anomaly.KindIPv6Divergence},
		{name: "bad family not judged", bad: eval(6, 5, 0, b), good: eval(4, 100, 99, b), state: StateInsufficient, reason: "too_few_samples", kind: anomaly.KindIPv6Divergence},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig := EvaluateDivergence(tc.bad, tc.good, cfg)
			if sig.State != tc.state || sig.Reason != tc.reason || sig.Kind != tc.kind || sig.Family != anomaly.FamilyDivergence {
				t.Fatalf("state %s reason %q kind %q family %q, want %s %q %q", sig.State, sig.Reason, sig.Kind, sig.Family, tc.state, tc.reason, tc.kind)
			}
			if sig.Key != tc.bad.Key {
				t.Errorf("the signal must describe the failing family, got %+v", sig.Key)
			}
		})
	}

	sig := EvaluateDivergence(eval(6, 100, 60, b), eval(4, 100, 99, b), cfg)
	// Pooled proportion 159/200: z = 0.39 / sqrt(0.795 * 0.205 * 0.02).
	wantZ := 0.39 / math.Sqrt(0.795*0.205*0.02)
	if !near(sig.Deviation, -wantZ, 1e-9) || !near(sig.Observed, 0.6, 1e-9) || !near(sig.Baseline, 0.99, 1e-9) || !near(sig.Effect, 0.39, 1e-9) {
		t.Errorf("deviation %v (want %v) observed %v baseline %v effect %v", sig.Deviation, -wantZ, sig.Observed, sig.Baseline, sig.Effect)
	}
	if !near(sig.Thresholds["bound"], 0.94, 1e-9) || sig.Rule != "ip_family_divergence" || sig.Impact != anomaly.ImpactDegraded || sig.Explanation == "" {
		t.Errorf("thresholds %v rule %q impact %q", sig.Thresholds, sig.Rule, sig.Impact)
	}
	if signalBound(&sig) != sig.Thresholds["bound"] {
		t.Errorf("signalBound = %v", signalBound(&sig))
	}
	if got := signalBound(&Signal{}); got != 0.5 {
		t.Errorf("signalBound without a baseline = %v, want 0.5", got)
	}
}

func TestPartialLoss(t *testing.T) {
	tests := []struct {
		name      string
		avg       float64
		total, ok uint64
		want      float64
	}{
		{"no failures: the mean stands", 2.5, 100, 100, 2.5},
		// 20 of 100 pings failed and count as 100 % loss each: 20 points of the mean are theirs.
		{"failures explain the mean", 20, 100, 80, 0},
		{"loss beyond the failures", 26, 100, 80, 6},
		{"failed pings without a loss value", 5, 100, 80, 0},
		{"everything failed", 100, 50, 0, 0},
		{"ok above total is clamped", 3, 10, 12, 3},
		{"no measurements", 3, 0, 0, math.NaN()},
		{"no loss value", math.NaN(), 100, 100, math.NaN()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := partialLoss(tc.avg, tc.total, tc.ok)
			if math.IsNaN(tc.want) != math.IsNaN(got) || (!math.IsNaN(tc.want) && !near(got, tc.want, 1e-9)) {
				t.Errorf("partialLoss(%v, %d, %d) = %v, want %v", tc.avg, tc.total, tc.ok, got, tc.want)
			}
		})
	}
}
