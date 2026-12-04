package intelligence

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// wed is a Wednesday noon.
var wed = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

// hourly feeds one row per hour over [from, to). rate gives the success rate
// of the hour, 40 measurements each.
func hourly(b *BaselineBuilder, key SeriesKey, from, to time.Time, rate func(time.Time) float64) {
	for at := from; at.Before(to); at = at.Add(time.Hour) {
		ok := uint64(math.Round(40 * rate(at)))
		b.AddHourly(HistoryRow{Key: key, Bucket: at, Total: 40, OK: ok, P50: 20, P95: 40, Loss: 0.5})
	}
}

func always(v float64) func(time.Time) float64 { return func(time.Time) float64 { return v } }

func TestBaselineLevels(t *testing.T) {
	cfg := DefaultConfig()
	key := targetKey("dns")
	cross := SeriesKey{Kind: KindTargetCountry, TargetID: key.TargetID, Type: "dns", Country: "DE"}
	crossASN := SeriesKey{Kind: KindTargetASN, TargetID: key.TargetID, Type: "dns", ASN: 3320}
	// Wednesday noon is always a little worse than the rest of the week.
	noonDip := func(at time.Time) float64 {
		if at.Weekday() == time.Wednesday && at.Hour() == 12 {
			return 0.9
		}
		return 1
	}

	tests := []struct {
		name  string
		key   SeriesKey
		days  int
		rate  func(time.Time) float64
		at    time.Time
		level stats.Level
		n     int
		loc   float64
	}{
		{"three weeks: the hour of the week", key, 21, noonDip, wed, stats.LevelHourOfWeek, 3, 0.9},
		{"three weeks: another hour of the week", key, 21, noonDip, wed.Add(time.Hour), stats.LevelHourOfWeek, 3, 1},
		// Less than 14 days of history: the hour of the day over all days.
		{"ten days: the hour of the day", key, 10, noonDip, wed, stats.LevelHourOfDay, 10, 1},
		{"six days: the hour of the day", key, 6, always(1), wed, stats.LevelHourOfDay, 6, 1},
		// Four samples per hour of the day are too few: everything pooled.
		{"four days: trailing", key, 4, always(1), wed, stats.LevelTrailing, 96, 1},
		// The cross series of target and country or ASN follow the same rules.
		{"cross series by country: the hour of the week", cross, 21, noonDip, wed, stats.LevelHourOfWeek, 3, 0.9},
		{"cross series by ASN: the hour of the week", crossASN, 21, noonDip, wed, stats.LevelHourOfWeek, 3, 0.9},
		{"cross series by ASN: another hour of the week", crossASN, 21, noonDip, wed.Add(time.Hour), stats.LevelHourOfWeek, 3, 1},
		{"cross series, ten days: the hour of the day", cross, 10, noonDip, wed, stats.LevelHourOfDay, 10, 1},
		{"cross series, four days: trailing", crossASN, 4, always(1), wed, stats.LevelTrailing, 96, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := NewBaselineBuilder(cfg, wed, nil)
			hourly(b, tc.key, wed.AddDate(0, 0, -tc.days), wed, tc.rate)
			set := b.Build()
			v := set.View(tc.key, tc.at, wed, cfg)
			if !v.Known || !v.Success.OK() {
				t.Fatalf("no baseline: %+v", v)
			}
			if v.Success.Level != tc.level || v.Success.N != tc.n || !near(v.Success.Location, tc.loc, 1e-6) {
				t.Errorf("success = %+v, want %s with %d samples at %v", v.Success, tc.level, tc.n, tc.loc)
			}
			if v.P50.Level != tc.level || !near(v.P50.Location, 20, 1e-6) || !near(v.P95.Location, 40, 1e-6) || !near(v.Loss.Location, 0.5, 1e-6) {
				t.Errorf("latency and loss: %+v %+v %+v", v.P50, v.P95, v.Loss)
			}
			if !v.FirstSeen.Equal(wed.AddDate(0, 0, -tc.days)) {
				t.Errorf("first seen = %v", v.FirstSeen)
			}
		})
	}

	t.Run("five hours are no baseline", func(t *testing.T) {
		b := NewBaselineBuilder(cfg, wed, nil)
		hourly(b, key, wed.Add(-5*time.Hour), wed, always(1))
		v := b.Build().View(key, wed, wed, cfg)
		if !v.Known || v.Success.OK() || !v.WarmUp {
			t.Errorf("baseline = %+v, want a known series without estimate, in warm-up", v)
		}
	})
	t.Run("buckets with fewer than three measurements are not samples", func(t *testing.T) {
		b := NewBaselineBuilder(cfg, wed, nil)
		for at := wed.AddDate(0, 0, -6); at.Before(wed); at = at.Add(time.Hour) {
			b.AddHourly(HistoryRow{Key: key, Bucket: at, Total: 2, OK: 0, P50: 900, P95: 900, Loss: 100})
		}
		hourly(b, key, wed.AddDate(0, 0, -6), wed, always(1))
		v := b.Build().View(key, wed, wed, cfg)
		if v.Success.N != 6 || !near(v.Success.Location, 1, 1e-6) || !near(v.P50.Location, 20, 1e-6) {
			t.Errorf("baseline = %+v", v)
		}
	})
	t.Run("hours without latency or loss", func(t *testing.T) {
		b := NewBaselineBuilder(cfg, wed, nil)
		for at := wed.AddDate(0, 0, -6); at.Before(wed); at = at.Add(time.Hour) {
			b.AddHourly(HistoryRow{Key: key, Bucket: at, Total: 40, OK: 40, P50: math.NaN(), P95: math.NaN(), Loss: math.NaN()})
		}
		v := b.Build().View(key, wed, wed, cfg)
		if !v.Success.OK() || v.P50.OK() || v.P95.OK() || v.Loss.OK() {
			t.Errorf("baseline = %+v, want a success rate only", v)
		}
	})
}

