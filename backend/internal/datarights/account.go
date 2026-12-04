package datarights

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/organizations"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	// DeletedUserLabel replaces the email address in audit rows that
	// outlive the account.
	DeletedUserLabel = "deleted user"
	retireReason     = "owner account deleted"
	// PauseReason marks the nodes paused for a pending deletion. Only nodes
	// that still carry it are resumed when the deletion is cancelled.
	PauseReason      = "owner requested account deletion"
	orgDeletedReason = "organization deleted"
)

// accountDeletion queues the erasures of a deleted account. It is not the
// person: the audit rows must not point to the account that goes.
var accountDeletion = Actor{Type: auth.ActorSystem, Label: "account deletion"}

// ErrStaffAccount refuses a deletion of a staff account through the
// contributor routes: otherwise the last super administrator could delete
// itself. Staff accounts are removed by an administrator.
var ErrStaffAccount = httpx.Forbidden("Accounts with a staff role cannot delete themselves. Ask an administrator to remove the account.")

// ErrNoAccount answers for an account that is gone.
var ErrNoAccount = httpx.NotFound("Account")

var errSharedOrganization = httpx.Conflict("You own an organization with other members. Transfer the ownership or delete the organization first.")

// Scheduled is the state of a requested deletion.
type Scheduled struct {
	RequestedAt time.Time
	ScheduledAt time.Time
	NodesPaused int
	// Already is true when the deletion had been requested before; nothing
	// changed then.
	Already bool
}

