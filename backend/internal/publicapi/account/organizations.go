package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/organizations"
)

const tagOrganizations = "Organizations"

// Organization is an organization the signed-in user belongs to. Role is the
// user's own role.
type Organization struct {
	ID              string        `json:"id"`
	Slug            string        `json:"slug"`
	Name            string        `json:"name"`
	Kind            string        `json:"kind"`
	IsPublic        bool          `json:"is_public"`
	Status          string        `json:"status"`
	SuspendedReason string        `json:"suspended_reason"`
	Role            string        `json:"role"`
	Members         int           `json:"members"`
	ActiveNodes     int           `json:"active_nodes"`
	CreatedAt       contract.Time `json:"created_at"`
}

// OrganizationMember is one member as the other members see it.
type OrganizationMember struct {
	UserID      string        `json:"user_id"`
	Email       string        `json:"email"`
	DisplayName string        `json:"display_name"`
	Role        string        `json:"role"`
	JoinedAt    contract.Time `json:"joined_at"`
	You         bool          `json:"you"`
}

// OrganizationInvitation is an open invitation of an organization. Only
// owner and admins see them.
type OrganizationInvitation struct {
	ID        string        `json:"id"`
	Email     string        `json:"email"`
	Role      string        `json:"role"`
	InvitedBy *string       `json:"invited_by"`
	CreatedAt contract.Time `json:"created_at"`
	ExpiresAt contract.Time `json:"expires_at"`
}

// OrganizationDetail is GET /me/organizations/{id}.
type OrganizationDetail struct {
	Organization
	MembersList []OrganizationMember     `json:"members_list"`
	Invitations []OrganizationInvitation `json:"invitations"`
}

// OrganizationCreate is the body of POST /me/organizations. Slug is
// optional: without it one is made from the name.
type OrganizationCreate struct {
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	IsPublic bool   `json:"is_public"`
}

// OrganizationPatch is the body of PATCH /me/organizations/{id}.
type OrganizationPatch struct {
	Name     *string `json:"name"`
	IsPublic *bool   `json:"is_public"`
}

// PasswordConfirm confirms a lasting change with the account password.
type PasswordConfirm struct {
	Password string `json:"password"`
}

// InvitationCreate is the body of POST /me/organizations/{id}/invitations.
type InvitationCreate struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// MemberRole is the body of PATCH /me/organizations/{id}/members/{user_id}.
type MemberRole struct {
	Role string `json:"role"`
}

// OwnershipTransfer is the body of POST /me/organizations/{id}/transfer.
type OwnershipTransfer struct {
	UserID   string `json:"user_id"`
	Password string `json:"password"`
}

// MyInvitation is an open invitation to the signed-in user's address.
type MyInvitation struct {
	ID           string          `json:"id"`
	Organization contract.IDName `json:"organization"`
	Role         string          `json:"role"`
	InvitedBy    *string         `json:"invited_by"`
	CreatedAt    contract.Time   `json:"created_at"`
	ExpiresAt    contract.Time   `json:"expires_at"`
}

// OrganizationNode is a node of an organization as its members see it: no
// addresses, no exact position.
type OrganizationNode struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	DisplayName     string         `json:"display_name"`
	Status          string         `json:"status"`
	TrustLevel      string         `json:"trust_level"`
	Country         *string        `json:"country"`
	City            string         `json:"city"`
	ASN             *int64         `json:"asn"`
	ASName          string         `json:"as_name"`
	NetworkType     string         `json:"network_type"`
	AgentVersion    string         `json:"agent_version"`
	RegisteredAt    contract.Time  `json:"registered_at"`
	LastHeartbeatAt *contract.Time `json:"last_heartbeat_at"`
}

// OrganizationToken is an enrollment token of an organization, without its
// secret.
type OrganizationToken struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	State     string         `json:"state"`
	MaxUses   *int           `json:"max_uses"`
	Uses      int            `json:"uses"`
	ExpiresAt *contract.Time `json:"expires_at"`
	RevokedAt *contract.Time `json:"revoked_at"`
	CreatedBy *string        `json:"created_by"`
	CreatedAt contract.Time  `json:"created_at"`
}

