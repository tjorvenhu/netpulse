package stats

import (
	"math"
	"math/rand"
	"sort"
	"testing"
)

func approx(a, b, tol float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return math.Abs(a-b) <= tol
}

func TestMean(t *testing.T) {
	tests := []struct {
		name string
		xs   []float64
		want float64
	}{
		{"empty", nil, math.NaN()},
		{"one", []float64{4}, 4},
		{"several", []float64{1, 2, 3, 6}, 3},
		{"negative", []float64{-2, 2}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Mean(tt.xs); !approx(got, tt.want, 1e-12) {
				t.Errorf("Mean(%v) = %v, want %v", tt.xs, got, tt.want)
			}
		})
	}
}

func TestQuantileKnownAnswers(t *testing.T) {
	oneToTen := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	tests := []struct {
		name string
		xs   []float64
		q    float64
		want float64
	}{
		{"empty", nil, 0.5, math.NaN()},
		{"single", []float64{7}, 0.9, 7},
		{"median odd", []float64{3, 1, 2}, 0.5, 2},
		{"median even", []float64{4, 1, 3, 2}, 0.5, 2.5},
		{"q25 of five", []float64{5, 4, 3, 2, 1}, 0.25, 2},
		{"q10 of five", []float64{1, 2, 3, 4, 5}, 0.1, 1.4},
		{"q75 of four", []float64{1, 2, 3, 4}, 0.75, 3.25},
		{"q95 of ten", oneToTen, 0.95, 9.55},
		{"q99 of ten", oneToTen, 0.99, 9.91},
		{"q0 is min", []float64{9, -3, 4}, 0, -3},
		{"q1 is max", []float64{9, -3, 4}, 1, 9},
		{"q below 0 clamps", []float64{9, -3, 4}, -0.5, -3},
		{"q above 1 clamps", []float64{9, -3, 4}, 1.5, 9},
		{"q NaN", []float64{1, 2}, math.NaN(), math.NaN()},
		{"duplicates", []float64{2, 2, 2, 2}, 0.3, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Quantile(tt.xs, tt.q); !approx(got, tt.want, 1e-12) {
				t.Errorf("Quantile(%v, %v) = %v, want %v", tt.xs, tt.q, got, tt.want)
			}
		})
	}
}

func TestMedianAndQuantilesAgree(t *testing.T) {
	xs := []float64{12, 3, 7, 7, 1, 30, 4}
	if got := Median(xs); got != 7 {
		t.Errorf("Median = %v, want 7", got)
	}
	if !math.IsNaN(Median(nil)) {
		t.Error("Median(nil) should be NaN")
	}
	qs := []float64{0, 0.1, 0.5, 0.9, 0.95, 1}
	got := Quantiles(xs, qs...)
	if len(got) != len(qs) {
		t.Fatalf("Quantiles returned %d values, want %d", len(got), len(qs))
	}
	for i, q := range qs {
		if want := Quantile(xs, q); got[i] != want {
			t.Errorf("Quantiles[%v] = %v, want %v", q, got[i], want)
		}
	}
	for _, v := range Quantiles(nil, 0.5, 0.9) {
		if !math.IsNaN(v) {
			t.Errorf("Quantiles(nil) element = %v, want NaN", v)
		}
	}
	if len(Quantiles(xs)) != 0 {
		t.Error("Quantiles without q should be empty")
	}
}

func TestQuantileSorted(t *testing.T) {
	if !math.IsNaN(QuantileSorted(nil, 0.5)) {
		t.Error("QuantileSorted(nil) should be NaN")
	}
	if got := QuantileSorted([]float64{1, 2, 3, 4}, 0.5); got != 2.5 {
		t.Errorf("QuantileSorted = %v, want 2.5", got)
	}
}

func TestInputsAreNotModified(t *testing.T) {
	xs := []float64{5, 1, 4, 2, 3}
	orig := append([]float64(nil), xs...)
	Median(xs)
	Quantile(xs, 0.9)
	Quantiles(xs, 0.1, 0.9)
	MAD(xs)
	MADAround(xs, 3)
	RobustScale(xs)
	RobustZScores(xs, Floor{})
	Mean(xs)
	CompareWindows(xs, xs, Floor{})
	DetectLevelShift(xs, ShiftOptions{MinSegment: 1})
	for i := range xs {
		if xs[i] != orig[i] {
			t.Fatalf("input modified: %v, was %v", xs, orig)
		}
	}
}

func randomSeries(r *rand.Rand) []float64 {
	n := 1 + r.Intn(60)
	xs := make([]float64, n)
	scale := math.Pow(10, float64(r.Intn(5)-2))
	for i := range xs {
		xs[i] = (r.NormFloat64()*3 + float64(r.Intn(3))) * scale
	}
	return xs
}

func TestQuantileProperties(t *testing.T) {
	r := rand.New(rand.NewSource(20261203))
	for iter := 0; iter < 500; iter++ {
		xs := randomSeries(r)
		s := append([]float64(nil), xs...)
		sort.Float64s(s)
		if got := Quantile(xs, 0); got != s[0] {
			t.Fatalf("Quantile(xs, 0) = %v, want min %v", got, s[0])
		}
		if got := Quantile(xs, 1); got != s[len(s)-1] {
			t.Fatalf("Quantile(xs, 1) = %v, want max %v", got, s[len(s)-1])
		}
		prev := math.Inf(-1)
		for q := 0.0; q <= 1.0; q += 0.01 {
			v := Quantile(xs, q)
			if v < prev {
				t.Fatalf("quantile not monotonic at q=%v: %v < %v (xs=%v)", q, v, prev, xs)
			}
			if v < s[0] || v > s[len(s)-1] {
				t.Fatalf("quantile %v outside [min, max]", v)
			}
			prev = v
		}
		med := Median(xs)
		var below, above int
		for _, x := range xs {
			if x < med {
				below++
			}
			if x > med {
				above++
			}
		}
		if below > len(xs)/2 || above > len(xs)/2 {
			t.Fatalf("median %v splits %d below and %d above of %d", med, below, above, len(xs))
		}
	}
}

func BenchmarkQuantile(b *testing.B) {
	r := rand.New(rand.NewSource(1))
	xs := make([]float64, 1000)
	for i := range xs {
		xs[i] = r.NormFloat64()
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Quantile(xs, 0.95)
	}
}
