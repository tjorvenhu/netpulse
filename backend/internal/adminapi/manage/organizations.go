package manage

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/organizations"
)

// AdminOrganization is an organization as the operations center sees it.
type AdminOrganization struct {
	ID              string           `json:"id"`
	Slug            string           `json:"slug"`
	Name            string           `json:"name"`
	Kind            string           `json:"kind"`
	IsPublic        bool             `json:"is_public"`
	Status          string           `json:"status"`
	SuspendedReason string           `json:"suspended_reason"`
	Owner           *contract.IDName `json:"owner"`
	Members         int              `json:"members"`
	ActiveNodes     int              `json:"active_nodes"`
	OpenInvitations int              `json:"open_invitations"`
	ActiveTokens    int              `json:"active_tokens"`
	CreatedAt       contract.Time    `json:"created_at"`
	UpdatedAt       contract.Time    `json:"updated_at"`
}

// AdminOrganizationMember is one member of an organization.
type AdminOrganizationMember struct {
	UserID      string        `json:"user_id"`
	Email       string        `json:"email"`
	DisplayName string        `json:"display_name"`
	Role        string        `json:"role"`
	JoinedAt    contract.Time `json:"joined_at"`
}

// AdminOrganizationNode is a node of the organization.
type AdminOrganizationNode struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	TrustLevel string  `json:"trust_level"`
	Country    *string `json:"country"`
}

// AdminOrganizationDetail is GET /organizations/{id}. Members and nodes hold
// at most 500 rows each.
type AdminOrganizationDetail struct {
	AdminOrganization
	MembersList []AdminOrganizationMember `json:"members_list"`
	Nodes       []AdminOrganizationNode   `json:"nodes"`
}

// AdminOrganizationPatch is the body of PATCH /organizations/{id}. A
// suspension needs a reason; it revokes the open enrollment tokens and hides
// the name from the public pages.
type AdminOrganizationPatch struct {
	Name            *string `json:"name"`
	Kind            *string `json:"kind"`
	IsPublic        *bool   `json:"is_public"`
	Status          *string `json:"status"`
	SuspendedReason *string `json:"suspended_reason"`
}

// AdminOrganizationDelete is the body of DELETE /organizations/{id}.
type AdminOrganizationDelete struct {
	Reason string `json:"reason"`
}

const tagOrganizations = "Organizations"

func (a *API) mountOrganizations(rt *httpx.Router) {
	route(rt, "GET", "/organizations", auth.PermCommunityRead, a.listOrganizations, httpx.Doc{Summary: "Organizations of contributors",
		Tag: tagOrganizations, Query: []string{"q", "status", "kind", "sort", "limit", "cursor"}, Sort: orgSorts.Values(), SortDefault: orgSorts.Default,
		Response: []AdminOrganization{}})
	route(rt, "GET", "/organizations/{id}", auth.PermCommunityRead, a.getOrganization, httpx.Doc{Summary: "One organization with members and nodes",
		Tag: tagOrganizations, Response: AdminOrganizationDetail{}})
	route(rt, "PATCH", "/organizations/{id}", auth.PermCommunityWrite, a.patchOrganization, httpx.Doc{
		Summary: "Rename, change the kind or the public flag, suspend or reinstate an organization", Tag: tagOrganizations,
		Body: AdminOrganizationPatch{}, Response: AdminOrganization{}})
	route(rt, "DELETE", "/organizations/{id}", auth.PermCommunityWrite, a.deleteOrganization, httpx.Doc{
		Summary: "Delete an organization with a reason; its nodes in service are retired", Tag: tagOrganizations,
		Body: AdminOrganizationDelete{}, Status: http.StatusNoContent})
}

var orgStatuses = []string{organizations.StatusActive, organizations.StatusSuspended}

var orgSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":         {Expr: "o.name", Kind: httpx.KeyText},
		"slug":         {Expr: "o.slug::text", Kind: httpx.KeyText},
		"kind":         {Expr: "o.kind", Kind: httpx.KeyText},
		"status":       {Expr: "o.status", Kind: httpx.KeyText},
		"members":      {Expr: "(SELECT count(*) FROM organization_members x WHERE x.organization_id = o.id)", Kind: httpx.KeyInt},
		"active_nodes": {Expr: "(SELECT count(*) FROM nodes n WHERE n.organization_id = o.id AND n.status NOT IN ('retired','revoked'))", Kind: httpx.KeyInt},
		"created_at":   {Expr: "o.created_at", Kind: httpx.KeyTime},
		"updated_at":   {Expr: "o.updated_at", Kind: httpx.KeyTime},
	},
	Default: "-created_at",
	ID:      "o.id",
	IDKind:  httpx.KeyUUID,
}

