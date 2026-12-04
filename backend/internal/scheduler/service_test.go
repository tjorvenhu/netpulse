package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

var dbSpec = worldSpec{Nodes: 80, Countries: 20, ASNs: 30, Targets: 40, Seed: 17}

func changedNodes(before, after map[string]string) []string {
	var out []string
	for id, fp := range after {
		if before[id] != fp {
			out = append(out, id)
		}
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func TestRunWritesAssignmentsAndBumpsOnlyAffectedNodes(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()

	// What the pure planner says for the state in the database.
	in, err := w.svc.LoadInput(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Nodes) == 0 || len(in.Targets) != dbSpec.Targets || len(in.Plans) != len(w.in.Plans) {
		t.Fatalf("input not loaded: %d nodes, %d targets, %d plans", len(in.Nodes), len(in.Targets), len(in.Plans))
	}
	want := Plan(in)
	checkInvariants(t, &in, &want)
	if want.Stats.Assignments < 200 {
		t.Fatalf("world too small: %d assignments", want.Stats.Assignments)
	}

	res, err := w.svc.RunOnce(ctx, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != "" || res.Stats.Added != want.Stats.Assignments || res.Stats.Assignments != want.Stats.Assignments {
		t.Fatalf("first run: %+v, want %d assignments", res.Stats, want.Stats.Assignments)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active`); got != want.Stats.Assignments {
		t.Fatalf("%d active rows, want %d", got, want.Stats.Assignments)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE scheduler_run_id = $1::uuid`, res.RunID); got != want.Stats.Assignments {
		t.Fatalf("%d rows carry the run id, want %d", got, want.Stats.Assignments)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE jsonb_array_length(reasons) = 0`); got != 0 {
		t.Fatalf("%d rows without reasons", got)
	}

	// Plan versions: a fresh UUIDv7 for every node with work, nothing else.
	tasks := w.tasks(t)
	versions := w.planVersions(t)
	if len(res.AffectedNodes) != len(tasks) {
		t.Fatalf("%d nodes affected, %d nodes have tasks", len(res.AffectedNodes), len(tasks))
	}
	seen := map[string]bool{}
	for id, v := range versions {
		_, has := tasks[id]
		switch {
		case has && v == "":
			t.Fatalf("node %s has tasks but no plan version", id)
		case !has && v != "":
			t.Fatalf("node %s has no tasks but got plan version %s", id, v)
		case has:
			u, err := uuid.Parse(v)
			if err != nil || u.Version() != 7 {
				t.Fatalf("plan version %q is not a UUIDv7", v)
			}
			if seen[v] {
				t.Fatalf("plan version %s used twice", v)
			}
			seen[v] = true
		}
	}

	// The run row.
	var status, trigger string
	var total, added int
	var rawStats []byte
	if err := w.pool.QueryRow(ctx, `SELECT status, trigger, assignments_total, assignments_added, stats FROM scheduler_runs WHERE id = $1::uuid`, res.RunID).
		Scan(&status, &trigger, &total, &added, &rawStats); err != nil {
		t.Fatal(err)
	}
	if status != "success" || trigger != TriggerManual || total != want.Stats.Assignments || added != want.Stats.Assignments {
		t.Fatalf("run row: %s %s %d %d", status, trigger, total, added)
	}
	var stats runStats
	if err := json.Unmarshal(rawStats, &stats); err != nil || stats.Pairs == 0 || len(stats.NodeLoad) == 0 || stats.Written != int64(total) {
		t.Fatalf("run stats incomplete: %v %s", err, rawStats)
	}

	// Second run on an unchanged world: nothing is written, no version moves.
	w.clock.Advance(5 * time.Minute)
	res2, err := w.svc.RunOnce(ctx, TriggerInterval)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Stats.Added+res2.Stats.Removed+res2.Stats.Changed != 0 || len(res2.AffectedNodes) != 0 {
		t.Fatalf("second run changed something: %+v", res2.Stats)
	}
	if got := changedNodes(versions, w.planVersions(t)); len(got) != 0 {
		t.Fatalf("plan versions moved without a change: %v", got)
	}
	if got := changedNodes(tasks, w.tasks(t)); len(got) != 0 {
		t.Fatalf("tasks moved without a change: %v", got)
	}

	// A target is disabled: exactly the nodes whose task list changes get a
	// new plan version.
	var victim string
	if err := w.pool.QueryRow(ctx, `
SELECT target_id::text FROM measurement_assignments WHERE active GROUP BY target_id ORDER BY count(*) DESC, target_id LIMIT 1`).Scan(&victim); err != nil {
		t.Fatal(err)
	}
	w.exec(t, `UPDATE targets SET enabled = false WHERE id = $1::uuid`, victim)
	w.clock.Advance(5 * time.Minute)
	res3, err := w.svc.RunOnce(ctx, TriggerTargetChange)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Stats.Removed == 0 {
		t.Fatal("disabling a target removed nothing")
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active AND target_id = $1::uuid`, victim); got != 0 {
		t.Fatalf("%d active assignments left for the disabled target", got)
	}
	tasksAfter, versionsAfter := w.tasks(t), w.planVersions(t)
	wantChanged := changedNodes(tasks, tasksAfter)
	gotChanged := changedNodes(versions, versionsAfter)
	if !slices.Equal(wantChanged, gotChanged) || !slices.Equal(wantChanged, res3.AffectedNodes) {
		t.Fatalf("plan versions bumped for %d nodes, tasks changed on %d nodes, run reports %d", len(gotChanged), len(wantChanged), len(res3.AffectedNodes))
	}
	if len(wantChanged) == 0 || len(wantChanged) >= len(tasks) {
		t.Fatalf("expected some but not all nodes to be affected, got %d of %d", len(wantChanged), len(tasks))
	}

	// Re-enabled: the old rows come back with their task IDs.
	w.exec(t, `UPDATE targets SET enabled = true WHERE id = $1::uuid`, victim)
	w.clock.Advance(5 * time.Minute)
	if _, err := w.svc.RunOnce(ctx, TriggerTargetChange); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments`); got != want.Stats.Assignments {
		t.Fatalf("re-enabling created new rows instead of reusing the old ones: %d rows, want %d", got, want.Stats.Assignments)
	}
	if got := changedNodes(tasks, w.tasks(t)); len(got) != 0 {
		t.Fatalf("after re-enabling, %d nodes differ from the first plan", len(got))
	}
}

func TestSimulationEqualsRealRun(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()
	plan := planByName(t, w.in.Plans, "Public resolvers, DNS over UDP")
	w.exec(t, `UPDATE measurement_plans SET status = 'draft' WHERE id = $1::uuid`, plan.ID)
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE plan_id = $1::uuid`, plan.ID); got != 0 {
		t.Fatalf("draft plan has %d assignments", got)
	}

	draft := *plan
	draft.Status = "draft"
	sim, err := w.svc.Simulate(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if sim.Assignments == 0 || sim.Targets == 0 || sim.Nodes == 0 || len(sim.Sample) == 0 {
		t.Fatalf("empty simulation: %+v", sim)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE plan_id = $1::uuid`, plan.ID); got != 0 {
		t.Fatal("simulation wrote assignments")
	}

	w.exec(t, `UPDATE measurement_plans SET status = 'active' WHERE id = $1::uuid`, plan.ID)
	if _, err := w.svc.RunOnce(ctx, TriggerPlanChange); err != nil {
		t.Fatal(err)
	}
	var assignments, nodes, targets int
	if err := w.pool.QueryRow(ctx, `
SELECT count(*), count(DISTINCT node_id), count(DISTINCT target_id) FROM measurement_assignments WHERE active AND plan_id = $1::uuid`, plan.ID).
		Scan(&assignments, &nodes, &targets); err != nil {
		t.Fatal(err)
	}
	if assignments != sim.Assignments || nodes != sim.Nodes || targets != sim.Targets {
		t.Fatalf("real run: %d assignments, %d nodes, %d targets; simulation said %d, %d, %d",
			assignments, nodes, targets, sim.Assignments, sim.Nodes, sim.Targets)
	}
	// Same nodes, same intervals: compare the request rate and the sample.
	in, err := w.svc.LoadInput(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rpm float64
	var bytes int64
	real := map[Key]Assignment{}
	for _, a := range in.Current {
		if a.PlanID == plan.ID {
			c := EstimateCost(a.MeasurementType, a.Params)
			rpm += c.PerMinute(a.IntervalSec)
			bytes += c.PerDay(a.IntervalSec)
			real[a.Key()] = a
		}
	}
	if round3(rpm) != sim.RequestsPerMin || bytes != sim.EstimatedBytesDay {
		t.Fatalf("real run: %.3f requests/min, %d bytes/day; simulation said %.3f, %d", rpm, bytes, sim.RequestsPerMin, sim.EstimatedBytesDay)
	}
	for _, s := range sim.Sample {
		a, ok := real[Key{NodeID: s.NodeID, TargetID: s.Target.ID, PlanID: plan.ID, IPVersion: s.IPVersion}]
		if !ok || a.IntervalSec != s.IntervalSec {
			t.Fatalf("sample row %s -> %s is not in the real plan", s.NodeID, s.Target.ID)
		}
	}
}

func TestConcurrentRunsAreSerialized(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()
	// Two controller instances on one database, several runs at once.
	other := New(Deps{Pool: w.pool, Now: w.clock.Now})
	const runs = 6
	results := make([]RunResult, runs)
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := 0; i < runs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			svc := w.svc
			if i%2 == 1 {
				svc = other
			}
			results[i], errs[i] = svc.RunOnce(ctx, TriggerManual)
		}(i)
	}
	wg.Wait()
	total := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active`)
	added, planners := 0, 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("run %d: %v", i, errs[i])
		}
		added += results[i].Stats.Added
		if results[i].Stats.Added > 0 {
			planners++
		}
		if results[i].Stats.Assignments != total {
			t.Fatalf("run %d planned %d assignments, the table has %d", i, results[i].Stats.Assignments, total)
		}
	}
	// Had two runs interleaved, both would have started from an empty table
	// and both would report every assignment as added.
	if planners != 1 || added != total || total == 0 {
		t.Fatalf("%d runs added assignments (%d in sum), the table has %d", planners, added, total)
	}
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs WHERE status = 'success'`); got != runs {
		t.Fatalf("%d successful run rows, want %d", got, runs)
	}

	// The loop does not wait: while another controller holds the lock it skips.
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.run(ctx, TriggerInterval, false)
	if err != nil || res.Skipped != "locked" || res.RunID != "" {
		t.Fatalf("want a skipped run while the lock is held, got %+v, %v", res, err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, advisoryLockKey); err != nil {
		t.Fatal(err)
	}
	if res, err := w.svc.run(ctx, TriggerInterval, false); err != nil || res.Skipped != "" {
		t.Fatalf("after the lock is released the loop must run: %+v, %v", res, err)
	}
}

func TestEmergencyStopDisabledAndSettings(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	tasks, versions := w.tasks(t), w.planVersions(t)

	// Emergency stop: the world changes, the assignments do not.
	w.setting(t, SettingEmergencyStop, true)
	w.exec(t, `UPDATE targets SET enabled = false WHERE id IN (SELECT id FROM targets ORDER BY id LIMIT 5)`)
	res, err := w.svc.RunOnce(ctx, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != "emergency_stop" || len(res.AffectedNodes) != 0 {
		t.Fatalf("want emergency_stop, got %+v", res)
	}
	if len(changedNodes(tasks, w.tasks(t))) != 0 || len(changedNodes(versions, w.planVersions(t))) != 0 {
		t.Fatal("emergency stop touched assignments or plan versions")
	}
	st, err := w.svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.EmergencyStop || !st.Enabled {
		t.Fatalf("status: %+v", st)
	}

	// Disabled: no run at all, no run row.
	w.setting(t, SettingEmergencyStop, false)
	w.setting(t, SettingEnabled, false)
	runsBefore := w.count(t, `SELECT count(*) FROM scheduler_runs`)
	res, err = w.svc.RunOnce(ctx, TriggerManual)
	if err != nil || res.Skipped != "disabled" || res.RunID != "" {
		t.Fatalf("want disabled, got %+v, %v", res, err)
	}
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs`); got != runsBefore {
		t.Fatal("a disabled scheduler wrote a run row")
	}

	// Back on: the five disabled targets lose their observers now. A broken
	// setting is reported and ignored.
	w.setting(t, SettingEnabled, true)
	w.setting(t, SettingBucketShares, "forty percent")
	w.setting(t, SettingIntervalSec, 120)
	res, err = w.svc.RunOnce(ctx, TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.Removed == 0 || len(res.Warnings) == 0 {
		t.Fatalf("want removals and a warning about the broken setting, got %+v %v", res.Stats, res.Warnings)
	}
	set, problems, err := loadSettings(ctx, w.pool)
	if err != nil || len(problems) != 1 || set.IntervalSec != 120 || set.BucketShares[BucketRegional] != 0.40 {
		t.Fatalf("settings: %+v %v %v", set, problems, err)
	}

	// Shares and budgets from the settings are used.
	w.setting(t, SettingBucketShares, map[string]float64{BucketGlobalReference: 0.9, BucketDiagnostic: 0.1})
	w.setting(t, SettingProfileBudgets, map[string]Budget{"balanced": {MaxAssignments: 10, MaxRequestsPerMin: 60, MaxBytesPerDay: 250 << 20}})
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `
SELECT coalesce(max(c), 0) FROM (SELECT count(*) AS c FROM measurement_assignments a JOIN nodes n ON n.id = a.node_id
                                 WHERE a.active AND n.profile = 'balanced' AND n.status = 'online' AND NOT n.paused GROUP BY a.node_id) x`); got > 9 {
		t.Fatalf("a balanced node has %d assignments, the budget from the settings allows 9", got)
	}
}

