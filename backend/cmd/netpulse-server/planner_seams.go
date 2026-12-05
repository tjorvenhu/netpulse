package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/coverage"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/incidents"
	"github.com/tjorvenhu/netpulse/backend/internal/registry"
	"github.com/tjorvenhu/netpulse/backend/internal/scheduler"
	"github.com/tjorvenhu/netpulse/protocol"
)

// The seams of the admin API that the target registry, the scheduler and the
// coverage engine implement. The Go types of those packages have the JSON
// shapes of the API contract, so the adapters convert through JSON.

// plannerServices returns the registry, scheduler and coverage services of
// this process. Without the scheduler role they are built here and only
// answer requests: no loop runs, and a manual run takes the same advisory
// lock as the scheduler process.
func (a *app) plannerServices() (*scheduler.Service, *registry.Service, *coverage.Service) {
	if a.scheduler != nil {
		return a.scheduler, a.registry, a.coverage
	}
	var reg *registry.Service
	sched := scheduler.New(scheduler.Deps{Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "scheduler"), Now: a.clock.Now,
		Prepare: a.prepareRun(func() *registry.Service { return reg })})
	reg = registry.New(registry.Deps{Pool: a.pool, Logger: a.logger.With("module", "registry"), Now: a.clock.Now, Resolver: net.DefaultResolver})
	cov := coverage.New(coverage.Deps{Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "coverage"), Now: a.clock.Now})
	return sched, reg, cov
}

// wirePlanner sets the admin API seams.
func (a *app) wirePlanner(deps *adminapi.Deps) {
	sched, reg, cov := a.plannerServices()
	deps.Simulator = planSimulator{sched}
	deps.Scheduler = schedulerRunner{sched}
	deps.Coverage = coverageScorer{cov}
	deps.Validator = targetValidator{reg}
	deps.Explainer = schedulerExplainer{sched}
}

func convertJSON(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

type planSimulator struct{ s *scheduler.Service }

func (p planSimulator) Simulate(ctx context.Context, plan contract.MeasurementPlan) (contract.PlanSimulation, error) {
	var draft scheduler.MeasurementPlan
	if err := convertJSON(plan, &draft); err != nil {
		return contract.PlanSimulation{}, fmt.Errorf("simulate: %w", err)
	}
	sim, err := p.s.Simulate(ctx, draft)
	if err != nil {
		return contract.PlanSimulation{}, err
	}
	var out contract.PlanSimulation
	if err := convertJSON(sim, &out); err != nil {
		return contract.PlanSimulation{}, fmt.Errorf("simulate: %w", err)
	}
	return out, nil
}

type schedulerRunner struct{ s *scheduler.Service }

// manualRunTimeout bounds a run started over the API. The run survives a
// client that disconnects: a run cancelled halfway is wasted work.
const manualRunTimeout = 5 * time.Minute

func (r schedulerRunner) RunNow(ctx context.Context, trigger string) (uuid.UUID, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), manualRunTimeout)
	defer cancel()
	res, err := r.s.RunOnce(ctx, trigger)
	if err != nil {
		return uuid.Nil, err
	}
	switch res.Skipped {
	case "":
	case "disabled":
		return uuid.Nil, httpx.Conflict("The scheduler is disabled (scheduler.enabled).")
	case "emergency_stop":
		return uuid.Nil, httpx.Conflict("The emergency stop is active.")
	default:
		return uuid.Nil, httpx.Conflict("The run was skipped: " + res.Skipped + ".")
	}
	id, err := uuid.Parse(res.RunID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("scheduler run id %q: %w", res.RunID, err)
	}
	return id, nil
}

type schedulerExplainer struct{ s *scheduler.Service }

