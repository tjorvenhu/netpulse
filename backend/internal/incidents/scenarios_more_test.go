package incidents

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func onlyIncident(t *testing.T, e *env) *Incident {
	t.Helper()
	list := e.incidents()
	if len(list) != 1 {
		e.logState("state")
		t.Fatalf("incidents: %v", describeIncidents(list))
	}
	return list[0]
}

// Scenario 5: the same failure comes back twice. It stays one incident: it
// is reopened after it was resolved, and it returns to confirmed when the
// signals come back during the recovery window.
func TestScenarioFlapping(t *testing.T) {
	episodes := [][2]time.Time{{at(5), at(13)}, {at(38), at(46)}, {at(55), at(63)}}
	var quad9 *scenario.Target
	e := newEnv(t, envOptions{denseTo: at(95), effects: func(w *scenario.World) []scenario.Effect {
		quad9 = w.Target("quad9-dns")
		nodes := w.NodeIDs(w.PickNodes(0.7, 8))
		var out []scenario.Effect
		for _, ep := range episodes {
			out = append(out, scenario.Effect{Selector: scenario.Selector{Nodes: nodes, Targets: []uuid.UUID{quad9.ID}, From: ep[0], To: ep[1]},
				FailProbability: 1, ErrorClass: "dns_timeout"})
		}
		return out
	}})
	e.rebuild()
	e.run(t0, at(90), func(now time.Time) {
		if list := e.incidents(); len(list) > 1 {
			t.Fatalf("%s: more than one incident: %v", now.Format("15:04"), describeIncidents(list))
		}
	})
	e.logState("13:30")
	inc := onlyIncident(t, e)
	want := "detected>suspected, status_change>confirmed, recovery_started>monitoring, resolved>resolved, " +
		"reopened>confirmed, recovery_started>monitoring, status_change>confirmed, recovery_started>monitoring, resolved>resolved"
	if got := steps(e.timeline(inc.ID)); got != want {
		t.Errorf("lifecycle = %s\nwant %s", got, want)
	}
	if inc.Status != StatusResolved || !inc.StartedAt.Equal(episodes[0][0]) {
		t.Errorf("final: %s started %s", describeIncidents([]*Incident{inc})[0], inc.StartedAt)
	}
	if e.total.Created != 1 || e.total.Reopened != 1 || e.total.Resolved != 2 || e.total.FalsePositives != 0 {
		t.Errorf("pass totals: %+v", e.total)
	}
	for _, part := range []string{"between 12:05 and 12:13 UTC", "between 12:38 and 12:46 UTC", "between 12:55 and 13:03 UTC"} {
		if !hasText(inc.Analysis.Observations, part) {
			t.Errorf("no observation for the episode %q: %v", part, inc.Analysis.Observations)
		}
	}
	if linked := e.anomalies("incident_id = '" + inc.ID.String() + "'"); len(linked) != 3 {
		t.Errorf("linked anomalies: %v", describeAnomalies(linked))
	}
	if got := strings.Join(e.events.subjects(inc.PublicID), ","); strings.Count(got, "created") != 1 || strings.Count(got, "resolved") != 2 {
		t.Errorf("published: %s", got)
	}
	e.checkTexts(inc)
}

// Scenario 6: latency to one target is 80 % higher for 20 minutes.
func TestScenarioElevatedLatency(t *testing.T) {
	var shop *scenario.Target
	e := newEnv(t, envOptions{denseTo: at(55), effects: func(w *scenario.World) []scenario.Effect {
		shop = w.Target("example-shop")
		return []scenario.Effect{{Selector: scenario.Selector{Targets: []uuid.UUID{shop.ID}, From: at(5), To: at(25)}, LatencyFactor: 1.8}}
	}})
	e.rebuild()
	e.run(t0, at(20), nil)
	e.logState("12:20")
	inc := onlyIncident(t, e)
	if inc.Category != CategoryElevatedLatency || inc.Severity != anomaly.SeverityMinor || inc.Impact != anomaly.ImpactDegraded ||
		inc.CorrelationKey != "target:"+shop.ID.String() || inc.Status != StatusConfirmed {
		t.Errorf("incident: %s", describeIncidents([]*Incident{inc})[0])
	}
	if inc.Title != "Example Shop: elevated latency" || !hasText(inc.Analysis.Observations, "Median latency to Example Shop rose from") ||
		!hasText(inc.Analysis.Hypotheses, "congestion or a longer path") || inc.Analysis.CategoryRule != "latency_without_loss" {
		t.Errorf("texts: %q %v %v", inc.Title, inc.Analysis.Observations, inc.Analysis.Hypotheses)
	}
	for _, a := range e.anomalies("") {
		if a.Details.Family != anomaly.FamilyLatency {
			t.Errorf("unexpected anomaly: %s", describeAnomalies([]anomaly.Anomaly{a})[0])
			continue
		}
		l := a.Details.Latency
		if l == nil || l.RelChange < 0.6 || l.RelChange > 1.0 || a.Details.OnsetAt == nil ||
			a.Details.OnsetAt.Before(at(4)) || a.Details.OnsetAt.After(at(7)) {
			t.Errorf("latency anomaly %s: %+v onset %v", a.Fingerprint, l, a.Details.OnsetAt)
		}
	}
	e.run(at(20), at(50), nil)
	e.logState("12:50")
	inc = onlyIncident(t, e)
	if inc.Status != StatusResolved || inc.Severity != anomaly.SeverityMinor || inc.Category != CategoryElevatedLatency {
		t.Errorf("final: %s", describeIncidents([]*Incident{inc})[0])
	}
	if got, want := steps(e.timeline(inc.ID)), "detected>suspected, status_change>confirmed, recovery_started>monitoring, resolved>resolved"; got != want {
		t.Errorf("lifecycle = %s", got)
	}
	e.checkTexts(inc)
}

