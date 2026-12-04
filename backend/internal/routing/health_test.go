package routing

import (
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

func TestJudgeRouting(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		st     Status
		state  health.State
		detail string
	}{
		{"switched off", Status{Connection: "disabled"}, health.StateOK, "RIS Live is switched off"},
		{"nothing to watch", Status{Connection: "idle"}, health.StateOK, "no prefix to subscribe to"},
		{"connected", Status{Connection: "connected"}, health.StateOK, ""},
		{"reconnecting", Status{Connection: "reconnecting", LastError: "dial: refused"}, health.StateDegraded, "not connected to RIS Live: dial: refused"},
		{"stopped", Status{Connection: "stopped"}, health.StateDegraded, "the RIS Live client stopped"},
		{"writer fails", Status{Connection: "connected", Writer: WriterStatus{LastError: "clickhouse gone", LastErrorAt: at, LastSuccessAt: at.Add(-time.Minute)}},
			health.StateFailing, "routing events are not written: clickhouse gone"},
		{"writer recovered", Status{Connection: "connected", Writer: WriterStatus{LastError: "clickhouse gone", LastErrorAt: at, LastSuccessAt: at.Add(time.Minute)}},
			health.StateOK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := judgeRouting(c.st); got.State != c.state || got.Detail != c.detail {
				t.Fatalf("got %s %q, want %s %q", got.State, got.Detail, c.state, c.detail)
			}
		})
	}
}
