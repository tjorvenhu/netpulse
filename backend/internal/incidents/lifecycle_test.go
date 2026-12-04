package incidents

import (
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func describeTransitions(trs []Transition) string {
	parts := make([]string, 0, len(trs))
	for _, tr := range trs {
		s := tr.Kind + ":" + tr.From + ">" + tr.To
		if !tr.Public {
			s += " (quiet)"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func TestNextState(t *testing.T) {
	cfg := DefaultConfig() // confirm after 180 s, false positive up to 900 s, recovery window 600 s
	now := at(30)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	const independence = "5 independent affected networks (required: 3)"
	active := Inputs{Now: now, Active: true, IndependenceMet: true, IndependenceText: independence}
	idle := Inputs{Now: now}
	with := func(in Inputs, change func(in *Inputs)) Inputs {
		change(&in)
		return in
	}

	tests := []struct {
		name  string
		state State
		in    Inputs
		want  string // transitions
		// Expected state. Times are compared with now: "now" or "" (unset) or "kept".
		status     string
		confirmed  string
		recovering string
		resolved   string
		message    string // part of the last message
	}{
		{name: "suspected, signal active, too young",
			state: State{Status: StatusSuspected, DetectedAt: ago(179 * time.Second)}, in: active,
			status: StatusSuspected},
		{name: "suspected, confirmed after the minimum duration",
			state: State{Status: StatusSuspected, DetectedAt: ago(180 * time.Second)}, in: active,
			want: "status_change:suspected>confirmed", status: StatusConfirmed, confirmed: "now",
			message: "Confirmed: the problem has persisted for at least 3 minutes since it was detected, with " + independence + "."},
		{name: "the duration counts from detection, not from the onset",
			state: State{Status: StatusSuspected, StartedAt: ago(20 * time.Minute), DetectedAt: ago(time.Minute)}, in: active,
			status: StatusSuspected},
		{name: "suspected, old enough, not independent enough",
			state:  State{Status: StatusSuspected, DetectedAt: ago(time.Hour)},
			in:     with(active, func(in *Inputs) { in.IndependenceMet = false }),
			status: StatusSuspected},
		{name: "suspected, diagnostics requested",
			state: State{Status: StatusSuspected, DetectedAt: ago(time.Minute)},
			in:    with(active, func(in *Inputs) { in.DiagnosticsRequested = true }),
			want:  "status_change:suspected>investigating", status: StatusInvestigating,
			message: "Diagnostic measurements were requested."},
		{name: "suspected, diagnostics requested and old enough: two steps in one pass",
			state: State{Status: StatusSuspected, DetectedAt: ago(5 * time.Minute)},
			in:    with(active, func(in *Inputs) { in.DiagnosticsRequested = true }),
			want:  "status_change:suspected>investigating, status_change:investigating>confirmed", status: StatusConfirmed, confirmed: "now"},
		{name: "investigating, too young",
			state:  State{Status: StatusInvestigating, DetectedAt: ago(time.Minute)},
			in:     with(active, func(in *Inputs) { in.DiagnosticsRequested = true }),
			status: StatusInvestigating},
		{name: "investigating, confirmed after the minimum duration",
			state: State{Status: StatusInvestigating, DetectedAt: ago(4 * time.Minute)},
			in:    with(active, func(in *Inputs) { in.DiagnosticsRequested = true }),
			want:  "status_change:investigating>confirmed", status: StatusConfirmed, confirmed: "now"},

		{name: "suspected, signals gone early: quiet false positive",
			state: State{Status: StatusSuspected, DetectedAt: ago(900 * time.Second)}, in: idle,
			want: "status_change:suspected>false_positive (quiet)", status: StatusFalsePositive, resolved: "now",
			message: "The signals ended before the incident could be confirmed. Closed as a false positive."},
		{name: "investigating, signals gone early: quiet false positive",
			state: State{Status: StatusInvestigating, DetectedAt: ago(2 * time.Minute)},
			in:    with(idle, func(in *Inputs) { in.DiagnosticsRequested = true }),
			want:  "status_change:investigating>false_positive (quiet)", status: StatusFalsePositive, resolved: "now"},
		{name: "suspected, signals gone after the false positive age",
			state: State{Status: StatusSuspected, DetectedAt: ago(901 * time.Second)}, in: idle,
			want: "recovery_started:suspected>monitoring", status: StatusMonitoring, recovering: "now",
			message: "Measurements are back within normal bounds. The incident is resolved after 10 minutes without new signals."},
		{name: "investigating, signals gone late",
			state: State{Status: StatusInvestigating, DetectedAt: ago(time.Hour)}, in: idle,
			want: "recovery_started:investigating>monitoring", status: StatusMonitoring, recovering: "now"},

		{name: "confirmed, signal active",
			state: State{Status: StatusConfirmed, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute))}, in: active,
			status: StatusConfirmed, confirmed: "kept"},
		{name: "confirmed, signals gone",
			state: State{Status: StatusConfirmed, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute))}, in: idle,
			want: "recovery_started:confirmed>monitoring", status: StatusMonitoring, confirmed: "kept", recovering: "now"},
		{name: "confirmed is never a false positive, however young",
			state: State{Status: StatusConfirmed, DetectedAt: ago(4 * time.Minute), ConfirmedAt: ptr(ago(time.Minute))}, in: idle,
			want: "recovery_started:confirmed>monitoring", status: StatusMonitoring, confirmed: "kept", recovering: "now"},
		{name: "confirmed, data ended: not called a recovery",
			state: State{Status: StatusConfirmed, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute))},
			in:    with(idle, func(in *Inputs) { in.EndedWithoutData = true }),
			want:  "recovery_started:confirmed>monitoring", status: StatusMonitoring, confirmed: "kept", recovering: "now",
			message: "Measurement data for this incident ended. This is not a confirmed recovery. The incident closes after 10 minutes without new signals."},

		{name: "monitoring, inside the recovery window",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute)), RecoveringSince: ptr(ago(599 * time.Second))},
			in:    idle, status: StatusMonitoring, confirmed: "kept", recovering: "kept"},
		{name: "monitoring, recovery window over",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute)), RecoveringSince: ptr(ago(600 * time.Second))},
			in:    idle, want: "resolved:monitoring>resolved", status: StatusResolved, confirmed: "kept", recovering: "kept", resolved: "now",
			message: "No further signals for 10 minutes. Resolved."},
		{name: "monitoring, signals back, was confirmed",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), ConfirmedAt: ptr(ago(50 * time.Minute)), RecoveringSince: ptr(ago(5 * time.Minute))},
			in:    active, want: "status_change:monitoring>confirmed", status: StatusConfirmed, confirmed: "kept",
			message: "The signals returned during the recovery window."},
		{name: "monitoring, signals back, was not confirmed and still is not",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), RecoveringSince: ptr(ago(5 * time.Minute))},
			in:    with(active, func(in *Inputs) { in.IndependenceMet = false }),
			want:  "status_change:monitoring>suspected", status: StatusSuspected},
		{name: "monitoring, signals back, was investigating",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), RecoveringSince: ptr(ago(5 * time.Minute))},
			in: with(active, func(in *Inputs) {
				in.IndependenceMet = false
				in.DiagnosticsRequested = true
			}),
			want: "status_change:monitoring>investigating", status: StatusInvestigating},
		{name: "monitoring, signals back and independent by now: suspected, then confirmed",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), RecoveringSince: ptr(ago(5 * time.Minute))},
			in:    active, want: "status_change:monitoring>suspected, status_change:suspected>confirmed", status: StatusConfirmed, confirmed: "now"},
		{name: "monitoring without a start of the window: the window starts now",
			state: State{Status: StatusMonitoring, DetectedAt: ago(time.Hour)}, in: idle,
			status: StatusMonitoring, recovering: "now"},

		{name: "frozen: nothing moves, even what would be confirmed",
			state:  State{Status: StatusSuspected, DetectedAt: ago(time.Hour)},
			in:     with(active, func(in *Inputs) { in.Frozen = true }),
			status: StatusSuspected},
		{name: "frozen: nothing is resolved",
			state:  State{Status: StatusMonitoring, DetectedAt: ago(time.Hour), RecoveringSince: ptr(ago(time.Hour))},
			in:     with(idle, func(in *Inputs) { in.Frozen = true }),
			status: StatusMonitoring, recovering: "kept"},
		{name: "frozen: no false positive",
			state:  State{Status: StatusSuspected, DetectedAt: ago(time.Minute)},
			in:     with(idle, func(in *Inputs) { in.Frozen = true }),
			status: StatusSuspected},
		{name: "the platform incident itself is not frozen",
			state: State{Status: StatusSuspected, DetectedAt: ago(4 * time.Minute)},
			in: with(active, func(in *Inputs) {
				in.Frozen, in.Platform = true, true
				in.IndependenceText = "platform incidents need the minimum duration only"
			}),
			want: "status_change:suspected>confirmed", status: StatusConfirmed, confirmed: "now",
			message: "since it was detected, with platform incidents need the minimum duration only."},

		{name: "resolved stays resolved",
			state: State{Status: StatusResolved, DetectedAt: ago(time.Hour), ResolvedAt: ptr(ago(time.Minute))}, in: active,
			status: StatusResolved, resolved: "kept"},
		{name: "false positive stays closed",
			state: State{Status: StatusFalsePositive, DetectedAt: ago(time.Hour), ResolvedAt: ptr(ago(time.Minute))}, in: active,
			status: StatusFalsePositive, resolved: "kept"},
	}
	checkTime := func(t *testing.T, what, want string, got, before *time.Time) {
		t.Helper()
		switch want {
		case "":
			if got != nil {
				t.Errorf("%s is %s, want unset", what, clock(*got))
			}
		case "now":
			if got == nil || !got.Equal(now) {
				t.Errorf("%s is %v, want now", what, got)
			}
		case "kept":
			if got == nil || before == nil || !got.Equal(*before) {
				t.Errorf("%s is %v, want it kept at %v", what, got, before)
			}
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, trs := NextState(tt.state, tt.in, cfg)
			if d := describeTransitions(trs); d != tt.want {
				t.Errorf("transitions %q, want %q", d, tt.want)
			}
			if got.Status != tt.status {
				t.Errorf("status %s, want %s", got.Status, tt.status)
			}
			checkTime(t, "confirmed_at", tt.confirmed, got.ConfirmedAt, tt.state.ConfirmedAt)
			checkTime(t, "recovering_since", tt.recovering, got.RecoveringSince, tt.state.RecoveringSince)
			checkTime(t, "resolved_at", tt.resolved, got.ResolvedAt, tt.state.ResolvedAt)
			if !got.DetectedAt.Equal(tt.state.DetectedAt) || !got.StartedAt.Equal(tt.state.StartedAt) {
				t.Errorf("started_at or detected_at changed")
			}
			for _, tr := range trs {
				if err := checkProse(tr.Message); err != nil {
					t.Error(err)
				}
			}
			if tt.message != "" && (len(trs) == 0 || !strings.Contains(trs[len(trs)-1].Message, tt.message)) {
				t.Errorf("last message of %v does not contain %q", trs, tt.message)
			}
			// The state is stable: a second call at the same time changes nothing.
			again, more := NextState(got, tt.in, cfg)
			if len(more) != 0 || again.Status != got.Status {
				t.Errorf("not stable: second call gives %q", describeTransitions(more))
			}
		})
	}
}