// OrganizationTokenCreate is the body of POST
// /me/organizations/{id}/enrollment-tokens. Without expires_at the token
// runs 7 days; at most 30.
type OrganizationTokenCreate struct {
	Label     string     `json:"label"`
	MaxUses   *int       `json:"max_uses"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// OrganizationTokenCreated carries the secret once.
type OrganizationTokenCreated struct {
	OrganizationToken
	Token string `json:"token"`
}

// PublicOrganization is an organization that chose to be public.
type PublicOrganization struct {
	Slug        string        `json:"slug"`
	Name        string        `json:"name"`
	Kind        string        `json:"kind"`
	ActiveNodes int           `json:"active_nodes"`
	Since       contract.Time `json:"since"`
}

func (a *API) mountOrganizations(me, rt *httpx.Router) {
	doc := func(summary string, d httpx.Doc) httpx.Doc {
		d.Summary, d.Tag = summary, tagOrganizations
		if d.Auth == "" {
			d.Auth = httpx.AuthUser
		}
		return d
	}
	me.Get("/me/organizations", a.listOrganizations, doc("Organizations of the signed-in user", httpx.Doc{Response: []Organization{}}))
	me.Post("/me/organizations", a.createOrganization, doc("Create an organization; the creator is its owner",
		httpx.Doc{Body: OrganizationCreate{}, Response: Organization{}, Status: http.StatusCreated}))
	me.Get("/me/organizations/{id}", a.getOrganization, doc("One organization with members and, for owner and admins, open invitations",
		httpx.Doc{Response: OrganizationDetail{}}))
	me.Patch("/me/organizations/{id}", a.patchOrganization, doc("Rename an organization or change whether its name is public (owner, admin)",
		httpx.Doc{Body: OrganizationPatch{}, Response: Organization{}}))
	me.Delete("/me/organizations/{id}", a.deleteOrganization, doc("Delete an organization after the password (owner); its nodes are retired",
		httpx.Doc{Body: PasswordConfirm{}, Status: http.StatusNoContent}))
	me.Post("/me/organizations/{id}/invitations", a.invite, doc("Invite an email address; the mail asks to sign in and accept (owner, admin)",
		httpx.Doc{Body: InvitationCreate{}, Response: OrganizationInvitation{}, Status: http.StatusCreated}))
	me.Delete("/me/organizations/{id}/invitations/{invitation_id}", a.revokeInvitation, doc("Withdraw an open invitation (owner, admin)",
		httpx.Doc{Status: http.StatusNoContent}))
	me.Patch("/me/organizations/{id}/members/{user_id}", a.setMemberRole, doc("Make a member an admin or back (owner)",
		httpx.Doc{Body: MemberRole{}, Response: OrganizationMember{}}))
	me.Delete("/me/organizations/{id}/members/{user_id}", a.removeMember, doc("Remove a member (owner: anyone else, admin: members)",
		httpx.Doc{Status: http.StatusNoContent}))
	me.Post("/me/organizations/{id}/leave", a.leaveOrganization, doc("Leave an organization (not the owner)",
		httpx.Doc{Status: http.StatusNoContent}))
	me.Post("/me/organizations/{id}/transfer", a.transferOwnership, doc("Hand the ownership to another member after the password; the old owner becomes admin",
		httpx.Doc{Body: OwnershipTransfer{}, Response: Organization{}}))
	me.Get("/me/organizations/{id}/nodes", a.organizationNodes, doc("Nodes of an organization",
		httpx.Doc{Response: []OrganizationNode{}}))
	me.Delete("/me/organizations/{id}/nodes/{node_id}", a.retireOrganizationNode, doc("Retire a node of the organization (owner, admin)",
		httpx.Doc{Status: http.StatusNoContent}))
	me.Get("/me/organizations/{id}/enrollment-tokens", a.organizationTokens, doc("Enrollment tokens of an organization (owner, admin)",
		httpx.Doc{Response: []OrganizationToken{}}))
	me.Post("/me/organizations/{id}/enrollment-tokens", a.createOrganizationToken, doc("Create an enrollment token for the organization; the secret is part of this answer only (owner, admin)",
		httpx.Doc{Body: OrganizationTokenCreate{}, Response: OrganizationTokenCreated{}, Status: http.StatusCreated}))
	me.Delete("/me/organizations/{id}/enrollment-tokens/{token_id}", a.revokeOrganizationToken, doc("Revoke an enrollment token of the organization (owner, admin)",
		httpx.Doc{Status: http.StatusNoContent}))
	me.Get("/me/organization-invitations", a.myInvitations, doc("Open invitations to the signed-in user's address",
		httpx.Doc{Response: []MyInvitation{}}))
	me.Post("/me/organization-invitations/{id}/accept", a.acceptInvitation, doc("Accept an invitation to the own address",
		httpx.Doc{Response: Organization{}}))
	me.Post("/me/organization-invitations/{id}/decline", a.declineInvitation, doc("Decline an invitation to the own address",
		httpx.Doc{Status: http.StatusNoContent}))

	rt.Get("/organizations", a.publicOrganizations, httpx.Doc{Summary: "Organizations that chose to show their name", Tag: tagOrganizations,
		Response: []PublicOrganization{}})
	rt.Get("/organizations/{slug}", a.publicOrganization, httpx.Doc{Summary: "One public organization", Tag: tagOrganizations,
		Response: PublicOrganization{}})
}

// ---------------------------------------------------------------------------
// Access
// ---------------------------------------------------------------------------

type orgAccess struct {
	id     uuid.UUID
	name   string
	status string
	kind   string
	role   string
}

var errNoOrganization = httpx.NotFound("Organization")

// access loads the organization and the caller's role in it, locking the
// organization row for writers. A foreign organization is not found.
func access(ctx context.Context, q auth.Querier, orgID, userID uuid.UUID, lock bool) (orgAccess, error) {
	sql := `SELECT o.id, o.name, o.status, o.kind, m.role FROM organizations o
		JOIN organization_members m ON m.organization_id = o.id AND m.user_id = $2 WHERE o.id = $1`
	if lock {
		sql += ` FOR UPDATE OF o`
	}
	var acc orgAccess
	err := q.QueryRow(ctx, sql, orgID, userID).Scan(&acc.id, &acc.name, &acc.status, &acc.kind, &acc.role)
	if errors.Is(err, pgx.ErrNoRows) {
		return acc, errNoOrganization
	}
	if err != nil {
		return acc, fmt.Errorf("account: load organization: %w", err)
	}
	return acc, nil
}

func (o orgAccess) need(role string) error {
	if organizations.Rank(o.role) >= organizations.Rank(role) {
		return nil
	}
	if role == organizations.RoleOwner {
		return httpx.Forbidden("Only the owner of the organization can do this.")
	}
	return httpx.Forbidden("Only the owner and the admins of the organization can do this.")
}

func (o orgAccess) active() error {
	if o.status != organizations.StatusActive {
		return httpx.Conflict("The organization is suspended by the operators of this platform.")
	}
	return nil
}

func pathUUID(r *http.Request, name, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, httpx.NotFound(what)
	}
	return id, nil
}

func (a *API) orgAudit(ctx context.Context, tx pgx.Tx, r *http.Request, action string, orgID uuid.UUID, details map[string]any) error {
	return auth.AuditRequest(ctx, tx, r, action, "organization", orgID.String(), details)
}

// checkPassword verifies the password of the signed-in user.
func (a *API) checkPassword(ctx context.Context, r *http.Request, userID uuid.UUID, password, action string) error {
	if d := a.lim.Allow("org-password|"+userID.String(), 10, 10*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	var hash *string
	if err := a.d.Pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash); err != nil {
		return fmt.Errorf("account: load user: %w", err)
	}
	ok := false
	if hash != nil && password != "" && len(password) <= 4*auth.MaxPasswordLen {
		var err error
		if ok, _, err = auth.VerifyPassword(password, *hash); err != nil {
			return fmt.Errorf("account: stored hash of user %s: %w", userID, err)
		}
	}
	if !ok {
		if err := auth.AuditRequest(context.WithoutCancel(ctx), a.d.Pool, r, action+"_failed", "user", userID.String(), nil); err != nil {
			a.d.Logger.Error("audit log write failed", "action", action, "error", err)
		}
		return httpx.Validation("The password is wrong.", httpx.Field("password", "does not match"))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Organizations
// ---------------------------------------------------------------------------

const orgSelect = `SELECT o.id, o.slug::text, o.name, o.kind, o.is_public, o.status, o.suspended_reason, m.role,
		(SELECT count(*) FROM organization_members x WHERE x.organization_id = o.id),
		(SELECT count(*) FROM nodes n WHERE n.organization_id = o.id AND n.status NOT IN ('retired','revoked')),
		o.created_at
	FROM organizations o JOIN organization_members m ON m.organization_id = o.id AND m.user_id = $1`

func scanOrganization(row pgx.Row) (Organization, error) {
	var o Organization
	var id uuid.UUID
	err := row.Scan(&id, &o.Slug, &o.Name, &o.Kind, &o.IsPublic, &o.Status, &o.SuspendedReason, &o.Role, &o.Members, &o.ActiveNodes, &o.CreatedAt)
	o.ID = id.String()
	return o, err
}

func loadOrganization(ctx context.Context, q auth.Querier, userID, orgID uuid.UUID) (Organization, error) {
	o, err := scanOrganization(q.QueryRow(ctx, orgSelect+` WHERE o.id = $2`, userID, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, errNoOrganization
	}
	if err != nil {
		return o, fmt.Errorf("account: load organization: %w", err)
	}
	return o, nil
}

func (a *API) listOrganizations(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	out, err := collect(r.Context(), a.d.Pool, "organizations", scanOrganization,
		orgSelect+` ORDER BY o.name, o.id LIMIT $2`, id.UserID, maxOwnedRows)
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) createOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	var in OrganizationCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	name, err := organizations.CleanName("name", in.Name)
	if err != nil {
		return err
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	chosen := slug != ""
	if chosen && !organizations.ValidSlug(slug) {
		return httpx.Validation("The short name is not valid.", httpx.Field("slug",
			"must have 3 to 40 lower case letters, digits or dashes, and must not be a reserved word"))
	}
	if !chosen {
		slug = organizations.Slugify(name)
		if !organizations.ValidSlug(slug) {
			slug = organizations.WithSuffix(slug)
		}
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if d := a.lim.Allow("org-create|"+id.UserID.String(), 10, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	orgID, err := newID()
	if err != nil {
		return err
	}
	var out Organization
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, id.UserID); err != nil {
			return err
		}
		var owned, memberships int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE role = 'owner'), count(*) FROM organization_members WHERE user_id = $1`,
			id.UserID).Scan(&owned, &memberships); err != nil {
			return fmt.Errorf("account: count organizations: %w", err)
		}
		if owned >= organizations.MaxOwnedPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can own at most %d organizations.", organizations.MaxOwnedPerUser))
		}
		if memberships >= organizations.MaxMembershipsPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can belong to at most %d organizations.", organizations.MaxMembershipsPerUser))
		}
		for attempt := 0; ; attempt++ {
			_, err := tx.Exec(ctx, `SAVEPOINT org_slug`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO organizations (id, slug, name, kind, is_public, created_by, created_at, updated_at)
				VALUES ($1, $2, $3, 'community', $4, $5, $6, $6)`, orgID, slug, name, in.IsPublic, id.UserID, a.d.Clock())
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" {
				if _, rerr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT org_slug`); rerr != nil {
					return rerr
				}
				if chosen || attempt >= 3 {
					return httpx.Conflict("This short name is taken. Choose another one.")
				}
				slug = organizations.WithSuffix(organizations.Slugify(name))
				continue
			}
			if err != nil {
				return fmt.Errorf("account: create organization: %w", err)
			}
			break
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role, created_at) VALUES ($1, $2, 'owner', $3)`,
			orgID, id.UserID, a.d.Clock()); err != nil {
			return fmt.Errorf("account: add owner: %w", err)
		}
		if out, err = loadOrganization(ctx, tx, id.UserID, orgID); err != nil {
			return err
		}
		return a.orgAudit(ctx, tx, r, "organization.create", orgID, map[string]any{"name": name, "slug": slug, "is_public": in.IsPublic})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.meta())
}

func (a *API) getOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	o, err := loadOrganization(ctx, a.d.Pool, id.UserID, orgID)
	if err != nil {
		return err
	}
	out := OrganizationDetail{Organization: o, Invitations: []OrganizationInvitation{}}
	out.MembersList, err = collect(ctx, a.d.Pool, "members", func(row pgx.Row) (m OrganizationMember, err error) {
		var uid uuid.UUID
		err = row.Scan(&uid, &m.Email, &m.DisplayName, &m.Role, &m.JoinedAt)
		m.UserID, m.You = uid.String(), uid == id.UserID
		return
	}, `SELECT u.id, u.email::text, u.display_name, m.role, m.created_at FROM organization_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1 ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, m.created_at, u.id LIMIT $2`,
		orgID, maxOwnedRows)
	if err != nil {
		return err
	}
	if organizations.Rank(o.Role) >= organizations.Rank(organizations.RoleAdmin) {
		out.Invitations, err = collect(ctx, a.d.Pool, "invitations", scanInvitation, invitationSelect+`
			WHERE i.organization_id = $1 AND i.accepted_at IS NULL AND i.declined_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $2
			ORDER BY i.created_at DESC, i.id LIMIT $3`, orgID, a.d.Clock(), maxOwnedRows)
		if err != nil {
			return err
		}
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) patchOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	var in OrganizationPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Name != nil {
		n, err := organizations.CleanName("name", *in.Name)
		if err != nil {
			return err
		}
		in.Name = &n
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	var out Organization
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		before, err := loadOrganization(ctx, tx, id.UserID, orgID)
		if err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Name != nil && *in.Name != before.Name {
			changes["name"] = map[string]any{"from": before.Name, "to": *in.Name}
		}
		if in.IsPublic != nil && *in.IsPublic != before.IsPublic {
			changes["is_public"] = map[string]any{"from": before.IsPublic, "to": *in.IsPublic}
		}
		if len(changes) == 0 {
			out = before
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE organizations SET name = COALESCE($2, name), is_public = COALESCE($3, is_public), updated_at = $4 WHERE id = $1`,
			orgID, in.Name, in.IsPublic, a.d.Clock()); err != nil {
			return fmt.Errorf("account: update organization: %w", err)
		}
		if out, err = loadOrganization(ctx, tx, id.UserID, orgID); err != nil {
			return err
		}
		return a.orgAudit(ctx, tx, r, "organization.update", orgID, changes)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

