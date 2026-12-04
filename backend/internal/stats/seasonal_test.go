package stats

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// monday is 2026-01-05 00:00 UTC, a Monday.
var monday = time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)

func TestHourOfWeek(t *testing.T) {
	cest := time.FixedZone("UTC+2", 2*3600)
	pst := time.FixedZone("UTC-8", -8*3600)
	tests := []struct {
		name    string
		t       time.Time
		wantHoW int
		wantHoD int
	}{
		{"Monday midnight", monday, 0, 0},
		{"Monday 23:59", monday.Add(23*time.Hour + 59*time.Minute), 23, 23},
		{"Tuesday midnight", monday.Add(24 * time.Hour), 24, 0},
		{"Thursday 13:00", time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC), 85, 13},
		{"Sunday 23:00", time.Date(2026, 1, 11, 23, 0, 0, 0, time.UTC), 167, 23},
		{"Monday 01:00 at UTC+2 is Sunday 23:00 UTC", time.Date(2026, 1, 5, 1, 0, 0, 0, cest), 167, 23},
		{"Sunday 20:00 at UTC-8 is Monday 04:00 UTC", time.Date(2026, 1, 4, 20, 0, 0, 0, pst), 4, 4},
		{"one week later is the same bucket", monday.Add(7*24*time.Hour + 5*time.Hour), 5, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HourOfWeek(tt.t); got != tt.wantHoW {
				t.Errorf("HourOfWeek = %d, want %d", got, tt.wantHoW)
			}
			if got := HourOfDay(tt.t); got != tt.wantHoD {
				t.Errorf("HourOfDay = %d, want %d", got, tt.wantHoD)
			}
		})
	}
	for h := 0; h < 2*hoursPerWeek; h++ {
		if got := HourOfWeek(monday.Add(time.Duration(h) * time.Hour)); got != h%hoursPerWeek {
			t.Fatalf("hour %d after Monday: HourOfWeek = %d", h, got)
		}
	}
}

func TestLevelString(t *testing.T) {
	want := map[Level]string{LevelNone: "none", LevelTrailing: "trailing", LevelHourOfDay: "hour_of_day", LevelHourOfWeek: "hour_of_week", Level(9): "none"}
	for l, s := range want {
		if l.String() != s {
			t.Errorf("Level(%d).String() = %q, want %q", l, l.String(), s)
		}
	}
	if (Estimate{}).OK() || !(Estimate{Level: LevelTrailing}).OK() {
		t.Error("Estimate.OK is wrong")
	}
}

// fill adds one sample per hour for the given number of hours. The value of
// hour h in week w is value(h mod 168, w).
func fill(b *SeasonalBuilder, start time.Time, hours int, value func(how, week int) float64) {
	for h := 0; h < hours; h++ {
		at := start.Add(time.Duration(h) * time.Hour)
		b.Add(at, value(HourOfWeek(at), h/hoursPerWeek))
	}
}

func TestSeasonalHourOfWeek(t *testing.T) {
	b := NewSeasonalBuilder()
	fill(b, monday, 3*hoursPerWeek, func(how, week int) float64 { return float64(how) + float64(week) })
	if b.Len() != 3*hoursPerWeek {
		t.Fatalf("Len = %d", b.Len())
	}
	s := b.Build(DefaultSeasonalOptions())
	if s.Samples() != 3*hoursPerWeek {
		t.Errorf("Samples = %d", s.Samples())
	}
	for h := 0; h < hoursPerWeek; h++ {
		// Any later week maps to the same bucket.
		e := s.At(monday.Add(time.Duration(h+10*hoursPerWeek) * time.Hour))
		if e.Level != LevelHourOfWeek || e.N != 3 {
			t.Fatalf("hour %d: level %v n %d, want hour_of_week with 3 samples", h, e.Level, e.N)
		}
		if !approx(e.Location, float64(h)+1, 1e-4) {
			t.Fatalf("hour %d: location %v, want %v", h, e.Location, float64(h)+1)
		}
		if !approx(e.Scale, MADConsistency, 1e-4) {
			t.Fatalf("hour %d: scale %v, want %v", h, e.Scale, MADConsistency)
		}
	}
}