// RequestDeletion marks a contributor account for deletion at at+grace,
// inside tx: every session ends, the nodes that measure are paused (and
// remembered, so that a cancellation resumes exactly those), and the
// request is audited. erase asks the final deletion to erase the stored
// measurements of every node of the account. The caller mails the
// confirmation with a cancel link.
func RequestDeletion(ctx context.Context, tx pgx.Tx, userID uuid.UUID, at time.Time, grace time.Duration, erase bool, actor Actor) (Scheduled, error) {
	var role string
	var requested, scheduled *time.Time
	err := tx.QueryRow(ctx, `SELECT role, deletion_requested_at, deletion_scheduled_at FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).
		Scan(&role, &requested, &scheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Scheduled{}, ErrNoAccount
	}
	if err != nil {
		return Scheduled{}, fmt.Errorf("datarights: lock user: %w", err)
	}
	if role != string(auth.RoleContributor) {
		return Scheduled{}, ErrStaffAccount
	}
	if requested != nil && scheduled != nil {
		return Scheduled{RequestedAt: *requested, ScheduledAt: *scheduled, Already: true}, nil
	}
	// Fail now rather than at the end of the grace period.
	if err := checkSharedOrganizations(ctx, tx, userID); err != nil {
		return Scheduled{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM nodes WHERE owner_user_id = $1 AND status NOT IN ('revoked', 'retired') AND NOT paused
		ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return Scheduled{}, fmt.Errorf("datarights: list nodes: %w", err)
	}
	pause, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return Scheduled{}, fmt.Errorf("datarights: list nodes: %w", err)
	}
	if pause == nil {
		pause = []uuid.UUID{}
	}
	if err := nodectl.Pause(ctx, tx, true, PauseReason, pause...); err != nil {
		return Scheduled{}, err
	}
	for _, nid := range pause {
		if err := nodectl.Event(ctx, tx, nid, "admin_action", "info", "Node paused: its owner asked to delete the account.",
			map[string]any{"action": "pause", "reason": PauseReason}, nil); err != nil {
			return Scheduled{}, err
		}
	}
	when := at.Add(grace)
	if _, err := tx.Exec(ctx, `UPDATE users SET deletion_requested_at = $2, deletion_scheduled_at = $3, deletion_erase_measurements = $4,
			deletion_paused_nodes = $5, updated_at = $2 WHERE id = $1`, userID, at, when, erase, pause); err != nil {
		return Scheduled{}, fmt.Errorf("datarights: mark user: %w", err)
	}
	// Signed out everywhere. Signing in again cancels the deletion.
	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, at); err != nil {
		return Scheduled{}, fmt.Errorf("datarights: end sessions: %w", err)
	}
	if err := auth.WriteAudit(ctx, tx, actor.entry("account.deletion_requested", "user", userID.String(), map[string]any{
		"scheduled_at": when.UTC().Format(time.RFC3339), "nodes_paused": len(pause), "erase_measurements": erase})); err != nil {
		return Scheduled{}, err
	}
	return Scheduled{RequestedAt: at, ScheduledAt: when, NodesPaused: len(pause)}, nil
}

// CancelDeletion lifts a requested deletion inside tx: the marks go, the
// nodes paused for it measure again (unless their owner or an operator
// changed them since) and open cancel links stop working. how says what
// cancelled it (sign_in, link, admin). cancelled is false when no deletion
// was pending.
func CancelDeletion(ctx context.Context, tx pgx.Tx, userID uuid.UUID, at time.Time, how string, actor Actor) (cancelled bool, err error) {
	var paused []uuid.UUID
	var email string
	err = tx.QueryRow(ctx, `WITH old AS (
			SELECT id, deletion_paused_nodes FROM users WHERE id = $1 AND deletion_requested_at IS NOT NULL FOR UPDATE)
		UPDATE users u SET deletion_requested_at = NULL, deletion_scheduled_at = NULL, deletion_erase_measurements = false,
			deletion_paused_nodes = '{}', updated_at = $2
		FROM old WHERE u.id = old.id RETURNING old.deletion_paused_nodes, u.email::text`, userID, at).Scan(&paused, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("datarights: cancel deletion: %w", err)
	}
	var resume []uuid.UUID
	if len(paused) > 0 {
		rows, err := tx.Query(ctx, `SELECT id FROM nodes WHERE id = ANY($1) AND owner_user_id = $2 AND paused AND paused_reason = $3
			AND status NOT IN ('revoked', 'retired') ORDER BY id FOR UPDATE`, paused, userID, PauseReason)
		if err != nil {
			return false, fmt.Errorf("datarights: list paused nodes: %w", err)
		}
		if resume, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return false, fmt.Errorf("datarights: list paused nodes: %w", err)
		}
		if err := nodectl.Pause(ctx, tx, false, "", resume...); err != nil {
			return false, err
		}
		for _, nid := range resume {
			if err := nodectl.Event(ctx, tx, nid, "admin_action", "info", "Node resumed: the deletion of its owner's account was cancelled.",
				map[string]any{"action": "resume", "reason": "account deletion cancelled"}, nil); err != nil {
				return false, err
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE user_tokens SET used_at = $3 WHERE user_id = $1 AND purpose = $2 AND used_at IS NULL`,
		userID, auth.PurposeCancelDeletion, at); err != nil {
		return false, fmt.Errorf("datarights: retire cancel links: %w", err)
	}
	if actor.Label == "" && actor.ID != nil && *actor.ID == userID {
		actor.Label = email
	}
	if err := auth.WriteAudit(ctx, tx, actor.entry("account.deletion_cancelled", "user", userID.String(),
		map[string]any{"by": how, "nodes_resumed": len(resume)})); err != nil {
		return false, err
	}
	return true, nil
}

// CancelOnSignIn is the auth.SignInHook of account deletion: a completed
// sign-in cancels a pending deletion.
func CancelOnSignIn(now func() time.Time) auth.SignInHook {
	return func(ctx context.Context, tx pgx.Tx, userID uuid.UUID, ip netip.Addr) (bool, error) {
		return CancelDeletion(ctx, tx, userID, now(), "sign_in", Actor{Type: auth.ActorUser, ID: &userID, IP: ip})
	}
}

// Deleted is what a final deletion did.
type Deleted struct {
	NodesDetached int
	NodesRetired  int
	Enrollments   int64
	Organizations int
	// Erasures counts the measurement erasures queued for the nodes.
	Erasures int
}