const orgDeletedReason = "organization deleted"

func (a *API) deleteOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	var in PasswordConfirm
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	acc, err := access(ctx, a.d.Pool, orgID, id.UserID, false)
	if err != nil {
		return err
	}
	if err := acc.need(organizations.RoleOwner); err != nil {
		return err
	}
	if err := a.checkPassword(ctx, r, id.UserID, in.Password, "organization.delete"); err != nil {
		return err
	}
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleOwner); err != nil {
			return err
		}
		retired, err := organizations.Delete(ctx, tx, orgID, orgDeletedReason)
		if err != nil {
			return err
		}
		return a.orgAudit(ctx, tx, r, "organization.delete", orgID, map[string]any{"name": acc.name, "nodes_retired": retired})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---------------------------------------------------------------------------
// Invitations
// ---------------------------------------------------------------------------

const invitationSelect = `SELECT i.id, i.email::text, i.role, COALESCE(NULLIF(b.display_name, ''), b.email::text), i.created_at, i.expires_at
	FROM organization_invitations i LEFT JOIN users b ON b.id = i.invited_by`

func scanInvitation(row pgx.Row) (OrganizationInvitation, error) {
	var v OrganizationInvitation
	var id uuid.UUID
	err := row.Scan(&id, &v.Email, &v.Role, &v.InvitedBy, &v.CreatedAt, &v.ExpiresAt)
	v.ID = id.String()
	return v, err
}