func TestNextStateSettings(t *testing.T) {
	now := at(30)
	cfg := DefaultConfig()
	cfg.ConfirmMinDuration, cfg.FalsePositiveMaxAge, cfg.RecoveryWindow = 60*time.Second, 120*time.Second, 120*time.Second

	got, trs := NextState(State{Status: StatusSuspected, DetectedAt: now.Add(-60 * time.Second)},
		Inputs{Now: now, Active: true, IndependenceMet: true, IndependenceText: "x"}, cfg)
	if got.Status != StatusConfirmed || !strings.Contains(trs[0].Message, "at least 1 minute since") {
		t.Errorf("confirm_min_duration: %s %v", got.Status, trs)
	}
	got, _ = NextState(State{Status: StatusSuspected, DetectedAt: now.Add(-121 * time.Second)}, Inputs{Now: now}, cfg)
	if got.Status != StatusMonitoring {
		t.Errorf("false_positive_max_age: %s", got.Status)
	}
	got, trs = NextState(State{Status: StatusMonitoring, DetectedAt: now.Add(-time.Hour), RecoveringSince: ptr(now.Add(-120 * time.Second))}, Inputs{Now: now}, cfg)
	if got.Status != StatusResolved || trs[0].Message != "No further signals for 2 minutes. Resolved." {
		t.Errorf("recovery_window: %s %v", got.Status, trs)
	}
}

