package trust

import (
	"testing"
	"time"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// healthy is a node that passes every rule.
func healthy(level string) RuleInput {
	return RuleInput{Now: now, Level: level, Status: "online", Score: 90, UsableWindows: 300, Agreement: 0.99,
		NetworkCanVouch: true, ClockSamples24h: 2000, ClockMedian24h: 20, ClockSamples1h: 100, ClockMedian1h: 20,
		ValidationSince: now.Add(-100 * time.Hour)}
}

func mod(in RuleInput, f func(*RuleInput)) RuleInput {
	f(&in)
	return in
}

func TestDecide(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name  string
		in    RuleInput
		allow bool
		to    string
		rule  string
	}{
		// Operator decisions stand.
		{"quarantined stays quarantined however good", healthy(LevelQuarantined), true, LevelQuarantined, ""},
		{"quarantine by status stands", mod(healthy(LevelPending), func(in *RuleInput) { in.Status = "quarantined" }), true, LevelPending, ""},
		{"revoked is final", mod(healthy(LevelRevoked), func(in *RuleInput) { in.Score = 0 }), true, LevelRevoked, ""},
		{"retired is not touched", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Status, in.BelowQuarantineRuns = "retired", 5 }), true, LevelTrusted, ""},
		{"quarantined with hard Sybil flag stays", mod(healthy(LevelQuarantined), func(in *RuleInput) { in.Sybil = SybilHard }), true, LevelQuarantined, ""},

		// pending -> trusted.
		{"validation passed", healthy(LevelPending), true, LevelTrusted, RuleValidated},
		{"validation needs 72 hours", mod(healthy(LevelPending), func(in *RuleInput) { in.ValidationSince = now.Add(-71 * time.Hour) }), true, LevelPending, ""},
		{"validation needs a first result", mod(healthy(LevelPending), func(in *RuleInput) { in.ValidationSince = time.Time{} }), true, LevelPending, ""},
		{"validation needs 200 windows", mod(healthy(LevelPending), func(in *RuleInput) { in.UsableWindows = 199 }), true, LevelPending, ""},
		{"validation needs 95 percent agreement", mod(healthy(LevelPending), func(in *RuleInput) { in.Agreement = 0.94 }), true, LevelPending, ""},
		{"validation needs a clock within 500 ms", mod(healthy(LevelPending), func(in *RuleInput) { in.ClockMedian24h = 501 }), true, LevelPending, ""},
		{"validation needs a known clock", mod(healthy(LevelPending), func(in *RuleInput) { in.ClockSamples24h = 3 }), true, LevelPending, ""},
		{"validation needs score 70", mod(healthy(LevelPending), func(in *RuleInput) { in.Score = 69.9 }), true, LevelPending, ""},
		{"no promotion with a soft flag", mod(healthy(LevelPending), func(in *RuleInput) { in.Sybil = SybilSoft }), true, LevelPending, ""},
		{"bootstrap: no windows, no promotion", mod(healthy(LevelPending), func(in *RuleInput) {
			in.UsableWindows, in.Agreement, in.NetworkCanVouch = 0, 0, false
		}), true, LevelPending, ""},

		// trusted -> reduced, with hysteresis.
		{"trusted stays trusted", healthy(LevelTrusted), true, LevelTrusted, ""},
		{"score 60 is inside the band", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Score = 60 }), true, LevelTrusted, ""},
		{"one run below 55 is not enough", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Score, in.BelowDemoteRuns = 50, 1 }), true, LevelTrusted, ""},
		{"two runs below 55", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Score, in.BelowDemoteRuns = 50, 2 }), true, LevelReduced, RuleScoreBelowDemote},
		{"agreement below 90 percent", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Agreement = 0.89 }), true, LevelReduced, RuleAgreementBelowDemote},
		{"agreement below 90 percent on too few windows", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Agreement, in.UsableWindows = 0.8, 99 }), true, LevelTrusted, ""},
		{"clock off over the last hour", mod(healthy(LevelTrusted), func(in *RuleInput) { in.ClockMedian1h = 2500 }), true, LevelReduced, RuleClockOffset},
		{"clock off with too few heartbeats", mod(healthy(LevelTrusted), func(in *RuleInput) { in.ClockMedian1h, in.ClockSamples1h = 2500, 2 }), true, LevelTrusted, ""},
		{"soft group with 3 trusted members", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Sybil, in.SybilTrustedMembers = SybilSoft, 3 }), true, LevelReduced, RuleSybilSoft},
		{"soft group with 2 trusted members", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Sybil, in.SybilTrustedMembers = SybilSoft, 2 }), true, LevelTrusted, ""},

		// Quarantine, from every level the engine manages.
		{"two runs below 30", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Score, in.BelowDemoteRuns, in.BelowQuarantineRuns = 20, 2, 2 }), true, LevelQuarantined, RuleScoreBelowQuarantine},
		{"agreement below 70 percent", mod(healthy(LevelReduced), func(in *RuleInput) { in.Agreement = 0.6 }), true, LevelQuarantined, RuleAgreementQuarantine},
		{"ten impossible results", mod(healthy(LevelPending), func(in *RuleInput) { in.ImpossibleResults24h = 10 }), true, LevelQuarantined, RuleImpossibleLatency},
		{"nine impossible results", mod(healthy(LevelPending), func(in *RuleInput) { in.ImpossibleResults24h = 9 }), true, LevelTrusted, RuleValidated},
		{"hard Sybil flag", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Sybil = SybilHard }), true, LevelQuarantined, RuleSybilHard},
		{"hard Sybil flag spares platform nodes", mod(healthy(LevelTrusted), func(in *RuleInput) { in.Sybil, in.Platform = SybilHard, true }), true, LevelTrusted, ""},
		{"mass stop: demoted instead of quarantined", mod(healthy(LevelTrusted), func(in *RuleInput) { in.ImpossibleResults24h = 12 }), false, LevelReduced, RuleImpossibleLatency},
		{"mass stop: pending stays pending", mod(healthy(LevelPending), func(in *RuleInput) { in.ImpossibleResults24h = 50 }), false, LevelPending, ""},
		{"mass stop: reduced stays reduced", mod(healthy(LevelReduced), func(in *RuleInput) { in.Agreement = 0.5; in.StandardSince = now.Add(-30 * time.Hour) }), false, LevelReduced, ""},
	}
	for _, tc := range tests {
		d := Decide(tc.in, cfg, tc.allow)
		if d.To != tc.to || d.Rule != tc.rule {
			t.Errorf("%s: %s -> %s (%s), want %s (%s)", tc.name, tc.in.Level, d.To, d.Rule, tc.to, tc.rule)
		}
		if d.Changed(tc.in.Level) && d.Reason == "" {
			t.Errorf("%s: a level change without a reason", tc.name)
		}
		if d.Quarantine != (d.To == LevelQuarantined && d.Changed(tc.in.Level)) {
			t.Errorf("%s: quarantine flag %v for %s", tc.name, d.Quarantine, d.To)
		}
	}
}

