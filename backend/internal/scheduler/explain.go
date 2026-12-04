package scheduler

import (
	"fmt"
	"sort"
)

// Explanation answers "does node X measure target Y, and if not, why not".
type Explanation struct {
	NodeID   string `json:"node_id"`
	TargetID string `json:"target_id"`
	Assigned bool   `json:"assigned"`
	// Summary is one sentence for the list view.
	Summary string `json:"summary"`
	// Assignments are the node's planned measurements of the target, with
	// their positive reasons.
	Assignments []Assignment `json:"assignments"`
	// Verdicts has one entry per plan that was looked at, or a single entry
	// without a plan when the answer does not depend on the plan (node
	// offline, target disabled, emergency stop).
	Verdicts []PlanVerdict `json:"verdicts"`
}

// PlanVerdict is the outcome for one plan. Code is one of the Verdict
// constants.
type PlanVerdict struct {
	PlanID   string `json:"plan_id,omitempty"`
	PlanName string `json:"plan_name,omitempty"`
	Assigned bool   `json:"assigned"`
	Code     string `json:"code"`
	Text     string `json:"text"`
}

// trace records what the planner decided for one (node, target) pair.
type trace struct {
	node, target int32
	plans        map[int32]*planTrace
}

type planTrace struct {
	rejects      []verdict
	wasCandidate bool
	inPool       bool
	candidates   int
	poolSize     int
	granted      int
	budgetCut    int
	picked       int
	assignment   *Assignment
	finalScore   float64
	asnDup       bool
	subnetDup    bool
}

func (t *trace) plan(plan int32) *planTrace {
	pt, ok := t.plans[plan]
	if !ok {
		pt = &planTrace{}
		t.plans[plan] = pt
	}
	return pt
}

func (t *trace) begin(plan int32, pass int) {
	pt := t.plan(plan)
	if pass == 2 {
		// Pass 2 looks at the node again with a wider budget: only its
		// outcome matters.
		pt.rejects = nil
	}
}

func (t *trace) reject(plan int32, _ int, v verdict) {
	pt := t.plan(plan)
	pt.rejects = append(pt.rejects, v)
}

func (t *trace) pool(plan int32, _ int, cands, pool []cand, granted, budgetCut int) {
	pt := t.plan(plan)
	pt.candidates, pt.poolSize, pt.granted, pt.budgetCut = len(cands), len(pool), granted, budgetCut
	pt.wasCandidate, pt.inPool = false, false
	for i := range cands {
		if cands[i].node == t.node {
			pt.wasCandidate = true
			break
		}
	}
	for i := range pool {
		if pool[i].node == t.node {
			pt.inPool = true
			break
		}
	}
}

func (t *trace) picked(plan int32, _ int, a Assignment) {
	pt := t.plan(plan)
	pt.assignment = &a
}

func (t *trace) done(plan int32, _ int, pool []cand, picked int, score func(*cand) marginal) {
	pt := t.plan(plan)
	pt.picked += picked
	if pt.assignment != nil {
		return
	}
	for i := range pool {
		if pool[i].node == t.node && !pool[i].taken {
			m := score(&pool[i])
			pt.finalScore, pt.asnDup, pt.subnetDup = m.score, m.asnDup, m.subnetDup
		}
	}
}