func TestReopen(t *testing.T) {
	now := at(60)
	confirmed, resolved, recovering := at(10), at(40), at(30)
	base := State{Status: StatusResolved, StartedAt: at(2), DetectedAt: at(5), RecoveringSince: &recovering, ResolvedAt: &resolved}

	was := base
	was.ConfirmedAt = &confirmed
	got, tr := Reopen(was, now)
	if got.Status != StatusConfirmed || got.ConfirmedAt == nil || !got.ConfirmedAt.Equal(confirmed) || got.ResolvedAt != nil || got.RecoveringSince != nil {
		t.Errorf("confirmed before: %+v", got)
	}
	if tr.Kind != EventReopened || tr.From != StatusResolved || tr.To != StatusConfirmed || !tr.Public ||
		tr.Message != "The signals returned after the incident was resolved. Reopened." {
		t.Errorf("transition %+v", tr)
	}
	if !got.StartedAt.Equal(at(2)) || !got.DetectedAt.Equal(at(5)) {
		t.Errorf("a reopened incident keeps its start and its detection time: %+v", got)
	}

	got, tr = Reopen(base, now)
	if got.Status != StatusSuspected || got.ConfirmedAt != nil || got.ResolvedAt != nil || got.RecoveringSince != nil || tr.To != StatusSuspected {
		t.Errorf("never confirmed: %+v, %+v", got, tr)
	}
	// It was detected long ago, so it is confirmed again as soon as the signal is independent enough.
	next, trs := NextState(got, Inputs{Now: now, Active: true, IndependenceMet: true, IndependenceText: "x"}, DefaultConfig())
	if next.Status != StatusConfirmed || len(trs) != 1 {
		t.Errorf("after reopening: %s %s", next.Status, describeTransitions(trs))
	}
}

func TestIsOpen(t *testing.T) {
	for status, want := range map[string]bool{StatusSuspected: true, StatusInvestigating: true, StatusConfirmed: true,
		StatusMonitoring: true, StatusResolved: false, StatusFalsePositive: false} {
		if IsOpen(status) != want {
			t.Errorf("IsOpen(%s) = %v", status, !want)
		}
	}
}
