package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/registry"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// The built-in catalog, loaded by the registry, must be something the
// scheduler can plan as it is: every built-in plan that has targets gets
// assignments, nothing is skipped for broken params or ports, and a blocklist
// entry made through the registry keeps the scheduler from planning the
// target again.
func TestEmbeddedCatalogIsPlanned(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	world := makeWorld(t, worldSpec{Nodes: 150, Countries: 25, ASNs: 70, Targets: 1, Seed: 11, AllCapable: true})
	world.Targets, world.Plans, world.Current = nil, nil, nil
	seedWorld(t, pool, world)
	clock := &fakeClock{t: testNow}
	svc := New(Deps{Pool: pool, Now: clock.Now})
	triggers := 0
	reg := registry.New(registry.Deps{Pool: pool, Now: clock.Now, OnPlanChange: func(string) { triggers++ }})

	report, err := reg.LoadEmbeddedCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Targets.Created == 0 || report.Targets.Skipped != 0 || triggers == 0 {
		t.Fatalf("catalog load: %+v, %d triggers", report, triggers)
	}

	in, err := svc.LoadInput(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Targets) != report.Targets.Created || len(in.Plans) != report.Plans.Created {
		t.Fatalf("input: %d targets, %d plans, want %d and %d", len(in.Targets), len(in.Plans), report.Targets.Created, report.Plans.Created)
	}
	for i := range in.Targets {
		if !in.Targets[i].Measurable() {
			t.Fatalf("catalog target %s is not measurable", in.Targets[i].Slug)
		}
	}
	out := Plan(in)
	checkInvariants(t, &in, &out)
	for _, w := range out.Warnings {
		// A shortage of networks or observers depends on the test world. A
		// plan or params the planner refuses would be a fault of the catalog.
		if strings.Contains(w, "ignored") || strings.Contains(w, "not valid") {
			t.Errorf("planner warning: %s", w)
		} else {
			t.Logf("planner warning: %s", w)
		}
	}

	res, err := svc.RunOnce(ctx, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != "" || res.Stats.Assignments != out.Stats.Assignments || res.Stats.Assignments < 1000 {
		t.Fatalf("run: skipped %q, %d assignments, planner says %d", res.Skipped, res.Stats.Assignments, out.Stats.Assignments)
	}

	perPlan := map[string]int{}
	perTarget := map[string]int{}
	for i := range out.Assignments {
		perPlan[out.Assignments[i].PlanID]++
		perTarget[out.Assignments[i].TargetID]++
	}
	for i := range in.Plans {
		p := &in.Plans[i]
		selects := 0
		for j := range in.Targets {
			if matchesTargetSelector(&in.Targets[j], &p.TargetSelector) {
				selects++
			}
		}
		t.Logf("plan %-28s %-10s selects %3d targets, %5d assignments", p.Name, p.MeasurementType, selects, perPlan[p.ID])
		if !p.BuiltIn || p.Status != "active" {
			t.Errorf("plan %s: built_in %v status %s", p.Name, p.BuiltIn, p.Status)
		}
		if selects > 0 && perPlan[p.ID] == 0 {
			t.Errorf("plan %s selects %d targets and has no assignment", p.Name, selects)
		}
	}
	unobserved := 0
	for i := range in.Targets {
		if perTarget[in.Targets[i].ID] == 0 {
			unobserved++
			t.Logf("no observer: %s", in.Targets[i].Slug)
		}
	}
	if unobserved > len(in.Targets)/10 {
		t.Errorf("%d of %d catalog targets have no observer", unobserved, len(in.Targets))
	}

	// A blocklist entry made through the registry removes the work at once
	// and the next run does not bring it back.
	blocked, err := reg.GetTargetBySlug(ctx, "cloudflare-trace")
	if err != nil {
		t.Fatal(err)
	}
	if perTarget[blocked.ID] == 0 {
		t.Fatal("the target to block has no assignment")
	}
	result, err := reg.AddBlocklistEntry(ctx, registry.BlocklistInput{Kind: "hostname", Value: blocked.Host, Reason: "Test."}, registry.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	active := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM measurement_assignments WHERE target_id = $1::uuid AND active`, blocked.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if active() != 0 || len(result.NodesWithRemovedWork) == 0 {
		t.Fatalf("after the blocklist entry: %d active assignments, %d nodes", active(), len(result.NodesWithRemovedWork))
	}
	if _, err := svc.RunOnce(ctx, TriggerTargetChange); err != nil {
		t.Fatal(err)
	}
	if active() != 0 {
		t.Errorf("the scheduler planned a blocked target again: %d assignments", active())
	}
}
