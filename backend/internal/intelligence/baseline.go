package intelligence

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// seriesModel is the learned normal of one series.
type seriesModel struct {
	key          SeriesKey
	success      *stats.Seasonal
	p50          *stats.Seasonal
	p95          *stats.Seasonal
	loss         *stats.Seasonal
	volumePerMin float64
	firstSeen    time.Time
	samples      int
}

// Baselines is the immutable set of models of one build. The engine swaps
// the whole set, so a pass never sees a half-built state.
type Baselines struct {
	BuiltAt time.Time
	Skipped int // series left out because of max_series_per_scope
	models  map[string]*seriesModel
}

// Len returns the number of series with a model.
func (b *Baselines) Len() int {
	if b == nil {
		return 0
	}
	return len(b.models)
}

// View returns the baseline of a series for the hour of at. A series without
// a model, or one that was first seen less than the warm-up period ago, is in
// warm-up.
func (b *Baselines) View(key SeriesKey, at, now time.Time, cfg Config) SeriesBaseline {
	if b == nil {
		return SeriesBaseline{WarmUp: true}
	}
	m := b.models[key.String()]
	if m == nil {
		return SeriesBaseline{WarmUp: true}
	}
	return SeriesBaseline{
		Known:        true,
		Success:      m.success.At(at),
		P50:          m.p50.At(at),
		P95:          m.p95.At(at),
		Loss:         m.loss.At(at),
		VolumePerMin: m.volumePerMin,
		FirstSeen:    m.firstSeen,
		WarmUp:       m.firstSeen.IsZero() || now.Sub(m.firstSeen) < cfg.Warmup,
	}
}

// Keys returns the keys of all models of the given kinds.
func (b *Baselines) Keys(kinds ...ScopeKind) []SeriesKey {
	if b == nil {
		return nil
	}
	var out []SeriesKey
	for _, m := range b.models {
		for _, k := range kinds {
			if m.key.Kind == k {
				out = append(out, m.key)
				break
			}
		}
	}
	return out
}

// ParseSeriesKey is the inverse of SeriesKey.String.
func ParseSeriesKey(s string) (SeriesKey, error) {
	parts := strings.Split(s, "|")
	bad := fmt.Errorf("series key %q: malformed", s)
	k := SeriesKey{Kind: ScopeKind(parts[0])}
	target := func() error {
		if len(parts) < 3 {
			return bad
		}
		id, err := uuid.Parse(parts[1])
		if err != nil {
			return bad
		}
		k.TargetID, k.Type = id, parts[2]
		return nil
	}
	switch k.Kind {
	case KindGlobal:
		return k, nil
	case KindTarget:
		return k, target()
	case KindTargetIPV, KindTargetCountry, KindTargetASN:
		if err := target(); err != nil || len(parts) != 4 {
			return k, bad
		}
		if k.Kind == KindTargetCountry {
			k.Country = parts[3]
			return k, nil
		}
		n, err := strconv.ParseUint(parts[3], 10, 32)
		if err != nil {
			return k, bad
		}
		if k.Kind == KindTargetIPV {
			k.IPVersion = uint8(n)
		} else {
			k.ASN = uint32(n)
		}
		return k, nil
	case KindCountry, KindProvider, KindCategory:
		if len(parts) != 2 {
			return k, bad
		}
		if k.Kind == KindCountry {
			k.Country = parts[1]
		} else {
			k.Group = parts[1]
		}
		return k, nil
	case KindASN:
		if len(parts) != 2 {
			return k, bad
		}
		n, err := strconv.ParseUint(parts[1], 10, 32)
		if err != nil {
			return k, bad
		}
		k.ASN = uint32(n)
		return k, nil
	}
	return k, bad
}

// HistoryRow is one bucket of one series from agg_1h or agg_5m.
type HistoryRow struct {
	Key       SeriesKey
	Bucket    time.Time
	Total, OK uint64
	P50, P95  float64 // NaN when the bucket has no latency
	Loss      float64 // NaN when the bucket has no loss value
}