func TestBlocklistAndPoliciesAreRead(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	// A blocklist row that the registry has not acted on yet: the scheduler
	// still drops the target.
	var id, host string
	if err := w.pool.QueryRow(ctx, `
SELECT t.id::text, t.host FROM targets t JOIN measurement_assignments a ON a.target_id = t.id AND a.active
WHERE t.category = 'cloud' GROUP BY t.id ORDER BY t.id LIMIT 1`).Scan(&id, &host); err != nil {
		t.Fatal(err)
	}
	w.exec(t, `INSERT INTO target_blocklist (id, kind, value, reason) VALUES ($1::uuid, 'hostname', $2, 'opt-out')`, newID(), host)
	// A policy for all nodes and one for a group with a higher priority.
	var groupNode string
	if err := w.pool.QueryRow(ctx, `SELECT node_id::text FROM measurement_assignments WHERE active GROUP BY node_id ORDER BY count(*) DESC LIMIT 1`).Scan(&groupNode); err != nil {
		t.Fatal(err)
	}
	group := newID()
	w.exec(t, `INSERT INTO node_groups (id, slug, name) VALUES ($1::uuid, 'careful', 'Careful nodes')`, group)
	w.exec(t, `INSERT INTO node_group_members (group_id, node_id) VALUES ($1::uuid, $2::uuid)`, group, groupNode)
	w.exec(t, `INSERT INTO node_policies (id, name, priority, settings) VALUES ($1::uuid, 'all', 10, $2)`, newID(),
		[]byte(`{"denied_categories":["ntp"],"limits":{"max_assignments":60}}`))
	w.exec(t, `INSERT INTO node_policies (id, name, group_id, priority, settings) VALUES ($1::uuid, 'careful', $2::uuid, 200, $3)`, newID(), group,
		[]byte(`{"limits":{"max_assignments":10},"allowed_types":["dns"],"min_interval_sec":900,"update_channel":"stable"}`))
	w.exec(t, `INSERT INTO node_policies (id, name, priority, enabled, settings) VALUES ($1::uuid, 'off', 900, false, $2)`, newID(),
		[]byte(`{"limits":{"max_assignments":1}}`))

	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active AND target_id = $1::uuid`, id); got != 0 {
		t.Fatalf("blocked target still has %d assignments", got)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments a JOIN targets t ON t.id = a.target_id WHERE a.active AND t.category = 'ntp'`); got != 0 {
		t.Fatalf("policy denies ntp for all nodes, %d assignments left", got)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active AND node_id = $1::uuid`, groupNode); got == 0 || got > 9 {
		t.Fatalf("group policy allows 10 assignments minus the diagnostic reserve, node has %d", got)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active AND node_id = $1::uuid AND (measurement_type <> 'dns' OR interval_sec < 900)`, groupNode); got != 0 {
		t.Fatalf("group policy allows only dns at 900 s or slower, %d rows violate it", got)
	}
	ex, err := w.svc.Explain(ctx, groupNode, id)
	if err != nil {
		t.Fatal(err)
	}
	if ex.Assigned || ex.Verdicts[0].Code != VerdictTargetNotMeasurable || ex.Summary != "The target is on the blocklist." {
		t.Fatalf("explain: %+v", ex)
	}
}