// Scenario 7: a resolver fails over IPv6 only.
func TestScenarioIPv6Only(t *testing.T) {
	var quad9 *scenario.Target
	e := newEnv(t, envOptions{denseTo: at(50), effects: func(w *scenario.World) []scenario.Effect {
		quad9 = w.Target("quad9-dns")
		return []scenario.Effect{{Selector: scenario.Selector{Targets: []uuid.UUID{quad9.ID}, IPVersion: 6, From: at(5), To: at(20)},
			FailProbability: 1, ErrorClass: "dns_timeout"}}
	}})
	e.rebuild()
	e.run(t0, at(17), nil)
	e.logState("12:17")
	inc := onlyIncident(t, e)
	if inc.Category != CategoryIPv6Connectivity || inc.Analysis.CategoryRule != "only_ipv6_affected" || inc.Status != StatusConfirmed ||
		inc.CorrelationKey != "target:"+quad9.ID.String() {
		t.Errorf("incident: %s (%s)", describeIncidents([]*Incident{inc})[0], inc.Analysis.CategoryRule)
	}
	if inc.Title != "Quad9: failing over IPv6" || !hasText(inc.Analysis.Hypotheses, "IPv4 works while IPv6 fails") ||
		!hasText(inc.Analysis.Observations, "IPv6 DNS queries to Quad9 failed for 100 % of") {
		t.Errorf("texts: %q %v %v", inc.Title, inc.Analysis.Observations, inc.Analysis.Hypotheses)
	}
	var divergence bool
	for _, a := range e.anomalies("status = 'open'") {
		if a.Kind == anomaly.KindIPv6Divergence && a.Dimension.IPVersion == 6 && a.ScopeID == quad9.ID.String() {
			divergence = true
			if c := a.Details.ByIPVersion; c["6"].Failed == 0 {
				t.Errorf("divergence anomaly without IPv6 failures: %+v", c)
			}
		}
		if a.Kind == anomaly.KindIPv4Divergence {
			t.Errorf("unexpected: %s", describeAnomalies([]anomaly.Anomaly{a})[0])
		}
	}
	if !divergence {
		t.Errorf("no ipv6_divergence anomaly: %v", describeAnomalies(e.anomalies("")))
	}
	e.run(at(17), at(45), nil)
	inc = onlyIncident(t, e)
	if inc.Status != StatusResolved || inc.Category != CategoryIPv6Connectivity {
		t.Errorf("final: %s", describeIncidents([]*Incident{inc})[0])
	}
	e.checkTexts(inc)
}

// platformOnly fails when anything but the platform incident exists.
func platformOnly(t *testing.T, e *env, now time.Time) {
	t.Helper()
	for _, i := range e.incidents() {
		if i.Category != CategoryMeasurementInfrastructure {
			e.logState(now.Format("15:04"))
			t.Fatalf("%s: a platform problem became an Internet incident: %s", now.Format("15:04"), describeIncidents([]*Incident{i})[0])
		}
		if i.Visibility != "internal" {
			t.Fatalf("%s: the platform incident is public: %s", now.Format("15:04"), describeIncidents([]*Incident{i})[0])
		}
	}
}

func platformReasonsOf(e *env) map[string]bool {
	out := map[string]bool{}
	for _, a := range e.anomalies("kind = 'measurement_infrastructure'") {
		if p := a.Details.Platform; p != nil {
			for _, r := range p.Reasons {
				out[r] = true
			}
		}
	}
	return out
}

