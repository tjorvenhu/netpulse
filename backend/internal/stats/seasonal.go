package stats

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"
)

// Level says which key a baseline estimate came from.
type Level uint8

const (
	LevelNone Level = iota
	LevelTrailing
	LevelHourOfDay
	LevelHourOfWeek
)

func (l Level) String() string {
	switch l {
	case LevelTrailing:
		return "trailing"
	case LevelHourOfDay:
		return "hour_of_day"
	case LevelHourOfWeek:
		return "hour_of_week"
	}
	return "none"
}

// Estimate is the baseline of one bucket.
type Estimate struct {
	Location float64 // median of the bucket
	Scale    float64 // MADConsistency * MAD of the bucket, not floored
	N        int     // samples in the bucket
	Level    Level
}

// OK reports whether there is a baseline at all.
func (e Estimate) OK() bool { return e.Level != LevelNone }

const (
	hoursPerDay  = 24
	hoursPerWeek = 168
)

// HourOfWeek returns 0..167 in UTC, with Monday 00:00 as 0.
func HourOfWeek(t time.Time) int {
	u := t.UTC()
	return ((int(u.Weekday())+6)%7)*hoursPerDay + u.Hour()
}

// HourOfDay returns 0..23 in UTC.
func HourOfDay(t time.Time) int { return t.UTC().Hour() }

// SeasonalOptions controls which levels a model gets. Zero or negative
// sample minimums and a zero span mean the default. A negative span switches
// the span rule off.
type SeasonalOptions struct {
	HourOfWeek           bool          // build the 168 buckets at all (false: hour of day and trailing only, saves memory)
	MinSamplesHourOfWeek int           // default 2
	MinSamplesHourOfDay  int           // default 5
	MinSamplesTrailing   int           // default 6
	MinSpanHourOfWeek    time.Duration // default 14 days: hour-of-week is only used when the seasonal samples span at least this long
}

// DefaultSeasonalOptions returns the defaults with hour-of-week enabled.
func DefaultSeasonalOptions() SeasonalOptions {
	return SeasonalOptions{
		HourOfWeek:           true,
		MinSamplesHourOfWeek: 2,
		MinSamplesHourOfDay:  5,
		MinSamplesTrailing:   6,
		MinSpanHourOfWeek:    14 * 24 * time.Hour,
	}
}

func (o SeasonalOptions) withDefaults() SeasonalOptions {
	d := DefaultSeasonalOptions()
	if o.MinSamplesHourOfWeek <= 0 {
		o.MinSamplesHourOfWeek = d.MinSamplesHourOfWeek
	}
	if o.MinSamplesHourOfDay <= 0 {
		o.MinSamplesHourOfDay = d.MinSamplesHourOfDay
	}
	if o.MinSamplesTrailing <= 0 {
		o.MinSamplesTrailing = d.MinSamplesTrailing
	}
	if o.MinSpanHourOfWeek == 0 {
		o.MinSpanHourOfWeek = d.MinSpanHourOfWeek
	}
	return o
}

// SeasonalBuilder collects samples and builds a Seasonal model from them.
type SeasonalBuilder struct {
	how      [hoursPerWeek][]float64
	trailing []float64
	seasonal int
	oldest   time.Time
	newest   time.Time
}

// NewSeasonalBuilder returns an empty builder.
func NewSeasonalBuilder() *SeasonalBuilder { return &SeasonalBuilder{} }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Add records one seasonal sample: the value of the hour that starts at t.
// NaN and Inf are ignored.
func (b *SeasonalBuilder) Add(t time.Time, v float64) {
	if !finite(v) {
		return
	}
	h := HourOfWeek(t)
	b.how[h] = append(b.how[h], v)
	if b.seasonal == 0 || t.Before(b.oldest) {
		b.oldest = t
	}
	if b.seasonal == 0 || t.After(b.newest) {
		b.newest = t
	}
	b.seasonal++
}