// orgSelect selects the columns of scanAdminOrg; extra columns follow them.
func (a *API) orgSelect(now string, extra ...string) string {
	tail := ""
	for _, e := range extra {
		tail += ", " + e
	}
	return `SELECT o.id, o.slug::text, o.name, o.kind, o.is_public, o.status, o.suspended_reason, ow.id, ow.email::text,
		(SELECT count(*) FROM organization_members x WHERE x.organization_id = o.id),
		(SELECT count(*) FROM nodes n WHERE n.organization_id = o.id AND n.status NOT IN ('retired','revoked')),
		(SELECT count(*) FROM organization_invitations i WHERE i.organization_id = o.id AND i.accepted_at IS NULL AND i.declined_at IS NULL
			AND i.revoked_at IS NULL AND i.expires_at > ` + now + `),
		(SELECT count(*) FROM enrollment_tokens t WHERE t.organization_id = o.id AND t.revoked_at IS NULL
			AND (t.expires_at IS NULL OR t.expires_at > ` + now + `) AND (t.max_uses IS NULL OR t.uses < t.max_uses)),
		o.created_at, o.updated_at` + tail + `
	FROM organizations o
	LEFT JOIN organization_members om ON om.organization_id = o.id AND om.role = 'owner'
	LEFT JOIN users ow ON ow.id = om.user_id`
}

func scanAdminOrg(row pgx.Row, extra ...any) (AdminOrganization, error) {
	var o AdminOrganization
	var id uuid.UUID
	var ownerID *uuid.UUID
	var ownerEmail *string
	err := row.Scan(append([]any{&id, &o.Slug, &o.Name, &o.Kind, &o.IsPublic, &o.Status, &o.SuspendedReason, &ownerID, &ownerEmail,
		&o.Members, &o.ActiveNodes, &o.OpenInvitations, &o.ActiveTokens, &o.CreatedAt, &o.UpdatedAt}, extra...)...)
	o.ID = id.String()
	if ownerID != nil && ownerEmail != nil {
		o.Owner = &contract.IDName{ID: ownerID.String(), Name: *ownerEmail}
	}
	return o, err
}

func (a *API) loadOrg(r *http.Request, q auth.Querier, id uuid.UUID) (AdminOrganization, error) {
	o, err := scanAdminOrg(q.QueryRow(r.Context(), a.orgSelect("$2")+` WHERE o.id = $1`, id, a.d.Clock()))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, httpx.NotFound("Organization")
	}
	return o, err
}