func (a *API) invite(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	var in InvitationCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	email, err := auth.NormalizeEmail(in.Email)
	if err != nil {
		return err
	}
	if in.Role == "" {
		in.Role = organizations.RoleMember
	}
	if in.Role != organizations.RoleMember && in.Role != organizations.RoleAdmin {
		return httpx.Validation("The role is not valid.", httpx.Field("role", "must be admin or member"))
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if d := a.lim.Allow("org-invite|"+id.UserID.String(), 20, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	invID, err := newID()
	if err != nil {
		return err
	}
	now := a.d.Clock()
	var out OrganizationInvitation
	var orgName, inviter string
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		if err := acc.active(); err != nil {
			return err
		}
		if in.Role == organizations.RoleAdmin {
			if err := acc.need(organizations.RoleOwner); err != nil {
				return httpx.Forbidden("Only the owner can invite admins.")
			}
		}
		orgName = acc.name
		var member bool
		var members, open int
		if err := tx.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM organization_members m JOIN users u ON u.id = m.user_id WHERE m.organization_id = $1 AND u.email = $2),
				(SELECT count(*) FROM organization_members WHERE organization_id = $1),
				(SELECT count(*) FROM organization_invitations WHERE organization_id = $1 AND accepted_at IS NULL AND declined_at IS NULL
					AND revoked_at IS NULL AND expires_at > $3)`, orgID, email, now).Scan(&member, &members, &open); err != nil {
			return fmt.Errorf("account: check invitation: %w", err)
		}
		if member {
			return httpx.Conflict("This address belongs to a member already.")
		}
		if members+open >= organizations.MaxMembers {
			return httpx.Conflict(fmt.Sprintf("An organization can have at most %d members and open invitations.", organizations.MaxMembers))
		}
		if open >= organizations.MaxOpenInvitations {
			return httpx.Conflict(fmt.Sprintf("An organization can have at most %d open invitations.", organizations.MaxOpenInvitations))
		}
		// A new invitation replaces an open or expired one to the same address.
		if _, err := tx.Exec(ctx, `UPDATE organization_invitations SET revoked_at = $3 WHERE organization_id = $1 AND email = $2
			AND accepted_at IS NULL AND declined_at IS NULL AND revoked_at IS NULL`, orgID, email, now); err != nil {
			return fmt.Errorf("account: replace invitation: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_invitations (id, organization_id, email, role, invited_by, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, invID, orgID, email, in.Role, id.UserID, now,
			now.Add(organizations.InvitationDays*24*time.Hour)); err != nil {
			return fmt.Errorf("account: create invitation: %w", err)
		}
		if out, err = scanInvitation(tx.QueryRow(ctx, invitationSelect+` WHERE i.id = $1`, invID)); err != nil {
			return fmt.Errorf("account: load invitation: %w", err)
		}
		if out.InvitedBy != nil {
			inviter = *out.InvitedBy
		}
		return a.orgAudit(ctx, tx, r, "organization.invite", orgID, map[string]any{"invitation_id": invID.String(), "email": email, "role": in.Role})
	})
	if err != nil {
		return err
	}
	if a.d.Auth != nil {
		brand := a.d.Auth.Options().BrandName
		a.d.Auth.Mail(ctx, auth.Message{To: email, Subject: brand + ": invitation to an organization",
			Text: inviter + " invited you to the organization \"" + orgName + "\" on " + brand + " as " + in.Role + ".\n\n" +
				"Sign in with this email address and open Organizations in your account to accept or decline:\n" +
				a.d.Auth.PageURL(auth.ScopeWeb, "/account/organizations") + "\n\n" +
				"Without an account, register with this address first. The invitation is valid for 14 days. " +
				"If you do not know the sender, ignore this mail.\n"})
	}
	return httpx.Created(w, out, a.meta())
}

func (a *API) revokeInvitation(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	invID, err := pathUUID(r, "invitation_id", "Invitation")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		var email string
		err = tx.QueryRow(ctx, `UPDATE organization_invitations SET revoked_at = $3 WHERE id = $1 AND organization_id = $2
			AND accepted_at IS NULL AND declined_at IS NULL AND revoked_at IS NULL RETURNING email::text`, invID, orgID, a.d.Clock()).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Invitation")
		}
		if err != nil {
			return fmt.Errorf("account: revoke invitation: %w", err)
		}
		return a.orgAudit(ctx, tx, r, "organization.invitation_revoke", orgID, map[string]any{"invitation_id": invID.String(), "email": email})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) myInvitations(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	out, err := collect(r.Context(), a.d.Pool, "invitations", func(row pgx.Row) (v MyInvitation, err error) {
		var iid, oid uuid.UUID
		err = row.Scan(&iid, &oid, &v.Organization.Name, &v.Role, &v.InvitedBy, &v.CreatedAt, &v.ExpiresAt)
		v.ID, v.Organization.ID = iid.String(), oid.String()
		return
	}, `SELECT i.id, o.id, o.name, i.role, COALESCE(NULLIF(b.display_name, ''), b.email::text), i.created_at, i.expires_at
		FROM organization_invitations i JOIN organizations o ON o.id = i.organization_id LEFT JOIN users b ON b.id = i.invited_by
		WHERE i.email = $1 AND i.accepted_at IS NULL AND i.declined_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $2
		  AND o.status = 'active'
		  AND NOT EXISTS (SELECT 1 FROM organization_members m WHERE m.organization_id = o.id AND m.user_id = $3)
		ORDER BY i.created_at DESC, i.id LIMIT $4`, id.Email, a.d.Clock(), id.UserID, maxOwnedRows)
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

// openInvitation locks an open invitation to the caller's address.
func (a *API) openInvitation(ctx context.Context, tx pgx.Tx, invID uuid.UUID, email string) (orgID uuid.UUID, role, status string, err error) {
	err = tx.QueryRow(ctx, `SELECT i.organization_id, i.role, o.status FROM organization_invitations i JOIN organizations o ON o.id = i.organization_id
		WHERE i.id = $1 AND i.email = $2 AND i.accepted_at IS NULL AND i.declined_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $3
		FOR UPDATE OF i, o`, invID, email, a.d.Clock()).Scan(&orgID, &role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", "", httpx.NotFound("Invitation")
	}
	if err != nil {
		return uuid.Nil, "", "", fmt.Errorf("account: load invitation: %w", err)
	}
	return orgID, role, status, nil
}

func (a *API) acceptInvitation(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	invID, err := pathID(r, "Invitation")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	var out Organization
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, id.UserID); err != nil {
			return err
		}
		orgID, role, status, err := a.openInvitation(ctx, tx, invID, id.Email)
		if err != nil {
			return err
		}
		if status != organizations.StatusActive {
			return httpx.Conflict("The organization is suspended by the operators of this platform.")
		}
		var memberships, members int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM organization_members WHERE user_id = $1),
				(SELECT count(*) FROM organization_members WHERE organization_id = $2)`, id.UserID, orgID).Scan(&memberships, &members); err != nil {
			return fmt.Errorf("account: count memberships: %w", err)
		}
		if memberships >= organizations.MaxMembershipsPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can belong to at most %d organizations.", organizations.MaxMembershipsPerUser))
		}
		if members >= organizations.MaxMembers {
			return httpx.Conflict(fmt.Sprintf("An organization can have at most %d members.", organizations.MaxMembers))
		}
		tag, err := tx.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT DO NOTHING`, orgID, id.UserID, role, a.d.Clock())
		if err != nil {
			return fmt.Errorf("account: add member: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return httpx.Conflict("You are a member already.")
		}
		if _, err := tx.Exec(ctx, `UPDATE organization_invitations SET accepted_at = $2 WHERE id = $1`, invID, a.d.Clock()); err != nil {
			return fmt.Errorf("account: accept invitation: %w", err)
		}
		if out, err = loadOrganization(ctx, tx, id.UserID, orgID); err != nil {
			return err
		}
		return a.orgAudit(ctx, tx, r, "organization.invitation_accept", orgID, map[string]any{"invitation_id": invID.String(), "role": role})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) declineInvitation(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	invID, err := pathID(r, "Invitation")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		orgID, _, _, err := a.openInvitation(ctx, tx, invID, id.Email)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE organization_invitations SET declined_at = $2 WHERE id = $1`, invID, a.d.Clock()); err != nil {
			return fmt.Errorf("account: decline invitation: %w", err)
		}
		return a.orgAudit(ctx, tx, r, "organization.invitation_decline", orgID, map[string]any{"invitation_id": invID.String()})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---------------------------------------------------------------------------