func TestSeasonalFallbackChain(t *testing.T) {
	hourValue := func(how, week int) float64 { return float64(how % hoursPerDay) }

	t.Run("exactly two weeks is enough for hour of week", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 2*hoursPerWeek, hourValue)
		if b.Span() != 14*24*time.Hour {
			t.Fatalf("Span = %v, want 14 days", b.Span())
		}
		e := b.Build(DefaultSeasonalOptions()).At(monday.Add(30 * time.Hour))
		if e.Level != LevelHourOfWeek || e.N != 2 || e.Location != 6 {
			t.Errorf("got %+v, want hour_of_week n=2 location=6", e)
		}
	})

	t.Run("ten days fall back to hour of day", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 10*hoursPerDay, hourValue)
		s := b.Build(DefaultSeasonalOptions())
		for h := 0; h < hoursPerWeek; h++ {
			e := s.At(monday.Add(time.Duration(h) * time.Hour))
			if e.Level != LevelHourOfDay || e.N != 10 || e.Location != float64(h%hoursPerDay) {
				t.Fatalf("hour %d: got %+v, want hour_of_day n=10 location=%d", h, e, h%hoursPerDay)
			}
		}
	})

	t.Run("hour of week switched off", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 3*hoursPerWeek, hourValue)
		o := DefaultSeasonalOptions()
		o.HourOfWeek = false
		e := b.Build(o).At(monday.Add(3 * time.Hour))
		if e.Level != LevelHourOfDay || e.N != 21 {
			t.Errorf("got %+v, want hour_of_day n=21", e)
		}
	})

	t.Run("zero options mean the default minimums and no hour of week", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 3*hoursPerWeek, hourValue)
		e := b.Build(SeasonalOptions{}).At(monday)
		if e.Level != LevelHourOfDay || e.N != 21 {
			t.Errorf("got %+v, want hour_of_day n=21", e)
		}
	})

	t.Run("a sparse hour-of-week bucket falls back to hour of day for that hour only", func(t *testing.T) {
		b := NewSeasonalBuilder()
		gap := 50 // Wednesday 02:00
		for h := 0; h < 3*hoursPerWeek; h++ {
			if h%hoursPerWeek == gap && h/hoursPerWeek != 1 {
				continue
			}
			b.Add(monday.Add(time.Duration(h)*time.Hour), 7)
		}
		s := b.Build(DefaultSeasonalOptions())
		if e := s.At(monday.Add(time.Duration(gap) * time.Hour)); e.Level != LevelHourOfDay || e.N != 19 {
			t.Errorf("gap bucket: got %+v, want hour_of_day n=19", e)
		}
		if e := s.At(monday.Add(time.Duration(gap+1) * time.Hour)); e.Level != LevelHourOfWeek || e.N != 3 {
			t.Errorf("neighbour bucket: got %+v, want hour_of_week n=3", e)
		}
	})

	t.Run("a few hours of history use the trailing samples", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 3, func(int, int) float64 { return 1000 })
		for i := 0; i < 12; i++ {
			b.AddTrailing(float64(40 + i%3))
		}
		if b.Len() != 15 {
			t.Fatalf("Len = %d, want 15", b.Len())
		}
		s := b.Build(DefaultSeasonalOptions())
		e := s.At(monday.Add(time.Hour))
		if e.Level != LevelTrailing || e.N != 12 || e.Location != 41 {
			t.Errorf("got %+v, want trailing n=12 location=41", e)
		}
		if got := s.Trailing(); got != e {
			t.Errorf("Trailing() = %+v, want %+v", got, e)
		}
	})

	t.Run("too few trailing samples: trailing level from the seasonal samples", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 8, func(how, _ int) float64 { return float64(how) })
		b.AddTrailing(500)
		b.AddTrailing(500)
		e := b.Build(DefaultSeasonalOptions()).At(monday.Add(100 * time.Hour))
		if e.Level != LevelTrailing || e.N != 8 || e.Location != 3.5 {
			t.Errorf("got %+v, want trailing n=8 location=3.5", e)
		}
	})

	t.Run("trailing samples win over seasonal samples for the trailing level", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 3*hoursPerWeek, func(int, int) float64 { return 10 })
		for i := 0; i < 6; i++ {
			b.AddTrailing(20)
		}
		s := b.Build(DefaultSeasonalOptions())
		if e := s.Trailing(); e.Level != LevelTrailing || e.Location != 20 || e.N != 6 {
			t.Errorf("Trailing() = %+v, want location 20 from 6 samples", e)
		}
		if e := s.At(monday); e.Level != LevelHourOfWeek || e.Location != 10 {
			t.Errorf("At = %+v, want hour_of_week location 10", e)
		}
	})

	t.Run("too little of everything gives none", func(t *testing.T) {
		b := NewSeasonalBuilder()
		fill(b, monday, 3, func(int, int) float64 { return 1 })
		b.AddTrailing(1)
		s := b.Build(DefaultSeasonalOptions())
		if e := s.At(monday); e.OK() || e.Level != LevelNone || e.N != 0 {
			t.Errorf("got %+v, want none", e)
		}
		if s.Trailing().OK() {
			t.Error("Trailing should be none")
		}
		if s.Samples() != 4 {
			t.Errorf("Samples = %d, want 4", s.Samples())
		}
	})

	t.Run("empty builder and nil model", func(t *testing.T) {
		s := NewSeasonalBuilder().Build(DefaultSeasonalOptions())
		if s == nil || s.At(monday).OK() || s.Samples() != 0 {
			t.Errorf("empty model: %+v", s)
		}
		var none *Seasonal
		if none.At(monday).OK() || none.Trailing().OK() || none.Samples() != 0 {
			t.Error("nil model must behave as empty")
		}
	})
}

