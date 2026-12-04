package stats

import (
	"math"
	"math/rand"
	"testing"
)

func repeat(v float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func concat(parts ...[]float64) []float64 {
	var out []float64
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func noise(r *rand.Rand, mean, sd float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = mean + sd*r.NormFloat64()
	}
	return out
}

var latencyFloor = Floor{Abs: 0.5, Rel: 0.05}

func TestCompareWindows(t *testing.T) {
	ref := []float64{40, 41, 39, 40, 42}
	test := []float64{72, 70, 74}
	tests := []struct {
		name      string
		ref, test []float64
		f         Floor
		want      Shift
	}{
		{"no floor", ref, test, Floor{}, Shift{Found: true, Before: 40, After: 72, Abs: 32, Rel: 0.8, Z: 32 / MADConsistency}},
		{"relative floor", ref, test, latencyFloor, Shift{Found: true, Before: 40, After: 72, Abs: 32, Rel: 0.8, Z: 16}},
		{"downward", test, ref, Floor{Abs: 4}, Shift{Found: true, Before: 72, After: 40, Abs: -32, Rel: -32.0 / 72, Z: -8}},
		{"identical", ref, ref, Floor{}, Shift{Found: true, Before: 40, After: 40}},
		{"constant reference without floor", repeat(5, 4), repeat(6, 4), Floor{}, Shift{Found: true, Before: 5, After: 6, Abs: 1, Rel: 0.2, Z: MaxZ}},
		{"reference at zero has no relative change", repeat(0, 4), repeat(3, 4), Floor{Abs: 1}, Shift{Found: true, Before: 0, After: 3, Abs: 3, Rel: 0, Z: 3}},
		{"empty reference", nil, test, Floor{}, Shift{}},
		{"empty test", ref, nil, Floor{}, Shift{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CompareWindows(tt.ref, tt.test, tt.f)
			if got.Found != tt.want.Found || got.Index != 0 ||
				!approx(got.Before, tt.want.Before, 1e-9) || !approx(got.After, tt.want.After, 1e-9) ||
				!approx(got.Abs, tt.want.Abs, 1e-9) || !approx(got.Rel, tt.want.Rel, 1e-9) || !approx(got.Z, tt.want.Z, 1e-9) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDetectLevelShift(t *testing.T) {
	withOutliers := concat(repeat(10, 10), repeat(20, 10))
	withOutliers[3] = 50
	withOutliers[14] = 90

	tests := []struct {
		name      string
		xs        []float64
		o         ShiftOptions
		wantFound bool
		wantIndex int
		wantAbs   float64
	}{
		{"clean shift +80 %", concat(repeat(40, 20), repeat(72, 20)), ShiftOptions{Floor: latencyFloor, MinAbs: 5, MinRel: 0.3}, true, 20, 32},
		{"clean shift early", concat(repeat(40, 3), repeat(72, 30)), ShiftOptions{Floor: latencyFloor}, true, 3, 32},
		{"clean shift late", concat(repeat(40, 30), repeat(72, 3)), ShiftOptions{Floor: latencyFloor}, true, 30, 32},
		{"defaults on a minimal series", []float64{10, 10, 10, 20, 20, 20}, ShiftOptions{}, true, 3, 10},
		{"shorter than two segments", []float64{10, 10, 20, 20}, ShiftOptions{}, false, 0, 0},
		{"shorter segments allowed", []float64{10, 10, 20, 20}, ShiftOptions{MinSegment: 2}, true, 2, 10},
		{"empty", nil, ShiftOptions{}, false, 0, 0},
		{"constant", repeat(40, 30), ShiftOptions{Floor: latencyFloor}, false, 0, 0},
		{"single spike is not a shift", concat(repeat(40, 10), []float64{400}, repeat(40, 10)), ShiftOptions{Floor: latencyFloor}, false, 0, 0},
		{"outliers before and after the shift", withOutliers, ShiftOptions{Floor: latencyFloor}, true, 10, 10},
		{"1 ms to 3 ms stays below the absolute minimum", concat(repeat(1, 15), repeat(3, 15)), ShiftOptions{Floor: latencyFloor, MinAbs: 5, MinRel: 0.3}, false, 0, 0},
		{"1 ms to 3 ms without an absolute minimum", concat(repeat(1, 15), repeat(3, 15)), ShiftOptions{Floor: latencyFloor, MinRel: 0.3}, true, 15, 2},
		{"+10 % stays below the relative minimum", concat(repeat(100, 15), repeat(110, 15)), ShiftOptions{Floor: Floor{Abs: 0.5}, MinAbs: 5, MinRel: 0.3}, false, 0, 0},
		{"+10 % with a low relative minimum", concat(repeat(100, 15), repeat(110, 15)), ShiftOptions{Floor: Floor{Abs: 0.5}, MinAbs: 5, MinRel: 0.05}, true, 15, 10},
		{"z below the minimum", concat(repeat(100, 15), repeat(110, 15)), ShiftOptions{Floor: Floor{Abs: 5}}, false, 0, 0},
		{"z minimum lowered", concat(repeat(100, 15), repeat(110, 15)), ShiftOptions{Floor: Floor{Abs: 5}, MinZ: 2}, true, 15, 10},
		{"upward shift, looking for downward", concat(repeat(40, 15), repeat(72, 15)), ShiftOptions{Floor: latencyFloor, Direction: -1}, false, 0, 0},
		{"upward shift, looking for upward", concat(repeat(40, 15), repeat(72, 15)), ShiftOptions{Floor: latencyFloor, Direction: 1}, true, 15, 32},
		{"downward shift, looking for upward", concat(repeat(72, 15), repeat(40, 15)), ShiftOptions{Floor: latencyFloor, Direction: 1}, false, 0, 0},
		{"downward shift, looking for downward", concat(repeat(72, 15), repeat(40, 15)), ShiftOptions{Floor: latencyFloor, Direction: -1}, true, 15, -32},
		{"downward shift, both directions", concat(repeat(72, 15), repeat(40, 15)), ShiftOptions{Floor: latencyFloor}, true, 15, -32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DetectLevelShift(tt.xs, tt.o)
			if got.Found != tt.wantFound {
				t.Fatalf("Found = %v, want %v (%+v)", got.Found, tt.wantFound, got)
			}
			if !tt.wantFound {
				if got != (Shift{}) {
					t.Errorf("no shift must give the zero value, got %+v", got)
				}
				return
			}
			if got.Index != tt.wantIndex || !approx(got.Abs, tt.wantAbs, 1e-9) {
				t.Errorf("got %+v, want index %d and abs %v", got, tt.wantIndex, tt.wantAbs)
			}
			if !approx(got.After-got.Before, got.Abs, 1e-9) {
				t.Errorf("Abs %v does not match After %v - Before %v", got.Abs, got.After, got.Before)
			}
			if (got.Z > 0) != (got.Abs > 0) {
				t.Errorf("Z %v and Abs %v disagree in sign", got.Z, got.Abs)
			}
		})
	}
}

func TestDetectLevelShiftCleanValues(t *testing.T) {
	got := DetectLevelShift(concat(repeat(40, 20), repeat(72, 20)), ShiftOptions{Floor: latencyFloor})
	want := Shift{Found: true, Index: 20, Before: 40, After: 72, Z: 16, Abs: 32, Rel: 0.8}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestDetectLevelShiftInNoise(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	o := ShiftOptions{Floor: Floor{Abs: 0.5, Rel: 0.02}, MinAbs: 5, MinRel: 0.3, Direction: 1}

	t.Run("finds the split", func(t *testing.T) {
		for iter := 0; iter < 200; iter++ {
			k := 5 + r.Intn(50)
			xs := concat(noise(r, 100, 3, k), noise(r, 180, 3, 60-k))
			got := DetectLevelShift(xs, o)
			if !got.Found || got.Index != k {
				t.Fatalf("shift at %d: got %+v", k, got)
			}
			if math.Abs(got.Before-100) > 8 || math.Abs(got.After-180) > 8 || math.Abs(got.Rel-0.8) > 0.15 {
				t.Fatalf("shift at %d: levels off: %+v", k, got)
			}
		}
	})

	t.Run("finds the split despite outliers", func(t *testing.T) {
		for iter := 0; iter < 200; iter++ {
			k := 10 + r.Intn(40)
			xs := concat(noise(r, 100, 3, k), noise(r, 180, 3, 60-k))
			xs[r.Intn(k-3)] = 900
			xs[k+3+r.Intn(60-k-3)] = 2
			got := DetectLevelShift(xs, o)
			if !got.Found || got.Index != k {
				t.Fatalf("shift at %d: got %+v", k, got)
			}
		}
	})

	t.Run("no shift in noise", func(t *testing.T) {
		for iter := 0; iter < 200; iter++ {
			xs := noise(r, 100, 3, 60)
			both := o
			both.Direction = 0
			if got := DetectLevelShift(xs, both); got.Found {
				t.Fatalf("spurious shift %+v in %v", got, xs)
			}
		}
	})

	t.Run("no shift in noise with rare spikes", func(t *testing.T) {
		for iter := 0; iter < 200; iter++ {
			xs := noise(r, 100, 3, 60)
			for i := 0; i < 3; i++ {
				xs[8+20*i+r.Intn(5)] = 600
			}
			if got := DetectLevelShift(xs, ShiftOptions{MinSegment: 5, Floor: o.Floor, MinAbs: 5, MinRel: 0.3}); got.Found {
				t.Fatalf("spurious shift %+v in %v", got, xs)
			}
		}
	})
}
