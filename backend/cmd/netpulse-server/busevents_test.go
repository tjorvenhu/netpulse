package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/healthboard"
	"github.com/tjorvenhu/netpulse/backend/internal/trust"
)

func TestPlatformProblem(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	id := uuid.MustParse("01938f5e-0000-7000-8000-000000000001")
	msg := func(subject string, v any) bus.Message {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return bus.Message{Subject: subject, Data: data}
	}
	failing := healthboard.ComponentEvent{Action: healthboard.ComponentFailing, Component: "ingest", Instance: "api-1:7",
		Detail: "NATS JetStream does not answer", Since: at.Add(-90 * time.Second), At: at}
	recovered := failing
	recovered.Action, recovered.State, recovered.Detail = healthboard.ComponentRecovered, "ok", ""
	closedAt := at.Add(20 * time.Minute)
	cases := []struct {
		name     string
		msg      bus.Message
		wantID   string
		wantType string
	}{
		{"trust mass stop", msg(trust.SubjectMassStop, trust.MassStopEvent{At: at.Add(25 * time.Minute), HeldBack: 7, Recent: 1, Limit: 3}),
			"platform.problem:trust_mass_stop:1796378400", ""},
		{"trust mass stop without time", msg(trust.SubjectMassStop, trust.MassStopEvent{HeldBack: 7}), "", ""},
		// The hour of the start of the failure: 09:58:30 is in the bucket of 09:00.
		{"component failing", msg(healthboard.SubjectComponent, failing), "platform.problem:component:ingest:1796374800", ""},
		{"component recovered", msg(healthboard.SubjectComponent, recovered), "platform.problem.resolved:component:ingest:1796374800", notify.EventPlatformResolved},
		{"component with unknown action", msg(healthboard.SubjectComponent, healthboard.ComponentEvent{Action: "paused", Component: "ingest", Since: at, At: at}), "", ""},
		{"component without name", msg(healthboard.SubjectComponent, healthboard.ComponentEvent{Action: healthboard.ComponentFailing, Since: at, At: at}), "", ""},
		{"mass offline", msg(bus.NodeSubject(bus.NodeEventMassOffline), nodes.MassOfflineEvent{At: at, Lost: 40, PreviouslyOnline: 100, Share: 0.4, WindowSec: 120}),
			"platform.problem:mass_offline:1796378400", ""},
		{"node offline is no problem", msg(bus.NodeSubject("offline"), map[string]string{"id": "x"}), "", ""},
		{"platform anomaly opened", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "opened", ID: id, Kind: anomaly.KindMeasurementInfrastructure, Severity: "minor", DetectedAt: at}),
			"platform.problem:anomaly:" + id.String(), ""},
		{"platform anomaly closed", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "closed", ID: id, Kind: anomaly.KindMeasurementInfrastructure,
			Severity: "moderate", DetectedAt: at, ClosedAt: &closedAt, CloseReason: anomaly.CloseEventOver}),
			"platform.problem.resolved:anomaly:" + id.String(), notify.EventPlatformResolved},
		{"platform anomaly closed without time", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "closed", ID: id, Kind: anomaly.KindMeasurementInfrastructure}), "", ""},
		{"platform anomaly updated", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "updated", ID: id, Kind: anomaly.KindMeasurementInfrastructure, DetectedAt: at}), "", ""},
		{"other anomaly closed", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "closed", ID: id, Kind: "latency", ClosedAt: &closedAt}), "", ""},
		{"other anomaly", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "opened", ID: id, Kind: "latency"}), "", ""},
		{"broken payload", bus.Message{Subject: bus.NodeSubject(bus.NodeEventMassOffline), Data: []byte("{")}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev, ok := platformProblem(c.msg)
			if ok != (c.wantID != "") {
				t.Fatalf("ok = %v", ok)
			}
			if !ok {
				return
			}
			want := c.wantType
			if want == "" {
				want = notify.EventPlatformProblem
			}
			if ev.ID != c.wantID || ev.Type != want || ev.Problem == nil || ev.Problem.Title == "" ||
				ev.Problem.Detail == "" || ev.Problem.Severity == "" || ev.At.Before(at) || ev.At.After(at.Add(time.Hour)) {
				t.Fatalf("event %+v", ev)
			}
		})
	}
}

// A failure reported by two processes, or again after a restart within the
// hour, is one notification; the title names the component, so the cooldown
// of a rule applies per component.
func TestPlatformProblemComponentIdentity(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	event := func(component, instance string, since time.Time) notify.Event {
		data, err := json.Marshal(healthboard.ComponentEvent{Action: healthboard.ComponentFailing, Component: component,
			Instance: instance, Detail: "last run failed: boom.", Since: since, At: since.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		ev, ok := platformProblem(bus.Message{Subject: healthboard.SubjectComponent, Data: data})
		if !ok {
			t.Fatal("not a problem")
		}
		return ev
	}
	a, b := event("trust", "a:1", at.Add(10*time.Minute)), event("trust", "b:2", at.Add(12*time.Minute))
	if a.ID != b.ID {
		t.Errorf("two processes, one failure: %s and %s", a.ID, b.ID)
	}
	if later := event("trust", "a:1", at.Add(2*time.Hour)); later.ID == a.ID {
		t.Error("a failure two hours later is a new problem")
	}
	if other := event("scheduler", "a:1", at.Add(10*time.Minute)); other.ID == a.ID || other.Problem.Title == a.Problem.Title {
		t.Error("another component is another problem")
	}
	if a.Problem.Detail != "last run failed: boom. Process a:1." || a.Problem.Severity != "major" {
		t.Errorf("problem %+v", a.Problem)
	}
	// The end of the failure carries the ID of the failure and the same
	// severity, so a rule gets both or neither.
	data, err := json.Marshal(healthboard.ComponentEvent{Action: healthboard.ComponentRecovered, Component: "trust",
		Instance: "b:2", Since: at.Add(12 * time.Minute), At: at.Add(30 * time.Minute), State: "degraded"})
	if err != nil {
		t.Fatal(err)
	}
	end, ok := platformProblem(bus.Message{Subject: healthboard.SubjectComponent, Data: data})
	if !ok || end.Type != notify.EventPlatformResolved || end.ID != notify.EventPlatformResolved+strings.TrimPrefix(a.ID, notify.EventPlatformProblem) {
		t.Fatalf("end %+v", end)
	}
	if end.Problem.Severity != a.Problem.Severity || end.Problem.Detail != "Its health check reports degraded again. Process b:2." {
		t.Errorf("end %+v", end.Problem)
	}
}
