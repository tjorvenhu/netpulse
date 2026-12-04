package adminapi

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

type fakeExplainer struct{ node, target uuid.UUID }

func (f *fakeExplainer) Explain(_ context.Context, node, target uuid.UUID) (NodeExplanation, error) {
	f.node, f.target = node, target
	return NodeExplanation{NodeID: node.String(), TargetID: target.String(), Assigned: true, Summary: "Assigned by plan Roots.",
		Assignments: []core.ExplainedAssignment{{Plan: contract.IDName{ID: "p1", Name: "Roots"}, MeasurementType: "ping", IPVersion: 4,
			Reasons: []contract.AssignmentReason{{Code: "distance", Text: "Near the target.", Weight: 0.4}}}},
		Verdicts: []core.PlanVerdict{{Plan: &contract.IDName{ID: "p1", Name: "Roots"}, Assigned: true, Code: "assigned", Text: "Assigned."}}}, nil
}

func TestExplainRoute(t *testing.T) {
	fake := &fakeExplainer{}
	e := newEnv(t, withWorld(), withDeps(func(d *Deps) { d.Explainer = fake }))
	node, target := e.world.Nodes[0].ID, e.world.Targets[0].ID
	path := "/nodes/" + node.String() + "/explain?target=" + target.String()

	var ex NodeExplanation
	e.get(path).data(t, &ex)
	if fake.node != node || fake.target != target || !ex.Assigned || ex.Assignments[0].Plan.Name != "Roots" || ex.Verdicts[0].Plan == nil {
		t.Fatalf("explanation %+v", ex)
	}

	cases := []struct {
		name, path string
		role       auth.Role
		status     int
		code       string
	}{
		{"target missing", "/nodes/" + node.String() + "/explain", auth.RoleAnalyst, 400, "validation"},
		{"target not a UUID", "/nodes/" + node.String() + "/explain?target=x", auth.RoleAnalyst, 400, "validation"},
		{"unknown node", "/nodes/" + uuid.NewString() + "/explain?target=" + target.String(), auth.RoleAnalyst, 404, "not_found"},
		{"unknown target", "/nodes/" + node.String() + "/explain?target=" + uuid.NewString(), auth.RoleAnalyst, 404, "not_found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if res := e.do("GET", c.path, c.role, nil); res.status != c.status || res.code() != c.code {
				t.Fatalf("%d %s", res.status, res.raw)
			}
		})
	}

	unwired := newEnv(t)
	if res := unwired.do("GET", "/nodes/"+uuid.NewString()+"/explain?target="+uuid.NewString(), auth.RoleAnalyst, nil); res.status != 503 {
		t.Fatalf("without an explainer: %d %s", res.status, res.raw)
	}
}