// A target seen from one country or network can have its own weekly rhythm
// (a local maintenance window, a regional peak). Detection judges the cross
// series against the hour of the week, not against all days at that hour.
func TestCrossSeriesHourOfWeekInDetection(t *testing.T) {
	cfg := DefaultConfig()
	target := targetKey("dns").TargetID
	weeklyDip := func(at time.Time) float64 {
		if at.Weekday() == time.Wednesday && at.Hour() == 12 {
			return 0.6
		}
		return 1
	}
	for _, key := range []SeriesKey{
		{Kind: KindTargetCountry, TargetID: target, Type: "dns", Country: "DE"},
		{Kind: KindTargetASN, TargetID: target, Type: "dns", ASN: 3320},
	} {
		t.Run(string(key.Kind), func(t *testing.T) {
			b := NewBaselineBuilder(cfg, wed.Add(2*time.Hour), nil)
			hourly(b, key, wed.AddDate(0, 0, -21), wed, weeklyDip)
			set := b.Build()
			w := win(200, 120)

			// Wednesday noon: 60 % is the usual level of this hour.
			ev := EvaluateSeries(key, w, set.View(key, wed.Add(30*time.Minute), wed.Add(2*time.Hour), cfg), cfg)
			if ev.Availability.State != StateOK {
				t.Fatalf("noon: state %v, reason %q, want ok against the hour of the week", ev.Availability.State, ev.Availability.Reason)
			}
			if ev.Availability.Base == nil || ev.Availability.Base.Level != "hour_of_week" || !near(ev.Availability.Base.Location, 0.6, 1e-6) {
				t.Fatalf("noon baseline: %+v", ev.Availability.Base)
			}

			// One hour later the same rate is a drop.
			ev = EvaluateSeries(key, w, set.View(key, wed.Add(90*time.Minute), wed.Add(2*time.Hour), cfg), cfg)
			if ev.Availability.State != StateFiring || ev.Availability.Base == nil || ev.Availability.Base.Level != "hour_of_week" {
				t.Fatalf("13:00: state %v, baseline %+v, want firing against the hour of the week", ev.Availability.State, ev.Availability.Base)
			}
		})
	}
}

