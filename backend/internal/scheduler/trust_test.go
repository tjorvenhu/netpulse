package scheduler

import (
	"context"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// From the database: a pending node with a recent heartbeat gets reference
// work only, and loses it once it has been silent beyond the grace period.
func TestPendingNodeFromTheDatabase(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 12, Countries: 3, ASNs: 6, Targets: 20, Seed: 11})
	ctx := context.Background()
	node := w.in.Nodes[0].ID
	w.exec(t, `UPDATE nodes SET status = 'pending', trust_level = 'pending', last_heartbeat_at = $2 WHERE id = $1`, node, testNow.Add(-time.Minute))
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	const sql = `SELECT count(*) FROM measurement_assignments a JOIN targets t ON t.id = a.target_id
		WHERE a.node_id = $1 AND a.active AND ($2 OR NOT (a.bucket = 'global_reference' OR t.category IN ('reference', 'anchor')))`
	if n := w.count(t, sql, node, true); n == 0 {
		t.Fatal("a pending node with a fresh heartbeat got no reference work")
	}
	if n := w.count(t, sql, node, false); n != 0 {
		t.Fatalf("a pending node got %d assignments outside reference work", n)
	}
	w.exec(t, `UPDATE nodes SET last_heartbeat_at = $2 WHERE id = $1`, node, testNow.Add(-2*time.Hour))
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	if n := w.count(t, sql, node, true); n != 0 {
		t.Fatalf("a silent pending node kept %d assignments", n)
	}
}

func TestTrustAllows(t *testing.T) {
	regional := &MeasurementPlan{Bucket: BucketRegional}
	pendingPlan := &MeasurementPlan{Bucket: BucketRegional, NodeSelector: NodeSelector{MinTrust: "pending"}}
	trustedPlan := &MeasurementPlan{Bucket: BucketRegional, NodeSelector: NodeSelector{MinTrust: "trusted"}}
	reference := &MeasurementPlan{Bucket: BucketGlobalReference, NodeSelector: NodeSelector{MinTrust: "trusted"}}
	cases := []struct {
		level     string
		plan      *MeasurementPlan
		refTarget bool
		ok        bool
	}{
		{"trusted", regional, false, true},
		{"trusted", trustedPlan, false, true},
		{"reduced", regional, false, true},
		{"reduced", trustedPlan, false, false},
		{"reduced", reference, false, true},
		{"pending", regional, false, false},
		{"pending", pendingPlan, false, true},
		{"pending", trustedPlan, false, false},
		{"pending", reference, false, true},
		{"pending", trustedPlan, true, true},
		{"quarantined", regional, false, false},
		{"quarantined", pendingPlan, false, false},
		{"quarantined", reference, false, true},
		{"quarantined", regional, true, true},
		{"revoked", reference, true, false},
	}
	for _, c := range cases {
		n := &Node{TrustLevel: c.level}
		if got := trustAllows(n, c.plan, c.refTarget); got.ok() != c.ok {
			t.Errorf("%s, bucket %s, min_trust %q, reference target %v: ok = %v (%s)", c.level, c.plan.Bucket, c.plan.NodeSelector.MinTrust,
				c.refTarget, got.ok(), got.text)
		}
	}
}

func TestPendingAndQuarantinedAvailability(t *testing.T) {
	grace := 30 * time.Minute
	cases := []struct {
		name      string
		status    string
		heartbeat time.Duration // before testNow, -1: never
		want      availability
	}{
		{"pending with a fresh heartbeat", "pending", time.Minute, availActive},
		{"quarantined with a fresh heartbeat", "quarantined", time.Minute, availActive},
		{"pending before the first heartbeat", "pending", -1, availGone},
		{"silent quarantined node keeps its work", "quarantined", 10 * time.Minute, availKeep},
		{"pending node silent beyond the grace period", "pending", time.Hour, availGone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := &Node{Status: c.status, TrustLevel: c.status, Health: "ok"}
			if c.heartbeat >= 0 {
				n.LastHeartbeat = testNow.Add(-c.heartbeat)
			}
			if got, v := nodeAvailability(n, testNow, grace); got != c.want {
				t.Fatalf("availability %d (%s), want %d", got, v.text, c.want)
			}
		})
	}
}

