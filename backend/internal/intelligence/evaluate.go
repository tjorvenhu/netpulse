package intelligence

import (
	"fmt"
	"math"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// successScaleFloor keeps the robust scale of a success rate away from zero:
// most healthy series have a MAD of exactly 0.
const successScaleFloor = 0.005

// EvaluateSeries applies the availability, latency, loss and coverage rules
// to one series. It is pure: everything it needs is in its arguments.
func EvaluateSeries(key SeriesKey, w WindowStats, b SeriesBaseline, cfg Config) Evaluation {
	ev := Evaluation{Key: key, Window: w, Baseline: b}
	windowSec := int(cfg.Window.Seconds())

	expected := b.VolumePerMin * cfg.Window.Minutes()
	volumeKnown := b.Known && expected >= float64(cfg.CoverageMinExpected)
	collapsed := volumeKnown && float64(w.Total) < cfg.VolumeCollapseRatio*expected

	ev.Coverage = Signal{Key: key, Family: anomaly.FamilyCoverage, Kind: anomaly.KindCoverageDrop, Metric: "volume",
		Observed: float64(w.Total), Baseline: expected, Impact: anomaly.ImpactUnknown, Rule: "volume_collapse",
		Thresholds: map[string]float64{"volume_collapse_ratio": cfg.VolumeCollapseRatio, "coverage_min_expected": float64(cfg.CoverageMinExpected)},
		Obs:        anomaly.Observed{WindowSec: windowSec, Total: w.Total, Failed: w.Failed(), RecentTotal: w.RecentTotal},
	}
	switch {
	case collapsed:
		ev.Coverage.State = StateFiring
		ev.Coverage.Effect = clamp01(1 - float64(w.Total)/expected)
		ev.Coverage.Base = &anomaly.BaselineRef{Metric: "volume", Location: expected, Level: "trailing"}
		ev.Coverage.Explanation = fmt.Sprintf("%d measurements in the last %d s, expected about %.0f. Below %.0f %% of the expected volume the series counts as insufficient data.",
			w.Total, windowSec, expected, cfg.VolumeCollapseRatio*100)
	case volumeKnown:
		ev.Coverage.State = StateOK
	default:
		ev.Coverage.Reason = "expected_volume_unknown"
	}

	ev.Availability = evaluateAvailability(key, w, b, cfg, collapsed)
	ev.Latency = evaluateLatency(key, w, b, cfg, collapsed)
	ev.Loss = evaluateLoss(key, w, b, cfg, collapsed)
	if ev.Availability.State == StateFiring && ev.Loss.State != StateInsufficient {
		// A failed ping is 100 % loss. The availability anomaly already says so.
		ev.Loss.State = StateInsufficient
		ev.Loss.Reason = "masked_by_availability"
	}
	return ev
}

func evaluateAvailability(key SeriesKey, w WindowStats, b SeriesBaseline, cfg Config, collapsed bool) Signal {
	sig := Signal{Key: key, Family: anomaly.FamilyAvailability, Metric: "success_rate", Kind: anomaly.KindSuccessRateDrop,
		Obs: anomaly.Observed{WindowSec: int(cfg.Window.Seconds()), Total: w.Total, Failed: w.Failed(),
			RecentTotal: w.RecentTotal, RecentFailed: w.RecentTotal - min(w.RecentOK, w.RecentTotal)}}
	if collapsed {
		sig.Reason = "volume_collapsed"
		return sig
	}
	if w.Total < uint64(cfg.MinSamples) {
		sig.Reason = "too_few_samples"
		return sig
	}
	p := rate(w.OK, w.Total)
	lo, hi := stats.Wilson(w.OK, w.Total, cfg.WilsonZ)
	sig.Observed = p
	sig.Obs.SuccessRate, sig.Obs.SuccessLow, sig.Obs.SuccessHigh = ptr(p), ptr(lo), ptr(hi)
	sig.ErrorClasses = failureClasses(w.Errors)
	sig.Kind = availabilityKind(key.Type, p, sig.ErrorClasses, cfg)
	sig.Impact = anomaly.ImpactDegraded
	if 1-p >= cfg.OutageMinFailedShare {
		sig.Impact = anomaly.ImpactOutage
	}
	recentKnown := w.RecentTotal >= uint64(cfg.MinRecentSamples)
	recent := rate(w.RecentOK, w.RecentTotal)

	if b.Success.OK() && !b.WarmUp {
		base := b.Success.Location
		scale := math.Max(b.Success.Scale, successScaleFloor)
		bound := base - math.Max(cfg.SuccessMinDrop, cfg.SuccessScaleK*scale)
		sig.Baseline = base
		sig.Deviation = stats.RobustZ(p, base, b.Success.Scale, stats.Floor{Abs: successScaleFloor})
		sig.Base = &anomaly.BaselineRef{Metric: "success_rate", Location: base, Scale: scale, Samples: b.Success.N, Level: b.Success.Level.String()}
		sig.Rule = "success_rate_below_baseline"
		sig.Thresholds = map[string]float64{"wilson_z": cfg.WilsonZ, "success_min_drop": cfg.SuccessMinDrop,
			"success_scale_k": cfg.SuccessScaleK, "bound": bound, "min_samples": float64(cfg.MinSamples), "recent_wilson_z": cfg.RecentWilsonZ}
		sig.Effect = clamp01((base - p) / math.Max(base, 1e-9))
		firing := hi < bound
		if firing && recentKnown {
			// The last minutes must still be bad beyond doubt. A point estimate would
			// let a single noise failure in a small sub-window keep the signal alive.
			if _, recentHi := stats.Wilson(w.RecentOK, w.RecentTotal, cfg.RecentWilsonZ); recentHi >= bound {
				firing = false
			}
		}
		sig.State = StateOK
		if firing {
			sig.State = StateFiring
		}
		sig.Explanation = fmt.Sprintf("Success rate %s (%d of %d measurements) in the last %d s. The upper end of its Wilson interval (z %.2f) is %s, the baseline is %s (%s, %d samples), the bound is %s.",
			pct(p), w.OK, w.Total, sig.Obs.WindowSec, cfg.WilsonZ, pct(hi), pct(base), b.Success.Level, b.Success.N, pct(bound))
		return sig
	}

	// No usable baseline or warm-up: only a hard failure can alarm.
	sig.HardFailure = true
	sig.Rule = "hard_failure"
	sig.Baseline = math.NaN()
	sig.Effect = clamp01(1 - p)
	sig.Thresholds = map[string]float64{"hard_failure_max_success": cfg.HardFailureMaxSuccess,
		"hard_failure_min_asns": float64(cfg.HardFailureMinASNs), "min_samples": float64(cfg.MinSamples)}
	sig.Explanation = fmt.Sprintf("Success rate %s (%d of %d measurements) in the last %d s. The series has no baseline yet or is in warm-up, so only near-total failure (at most %s) seen from at least %d independent networks can alarm.",
		pct(p), w.OK, w.Total, sig.Obs.WindowSec, pct(cfg.HardFailureMaxSuccess), cfg.HardFailureMinASNs)
	switch {
	case p <= cfg.HardFailureMaxSuccess && hi < 0.5 && (!recentKnown || recent <= 0.5):
		sig.State = StateFiring
	case p > 0.5 || (recentKnown && recent > 0.5):
		sig.State = StateOK
	default:
		sig.Reason = "no_baseline"
	}
	return sig
}

func evaluateLatency(key SeriesKey, w WindowStats, b SeriesBaseline, cfg Config, collapsed bool) Signal {
	sig := Signal{Key: key, Family: anomaly.FamilyLatency, Kind: anomaly.KindLatencyShift, Metric: "latency_p50", Impact: anomaly.ImpactDegraded,
		Obs: anomaly.Observed{WindowSec: int(cfg.Window.Seconds()), Total: w.Total, Failed: w.Failed(), RecentTotal: w.RecentTotal}}
	switch {
	case collapsed:
		sig.Reason = "volume_collapsed"
		return sig
	case w.LatencyN < uint64(cfg.LatencyMinSamples) || !finite(w.P50):
		sig.Reason = "too_few_samples"
		return sig
	case !b.P50.OK() || b.WarmUp || b.P50.Location <= 0:
		sig.Reason = "no_baseline"
		return sig
	}
	floor := stats.Floor{Abs: cfg.MADFloorAbsMs, Rel: cfg.MADFloorRel}
	check := func(obs float64, e stats.Estimate) (z, rel, abs float64, fired bool) {
		if !e.OK() || e.Location <= 0 || !finite(obs) {
			return 0, 0, 0, false
		}
		z = stats.RobustZ(obs, e.Location, e.Scale, floor)
		abs = obs - e.Location
		rel = abs / e.Location
		return z, rel, abs, z >= cfg.LatencyZ && rel >= cfg.LatencyMinRel && abs >= cfg.LatencyMinAbsMs
	}
	z50, rel50, abs50, fire50 := check(w.P50, b.P50)
	z95, rel95, abs95, fire95 := check(w.P95, b.P95)

	sig.Obs.P50Ms, sig.Obs.P95Ms = ptr(w.P50), ptr(w.P95)
	sig.Observed, sig.Baseline, sig.Deviation = w.P50, b.P50.Location, z50
	sig.Base = &anomaly.BaselineRef{Metric: "latency_p50", Location: b.P50.Location, Scale: floor.Apply(b.P50.Scale, b.P50.Location), Samples: b.P50.N, Level: b.P50.Level.String()}
	sig.Latency = &anomaly.Latency{P50Ms: w.P50, P95Ms: w.P95, BaselineP50Ms: b.P50.Location, BaselineP95Ms: b.P95.Location,
		RelChange: rel50, AbsChangeMs: abs50, Metric: "latency_p50"}
	sig.Effect = clamp01(rel50)
	if !fire50 && fire95 {
		sig.Metric = "latency_p95"
		sig.Observed, sig.Baseline, sig.Deviation = w.P95, b.P95.Location, z95
		sig.Base = &anomaly.BaselineRef{Metric: "latency_p95", Location: b.P95.Location, Scale: floor.Apply(b.P95.Scale, b.P95.Location), Samples: b.P95.N, Level: b.P95.Level.String()}
		sig.Latency.Metric = "latency_p95"
		sig.Effect = clamp01(rel95)
		_ = abs95
	}
	sig.Rule = "latency_level_shift"
	sig.Thresholds = map[string]float64{"latency_z": cfg.LatencyZ, "latency_min_rel": cfg.LatencyMinRel,
		"latency_min_abs_ms": cfg.LatencyMinAbsMs, "latency_min_samples": float64(cfg.LatencyMinSamples)}
	firing := fire50 || fire95
	if firing && w.RecentTotal >= uint64(cfg.MinRecentSamples) && finite(w.RecentP50) {
		// The shift must still be there in the last minutes of the window.
		ref, cur := b.P50.Location, w.RecentP50
		if !fire50 {
			ref, cur = b.P95.Location, w.RecentP95
		}
		if finite(cur) && (cur-ref < cfg.LatencyMinAbsMs || (cur-ref)/ref < cfg.LatencyMinRel) {
			firing = false
		}
	}
	sig.State = StateOK
	if firing {
		sig.State = StateFiring
	}
	sig.Explanation = fmt.Sprintf("Median latency %.1f ms against a baseline of %.1f ms (%s, %d samples): %+.0f %%, robust z %.1f. 95th percentile %.1f ms against %.1f ms. Required: z at least %.1f, change at least %.0f %% and %.1f ms.",
		w.P50, b.P50.Location, b.P50.Level, b.P50.N, rel50*100, z50, w.P95, b.P95.Location, cfg.LatencyZ, cfg.LatencyMinRel*100, cfg.LatencyMinAbsMs)
	return sig
}

func evaluateLoss(key SeriesKey, w WindowStats, b SeriesBaseline, cfg Config, collapsed bool) Signal {
	sig := Signal{Key: key, Family: anomaly.FamilyLoss, Kind: anomaly.KindLoss, Metric: "loss", Impact: anomaly.ImpactDegraded,
		Obs: anomaly.Observed{WindowSec: int(cfg.Window.Seconds()), Total: w.Total, Failed: w.Failed(), RecentTotal: w.RecentTotal}}
	switch {
	case collapsed:
		sig.Reason = "volume_collapsed"
		return sig
	case !finite(w.Loss) || w.Total < uint64(cfg.MinSamples):
		sig.Reason = "too_few_samples"
		return sig
	case !b.Loss.OK() || b.WarmUp:
		sig.Reason = "no_baseline"
		return sig
	}
	floor := stats.Floor{Abs: 1}
	inc := w.Loss - b.Loss.Location
	z := stats.RobustZ(w.Loss, b.Loss.Location, b.Loss.Scale, floor)
	sig.Obs.LossPct = ptr(w.Loss)
	sig.Observed, sig.Baseline, sig.Deviation = w.Loss, b.Loss.Location, z
	sig.Base = &anomaly.BaselineRef{Metric: "loss", Location: b.Loss.Location, Scale: floor.Apply(b.Loss.Scale, b.Loss.Location), Samples: b.Loss.N, Level: b.Loss.Level.String()}
	sig.Effect = clamp01(inc / 100)
	sig.Rule = "packet_loss_increase"
	sig.Thresholds = map[string]float64{"loss_min_increase_pct": cfg.LossMinIncreasePct, "loss_z": cfg.LossZ, "min_samples": float64(cfg.MinSamples)}
	sig.State = StateOK
	if inc >= cfg.LossMinIncreasePct && z >= cfg.LossZ {
		sig.State = StateFiring
	}
	sig.Explanation = fmt.Sprintf("Mean packet loss %.1f %% over %d measurements against a baseline of %.1f %% (%s, %d samples), robust z %.1f. Required: at least %.1f percentage points more and z at least %.1f.",
		w.Loss, w.Total, b.Loss.Location, b.Loss.Level, b.Loss.N, z, cfg.LossMinIncreasePct, cfg.LossZ)
	return sig
}

// EvaluateDivergence compares the two IP families of one target and type.
// bad is the family whose availability rule fired, good is the other one.
// The result describes the series of the bad family.
func EvaluateDivergence(bad, good Evaluation, cfg Config) Signal {
	kind := anomaly.KindIPv6Divergence
	if bad.Key.IPVersion == 4 {
		kind = anomaly.KindIPv4Divergence
	}
	sig := Signal{Key: bad.Key, Family: anomaly.FamilyDivergence, Kind: kind, Metric: "success_rate",
		Obs: bad.Availability.Obs, ErrorClasses: bad.Availability.ErrorClasses, Impact: bad.Availability.Impact}
	if bad.Availability.State == StateInsufficient {
		sig.Reason = bad.Availability.Reason
		return sig
	}
	sig.State = StateOK
	if bad.Availability.State != StateFiring || good.Availability.State == StateFiring || good.Window.Total < uint64(cfg.MinSamples) {
		return sig
	}
	pBad, pGood := rate(bad.Window.OK, bad.Window.Total), rate(good.Window.OK, good.Window.Total)
	z := stats.TwoProportionZ(good.Window.OK, good.Window.Total, bad.Window.OK, bad.Window.Total)
	sig.Observed, sig.Baseline, sig.Deviation = pBad, pGood, -z
	sig.Effect = clamp01(pGood - pBad)
	sig.Rule = "ip_family_divergence"
	sig.Thresholds = map[string]float64{"divergence_min_diff": cfg.DivergenceMinDiff, "divergence_z": cfg.DivergenceZ}
	if b, ok := bad.Availability.Thresholds["bound"]; ok {
		sig.Thresholds["bound"] = b
	}
	sig.Base = bad.Availability.Base
	sig.Explanation = fmt.Sprintf("IPv%d success rate %s (%d measurements) against IPv%d success rate %s (%d measurements): two-proportion z %.1f. Required: difference at least %s, z at least %.1f, and the IPv%d series below its own baseline.",
		bad.Key.IPVersion, pct(pBad), bad.Window.Total, good.Key.IPVersion, pct(pGood), good.Window.Total, z, pct(cfg.DivergenceMinDiff), cfg.DivergenceZ, bad.Key.IPVersion)
	if z >= cfg.DivergenceZ && pGood-pBad >= cfg.DivergenceMinDiff {
		sig.State = StateFiring
	}
	return sig
}

// failureClasses drops the empty class (successes) from the error map.
func failureClasses(errs map[string]uint64) map[string]uint64 {
	out := map[string]uint64{}
	for k, v := range errs {
		if k != "" && v > 0 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func availabilityKind(typ string, p float64, errs map[string]uint64, cfg Config) string {
	if p <= cfg.UnreachableMaxSuccess {
		return anomaly.KindUnreachable
	}
	switch typ {
	case "dns":
		return anomaly.KindDNSFailure
	case "tls":
		return anomaly.KindTLSFailure
	case "http":
		var tls, all uint64
		for class, n := range errs {
			all += n
			if strings.HasPrefix(class, "tls_") {
				tls += n
			}
		}
		if all > 0 && tls*2 >= all {
			return anomaly.KindTLSFailure
		}
		return anomaly.KindHTTPFailure
	}
	return anomaly.KindSuccessRateDrop
}

func pct(v float64) string {
	if !finite(v) {
		return "unknown"
	}
	return fmt.Sprintf("%.1f %%", v*100)
}