// Exclusion is the time range of a confirmed incident. History of the series
// the incident covers is not learned, so an outage does not become the new
// normal.
type Exclusion struct {
	From, To  time.Time
	Targets   map[uuid.UUID]bool
	ASNs      map[uint32]bool // observer-side incidents only
	Countries map[string]bool // observer-side incidents only
	Providers map[string]bool
}

func (e Exclusion) covers(k SeriesKey) bool {
	switch k.Kind {
	case KindTarget, KindTargetIPV:
		return e.Targets[k.TargetID]
	case KindTargetCountry:
		return e.Targets[k.TargetID] || e.Countries[k.Country]
	case KindTargetASN:
		return e.Targets[k.TargetID] || e.ASNs[k.ASN]
	case KindCountry:
		return e.Countries[k.Country]
	case KindASN:
		return e.ASNs[k.ASN]
	case KindProvider:
		return e.Providers[k.Group]
	}
	return false
}

// exclusionMargin widens the incident range a little: the minutes before
// detection are already bad.
const exclusionMargin = 10 * time.Minute

type seriesAcc struct {
	key                     SeriesKey
	success, p50, p95, loss *stats.SeasonalBuilder
	volume                  uint64
	firstSeen               time.Time
	samples                 int
	excluded                int
}

func newSeriesAcc(key SeriesKey) *seriesAcc {
	return &seriesAcc{key: key, success: stats.NewSeasonalBuilder(), p50: stats.NewSeasonalBuilder(),
		p95: stats.NewSeasonalBuilder(), loss: stats.NewSeasonalBuilder()}
}

// BaselineBuilder turns history rows into models. Feed all recent (5-minute)
// rows first, in any order, then the hourly rows grouped by series: when the
// series changes, the previous one is finished and its samples are freed.
// That keeps the memory of a build at one series of hourly samples plus the
// compact models.
type BaselineBuilder struct {
	cfg        Config
	now        time.Time
	exclusions []Exclusion
	pending    map[string]*seriesAcc
	cur        *seriesAcc
	counts     map[ScopeKind]int
	out        *Baselines
	Excluded   int // history buckets left out because of a confirmed incident
}

// NewBaselineBuilder starts a build as of now.
func NewBaselineBuilder(cfg Config, now time.Time, exclusions []Exclusion) *BaselineBuilder {
	return &BaselineBuilder{cfg: cfg, now: now, exclusions: exclusions, pending: map[string]*seriesAcc{},
		counts: map[ScopeKind]int{}, out: &Baselines{BuiltAt: now, models: map[string]*seriesModel{}}}
}

func (b *BaselineBuilder) isExcluded(key SeriesKey, from, to time.Time) bool {
	for _, e := range b.exclusions {
		if from.Before(e.To.Add(exclusionMargin)) && to.After(e.From.Add(-exclusionMargin)) && e.covers(key) {
			return true
		}
	}
	return false
}

func (a *seriesAcc) seen(t time.Time) {
	if a.firstSeen.IsZero() || t.Before(a.firstSeen) {
		a.firstSeen = t
	}
}

// AddRecent adds one 5-minute bucket: a sample of the trailing baseline and
// of the expected volume.
func (b *BaselineBuilder) AddRecent(r HistoryRow) {
	a := b.pending[r.Key.String()]
	if a == nil {
		a = newSeriesAcc(r.Key)
		b.pending[r.Key.String()] = a
	}
	a.seen(r.Bucket)
	if b.now.Sub(r.Bucket) <= time.Duration(b.cfg.VolumeRefHours)*time.Hour {
		a.volume += r.Total
	}
	if b.isExcluded(r.Key, r.Bucket, r.Bucket.Add(5*time.Minute)) {
		a.excluded++
		b.Excluded++
		return
	}
	if r.Total < uint64(b.cfg.BaselineMinBucketSamples) {
		return
	}
	a.samples++
	a.success.AddTrailing(rate(r.OK, r.Total))
	a.p50.AddTrailing(r.P50)
	a.p95.AddTrailing(r.P95)
	a.loss.AddTrailing(r.Loss)
}

