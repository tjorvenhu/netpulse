package trust

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCorrelateOffline(t *testing.T) {
	cfg := DefaultConfig()
	from := now.Add(-7 * 24 * time.Hour)
	at := func(day, hour, minute int) time.Time {
		return from.Add(time.Duration(day)*24*time.Hour + time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
	}
	// period is one offline period of a node: day, hour, length in minutes,
	// and a shift of its start in minutes.
	type period struct{ day, hour, minutes, shift int }
	spans := func(ps ...period) []Span {
		out := make([]Span, len(ps))
		for i, p := range ps {
			out[i] = Span{From: at(p.day, p.hour, p.shift), To: at(p.day, p.hour, p.shift+p.minutes)}
		}
		return out
	}
	three := []period{{1, 3, 30, 0}, {3, 14, 60, 0}, {5, 22, 20, 0}}
	shifted := func(ps []period, shift, extra int) []period {
		out := append([]period(nil), ps...)
		for i := range out {
			out[i].shift += shift
			out[i].minutes += extra
		}
		return out
	}

	tests := []struct {
		name      string
		a, b      []period
		bystander int // further nodes that are never offline
		fires     bool
		periods   int
	}{
		{"same three outages", three, three, 4, true, 3},
		{"two minutes later, two minutes longer", three, shifted(three, 2, 2), 4, true, 3},
		{"only two outages together", three, three[:2], 4, false, 0},
		{"three outages, one of them half as long", three, []period{three[0], three[1], {5, 22, 10, 0}}, 4, true, 3},
		{"overlap below 0.8", three, shifted(three, 10, 0), 4, false, 0},
		{"one long outage each", []period{{2, 0, 600, 0}}, []period{{2, 0, 600, 0}}, 4, false, 0},
		// Three of four nodes offline at once is a platform gap, not a pair.
		{"platform gaps", three, three, 1, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := CorrelationInput{From: from, To: now, Registered: map[uuid.UUID]time.Time{},
				Offline: map[uuid.UUID][]Span{sybilID(1): spans(tc.a...), sybilID(2): spans(tc.b...)}}
			for i := 1; i <= 2+tc.bystander; i++ {
				in.Registered[sybilID(i)] = from.Add(-30 * 24 * time.Hour)
			}
			got := Correlate(in, cfg)
			if !tc.fires {
				if len(got) != 0 {
					t.Fatalf("pairs %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].A != sybilID(1) || got[0].B != sybilID(2) || got[0].OfflinePeriods != tc.periods ||
				got[0].OfflineJaccard < cfg.OfflineJaccard || got[0].StartOccasions != 0 {
				t.Fatalf("pairs %+v", got)
			}
		})
	}

	t.Run("a node registered later does not count before its registration", func(t *testing.T) {
		// Before day 4 only nodes 1 and 2 exist, and both are offline on
		// day 1: two of two would be a platform gap if the third counted.
		in := CorrelationInput{From: from, To: now, Registered: map[uuid.UUID]time.Time{
			sybilID(1): from.Add(-time.Hour), sybilID(2): from.Add(-time.Hour), sybilID(3): at(4, 0, 0),
			sybilID(4): at(4, 0, 0), sybilID(5): at(4, 0, 0)},
			Offline: map[uuid.UUID][]Span{sybilID(1): spans(three...), sybilID(2): spans(three...)}}
		got := Correlate(in, cfg)
		// Day 1 and day 3 are gaps of the platform as far as anybody can tell,
		// so only the outage of day 5 is left: no pair.
		if len(got) != 0 {
			t.Fatalf("pairs %+v", got)
		}
	})
}

func TestCorrelateStarts(t *testing.T) {
	cfg := DefaultConfig()
	from := now.Add(-7 * 24 * time.Hour)
	base := []time.Time{from.Add(26 * time.Hour), from.Add(80 * time.Hour), from.Add(130 * time.Hour)}
	starts := func(offset time.Duration, n int, update int) []AgentStart {
		out := make([]AgentStart, n)
		for i := range out {
			out[i] = AgentStart{At: base[i].Add(offset), AfterUpdate: i == update}
		}
		return out
	}
	tests := []struct {
		name      string
		a, b      []AgentStart
		occasions int
	}{
		{"three starts within five seconds", starts(0, 3, -1), starts(4*time.Second, 3, -1), 3},
		{"exactly five seconds", starts(0, 3, -1), starts(5*time.Second, 3, -1), 3},
		{"six seconds apart", starts(0, 3, -1), starts(6*time.Second, 3, -1), 0},
		{"two occasions", starts(0, 3, -1), starts(time.Second, 2, -1), 0},
		{"one of them after an update", starts(0, 3, 1), starts(time.Second, 3, -1), 0},
		{"three starts of one node near one start of the other", []AgentStart{{At: base[0]}, {At: base[0].Add(2 * time.Second)}, {At: base[0].Add(4 * time.Second)}},
			[]AgentStart{{At: base[0].Add(time.Second)}}, 0},
		{"before the period", []AgentStart{{At: from.Add(-time.Hour)}, {At: base[0]}, {At: base[1]}},
			[]AgentStart{{At: from.Add(-time.Hour)}, {At: base[0]}, {At: base[1]}}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := CorrelationInput{From: from, To: now,
				Registered: map[uuid.UUID]time.Time{sybilID(1): from, sybilID(2): from, sybilID(3): from},
				Starts:     map[uuid.UUID][]AgentStart{sybilID(2): tc.a, sybilID(1): tc.b, sybilID(3): {{At: base[0].Add(time.Hour)}}}}
			got := Correlate(in, cfg)
			if tc.occasions == 0 {
				if len(got) != 0 {
					t.Fatalf("pairs %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].A != sybilID(1) || got[0].B != sybilID(2) || got[0].StartOccasions != tc.occasions || got[0].OfflinePeriods != 0 {
				t.Fatalf("pairs %+v", got)
			}
		})
	}

	t.Run("a node that is no longer in service is left out", func(t *testing.T) {
		in := CorrelationInput{From: from, To: now, Registered: map[uuid.UUID]time.Time{sybilID(1): from},
			Starts: map[uuid.UUID][]AgentStart{sybilID(1): starts(0, 3, -1), sybilID(2): starts(time.Second, 3, -1)}}
		if got := Correlate(in, cfg); len(got) != 0 {
			t.Fatalf("pairs %+v", got)
		}
	})
}

func TestSybilCorrelated(t *testing.T) {
	cfg := DefaultConfig()
	old := now.Add(-60 * 24 * time.Hour)
	node := func(i int, asn int64, prefix, print, level string) SybilNode {
		return SybilNode{ID: sybilID(i), ASN: asn, Prefix24: prefix, RegisteredAt: old.Add(time.Duration(i) * 24 * time.Hour), Fingerprint: print, Level: level}
	}
	pair := func(a, b int) CorrelatedPair {
		return CorrelatedPair{A: sybilID(a), B: sybilID(b), OfflineJaccard: 0.9, OfflinePeriods: 4}
	}

	t.Run("I5 alone is a soft flag, and pairs are joined", func(t *testing.T) {
		nodes := []SybilNode{node(1, 64500, "", "a", LevelTrusted), node(2, 64501, "", "b", LevelTrusted),
			node(3, 64502, "", "c", LevelTrusted), node(4, 64503, "", "d", LevelTrusted)}
		res := EvaluateSybil(nodes, []CorrelatedPair{pair(1, 2), pair(2, 3)}, now, cfg)
		r := res[sybilID(3)]
		if r.Flag != SybilSoft || r.Score != 1.5 || len(r.Members) != 3 || r.TrustedMembers != 3 {
			t.Fatalf("result %+v", r)
		}
		if _, ok := res[sybilID(4)]; ok {
			t.Error("a node without any indicator is in a group")
		}
		if len(r.Evidence) != 1 || r.Evidence[0].Indicator != IndicatorCorrelated || len(r.Evidence[0].Pairs) != 2 || len(r.Evidence[0].Members) != 3 {
			t.Fatalf("evidence %+v", r.Evidence)
		}
	})

	t.Run("with a shared prefix and one fingerprint the group is hard", func(t *testing.T) {
		var nodes []SybilNode
		for i := 1; i <= 4; i++ {
			nodes = append(nodes, node(i, 64500, "198.51.100.0/24", "same", LevelTrusted))
		}
		// I1 (1) and I4 (0.5) make a soft flag.
		if r := EvaluateSybil(nodes, nil, now, cfg)[sybilID(1)]; r.Flag != SybilSoft || r.Score != 1.5 {
			t.Fatalf("without I5: %+v", r)
		}
		r := EvaluateSybil(nodes, []CorrelatedPair{pair(1, 2)}, now, cfg)[sybilID(1)]
		if r.Flag != SybilHard || r.Score != 3 || len(r.Members) != 4 {
			t.Fatalf("with I5: %+v", r)
		}
		want := []string{IndicatorSharedPrefix, IndicatorFingerprint, IndicatorCorrelated}
		if len(r.Indicators) != 3 {
			t.Fatalf("indicators %v, want %v", r.Indicators, want)
		}
		var prefix, print bool
		for _, e := range r.Evidence {
			switch e.Indicator {
			case IndicatorSharedPrefix:
				prefix = e.Prefix == "198.51.100.0/24" && len(e.Members) == 4
			case IndicatorFingerprint:
				print = e.Fingerprint == "same"
			}
		}
		if !prefix || !print {
			t.Fatalf("evidence %+v", r.Evidence)
		}
	})

	t.Run("pairs of unknown nodes are ignored", func(t *testing.T) {
		nodes := []SybilNode{node(1, 64500, "", "a", LevelTrusted)}
		if res := EvaluateSybil(nodes, []CorrelatedPair{pair(1, 9)}, now, cfg); len(res) != 0 {
			t.Fatalf("result %+v", res)
		}
	})
}