func TestApplyPolicies(t *testing.T) {
	profile := Budget{MaxAssignments: 120, MaxRequestsPerMin: 60, MaxBytesPerDay: 250 << 20}
	mk := func(raw string, group string, prio int) NodePolicy {
		p := NodePolicy{GroupID: group, Priority: prio}
		if err := json.Unmarshal([]byte(raw), &p.Settings); err != nil {
			t.Fatal(err)
		}
		return p
	}
	policies := []NodePolicy{
		mk(`{"limits":{"max_assignments":80,"max_requests_per_min":30},"denied_categories":["cdn"],"min_interval_sec":60}`, "", 10),
		mk(`{"limits":{"max_assignments":20},"allowed_types":["ping","dns"],"bucket_shares":{"regional":1}}`, "g1", 50),
		mk(`{"limits":{"max_assignments":999,"max_bytes_per_day":1048576},"denied_categories":[]}`, "g2", 90),
	}
	cases := []struct {
		name   string
		groups []string
		local  protocol.LocalLimits
		want   Budget
		types  int
		denied int
		shares bool
	}{
		{"global policy only", nil, protocol.LocalLimits{}, Budget{80, 30, 250 << 20}, 0, 1, false},
		{"group policy with higher priority wins per setting", []string{"g1"}, protocol.LocalLimits{}, Budget{20, 30, 250 << 20}, 2, 1, true},
		{"highest priority cannot raise above the profile", []string{"g1", "g2"}, protocol.LocalLimits{}, Budget{120, 30, 1 << 20}, 2, 0, true},
		{"local limits still apply", []string{"g1"}, protocol.LocalLimits{MaxRequestsPerSec: 0.1}, Budget{20, 6, 250 << 20}, 2, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := Node{GroupIDs: tc.groups, LocalLimits: tc.local}
			ApplyPolicies(&n, profile, policies)
			if n.Budget != tc.want {
				t.Errorf("budget %+v, want %+v", n.Budget, tc.want)
			}
			if len(n.PolicyAllowedTypes) != tc.types || len(n.PolicyDeniedCategories) != tc.denied || (n.BucketShares != nil) != tc.shares || n.MinIntervalSec != 60 {
				t.Errorf("policy fields: %+v", n)
			}
		})
	}
	n := Node{LocalLimits: protocol.LocalLimits{MaxTrafficMBDay: 10}}
	ApplyPolicies(&n, profile, nil)
	if n.Budget != (Budget{120, 60, 10 << 20}) {
		t.Errorf("without policies: %+v", n.Budget)
	}
}

