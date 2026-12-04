package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/protocol"
)

func TestSimulatePlan(t *testing.T) {
	in := makeWorld(t, standardWorld)
	udp := *planByName(t, in.Plans, "Public resolvers, DNS over UDP")

	// The draft is not active yet: take it out, plan the rest.
	var others []MeasurementPlan
	for _, pl := range in.Plans {
		if pl.ID != udp.ID {
			others = append(others, pl)
		}
	}
	base := in
	base.Plans = others
	base.Current = withIDs(Plan(base).Assignments)

	draft := udp
	draft.Status = "draft"
	sim := SimulatePlan(base, draft)

	// The real run after activation.
	real := base
	real.Plans = append(slices.Clone(others), udp)
	out := Plan(real)
	var n int
	var rpm float64
	var bytes int64
	nodes, targets := map[string]bool{}, map[string]bool{}
	perTarget := map[string]float64{}
	for _, a := range out.Assignments {
		if a.PlanID != udp.ID {
			continue
		}
		c := EstimateCost(a.MeasurementType, a.Params)
		n++
		rpm += c.PerMinute(a.IntervalSec)
		bytes += c.PerDay(a.IntervalSec)
		nodes[a.NodeID], targets[a.TargetID] = true, true
		perTarget[a.TargetID] += c.PerMinute(a.IntervalSec)
	}
	maxPer := 0.0
	for _, v := range perTarget {
		maxPer = max(maxPer, v)
	}
	if n == 0 || sim.Assignments != n || sim.Nodes != len(nodes) || sim.Targets != len(targets) ||
		sim.RequestsPerMin != round3(rpm) || sim.EstimatedBytesDay != bytes || sim.PerTargetMaxRequestsPerMin != round3(maxPer) {
		t.Fatalf("simulation %+v differs from the real run: %d assignments, %d nodes, %d targets, %.3f rpm, %d bytes, %.3f per target",
			sim, n, len(nodes), len(targets), rpm, bytes, maxPer)
	}
	if len(sim.Sample) != simulationSample {
		t.Fatalf("sample has %d rows", len(sim.Sample))
	}
	for _, s := range sim.Sample {
		if s.Plan.ID != udp.ID || s.Target.Name == "" || s.Target.Host == "" || len(s.Reasons) == 0 || s.MeasurementType != protocol.TypeDNS || s.LastResult != nil {
			t.Fatalf("bad sample row: %+v", s)
		}
	}
	if !slices.ContainsFunc(sim.Warnings, func(w string) bool { return strings.Contains(w, "The plan is draft") }) {
		t.Fatalf("missing draft warning: %v", sim.Warnings)
	}
	raw, _ := json.Marshal(sim)
	for _, key := range []string{`"targets"`, `"nodes"`, `"assignments"`, `"requests_per_min"`, `"estimated_bytes_day"`,
		`"per_target_max_requests_per_min"`, `"targets_over_budget"`, `"nodes_over_budget"`, `"sample"`, `"warnings"`, `"distance_km"`, `"last_result"`, `"success_rate_1h"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("simulation JSON lacks %s", key)
		}
	}

	t.Run("an edit of an existing plan replaces it", func(t *testing.T) {
		edited := udp
		edited.NodesPerTarget = 3
		sim := SimulatePlan(real, edited)
		if sim.Assignments != 3*len(targets) {
			t.Fatalf("want 3 observers for each of %d targets, got %d assignments", len(targets), sim.Assignments)
		}
	})
	t.Run("a plan that asks for more than the targets allow", func(t *testing.T) {
		// 60 observers pinging every 30 s ask for 120 requests per minute
		// from targets that allow 60 or 30.
		greedy := *planByName(t, in.Plans, "Reference ping")
		greedy.ID, greedy.Name = "", "Greedy"
		greedy.IntervalSec, greedy.NodesPerTarget = 30, 60
		sim := SimulatePlan(base, greedy)
		if len(sim.TargetsOverBudget) == 0 {
			t.Fatalf("expected targets over budget: %+v", sim)
		}
		for _, tb := range sim.TargetsOverBudget {
			if tb.RequestedPerMin <= tb.BudgetPerMin || tb.Name == "" {
				t.Fatalf("bad over-budget row: %+v", tb)
			}
		}
		if !slices.ContainsFunc(sim.Warnings, func(w string) bool { return strings.Contains(w, "target budget") }) {
			t.Fatalf("missing budget warning: %v", sim.Warnings)
		}
		if sim.PerTargetMaxRequestsPerMin > 60 {
			t.Fatalf("the simulation exceeds a target budget: %.2f", sim.PerTargetMaxRequestsPerMin)
		}
	})
	t.Run("nodes over budget", func(t *testing.T) {
		tight := base
		tight.Nodes = slices.Clone(base.Nodes)
		for i := range tight.Nodes {
			tight.Nodes[i].Budget = Budget{MaxAssignments: 3, MaxRequestsPerMin: 60, MaxBytesPerDay: 1 << 30}
		}
		tight.Current = nil
		sim := SimulatePlan(tight, draft)
		if len(sim.NodesOverBudget) == 0 || !strings.Contains(sim.NodesOverBudget[0].Reason, "assignments") {
			t.Fatalf("expected nodes over budget: %+v", sim.NodesOverBudget)
		}
	})
	t.Run("a plan that selects nothing", func(t *testing.T) {
		empty := udp
		empty.ID, empty.Name = "", "Nothing"
		empty.TargetSelector = TargetSelector{Categories: []string{"ixp"}}
		sim := SimulatePlan(base, empty)
		if sim.Assignments != 0 || len(sim.Warnings) == 0 || !strings.Contains(sim.Warnings[0], "selects no approved target") {
			t.Fatalf("simulation: %+v", sim)
		}
	})
	t.Run("a plan the planner refuses", func(t *testing.T) {
		bad := udp
		bad.ID, bad.Name, bad.MeasurementType = "", "Throughput everywhere", protocol.TypeThroughput
		sim := SimulatePlan(base, bad)
		if sim.Assignments != 0 || len(sim.Warnings) != 1 || !strings.Contains(sim.Warnings[0], "throughput measurements are switched off") {
			t.Fatalf("simulation: %+v", sim)
		}
	})
	t.Run("emergency stop is named", func(t *testing.T) {
		stopped := base
		stopped.Settings.EmergencyStop = true
		sim := SimulatePlan(stopped, draft)
		if sim.Assignments != n || !strings.Contains(sim.Warnings[0], "Emergency stop") {
			t.Fatalf("simulation under emergency stop: %d assignments, %v", sim.Assignments, sim.Warnings)
		}
	})
}

func TestExplainNegativeCases(t *testing.T) {
	in := makeWorld(t, worldSpec{Nodes: 60, Countries: 20, ASNs: 4, Targets: 0, Seed: 9, AllCapable: true})
	resolver := Target{
		ID: fakeID("0b0b", 1), Name: "resolver", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4, Scope: "global", Anycast: true,
		Protocols: []string{"dns", "ping"}, Ports: []int{53}, Priority: 80, MaxRequestsPerMin: 60, MaxNodes: 40, MinNodes: 1,
		Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	far := Target{
		ID: fakeID("0b0b", 2), Name: "cloud in Sydney", Category: "cloud", Host: "svc.example.net", Scope: "regional",
		Country: "AU", Continent: "OC", Lat: -33.9, Lon: 151.2, HasLocation: true, Protocols: []string{"http"}, Ports: []int{443},
		Priority: 50, MaxRequestsPerMin: 10, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	tiny := resolver
	tiny.ID, tiny.Name, tiny.Host, tiny.MaxNodes = fakeID("0b0b", 3), "tiny", "192.0.2.3", 2
	disabled := resolver
	disabled.ID, disabled.Host, disabled.Enabled = fakeID("0b0b", 4), "192.0.2.4", false
	pending := resolver
	pending.ID, pending.Host, pending.Status = fakeID("0b0b", 5), "192.0.2.5", "pending_review"
	failing := resolver
	failing.ID, failing.Host, failing.ValidationStatus = fakeID("0b0b", 6), "192.0.2.6", "failing"
	ixp := resolver
	ixp.ID, ixp.Host, ixp.Category, ixp.Protocols = fakeID("0b0b", 7), "192.0.2.7", "ixp", []string{"quic"}
	in.Targets = []Target{resolver, far, tiny, disabled, pending, failing, ixp}
	out := Plan(in)
	in.Current = withIDs(out.Assignments)

	assigned := map[string]bool{}
	for _, a := range out.Assignments {
		assigned[a.NodeID+a.TargetID] = true
	}
	// A node that does not measure the resolver although it could.
	var spare *Node
	for i := range in.Nodes {
		if !assigned[in.Nodes[i].ID+resolver.ID] {
			spare = &in.Nodes[i]
			break
		}
	}
	if spare == nil {
		t.Fatal("every node measures the resolver")
	}
	verdictOf := func(ex Explanation, plan string) PlanVerdict {
		for _, v := range ex.Verdicts {
			if v.PlanName == plan {
				return v
			}
		}
		t.Fatalf("no verdict for plan %q in %+v", plan, ex.Verdicts)
		return PlanVerdict{}
	}

	t.Run("positive", func(t *testing.T) {
		a := out.Assignments[0]
		ex := ExplainPair(in, a.NodeID, a.TargetID)
		if !ex.Assigned || len(ex.Assignments) == 0 || !strings.HasPrefix(ex.Summary, "The node measures the target with") {
			t.Fatalf("explain: %+v", ex)
		}
		v := ex.Verdicts[0]
		if !slices.ContainsFunc(ex.Verdicts, func(v PlanVerdict) bool {
			return v.Assigned && v.Code == VerdictAssigned && strings.HasPrefix(v.Text, "Assigned: ")
		}) {
			t.Fatalf("no assigned verdict: %+v", v)
		}
	})
	t.Run("same network", func(t *testing.T) {
		// Four networks, twelve observers wanted: the spare node loses to a
		// node of its own network or to a better placed one.
		ex := ExplainPair(in, spare.ID, resolver.ID)
		v := verdictOf(ex, "Public resolvers, DNS over UDP")
		if ex.Assigned || (v.Code != VerdictSameNetwork && v.Code != VerdictBetterPerspectives) {
			t.Fatalf("explain: %+v", v)
		}
		found := false
		for i := range in.Nodes {
			if assigned[in.Nodes[i].ID+resolver.ID] {
				continue
			}
			v := verdictOf(ExplainPair(in, in.Nodes[i].ID, resolver.ID), "Public resolvers, DNS over UDP")
			if v.Code == VerdictSameNetwork {
				found = true
				want := fmt.Sprintf("Another node in AS%d already observes this target. Several nodes in one network count as one perspective", in.Nodes[i].ASN)
				if !strings.HasPrefix(v.Text, want) {
					t.Fatalf("text %q does not start with %q", v.Text, want)
				}
				break
			}
		}
		if !found {
			t.Fatal("no node is refused for sharing a network, although only four networks exist")
		}
	})
	t.Run("too far", func(t *testing.T) {
		var european *Node
		for i := range in.Nodes {
			if in.Nodes[i].Continent == "EU" {
				european = &in.Nodes[i]
				break
			}
		}
		ex := ExplainPair(in, european.ID, far.ID)
		v := verdictOf(ex, "Cloud regions, HTTPS")
		if v.Code != VerdictTooFar || !strings.Contains(v.Text, "km from the target, the plan allows 3000 km") {
			t.Fatalf("explain: %+v", v)
		}
		if ex.Summary != v.Text {
			t.Fatalf("summary %q should be the first deciding verdict", ex.Summary)
		}
	})
	t.Run("target at max_nodes", func(t *testing.T) {
		var outsider *Node
		for i := range in.Nodes {
			if !assigned[in.Nodes[i].ID+tiny.ID] {
				outsider = &in.Nodes[i]
				break
			}
		}
		v := verdictOf(ExplainPair(in, outsider.ID, tiny.ID), "Public resolvers, DNS over UDP")
		if v.Code != VerdictTargetBudget || !strings.Contains(v.Text, "maximum of 2 observing nodes") {
			t.Fatalf("explain: %+v", v)
		}
	})
	t.Run("target states", func(t *testing.T) {
		for id, want := range map[string]string{
			disabled.ID: "The target is disabled.",
			pending.ID:  "The target is not approved (status pending_review).",
			failing.ID:  "The target fails validation and is not measured until that is fixed.",
		} {
			ex := ExplainPair(in, spare.ID, id)
			if ex.Assigned || len(ex.Verdicts) != 1 || ex.Verdicts[0].Code != VerdictTargetNotMeasurable || ex.Summary != want {
				t.Fatalf("explain: %+v", ex)
			}
		}
	})
	t.Run("no plan selects the target", func(t *testing.T) {
		ex := ExplainPair(in, spare.ID, ixp.ID)
		if ex.Assigned || ex.Verdicts[0].Code != VerdictNoPlan || ex.Summary != "No active plan selects this target." {
			t.Fatalf("explain: %+v", ex)
		}
		if !slices.ContainsFunc(ex.Verdicts, func(v PlanVerdict) bool {
			return v.Code == VerdictPlanSkipsTarget && strings.Contains(v.Text, "does not list")
		}) {
			t.Fatalf("plans should say why they skip the target: %+v", ex.Verdicts)
		}
	})
	t.Run("node states and capabilities", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(n *Node)
			code   string
			text   string
		}{
			{"offline", func(n *Node) { n.Status, n.InactiveSince = "offline", testNow.Add(-2*time.Hour) }, VerdictNodeNotEligible, "Node has been offline for longer than the grace period"},
			{"quarantined", func(n *Node) { n.TrustLevel = "quarantined" }, VerdictNodeNotEligible, "Node trust level is quarantined."},
			{"paused", func(n *Node) { n.Paused = true }, VerdictNodeNotEligible, "Node is paused"},
			{"no dns module", func(n *Node) { n.Capabilities.Types = []protocol.MeasurementType{protocol.TypePing} }, VerdictUnsupportedType, "Node does not offer the dns module."},
			{"no udp", func(n *Node) { n.Capabilities.UDP = false }, VerdictUnsupportedType, "Node cannot run dns: UDP is not available."},
			{"operator types", func(n *Node) { n.LocalLimits.AllowedTypes = []protocol.MeasurementType{protocol.TypeHTTP} }, VerdictOperatorDisallows, "The operator of the node does not allow dns measurements."},
			{"operator category", func(n *Node) { n.LocalLimits.DeniedCategories = []string{"dns_resolver"} }, VerdictOperatorDisallows, "The operator of the node denies the target category dns_resolver."},
			{"no ipv4", func(n *Node) { n.HasIPv4 = false }, VerdictNoAddressFamily, "The target needs IPv4 and the node does not have it."},
			{"budget", func(n *Node) { n.Budget = Budget{MaxAssignments: 1, MaxRequestsPerMin: 0.001, MaxBytesPerDay: 10} }, VerdictNodeBudget, "The node has no room left in its "},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cp := in
				cp.Nodes = slices.Clone(in.Nodes)
				cp.Current = nil
				var id string
				for i := range cp.Nodes {
					if cp.Nodes[i].ID == spare.ID {
						tc.mutate(&cp.Nodes[i])
						id = cp.Nodes[i].ID
					}
				}
				ex := ExplainPair(cp, id, resolver.ID)
				if ex.Assigned {
					t.Fatalf("node should not be assigned: %+v", ex)
				}
				var v PlanVerdict
				if len(ex.Verdicts) == 1 {
					v = ex.Verdicts[0]
				} else {
					v = verdictOf(ex, "Public resolvers, DNS over UDP")
				}
				if v.Code != tc.code || !strings.Contains(v.Text, tc.text) {
					t.Fatalf("got %s %q, want %s %q", v.Code, v.Text, tc.code, tc.text)
				}
			})
		}
	})
	t.Run("unknown ids", func(t *testing.T) {
		if ex := ExplainPair(in, "nope", resolver.ID); ex.Verdicts[0].Code != VerdictNodeUnknown {
			t.Fatalf("explain: %+v", ex)
		}
		if ex := ExplainPair(in, spare.ID, "nope"); ex.Verdicts[0].Code != VerdictTargetUnknown {
			t.Fatalf("explain: %+v", ex)
		}
	})
}

func TestPlanDiagnostics(t *testing.T) {
	in := makeWorld(t, worldSpec{Nodes: 120, Countries: 20, ASNs: 40, Targets: 0, Seed: 4, AllCapable: true})
	target := Target{
		ID: fakeID("0b0b", 1), Name: "resolver", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4, Scope: "global", Anycast: true,
		Protocols: []string{"dns", "ping", "traceroute"}, Ports: []int{53}, Priority: 80, MaxRequestsPerMin: 60, MaxNodes: 40, MinNodes: 1,
		Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	in.Targets = []Target{target}
	byID := map[string]*Node{}
	for i := range in.Nodes {
		byID[in.Nodes[i].ID] = &in.Nodes[i]
	}
	req := DiagnosticRequest{IncidentID: fakeID("0e0e", 1), TargetID: target.ID, AffectedCountries: []string{"DE", "FR"}}
	check := func(t *testing.T, dp DiagnosticPlan, wantNodes int) {
		t.Helper()
		if len(dp.Picks) != wantNodes {
			t.Fatalf("want %d nodes, got %d (%s)", wantNodes, len(dp.Picks), dp.Note)
		}
		asns := map[int64]bool{}
		for _, pk := range dp.Picks {
			n := byID[pk.NodeID]
			if asns[n.ASN] {
				t.Fatalf("two diagnostic nodes in AS%d", n.ASN)
			}
			asns[n.ASN] = true
			if inside := n.Country == "DE" || n.Country == "FR"; inside != pk.Inside {
				t.Fatalf("node in %s marked inside=%v", n.Country, pk.Inside)
			}
		}
	}

	t.Run("half inside, half outside, distinct networks", func(t *testing.T) {
		dp := PlanDiagnostics(in, req, protocol.TypeTraceroute, DiagnosticLoad{})
		check(t, dp, DiagnosticDefaultNodes)
		inside := 0
		countries := map[string]bool{}
		for _, pk := range dp.Picks {
			if pk.Inside {
				inside++
			} else {
				countries[byID[pk.NodeID].Country] = true
			}
		}
		if inside != 4 || len(countries) != 4 {
			t.Fatalf("want 4 inside and 4 outside in 4 countries, got %d inside, outside countries %v", inside, countries)
		}
		if dp.Repeat != DiagnosticDefaultRepeat || dp.TimeoutMs != 60000 || string(dp.Params) == "" {
			t.Fatalf("task settings: %+v", dp)
		}
		// Deterministic.
		again := PlanDiagnostics(in, req, protocol.TypeTraceroute, DiagnosticLoad{})
		if !slices.Equal(dp.Picks, again.Picks) {
			t.Fatal("selection is not deterministic")
		}
	})
	t.Run("params and port come from the plan that measures the target", func(t *testing.T) {
		dp := PlanDiagnostics(in, req, protocol.TypeDNS, DiagnosticLoad{})
		check(t, dp, DiagnosticDefaultNodes)
		var q protocol.DNSParams
		if err := json.Unmarshal(dp.Params, &q); err != nil || q.QName == "" || dp.Port != 53 {
			t.Fatalf("dns diagnostic without plan params: %s port %d", dp.Params, dp.Port)
		}
	})
	t.Run("hard caps", func(t *testing.T) {
		big := req
		big.MaxNodes, big.Repeat, big.DurationSec = 500, 99, 99999
		dp := PlanDiagnostics(in, big, protocol.TypePing, DiagnosticLoad{})
		if len(dp.Picks) > DiagnosticMaxNodes || dp.Repeat > DiagnosticMaxRepeat {
			t.Fatalf("caps exceeded: %d nodes, repeat %d", len(dp.Picks), dp.Repeat)
		}
		check(t, dp, DiagnosticMaxNodes)
	})
	t.Run("target reserve lowers repeat, then nodes", func(t *testing.T) {
		cp := in
		cp.Targets = []Target{target}
		// 10 requests/min, 10 % reserve, 10 minutes: 10 runs.
		cp.Targets[0].MaxRequestsPerMin = 10
		dp := PlanDiagnostics(cp, req, protocol.TypeTraceroute, DiagnosticLoad{})
		if dp.Repeat != 1 || len(dp.Picks) != 8 {
			t.Fatalf("want 8 nodes with 1 run each, got %d nodes, repeat %d", len(dp.Picks), dp.Repeat)
		}
		// 4 runs are queued already: 6 are left.
		dp = PlanDiagnostics(cp, req, protocol.TypeTraceroute, DiagnosticLoad{OpenTargetRuns: 4})
		if dp.Repeat != 1 || len(dp.Picks) != 6 {
			t.Fatalf("want 6 nodes, got %d, repeat %d", len(dp.Picks), dp.Repeat)
		}
		dp = PlanDiagnostics(cp, req, protocol.TypeTraceroute, DiagnosticLoad{OpenTargetRuns: 10})
		if len(dp.Picks) != 0 || !strings.Contains(dp.Note, "diagnostic reserve") {
			t.Fatalf("want no room, got %+v", dp)
		}
	})
	t.Run("busy and untrusted nodes are left out", func(t *testing.T) {
		cp := in
		cp.Nodes = slices.Clone(in.Nodes)
		busy := map[string]int{}
		for i := range cp.Nodes {
			switch i % 3 {
			case 0:
				busy[cp.Nodes[i].ID] = DiagnosticMaxOpenJobsPerNode
			case 1:
				cp.Nodes[i].TrustLevel = "pending"
			}
		}
		dp := PlanDiagnostics(cp, req, protocol.TypePing, DiagnosticLoad{OpenJobsPerNode: busy})
		if len(dp.Picks) == 0 {
			t.Fatal(dp.Note)
		}
		for _, pk := range dp.Picks {
			n := byID[pk.NodeID]
			idx := slices.IndexFunc(cp.Nodes, func(x Node) bool { return x.ID == n.ID })
			if idx%3 != 2 {
				t.Fatalf("node %d is busy or pending and was picked", idx)
			}
		}
	})
	t.Run("without an affected area all nodes count as outside", func(t *testing.T) {
		plain := req
		plain.AffectedCountries = nil
		dp := PlanDiagnostics(in, plain, protocol.TypePing, DiagnosticLoad{})
		if len(dp.Picks) != DiagnosticDefaultNodes || slices.ContainsFunc(dp.Picks, func(p DiagnosticPick) bool { return p.Inside }) {
			t.Fatalf("picks: %+v", dp.Picks)
		}
	})
	t.Run("types the target does not offer", func(t *testing.T) {
		for typ, want := range map[protocol.MeasurementType]string{
			protocol.TypeHTTP:       "The target does not offer http.",
			protocol.TypeThroughput: "The target does not offer throughput.",
		} {
			if dp := PlanDiagnostics(in, req, typ, DiagnosticLoad{}); len(dp.Picks) != 0 || dp.Note != want {
				t.Fatalf("%s: %+v", typ, dp)
			}
		}
	})
}

func TestRequestDiagnostics(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 80, Countries: 20, ASNs: 30, Targets: 40, Seed: 17, AllCapable: true})
	ctx := context.Background()
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	var target string
	if err := w.pool.QueryRow(ctx, `SELECT id::text FROM targets WHERE category = 'dns_resolver' AND ip_version = 4 ORDER BY id LIMIT 1`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	incident := newID()
	versions := w.planVersions(t)
	req := DiagnosticRequest{IncidentID: incident, TargetID: target, AffectedCountries: []string{"DE", "FR", "GB"}}

	res, err := w.svc.RequestDiagnostics(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// The resolver offers dns, ping and traceroute: three campaigns.
	if len(res.Campaigns) != 3 || res.JobsCreated == 0 {
		t.Fatalf("result: %+v", res)
	}
	for _, c := range res.Campaigns {
		if !c.Created || c.Jobs == 0 || c.Jobs > DiagnosticMaxNodes || c.NodesInside+c.NodesOutside != c.Jobs || c.NodesInside == 0 || c.NodesOutside == 0 {
			t.Fatalf("campaign: %+v", c)
		}
		if got := w.count(t, `SELECT count(*) FROM (SELECT n.asn FROM measurement_jobs j JOIN nodes n ON n.id = j.node_id WHERE j.campaign_id = $1::uuid GROUP BY n.asn HAVING count(*) > 1) x`, c.ID); got != 0 {
			t.Fatalf("campaign %s has two nodes in one network", c.MeasurementType)
		}
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_jobs WHERE status = 'queued' AND target_id = $1::uuid AND not_after = $2 AND priority = 80 AND idempotency_key LIKE 'diag:%'`,
		target, w.clock.Now().Add(DiagnosticDefaultDuration*time.Second)); got != res.JobsCreated {
		t.Fatalf("%d job rows, result says %d", got, res.JobsCreated)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_jobs WHERE measurement_type = 'dns' AND port = 53 AND params ? 'qname'`); got == 0 {
		t.Fatal("dns jobs lack port or params")
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_campaigns WHERE incident_id = $1::uuid AND kind = 'diagnostic' AND status = 'running' AND max_jobs > 0`, incident); got != 3 {
		t.Fatalf("%d campaign rows", got)
	}
	// The target's diagnostic reserve is respected: 60/min * 10 % * 10 min.
	if got := w.count(t, `SELECT coalesce(sum(repeat), 0) FROM measurement_jobs WHERE target_id = $1::uuid`, target); got > 60 {
		t.Fatalf("%d runs queued against the target, the reserve allows 60", got)
	}
	if got := w.count(t, `SELECT coalesce(max(c), 0) FROM (SELECT count(*) AS c FROM measurement_jobs GROUP BY node_id) x`); got > DiagnosticMaxOpenJobsPerNode {
		t.Fatalf("a node holds %d open jobs", got)
	}
	// Exactly the nodes with a job got a new plan version.
	bumped := changedNodes(versions, w.planVersions(t))
	var withJobs []string
	rows, err := w.pool.Query(ctx, `SELECT DISTINCT node_id::text FROM measurement_jobs ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		withJobs = append(withJobs, id)
	}
	rows.Close()
	if !slices.Equal(bumped, withJobs) {
		t.Fatalf("plan versions bumped for %d nodes, %d nodes have jobs", len(bumped), len(withJobs))
	}

	// Idempotent: the same request again adds nothing.
	again, err := w.svc.RequestDiagnostics(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if again.JobsCreated != 0 || len(again.Campaigns) != 3 {
		t.Fatalf("second request: %+v", again)
	}
	for i, c := range again.Campaigns {
		if c.Created || c.ID != res.Campaigns[i].ID || c.Jobs != res.Campaigns[i].Jobs {
			t.Fatalf("second request returned a different campaign: %+v", c)
		}
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_jobs`); got != res.JobsCreated {
		t.Fatalf("second request added jobs: %d", got)
	}

	// Another incident on the same target shares the target's reserve.
	other, err := w.svc.RequestDiagnostics(ctx, DiagnosticRequest{IncidentID: newID(), TargetID: target})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT coalesce(sum(repeat), 0) FROM measurement_jobs WHERE target_id = $1::uuid`, target); got > 60 {
		t.Fatalf("%d runs queued against the target after a second incident (%+v)", got, other)
	}

	// Time passes: jobs and campaigns expire, and the incident may ask again.
	w.exec(t, `UPDATE measurement_jobs SET status = 'completed' WHERE id = (SELECT id FROM measurement_jobs WHERE campaign_id = $1::uuid ORDER BY id LIMIT 1)`, res.Campaigns[0].ID)
	w.clock.Advance(11 * time.Minute)
	if err := w.svc.Housekeeping(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_jobs WHERE status IN ('queued', 'leased')`); got != 0 {
		t.Fatalf("%d jobs still open after their time", got)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_campaigns WHERE id = $1::uuid AND status = 'completed'`, res.Campaigns[0].ID); got != 1 {
		t.Fatal("a campaign with a completed job must end as completed")
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_campaigns WHERE incident_id = $1::uuid AND status = 'expired'`, incident); got != 2 {
		t.Fatalf("%d expired campaigns, want 2", got)
	}
	for round := 2; round <= DiagnosticMaxCampaigns+1; round++ {
		r, err := w.svc.RequestDiagnostics(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if round <= DiagnosticMaxCampaigns && r.JobsCreated == 0 {
			t.Fatalf("round %d: a new campaign should start after the old one ended: %+v", round, r)
		}
		if round > DiagnosticMaxCampaigns && (r.JobsCreated != 0 || len(r.Notes) != 3 || !strings.Contains(r.Notes[0], "which is the limit")) {
			t.Fatalf("round %d: the cap of campaigns per incident and target must hold: %+v", round, r)
		}
		w.clock.Advance(11 * time.Minute)
		if err := w.svc.Housekeeping(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Refusals.
	if _, err := w.svc.RequestDiagnostics(ctx, DiagnosticRequest{IncidentID: "x", TargetID: target}); !errors.Is(err, ErrInvalidDiagnosticRequest) {
		t.Fatalf("bad incident id: %v", err)
	}
	if _, err := w.svc.RequestDiagnostics(ctx, DiagnosticRequest{IncidentID: newID(), TargetID: newID()}); !errors.Is(err, ErrInvalidDiagnosticRequest) {
		t.Fatalf("unknown target: %v", err)
	}
	w.exec(t, `UPDATE targets SET enabled = false WHERE id = $1::uuid`, target)
	if _, err := w.svc.RequestDiagnostics(ctx, DiagnosticRequest{IncidentID: newID(), TargetID: target}); !errors.Is(err, ErrTargetNotMeasurable) {
		t.Fatalf("disabled target: %v", err)
	}
	w.exec(t, `UPDATE targets SET enabled = true WHERE id = $1::uuid`, target)
	w.setting(t, SettingEmergencyStop, true)
	jobs := w.count(t, `SELECT count(*) FROM measurement_jobs`)
	stopped, err := w.svc.RequestDiagnostics(ctx, DiagnosticRequest{IncidentID: newID(), TargetID: target})
	if err != nil || stopped.JobsCreated != 0 || len(stopped.Notes) != 1 || w.count(t, `SELECT count(*) FROM measurement_jobs`) != jobs {
		t.Fatalf("emergency stop must refuse diagnostics: %+v, %v", stopped, err)
	}
}

func TestLatencySignalFromClickHouse(t *testing.T) {
	ch := testdb.ClickHouse(t)
	ctx := context.Background()
	target := newID()
	// 30 ping results from AS64500 around 12 ms, 5 from AS64501 (too few).
	for _, row := range []struct {
		asn, n int
		base   float64
	}{{64500, 30, 10}, {64501, 5, 80}} {
		if err := ch.Exec(ctx, fmt.Sprintf(`
INSERT INTO measurements (result_id, node_id, target_id, type, started_at, success, ip_version, node_country, node_asn, latency_ms)
SELECT generateUUIDv4(), generateUUIDv4(), toUUID('%s'), 'ping', now(), 1, 4, 'DE', %d, %f + number %% 5 FROM numbers(%d)`,
			target, row.asn, row.base, row.n)); err != nil {
			t.Fatal(err)
		}
	}
	lat, err := loadLatency(ctx, ch)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := lat[LatencyKey{ASN: 64500, TargetID: target}]
	if !ok || got < 10 || got > 14 {
		t.Fatalf("median latency of AS64500: %v (present %v), all: %v", got, ok, lat)
	}
	if _, ok := lat[LatencyKey{ASN: 64501, TargetID: target}]; ok {
		t.Fatal("a pair with too few samples must not be used")
	}
}