func TestBaselineTrailingAndVolume(t *testing.T) {
	cfg := DefaultConfig()
	key := targetKey("dns")
	b := NewBaselineBuilder(cfg, wed, nil)
	// 24 hours of 5-minute buckets, 50 measurements each, 96 % success.
	for at := wed.Add(-24 * time.Hour); at.Before(wed); at = at.Add(5 * time.Minute) {
		b.AddRecent(HistoryRow{Key: key, Bucket: at, Total: 50, OK: 48, P50: 22, P95: 44, Loss: 1})
	}
	hourly(b, key, wed.AddDate(0, 0, -21), wed, always(1))
	set := b.Build()
	if set.Len() != 1 {
		t.Fatalf("models = %d, want the recent and the hourly rows in one", set.Len())
	}
	v := set.View(key, wed, wed, cfg)
	if v.Success.Level != stats.LevelHourOfWeek || !near(v.Success.Location, 1, 1e-6) {
		t.Errorf("seasonal level: %+v", v.Success)
	}
	// Volume: the 72 buckets of the last six hours, older ones do not count.
	if want := 72.0 * 50 / 360; !near(v.VolumePerMin, want, 1e-9) {
		t.Errorf("volume per minute = %v, want %v", v.VolumePerMin, want)
	}
	m := set.models[key.String()]
	if tr := m.success.Trailing(); tr.Level != stats.LevelTrailing || tr.N != 288 || !near(tr.Location, 0.96, 1e-6) {
		t.Errorf("trailing success = %+v, want the 288 recent buckets at 0.96", tr)
	}
	if tr := m.p50.Trailing(); !near(tr.Location, 22, 1e-6) {
		t.Errorf("trailing p50 = %+v", tr)
	}
	if m.samples != 288+21*24 {
		t.Errorf("samples = %d", m.samples)
	}

	// A series that only has recent rows: trailing level, first seen a day ago, warm-up.
	young := SeriesKey{Kind: KindTarget, TargetID: tgtID(9), Type: "http"}
	b = NewBaselineBuilder(cfg, wed, nil)
	for at := wed.Add(-24 * time.Hour); at.Before(wed); at = at.Add(5 * time.Minute) {
		b.AddRecent(HistoryRow{Key: young, Bucket: at, Total: 50, OK: 50, P50: 22, P95: 44, Loss: 1})
	}
	v = b.Build().View(young, wed, wed, cfg)
	if v.Success.Level != stats.LevelTrailing || !v.WarmUp || !v.FirstSeen.Equal(wed.Add(-24*time.Hour)) {
		t.Errorf("recent only: %+v", v)
	}
}

func TestBaselineWarmUp(t *testing.T) {
	cfg := DefaultConfig()
	key := targetKey("dns")
	tests := []struct {
		name string
		age  time.Duration
		warm bool
	}{
		{"a day old", 24 * time.Hour, true},
		{"47 hours old", 47 * time.Hour, true},
		{"48 hours old", 48 * time.Hour, false},
		{"three weeks old", 21 * 24 * time.Hour, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := NewBaselineBuilder(cfg, wed, nil)
			hourly(b, key, wed.Add(-tc.age), wed, always(1))
			v := b.Build().View(key, wed, wed, cfg)
			if !v.Known || v.WarmUp != tc.warm {
				t.Errorf("known %v warm-up %v, want known and warm-up %v", v.Known, v.WarmUp, tc.warm)
			}
		})
	}

	b := NewBaselineBuilder(cfg, wed, nil)
	hourly(b, key, wed.Add(-24*time.Hour), wed, always(1))
	set := b.Build()
	// The same model a day later, without a rebuild: the series has aged.
	if v := set.View(key, wed.Add(24*time.Hour), wed.Add(24*time.Hour), cfg); v.WarmUp {
		t.Errorf("warm-up must follow the clock, not the build time: %+v", v)
	}
	if v := set.View(SeriesKey{Kind: KindTarget, TargetID: tgtID(7), Type: "dns"}, wed, wed, cfg); v.Known || !v.WarmUp || v.Success.OK() {
		t.Errorf("unknown series: %+v", v)
	}
	var none *Baselines
	if v := none.View(key, wed, wed, cfg); v.Known || !v.WarmUp {
		t.Errorf("no baselines at all: %+v", v)
	}
	if none.Len() != 0 || none.Keys(KindTarget) != nil {
		t.Errorf("nil set: len %d keys %v", none.Len(), none.Keys(KindTarget))
	}
}

