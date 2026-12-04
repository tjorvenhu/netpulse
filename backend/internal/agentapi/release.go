package agentapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/protocol"
)

// releaseHeartbeat records the update report of a heartbeat and returns the
// release offered to the node. It runs in the heartbeat transaction.
func (a *API) releaseHeartbeat(ctx context.Context, tx pgx.Tx, out *nodes.Outbox, id uuid.UUID, name, status string,
	req *protocol.HeartbeatRequest, now time.Time) (*releases.Offer, []releases.Change, error) {
	if a.d.Releases == nil {
		return nil, nil, nil
	}
	changes, err := a.d.Releases.Record(ctx, tx, out, id, name, req.Update, now)
	if err != nil {
		return nil, nil, err
	}
	offer, err := a.d.Releases.Offer(ctx, tx, releases.Node{
		ID: id, Version: clip(req.Agent.Version, 64), OS: clip(req.Agent.OS, 32), Arch: clip(req.Agent.Arch, 32),
		Channel: channel(req.Agent.Channel), Status: status,
	})
	if err != nil {
		return nil, nil, err
	}
	return offer, changes, nil
}

// handleRelease returns the release offered to the node with the artifact
// for its platform, as the last heartbeat stored the agent's description. The
// node is recorded as having fetched it: its update reports count for the
// rollout from now on.
func (a *API) handleRelease(w http.ResponseWriter, r *http.Request, n *authNode, _ []byte) {
	if a.d.Releases == nil {
		a.writeError(w, http.StatusNotFound, CodeNoRelease, "no release is available for this node", 0)
		return
	}
	ctx := r.Context()
	now := a.clock.Now()
	var offer *releases.Offer
	err := pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		node := releases.Node{ID: n.ID}
		err := tx.QueryRow(ctx, `SELECT status, agent_version, agent_os, agent_arch, agent_channel FROM nodes WHERE id = $1`, n.ID).
			Scan(&node.Status, &node.Version, &node.OS, &node.Arch, &node.Channel)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if offer, err = a.d.Releases.Offer(ctx, tx, node); err != nil || offer == nil {
			return err
		}
		return a.d.Releases.Fetched(ctx, tx, offer.RolloutID, n.ID, now)
	})
	if err != nil {
		a.internalError(w, r, "release lookup failed", err)
		return
	}
	if offer == nil {
		a.writeError(w, http.StatusNotFound, CodeNoRelease, "no release is available for this node", 0)
		return
	}
	a.writeJSON(w, http.StatusOK, offer.Release)
}
