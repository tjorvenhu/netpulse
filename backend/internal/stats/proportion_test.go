package stats

import (
	"math"
	"math/rand"
	"testing"
)

func TestWilsonKnownAnswers(t *testing.T) {
	tests := []struct {
		name           string
		successes, n   uint64
		z              float64
		wantLo, wantHi float64
	}{
		{"no data", 0, 0, 1.96, 0, 1},
		{"8 of 10 at 95 %", 8, 10, 1.96, 0.490157, 0.943319},
		{"50 of 100 at 95 %", 50, 100, 1.96, 0.403830, 0.596170},
		{"0 of 10 at 95 %", 0, 10, 1.96, 0, 0.277540},
		{"10 of 10 at 95 %", 10, 10, 1.96, 0.722460, 1},
		{"1 of 1 at 95 %", 1, 1, 1.96, 0.206543, 1},
		{"990 of 1000 at 99 %", 990, 1000, 2.576, 0.978070, 0.995470},
		{"z 0 collapses to the point estimate", 3, 4, 0, 0.75, 0.75},
		{"more successes than trials is clamped", 12, 10, 1.96, 0.722460, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lo, hi := Wilson(tt.successes, tt.n, tt.z)
			if !approx(lo, tt.wantLo, 1e-6) || !approx(hi, tt.wantHi, 1e-6) {
				t.Errorf("Wilson(%d, %d, %v) = (%.6f, %.6f), want (%.6f, %.6f)", tt.successes, tt.n, tt.z, lo, hi, tt.wantLo, tt.wantHi)
			}
		})
	}
}

func TestWilsonProperties(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	zs := []float64{1.0, 1.645, 1.96, 2.576, 3.29}
	for iter := 0; iter < 2000; iter++ {
		n := uint64(1 + r.Intn(5000))
		s := uint64(r.Int63n(int64(n) + 1))
		z := zs[r.Intn(len(zs))]
		lo, hi := Wilson(s, n, z)
		p := float64(s) / float64(n)
		if lo < 0 || hi > 1 || lo > hi {
			t.Fatalf("Wilson(%d, %d, %v) = (%v, %v) is not an interval in [0, 1]", s, n, z, lo, hi)
		}
		if p < lo-1e-12 || p > hi+1e-12 {
			t.Fatalf("Wilson(%d, %d, %v) = (%v, %v) does not contain %v", s, n, z, lo, hi, p)
		}
		// Same proportion, ten times the data: the interval narrows.
		lo10, hi10 := Wilson(s*10, n*10, z)
		if hi10-lo10 >= hi-lo {
			t.Fatalf("interval did not narrow: n=%d width %v, n=%d width %v", n, hi-lo, n*10, hi10-lo10)
		}
		// A higher confidence gives a wider interval.
		loW, hiW := Wilson(s, n, z+0.5)
		if hiW-loW < hi-lo {
			t.Fatalf("interval at z=%v is narrower than at z=%v", z+0.5, z)
		}
	}
}

func TestTwoProportionZ(t *testing.T) {
	tests := []struct {
		name           string
		x1, n1, x2, n2 uint64
		want           float64
	}{
		{"hand computed", 30, 100, 10, 100, 0.2 / math.Sqrt(0.2*0.8*0.02)},
		{"mirrored", 10, 100, 30, 100, -0.2 / math.Sqrt(0.2*0.8*0.02)},
		{"equal proportions", 5, 50, 10, 100, 0},
		{"unequal group sizes", 9, 10, 100, 1000, 0.8 / math.Sqrt(109.0/1010*(1-109.0/1010)*(0.1+0.001))},
		{"first group empty", 0, 0, 5, 10, 0},
		{"second group empty", 5, 10, 0, 0, 0},
		{"nobody fails", 0, 10, 0, 20, 0},
		{"everybody fails", 10, 10, 20, 20, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TwoProportionZ(tt.x1, tt.n1, tt.x2, tt.n2); !approx(got, tt.want, 1e-9) {
				t.Errorf("TwoProportionZ(%d, %d, %d, %d) = %v, want %v", tt.x1, tt.n1, tt.x2, tt.n2, got, tt.want)
			}
		})
	}
	if got := TwoProportionZ(30, 100, 10, 100); !approx(got, 3.535534, 1e-6) {
		t.Errorf("z = %v, want 3.535534", got)
	}
	// One node failing everything among 40 healthy nodes is far beyond z = 4.
	if got := TwoProportionZ(50, 50, 20, 1950); got < 20 {
		t.Errorf("z = %v, want a very large value", got)
	}
}

func TestNormalCDF(t *testing.T) {
	tests := []struct {
		z, want float64
	}{
		{0, 0.5},
		{1, 0.8413447},
		{-1, 0.1586553},
		{1.96, 0.9750021},
		{2.576, 0.9950025},
		{-3, 0.0013499},
		{8, 1},
		{-40, 0},
	}
	for _, tt := range tests {
		if got := NormalCDF(tt.z); !approx(got, tt.want, 1e-6) {
			t.Errorf("NormalCDF(%v) = %v, want %v", tt.z, got, tt.want)
		}
		if got := OneSidedP(tt.z); !approx(got, 1-tt.want, 1e-6) {
			t.Errorf("OneSidedP(%v) = %v, want %v", tt.z, got, 1-tt.want)
		}
	}
	if p := OneSidedP(1.6449); !approx(p, 0.05, 1e-4) {
		t.Errorf("OneSidedP(1.6449) = %v, want 0.05", p)
	}
	// The upper tail keeps precision where 1 - CDF would round to zero.
	if p := OneSidedP(10); p <= 0 || p > 1e-20 {
		t.Errorf("OneSidedP(10) = %v, want a tiny positive number", p)
	}
}