func TestBaselineExclusions(t *testing.T) {
	cfg := DefaultConfig()
	key := targetKey("dns")
	other := SeriesKey{Kind: KindTarget, TargetID: tgtID(2), Type: "dns"}
	// The resolver failed on the last two Wednesdays from 11:00 to 14:00.
	outage := func(at time.Time) float64 {
		for _, weeks := range []int{1, 2} {
			from := wed.AddDate(0, 0, -7*weeks).Add(-time.Hour)
			if !at.Before(from) && at.Before(from.Add(3*time.Hour)) {
				return 0.4
			}
		}
		return 1
	}
	var ex []Exclusion
	for _, weeks := range []int{1, 2} {
		from := wed.AddDate(0, 0, -7*weeks).Add(-time.Hour)
		ex = append(ex, Exclusion{From: from, To: from.Add(3 * time.Hour), Targets: map[uuid.UUID]bool{key.TargetID: true}})
	}
	build := func(ex []Exclusion) (*Baselines, *BaselineBuilder) {
		b := NewBaselineBuilder(cfg, wed, ex)
		hourly(b, key, wed.AddDate(0, 0, -21), wed, outage)
		hourly(b, other, wed.AddDate(0, 0, -21), wed, outage)
		return b.Build(), b
	}

	// Control: without the incidents the outage is the normal state of Wednesday noon.
	set, b := build(nil)
	if b.Excluded != 0 {
		t.Fatalf("excluded %d buckets without any incident", b.Excluded)
	}
	if v := set.View(key, wed, wed, cfg); v.Success.Level != stats.LevelHourOfWeek || v.Success.N != 3 || !near(v.Success.Location, 0.4, 1e-6) {
		t.Fatalf("control: %+v, want the outage level", v.Success)
	}

	set, b = build(ex)
	// Per outage the hours 10 to 14: the range is widened by ten minutes on both sides.
	if b.Excluded != 10 {
		t.Errorf("excluded buckets = %d, want 10", b.Excluded)
	}
	v := set.View(key, wed, wed, cfg)
	// One sample is left for Wednesday noon, too few for the hour of the week:
	// the 19 remaining noons of all days stand in.
	if v.Success.Level != stats.LevelHourOfDay || v.Success.N != 19 || !near(v.Success.Location, 1, 1e-6) {
		t.Errorf("with exclusions: %+v, want hour_of_day with 19 samples at 1.0", v.Success)
	}
	if !v.FirstSeen.Equal(wed.AddDate(0, 0, -21)) {
		t.Errorf("first seen = %v", v.FirstSeen)
	}
	// Hours outside the incidents keep their own bucket.
	if v := set.View(key, wed.Add(4*time.Hour), wed, cfg); v.Success.Level != stats.LevelHourOfWeek || v.Success.N != 3 {
		t.Errorf("16:00: %+v", v.Success)
	}
	// The incident names one target. Another one keeps its history.
	if v := set.View(other, wed, wed, cfg); v.Success.Level != stats.LevelHourOfWeek || !near(v.Success.Location, 0.4, 1e-6) {
		t.Errorf("other target: %+v", v.Success)
	}

	t.Run("recent buckets", func(t *testing.T) {
		from := wed.Add(-2 * time.Hour)
		b := NewBaselineBuilder(cfg, wed, []Exclusion{{From: from, To: from.Add(30 * time.Minute), Targets: map[uuid.UUID]bool{key.TargetID: true}}})
		for at := wed.Add(-6 * time.Hour); at.Before(wed); at = at.Add(5 * time.Minute) {
			rate := uint64(50)
			if !at.Before(from) && at.Before(from.Add(30*time.Minute)) {
				rate = 0
			}
			b.AddRecent(HistoryRow{Key: key, Bucket: at, Total: 50, OK: rate, P50: 20, P95: 40, Loss: 0})
		}
		set := b.Build()
		// 09:50 to 10:35 start inside the widened range: ten buckets.
		if b.Excluded != 10 {
			t.Errorf("excluded = %d, want 10", b.Excluded)
		}
		m := set.models[key.String()]
		if tr := m.success.Trailing(); tr.N != 62 || !near(tr.Location, 1, 1e-6) {
			t.Errorf("trailing = %+v, want 62 samples at 1.0", tr)
		}
		// The expected volume is what was measured, outage or not.
		if want := 72.0 * 50 / 360; !near(m.volumePerMin, want, 1e-9) {
			t.Errorf("volume = %v, want %v", m.volumePerMin, want)
		}
	})
}

