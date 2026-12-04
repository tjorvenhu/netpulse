package health

import (
	"testing"
	"time"
)

func TestJudgeRun(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	cases := []struct {
		name   string
		run    Run
		state  State
		detail string
	}{
		{"never ran", Run{}, StateUnknown, "no run yet"},
		{"fresh success", Run{At: ago(time.Minute), SuccessAt: ago(time.Minute)}, StateOK, ""},
		{"failed after success", Run{At: ago(time.Minute), SuccessAt: ago(5 * time.Minute), Error: "boom"}, StateFailing, "last run failed: boom"},
		{"error of an older run", Run{At: ago(time.Minute), SuccessAt: ago(time.Minute), Error: "boom"}, StateOK, ""},
		{"running after a failure", Run{At: ago(time.Minute), SuccessAt: ago(5 * time.Minute), Running: true, Error: "boom"}, StateOK, ""},
		{"no success for three intervals", Run{At: ago(time.Minute), SuccessAt: ago(31 * time.Minute), Running: true}, StateDegraded,
			"no successful run for more than three intervals"},
		{"exactly three intervals", Run{At: ago(30 * time.Minute), SuccessAt: ago(30 * time.Minute)}, StateOK, ""},
		{"long first run", Run{At: ago(40 * time.Minute), Running: true}, StateDegraded, "no run finished successfully yet"},
		{"short first run", Run{At: ago(time.Minute), Running: true}, StateOK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := JudgeRun(c.run, 10*time.Minute, now)
			if got.State != c.state || got.Detail != c.detail {
				t.Fatalf("got %s %q, want %s %q", got.State, got.Detail, c.state, c.detail)
			}
			if !c.run.At.IsZero() && got.Metrics["seconds_since_last_run"] != now.Sub(c.run.At).Seconds() {
				t.Fatalf("metrics %v", got.Metrics)
			}
		})
	}
}