// A reduced node returns to trusted only after recovery_hours within
// standard without interruption.
func TestRecovery(t *testing.T) {
	cfg := DefaultConfig()
	in := healthy(LevelReduced)
	var since time.Time
	step := func(at time.Time, f func(*RuleInput)) Decision {
		r := in
		r.Now, r.StandardSince = at, since
		if f != nil {
			f(&r)
		}
		d := Decide(r, cfg, true)
		since = d.StandardSince
		return d
	}
	if d := step(now, nil); d.To != LevelReduced || !d.StandardSince.Equal(now) {
		t.Fatalf("first run within standard: %+v", d)
	}
	if d := step(now.Add(23*time.Hour), nil); d.To != LevelReduced {
		t.Fatalf("after 23 hours: %+v", d)
	}
	// One run below standard restarts the clock.
	if d := step(now.Add(23*time.Hour+15*time.Minute), func(r *RuleInput) { r.Score = 65 }); d.To != LevelReduced || !d.StandardSince.IsZero() {
		t.Fatalf("interruption: %+v", d)
	}
	restart := now.Add(23*time.Hour + 30*time.Minute)
	if d := step(restart, nil); !d.StandardSince.Equal(restart) {
		t.Fatalf("restart: %+v", d)
	}
	if d := step(restart.Add(24*time.Hour-time.Minute), nil); d.To != LevelReduced {
		t.Fatalf("just before 24 hours after the restart: %+v", d)
	}
	if d := step(restart.Add(24*time.Hour), nil); d.To != LevelTrusted || d.Rule != RuleRecovered {
		t.Fatalf("24 hours after the restart: %+v", d)
	}

	// Agreement is needed once the network can vouch, not before.
	r := mod(healthy(LevelReduced), func(in *RuleInput) {
		in.UsableWindows, in.Agreement, in.StandardSince = 0, 0, now.Add(-25*time.Hour)
	})
	if d := Decide(r, cfg, true); d.To != LevelReduced || !d.StandardSince.IsZero() {
		t.Errorf("agreement unknown while the network can vouch: %+v", d)
	}
	r.NetworkCanVouch = false
	if d := Decide(r, cfg, true); d.To != LevelTrusted {
		t.Errorf("agreement unknown during bootstrap, operator-approved node: %+v", d)
	}
	r.UsableWindows, r.Agreement = 60, 0.93
	if d := Decide(r, cfg, true); d.To != LevelReduced {
		t.Errorf("known agreement below 95 percent: %+v", d)
	}
}

func TestRunsAndMassStop(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		score        float64
		bd, bq       int
		wantD, wantQ int
	}{
		{60, 3, 3, 0, 0},
		{54.9, 0, 0, 1, 0},
		{54.9, 1, 0, 2, 0},
		{29.9, 1, 1, 2, 2},
		{55, 4, 0, 0, 0},
	}
	for _, tc := range tests {
		if d, q := Runs(tc.score, tc.bd, tc.bq, cfg); d != tc.wantD || q != tc.wantQ {
			t.Errorf("Runs(%v, %d, %d) = %d, %d, want %d, %d", tc.score, tc.bd, tc.bq, d, q, tc.wantD, tc.wantQ)
		}
	}
	for _, tc := range []struct{ trusted, limit int }{{0, 3}, {10, 3}, {39, 3}, {40, 4}, {1000, 100}} {
		if got := MassStopLimit(tc.trusted, cfg); got != tc.limit {
			t.Errorf("MassStopLimit(%d) = %d, want %d", tc.trusted, got, tc.limit)
		}
	}
}