func TestExclusionCovers(t *testing.T) {
	id, otherID := tgtID(1), tgtID(2)
	target := Exclusion{Targets: map[uuid.UUID]bool{id: true}, Providers: map[string]bool{"quad9": true}}
	network := Exclusion{ASNs: map[uint32]bool{3320: true}}
	country := Exclusion{Countries: map[string]bool{"DE": true}}

	tests := []struct {
		name string
		ex   Exclusion
		key  SeriesKey
		want bool
	}{
		{"target", target, SeriesKey{Kind: KindTarget, TargetID: id, Type: "dns"}, true},
		{"target, one family", target, SeriesKey{Kind: KindTargetIPV, TargetID: id, Type: "dns", IPVersion: 6}, true},
		{"target seen from a country", target, SeriesKey{Kind: KindTargetCountry, TargetID: id, Type: "dns", Country: "FR"}, true},
		{"target seen from a network", target, SeriesKey{Kind: KindTargetASN, TargetID: id, Type: "dns", ASN: 1}, true},
		{"its provider", target, SeriesKey{Kind: KindProvider, Group: "quad9"}, true},
		{"another target", target, SeriesKey{Kind: KindTarget, TargetID: otherID, Type: "dns"}, false},
		{"another provider", target, SeriesKey{Kind: KindProvider, Group: "cloudflare"}, false},
		{"a country is not touched by a target incident", target, SeriesKey{Kind: KindCountry, Country: "DE"}, false},
		{"a network is not touched by a target incident", target, SeriesKey{Kind: KindASN, ASN: 3320}, false},
		{"the category never", target, SeriesKey{Kind: KindCategory, Group: "dns"}, false},
		{"the global series never", target, SeriesKey{Kind: KindGlobal}, false},
		{"network", network, SeriesKey{Kind: KindASN, ASN: 3320}, true},
		{"any target seen from the network", network, SeriesKey{Kind: KindTargetASN, TargetID: otherID, Type: "dns", ASN: 3320}, true},
		{"another network", network, SeriesKey{Kind: KindASN, ASN: 1299}, false},
		{"a target as a whole is not touched by a network incident", network, SeriesKey{Kind: KindTarget, TargetID: id, Type: "dns"}, false},
		{"country", country, SeriesKey{Kind: KindCountry, Country: "DE"}, true},
		{"any target seen from the country", country, SeriesKey{Kind: KindTargetCountry, TargetID: otherID, Type: "dns", Country: "DE"}, true},
		{"another country", country, SeriesKey{Kind: KindCountry, Country: "FR"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ex.covers(tc.key); got != tc.want {
				t.Errorf("covers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBaselineSeriesLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxSeriesPerScope = 2
	b := NewBaselineBuilder(cfg, wed, nil)
	for i := 1; i <= 3; i++ {
		hourly(b, SeriesKey{Kind: KindTarget, TargetID: tgtID(i), Type: "dns"}, wed.AddDate(0, 0, -3), wed, always(1))
	}
	// The limit is per kind.
	hourly(b, SeriesKey{Kind: KindCountry, Country: "DE"}, wed.AddDate(0, 0, -3), wed, always(1))
	set := b.Build()
	if set.Len() != 3 || set.Skipped != 1 {
		t.Errorf("models %d skipped %d, want 3 and 1", set.Len(), set.Skipped)
	}
	if got := set.Keys(KindTarget); len(got) != 2 {
		t.Errorf("target keys: %v", got)
	}
	if got := set.Keys(KindCountry, KindASN); len(got) != 1 || got[0].Country != "DE" {
		t.Errorf("country keys: %v", got)
	}
	if !set.BuiltAt.Equal(wed) {
		t.Errorf("built at %v", set.BuiltAt)
	}
}

func TestModelRoundTrip(t *testing.T) {
	cfg := DefaultConfig()
	keys := []SeriesKey{
		targetKey("dns"),
		{Kind: KindTargetCountry, TargetID: tgtID(1), Type: "http", Country: "DE"},
		{Kind: KindTarget, TargetID: tgtID(3), Type: "icmp"}, // a few hours only: no estimate at all
	}
	b := NewBaselineBuilder(cfg, wed, nil)
	for at := wed.Add(-24 * time.Hour); at.Before(wed); at = at.Add(5 * time.Minute) {
		b.AddRecent(HistoryRow{Key: keys[0], Bucket: at, Total: 50, OK: 48, P50: 22, P95: 44, Loss: 1})
	}
	wave := func(at time.Time) float64 { return 0.9 + 0.004*float64(at.Hour()) }
	hourly(b, keys[0], wed.AddDate(0, 0, -21), wed, wave)
	hourly(b, keys[1], wed.AddDate(0, 0, -7), wed, wave)
	hourly(b, keys[2], wed.Add(-3*time.Hour), wed, always(1))
	set := b.Build()

	for _, key := range keys {
		m := set.models[key.String()]
		raw := m.encode()
		got, err := decodeModel(key, raw)
		if err != nil {
			t.Fatalf("%s: decode: %v", key, err)
		}
		if got.key != key || !got.firstSeen.Equal(m.firstSeen) || got.samples != m.samples || got.volumePerMin != m.volumePerMin {
			t.Errorf("%s: header: got %v %d %v, want %v %d %v", key, got.firstSeen, got.samples, got.volumePerMin, m.firstSeen, m.samples, m.volumePerMin)
		}
		if !bytes.Equal(got.encode(), raw) {
			t.Errorf("%s: encoding the decoded model gives other bytes", key)
		}
		loaded := &Baselines{BuiltAt: set.BuiltAt, models: map[string]*seriesModel{key.String(): got}}
		for h := 0; h < 168; h++ {
			at := wed.Add(time.Duration(h) * time.Hour)
			a, b := set.View(key, at, wed, cfg), loaded.View(key, at, wed, cfg)
			if a.Success != b.Success || a.P50 != b.P50 || a.P95 != b.P95 || a.Loss != b.Loss || a.WarmUp != b.WarmUp || a.VolumePerMin != b.VolumePerMin {
				t.Fatalf("%s at %s: built %+v, loaded %+v", key, at.Format("Mon 15:04"), a, b)
			}
		}
	}

	raw := set.models[keys[0].String()].encode()
	bad := func(name string, b []byte) {
		t.Helper()
		if _, err := decodeModel(keys[0], b); err == nil {
			t.Errorf("%s: decoded without error", name)
		}
	}
	bad("empty", nil)
	bad("header only", raw[:20])
	bad("cut in the middle", raw[:len(raw)/2])
	bad("one byte short", raw[:len(raw)-1])
	bad("trailing byte", append(append([]byte{}, raw...), 0))
	wrong := append([]byte{}, raw...)
	wrong[0] = modelVersion + 1
	bad("unknown version", wrong)
	nan := append([]byte{}, raw...)
	copy(nan[13:21], []byte{0, 0, 0, 0, 0, 0, 0xf8, 0x7f})
	bad("volume is not a number", nan)
}

func TestSeriesKeyRoundTrip(t *testing.T) {
	id := tgtID(1)
	keys := []SeriesKey{
		{Kind: KindTarget, TargetID: id, Type: "dns"},
		{Kind: KindTargetIPV, TargetID: id, Type: "http", IPVersion: 4},
		{Kind: KindTargetIPV, TargetID: id, Type: "http", IPVersion: 6},
		{Kind: KindTargetCountry, TargetID: id, Type: "icmp", Country: "DE"},
		{Kind: KindTargetASN, TargetID: id, Type: "tls", ASN: 4294967295},
		{Kind: KindCountry, Country: "FR"},
		{Kind: KindASN, ASN: 3320},
		{Kind: KindProvider, Group: "quad9"},
		{Kind: KindCategory, Group: "public-dns"},
		{Kind: KindGlobal},
	}
	seen := map[string]bool{}
	for _, k := range keys {
		s := k.String()
		if seen[s] {
			t.Errorf("%q is the string of two keys", s)
		}
		seen[s] = true
		got, err := ParseSeriesKey(s)
		if err != nil || got != k {
			t.Errorf("ParseSeriesKey(%q) = %+v, %v, want %+v", s, got, err, k)
		}
	}
	for _, s := range []string{
		"", "bogus", "bogus|x", "target", "target|" + id.String(), "target|not-a-uuid|dns",
		"target_ipv|" + id.String() + "|dns", "target_ipv|" + id.String() + "|dns|six", "target_ipv|" + id.String() + "|dns|6|7",
		"target_asn|" + id.String() + "|dns|-1", "target_asn|" + id.String() + "|dns|4294967296", "target_country|" + id.String() + "|dns",
		"country", "country|DE|x", "asn", "asn|x", "asn|1|2", "provider", "category|a|b",
	} {
		if k, err := ParseSeriesKey(s); err == nil {
			t.Errorf("ParseSeriesKey(%q) = %+v without error", s, k)
		}
	}
}

func TestSeriesKeyScope(t *testing.T) {
	id := tgtID(1)
	tests := []struct {
		key       SeriesKey
		scopeType string
		scopeID   string
		dim       anomaly.Dimension
	}{
		{SeriesKey{Kind: KindTarget, TargetID: id, Type: "dns"}, anomaly.ScopeTarget, id.String(), anomaly.Dimension{Type: "dns"}},
		{SeriesKey{Kind: KindTargetIPV, TargetID: id, Type: "dns", IPVersion: 6}, anomaly.ScopeTarget, id.String(), anomaly.Dimension{Type: "dns", IPVersion: 6}},
		{SeriesKey{Kind: KindTargetCountry, TargetID: id, Type: "dns", Country: "DE"}, anomaly.ScopeCountry, "DE", anomaly.Dimension{Type: "dns", TargetID: id.String()}},
		{SeriesKey{Kind: KindTargetASN, TargetID: id, Type: "dns", ASN: 3320}, anomaly.ScopeASN, "3320", anomaly.Dimension{Type: "dns", TargetID: id.String()}},
		{SeriesKey{Kind: KindCountry, Country: "DE"}, anomaly.ScopeCountry, "DE", anomaly.Dimension{}},
		{SeriesKey{Kind: KindASN, ASN: 3320}, anomaly.ScopeASN, "3320", anomaly.Dimension{}},
		{SeriesKey{Kind: KindProvider, Group: "quad9"}, anomaly.ScopeProvider, "quad9", anomaly.Dimension{}},
		{SeriesKey{Kind: KindCategory, Group: "public-dns"}, anomaly.ScopeCategory, "public-dns", anomaly.Dimension{}},
		{SeriesKey{Kind: KindGlobal}, anomaly.ScopeGlobal, "all", anomaly.Dimension{}},
	}
	prints := map[string]string{}
	for _, tc := range tests {
		st, sid, dim := tc.key.Scope()
		if st != tc.scopeType || sid != tc.scopeID || dim != tc.dim {
			t.Errorf("%s: scope %s %s %+v, want %s %s %+v", tc.key, st, sid, dim, tc.scopeType, tc.scopeID, tc.dim)
		}
		for _, family := range []string{anomaly.FamilyAvailability, anomaly.FamilyLatency} {
			fp := tc.key.Fingerprint(family)
			if other, dup := prints[fp]; dup {
				t.Errorf("fingerprint %q is shared by %s/%s and %s", fp, tc.key, family, other)
			}
			prints[fp] = tc.key.String() + "/" + family
			if fp != tc.key.Fingerprint(family) {
				t.Errorf("%s: fingerprint is not stable", tc.key)
			}
		}
	}
}

func TestWorldLabels(t *testing.T) {
	w := &World{
		Nodes:     map[uuid.UUID]NodeInfo{nodeID(1): {ID: nodeID(1), Name: "fra-01"}},
		Targets:   map[uuid.UUID]TargetInfo{tgtID(1): {ID: tgtID(1), Name: "Quad9"}},
		ASNames:   map[uint32]string{3320: "Deutsche Telekom AG"},
		Providers: map[string]string{"quad9": "Quad9"},
	}
	tests := []struct{ scopeType, scopeID, want string }{
		{anomaly.ScopeTarget, tgtID(1).String(), "Quad9"},
		{anomaly.ScopeTarget, tgtID(2).String(), tgtID(2).String()},
		{anomaly.ScopeASN, "3320", "AS3320 Deutsche Telekom AG"},
		{anomaly.ScopeASN, "64500", "AS64500"},
		{anomaly.ScopeProvider, "quad9", "Quad9"},
		{anomaly.ScopeProvider, "unknown", "unknown"},
		{anomaly.ScopeNode, nodeID(1).String(), "fra-01"},
		{anomaly.ScopeCountry, "DE", "DE"},
	}
	for _, tc := range tests {
		if got := w.Label(tc.scopeType, tc.scopeID); got != tc.want {
			t.Errorf("Label(%s, %s) = %q, want %q", tc.scopeType, tc.scopeID, got, tc.want)
		}
	}
}

func TestSettings(t *testing.T) {
	docs := SettingDocs()
	if len(docs) < 60 {
		t.Fatalf("only %d settings documented", len(docs))
	}
	seen := map[string]bool{}
	stored := map[string]json.RawMessage{}
	for _, d := range docs {
		name, ok := strings.CutPrefix(d.Key, "intelligence.")
		if !ok || name == "" || name != strings.ToLower(name) || strings.ContainsAny(name, " .-") {
			t.Errorf("key %q: want intelligence.<lower_snake_case>", d.Key)
		}
		if seen[d.Key] {
			t.Errorf("key %q is registered twice", d.Key)
		}
		seen[d.Key] = true
		if strings.TrimSpace(d.Doc) == "" {
			t.Errorf("key %q has no description", d.Key)
		}
		v, err := strconv.ParseFloat(d.Default, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			t.Errorf("key %q: default %q is not a positive number", d.Key, d.Default)
		}
		if strings.HasSuffix(name, "_sec") && (v < 1 || v != math.Trunc(v)) {
			t.Errorf("key %q: default %q is not a whole number of seconds", d.Key, d.Default)
		}
		stored[name] = json.RawMessage(d.Default)
	}

	// The documented defaults, stored as values, give the default configuration.
	var c Config
	if errs := c.set().Apply(stored); len(errs) != 0 {
		t.Fatalf("the documented defaults do not pass validation: %v", errs)
	}
	if c != DefaultConfig() {
		t.Errorf("defaults applied as stored values differ from DefaultConfig:\n%+v\n%+v", c, DefaultConfig())
	}

	// Stored values override, broken ones keep the default and are reported.
	var o Config
	errs := o.set().Apply(map[string]json.RawMessage{
		"window_sec":       json.RawMessage(`600`),
		"wilson_z":         json.RawMessage(`1.96`),
		"min_samples":      json.RawMessage(`12`),
		"latency_z":        json.RawMessage(`"four"`),
		"node_min_targets": json.RawMessage(`2.5`),
		"recovery_sec":     json.RawMessage(`-1`),
		"no_such_setting":  json.RawMessage(`1`),
	})
	def := DefaultConfig()
	if o.Window != 10*time.Minute || o.WilsonZ != 1.96 || o.MinSamples != 12 {
		t.Errorf("overrides not applied: window %s wilson_z %v min_samples %d", o.Window, o.WilsonZ, o.MinSamples)
	}
	if o.LatencyZ != def.LatencyZ || o.NodeMinTargets != def.NodeMinTargets || o.Recovery != def.Recovery {
		t.Errorf("broken values must keep the default: latency_z %v node_min_targets %d recovery %s", o.LatencyZ, o.NodeMinTargets, o.Recovery)
	}
	if len(errs) != 4 {
		t.Errorf("errors = %v, want one per broken value and one for the unknown key", errs)
	}
	for _, err := range errs {
		if !strings.HasPrefix(err.Error(), "setting intelligence.") {
			t.Errorf("error does not name the setting: %v", err)
		}
	}

	// The relations the rules rely on.
	if def.Recent >= def.Window || def.Watermark <= 0 || def.OpenMinDuration >= 2*def.Interval || def.OpenMinDuration <= 0 {
		t.Errorf("window %s recent %s watermark %s open %s interval %s", def.Window, def.Recent, def.Watermark, def.OpenMinDuration, def.Interval)
	}
	if def.NodeStrongFailRate < def.NodeAffectedFailRate || def.NodeStrongMinFailures < def.NodeMinFailures || def.HardFailureMinASNs < def.MinASNsTarget {
		t.Errorf("a strong node must be an affected node, a hard failure must need at least as many networks: %+v", def)
	}
	if def.BaselineCrossDays > def.BaselineDays || def.UnreachableMaxSuccess > def.HardFailureMaxSuccess || def.HardFailureMaxSuccess >= 1-def.OutageMinFailedShare {
		t.Errorf("baseline days %d cross %d unreachable %v hard %v outage %v", def.BaselineDays, def.BaselineCrossDays, def.UnreachableMaxSuccess, def.HardFailureMaxSuccess, def.OutageMinFailedShare)
	}
}
