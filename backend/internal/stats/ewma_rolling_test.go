package stats

import (
	"math"
	"testing"
)

func TestEWMAHandComputed(t *testing.T) {
	e := NewEWMA(0.5)
	if !math.IsNaN(e.Mean()) || !math.IsNaN(e.Variance()) || !math.IsNaN(e.StdDev()) || e.N() != 0 {
		t.Fatalf("empty EWMA: mean %v variance %v n %d", e.Mean(), e.Variance(), e.N())
	}
	if z := e.Z(42, Floor{}); z != 0 {
		t.Errorf("Z before the first sample = %v, want 0", z)
	}
	steps := []struct {
		x, mean, variance float64
	}{
		{10, 10, 0},
		{20, 15, 25},
		{20, 17.5, 18.75},
		{10, 13.75, 23.4375},
	}
	for i, s := range steps {
		e.Add(s.x)
		if !approx(e.Mean(), s.mean, 1e-12) || !approx(e.Variance(), s.variance, 1e-12) {
			t.Fatalf("step %d: mean %v variance %v, want %v and %v", i, e.Mean(), e.Variance(), s.mean, s.variance)
		}
		if !approx(e.StdDev(), math.Sqrt(s.variance), 1e-12) {
			t.Fatalf("step %d: stddev %v", i, e.StdDev())
		}
		if e.N() != i+1 {
			t.Fatalf("step %d: N = %d", i, e.N())
		}
	}
}

func TestEWMAZ(t *testing.T) {
	e := NewEWMA(0.5)
	e.Add(10)
	if z := e.Z(10, Floor{}); z != 0 {
		t.Errorf("same value against zero variance: z = %v, want 0", z)
	}
	if z := e.Z(11, Floor{}); z != MaxZ {
		t.Errorf("different value against zero variance without floor: z = %v, want MaxZ", z)
	}
	if z := e.Z(11, Floor{Abs: 0.5}); z != 2 {
		t.Errorf("with floor: z = %v, want 2", z)
	}
	e.Add(20)
	e.Add(20)
	want := (30 - 17.5) / math.Sqrt(18.75)
	if z := e.Z(30, Floor{}); !approx(z, want, 1e-12) {
		t.Errorf("z = %v, want %v", z, want)
	}
	if e.N() != 3 {
		t.Errorf("Z must not add the sample, N = %d", e.N())
	}
}

func TestEWMAAlpha(t *testing.T) {
	tests := []struct {
		name  string
		alpha float64
		want  float64 // mean after adding 0 then 100
	}{
		{"alpha 1 follows the last value", 1, 100},
		{"alpha 0.1", 0.1, 10},
		{"above 1 is clamped to 1", 3, 100},
		{"NaN is clamped to 1", math.NaN(), 100},
		{"zero is clamped to the minimum", 0, 1e-4},
		{"negative is clamped to the minimum", -1, 1e-4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := NewEWMA(tt.alpha)
			e.Add(0)
			e.Add(100)
			if !approx(e.Mean(), tt.want, 1e-9) {
				t.Errorf("mean = %v, want %v", e.Mean(), tt.want)
			}
		})
	}
}

func TestEWMAConvergesAndForgets(t *testing.T) {
	e := NewEWMA(0.2)
	for i := 0; i < 200; i++ {
		e.Add(40)
	}
	if !approx(e.Mean(), 40, 1e-9) || !approx(e.Variance(), 0, 1e-9) {
		t.Fatalf("constant input: mean %v variance %v", e.Mean(), e.Variance())
	}
	for i := 0; i < 200; i++ {
		e.Add(70)
	}
	if !approx(e.Mean(), 70, 1e-6) {
		t.Errorf("after the level change the mean is %v, want 70", e.Mean())
	}
	if e.Variance() > 1e-6 {
		t.Errorf("variance did not decay: %v", e.Variance())
	}
}

func TestRollingEvictionOrder(t *testing.T) {
	r := NewRolling(3)
	if r.Len() != 0 || r.Full() || len(r.Values()) != 0 {
		t.Fatalf("new window: len %d full %v values %v", r.Len(), r.Full(), r.Values())
	}
	if !math.IsNaN(r.Mean()) || !math.IsNaN(r.Median()) || !math.IsNaN(r.Quantile(0.9)) || !math.IsNaN(r.MAD()) {
		t.Fatal("statistics of an empty window should be NaN")
	}
	steps := []struct {
		add  float64
		want []float64
		full bool
	}{
		{1, []float64{1}, false},
		{2, []float64{1, 2}, false},
		{3, []float64{1, 2, 3}, true},
		{4, []float64{2, 3, 4}, true},
		{5, []float64{3, 4, 5}, true},
		{6, []float64{4, 5, 6}, true},
		{7, []float64{5, 6, 7}, true},
	}
	for _, s := range steps {
		r.Add(s.add)
		got := r.Values()
		if len(got) != len(s.want) || r.Len() != len(s.want) || r.Full() != s.full {
			t.Fatalf("after %v: values %v len %d full %v, want %v full %v", s.add, got, r.Len(), r.Full(), s.want, s.full)
		}
		for i := range got {
			if got[i] != s.want[i] {
				t.Fatalf("after %v: values %v, want %v", s.add, got, s.want)
			}
		}
	}
}

func TestRollingStatistics(t *testing.T) {
	r := NewRolling(5)
	for _, x := range []float64{100, 200, 9, 1, 2, 2, 4} {
		r.Add(x)
	}
	// Window is 9, 1, 2, 2, 4.
	if got := r.Mean(); !approx(got, 3.6, 1e-12) {
		t.Errorf("Mean = %v, want 3.6", got)
	}
	if got := r.Median(); got != 2 {
		t.Errorf("Median = %v, want 2", got)
	}
	if got := r.Quantile(1); got != 9 {
		t.Errorf("Quantile(1) = %v, want 9", got)
	}
	if got := r.MAD(); got != 1 {
		t.Errorf("MAD = %v, want 1", got)
	}
}

func TestRollingValuesIsACopyAndSizeIsClamped(t *testing.T) {
	r := NewRolling(2)
	r.Add(1)
	r.Add(2)
	v := r.Values()
	v[0] = 99
	if r.Values()[0] != 1 {
		t.Error("Values must return a copy")
	}
	one := NewRolling(0)
	one.Add(5)
	one.Add(6)
	if got := one.Values(); len(got) != 1 || got[0] != 6 {
		t.Errorf("size 0 should behave as size 1, got %v", got)
	}
}
