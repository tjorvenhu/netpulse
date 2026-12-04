// Package stats holds the pure statistics of the intelligence engine: robust
// location and scale, exponentially weighted moments, rolling windows, a
// seasonal baseline keyed by hour of week, confidence intervals and tests for
// proportions, change-point detection for latency level shifts and
// hysteresis. Nothing in here touches a database or a clock, and no function
// modifies its input.
//
// # Robust scale
//
// Scales are the median absolute deviation times MADConsistency (1.4826), so
// that they estimate the standard deviation of normal data. Measurement
// series are often constant for long stretches (a success rate of exactly 1,
// a latency that the rollup rounds to the same value), which makes the MAD 0
// and every deviation infinitely significant. A Floor keeps the scale away
// from zero with an absolute and a relative lower bound.
//
// # Change points: two windows, not CUSUM
//
// Level shifts are found by a robust two-window comparison: the median of
// the points after a split against the median of the points before it, in
// units of the floored robust scale of the "before" segment. CUSUM was
// considered and not chosen, for three reasons. The detectors get windowed
// quantiles out of rollups, not a clean sequential stream with a known
// in-control mean and variance, which CUSUM needs. Medians and the MAD shrug
// off single outliers, while a CUSUM statistic accumulates them unless the
// input is winsorized first. And there is no drift parameter to tune per
// series: the thresholds are a z-score, a minimum absolute and a minimum
// relative change, which mean the same thing for a 2 ms and a 200 ms path.
package stats