func TestSeasonalSpanRule(t *testing.T) {
	sameHour := func(weeks ...int) *SeasonalBuilder {
		b := NewSeasonalBuilder()
		for _, w := range weeks {
			b.Add(monday.Add(time.Duration(w)*7*24*time.Hour+9*time.Hour), 5)
		}
		return b
	}
	at := monday.Add(9 * time.Hour)

	t.Run("two samples one week apart do not span two weeks", func(t *testing.T) {
		b := sameHour(0, 1)
		if b.Span() != 7*24*time.Hour+time.Hour {
			t.Fatalf("Span = %v", b.Span())
		}
		if e := b.Build(DefaultSeasonalOptions()).At(at); e.OK() {
			t.Errorf("got %+v, want none: two samples, span one week", e)
		}
	})
	t.Run("two samples two weeks apart qualify", func(t *testing.T) {
		if e := sameHour(0, 2).Build(DefaultSeasonalOptions()).At(at); e.Level != LevelHourOfWeek || e.N != 2 {
			t.Errorf("got %+v, want hour_of_week n=2", e)
		}
	})
	t.Run("a shorter span can be configured", func(t *testing.T) {
		o := DefaultSeasonalOptions()
		o.MinSpanHourOfWeek = 7 * 24 * time.Hour
		if e := sameHour(0, 1).Build(o).At(at); e.Level != LevelHourOfWeek || e.N != 2 {
			t.Errorf("got %+v, want hour_of_week n=2", e)
		}
	})
	t.Run("a negative span switches the rule off", func(t *testing.T) {
		o := DefaultSeasonalOptions()
		o.MinSpanHourOfWeek = -1
		o.MinSamplesHourOfWeek = 1
		if e := sameHour(0).Build(o).At(at); e.Level != LevelHourOfWeek || e.N != 1 {
			t.Errorf("got %+v, want hour_of_week n=1", e)
		}
	})
	t.Run("minimum samples per bucket", func(t *testing.T) {
		o := DefaultSeasonalOptions()
		o.MinSamplesHourOfWeek = 3
		if e := sameHour(0, 2).Build(o).At(at); e.OK() {
			t.Errorf("got %+v, want none with a minimum of 3", e)
		}
		if e := sameHour(0, 1, 2).Build(o).At(at); e.Level != LevelHourOfWeek || e.N != 3 {
			t.Errorf("got %+v, want hour_of_week n=3", e)
		}
	})
	t.Run("samples out of order", func(t *testing.T) {
		if got := sameHour(2, 0, 1).Span(); got != 14*24*time.Hour+time.Hour {
			t.Errorf("Span = %v", got)
		}
	})
}

