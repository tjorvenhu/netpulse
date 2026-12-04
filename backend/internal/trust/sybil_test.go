package trust

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sybilID(i int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("018f0000-0000-7000-8000-%012d", i)) }

func TestFingerprint(t *testing.T) {
	a := Fingerprint("linux", "debian", "", "arm64", "native", 4, 3900, []string{"ping", "dns"}, "1.2.0")
	b := Fingerprint("linux", "debian", "", "arm64", "native", 4, 3950, []string{"dns", "ping"}, "1.2.0")
	c := Fingerprint("linux", "debian", "", "arm64", "native", 4, 4000, []string{"dns", "ping"}, "1.3.0")
	if a != b {
		t.Error("memory rounded to 256 MB and sorted types must give the same fingerprint")
	}
	if a == c {
		t.Error("another agent version must give another fingerprint")
	}
}

func TestEvaluateSybil(t *testing.T) {
	cfg := DefaultConfig()
	old := now.Add(-60 * 24 * time.Hour)
	type spec struct {
		asn    int64
		prefix string
		reg    time.Time
		print  string
		level  string
	}
	build := func(specs []spec) []SybilNode {
		out := make([]SybilNode, len(specs))
		for i, s := range specs {
			level := s.level
			if level == "" {
				level = LevelTrusted
			}
			out[i] = SybilNode{ID: sybilID(i + 1), ASN: s.asn, Prefix24: s.prefix, RegisteredAt: s.reg, Fingerprint: s.print, Level: level}
		}
		return out
	}
	repeat := func(n int, s spec, vary func(i int, s *spec)) []spec {
		out := make([]spec, n)
		for i := range out {
			out[i] = s
			if vary != nil {
				vary(i, &out[i])
			}
		}
		return out
	}
	tests := []struct {
		name       string
		nodes      []spec
		node       int // 1-based
		flag       string
		indicators string
	}{
		{"three nodes in one home are nothing", repeat(3, spec{asn: 3320, prefix: "192.0.2.0/24", reg: old}, func(i int, s *spec) { s.print = fmt.Sprint(i) }),
			1, SybilNone, "[]"},
		{"shared /24 alone stays below soft", repeat(4, spec{asn: 3320, prefix: "192.0.2.0/24", reg: old}, func(i int, s *spec) { s.print = fmt.Sprint(i) }),
			1, SybilNone, "[I1]"},
		{"shared /24 with one image is soft", repeat(4, spec{asn: 3320, prefix: "192.0.2.0/24", reg: old, print: "pi"}, nil),
			2, SybilSoft, "[I1 I4]"},
		{"a burst alone stays below soft", repeat(6, spec{asn: 64500, reg: now.Add(-2 * time.Hour)}, func(i int, s *spec) {
			s.reg = s.reg.Add(time.Duration(i) * 20 * time.Minute)
			s.print = fmt.Sprint(i)
		}), 1, SybilNone, "[I2]"},
		{"burst plus shared prefix is soft", repeat(6, spec{asn: 64500, prefix: "198.51.100.0/24", reg: now.Add(-2 * time.Hour)}, func(i int, s *spec) {
			s.reg = s.reg.Add(time.Duration(i) * 20 * time.Minute)
			s.print = fmt.Sprint(i)
		}), 3, SybilSoft, "[I1 I2]"},
		{"synchronized burst on one prefix with one image is hard", repeat(6, spec{asn: 64500, prefix: "198.51.100.0/24", reg: now.Add(-time.Hour), print: "img"}, func(i int, s *spec) {
			s.reg = s.reg.Add(time.Duration(i) * time.Minute)
		}), 6, SybilHard, "[I1 I2 I3 I4]"},
		{"a burst a week ago is forgotten", repeat(6, spec{asn: 64500, reg: now.Add(-8 * 24 * time.Hour)}, func(i int, s *spec) {
			s.reg = s.reg.Add(time.Duration(i) * time.Minute)
			s.print = fmt.Sprint(i)
		}), 1, SybilNone, "[]"},
		{"a burst is relative to the nodes already there", append(
			repeat(40, spec{asn: 64501, reg: old}, func(i int, s *spec) { s.print = fmt.Sprint("o", i) }),
			repeat(6, spec{asn: 64501, reg: now.Add(-3 * time.Hour)}, func(i int, s *spec) {
				s.reg = s.reg.Add(time.Duration(i) * 30 * time.Minute)
				s.print = fmt.Sprint("n", i)
			})...), 41, SybilNone, "[]"},
	}
	for _, tc := range tests {
		res := EvaluateSybil(build(tc.nodes), nil, now, cfg)
		got := res[sybilID(tc.node)]
		if got.Flag != tc.flag || fmt.Sprint(got.Indicators) != tc.indicators {
			t.Errorf("%s: flag %q indicators %v, want %q %s", tc.name, got.Flag, got.Indicators, tc.flag, tc.indicators)
		}
	}

	// The group counts its trusted members, which decides whether they are
	// reduced.
	nodes := build(repeat(4, spec{asn: 3320, prefix: "192.0.2.0/24", reg: old, print: "pi"}, func(i int, s *spec) {
		if i == 0 {
			s.level = LevelPending
		}
	}))
	r := EvaluateSybil(nodes, nil, now, cfg)[sybilID(1)]
	if len(r.Members) != 4 || r.TrustedMembers != 3 || r.Score != 1.5 {
		t.Errorf("group: %+v", r)
	}
}

func TestVersionValue(t *testing.T) {
	day := 24 * time.Hour
	rel := []Release{
		{Version: "1.4.0", Channel: "stable", ReleasedAt: now.Add(-10 * day)},
		{Version: "1.3.0", Channel: "stable", ReleasedAt: now.Add(-40 * day)},
		{Version: "1.2.0", Channel: "stable", ReleasedAt: now.Add(-100 * day)},
		{Version: "1.1.0", Channel: "stable", ReleasedAt: now.Add(-200 * day)},
		{Version: "1.0.0", Channel: "stable", ReleasedAt: now.Add(-300 * day), Withdrawn: true},
		{Version: "1.5.0-beta.1", Channel: "beta", ReleasedAt: now.Add(-2 * day)},
	}
	tests := []struct {
		installed, channel string
		protocol           int
		want               float64
	}{
		{"1.4.0", "stable", 1, 1},
		{"1.3.0", "stable", 1, 1},
		{"1.2.0", "stable", 1, 0.5},
		{"1.1.0", "stable", 1, 0}, // 190 days older than the newest
		{"1.0.0", "stable", 1, 0}, // withdrawn
		{"1.2.0", "stable", 0, 0}, // protocol no longer supported
		{"1.6.0-dev", "stable", 1, 1},
		{"0.9.0", "stable", 1, 0.5},
		{"1.4.0", "canary", 1, -1}, // no release on the channel
		{"1.5.0-beta.1", "beta", 1, 1},
	}
	for _, tc := range tests {
		if got := VersionValue(tc.installed, tc.channel, tc.protocol, rel); got != tc.want {
			t.Errorf("VersionValue(%s, %s, %d) = %v, want %v", tc.installed, tc.channel, tc.protocol, got, tc.want)
		}
	}
}