// A pending node measures reference work and plans that name pending; a
// quarantined node reference work only (docs/trust.md).
func TestPlanForPendingAndQuarantinedNodes(t *testing.T) {
	plans := catalogPlans(t)
	resolver := Target{
		ID: fakeID("0b0b", 1), Name: "resolver", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4,
		Scope: "global", Anycast: true, Protocols: []string{"dns", "ping"}, Ports: []int{53},
		Priority: 80, MaxRequestsPerMin: 60, MaxNodes: 40, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	cloud := Target{
		ID: fakeID("0b0b", 2), Name: "cloud", Category: "cloud", Host: "svc.example.net", Scope: "regional",
		Country: "DE", Continent: "EU", Lat: 50.1, Lon: 8.7, HasLocation: true,
		Protocols: []string{"http", "tcp"}, Ports: []int{443},
		Priority: 60, MaxRequestsPerMin: 10, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	anchor := Target{
		ID: fakeID("0b0b", 3), Name: "anchor", Category: "anchor", Host: "anchor.example.net", Scope: "global",
		IsAnchor: true, Protocols: []string{"ping"}, Ports: []int{443},
		Priority: 50, MaxRequestsPerMin: 30, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	node := func(status, level string) Node {
		n := makeNode(1, places[0], 64500, rand.New(rand.NewSource(7)), worldSpec{AllCapable: true})
		n.Status, n.TrustLevel, n.LastHeartbeat = status, level, testNow.Add(-time.Minute)
		return n
	}
	byPlan := func(out Output) map[string][]string {
		got := map[string][]string{}
		for _, a := range out.Assignments {
			got[a.TargetID] = append(got[a.TargetID], a.PlanID)
		}
		return got
	}
	cloudHTTPS := planByName(t, plans, "Cloud regions, HTTPS").ID
	anchors := planByName(t, plans, "Anchors, node to node ping").ID
	cases := []struct {
		name       string
		node       Node
		mutate     func(in *Input)
		wantCloud  bool
		wantAnchor bool
	}{
		{"trusted node", node("online", "trusted"), nil, true, true},
		{"pending node", node("pending", "pending"), nil, false, true},
		{"pending node and a plan for pending nodes", node("pending", "pending"), func(in *Input) {
			planByName(t, in.Plans, "Cloud regions, HTTPS").NodeSelector.MinTrust = "pending"
		}, true, true},
		{"quarantined node", node("quarantined", "quarantined"), func(in *Input) {
			planByName(t, in.Plans, "Cloud regions, HTTPS").NodeSelector.MinTrust = "pending"
		}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := Input{Now: testNow, Settings: DefaultSettings(), Targets: []Target{resolver, cloud, anchor}, Plans: slices.Clone(plans),
				Nodes: []Node{c.node}}
			if c.mutate != nil {
				c.mutate(&in)
			}
			out := Plan(in)
			checkInvariants(t, &in, &out)
			got := byPlan(out)
			if len(got[resolver.ID]) == 0 {
				t.Errorf("no reference work on the resolver: %v", got)
			}
			if has := slices.Contains(got[cloud.ID], cloudHTTPS); has != c.wantCloud {
				t.Errorf("cloud plan assigned: %v, want %v (%v)", has, c.wantCloud, got)
			}
			if has := slices.Contains(got[anchor.ID], anchors); has != c.wantAnchor {
				t.Errorf("anchor plan assigned: %v, want %v (%v)", has, c.wantAnchor, got)
			}
			for _, a := range out.Assignments {
				if c.node.TrustLevel == "quarantined" && a.Bucket != BucketGlobalReference && a.TargetID != anchor.ID {
					t.Errorf("a quarantined node got non-reference work: %s %s in %s", a.MeasurementType, a.TargetID, a.Bucket)
				}
			}
			if c.node.TrustLevel == "pending" || c.node.TrustLevel == "quarantined" {
				ex := ExplainPair(in, c.node.ID, cloud.ID)
				if !c.wantCloud && (ex.Assigned || !slices.ContainsFunc(ex.Verdicts, func(v PlanVerdict) bool { return v.Code == VerdictTrustTooLow })) {
					t.Errorf("explanation of the cloud target: %+v", ex)
				}
			}
		})
	}
}
