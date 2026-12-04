package scheduler

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// draftPlanID is the ID a plan gets in a simulation when it has none yet.
const draftPlanID = "00000000-0000-7000-8000-00000000d7af"

const (
	simulationSample       = 20
	simulationListLimit    = 100
	simulationWarningLimit = 20
)

// PlanSimulation is the answer of POST /api/admin/v1/plans/simulate (the
// PlanSimulation shape of the API contract): what a plan would cause if it
// were active now.
type PlanSimulation struct {
	Targets                    int                `json:"targets"`
	Nodes                      int                `json:"nodes"`
	Assignments                int                `json:"assignments"`
	RequestsPerMin             float64            `json:"requests_per_min"`
	EstimatedBytesDay          int64              `json:"estimated_bytes_day"`
	PerTargetMaxRequestsPerMin float64            `json:"per_target_max_requests_per_min"`
	TargetsOverBudget          []TargetOverBudget `json:"targets_over_budget"`
	NodesOverBudget            []NodeOverBudget   `json:"nodes_over_budget"`
	Sample                     []NodeAssignment   `json:"sample"`
	Warnings                   []string           `json:"warnings"`
}

// TargetOverBudget is a target whose request budget does not cover what the
// plans ask for. BudgetPerMin is the budget of recurring measurements, that
// is max_requests_per_min minus the diagnostic reserve.
type TargetOverBudget struct {
	TargetID        string  `json:"target_id"`
	Name            string  `json:"name"`
	RequestedPerMin float64 `json:"requested_per_min"`
	BudgetPerMin    float64 `json:"budget_per_min"`
}

// NodeOverBudget is a node that would take more of the plan if its budget
// allowed it.
type NodeOverBudget struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// NodeAssignment is the NodeAssignment shape of the API contract. LastResult
// and SuccessRate1h come from the measurement store and are filled by the API
// layer; the scheduler leaves them empty.
type NodeAssignment struct {
	ID              string                   `json:"id"`
	Target          AssignmentTarget         `json:"target"`
	Plan            AssignmentPlan           `json:"plan"`
	MeasurementType protocol.MeasurementType `json:"measurement_type"`
	IPVersion       int                      `json:"ip_version"`
	IntervalSec     int                      `json:"interval_sec"`
	Bucket          string                   `json:"bucket"`
	Priority        int                      `json:"priority"`
	DistanceKm      *int                     `json:"distance_km"`
	Score           float64                  `json:"score"`
	Reasons         []Reason                 `json:"reasons"`
	LastResult      *AssignmentLastResult    `json:"last_result"`
	SuccessRate1h   *float64                 `json:"success_rate_1h"`
	// NodeID is not part of the contract shape. It tells the reader of a
	// simulation sample which node the row belongs to.
	NodeID string `json:"node_id,omitempty"`
}

type AssignmentTarget struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Category string `json:"category"`
}

type AssignmentPlan struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type AssignmentLastResult struct {
	At        time.Time `json:"at"`
	Success   bool      `json:"success"`
	LatencyMs *float64  `json:"latency_ms"`
	Error     string    `json:"error_class"`
}

