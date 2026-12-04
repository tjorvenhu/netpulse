package stats

import "math"

// Wilson returns the Wilson score interval of the proportion successes/n at
// the normal quantile z (1.96 for 95 %, 2.576 for 99 %). Unlike the naive
// interval it stays inside [0, 1] and behaves for small n and for rates near
// 0 or 1. n == 0 gives (0, 1): nothing is known.
func Wilson(successes, n uint64, z float64) (lo, hi float64) {
	if n == 0 {
		return 0, 1
	}
	if successes > n {
		successes = n
	}
	nf := float64(n)
	p := float64(successes) / nf
	z2 := z * z
	denom := 1 + z2/nf
	center := (p + z2/(2*nf)) / denom
	half := math.Abs(z) * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf)) / denom
	lo, hi = center-half, center+half
	if lo < 0 || successes == 0 {
		lo = 0
	}
	if hi > 1 || successes == n {
		hi = 1
	}
	return lo, hi
}

// TwoProportionZ returns the pooled two-proportion z statistic for
// p1 = x1/n1 against p2 = x2/n2. It is positive when p1 > p2. It is 0 when
// the statistic is undefined: an empty group, or both groups all successes
// or all failures.
func TwoProportionZ(x1, n1, x2, n2 uint64) float64 {
	if n1 == 0 || n2 == 0 {
		return 0
	}
	if x1 > n1 {
		x1 = n1
	}
	if x2 > n2 {
		x2 = n2
	}
	f1, f2 := float64(n1), float64(n2)
	p1, p2 := float64(x1)/f1, float64(x2)/f2
	pooled := (float64(x1) + float64(x2)) / (f1 + f2)
	se := math.Sqrt(pooled * (1 - pooled) * (1/f1 + 1/f2))
	if se == 0 {
		return 0
	}
	return (p1 - p2) / se
}

// NormalCDF returns P(Z <= z) for a standard normal Z.
func NormalCDF(z float64) float64 { return 0.5 * math.Erfc(-z/math.Sqrt2) }

// OneSidedP returns P(Z >= z) for a standard normal Z.
func OneSidedP(z float64) float64 { return 0.5 * math.Erfc(z/math.Sqrt2) }