// ExplainPair runs the planner on the input and reports what it decided for
// one node and one target. It is pure, like Plan.
func ExplainPair(in Input, nodeID, targetID string) Explanation {
	ex := Explanation{NodeID: nodeID, TargetID: targetID, Assignments: []Assignment{}, Verdicts: []PlanVerdict{}}
	general := func(code, text string) Explanation {
		ex.Summary = text
		ex.Verdicts = append(ex.Verdicts, PlanVerdict{Code: code, Text: text})
		return ex
	}
	tr := &trace{node: -1, target: -1, plans: map[int32]*planTrace{}}
	p := newPlanner(&in, tr)
	if p.set.EmergencyStop {
		return general(VerdictEmergencyStop, "Emergency stop is active: the scheduler makes no assignments.")
	}
	p.prepareNodes()
	p.prepareTargets()
	nIdx, okN := p.nodeIdx[nodeID]
	tIdx, okT := p.targetIdx[targetID]
	if !okN {
		return general(VerdictNodeUnknown, "The node does not exist.")
	}
	if !okT {
		return general(VerdictTargetUnknown, "The target does not exist.")
	}
	tr.node, tr.target = nIdx, tIdx
	ni, ti := &p.nodes[nIdx], &p.targets[tIdx]
	if !ti.t.Measurable() {
		switch {
		case ti.t.Status != "approved":
			return general(VerdictTargetNotMeasurable, fmt.Sprintf("The target is not approved (status %s).", ti.t.Status))
		case !ti.t.Enabled:
			return general(VerdictTargetNotMeasurable, "The target is disabled.")
		case ti.t.Blocked:
			return general(VerdictTargetNotMeasurable, "The target is on the blocklist.")
		default:
			return general(VerdictTargetNotMeasurable, "The target fails validation and is not measured until that is fixed.")
		}
	}
	p.preparePlans()
	p.preparePairs()
	p.indexCurrent()
	for i := range p.pairs {
		p.planPair(int32(i), 1)
	}
	for i := range p.pairs {
		if p.pairs[i].shortBy > 0 {
			p.planPair(int32(i), 2)
		}
	}

	// Carried assignments are not traced by planPair: read them from the result.
	for i := range p.assignments {
		a := &p.assignments[i]
		if a.NodeID == nodeID && a.TargetID == targetID {
			ex.Assignments = append(ex.Assignments, *a)
		}
	}
	sortAssignments(ex.Assignments)
	assignedBy := map[string]*Assignment{}
	for i := range ex.Assignments {
		assignedBy[ex.Assignments[i].PlanID] = &ex.Assignments[i]
	}
	ex.Assigned = len(ex.Assignments) > 0

	if ni.avail != availActive && !ex.Assigned {
		return general(VerdictNodeNotEligible, ni.availV.text)
	}

	selecting := 0
	for pIdx := range p.plans {
		pi := &p.plans[pIdx]
		pv := PlanVerdict{PlanID: pi.p.ID, PlanName: pi.p.Name}
		if a, ok := assignedBy[pi.p.ID]; ok {
			selecting++
			pv.Assigned, pv.Code = true, VerdictAssigned
			pv.Text = fmt.Sprintf("Assigned: %s every %d s.", a.MeasurementType, a.IntervalSec)
			if len(a.Reasons) > 0 {
				pv.Text += " " + a.Reasons[0].Text
			}
			ex.Verdicts = append(ex.Verdicts, pv)
			continue
		}
		prIdx, ok := p.pairIdx[[2]int32{int32(pIdx), tIdx}]
		if !ok {
			_, v := p.pairFor(int32(pIdx), tIdx)
			pv.Code, pv.Text = VerdictPlanSkipsTarget, v.text
			ex.Verdicts = append(ex.Verdicts, pv)
			continue
		}
		selecting++
		pr := &p.pairs[prIdx]
		v := p.explainPair(pi, pr, ni, ti, tr.plans[int32(pIdx)])
		pv.Code, pv.Text = v.code, v.text
		ex.Verdicts = append(ex.Verdicts, pv)
	}
	// Plans that are not active are listed last, for completeness.
	var inactive []PlanVerdict
	for i := range in.Plans {
		pl := &in.Plans[i]
		if pl.Status == "active" {
			continue
		}
		if matchesTargetSelector(ti.t, &pl.TargetSelector) {
			inactive = append(inactive, PlanVerdict{PlanID: pl.ID, PlanName: pl.Name, Code: VerdictPlanNotActive, Text: fmt.Sprintf("Plan %q is %s.", pl.Name, pl.Status)})
		}
	}
	sort.Slice(inactive, func(a, b int) bool { return inactive[a].PlanID < inactive[b].PlanID })
	ex.Verdicts = append(ex.Verdicts, inactive...)

	switch {
	case ex.Assigned:
		ex.Summary = fmt.Sprintf("The node measures the target with %d of %d applicable plans.", len(ex.Assignments), selecting)
	case selecting == 0:
		ex.Summary = "No active plan selects this target."
		ex.Verdicts = append([]PlanVerdict{{Code: VerdictNoPlan, Text: ex.Summary}}, ex.Verdicts...)
	default:
		// The first verdict of a plan that selects the target is the summary.
		for _, pv := range ex.Verdicts {
			if pv.Code != VerdictPlanSkipsTarget && pv.Code != VerdictPlanNotActive {
				ex.Summary = pv.Text
				break
			}
		}
	}
	return ex
}