// AddHourly adds one hourly bucket. Rows of one series must be contiguous.
func (b *BaselineBuilder) AddHourly(r HistoryRow) {
	if b.cur == nil || b.cur.key != r.Key {
		b.finishCurrent()
		ks := r.Key.String()
		b.cur = b.pending[ks]
		delete(b.pending, ks)
		if b.cur == nil {
			b.cur = newSeriesAcc(r.Key)
		}
	}
	a := b.cur
	a.seen(r.Bucket)
	if b.isExcluded(r.Key, r.Bucket, r.Bucket.Add(time.Hour)) {
		a.excluded++
		b.Excluded++
		return
	}
	if r.Total < uint64(b.cfg.BaselineMinBucketSamples) {
		return
	}
	a.samples++
	a.success.Add(r.Bucket, rate(r.OK, r.Total))
	a.p50.Add(r.Bucket, r.P50)
	a.p95.Add(r.Bucket, r.P95)
	a.loss.Add(r.Bucket, r.Loss)
}

func (b *BaselineBuilder) finishCurrent() {
	if b.cur == nil {
		return
	}
	b.finish(b.cur)
	b.cur = nil
}

func (b *BaselineBuilder) finish(a *seriesAcc) {
	if b.cfg.MaxSeriesPerScope > 0 && b.counts[a.key.Kind] >= b.cfg.MaxSeriesPerScope {
		b.out.Skipped++
		return
	}
	b.counts[a.key.Kind]++
	o := stats.SeasonalOptions{
		HourOfWeek:           !a.key.Kind.crossKind(),
		MinSamplesHourOfWeek: b.cfg.BaselineMinHourOfWeek,
		MinSamplesHourOfDay:  b.cfg.BaselineMinHourOfDay,
		MinSamplesTrailing:   b.cfg.BaselineMinTrailing,
	}
	m := &seriesModel{key: a.key, firstSeen: a.firstSeen, samples: a.samples,
		success: a.success.Build(o), p50: a.p50.Build(o), p95: a.p95.Build(o), loss: a.loss.Build(o)}
	if b.cfg.VolumeRefHours > 0 {
		m.volumePerMin = float64(a.volume) / float64(b.cfg.VolumeRefHours*60)
	}
	b.out.models[a.key.String()] = m
}

// Build finishes all series and returns the models.
func (b *BaselineBuilder) Build() *Baselines {
	b.finishCurrent()
	for _, a := range b.pending {
		b.finish(a)
	}
	b.pending = map[string]*seriesAcc{}
	return b.out
}

const modelVersion = 1

func (m *seriesModel) encode() []byte {
	buf := make([]byte, 0, 256)
	buf = append(buf, modelVersion)
	var first int64
	if !m.firstSeen.IsZero() {
		first = m.firstSeen.Unix()
	}
	buf = binary.LittleEndian.AppendUint64(buf, uint64(first))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(m.samples))
	buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(m.volumePerMin))
	for _, s := range []*stats.Seasonal{m.success, m.p50, m.p95, m.loss} {
		buf = s.AppendBinary(buf)
	}
	return buf
}

func decodeModel(key SeriesKey, b []byte) (*seriesModel, error) {
	if len(b) < 21 || b[0] != modelVersion {
		return nil, errors.New("baseline model: unknown version or truncated")
	}
	m := &seriesModel{key: key}
	if first := int64(binary.LittleEndian.Uint64(b[1:9])); first != 0 {
		m.firstSeen = time.Unix(first, 0).UTC()
	}
	m.samples = int(binary.LittleEndian.Uint32(b[9:13]))
	m.volumePerMin = math.Float64frombits(binary.LittleEndian.Uint64(b[13:21]))
	if !finite(m.volumePerMin) || m.volumePerMin < 0 {
		return nil, errors.New("baseline model: bad volume")
	}
	rest := b[21:]
	var err error
	for _, dst := range []**stats.Seasonal{&m.success, &m.p50, &m.p95, &m.loss} {
		if *dst, rest, err = stats.DecodeSeasonal(rest); err != nil {
			return nil, fmt.Errorf("baseline model: %w", err)
		}
	}
	if len(rest) != 0 {
		return nil, errors.New("baseline model: trailing bytes")
	}
	return m, nil
}