// Members
// ---------------------------------------------------------------------------

// memberRole locks the membership row of another user.
func memberRole(ctx context.Context, tx pgx.Tx, orgID, userID uuid.UUID) (string, string, error) {
	var role, email string
	err := tx.QueryRow(ctx, `SELECT m.role, u.email::text FROM organization_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1 AND m.user_id = $2 FOR UPDATE OF m`, orgID, userID).Scan(&role, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", httpx.NotFound("Member")
	}
	if err != nil {
		return "", "", fmt.Errorf("account: load member: %w", err)
	}
	return role, email, nil
}

func (a *API) setMemberRole(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	target, err := pathUUID(r, "user_id", "Member")
	if err != nil {
		return err
	}
	var in MemberRole
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Role != organizations.RoleAdmin && in.Role != organizations.RoleMember {
		return httpx.Validation("The role is not valid.", httpx.Field("role", "must be admin or member; ownership moves with the transfer"))
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	var out OrganizationMember
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleOwner); err != nil {
			return err
		}
		if target == id.UserID {
			return httpx.Conflict("The owner keeps the role owner. Transfer the ownership instead.")
		}
		old, email, err := memberRole(ctx, tx, orgID, target)
		if err != nil {
			return err
		}
		if old != in.Role {
			if _, err := tx.Exec(ctx, `UPDATE organization_members SET role = $3 WHERE organization_id = $1 AND user_id = $2`, orgID, target, in.Role); err != nil {
				return fmt.Errorf("account: set role: %w", err)
			}
			if err := a.orgAudit(ctx, tx, r, "organization.member_role", orgID, map[string]any{"user_id": target.String(), "email": email,
				"role": map[string]any{"from": old, "to": in.Role}}); err != nil {
				return err
			}
		}
		err = tx.QueryRow(ctx, `SELECT u.email::text, u.display_name, m.role, m.created_at FROM organization_members m JOIN users u ON u.id = m.user_id
			WHERE m.organization_id = $1 AND m.user_id = $2`, orgID, target).Scan(&out.Email, &out.DisplayName, &out.Role, &out.JoinedAt)
		out.UserID = target.String()
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) removeMember(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	target, err := pathUUID(r, "user_id", "Member")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if target == id.UserID {
		return httpx.Conflict("Use leave to remove yourself.")
	}
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		role, email, err := memberRole(ctx, tx, orgID, target)
		if err != nil {
			return err
		}
		// Owner removes anyone but itself, an admin removes members only.
		if organizations.Rank(role) >= organizations.Rank(acc.role) {
			return httpx.Forbidden("You can only remove members with a lower role than yours.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, target); err != nil {
			return fmt.Errorf("account: remove member: %w", err)
		}
		return a.orgAudit(ctx, tx, r, "organization.member_remove", orgID, map[string]any{"user_id": target.String(), "email": email, "role": role})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) leaveOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if acc.role == organizations.RoleOwner {
			return httpx.Conflict("The owner cannot leave. Transfer the ownership to another member first, or delete the organization.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, id.UserID); err != nil {
			return fmt.Errorf("account: leave: %w", err)
		}
		return a.orgAudit(ctx, tx, r, "organization.leave", orgID, map[string]any{"role": acc.role})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) transferOwnership(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	var in OwnershipTransfer
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	target, err := uuid.Parse(in.UserID)
	if err != nil {
		return httpx.Validation("The new owner is not valid.", httpx.Field("user_id", "must be the ID of a member"))
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if target == id.UserID {
		return httpx.Validation("You own the organization already.", httpx.Field("user_id", "must be another member"))
	}
	acc, err := access(ctx, a.d.Pool, orgID, id.UserID, false)
	if err != nil {
		return err
	}
	if err := acc.need(organizations.RoleOwner); err != nil {
		return err
	}
	if err := a.checkPassword(ctx, r, id.UserID, in.Password, "organization.transfer"); err != nil {
		return err
	}
	var out Organization
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleOwner); err != nil {
			return err
		}
		old, email, err := memberRole(ctx, tx, orgID, target)
		if err != nil {
			return httpx.Validation("The new owner must be a member.", httpx.Field("user_id", "must be the ID of a member"))
		}
		// The partial unique index allows one owner: step down first.
		if _, err := tx.Exec(ctx, `UPDATE organization_members SET role = 'admin' WHERE organization_id = $1 AND user_id = $2`, orgID, id.UserID); err != nil {
			return fmt.Errorf("account: step down: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE organization_members SET role = 'owner' WHERE organization_id = $1 AND user_id = $2`, orgID, target); err != nil {
			return fmt.Errorf("account: new owner: %w", err)
		}
		if out, err = loadOrganization(ctx, tx, id.UserID, orgID); err != nil {
			return err
		}
		return a.orgAudit(ctx, tx, r, "organization.transfer", orgID, map[string]any{"to_user_id": target.String(), "to_email": email, "to_previous_role": old})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

// ---------------------------------------------------------------------------
// Nodes and enrollment tokens
// ---------------------------------------------------------------------------

func (a *API) organizationNodes(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if _, err := access(ctx, a.d.Pool, orgID, id.UserID, false); err != nil {
		return err
	}
	out, err := collect(ctx, a.d.Pool, "organization nodes", func(row pgx.Row) (n OrganizationNode, err error) {
		var nid uuid.UUID
		err = row.Scan(&nid, &n.Name, &n.DisplayName, &n.Status, &n.TrustLevel, &n.Country, &n.City, &n.ASN, &n.ASName, &n.NetworkType,
			&n.AgentVersion, &n.RegisteredAt, &n.LastHeartbeatAt)
		n.ID = nid.String()
		return
	}, `SELECT id, name, display_name, status, trust_level, country::text, city, asn, as_name, network_type, agent_version,
			registered_at, last_heartbeat_at
		FROM nodes WHERE organization_id = $1
		ORDER BY status IN ('retired','revoked'), name, id LIMIT $2`, orgID, maxOwnedRows)
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) retireOrganizationNode(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	nodeID, err := pathUUID(r, "node_id", "Node")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		ok, err := organizations.RetireNode(ctx, tx, orgID, nodeID, &id.UserID, "retired by its organization")
		if err != nil {
			return err
		}
		if !ok {
			return httpx.NotFound("Node")
		}
		return a.orgAudit(ctx, tx, r, "organization.node_retire", orgID, map[string]any{"node_id": nodeID.String()})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

const orgTokenState = `CASE WHEN t.revoked_at IS NOT NULL THEN 'revoked' WHEN t.expires_at IS NOT NULL AND t.expires_at <= $1 THEN 'expired'
	WHEN t.max_uses IS NOT NULL AND t.uses >= t.max_uses THEN 'exhausted' ELSE 'active' END`

const orgTokenSelect = `SELECT t.id, t.label, ` + orgTokenState + `, t.max_uses, t.uses, t.expires_at, t.revoked_at,
		COALESCE(NULLIF(c.display_name, ''), c.email::text), t.created_at
	FROM enrollment_tokens t LEFT JOIN users c ON c.id = t.created_by`

func scanOrgToken(row pgx.Row) (OrganizationToken, error) {
	var t OrganizationToken
	var id uuid.UUID
	err := row.Scan(&id, &t.Label, &t.State, &t.MaxUses, &t.Uses, &t.ExpiresAt, &t.RevokedAt, &t.CreatedBy, &t.CreatedAt)
	t.ID = id.String()
	return t, err
}

func (a *API) organizationTokens(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	acc, err := access(ctx, a.d.Pool, orgID, id.UserID, false)
	if err != nil {
		return err
	}
	if err := acc.need(organizations.RoleAdmin); err != nil {
		return err
	}
	out, err := collect(ctx, a.d.Pool, "enrollment tokens", scanOrgToken,
		orgTokenSelect+` WHERE t.organization_id = $2 ORDER BY t.id DESC LIMIT $3`, a.d.Clock(), orgID, maxOwnedRows)
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) createOrganizationToken(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	var in OrganizationTokenCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	label, ferr := cleanName("label", in.Label)
	if ferr != nil {
		return httpx.Validation("The label is not valid.", *ferr)
	}
	if in.MaxUses != nil && (*in.MaxUses < 1 || *in.MaxUses > organizations.MaxTokenUses) {
		return httpx.Validation("The number of uses is not valid.", httpx.Field("max_uses",
			fmt.Sprintf("must be between 1 and %d, or null for no limit", organizations.MaxTokenUses)))
	}
	now := a.d.Clock()
	expires := now.Add(organizations.DefaultTokenDays * 24 * time.Hour)
	if in.ExpiresAt != nil {
		if !in.ExpiresAt.After(now) || in.ExpiresAt.After(now.Add(organizations.MaxTokenDays*24*time.Hour)) {
			return httpx.Validation("The expiry is not valid.", httpx.Field("expires_at",
				fmt.Sprintf("must be in the future and at most %d days ahead", organizations.MaxTokenDays)))
		}
		expires = *in.ExpiresAt
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	if d := a.lim.Allow("org-token|"+id.UserID.String(), 20, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	tokenID, err := newID()
	if err != nil {
		return err
	}
	secret := auth.NewToken()
	var out OrganizationTokenCreated
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		if err := acc.active(); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM enrollment_tokens t WHERE t.organization_id = $2 AND `+orgTokenState+` = 'active'`,
			now, orgID).Scan(&active); err != nil {
			return fmt.Errorf("account: count tokens: %w", err)
		}
		if active >= organizations.MaxActiveTokens {
			return httpx.Conflict(fmt.Sprintf("An organization can have at most %d active enrollment tokens.", organizations.MaxActiveTokens))
		}
		ownership := "community"
		if acc.kind == "enterprise" || acc.kind == "platform" {
			ownership = acc.kind
		}
		// Nodes of an organization start pending, like publicly enrolled
		// ones: trust is earned, not granted by a member.
		if _, err := tx.Exec(ctx, `INSERT INTO enrollment_tokens (id, token_hash, label, organization_id, owner_user_id, ownership, auto_approve,
				is_anchor, default_tags, max_uses, expires_at, created_by, created_at)
			VALUES ($1, $2, $3, $4, NULL, $5, false, false, '{}', $6, $7, $8, $9)`,
			tokenID, auth.HashToken(secret), label, orgID, ownership, in.MaxUses, expires, id.UserID, now); err != nil {
			return fmt.Errorf("account: create token: %w", err)
		}
		if out.OrganizationToken, err = scanOrgToken(tx.QueryRow(ctx, orgTokenSelect+` WHERE t.id = $2`, now, tokenID)); err != nil {
			return fmt.Errorf("account: load token: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "enrollment_token.create", "enrollment_token", tokenID.String(),
			map[string]any{"organization_id": orgID.String(), "label": label, "ownership": ownership, "auto_approve": false,
				"max_uses": in.MaxUses, "expires_at": expires})
	})
	if err != nil {
		return err
	}
	out.Token = secret
	return httpx.Created(w, out, a.meta())
}

func (a *API) revokeOrganizationToken(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	orgID, err := pathUUID(r, "id", "Organization")
	if err != nil {
		return err
	}
	tokenID, err := pathUUID(r, "token_id", "Enrollment token")
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		acc, err := access(ctx, tx, orgID, id.UserID, true)
		if err != nil {
			return err
		}
		if err := acc.need(organizations.RoleAdmin); err != nil {
			return err
		}
		var label string
		err = tx.QueryRow(ctx, `UPDATE enrollment_tokens SET revoked_at = $3 WHERE id = $1 AND organization_id = $2 AND revoked_at IS NULL
			RETURNING label`, tokenID, orgID, a.d.Clock()).Scan(&label)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Enrollment token")
		}
		if err != nil {
			return fmt.Errorf("account: revoke token: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "enrollment_token.revoke", "enrollment_token", tokenID.String(),
			map[string]any{"organization_id": orgID.String(), "label": label})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---------------------------------------------------------------------------
// Public
// ---------------------------------------------------------------------------

const publicOrgSelect = `SELECT o.slug::text, o.name, o.kind,
		(SELECT count(*) FROM nodes n WHERE n.organization_id = o.id AND n.status NOT IN ('retired','revoked','pending')
			AND n.public_visibility = 'aggregate'),
		o.created_at
	FROM organizations o WHERE o.is_public AND o.status = 'active'`

func scanPublicOrg(row pgx.Row) (PublicOrganization, error) {
	var p PublicOrganization
	err := row.Scan(&p.Slug, &p.Name, &p.Kind, &p.ActiveNodes, &p.Since)
	return p, err
}

func (a *API) publicOrganizations(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	out, err := collect(r.Context(), a.d.Pool, "organizations", scanPublicOrg, publicOrgSelect+` ORDER BY o.name, o.slug LIMIT $1`, maxOwnedRows)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	return httpx.OK(w, out, a.meta())
}

func (a *API) publicOrganization(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	slug := strings.ToLower(r.PathValue("slug"))
	if len(slug) > 40 {
		return errNoOrganization
	}
	p, err := scanPublicOrg(a.d.Pool.QueryRow(r.Context(), publicOrgSelect+` AND o.slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoOrganization
	}
	if err != nil {
		return fmt.Errorf("account: public organization: %w", err)
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	return httpx.OK(w, p, a.meta())
}
