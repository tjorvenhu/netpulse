package agentapi

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// MinRotationGap is the shortest time between two key rotations of a node. A
// rotation is a rare event; a node that rotates more often is broken or
// misused, and the history should not fill up with it.
const MinRotationGap = time.Hour

// AuditKeyRotated is the audit log action of a node key rotation.
const AuditKeyRotated = "node.key_rotated"

var (
	errRotationTooSoon   = errors.New("rotation too soon")
	errRotationKeyReused = errors.New("key reused")
	errRotationStale     = errors.New("signing key already replaced")
)

// handleRotateKey replaces the key of the node. The request is signed with the
// current key (checked by signed) and carries the new key with a proof made
// with it over the node, both keys and the timestamp and nonce of this
// request. The swap is one transaction: the old identity is revoked with the
// reason "rotated" and points to the new one, the new identity becomes the
// only valid key, and the rotation is written to node_key_rotations, the node
// events and the audit log. A key that any node ever used is refused.
func (a *API) handleRotateKey(w http.ResponseWriter, r *http.Request, n *authNode, body []byte) {
	var req protocol.RotateKeyRequest
	if err := json.Unmarshal(body, &req); err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request is not valid JSON", 0)
		return
	}
	newPub, err := protocol.DecodePublicKey(req.NewPublicKey)
	if err != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "new_public_key is not an Ed25519 key", 0)
		return
	}
	if newPub.Equal(n.IdentityKey) {
		a.writeError(w, http.StatusConflict, CodeKeyReused, "the new key is the current key", 0)
		return
	}
	proof := protocol.RotateKeyProofMessage(a.cfg.Audience, n.ID.String(), protocol.EncodePublicKey(n.IdentityKey),
		req.NewPublicKey, n.TimestampMs, n.Nonce)
	if protocol.Verify(newPub, proof, req.Proof) != nil {
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "proof of possession of the new key does not verify for this controller, node and request", 0)
		return
	}
	now := a.clock.Now()
	resp, wait, err := a.rotateKey(r.Context(), n, newPub, now)
	switch {
	case err == nil:
		a.logger.InfoContext(r.Context(), "node key rotated", "node", n.Name,
			"old_fingerprint", protocol.KeyFingerprint(n.IdentityKey), "new_fingerprint", resp.KeyFingerprint)
		a.writeJSON(w, http.StatusOK, resp)
	case errors.Is(err, errRotationTooSoon):
		a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "the key of this node was rotated less than an hour ago", retrySeconds(wait))
	case errors.Is(err, errRotationKeyReused):
		a.writeError(w, http.StatusConflict, CodeKeyReused, "the new key is or was in use, generate another one", 0)
	case errors.Is(err, errRotationStale):
		a.writeError(w, http.StatusUnauthorized, CodeKeyReplaced, "this key was replaced by a key rotation, sign with the new key", 0)
	case errors.Is(err, errIdentityRevoked):
		a.writeError(w, http.StatusForbidden, CodeRevoked, "the identity of this node was revoked", 0)
	default:
		a.internalError(w, r, "key rotation failed", err)
	}
}

func (a *API) rotateKey(ctx context.Context, n *authNode, newPub ed25519.PublicKey, now time.Time) (*protocol.RotateKeyResponse, time.Duration, error) {
	oldFP, newFP := protocol.KeyFingerprint(n.IdentityKey), protocol.KeyFingerprint(newPub)
	newID := platform.NewID()
	var wait time.Duration
	err := pgx.BeginFunc(ctx, a.d.Pool, func(tx pgx.Tx) error {
		// The node row serializes rotations, revocations and deregistration
		// of one node.
		var status, version string
		if err := tx.QueryRow(ctx, "SELECT status, agent_version FROM nodes WHERE id = $1 FOR UPDATE", n.ID).Scan(&status, &version); err != nil {
			return err
		}
		if status == string(protocol.NodeRevoked) || status == string(protocol.NodeRetired) {
			return errIdentityRevoked
		}
		var revokedAt *time.Time
		if err := tx.QueryRow(ctx, "SELECT revoked_at FROM node_identities WHERE id = $1", n.IdentityID).Scan(&revokedAt); err != nil {
			return err
		}
		if revokedAt != nil {
			// Another rotation signed with the same key won.
			return errRotationStale
		}
		var last *time.Time
		if err := tx.QueryRow(ctx, "SELECT max(rotated_at) FROM node_key_rotations WHERE node_id = $1", n.ID).Scan(&last); err != nil {
			return err
		}
		if last != nil && now.Sub(*last) < MinRotationGap {
			wait = last.Add(MinRotationGap).Sub(now)
			return errRotationTooSoon
		}
		var used bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM node_identities WHERE public_key = $1)", []byte(newPub)).Scan(&used); err != nil {
			return err
		}
		if used {
			return errRotationKeyReused
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_identities (id, node_id, public_key, fingerprint, created_at, last_used_at)
			VALUES ($1, $2, $3, $4, $5, $5)`, newID, n.ID, []byte(newPub), newFP, now); err != nil {
			if nodes.IsUniqueViolation(err, "node_identities_public_key_key") {
				return errRotationKeyReused
			}
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE node_identities SET revoked_at = $2, revoked_reason = 'rotated', replaced_by = $3
			WHERE id = $1`, n.IdentityID, now, newID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_key_rotations (id, node_id, old_identity_id, new_identity_id, old_fingerprint, new_fingerprint, agent_version, rotated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			platform.NewID(), n.ID, n.IdentityID, newID, oldFP, newFP, version, now); err != nil {
			return err
		}
		details := map[string]any{"old_fingerprint": oldFP, "new_fingerprint": newFP, "agent_version": version}
		if err := nodes.RecordEvent(ctx, tx, nil, "", nodes.Event{
			NodeID: n.ID, Name: n.Name, At: now, Kind: nodes.KindSecurity, Severity: "info",
			Message: "Node key rotated by the agent.", Details: details,
		}); err != nil {
			return err
		}
		raw, err := json.Marshal(details)
		if err != nil {
			return err
		}
		// The actor is the node. No address is stored: the node row
		// already holds the last one, and the audit log keeps longer.
		_, err = tx.Exec(ctx, `
			INSERT INTO audit_logs (id, at, actor_type, actor_id, actor_label, action, entity_type, entity_id, details)
			VALUES ($1, $2, 'node', $3, $4, $5, 'node', $6, $7)`,
			platform.NewID(), now, n.ID, n.Name, AuditKeyRotated, n.ID.String(), raw)
		return err
	})
	if err != nil {
		return nil, wait, err
	}
	return &protocol.RotateKeyResponse{NodeID: n.ID.String(), KeyFingerprint: newFP, RotatedAt: now.UTC(), ServerTime: now}, 0, nil
}
