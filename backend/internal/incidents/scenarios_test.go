package incidents

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

func targetIncidents(list []*Incident) []*Incident {
	var out []*Incident
	for _, i := range list {
		if isTargetSideKey(i.CorrelationKey) || i.CorrelationKey == KeyGlobal {
			out = append(out, i)
		}
	}
	return out
}

func hasText(list []string, part string) bool {
	for _, s := range list {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// Scenario 1: normal noise raises no anomaly and no incident.
func TestScenarioNormalNoise(t *testing.T) {
	e := newEnv(t, envOptions{denseTo: at(35)})
	e.rebuild()
	e.run(t0, at(30), nil)
	if as := e.anomalies(""); len(as) != 0 {
		t.Errorf("anomalies: %v", describeAnomalies(as))
	}
	if is := e.incidents(); len(is) != 0 {
		t.Errorf("incidents: %v", describeIncidents(is))
	}
	if len(e.events.items) != 0 {
		t.Errorf("events published: %+v", e.events.items)
	}
	st := e.eng.Status()
	if st.Runs != 30 || st.Errors != 0 || st.Name != "incidents" {
		t.Errorf("status: %+v", st)
	}
}

// Scenario 2: one node fails everything. The node is flagged, no target and
// no network is blamed.
func TestScenarioSingleNodeFailsEverything(t *testing.T) {
	var node *scenario.Node
	e := newEnv(t, envOptions{denseTo: at(35), effects: func(w *scenario.World) []scenario.Effect {
		node = w.Node("FR-PAR-RES-001")
		if node == nil {
			node = w.NodesInCountry("FR")[0]
		}
		return []scenario.Effect{{Selector: scenario.Selector{Nodes: []uuid.UUID{node.ID}, From: at(5), To: at(20)}, FailProbability: 1}}
	}})
	e.rebuild()
	e.run(t0, at(14), nil)
	e.logState("12:14")

	open := e.anomalies("status = 'open'")
	var nodeAnomaly *anomaly.Anomaly
	for i := range open {
		a := &open[i]
		switch {
		case a.ScopeType == anomaly.ScopeNode && a.ScopeID == node.ID.String():
			nodeAnomaly = a
		case a.ScopeType == anomaly.ScopeTarget || a.ScopeType == anomaly.ScopeProvider:
			t.Errorf("a single node must not blame a target: %s", describeAnomalies([]anomaly.Anomaly{*a})[0])
		case anomaly.SeverityRank(a.Severity) >= anomaly.SeverityRank(anomaly.SeverityMinor) && a.ScopeType != anomaly.ScopeNode:
			t.Errorf("a single node must not raise %s", describeAnomalies([]anomaly.Anomaly{*a})[0])
		}
	}
	if nodeAnomaly == nil {
		t.Fatalf("no node anomaly for %s, open: %v", node.Name, describeAnomalies(open))
	}
	if nodeAnomaly.Kind != anomaly.KindNodeFailure || nodeAnomaly.Details.Family != anomaly.FamilyNode {
		t.Errorf("node anomaly: %s", describeAnomalies([]anomaly.Anomaly{*nodeAnomaly})[0])
	}
	e.run(at(14), at(30), nil)
	if is := e.incidents(); len(is) != 0 {
		t.Errorf("incidents: %v", describeIncidents(is))
	}
}

// Scenario 3: five nodes of one network fail everything. The incident is
// about the network, the targets are not blamed.
func TestScenarioOneNetworkFails(t *testing.T) {
	const asn = 3320
	e := newEnv(t, envOptions{denseTo: at(50), effects: func(w *scenario.World) []scenario.Effect {
		if n := len(w.NodesInASN(asn)); n != 5 {
			t.Fatalf("AS%d has %d nodes, the scenario needs 5", asn, n)
		}
		return []scenario.Effect{{Selector: scenario.Selector{ASNs: []uint32{asn}, From: at(5), To: at(20)}, FailProbability: 1}}
	}})
	e.rebuild()
	e.run(t0, at(16), nil)
	e.logState("12:16")

	for _, a := range e.anomalies("status = 'open'") {
		if a.ScopeType == anomaly.ScopeTarget || a.ScopeType == anomaly.ScopeProvider {
			t.Errorf("one network must not blame a target: %s", describeAnomalies([]anomaly.Anomaly{a})[0])
		}
	}
	list := e.incidents()
	if len(list) != 1 {
		t.Fatalf("incidents: %v", describeIncidents(list))
	}
	inc := list[0]
	if inc.CorrelationKey != "asn:3320" || inc.Category != CategoryISPOutage || inc.Analysis.Rule != RuleObserverASN {
		t.Errorf("incident: %s rule %s", describeIncidents(list)[0], inc.Analysis.Rule)
	}
	if len(inc.AffectedTargets) != 0 || len(inc.AffectedProviders) != 0 {
		t.Errorf("targets blamed: %v %v", inc.AffectedTargets, inc.AffectedProviders)
	}
	if len(inc.AffectedASNs) != 1 || inc.AffectedASNs[0] != asn || inc.NodesAffected != 5 || inc.NodesObserving != 5 {
		t.Errorf("coverage: asns %v nodes %d of %d", inc.AffectedASNs, inc.NodesAffected, inc.NodesObserving)
	}
	if !strings.Contains(inc.Title, "AS3320") || !hasText(inc.Analysis.Hypotheses, "limited to nodes in AS3320") {
		t.Errorf("title %q hypotheses %v", inc.Title, inc.Analysis.Hypotheses)
	}
	ents := e.entities(inc.ID)
	if ents["asn:3320"] != "affected" {
		t.Errorf("entities: %v", ents)
	}
	related := 0
	for k, role := range ents {
		if strings.HasPrefix(k, "target:") {
			if role != "related" {
				t.Errorf("target entity %s has role %s, want related", k, role)
			}
			related++
		}
	}
	if related < 3 {
		t.Errorf("related targets = %d, entities %v", related, ents)
	}

	e.run(at(16), at(45), nil)
	e.logState("12:45")
	list = e.incidents()
	if len(list) != 1 || list[0].Status != StatusResolved || list[0].ConfirmedAt == nil {
		t.Fatalf("after recovery: %v", describeIncidents(list))
	}
	if len(targetIncidents(list)) != 0 {
		t.Errorf("target incidents: %v", describeIncidents(targetIncidents(list)))
	}
	e.checkTexts(list[0])
}

// Scenario 4: one resolver fails from 70 % of the nodes across many networks.
func TestScenarioResolverOutage(t *testing.T) {
	from, to := at(5), at(15)
	var failing []*scenario.Node
	var quad9 *scenario.Target
	e := newEnv(t, envOptions{denseTo: at(50), effects: func(w *scenario.World) []scenario.Effect {
		failing = w.PickNodes(0.7, 8)
		quad9 = w.Target("quad9-dns")
		return []scenario.Effect{{Selector: scenario.Selector{Nodes: w.NodeIDs(failing), Targets: []uuid.UUID{quad9.ID}, From: from, To: to},
			FailProbability: 1, ErrorClass: "dns_timeout"}}
	}})
	e.rebuild()

	status := map[string]time.Time{} // first time each status was seen
	var detected time.Time
	e.run(t0, at(45), func(now time.Time) {
		list := e.incidents()
		if len(list) > 1 {
			t.Fatalf("%s: more than one incident: %v", now.Format("15:04"), describeIncidents(list))
		}
		if len(list) == 1 {
			if _, ok := status[list[0].Status]; !ok {
				status[list[0].Status] = now
				t.Logf("%s %s", now.Format("15:04"), describeIncidents(list)[0])
			}
			if detected.IsZero() {
				detected = now
			}
		}
	})
	e.logState("12:45")

	list := e.incidents()
	if len(list) != 1 {
		t.Fatalf("incidents: %v", describeIncidents(list))
	}
	inc := list[0]
	cfg := e.eng.Config()
	if got, want := steps(e.timeline(inc.ID)), "detected>suspected, status_change>confirmed, recovery_started>monitoring, resolved>resolved"; got != want {
		t.Errorf("lifecycle = %s, want %s", got, want)
	}
	if inc.Status != StatusResolved || inc.ConfirmedAt == nil || inc.ResolvedAt == nil || inc.RecoveringSince == nil {
		t.Fatalf("final state: %s", describeIncidents(list)[0])
	}
	if d := inc.ConfirmedAt.Sub(inc.DetectedAt); d < cfg.ConfirmMinDuration || d > cfg.ConfirmMinDuration+time.Minute {
		t.Errorf("confirmed %s after detection, want the minimum duration %s", d, cfg.ConfirmMinDuration)
	}
	if !status[StatusSuspected].Equal(detected) || status[StatusConfirmed].IsZero() || status[StatusMonitoring].IsZero() {
		t.Errorf("statuses seen: %v", status)
	}
	if d := inc.ResolvedAt.Sub(*inc.RecoveringSince); d < cfg.RecoveryWindow || d > cfg.RecoveryWindow+time.Minute {
		t.Errorf("resolved %s after recovery started, want %s", d, cfg.RecoveryWindow)
	}
	if !inc.StartedAt.Equal(from) {
		t.Errorf("started_at = %s, want the onset %s", inc.StartedAt, from)
	}
	if inc.Category != CategoryDNSResolverOutage || inc.CorrelationKey != "target:"+quad9.ID.String() || inc.Impact != anomaly.ImpactOutage ||
		inc.Visibility != "public" || anomaly.SeverityRank(inc.Severity) < anomaly.SeverityRank(anomaly.SeverityMajor) {
		t.Errorf("incident: %s", describeIncidents(list)[0])
	}
	asns := scenario.ASNs(failing)
	if inc.NodesAffected != len(failing) || inc.NodesObserving != 40 || inc.ASNsAffected != len(asns) || len(inc.AffectedASNs) != len(asns) {
		t.Errorf("coverage: %d of %d nodes, %d networks (%v), want %d of 40 in %d", inc.NodesAffected, inc.NodesObserving,
			inc.ASNsAffected, inc.AffectedASNs, len(failing), len(asns))
	}
	if len(inc.AffectedTargets) != 1 || inc.AffectedTargets[0] != quad9.ID || len(inc.AffectedProviders) != 1 || inc.AffectedProviders[0] != "quad9" {
		t.Errorf("affected: %v %v", inc.AffectedTargets, inc.AffectedProviders)
	}

	// Per minute every node measures the resolver once over IPv4 and, if it
	// has IPv6, once more. The failure lasts ten minutes.
	var perMinute, failedPerMinute int
	isFailing := map[uuid.UUID]bool{}
	for _, n := range failing {
		isFailing[n.ID] = true
	}
	for _, n := range e.world.AllNodes() {
		rows := 1
		if n.HasIPv6 {
			rows = 2
		}
		perMinute += rows
		if isFailing[n.ID] {
			failedPerMinute += rows
		}
	}
	total, failed := 10*perMinute, 10*failedPerMinute
	as := e.anomalies("scope_type = 'target'")
	if len(as) != 1 || as[0].Details.Cumulative == nil {
		t.Fatalf("target anomalies: %v", describeAnomalies(as))
	}
	cum := as[0].Details.Cumulative
	// Noise can add a failure or two on the healthy nodes.
	if int(cum.Total) != total || int(cum.Failed) < failed || int(cum.Failed) > failed+5 {
		t.Errorf("cumulative %d failed of %d, want %d (+ noise) of %d", cum.Failed, cum.Total, failed, total)
	}
	want := fmt.Sprintf("DNS queries to Quad9 failed for %s of %d measurements between 12:05 and 12:15 UTC. At the peak, %d of 40 nodes in %d networks saw failures.",
		share(cum.Failed, cum.Total), total, len(failing), len(asns))
	if len(inc.Analysis.Observations) == 0 || inc.Analysis.Observations[0] != want {
		t.Errorf("observation:\n got %q\nwant %q", inc.Analysis.Observations, want)
	}
	if !hasText(inc.Analysis.Observations, "DNS timeouts") {
		t.Errorf("observations do not name the failure type: %v", inc.Analysis.Observations)
	}
	if !hasText(inc.Analysis.Hypotheses, "which suggests") || inc.Analysis.ConfirmedCause != nil {
		t.Errorf("hypotheses %v confirmed cause %v", inc.Analysis.Hypotheses, inc.Analysis.ConfirmedCause)
	}
	if len(inc.Analysis.Explanation) < 4 || inc.Analysis.Rule != RuleTarget || inc.Analysis.CategoryRule != "target_category" {
		t.Errorf("explanation %v rule %s category rule %s", inc.Analysis.Explanation, inc.Analysis.Rule, inc.Analysis.CategoryRule)
	}
	if !strings.HasPrefix(inc.Summary, want) || !strings.Contains(inc.Summary, "Resolved at") {
		t.Errorf("summary = %q", inc.Summary)
	}

	ev := e.evidence(inc.ID)
	var anomalyRows, hypothesisRows int
	for _, it := range ev {
		switch {
		case it.Kind == "anomaly" && it.Classification == "observation" && it.HasAnomaly:
			anomalyRows++
			if it.Summary != want {
				t.Errorf("evidence summary = %q", it.Summary)
			}
		case it.Kind == "measurement_summary" && it.Classification == "hypothesis":
			hypothesisRows++
		default:
			t.Errorf("unexpected evidence %+v", it)
		}
	}
	if anomalyRows != 1 || hypothesisRows == 0 {
		t.Errorf("evidence: %+v", ev)
	}
	ents := e.entities(inc.ID)
	if ents["target:"+quad9.ID.String()] != "affected" || ents["provider:quad9"] != "affected" {
		t.Errorf("entities: %v", ents)
	}
	if got := strings.Join(e.events.subjects(inc.PublicID), ","); !strings.HasPrefix(got, "created,") || !strings.HasSuffix(got, ",resolved") ||
		strings.Count(got, "created") != 1 || strings.Count(got, "resolved") != 1 {
		t.Errorf("published: %s", got)
	}
	if e.total.Created != 1 || e.total.Resolved != 1 || e.total.Reopened != 0 || e.total.FalsePositives != 0 {
		t.Errorf("pass totals: %+v", e.total)
	}
	if linked := e.anomalies("incident_id = '" + inc.ID.String() + "'"); len(linked) != 1 {
		t.Errorf("linked anomalies: %v", describeAnomalies(linked))
	}
	snaps := e.snapshots(inc.ID)
	if len(snaps) < 4 || snaps[0] != StatusSuspected || snaps[len(snaps)-1] != StatusResolved {
		t.Errorf("snapshots: %v", snaps)
	}
	e.checkTexts(inc)
}