// AddTrailing records one sample of the trailing window (a recent 5-minute
// value). NaN and Inf are ignored.
func (b *SeasonalBuilder) AddTrailing(v float64) {
	if !finite(v) {
		return
	}
	b.trailing = append(b.trailing, v)
}

// Len returns the number of seasonal and trailing samples.
func (b *SeasonalBuilder) Len() int { return b.seasonal + len(b.trailing) }

// Span returns the time the seasonal samples cover. Samples are hourly
// values, so one sample covers one hour and 336 consecutive hourly samples
// cover exactly 14 days.
func (b *SeasonalBuilder) Span() time.Duration {
	if b.seasonal == 0 {
		return 0
	}
	return b.newest.Sub(b.oldest) + time.Hour
}

type bucket struct {
	loc   float32
	scale float32
	n     uint16
}

func makeBucket(xs []float64) bucket {
	med := Median(xs)
	n := len(xs)
	if n > math.MaxUint16 {
		n = math.MaxUint16
	}
	return bucket{loc: float32(med), scale: float32(MADConsistency * MADAround(xs, med)), n: uint16(n)}
}

func (b bucket) estimate(l Level) Estimate {
	return Estimate{Location: float64(b.loc), Scale: float64(b.scale), N: int(b.n), Level: l}
}

// Build computes the model. Buckets with fewer samples than the minimum of
// their level are left empty, so At falls through to the next coarser level
// for them.
func (b *SeasonalBuilder) Build(o SeasonalOptions) *Seasonal {
	o = o.withDefaults()
	samples := b.Len()
	if samples > math.MaxUint32 {
		samples = math.MaxUint32
	}
	s := &Seasonal{samples: uint32(samples)}

	var all []float64
	for h := 0; h < hoursPerDay; h++ {
		var xs []float64
		for d := 0; d < 7; d++ {
			xs = append(xs, b.how[d*hoursPerDay+h]...)
		}
		all = append(all, xs...)
		if len(xs) >= o.MinSamplesHourOfDay {
			if s.hod == nil {
				s.hod = make([]bucket, hoursPerDay)
			}
			s.hod[h] = makeBucket(xs)
		}
	}

	if o.HourOfWeek && b.seasonal > 0 && b.Span() >= o.MinSpanHourOfWeek {
		for h := range b.how {
			if len(b.how[h]) >= o.MinSamplesHourOfWeek {
				if s.how == nil {
					s.how = make([]bucket, hoursPerWeek)
				}
				s.how[h] = makeBucket(b.how[h])
			}
		}
	}

	src := b.trailing
	if len(src) < o.MinSamplesTrailing {
		src = all
	}
	if len(src) >= o.MinSamplesTrailing {
		s.trailing = makeBucket(src)
	}
	return s
}

// Seasonal is the compact immutable baseline of one series and metric:
// float32 location and scale and a uint16 count per bucket. The 168 buckets
// are only allocated when hour-of-week is usable.
type Seasonal struct {
	how      []bucket // nil or 168
	hod      []bucket // nil or 24
	trailing bucket
	samples  uint32
}

// At returns the baseline for the hour that contains t: the hour-of-week
// bucket if it has enough samples, else the hour-of-day bucket, else the
// trailing level, else LevelNone. A nil model gives LevelNone.
func (s *Seasonal) At(t time.Time) Estimate {
	if s == nil {
		return Estimate{}
	}
	if s.how != nil {
		if b := s.how[HourOfWeek(t)]; b.n > 0 {
			return b.estimate(LevelHourOfWeek)
		}
	}
	if s.hod != nil {
		if b := s.hod[HourOfDay(t)]; b.n > 0 {
			return b.estimate(LevelHourOfDay)
		}
	}
	return s.Trailing()
}

// Trailing returns the trailing level only, LevelNone when it has too few
// samples.
func (s *Seasonal) Trailing() Estimate {
	if s == nil || s.trailing.n == 0 {
		return Estimate{}
	}
	return s.trailing.estimate(LevelTrailing)
}