// SimulatePlan plans the world as if the draft were active and reports what
// the draft causes. A draft with the ID of an existing plan replaces that
// plan, so an edit can be simulated before it is saved. The function is pure:
// it runs the same planner as a real run on the same input, so its numbers are
// the ones the next run produces once the plan is activated.
func SimulatePlan(in Input, draft MeasurementPlan) PlanSimulation {
	sim := PlanSimulation{
		TargetsOverBudget: []TargetOverBudget{}, NodesOverBudget: []NodeOverBudget{},
		Sample: []NodeAssignment{}, Warnings: []string{},
	}
	if draft.ID == "" {
		draft.ID = draftPlanID
	}
	wasStatus := draft.Status
	draft.Status = "active"
	plans := make([]MeasurementPlan, 0, len(in.Plans)+1)
	replaced := false
	for _, pl := range in.Plans {
		if pl.ID == draft.ID {
			plans = append(plans, draft)
			replaced = true
			continue
		}
		plans = append(plans, pl)
	}
	if !replaced {
		plans = append(plans, draft)
	}
	in.Plans = plans

	p := newPlanner(&in, nil)
	if p.set.EmergencyStop {
		sim.Warnings = append(sim.Warnings, "Emergency stop is active: no plan makes assignments until it is lifted. The numbers below would apply afterwards.")
		in.Settings.EmergencyStop = false
		p = newPlanner(&in, nil)
	}
	if !p.set.Enabled {
		sim.Warnings = append(sim.Warnings, "The scheduler is switched off (scheduler.enabled): the plan has no effect until it is switched on.")
	}
	out := p.run()

	pIdx, planned := p.planIdx[draft.ID]
	if !planned {
		// The planner refused the plan as a whole and said why.
		prefix := fmt.Sprintf("Plan %q:", draft.Name)
		for _, w := range out.Warnings {
			if len(w) >= len(prefix) && w[:len(prefix)] == prefix {
				sim.Warnings = append(sim.Warnings, w)
			}
		}
		if len(sim.Warnings) == 0 {
			sim.Warnings = append(sim.Warnings, "The plan cannot be planned as it is.")
		}
		return sim
	}
	pi := &p.plans[pIdx]

	nodes := map[string]struct{}{}
	targets := map[string]struct{}{}
	perTarget := map[string]float64{}
	names := map[string]*Target{}
	for i := range in.Targets {
		names[in.Targets[i].ID] = &in.Targets[i]
	}
	for i := range out.Assignments {
		a := &out.Assignments[i]
		if a.PlanID != draft.ID {
			continue
		}
		cost := EstimateCost(a.MeasurementType, a.Params)
		rpm := cost.PerMinute(a.IntervalSec)
		sim.Assignments++
		sim.RequestsPerMin += rpm
		sim.EstimatedBytesDay += cost.PerDay(a.IntervalSec)
		nodes[a.NodeID] = struct{}{}
		targets[a.TargetID] = struct{}{}
		perTarget[a.TargetID] += rpm
		if len(sim.Sample) < simulationSample {
			na := NodeAssignment{
				ID: a.ID, NodeID: a.NodeID, Plan: AssignmentPlan{ID: draft.ID, Name: draft.Name},
				MeasurementType: a.MeasurementType, IPVersion: a.IPVersion, IntervalSec: a.IntervalSec,
				Bucket: a.Bucket, Priority: a.Priority, DistanceKm: a.DistanceKm, Score: a.Score, Reasons: a.Reasons,
			}
			if t := names[a.TargetID]; t != nil {
				na.Target = AssignmentTarget{ID: t.ID, Name: t.Name, Host: t.Host, Category: t.Category}
			}
			sim.Sample = append(sim.Sample, na)
		}
	}
	sim.Nodes, sim.Targets = len(nodes), len(targets)
	sim.RequestsPerMin = round3(sim.RequestsPerMin)
	for _, rpm := range perTarget {
		sim.PerTargetMaxRequestsPerMin = math.Max(sim.PerTargetMaxRequestsPerMin, rpm)
	}
	sim.PerTargetMaxRequestsPerMin = round3(sim.PerTargetMaxRequestsPerMin)

	// Targets the plan applies to whose budget does not cover all plans.
	selected, unobserved := 0, 0
	for i := range p.pairs {
		pr := &p.pairs[i]
		if pr.plan != pIdx {
			continue
		}
		selected++
		if len(pr.chosen) == 0 {
			unobserved++
		}
		ti := &p.targets[pr.target]
		if ti.requested > ti.rpmLimit+budgetEps && len(sim.TargetsOverBudget) < simulationListLimit {
			sim.TargetsOverBudget = append(sim.TargetsOverBudget, TargetOverBudget{
				TargetID: ti.t.ID, Name: ti.t.Name, RequestedPerMin: round3(ti.requested), BudgetPerMin: round3(ti.rpmLimit),
			})
		}
	}
	sort.Slice(sim.TargetsOverBudget, func(a, b int) bool { return sim.TargetsOverBudget[a].TargetID < sim.TargetsOverBudget[b].TargetID })

	// Nodes that may run the plan and refused work for lack of budget.
	eligible := 0
	for _, nIdx := range p.active {
		if !pi.planOK[nIdx] && !pi.refOK[nIdx] {
			continue
		}
		eligible++
		ni := &p.nodes[nIdx]
		var dims []string
		for d, hit := range ni.exhausted {
			if hit {
				dims = append(dims, dimNames[d])
			}
		}
		if len(dims) > 0 && len(sim.NodesOverBudget) < simulationListLimit {
			sim.NodesOverBudget = append(sim.NodesOverBudget, NodeOverBudget{
				NodeID: ni.n.ID, Name: ni.n.Name, Reason: "The node's budget is used up: " + joinWords(dims) + ".",
			})
		}
	}

	// Warnings, most important first.
	switch {
	case selected == 0:
		sim.Warnings = append(sim.Warnings, "The plan selects no approved target that offers "+string(draft.MeasurementType)+".")
	case eligible == 0:
		sim.Warnings = append(sim.Warnings, "No available node may run this plan (capabilities, trust level, operator rules or node selector).")
	case unobserved > 0:
		sim.Warnings = append(sim.Warnings, fmt.Sprintf("%d of %d selected targets would get no observer.", unobserved, selected))
	}
	limited := 0
	for _, ev := range out.RateLimited {
		if ev.PlanID == draft.ID {
			limited += ev.Wanted - ev.Granted
		}
	}
	if limited > 0 {
		sim.Warnings = append(sim.Warnings, fmt.Sprintf("%d observers were not assigned because a target budget (max_requests_per_min or max_nodes) would be exceeded.", limited))
	}
	displaced := 0
	for i := range out.Diff.Removed {
		if out.Diff.Removed[i].PlanID != draft.ID {
			displaced++
		}
	}
	if displaced > 0 {
		sim.Warnings = append(sim.Warnings, fmt.Sprintf("Activating the plan would move %d existing assignments of other plans.", displaced))
	}
	if wasStatus != "" && wasStatus != "active" {
		sim.Warnings = append(sim.Warnings, fmt.Sprintf("The plan is %s: nothing is assigned until it is set to active.", wasStatus))
	}
	prefix := fmt.Sprintf("Plan %q:", draft.Name)
	for _, w := range out.Warnings {
		if len(sim.Warnings) >= simulationWarningLimit {
			break
		}
		if len(w) >= len(prefix) && w[:len(prefix)] == prefix {
			sim.Warnings = append(sim.Warnings, w)
		}
	}
	return sim
}

func joinWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	out := words[0]
	for i := 1; i < len(words)-1; i++ {
		out += ", " + words[i]
	}
	return out + " and " + words[len(words)-1]
}