func TestSeasonalIgnoresNonFinite(t *testing.T) {
	b := NewSeasonalBuilder()
	b.Add(monday, math.NaN())
	b.Add(monday, math.Inf(1))
	b.Add(monday, math.Inf(-1))
	b.AddTrailing(math.NaN())
	b.AddTrailing(math.Inf(1))
	if b.Len() != 0 || b.Span() != 0 {
		t.Errorf("Len = %d, Span = %v, want 0", b.Len(), b.Span())
	}
}

func TestSeasonalIsRobust(t *testing.T) {
	// One of five weeks had an outage in this hour. The median does not move.
	b := NewSeasonalBuilder()
	for w := 0; w < 5; w++ {
		v := 0.99
		if w == 2 {
			v = 0.30
		}
		b.Add(monday.Add(time.Duration(w)*7*24*time.Hour), v)
	}
	e := b.Build(DefaultSeasonalOptions()).At(monday)
	if e.Level != LevelHourOfWeek || !approx(e.Location, 0.99, 1e-6) || e.Scale != 0 {
		t.Errorf("got %+v, want location 0.99 and scale 0", e)
	}
}

func sameModel(t *testing.T, got, want *Seasonal) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("nil mismatch: got %v, want %v", got, want)
	}
	if got.Samples() != want.Samples() {
		t.Errorf("Samples = %d, want %d", got.Samples(), want.Samples())
	}
	if got.Trailing() != want.Trailing() {
		t.Errorf("Trailing = %+v, want %+v", got.Trailing(), want.Trailing())
	}
	for h := 0; h < hoursPerWeek; h++ {
		at := monday.Add(time.Duration(h) * time.Hour)
		if g, w := got.At(at), want.At(at); g != w {
			t.Fatalf("hour %d: %+v, want %+v", h, g, w)
		}
	}
}

func TestSeasonalBinaryRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	noisy := func(int, int) float64 { return 40 + 5*r.NormFloat64() }

	full := NewSeasonalBuilder()
	fill(full, monday, 4*hoursPerWeek, noisy)
	for i := 0; i < 100; i++ {
		full.AddTrailing(noisy(0, 0))
	}
	noHoW := DefaultSeasonalOptions()
	noHoW.HourOfWeek = false
	trailingOnly := NewSeasonalBuilder()
	for i := 0; i < 10; i++ {
		trailingOnly.AddTrailing(float64(i))
	}
	sparse := NewSeasonalBuilder()
	fill(sparse, monday, 3, noisy)

	tests := []struct {
		name string
		s    *Seasonal
		size int
	}{
		{"nil", nil, 2},
		{"empty", NewSeasonalBuilder().Build(DefaultSeasonalOptions()), 6},
		{"below every minimum", sparse.Build(DefaultSeasonalOptions()), 6},
		{"trailing only", trailingOnly.Build(DefaultSeasonalOptions()), 16},
		{"without hour of week", full.Build(noHoW), 6 + 240 + 10},
		{"full", full.Build(DefaultSeasonalOptions()), 6 + 240 + 1680 + 10},
	}
	var all []byte
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enc := tt.s.AppendBinary(nil)
			if len(enc) != tt.size {
				t.Errorf("encoded size = %d, want %d", len(enc), tt.size)
			}
			got, rest, err := DecodeSeasonal(enc)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(rest) != 0 {
				t.Errorf("rest = %d bytes, want 0", len(rest))
			}
			sameModel(t, got, tt.s)

			prefixed := tt.s.AppendBinary([]byte("xy"))
			if string(prefixed[:2]) != "xy" || len(prefixed) != 2+len(enc) {
				t.Error("AppendBinary must append to dst")
			}
		})
		all = tt.s.AppendBinary(all)
	}

	t.Run("several models in one buffer", func(t *testing.T) {
		rest := append(all, 0xAA)
		for _, tt := range tests {
			var got *Seasonal
			var err error
			got, rest, err = DecodeSeasonal(rest)
			if err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			sameModel(t, got, tt.s)
		}
		if len(rest) != 1 || rest[0] != 0xAA {
			t.Errorf("rest = %v, want the trailing byte", rest)
		}
	})
}