func (a *API) listOrganizations(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	statuses := q.Enums("status", orgStatuses...)
	kinds := q.Enums("kind", organizations.Kinds...)
	term := q.String("q")
	k := q.Keyset(orgSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	now := c.arg(a.d.Clock())
	if len(statuses) > 0 {
		c.add("o.status = ANY(?)", statuses)
	}
	if len(kinds) > 0 {
		c.add("o.kind = ANY(?)", kinds)
	}
	if term != "" {
		p := like(term)
		c.add(`(o.name ILIKE ? ESCAPE '\' OR o.slug::text ILIKE ? ESCAPE '\' OR ow.email::text ILIKE ? ESCAPE '\')`, p, p, p)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), a.orgSelect(now, k.Expr())+c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AdminOrganization{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		o, err := scanAdminOrg(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, o), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getOrganization(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Organization")
	if err != nil {
		return err
	}
	ctx := r.Context()
	o, err := a.loadOrg(r, pool, id)
	if err != nil {
		return err
	}
	out := AdminOrganizationDetail{AdminOrganization: o, MembersList: []AdminOrganizationMember{}, Nodes: []AdminOrganizationNode{}}
	rows, err := pool.Query(ctx, `SELECT u.id, u.email::text, u.display_name, m.role, m.created_at FROM organization_members m
		JOIN users u ON u.id = m.user_id WHERE m.organization_id = $1
		ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, m.created_at, u.id LIMIT 500`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var m AdminOrganizationMember
		var uid uuid.UUID
		if err := rows.Scan(&uid, &m.Email, &m.DisplayName, &m.Role, &m.JoinedAt); err != nil {
			rows.Close()
			return err
		}
		m.UserID = uid.String()
		out.MembersList = append(out.MembersList, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = pool.Query(ctx, `SELECT id, name, status, trust_level, country::text FROM nodes WHERE organization_id = $1
		ORDER BY status IN ('retired','revoked'), name, id LIMIT 500`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var n AdminOrganizationNode
		var nid uuid.UUID
		if err := rows.Scan(&nid, &n.Name, &n.Status, &n.TrustLevel, &n.Country); err != nil {
			rows.Close()
			return err
		}
		n.ID = nid.String()
		out.Nodes = append(out.Nodes, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) patchOrganization(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Organization")
	if err != nil {
		return err
	}
	var in AdminOrganizationPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Name == nil && in.Kind == nil && in.IsPublic == nil && in.Status == nil && in.SuspendedReason == nil {
		return httpx.Validation("Nothing to change.")
	}
	if in.Name != nil {
		n, err := organizations.CleanName("name", *in.Name)
		if err != nil {
			return err
		}
		in.Name = &n
	}
	if in.Kind != nil && !slices.Contains(organizations.Kinds, *in.Kind) {
		return httpx.Validation("The kind is not valid.", httpx.Field("kind", "must be one of: platform, community, enterprise"))
	}
	if in.Status != nil && !slices.Contains(orgStatuses, *in.Status) {
		return httpx.Validation("The status is not valid.", httpx.Field("status", "must be active or suspended"))
	}
	if in.SuspendedReason != nil {
		s, err := cleanText("suspended_reason", *in.SuspendedReason, 0, 500)
		if err != nil {
			return err
		}
		in.SuspendedReason = &s
	}
	var out AdminOrganization
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var name, kind, status, reason string
		var public bool
		err := tx.QueryRow(ctx, `SELECT name, kind, is_public, status, suspended_reason FROM organizations WHERE id = $1 FOR UPDATE`, id).
			Scan(&name, &kind, &public, &status, &reason)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Organization")
		}
		if err != nil {
			return err
		}
		before := map[string]any{"name": name, "kind": kind, "is_public": public, "status": status, "suspended_reason": reason}
		if in.Name != nil {
			name = *in.Name
		}
		if in.Kind != nil {
			kind = *in.Kind
		}
		if in.IsPublic != nil {
			public = *in.IsPublic
		}
		if in.SuspendedReason != nil {
			reason = *in.SuspendedReason
		}
		wasSuspended := status == organizations.StatusSuspended
		if in.Status != nil {
			status = *in.Status
		}
		if status == organizations.StatusActive {
			reason = ""
		} else if reason == "" {
			return httpx.Validation("A suspension needs a reason.", httpx.Field("suspended_reason", "say why; the members see it"))
		}
		if _, err := tx.Exec(ctx, `UPDATE organizations SET name = $2, kind = $3, is_public = $4, status = $5, suspended_reason = $6, updated_at = $7
			WHERE id = $1`, id, name, kind, public, status, reason, a.d.Clock()); err != nil {
			return err
		}
		after := map[string]any{"name": name, "kind": kind, "is_public": public, "status": status, "suspended_reason": reason}
		details := auth.Diff(before, after)
		if status == organizations.StatusSuspended && !wasSuspended {
			n, err := organizations.RevokeTokens(ctx, tx, id)
			if err != nil {
				return err
			}
			details["enrollments_revoked"] = n
		}
		if out, err = a.loadOrg(r, tx, id); err != nil {
			return err
		}
		action := "organization.moderate"
		if in.Status != nil && status != before["status"] {
			action = map[string]string{organizations.StatusSuspended: "organization.suspend", organizations.StatusActive: "organization.reinstate"}[status]
		}
		return auth.AuditRequest(ctx, tx, r, action, "organization", id.String(), details)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteOrganization(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Organization")
	if err != nil {
		return err
	}
	var in AdminOrganizationDelete
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	reason, err := cleanText("reason", in.Reason, 3, 500)
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var name, slug string
		err := tx.QueryRow(ctx, `SELECT name, slug::text FROM organizations WHERE id = $1 FOR UPDATE`, id).Scan(&name, &slug)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Organization")
		}
		if err != nil {
			return err
		}
		retired, err := organizations.Delete(ctx, tx, id, fmt.Sprintf("organization deleted by the operators: %s", reason))
		if err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "organization.delete", "organization", id.String(),
			map[string]any{"name": name, "slug": slug, "reason": reason, "nodes_retired": retired, "by": "operations"})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