// DeleteAccount removes a contributor account and everything that belongs
// to it, inside tx (docs/privacy.md, "Deleting an account"). The nodes of
// the account stay as retired rows without owner, so that their
// measurements keep a valid origin; nothing in them points to the person
// any more. When the deletion request asked for it, or erase is set, an
// erasure of the stored measurements is queued for every node. by says who
// ran it: self, schedule or admin.
func DeleteAccount(ctx context.Context, tx pgx.Tx, userID uuid.UUID, at time.Time, erase bool, by string, actor Actor) (Deleted, error) {
	var out Deleted
	var email, role string
	var stored bool
	err := tx.QueryRow(ctx, `SELECT email::text, role, deletion_erase_measurements FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).
		Scan(&email, &role, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNoAccount
	}
	if err != nil {
		return out, fmt.Errorf("datarights: lock user: %w", err)
	}
	if role != string(auth.RoleContributor) {
		return out, ErrStaffAccount
	}
	erase = erase || stored
	if out.Organizations, err = releaseOrganizations(ctx, tx, userID, email); err != nil {
		return out, err
	}
	all, retired, err := releaseNodes(ctx, tx, userID)
	if err != nil {
		return out, err
	}
	out.NodesDetached, out.NodesRetired = len(all), retired
	if erase {
		for _, nid := range all {
			if _, _, err := QueueNodeErasure(ctx, tx, nid, OriginAccountDeletion, accountDeletion, at); err != nil {
				return out, err
			}
		}
		out.Erasures = len(all)
	}
	// A token that enrolls nodes for this owner must not outlive the owner.
	tag, err := tx.Exec(ctx, `UPDATE enrollment_tokens SET revoked_at = $2 WHERE owner_user_id = $1 AND revoked_at IS NULL`, userID, at)
	if err != nil {
		return out, fmt.Errorf("datarights: revoke enrollment tokens: %w", err)
	}
	out.Enrollments = tag.RowsAffected()
	if err := scrubAudit(ctx, tx, userID, email); err != nil {
		return out, err
	}
	if actor.ID != nil && *actor.ID == userID {
		actor.Label = DeletedUserLabel
	}
	// The detail key avoids the word "token": auth.Redact would blank the count.
	if err := auth.WriteAudit(ctx, tx, actor.entry("account.delete", "user", userID.String(), map[string]any{
		"nodes_detached": out.NodesDetached, "nodes_retired": out.NodesRetired, "enrollments_revoked": out.Enrollments,
		"organizations_deleted": out.Organizations, "measurement_erasures": out.Erasures, "by": by})); err != nil {
		return out, err
	}
	// Sessions, user tokens, passkeys, organization memberships, API keys,
	// notification channels and rules and saved views go with the row
	// (ON DELETE CASCADE). The role is checked once more, under the lock.
	tag, err = tx.Exec(ctx, `DELETE FROM users WHERE id = $1 AND role = 'contributor'`, userID)
	if err != nil {
		return out, fmt.Errorf("datarights: delete user: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return out, ErrStaffAccount
	}
	return out, nil
}

// releaseNodes detaches every node of the user, clears the texts the owner
// chose and retires the nodes that are still in service: that revokes their
// identities, queues the revoked command and gives them a new plan version.
// Nodes that are already revoked or retired keep that state. It returns the
// IDs of all nodes and the number retired now.
func releaseNodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (all []uuid.UUID, retired int, err error) {
	rows, err := tx.Query(ctx, `SELECT id, status FROM nodes WHERE owner_user_id = $1 ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("datarights: list nodes: %w", err)
	}
	var active []uuid.UUID
	was := map[uuid.UUID]string{}
	for rows.Next() {
		var nid uuid.UUID
		var status string
		if err := rows.Scan(&nid, &status); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("datarights: scan node: %w", err)
		}
		all = append(all, nid)
		if status != string(protocol.NodeRevoked) && status != string(protocol.NodeRetired) {
			active = append(active, nid)
			was[nid] = status
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("datarights: list nodes: %w", err)
	}
	if len(all) == 0 {
		return nil, 0, nil
	}
	// display_name, tags and paused_reason are the columns an owner fills.
	if _, err := tx.Exec(ctx, `UPDATE nodes SET owner_user_id = NULL, display_name = '', tags = '{}', paused_reason = '', updated_at = now()
		WHERE id = ANY($1) AND owner_user_id = $2`, all, userID); err != nil {
		return nil, 0, fmt.Errorf("datarights: detach nodes: %w", err)
	}
	if err := nodectl.SetStatus(ctx, tx, protocol.NodeRetired, retireReason, active...); err != nil {
		return nil, 0, err
	}
	for _, nid := range active {
		// No actor: the row must not point to the account that is going away.
		if err := nodectl.Event(ctx, tx, nid, "status_change", "info", "Node retired: its owner deleted the account.",
			map[string]any{"from": was[nid], "to": string(protocol.NodeRetired), "reason": retireReason}, nil); err != nil {
			return nil, 0, err
		}
	}
	return all, len(active), nil
}

