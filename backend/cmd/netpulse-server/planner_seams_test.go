package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/incidents"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// TestPlannerSeams: the admin API seams answer from the registry, the
// scheduler and the coverage engine of a process without the scheduler role.
func TestPlannerSeams(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	a := &app{pool: pool, ch: testdb.ClickHouse(t), logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), clock: platform.SystemClock()}
	var deps adminapi.Deps
	a.wirePlanner(&deps)
	if deps.Simulator == nil || deps.Scheduler == nil || deps.Coverage == nil || deps.Validator == nil || deps.Explainer == nil {
		t.Fatalf("seams not wired: %+v", deps)
	}
	_, reg, _ := a.plannerServices()
	if _, err := reg.LoadEmbeddedCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	for i, n := range []struct {
		country, continent string
		lat, lon           float64
		asn                int
	}{{"DE", "EU", 50.11, 8.68, 3320}, {"US", "NA", 40.7, -74.0, 7922}, {"JP", "AS", 35.7, 139.7, 2516}} {
		exec(`INSERT INTO nodes (id, name, public_id, status, trust_level, trust_score, country, continent, latitude, longitude, asn, network_type,
		                         ipv4, has_ipv4, capabilities, online_since)
		      VALUES ($1, $2, $3, 'online', 'trusted', 80, $4, $5, $6, $7, $8, 'RES', $9::inet, true, $10, now() - interval '2 days')`,
			platform.NewID(), "N-"+n.country, "pub-"+n.country, n.country, n.continent, n.lat, n.lon, n.asn, []string{"192.0.2.10", "198.51.100.10", "203.0.113.10"}[i],
			`{"types": ["ping", "dns", "tcp", "tls", "http"], "ipv4": true, "icmp": true, "icmp_datagram": true, "tcp": true, "udp": true, "dns": true}`)
	}

	// Three nodes are filled by the built-in plans: the draft is simulated alone.
	exec(`UPDATE measurement_plans SET status = 'paused'`)
	now := contract.T(a.clock.Now())
	sim, err := deps.Simulator.Simulate(ctx, contract.MeasurementPlan{Name: "Draft roots", Status: "draft", MeasurementType: "ping",
		IntervalSec: 300, TimeoutMs: 5000, Priority: 50, Bucket: "global_reference",
		TargetSelector: contract.TargetSelector{Categories: []string{"dns_root"}}, NodesPerTarget: 3, MinDistinctASNs: 1,
		IPVersions: []int{4}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if sim.Assignments == 0 || sim.Nodes != 3 || sim.RequestsPerMin <= 0 || len(sim.Sample) == 0 || len(sim.Sample[0].Reasons) == 0 || sim.Warnings == nil {
		t.Fatalf("simulation %+v", sim)
	}

	exec(`UPDATE measurement_plans SET status = 'active' WHERE built_in`)
	runID, err := deps.Scheduler.RunNow(ctx, "manual")
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM scheduler_runs WHERE id = $1`, runID).Scan(&status); err != nil || status != "success" {
		t.Fatalf("run %s: %q (%v)", runID, status, err)
	}
	var rootA uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM targets WHERE host = '198.41.0.4'`).Scan(&rootA); err != nil {
		t.Fatal(err)
	}

	// The explanation of a pair the run assigned names the plan and the reasons.
	var nodeDE uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT node_id FROM measurement_assignments WHERE target_id = $1 AND active ORDER BY node_id LIMIT 1`, rootA).
		Scan(&nodeDE); err != nil {
		t.Fatalf("no node measures A-root: %v", err)
	}
	ex, err := deps.Explainer.Explain(ctx, nodeDE, rootA)
	if err != nil {
		t.Fatal(err)
	}
	if !ex.Assigned || len(ex.Assignments) == 0 || ex.Assignments[0].Plan.Name == "" || len(ex.Assignments[0].Reasons) == 0 || ex.Summary == "" {
		t.Fatalf("explanation of an assigned pair: %+v", ex)
	}
	if ex, err := deps.Explainer.Explain(ctx, platform.NewID(), rootA); err != nil || ex.Assigned || len(ex.Verdicts) != 1 ||
		ex.Verdicts[0].Code != "node_unknown" || ex.Verdicts[0].Plan != nil {
		t.Fatalf("explanation for an unknown node: %+v (%v)", ex, err)
	}

	// Diagnostics of the incident engine: an unknown comparison target is
	// skipped, the jobs stay within MaxJobs.
	diag := incidentDiagnostics{a.scheduler}
	if a.scheduler == nil {
		diag.s, _, _ = a.plannerServices()
	}
	incident := platform.NewID()
	if err := diag.RequestDiagnostics(ctx, incidents.DiagnosticsRequest{IncidentID: incident, TargetIDs: []uuid.UUID{rootA},
		ComparisonTargetIDs: []uuid.UUID{platform.NewID()}, AffectedCountries: []string{"DE"}, Types: []string{"ping"}, MaxJobs: 2}); err != nil {
		t.Fatal(err)
	}
	var jobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM measurement_jobs j JOIN measurement_campaigns c ON c.id = j.campaign_id WHERE c.incident_id = $1`,
		incident).Scan(&jobs); err != nil || jobs == 0 || jobs > 2 {
		t.Fatalf("%d diagnostic jobs (%v), want 1 or 2", jobs, err)
	}
	if err := diag.RequestDiagnostics(ctx, incidents.DiagnosticsRequest{IncidentID: incident, TargetIDs: []uuid.UUID{platform.NewID()}, Types: []string{"ping"}, MaxJobs: 2}); err == nil {
		t.Fatal("a request without any known target must fail")
	}

	exec(`INSERT INTO system_settings (key, value) VALUES ('scheduler.emergency_stop', 'true')`)
	var httpErr *httpx.Error
	if _, err := deps.Scheduler.RunNow(ctx, "manual"); !errors.As(err, &httpErr) || httpErr.Status != http.StatusConflict {
		t.Fatalf("run during an emergency stop: %v", err)
	}

	report := contract.CoverageReport{Totals: contract.CoverageTotals{NodesOnline: 42}}
	if err := deps.Coverage.Score(ctx, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Components) != 5 || report.Score <= 0 || report.Totals.NodesOnline != 42 || len(report.Gaps.CountriesWithoutNodes) == 0 {
		t.Fatalf("coverage %+v", report)
	}

	res, err := deps.Validator.Validate(ctx, rootA)
	if err != nil || res.Status != "ok" || res.CheckedAt.IsZero() {
		t.Fatalf("validate A-root: %+v (%v)", res, err)
	}
	if _, err := deps.Validator.Validate(ctx, platform.NewID()); !errors.As(err, &httpErr) || httpErr.Status != http.StatusNotFound {
		t.Fatalf("validate an unknown target: %v", err)
	}
}