// Scenario 8: ingest stops. No measurement arrives any more. That is a
// platform problem and never an outage of the Internet.
func TestScenarioIngestStops(t *testing.T) {
	e := newEnv(t, envOptions{denseTo: at(10)})
	e.rebuild()
	e.run(t0, at(35), func(now time.Time) { platformOnly(t, e, now) })
	e.logState("12:35")
	for _, a := range e.anomalies("") {
		switch a.Details.Family {
		case anomaly.FamilyPlatform, anomaly.FamilyCoverage:
		default:
			t.Errorf("missing data raised %s", describeAnomalies([]anomaly.Anomaly{a})[0])
		}
	}
	reasons := platformReasonsOf(e)
	if !reasons["ingest_lag"] && !reasons["ingest_stalled"] {
		t.Errorf("platform reasons: %v", reasons)
	}
	inc := onlyIncident(t, e)
	if inc.CorrelationKey != KeyPlatform || inc.Category != CategoryMeasurementInfrastructure || !IsOpen(inc.Status) || inc.Visibility != "internal" {
		t.Errorf("incident: %s", describeIncidents([]*Incident{inc})[0])
	}
	if !strings.HasPrefix(inc.Title, "Measurement platform:") || e.paused == 0 || !e.total.PlatformActive {
		t.Errorf("title %q paused passes %d platform active %v", inc.Title, e.paused, e.total.PlatformActive)
	}
	e.checkTexts(inc)
}

// Scenario 9: half of all nodes go offline in the same minute. That says
// something about the platform, not about the Internet.
func TestScenarioMassOffline(t *testing.T) {
	var offline []uuid.UUID
	e := newEnv(t, envOptions{dense: 7 * time.Hour, denseTo: at(40), effects: func(w *scenario.World) []scenario.Effect {
		offline = w.NodeIDs(w.PickNodes(0.5, 6))
		return []scenario.Effect{{Selector: scenario.Selector{Nodes: offline, From: at(5)}, Drop: true}}
	}})
	if len(offline) != 20 {
		t.Fatalf("offline nodes = %d, want half of 40", len(offline))
	}
	e.rebuild()
	e.run(t0, at(4), nil)
	if err := e.world.SetNodeStatus(e.ctx, e.pool, offline, "offline", at(5)); err != nil {
		t.Fatal(err)
	}
	e.run(at(4), at(35), func(now time.Time) { platformOnly(t, e, now) })
	e.logState("12:35")
	if reasons := platformReasonsOf(e); !reasons["mass_offline"] {
		t.Errorf("platform reasons: %v", reasons)
	}
	for _, a := range e.anomalies("") {
		switch a.Details.Family {
		case anomaly.FamilyPlatform, anomaly.FamilyCoverage, anomaly.FamilyDropout:
		default:
			t.Errorf("nodes going offline raised %s", describeAnomalies([]anomaly.Anomaly{a})[0])
		}
	}
	list := e.incidents()
	if len(list) != 1 || list[0].CorrelationKey != KeyPlatform || e.paused == 0 {
		t.Errorf("incidents %v, paused passes %d", describeIncidents(list), e.paused)
	}
}

// Scenario 10: only nodes with reduced trust report a failure. Nothing
// becomes public, and no target is blamed.
func TestScenarioLowTrustOnly(t *testing.T) {
	var weak []uuid.UUID
	e := newEnv(t, envOptions{denseTo: at(40),
		afterSeed: func(e *env) {
			for _, asn := range []uint32{3320, 3215, 1136, 2856, 7922, 2516} {
				weak = append(weak, e.world.NodesInASN(asn)[0].ID)
			}
			if err := e.world.SetNodeTrust(e.ctx, e.pool, weak, "reduced", t0.AddDate(0, 0, -30)); err != nil {
				t.Fatal(err)
			}
		},
		effects: func(w *scenario.World) []scenario.Effect {
			return []scenario.Effect{{Selector: scenario.Selector{Nodes: weak, Targets: w.TargetIDs("quad9-dns"), From: at(5), To: at(20)},
				FailProbability: 1, ErrorClass: "dns_timeout"}}
		}})
	e.rebuild()
	var suppressed int
	e.run(t0, at(35), func(now time.Time) {
		for _, i := range e.incidents() {
			if i.Visibility == "public" {
				t.Fatalf("%s: public incident from low-trust nodes only: %s", now.Format("15:04"), describeIncidents([]*Incident{i})[0])
			}
		}
		if m, ok := e.det.Status().Details["suppressed"].(map[string]int); ok {
			suppressed += m["low_trust_only"]
		}
	})
	e.logState("12:35")
	if suppressed == 0 {
		t.Errorf("the detector never saw the low-trust-only pattern, the scenario did not test anything")
	}
	for _, a := range e.anomalies("") {
		if anomaly.SeverityRank(a.Severity) >= anomaly.SeverityRank(anomaly.SeverityMinor) {
			t.Errorf("low-trust nodes alone raised %s", describeAnomalies([]anomaly.Anomaly{a})[0])
		}
	}
	if list := e.incidents(); len(list) != 0 {
		t.Errorf("incidents: %v", describeIncidents(list))
	}
}
