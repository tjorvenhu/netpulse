package stats

import "math"

// EWMA is an exponentially weighted moving average with the matching
// exponentially weighted variance.
type EWMA struct {
	alpha    float64
	mean     float64
	variance float64
	n        int
}

// NewEWMA returns an empty average. alpha is the weight of a new sample and
// belongs in (0, 1]. Values outside are clamped, NaN counts as 1.
func NewEWMA(alpha float64) *EWMA {
	switch {
	case math.IsNaN(alpha) || alpha > 1:
		alpha = 1
	case alpha < 1e-6:
		alpha = 1e-6
	}
	return &EWMA{alpha: alpha}
}

// Add folds one sample into the average.
func (e *EWMA) Add(x float64) {
	e.n++
	if e.n == 1 {
		e.mean = x
		e.variance = 0
		return
	}
	diff := x - e.mean
	incr := e.alpha * diff
	e.mean += incr
	e.variance = (1 - e.alpha) * (e.variance + diff*incr)
}

// Mean returns the current average, NaN before the first sample.
func (e *EWMA) Mean() float64 {
	if e.n == 0 {
		return math.NaN()
	}
	return e.mean
}

// Variance returns the exponentially weighted variance, NaN before the
// first sample and 0 after exactly one.
func (e *EWMA) Variance() float64 {
	if e.n == 0 {
		return math.NaN()
	}
	return e.variance
}

// StdDev returns the square root of Variance.
func (e *EWMA) StdDev() float64 { return math.Sqrt(e.Variance()) }

// N returns the number of samples added.
func (e *EWMA) N() int { return e.n }

// Z returns the z-score of x against the state before x is added, with the
// standard deviation floored by f. It is 0 before the first sample.
func (e *EWMA) Z(x float64, f Floor) float64 {
	if e.n == 0 {
		return 0
	}
	return RobustZ(x, e.mean, math.Sqrt(e.variance), f)
}