// checkSharedOrganizations refuses while the user owns an organization with
// other members: those members would lose their organization without being
// asked.
func checkSharedOrganizations(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	var shared int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM organization_members m WHERE m.user_id = $1 AND m.role = 'owner'
		AND EXISTS (SELECT 1 FROM organization_members o WHERE o.organization_id = m.organization_id AND o.user_id <> $1)`,
		userID).Scan(&shared); err != nil {
		return fmt.Errorf("datarights: check organizations: %w", err)
	}
	if shared > 0 {
		return errSharedOrganization
	}
	return nil
}

// releaseOrganizations deletes the organizations in which the user is the
// only member (see checkSharedOrganizations for the others). Open
// invitations to the address go too.
func releaseOrganizations(ctx context.Context, tx pgx.Tx, userID uuid.UUID, email string) (int, error) {
	if err := checkSharedOrganizations(ctx, tx, userID); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT organization_id FROM organization_members WHERE user_id = $1 AND role = 'owner' ORDER BY organization_id`, userID)
	if err != nil {
		return 0, fmt.Errorf("datarights: list organizations: %w", err)
	}
	owned, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("datarights: list organizations: %w", err)
	}
	for _, orgID := range owned {
		if _, err := organizations.Delete(ctx, tx, orgID, orgDeletedReason); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organization_invitations WHERE email = $1`, email); err != nil {
		return 0, fmt.Errorf("datarights: delete invitations: %w", err)
	}
	return len(owned), nil
}

// scrubAudit removes the email address from the audit rows that outlive the
// account: it is the actor label of the user's own rows, and it can stand in
// the details of rows about the user (written when the account was created
// or changed). The rows themselves stay, with the user ID.
func scrubAudit(ctx context.Context, tx pgx.Tx, userID uuid.UUID, email string) error {
	_, err := tx.Exec(ctx, `UPDATE audit_logs SET
			actor_label = CASE WHEN actor_id = $1 THEN $2 ELSE actor_label END,
			details = CASE WHEN position($3 in lower(details::text)) > 0
				THEN regexp_replace(details::text, $4, $2, 'gi')::jsonb ELSE details END
		WHERE actor_id = $1 OR (entity_type = 'user' AND entity_id = $1::text)
			OR (entity_type = 'organization' AND position($3 in lower(details::text)) > 0)`,
		userID, DeletedUserLabel, strings.ToLower(email), regexp.QuoteMeta(email))
	if err != nil {
		return fmt.Errorf("datarights: scrub audit log: %w", err)
	}
	return nil
}

// ListPending returns the accounts whose deletion is scheduled, soonest
// first.
func ListPending(ctx context.Context, q auth.Querier, limit int) ([]PendingDeletion, error) {
	rows, err := q.Query(ctx, `SELECT u.id, u.email::text, u.display_name, u.deletion_requested_at, u.deletion_scheduled_at,
			u.deletion_erase_measurements, cardinality(u.deletion_paused_nodes),
			(SELECT count(*) FROM nodes n WHERE n.owner_user_id = u.id)
		FROM users u WHERE u.deletion_scheduled_at IS NOT NULL
		ORDER BY u.deletion_scheduled_at, u.id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("datarights: list pending deletions: %w", err)
	}
	defer rows.Close()
	out := []PendingDeletion{}
	for rows.Next() {
		var p PendingDeletion
		var id uuid.UUID
		if err := rows.Scan(&id, &p.Email, &p.DisplayName, &p.RequestedAt, &p.ScheduledAt, &p.EraseMeasurements, &p.NodesPaused, &p.OwnedNodes); err != nil {
			return nil, fmt.Errorf("datarights: scan pending deletion: %w", err)
		}
		p.UserID = id.String()
		out = append(out, p)
	}
	return out, rows.Err()
}
