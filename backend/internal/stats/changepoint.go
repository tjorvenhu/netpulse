package stats

import "math"

// Shift describes a level shift between two windows.
type Shift struct {
	Found  bool
	Index  int     // first index of the "after" segment
	Before float64 // median before
	After  float64 // median after
	Z      float64 // (After - Before) / floored robust scale of the "before" segment
	Abs    float64 // After - Before
	Rel    float64 // Abs / |Before| (0 when Before == 0)
}

// ShiftOptions are the thresholds of DetectLevelShift. Zero values of
// MinSegment and MinZ mean the default.
type ShiftOptions struct {
	MinSegment int     // minimum points on each side, default 3
	MinZ       float64 // default 4
	MinAbs     float64 // minimum |Abs|
	MinRel     float64 // minimum |Rel|
	Floor      Floor
	Direction  int // +1 only upward shifts, -1 only downward, 0 both
}

// CompareWindows compares the median of test with the median of ref in
// units of the floored robust scale of ref. Found is true when both windows
// are non-empty. Index is 0.
func CompareWindows(ref, test []float64, f Floor) Shift {
	if len(ref) == 0 || len(test) == 0 {
		return Shift{}
	}
	before, after := Median(ref), Median(test)
	s := Shift{Found: true, Before: before, After: after, Abs: after - before}
	s.Z = RobustZ(after, before, MADConsistency*MADAround(ref, before), f)
	if before != 0 {
		s.Rel = s.Abs / math.Abs(before)
	}
	return s
}

func absDeviation(xs []float64, center float64) float64 {
	var sum float64
	for _, x := range xs {
		sum += math.Abs(x - center)
	}
	return sum
}

// DetectLevelShift looks for one level shift in xs. It tries every split
// that leaves MinSegment points on both sides and keeps those that meet
// MinZ, MinAbs, MinRel and Direction.
//
// Among the splits that qualify it returns the one that explains the series
// best: the smallest sum of absolute deviations from the two segment
// medians. The z-score alone cannot place the split, because a split a few
// points before the true one has the same two medians and often a smaller
// scale, hence a larger z. Ties go to the larger |Z|, then to the earlier
// index.
func DetectLevelShift(xs []float64, o ShiftOptions) Shift {
	if o.MinSegment <= 0 {
		o.MinSegment = 3
	}
	if o.MinZ <= 0 {
		o.MinZ = 4
	}
	var best Shift
	bestCost := math.Inf(1)
	for i := o.MinSegment; i <= len(xs)-o.MinSegment; i++ {
		s := CompareWindows(xs[:i], xs[i:], o.Floor)
		if !s.Found || math.IsNaN(s.Z) {
			continue
		}
		if o.Direction > 0 && s.Abs <= 0 || o.Direction < 0 && s.Abs >= 0 {
			continue
		}
		if math.Abs(s.Z) < o.MinZ || math.Abs(s.Abs) < o.MinAbs || math.Abs(s.Rel) < o.MinRel {
			continue
		}
		cost := absDeviation(xs[:i], s.Before) + absDeviation(xs[i:], s.After)
		if cost < bestCost || cost == bestCost && math.Abs(s.Z) > math.Abs(best.Z) {
			s.Index = i
			best, bestCost = s, cost
		}
	}
	return best
}
