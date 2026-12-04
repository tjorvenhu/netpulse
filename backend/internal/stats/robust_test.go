package stats

import (
	"math"
	"math/rand"
	"testing"
)

func TestMADKnownAnswers(t *testing.T) {
	tests := []struct {
		name string
		xs   []float64
		want float64
	}{
		{"empty", nil, math.NaN()},
		{"single", []float64{3}, 0},
		{"textbook", []float64{1, 1, 2, 2, 4, 6, 9}, 1},
		{"constant", []float64{5, 5, 5, 5}, 0},
		{"majority constant", []float64{5, 5, 5, 5, 9}, 0},
		{"symmetric", []float64{-2, -1, 0, 1, 2}, 1},
		{"even count", []float64{1, 2, 3, 4}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MAD(tt.xs); !approx(got, tt.want, 1e-12) {
				t.Errorf("MAD(%v) = %v, want %v", tt.xs, got, tt.want)
			}
			if got, want := RobustScale(tt.xs), MADConsistency*tt.want; !approx(got, want, 1e-12) {
				t.Errorf("RobustScale(%v) = %v, want %v", tt.xs, got, want)
			}
		})
	}
}

func TestMADAround(t *testing.T) {
	xs := []float64{1, 2, 3, 4, 100}
	if got := MADAround(xs, 0); got != 3 {
		t.Errorf("MADAround(xs, 0) = %v, want 3", got)
	}
	if got := MADAround(xs, 3); got != 1 {
		t.Errorf("MADAround(xs, 3) = %v, want 1", got)
	}
	if !math.IsNaN(MADAround(nil, 1)) {
		t.Error("MADAround(nil) should be NaN")
	}
}

func TestFloorApply(t *testing.T) {
	tests := []struct {
		name            string
		f               Floor
		scale, location float64
		want            float64
	}{
		{"no floor", Floor{}, 2, 100, 2},
		{"no floor zero scale", Floor{}, 0, 100, 0},
		{"abs wins", Floor{Abs: 0.5}, 0.1, 1, 0.5},
		{"rel wins", Floor{Abs: 0.5, Rel: 0.05}, 0.1, 100, 5},
		{"scale wins", Floor{Abs: 0.5, Rel: 0.05}, 9, 100, 9},
		{"rel uses magnitude", Floor{Rel: 0.1}, 0, -40, 4},
		{"NaN scale counts as zero", Floor{Abs: 1}, math.NaN(), 0, 1},
		{"negative scale counts as zero", Floor{}, -3, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.f.Apply(tt.scale, tt.location); !approx(got, tt.want, 1e-12) {
				t.Errorf("Apply(%v, %v) = %v, want %v", tt.scale, tt.location, got, tt.want)
			}
		})
	}
}

func TestRobustZKnownAnswers(t *testing.T) {
	tests := []struct {
		name               string
		x, location, scale float64
		f                  Floor
		want               float64
	}{
		{"textbook", 9, 2, 1.4826, Floor{}, 7 / 1.4826},
		{"below", 0, 2, 1.4826, Floor{}, -2 / 1.4826},
		{"at location", 2, 2, 1.4826, Floor{}, 0},
		{"MAD 0 no floor same value", 5, 5, 0, Floor{}, 0},
		{"MAD 0 no floor above", 9, 5, 0, Floor{}, MaxZ},
		{"MAD 0 no floor below", 1, 5, 0, Floor{}, -MaxZ},
		{"MAD 0 abs floor", 9, 5, 0, Floor{Abs: 2}, 2},
		{"MAD 0 rel floor", 9, 5, 0, Floor{Rel: 0.1}, 8},
		{"floor below scale has no effect", 9, 2, 1.4826, Floor{Abs: 0.1, Rel: 0.01}, 7 / 1.4826},
		{"tiny scale is capped", 1, 0, 1e-12, Floor{}, MaxZ},
		{"1 ms to 3 ms with latency floor", 3, 1, 0, Floor{Abs: 0.5, Rel: 0.05}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RobustZ(tt.x, tt.location, tt.scale, tt.f); !approx(got, tt.want, 1e-9) {
				t.Errorf("RobustZ(%v, %v, %v, %+v) = %v, want %v", tt.x, tt.location, tt.scale, tt.f, got, tt.want)
			}
		})
	}
	if !math.IsNaN(RobustZ(math.NaN(), 1, 1, Floor{})) {
		t.Error("RobustZ of NaN should be NaN")
	}
}

func TestRobustZScores(t *testing.T) {
	xs := []float64{1, 1, 2, 2, 4, 6, 9}
	got := RobustZScores(xs, Floor{})
	want := []float64{-1 / 1.4826, -1 / 1.4826, 0, 0, 2 / 1.4826, 4 / 1.4826, 7 / 1.4826}
	for i := range want {
		if !approx(got[i], want[i], 1e-9) {
			t.Errorf("z[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if got := RobustZScores(nil, Floor{}); len(got) != 0 {
		t.Errorf("RobustZScores(nil) = %v, want empty", got)
	}
	outlier := RobustZScores([]float64{5, 5, 5, 5, 9}, Floor{})
	if outlier[0] != 0 || outlier[4] != MaxZ {
		t.Errorf("MAD 0 without floor: got %v, want 0 for the constant part and MaxZ for the outlier", outlier)
	}
	floored := RobustZScores([]float64{5, 5, 5, 5, 9}, Floor{Abs: 2})
	if floored[4] != 2 {
		t.Errorf("MAD 0 with floor: outlier z = %v, want 2", floored[4])
	}
}

func TestRobustZOfConstantSeriesIsZero(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	floors := []Floor{{}, {Abs: 0.5}, {Rel: 0.05}, {Abs: 0.5, Rel: 0.05}}
	for iter := 0; iter < 200; iter++ {
		c := r.NormFloat64() * math.Pow(10, float64(r.Intn(7)-3))
		xs := make([]float64, 1+r.Intn(50))
		for i := range xs {
			xs[i] = c
		}
		for _, f := range floors {
			for i, z := range RobustZScores(xs, f) {
				if z != 0 {
					t.Fatalf("constant %v, floor %+v: z[%d] = %v, want 0", c, f, i, z)
				}
			}
		}
	}
}

func TestMADInvariance(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	for iter := 0; iter < 300; iter++ {
		xs := randomSeries(r)
		base := MAD(xs)
		shift := r.NormFloat64() * 100
		c := r.NormFloat64() * 10
		shifted := make([]float64, len(xs))
		scaled := make([]float64, len(xs))
		for i, x := range xs {
			shifted[i] = x + shift
			scaled[i] = x * c
		}
		tol := 1e-9 * (1 + math.Abs(base) + math.Abs(shift))
		if got := MAD(shifted); !approx(got, base, tol) {
			t.Fatalf("MAD changed under shift %v: %v, was %v", shift, got, base)
		}
		want := math.Abs(c) * base
		if got := MAD(scaled); !approx(got, want, 1e-9*(1+want)) {
			t.Fatalf("MAD under scaling by %v: %v, want %v", c, got, want)
		}
		if base < 0 {
			t.Fatalf("MAD negative: %v", base)
		}
	}
}

func TestRobustScaleEstimatesSigma(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	xs := make([]float64, 20000)
	for i := range xs {
		xs[i] = 50 + 4*r.NormFloat64()
	}
	if got := RobustScale(xs); math.Abs(got-4) > 0.15 {
		t.Errorf("RobustScale of N(50, 4) = %v, want about 4", got)
	}
}
