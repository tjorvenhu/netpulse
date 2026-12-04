// Package nodectl controls nodes through the database, which is the only
// channel between the APIs and the agent API: a new plan_version makes the
// agent fetch its plan, a protocol.Command appended to pending_commands is
// delivered with the next heartbeat.
//
// Rule for callers: whatever changes what a node may measure (pause, resume,
// status, limits, blocklist, target or plan state, emergency stop) bumps the
// plan version of the affected nodes in the same transaction.
package nodectl

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/protocol"
)

// maxPendingCommands bounds nodes.pending_commands for a node that never
// acknowledges: the oldest entries are dropped.
const maxPendingCommands = 32

func newVersion() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("nodectl: plan version: %w", err)
	}
	return id.String(), nil
}

// BumpPlan gives the nodes a fresh plan version. It returns the number of
// nodes changed.
func BumpPlan(ctx context.Context, q auth.Querier, nodeIDs ...uuid.UUID) (int64, error) {
	if len(nodeIDs) == 0 {
		return 0, nil
	}
	v, err := newVersion()
	if err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE nodes SET plan_version = $2, updated_at = now() WHERE id = ANY($1)`, nodeIDs, v)
	if err != nil {
		return 0, fmt.Errorf("nodectl: bump plan version: %w", err)
	}
	return tag.RowsAffected(), nil
}

// BumpAllPlans gives every node that can still fetch a plan a fresh version
// (settings change, blocklist change, emergency stop).
func BumpAllPlans(ctx context.Context, q auth.Querier) (int64, error) {
	v, err := newVersion()
	if err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE nodes SET plan_version = $1, updated_at = now() WHERE status NOT IN ('revoked', 'retired')`, v)
	if err != nil {
		return 0, fmt.Errorf("nodectl: bump all plan versions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// BumpPlansForTarget bumps the nodes that have an active assignment for the
// target (target enabled, disabled, approved, edited, merged).
func BumpPlansForTarget(ctx context.Context, q auth.Querier, targetID uuid.UUID) (int64, error) {
	v, err := newVersion()
	if err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE nodes SET plan_version = $2, updated_at = now()
		WHERE id IN (SELECT node_id FROM measurement_assignments WHERE target_id = $1 AND active)`, targetID, v)
	if err != nil {
		return 0, fmt.Errorf("nodectl: bump plan versions for target: %w", err)
	}
	return tag.RowsAffected(), nil
}

// BumpPlansForPlan bumps the nodes that have an active assignment of the
// measurement plan (plan activated, paused, edited).
func BumpPlansForPlan(ctx context.Context, q auth.Querier, planID uuid.UUID) (int64, error) {
	v, err := newVersion()
	if err != nil {
		return 0, err
	}
	tag, err := q.Exec(ctx, `UPDATE nodes SET plan_version = $2, updated_at = now()
		WHERE id IN (SELECT node_id FROM measurement_assignments WHERE plan_id = $1 AND active)`, planID, v)
	if err != nil {
		return 0, fmt.Errorf("nodectl: bump plan versions for plan: %w", err)
	}
	return tag.RowsAffected(), nil
}

// QueueCommand appends a command to pending_commands of the nodes. The
// vocabulary is closed (protocol.CommandType); reason is shown to the node
// operator in the agent log.
func QueueCommand(ctx context.Context, q auth.Querier, typ protocol.CommandType, reason string, nodeIDs ...uuid.UUID) (protocol.Command, error) {
	switch typ {
	case protocol.CmdPause, protocol.CmdResume, protocol.CmdEmergencyStop, protocol.CmdRefreshPlan, protocol.CmdReportCaps, protocol.CmdRevoked:
	default:
		return protocol.Command{}, fmt.Errorf("nodectl: unknown command type %q", typ)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return protocol.Command{}, fmt.Errorf("nodectl: command id: %w", err)
	}
	if len(reason) > 200 {
		reason = reason[:200]
	}
	cmd := protocol.Command{ID: id.String(), Type: typ, Reason: reason}
	if len(nodeIDs) == 0 {
		return cmd, nil
	}
	b, err := json.Marshal(cmd)
	if err != nil {
		return cmd, fmt.Errorf("nodectl: encode command: %w", err)
	}
	// Append, then keep the newest maxPendingCommands entries.
	_, err = q.Exec(ctx, `UPDATE nodes n SET updated_at = now(), pending_commands = (
			SELECT COALESCE(jsonb_agg(c ORDER BY ord), '[]'::jsonb) FROM (
				SELECT c, ord FROM jsonb_array_elements(n.pending_commands || $2::jsonb) WITH ORDINALITY AS t(c, ord)
				ORDER BY ord DESC LIMIT $3) last)
		WHERE n.id = ANY($1)`, nodeIDs, "["+string(b)+"]", maxPendingCommands)
	if err != nil {
		return cmd, fmt.Errorf("nodectl: queue command: %w", err)
	}
	return cmd, nil
}

// QueueCommandAll queues a command for every node that still talks to the
// controller (emergency stop and its reset).
func QueueCommandAll(ctx context.Context, q auth.Querier, typ protocol.CommandType, reason string) (protocol.Command, int, error) {
	rows, err := q.Query(ctx, `SELECT id FROM nodes WHERE status NOT IN ('revoked', 'retired')`)
	if err != nil {
		return protocol.Command{}, 0, fmt.Errorf("nodectl: list nodes: %w", err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return protocol.Command{}, 0, fmt.Errorf("nodectl: scan node: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return protocol.Command{}, 0, err
	}
	cmd, err := QueueCommand(ctx, q, typ, reason, ids...)
	return cmd, len(ids), err
}

// Pause pauses or resumes nodes: sets paused and paused_reason, queues the
// matching command and bumps the plan version.
func Pause(ctx context.Context, q auth.Querier, paused bool, reason string, nodeIDs ...uuid.UUID) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	if !paused {
		reason = ""
	}
	if _, err := q.Exec(ctx, `UPDATE nodes SET paused = $2, paused_reason = $3, updated_at = now() WHERE id = ANY($1)`, nodeIDs, paused, reason); err != nil {
		return fmt.Errorf("nodectl: set paused: %w", err)
	}
	typ := protocol.CmdResume
	if paused {
		typ = protocol.CmdPause
	}
	if _, err := QueueCommand(ctx, q, typ, reason, nodeIDs...); err != nil {
		return err
	}
	_, err := BumpPlan(ctx, q, nodeIDs...)
	return err
}

// SetStatus sets the lifecycle status of nodes with a reason and bumps the
// plan version. For revoked and retired it also revokes the node identities
// and queues the revoked command, so the agent stops for good, and ends the
// node's assignments and open jobs at once. The personal fields of such a
// node are cleared by the cleanup job 30 days later.
func SetStatus(ctx context.Context, q auth.Querier, status protocol.NodeStatus, reason string, nodeIDs ...uuid.UUID) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `UPDATE nodes SET status = $2, status_reason = $3, status_changed_at = now(), updated_at = now(),
			retired_at = CASE WHEN $2 = 'retired' THEN now() ELSE retired_at END,
			trust_level = CASE WHEN $2 = 'quarantined' THEN 'quarantined' WHEN $2 = 'revoked' THEN 'revoked' ELSE trust_level END
		WHERE id = ANY($1)`, nodeIDs, string(status), reason); err != nil {
		return fmt.Errorf("nodectl: set status: %w", err)
	}
	if status == protocol.NodeRevoked || status == protocol.NodeRetired {
		if _, err := q.Exec(ctx, `UPDATE node_identities SET revoked_at = now(), revoked_reason = $2 WHERE node_id = ANY($1) AND revoked_at IS NULL`, nodeIDs, reason); err != nil {
			return fmt.Errorf("nodectl: revoke identities: %w", err)
		}
		if _, err := QueueCommand(ctx, q, protocol.CmdRevoked, reason, nodeIDs...); err != nil {
			return err
		}
		if _, err := nodes.StopWork(ctx, q, time.Now(), nodeIDs...); err != nil {
			return err
		}
	}
	_, err := BumpPlan(ctx, q, nodeIDs...)
	return err
}

// Event writes a node_events row (kind admin_action, security, claim, ...).
func Event(ctx context.Context, q auth.Querier, nodeID uuid.UUID, kind, severity, message string, details map[string]any, actor *uuid.UUID) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("nodectl: event id: %w", err)
	}
	if details == nil {
		details = map[string]any{}
	}
	b, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("nodectl: event details: %w", err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO node_events (id, node_id, kind, severity, message, details, actor_user_id) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		id, nodeID, kind, severity, message, b, actor); err != nil {
		return fmt.Errorf("nodectl: write node event: %w", err)
	}
	return nil
}
