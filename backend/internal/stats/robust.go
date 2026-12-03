package stats

import "math"

// MADConsistency scales the median absolute deviation so that it estimates
// the standard deviation of normally distributed data.
const MADConsistency = 1.4826

// MaxZ bounds every z-score this package returns. A deviation from a scale
// of exactly zero is reported as +/-MaxZ instead of an infinity.
const MaxZ = 1e6

// Floor keeps a robust scale away from zero: the effective scale is
// max(scale, Abs, Rel*|location|).
type Floor struct{ Abs, Rel float64 }

// Apply returns the effective scale. A NaN scale counts as zero.
func (f Floor) Apply(scale, location float64) float64 {
	eff := 0.0
	if scale > eff {
		eff = scale
	}
	if f.Abs > eff {
		eff = f.Abs
	}
	if rel := f.Rel * math.Abs(location); rel > eff {
		eff = rel
	}
	return eff
}

// MAD returns the raw median absolute deviation around the median, NaN for
// an empty slice.
func MAD(xs []float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	return MADAround(xs, Median(xs))
}

// MADAround returns the median absolute deviation around center.
func MADAround(xs []float64, center float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	dev := make([]float64, len(xs))
	for i, x := range xs {
		dev[i] = math.Abs(x - center)
	}
	return Median(dev)
}

// RobustScale returns MADConsistency * MAD.
func RobustScale(xs []float64) float64 { return MADConsistency * MAD(xs) }

// RobustZ returns (x - location) / f.Apply(scale, location). scale is
// already consistency-scaled (RobustScale or Estimate.Scale). When the
// effective scale is zero the result is 0 for x == location and +/-MaxZ
// otherwise. The result is always within [-MaxZ, MaxZ].
func RobustZ(x, location, scale float64, f Floor) float64 {
	d := x - location
	if math.IsNaN(d) {
		return math.NaN()
	}
	eff := f.Apply(scale, location)
	if eff == 0 {
		switch {
		case d > 0:
			return MaxZ
		case d < 0:
			return -MaxZ
		}
		return 0
	}
	z := d / eff
	if z > MaxZ {
		return MaxZ
	}
	if z < -MaxZ {
		return -MaxZ
	}
	return z
}

// RobustZScores returns the robust z-score of every element against the
// median and the robust scale of xs.
func RobustZScores(xs []float64, f Floor) []float64 {
	out := make([]float64, len(xs))
	if len(xs) == 0 {
		return out
	}
	med := Median(xs)
	scale := MADConsistency * MADAround(xs, med)
	for i, x := range xs {
		out[i] = RobustZ(x, med, scale, f)
	}
	return out
}