func TestStatusAndHousekeeping(t *testing.T) {
	w := newDBWorld(t, dbSpec)
	ctx := context.Background()
	st, err := w.svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.EmergencyStop || len(st.LastRuns) != 0 || len(st.NodeLoad) != 0 || len(st.AssignmentsByBucket) != len(Buckets) {
		t.Fatalf("status of a fresh system: %+v", st)
	}
	if _, err := w.svc.RunOnce(ctx, TriggerManual); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(5 * time.Minute)
	if _, err := w.svc.RunOnce(ctx, TriggerInterval); err != nil {
		t.Fatal(err)
	}
	st, err = w.svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	active := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE active`)
	sumBucket, sumType := 0, 0
	for _, n := range st.AssignmentsByBucket {
		sumBucket += n
	}
	for _, n := range st.AssignmentsByType {
		sumType += n
	}
	if sumBucket != active || sumType != active || st.AssignmentsByBucket[BucketDiagnostic] != 0 {
		t.Fatalf("status sums %d and %d, table has %d", sumBucket, sumType, active)
	}
	if len(st.LastRuns) != 2 || st.LastRuns[0].Trigger != TriggerInterval || st.LastRuns[1].AssignmentsAdded != active || st.LastRuns[0].FinishedAt == nil {
		t.Fatalf("last runs: %+v", st.LastRuns)
	}
	if len(st.NodeLoad) == 0 || len(st.NodeLoad) > statusNodeLoad {
		t.Fatalf("node load: %d entries", len(st.NodeLoad))
	}
	for i := 1; i < len(st.NodeLoad); i++ {
		if st.NodeLoad[i].BudgetUsed > st.NodeLoad[i-1].BudgetUsed {
			t.Fatal("node load is not sorted by budget use")
		}
	}
	raw, _ := json.Marshal(st)
	for _, key := range []string{`"enabled"`, `"emergency_stop"`, `"bucket_shares"`, `"last_runs"`, `"assignments_by_bucket"`, `"assignments_by_type"`, `"node_load"`, `"budget_used"`} {
		if !bytes.Contains(raw, []byte(key)) {
			t.Fatalf("status JSON lacks %s", key)
		}
	}

	// Housekeeping: old inactive rows go, stale runs are closed.
	w.exec(t, `UPDATE measurement_assignments SET active = false, updated_at = $1 WHERE id IN (SELECT id FROM measurement_assignments ORDER BY id LIMIT 7)`,
		w.clock.Now().Add(-31*24*time.Hour))
	w.exec(t, `UPDATE measurement_assignments SET active = false, updated_at = $1 WHERE id IN (SELECT id FROM measurement_assignments WHERE active ORDER BY id LIMIT 3)`,
		w.clock.Now().Add(-24*time.Hour))
	w.exec(t, `INSERT INTO scheduler_runs (id, started_at, status) VALUES ($1::uuid, $2, 'running')`, newID(), w.clock.Now().Add(-2*time.Hour))
	if err := w.svc.Housekeeping(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.count(t, `SELECT count(*) FROM measurement_assignments WHERE NOT active`); got != 3 {
		t.Fatalf("%d inactive rows left, want the 3 recent ones", got)
	}
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs WHERE status = 'running'`); got != 0 {
		t.Fatal("stale run not closed")
	}
}

