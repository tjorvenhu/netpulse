package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestListAssignmentsAndPlansLive(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 20, Countries: 5, ASNs: 10, Targets: 30, Seed: 4})
	ctx := context.Background()
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	active := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active`)
	if active == 0 {
		t.Fatal("the run made no assignments")
	}

	all, err := w.svc.ListAssignments(ctx, AssignmentFilter{Limit: maxAssignmentLimit})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != active {
		t.Fatalf("%d assignments listed, %d active", len(all), active)
	}
	for i, a := range all {
		if a.Target.Name == "" || a.Plan.Name == "" || a.NodeID == "" || len(a.Reasons) == 0 {
			t.Fatalf("incomplete assignment %+v", a)
		}
		if a.LastResult != nil || a.SuccessRate1h != nil {
			t.Fatalf("results without ClickHouse: %+v", a)
		}
		if i > 0 && all[i-1].Priority < a.Priority {
			t.Fatal("not ordered by priority")
		}
	}

	node, plan := all[0].NodeID, all[0].Plan.ID
	byNode, err := w.svc.ListAssignments(ctx, AssignmentFilter{NodeID: node})
	if err != nil {
		t.Fatal(err)
	}
	if want := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active AND node_id = $1::uuid`, node); len(byNode) != want {
		t.Fatalf("%d assignments of the node, want %d", len(byNode), want)
	}
	for _, a := range byNode {
		if a.NodeID != node {
			t.Fatalf("filter by node returned %s", a.NodeID)
		}
	}
	if two, err := w.svc.ListAssignments(ctx, AssignmentFilter{PlanID: plan, Limit: 2}); err != nil || len(two) > 2 {
		t.Fatalf("limit: %d (%v)", len(two), err)
	}

	live, err := w.svc.PlansLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	for id, l := range live {
		sum += l.Assignments
		targets := w.count(t, `SELECT count(DISTINCT target_id) FROM measurement_assignments WHERE active AND plan_id = $1::uuid`, id)
		nodes := w.count(t, `SELECT count(DISTINCT node_id) FROM measurement_assignments WHERE active AND plan_id = $1::uuid`, id)
		if l.Targets != targets || l.Nodes != nodes || l.RequestsPerMin <= 0 {
			t.Fatalf("plan %s: live %+v, want %d targets and %d nodes", id, l, targets, nodes)
		}
	}
	if sum != active {
		t.Fatalf("live blocks count %d assignments, %d are active", sum, active)
	}

	// With ClickHouse: the last result within 24 hours and the success rate of
	// the last hour. A task without results has neither.
	ch := testdb.ClickHouse(t)
	task, quiet := all[0].ID, all[1].ID
	for _, r := range []struct {
		ago     time.Duration
		success int
		class   string
		latency string
	}{
		{2 * time.Hour, 1, "", "5"},       // outside the hour, counts for nothing but could be "last"
		{50 * time.Minute, 1, "", "12.5"}, // in the hour
		{20 * time.Minute, 1, "", "13"},
		{5 * time.Minute, 0, "timeout", "NULL"}, // the last one
		{30 * time.Hour, 1, "", "1"},            // outside the window
	} {
		at := testNow.Add(-r.ago).Format("2006-01-02 15:04:05")
		if err := ch.Exec(ctx, fmt.Sprintf(`
INSERT INTO measurements (result_id, node_id, target_id, task_id, type, started_at, success, error_class, ip_version, latency_ms)
VALUES (generateUUIDv4(), toUUID('%s'), toUUID('%s'), toUUID('%s'), 'ping', toDateTime64('%s', 3, 'UTC'), %d, '%s', 4, %s)`,
			all[0].NodeID, all[0].Target.ID, task, at, r.success, r.class, r.latency)); err != nil {
			t.Fatal(err)
		}
	}
	withCH := New(Deps{Pool: w.pool, ClickHouse: ch, Now: w.clock.Now})
	list, err := withCH.ListAssignments(ctx, AssignmentFilter{Limit: maxAssignmentLimit})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		switch a.ID {
		case task:
			l := a.LastResult
			if l == nil || !l.At.Equal(testNow.Add(-5*time.Minute)) || l.Success || l.Error != "timeout" || l.LatencyMs != nil {
				t.Fatalf("last result %+v", l)
			}
			if a.SuccessRate1h == nil || *a.SuccessRate1h != 0.667 {
				t.Fatalf("success rate %v, want 2 of 3", a.SuccessRate1h)
			}
		case quiet:
			if a.LastResult != nil || a.SuccessRate1h != nil {
				t.Fatalf("a task without results: %+v %v", a.LastResult, a.SuccessRate1h)
			}
		}
	}
}
