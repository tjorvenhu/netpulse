package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	// deletedUserLabel replaces the email address in audit rows that outlive
	// the account.
	deletedUserLabel = "deleted user"
	retireReason     = "owner account deleted"
)

// DeleteAccountRequest is the body of DELETE /me.
type DeleteAccountRequest struct {
	// Password is the current password of the account.
	Password string `json:"password"`
}

func (a *API) mountDelete(me *httpx.Router) {
	me.Delete("/me", a.deleteAccount, httpx.Doc{Summary: "Delete the own account after confirming the password; own nodes are retired", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: DeleteAccountRequest{}, Status: http.StatusNoContent})
}

var errStaffAccount = httpx.Forbidden("Accounts with a staff role cannot delete themselves. Ask an administrator to remove the account.")

// deleteAccount removes the account and everything that belongs to it. The
// nodes of the account stay as retired rows without owner, so that their
// measurements keep a valid origin; nothing in them points to the person any
// more.
//
// The session cookie is not cleared here (the cookie helpers of package auth
// are private). Its session row is gone, so the next request with it is
// anonymous and the session middleware clears it then.
func (a *API) deleteAccount(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	var in DeleteAccountRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	// Staff accounts are removed by an administrator: otherwise the last
	// super administrator could delete itself.
	if id.Role != auth.RoleContributor {
		return errStaffAccount
	}
	if d := a.lim.Allow("account-delete|"+id.UserID.String(), 5, 10*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	var hash *string
	if err := a.d.Pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1 AND deleted_at IS NULL`, id.UserID).Scan(&hash); err != nil {
		return fmt.Errorf("account: load user: %w", err)
	}
	if hash == nil {
		return httpx.Validation("This account has no password. Set one with the password reset, then delete the account.",
			httpx.Field("password", "the account has no password"))
	}
	ok := false
	if in.Password != "" && len(in.Password) <= 4*auth.MaxPasswordLen {
		var err error
		if ok, _, err = auth.VerifyPassword(in.Password, *hash); err != nil {
			return fmt.Errorf("account: stored hash of user %s: %w", id.UserID, err)
		}
	}
	if !ok {
		if err := auth.AuditRequest(context.WithoutCancel(ctx), a.d.Pool, r, "account.delete_failed", "user", id.UserID.String(), nil); err != nil {
			a.d.Logger.Error("audit log write failed", "action", "account.delete_failed", "error", err)
		}
		return httpx.Validation("The password is wrong.", httpx.Field("password", "does not match"))
	}

	err := a.inTx(ctx, func(tx pgx.Tx) error {
		var email string
		err := tx.QueryRow(ctx, `SELECT email::text FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id.UserID).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.Unauthenticated("Sign in to continue.")
		}
		if err != nil {
			return fmt.Errorf("account: lock user: %w", err)
		}
		orgsDeleted, err := a.releaseOrganizations(ctx, tx, id.UserID, email)
		if err != nil {
			return err
		}
		detached, retired, err := a.releaseNodes(ctx, tx, id.UserID)
		if err != nil {
			return err
		}
		// A token that enrolls nodes for this owner must not outlive the owner.
		tag, err := tx.Exec(ctx, `UPDATE enrollment_tokens SET revoked_at = $2 WHERE owner_user_id = $1 AND revoked_at IS NULL`, id.UserID, a.d.Clock())
		if err != nil {
			return fmt.Errorf("account: revoke enrollment tokens: %w", err)
		}
		if err := scrubAudit(ctx, tx, id.UserID, email); err != nil {
			return err
		}
		// The detail key avoids the word "token": auth.Redact would blank the count.
		if err := auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorUser, ActorID: &id.UserID, ActorLabel: deletedUserLabel,
			Action: "account.delete", EntityType: "user", EntityID: id.UserID.String(), IP: httpx.ClientIP(r),
			Details: map[string]any{"nodes_detached": detached, "nodes_retired": retired, "enrollments_revoked": tag.RowsAffected(),
				"organizations_deleted": orgsDeleted}}); err != nil {
			return err
		}
		// Sessions, user tokens, passkeys, organization memberships, API keys,
		// notification channels and rules and saved views go with the row
		// (ON DELETE CASCADE). The role is checked once more, under the lock.
		tag, err = tx.Exec(ctx, `DELETE FROM users WHERE id = $1 AND role = 'contributor'`, id.UserID)
		if err != nil {
			return fmt.Errorf("account: delete user: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return errStaffAccount
		}
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// releaseNodes detaches every node of the user, clears the texts the owner
// chose and retires the nodes that are still in service: that revokes their
// identities, queues the revoked command and gives them a new plan version.
// Nodes that are already revoked or retired keep that state.
func (a *API) releaseNodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (detached, retired int, err error) {
	rows, err := tx.Query(ctx, `SELECT id, status FROM nodes WHERE owner_user_id = $1 ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("account: list nodes: %w", err)
	}
	var all, active []uuid.UUID
	was := map[uuid.UUID]string{}
	for rows.Next() {
		var nid uuid.UUID
		var status string
		if err := rows.Scan(&nid, &status); err != nil {
			rows.Close()
			return 0, 0, fmt.Errorf("account: scan node: %w", err)
		}
		all = append(all, nid)
		if status != string(protocol.NodeRevoked) && status != string(protocol.NodeRetired) {
			active = append(active, nid)
			was[nid] = status
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("account: list nodes: %w", err)
	}
	if len(all) == 0 {
		return 0, 0, nil
	}
	// display_name, tags and paused_reason are the columns an owner fills.
	if _, err := tx.Exec(ctx, `UPDATE nodes SET owner_user_id = NULL, display_name = '', tags = '{}', paused_reason = '', updated_at = $3
		WHERE id = ANY($1) AND owner_user_id = $2`, all, userID, a.d.Clock()); err != nil {
		return 0, 0, fmt.Errorf("account: detach nodes: %w", err)
	}
	if err := nodectl.SetStatus(ctx, tx, protocol.NodeRetired, retireReason, active...); err != nil {
		return 0, 0, err
	}
	for _, nid := range active {
		// No actor: the row must not point to the account that is going away.
		if err := nodectl.Event(ctx, tx, nid, "status_change", "info", "Node retired: its owner deleted the account.",
			map[string]any{"from": was[nid], "to": string(protocol.NodeRetired), "reason": retireReason}, nil); err != nil {
			return 0, 0, err
		}
	}
	return len(all), len(active), nil
}

// releaseOrganizations deletes the organizations in which the user is the
// only member and refuses while the user owns one with other members: those
// members would lose their organization without being asked. Open
// invitations to the address go too.
func (a *API) releaseOrganizations(ctx context.Context, tx pgx.Tx, userID uuid.UUID, email string) (int, error) {
	var shared int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM organization_members m WHERE m.user_id = $1 AND m.role = 'owner'
		AND EXISTS (SELECT 1 FROM organization_members o WHERE o.organization_id = m.organization_id AND o.user_id <> $1)`,
		userID).Scan(&shared); err != nil {
		return 0, fmt.Errorf("account: check organizations: %w", err)
	}
	if shared > 0 {
		return 0, httpx.Conflict("You own an organization with other members. Transfer the ownership or delete the organization first.")
	}
	rows, err := tx.Query(ctx, `SELECT organization_id FROM organization_members WHERE user_id = $1 AND role = 'owner' ORDER BY organization_id`, userID)
	if err != nil {
		return 0, fmt.Errorf("account: list organizations: %w", err)
	}
	owned, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("account: list organizations: %w", err)
	}
	for _, orgID := range owned {
		if _, err := organizations.Delete(ctx, tx, orgID, orgDeletedReason); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organization_invitations WHERE email = $1`, email); err != nil {
		return 0, fmt.Errorf("account: delete invitations: %w", err)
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
		userID, deletedUserLabel, strings.ToLower(email), regexp.QuoteMeta(email))
	if err != nil {
		return fmt.Errorf("account: scrub audit log: %w", err)
	}
	return nil
}