func TestRunLoopAndTrigger(t *testing.T) {
	w := newDBWorld(t, worldSpec{Nodes: 20, Countries: 5, ASNs: 10, Targets: 10, Seed: 3})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	// A trigger before the start (the catalog load does this) is served by
	// the run at start and causes no second run.
	w.svc.Trigger(TriggerPlanChange)
	go func() { done <- w.svc.Run(ctx) }()
	waitFor := func(what string, n int) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if w.count(t, `SELECT count(*) FROM scheduler_runs WHERE status = 'success'`) >= n {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	waitFor("the run at start", 1)
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs WHERE trigger = 'interval,plan_change'`); got != 1 {
		t.Fatal("the run at start does not record the trigger it served")
	}
	time.Sleep(triggerDebounce + 500*time.Millisecond)
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs`); got != 1 {
		t.Fatalf("%d runs, want 1: a trigger served by the run at start ran again", got)
	}
	// A burst of triggers leads to one more run, with the reasons recorded.
	w.svc.Trigger(TriggerNodeChange)
	w.svc.Trigger(TriggerTargetChange)
	w.svc.Trigger(TriggerNodeChange)
	waitFor("the triggered run", 2)
	time.Sleep(300 * time.Millisecond)
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs`); got != 2 {
		t.Fatalf("%d runs, want 2 (one at start, one for the burst)", got)
	}
	if got := w.count(t, `SELECT count(*) FROM scheduler_runs WHERE trigger = 'node_change,target_change'`); got != 1 {
		t.Fatal("the triggered run does not record its reasons")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}
