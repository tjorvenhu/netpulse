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
			"platform.problem:trust_mass_stop:1796379900", ""},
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
		{"trust mass stop resolved", msg(trust.SubjectMassStopResolved, trust.MassStopResolvedEvent{ProblemID: id, Since: at.Add(25 * time.Minute), At: at.Add(50 * time.Minute), Limit: 3}),
			"platform.problem.resolved:trust_mass_stop:1796379900", notify.EventPlatformResolved},
		{"trust mass stop resolved without start", msg(trust.SubjectMassStopResolved, trust.MassStopResolvedEvent{At: at}), "", ""},
		{"mass offline recovered", msg(bus.NodeSubject(bus.NodeEventMassOfflineResolved), nodes.MassOfflineResolvedEvent{ProblemID: id, Since: at,
			At: at.Add(20 * time.Minute), Recovered: true, Lost: 40, Remaining: 3}), "platform.problem.resolved:mass_offline:1796378400", notify.EventPlatformResolved},
		{"mass offline expired", msg(bus.NodeSubject(bus.NodeEventMassOfflineResolved), nodes.MassOfflineResolvedEvent{ProblemID: id, Since: at,
			At: at.Add(50 * time.Minute), Lost: 40, Remaining: 30}), "platform.problem.resolved:mass_offline:1796378400", notify.EventPlatformResolved},
		{"instance silent", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceSilent, Instance: "worker-2:1", ProblemID: id,
			Since: at, LastReport: at.Add(-6 * time.Minute), Components: []string{"ingest", "nodes"}, At: at}),
			"platform.problem:instance:worker-2:1:1796378400", ""},
		{"instance reports again", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceReporting, Instance: "worker-2:1",
			ProblemID: id, Since: at, LastReport: at.Add(-6 * time.Minute), At: at.Add(10 * time.Minute)}),
			"platform.problem.resolved:instance:worker-2:1:1796378400", notify.EventPlatformResolved},
		{"instance retired", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceRetired, Instance: "worker-2:1",
			ProblemID: id, Since: at, At: at.Add(30 * time.Minute)}),
			"platform.problem.resolved:instance:worker-2:1:1796378400", notify.EventPlatformResolved},
		{"instance with unknown action", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: "paused", Instance: "worker-2:1", Since: at, At: at}), "", ""},
		{"instance without name", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceSilent, Since: at, At: at}), "", ""},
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
			// Every problem is written from its template in both languages:
			// the producer gives every param the template needs.
			for _, lang := range []string{"en", "de"} {
				title, detail, templated := notify.ProblemText(lang, *ev.Problem)
				if !templated || title == "" || detail == "" {
					t.Errorf("%s: code %q with params %v is not templated: %q %q", lang, ev.Problem.Code, ev.Problem.Params, title, detail)
				}
				if lang == "en" && (title != ev.Problem.Title || detail != ev.Problem.Detail) {
					t.Errorf("english template differs from the stored text:\n%q\n%q\n%q\n%q", title, ev.Problem.Title, detail, ev.Problem.Detail)
				}
			}
		})
	}
}

// The end of each problem kind pairs with its beginning and has its severity.
func TestPlatformProblemEnds(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 1, 500, time.UTC)
	id := uuid.MustParse("01938f5e-0000-7000-8000-000000000002")
	// The end comes from the database row: microseconds, not nanoseconds.
	since := at.Truncate(time.Microsecond)
	msg := func(subject string, v any) bus.Message {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return bus.Message{Subject: subject, Data: data}
	}
	pairs := []struct {
		name       string
		start, end bus.Message
	}{
		{"mass offline", msg(bus.NodeSubject(bus.NodeEventMassOffline), nodes.MassOfflineEvent{At: at, Lost: 9, PreviouslyOnline: 20, WindowSec: 60, ProblemID: id}),
			msg(bus.NodeSubject(bus.NodeEventMassOfflineResolved), nodes.MassOfflineResolvedEvent{ProblemID: id, Since: since, At: at.Add(time.Hour), Recovered: true, Lost: 9, Remaining: 1})},
		{"trust", msg(trust.SubjectMassStop, trust.MassStopEvent{At: at, HeldBack: 4, Limit: 3, ProblemID: id}),
			msg(trust.SubjectMassStopResolved, trust.MassStopResolvedEvent{ProblemID: id, Since: since, At: at.Add(time.Hour), Limit: 3})},
		{"instance", msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceSilent, Instance: "a:1", ProblemID: id, Since: at, At: at}),
			msg(healthboard.SubjectInstance, healthboard.InstanceEvent{Action: healthboard.InstanceRetired, Instance: "a:1", ProblemID: id, Since: since, At: at.Add(time.Hour)})},
	}
	for _, p := range pairs {
		start, ok1 := platformProblem(p.start)
		end, ok2 := platformProblem(p.end)
		if !ok1 || !ok2 || end.Type != notify.EventPlatformResolved ||
			end.ID != notify.EventPlatformResolved+strings.TrimPrefix(start.ID, notify.EventPlatformProblem) ||
			end.Problem.Severity != start.Problem.Severity {
			t.Errorf("%s: start %s (%v), end %s (%v)", p.name, start.ID, ok1, end.ID, ok2)
		}
	}
	expired, _ := platformProblem(msg(bus.NodeSubject(bus.NodeEventMassOfflineResolved), nodes.MassOfflineResolvedEvent{ProblemID: id, Since: since,
		At: since.Add(25 * time.Hour), Lost: 9, Remaining: 7}))
	if expired.Problem.Title != "Mass offline closed without recovery" ||
		expired.Problem.Detail != "7 of 9 nodes that went offline together at 2026-12-04 10:00 UTC are still offline after 25 hours. From now on they count as single offline nodes." {
		t.Errorf("expired %+v", expired.Problem)
	}
	de, detail, _ := notify.ProblemText("de", *expired.Problem)
	if de != "Massenausfall ohne Erholung geschlossen" || !strings.Contains(detail, "7 von 9 Nodes") {
		t.Errorf("german %q %q", de, detail)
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