// Explain converts the explanation of the scheduler. Plans are named with
// the names the verdicts carry; a plan without a verdict keeps its ID only.
func (e schedulerExplainer) Explain(ctx context.Context, nodeID, targetID uuid.UUID) (adminapi.NodeExplanation, error) {
	ex, err := e.s.Explain(ctx, nodeID.String(), targetID.String())
	if err != nil {
		return adminapi.NodeExplanation{}, err
	}
	out := adminapi.NodeExplanation{NodeID: ex.NodeID, TargetID: ex.TargetID, Assigned: ex.Assigned, Summary: ex.Summary,
		Assignments: make([]core.ExplainedAssignment, 0, len(ex.Assignments)), Verdicts: make([]core.PlanVerdict, 0, len(ex.Verdicts))}
	names := map[string]string{}
	for _, v := range ex.Verdicts {
		pv := core.PlanVerdict{Assigned: v.Assigned, Code: v.Code, Text: v.Text}
		if v.PlanID != "" {
			pv.Plan = &contract.IDName{ID: v.PlanID, Name: v.PlanName}
			names[v.PlanID] = v.PlanName
		}
		out.Verdicts = append(out.Verdicts, pv)
	}
	for _, a := range ex.Assignments {
		ea := core.ExplainedAssignment{Plan: contract.IDName{ID: a.PlanID, Name: names[a.PlanID]}, MeasurementType: string(a.MeasurementType),
			IPVersion: a.IPVersion, Port: a.Port, IntervalSec: a.IntervalSec, Bucket: a.Bucket, Priority: a.Priority, Score: a.Score,
			Reasons: make([]contract.AssignmentReason, 0, len(a.Reasons))}
		if a.DistanceKm != nil {
			d := int64(*a.DistanceKm)
			ea.DistanceKm = &d
		}
		for _, r := range a.Reasons {
			ea.Reasons = append(ea.Reasons, contract.AssignmentReason{Code: r.Code, Text: r.Text, Weight: r.Weight})
		}
		out.Assignments = append(out.Assignments, ea)
	}
	return out, nil
}

type coverageScorer struct{ c *coverage.Service }

// Score sets score, components and gaps from the coverage engine. The totals
// stay those the API read, so that the page agrees with the rest of the API.
// The gaps are replaced, because they are what the score is computed from.
func (c coverageScorer) Score(ctx context.Context, report *contract.CoverageReport) error {
	computed, err := c.c.Report(ctx)
	if err != nil {
		return err
	}
	var out contract.CoverageReport
	if err := convertJSON(computed, &out); err != nil {
		return fmt.Errorf("coverage: %w", err)
	}
	report.Score, report.Components, report.Gaps = out.Score, out.Components, out.Gaps
	return nil
}

type targetValidator struct{ r *registry.Service }

func (v targetValidator) Validate(ctx context.Context, targetID uuid.UUID) (adminapi.TargetValidation, error) {
	t, err := v.r.Revalidate(ctx, targetID.String())
	if errors.Is(err, registry.ErrNotFound) {
		return adminapi.TargetValidation{}, httpx.NotFound("Target")
	}
	if err != nil {
		return adminapi.TargetValidation{}, err
	}
	checked := time.Now()
	if t.LastValidatedAt != nil {
		checked = *t.LastValidatedAt
	}
	return adminapi.TargetValidation{Status: t.ValidationStatus, Detail: t.ValidationDetail, CheckedAt: contract.T(checked)}, nil
}

// incidentDiagnostics turns a request of the incident engine into one
// scheduler request per target: the affected targets first, then the healthy
// comparison targets, until MaxJobs is used up. A target that is not
// measurable is skipped. It fails only when no target could be asked for.
type incidentDiagnostics struct{ s *scheduler.Service }

// diagnosticNodesPerTarget is the number of nodes one target gets at most.
const diagnosticNodesPerTarget = 8

func (d incidentDiagnostics) RequestDiagnostics(ctx context.Context, req incidents.DiagnosticsRequest) error {
	types := make([]protocol.MeasurementType, 0, len(req.Types))
	for _, t := range req.Types {
		types = append(types, protocol.MeasurementType(t))
	}
	asns := make([]int64, 0, len(req.AffectedASNs))
	for _, a := range req.AffectedASNs {
		asns = append(asns, int64(a))
	}
	perNode := max(1, len(types))
	if len(types) == 0 {
		perNode = 3 // the scheduler picks up to three types
	}
	remaining := req.MaxJobs
	if remaining <= 0 {
		remaining = diagnosticNodesPerTarget * perNode
	}
	var errs []error
	asked := 0
	for _, target := range append(append([]uuid.UUID(nil), req.TargetIDs...), req.ComparisonTargetIDs...) {
		nodes := min(diagnosticNodesPerTarget, remaining/perNode)
		if nodes < 1 {
			break
		}
		res, err := d.s.RequestDiagnostics(ctx, scheduler.DiagnosticRequest{
			IncidentID: req.IncidentID.String(), TargetID: target.String(), Types: types,
			AffectedCountries: req.AffectedCountries, AffectedASNs: asns, MaxNodes: nodes,
		})
		switch {
		case errors.Is(err, scheduler.ErrTargetNotMeasurable):
			continue
		case err != nil:
			errs = append(errs, err)
			continue
		}
		asked++
		remaining -= res.JobsCreated
	}
	if asked == 0 && len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}
