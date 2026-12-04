package adminapi

import (
	"net/http"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

func (a *API) mountExplain(rt *httpx.Router) {
	route(rt, "GET", "/nodes/{id}/explain", auth.PermNodesRead, a.explainPair, httpx.Doc{
		Summary: "Why a node measures a target, or why not: the scheduler plans the current state for the pair without writing anything",
		Tag:     tagNodes, Query: []string{"target"}, Response: NodeExplanation{}, Needs: "Explainer"})
}

func (a *API) explainPair(w http.ResponseWriter, r *http.Request) error {
	if a.d.Explainer == nil {
		return core.NotWired("The scheduler", "Explainer")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	target := q.UUID("target")
	if target == nil && q.Err() == nil {
		q.Fail("target", "is required")
	}
	if err := q.Err(); err != nil {
		return err
	}
	ctx := r.Context()
	node, err := requireNode(ctx, pool, r)
	if err != nil {
		return err
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM targets WHERE id = $1)`, *target).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("Target")
	}
	ex, err := a.d.Explainer.Explain(ctx, node, *target)
	if err != nil {
		return err
	}
	return httpx.OK(w, ex, a.d.Meta())
}