// explainPair turns the trace of one plan into a verdict for a pair without
// an assignment.
func (p *planner) explainPair(pi *planInfo, pr *pairInfo, ni *nodeInfo, ti *targetInfo, pt *planTrace) verdict {
	if ni.avail != availActive {
		return ni.availV
	}
	if v := supportsType(&ni.n.Capabilities, pi.p.MeasurementType, pr.params); !v.ok() {
		return v
	}
	if v := operatorAllowsType(ni.n, pi.p.MeasurementType, pi.p.Bucket); !v.ok() {
		return v
	}
	if v := throughputBudgetAllows(ni.n, pi.p.MeasurementType, pr.params); !v.ok() {
		return v
	}
	if v := matchesNodeSelector(ni.n, &pi.p.NodeSelector); !v.ok() {
		return v
	}
	if v := trustAllows(ni.n, pi.p, referenceTarget(ti.t)); !v.ok() {
		return v
	}
	// What does not depend on the run is checked directly: a regional pair
	// only visits the nodes around the target, so a node far away leaves no
	// trace.
	if !p.familyOK(ni, ti) {
		return verdict{VerdictNoAddressFamily, fmt.Sprintf("The target needs IPv%d and the node does not have it.", ti.t.IPVersion)}
	}
	if v := operatorAllowsCategory(ni.n, ti.t.Category); !v.ok() {
		return v
	}
	if ti.t.AnchorNodeID != "" && ti.t.AnchorNodeID == ni.n.ID {
		return verdict{VerdictSelfMeasurement, "The target is this node's own anchor endpoint."}
	}
	farKm := -1.0
	if !pr.spread {
		_, d, inside := p.proximity(pr, ni, ti)
		if !inside {
			if d >= 0 {
				return verdict{VerdictTooFar, fmt.Sprintf("The node is %.0f km from the target, the plan allows %.0f km.", d, pr.hardKm)}
			}
			return verdict{VerdictTooFar, "The node's position is unknown and it is not in the target's country, so the plan's distance limit cannot be met."}
		}
		if d > pr.softKm {
			farKm = d
		}
	}
	if pt == nil {
		pt = &planTrace{}
	}
	chosen := len(pr.chosen)
	if len(pt.rejects) > 0 {
		return pt.rejects[0]
	}
	if pt.wasCandidate && pt.granted == 0 && pt.budgetCut > 0 {
		return verdict{VerdictTargetBudget, fmt.Sprintf("The target's request budget (%d per minute across all nodes) is used up, so no further observer was added.", ti.t.MaxRequestsPerMin)}
	}
	if pt.asnDup || pt.subnetDup {
		return verdict{VerdictSameNetwork, fmt.Sprintf("Another node in AS%d already observes this target. Several nodes in one network count as one perspective, so %d other nodes were preferred.", ni.n.ASN, chosen)}
	}
	if pt.wasCandidate && !pt.inPool {
		return verdict{VerdictBetterPerspectives, fmt.Sprintf("The node was one of %d candidates but did not reach the short list of %d: a better placed node of the same network or region was preferred.", pt.candidates, pt.poolSize)}
	}
	if pt.wasCandidate {
		text := fmt.Sprintf("The plan wants %d observers and %d better perspectives were chosen from %d candidates (this node scored %.2f).", pi.p.NodesPerTarget, chosen, pt.candidates, pt.finalScore)
		if pt.budgetCut > 0 {
			text += fmt.Sprintf(" The target's request budget allowed %d fewer observers than the plan wanted.", pt.budgetCut)
		}
		return verdict{VerdictBetterPerspectives, text}
	}
	if farKm >= 0 {
		return verdict{VerdictBetterPerspectives, fmt.Sprintf("The node is %.0f km from the target. Enough nodes inside the regional coverage area of %.0f km were available.", farKm, pr.softKm)}
	}
	if chosen >= pi.p.NodesPerTarget {
		return verdict{VerdictBetterPerspectives, fmt.Sprintf("The plan already has its %d observers for this target.", pi.p.NodesPerTarget)}
	}
	return verdict{VerdictBetterPerspectives, "The node was not considered for this target in this run."}
}