// Samples returns the number of samples the model was built from.
func (s *Seasonal) Samples() int {
	if s == nil {
		return 0
	}
	return int(s.samples)
}

const (
	seasonalVersion = 1

	flagHourOfWeek = 1 << 0
	flagHourOfDay  = 1 << 1
	flagTrailing   = 1 << 2
	flagNil        = 1 << 7

	bucketSize = 10
)

func appendBucket(dst []byte, b bucket) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(b.loc))
	dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(b.scale))
	return binary.LittleEndian.AppendUint16(dst, b.n)
}

// AppendBinary appends the model to dst: a version byte, a flags byte, the
// sample count and the levels that exist. A nil model takes two bytes, a
// full one 1936.
func (s *Seasonal) AppendBinary(dst []byte) []byte {
	if s == nil {
		return append(dst, seasonalVersion, flagNil)
	}
	var flags byte
	if s.how != nil {
		flags |= flagHourOfWeek
	}
	if s.hod != nil {
		flags |= flagHourOfDay
	}
	if s.trailing.n > 0 {
		flags |= flagTrailing
	}
	dst = append(dst, seasonalVersion, flags)
	dst = binary.LittleEndian.AppendUint32(dst, s.samples)
	for _, b := range s.hod {
		dst = appendBucket(dst, b)
	}
	for _, b := range s.how {
		dst = appendBucket(dst, b)
	}
	if s.trailing.n > 0 {
		dst = appendBucket(dst, s.trailing)
	}
	return dst
}

var errSeasonalTruncated = errors.New("stats: seasonal model truncated")

func readBuckets(b []byte, n int) ([]bucket, []byte, error) {
	if len(b) < n*bucketSize {
		return nil, nil, errSeasonalTruncated
	}
	out := make([]bucket, n)
	for i := range out {
		p := b[i*bucketSize:]
		bk := bucket{
			loc:   math.Float32frombits(binary.LittleEndian.Uint32(p)),
			scale: math.Float32frombits(binary.LittleEndian.Uint32(p[4:])),
			n:     binary.LittleEndian.Uint16(p[8:]),
		}
		if !finite(float64(bk.loc)) || !finite(float64(bk.scale)) || bk.scale < 0 {
			return nil, nil, fmt.Errorf("stats: seasonal model corrupt: bucket %d has location %v and scale %v", i, bk.loc, bk.scale)
		}
		out[i] = bk
	}
	return out, b[n*bucketSize:], nil
}

// DecodeSeasonal reads one model written by AppendBinary from the front of b
// and returns the bytes after it.
func DecodeSeasonal(b []byte) (s *Seasonal, rest []byte, err error) {
	if len(b) < 2 {
		return nil, nil, errSeasonalTruncated
	}
	if b[0] != seasonalVersion {
		return nil, nil, fmt.Errorf("stats: seasonal model version %d not supported", b[0])
	}
	flags := b[1]
	b = b[2:]
	if flags == flagNil {
		return nil, b, nil
	}
	if flags&^(flagHourOfWeek|flagHourOfDay|flagTrailing) != 0 {
		return nil, nil, fmt.Errorf("stats: seasonal model corrupt: flags %#x", flags)
	}
	if len(b) < 4 {
		return nil, nil, errSeasonalTruncated
	}
	s = &Seasonal{samples: binary.LittleEndian.Uint32(b)}
	b = b[4:]
	if flags&flagHourOfDay != 0 {
		if s.hod, b, err = readBuckets(b, hoursPerDay); err != nil {
			return nil, nil, err
		}
	}
	if flags&flagHourOfWeek != 0 {
		if s.how, b, err = readBuckets(b, hoursPerWeek); err != nil {
			return nil, nil, err
		}
	}
	if flags&flagTrailing != 0 {
		var t []bucket
		if t, b, err = readBuckets(b, 1); err != nil {
			return nil, nil, err
		}
		if t[0].n == 0 {
			return nil, nil, errors.New("stats: seasonal model corrupt: empty trailing level")
		}
		s.trailing = t[0]
	}
	return s, b, nil
}