func TestDecodeSeasonalRejectsCorruptInput(t *testing.T) {
	b := NewSeasonalBuilder()
	fill(b, monday, 3*hoursPerWeek, func(how, _ int) float64 { return float64(how) })
	for i := 0; i < 10; i++ {
		b.AddTrailing(1)
	}
	good := b.Build(DefaultSeasonalOptions()).AppendBinary(nil)

	mutate := func(f func(b []byte)) []byte {
		c := append([]byte(nil), good...)
		f(c)
		return c
	}
	nan := math.Float32bits(float32(math.NaN()))
	tests := []struct {
		name string
		in   []byte
	}{
		{"empty", nil},
		{"one byte", good[:1]},
		{"header only", good[:2]},
		{"sample count cut", good[:5]},
		{"hour of day cut", good[:100]},
		{"hour of week cut", good[:1000]},
		{"trailing cut", good[:len(good)-1]},
		{"unknown version", mutate(func(b []byte) { b[0] = 99 })},
		{"unknown flag", mutate(func(b []byte) { b[1] |= 1 << 4 })},
		{"nil flag with levels", mutate(func(b []byte) { b[1] |= flagNil })},
		{"NaN location", mutate(func(b []byte) { b[6], b[7], b[8], b[9] = byte(nan), byte(nan>>8), byte(nan>>16), byte(nan>>24) })},
		{"negative scale", mutate(func(b []byte) { b[13] |= 0x80 })},
		{"empty trailing level", mutate(func(b []byte) { b[len(b)-1], b[len(b)-2] = 0, 0 })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if s, _, err := DecodeSeasonal(tt.in); err == nil {
				t.Errorf("no error, got model %+v", s)
			}
		})
	}
	if _, _, err := DecodeSeasonal(good); err != nil {
		t.Fatalf("the unmodified encoding must decode: %v", err)
	}
}

func TestSeasonalCountSaturates(t *testing.T) {
	b := NewSeasonalBuilder()
	for i := 0; i < 70000; i++ {
		b.AddTrailing(1)
	}
	if e := b.Build(DefaultSeasonalOptions()).Trailing(); e.N != math.MaxUint16 {
		t.Errorf("N = %d, want %d", e.N, math.MaxUint16)
	}
}

func BenchmarkSeasonalBuild(b *testing.B) {
	r := rand.New(rand.NewSource(1))
	sb := NewSeasonalBuilder()
	fill(sb, monday, 4*hoursPerWeek, func(int, int) float64 { return 40 + 5*r.NormFloat64() })
	for i := 0; i < 288; i++ {
		sb.AddTrailing(40 + 5*r.NormFloat64())
	}
	o := DefaultSeasonalOptions()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sb.Build(o)
	}
}

func BenchmarkSeasonalAt(b *testing.B) {
	sb := NewSeasonalBuilder()
	fill(sb, monday, 4*hoursPerWeek, func(how, _ int) float64 { return float64(how) })
	s := sb.Build(DefaultSeasonalOptions())
	at := monday.Add(77 * time.Hour)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.At(at)
	}
}
