// Package organizations holds the rules of organizations that the account
// routes of the website, the account deletion and the operations center
// share: roles, names and slugs, and what happens to the nodes when an
// organization is deleted.
//
// An organization has exactly one owner (organization_members, role owner).
// Admins manage members below them, invitations, enrollment tokens and the
// nodes of the organization. Members see the organization, its members and
// its nodes. Nodes enrolled with a token of the organization belong to the
// organization only (owner_user_id stays empty), so that they stay when a
// member leaves.
package organizations

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Member roles, highest first.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Organization states.
const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
)

// Kinds. Accounts create community organizations; the operations center can
// change the kind.
var Kinds = []string{"platform", "community", "enterprise"}

// Limits.
const (
	MaxOwnedPerUser       = 5
	MaxMembershipsPerUser = 50
	MaxMembers            = 200
	MaxOpenInvitations    = 50
	MaxActiveTokens       = 20
	MaxTokenUses          = 1000
	InvitationDays        = 14
	MaxTokenDays          = 30
	DefaultTokenDays      = 7
)

// Rank orders the roles: owner 3, admin 2, member 1, anything else 0.
func Rank(role string) int {
	switch role {
	case RoleOwner:
		return 3
	case RoleAdmin:
		return 2
	case RoleMember:
		return 1
	}
	return 0
}

// CleanName trims an organization name and checks it: 2 to 80 characters on
// one line.
func CleanName(field, s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if n := utf8.RuneCountInString(s); n < 2 || n > 80 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", httpx.Validation("The name is not valid.", httpx.Field(field, "must have 2 to 80 characters on one line"))
	}
	return s, nil
}

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{1,38}[a-z0-9])$`)

// reserved are slugs that would read like a page or the platform itself.
var reserved = map[string]bool{"admin": true, "api": true, "me": true, "new": true, "platform": true, "netpulse": true,
	"organizations": true, "settings": true, "support": true, "security": true, "abuse": true, "staff": true}

// ValidSlug reports whether s is a slug an account may choose: 3 to 40
// lower case letters, digits and inner dashes, not a reserved word.
func ValidSlug(s string) bool {
	return slugPattern.MatchString(s) && !reserved[s] && !strings.Contains(s, "--")
}

// Slugify derives a slug from a name: ASCII letters and digits, the rest
// becomes a dash. The result may be empty or reserved; callers then add a
// suffix (WithSuffix).
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 34 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// WithSuffix appends a dash and five random characters to a slug base.
func WithSuffix(base string) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	buf := make([]byte, 5)
	_, _ = rand.Read(buf)
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	if base == "" {
		base = "org"
	}
	return base + "-" + string(buf)
}

// Delete removes an organization inside tx. Its nodes that are still in
// service are retired (identity revoked, revoked command queued, work
// stopped), every node of the organization loses the link and the texts the
// organization chose. Enrollment tokens, members and invitations go with the
// row. It returns the number of nodes retired.
func Delete(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, reason string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id, status FROM nodes WHERE organization_id = $1 ORDER BY id FOR UPDATE`, orgID)
	if err != nil {
		return 0, fmt.Errorf("organizations: list nodes: %w", err)
	}
	var all, active []uuid.UUID
	was := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var status string
		if err := rows.Scan(&id, &status); err != nil {
			rows.Close()
			return 0, fmt.Errorf("organizations: scan node: %w", err)
		}
		all = append(all, id)
		if status != string(protocol.NodeRevoked) && status != string(protocol.NodeRetired) {
			active = append(active, id)
			was[id] = status
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("organizations: list nodes: %w", err)
	}
	if len(all) > 0 {
		// Only nodes without a personal owner lose their texts: a person who
		// enrolled a node of their own keeps what they wrote.
		if _, err := tx.Exec(ctx, `UPDATE nodes SET display_name = CASE WHEN owner_user_id IS NULL THEN '' ELSE display_name END,
				tags = CASE WHEN owner_user_id IS NULL THEN '{}' ELSE tags END, organization_id = NULL, updated_at = now()
			WHERE id = ANY($1)`, all); err != nil {
			return 0, fmt.Errorf("organizations: detach nodes: %w", err)
		}
	}
	if err := nodectl.SetStatus(ctx, tx, protocol.NodeRetired, reason, active...); err != nil {
		return 0, err
	}
	for _, id := range active {
		if err := nodectl.Event(ctx, tx, id, "status_change", "info", "Node retired: its organization was deleted.",
			map[string]any{"from": was[id], "to": string(protocol.NodeRetired), "reason": reason}, nil); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID); err != nil {
		return 0, fmt.Errorf("organizations: delete: %w", err)
	}
	return len(active), nil
}

// RetireNode retires one node of an organization inside tx and records who
// did it. It reports false when the node does not belong to the
// organization or is already out of service.
func RetireNode(ctx context.Context, tx pgx.Tx, orgID, nodeID uuid.UUID, actor *uuid.UUID, reason string) (bool, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM nodes WHERE id = $1 AND organization_id = $2 FOR UPDATE`, nodeID, orgID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("organizations: load node: %w", err)
	}
	if status == string(protocol.NodeRevoked) || status == string(protocol.NodeRetired) {
		return false, nil
	}
	if err := nodectl.SetStatus(ctx, tx, protocol.NodeRetired, reason, nodeID); err != nil {
		return false, err
	}
	return true, nodectl.Event(ctx, tx, nodeID, "status_change", "warning", "Node retired by its organization.",
		map[string]any{"from": status, "to": string(protocol.NodeRetired), "reason": reason}, actor)
}

// RevokeTokens revokes the open enrollment tokens of an organization and
// returns how many.
func RevokeTokens(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE enrollment_tokens SET revoked_at = now() WHERE organization_id = $1 AND revoked_at IS NULL`, orgID)
	if err != nil {
		return 0, fmt.Errorf("organizations: revoke tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}
