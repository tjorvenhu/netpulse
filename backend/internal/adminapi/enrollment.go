package adminapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagEnrollment = "Enrollment"

var enrollmentStates = []string{"active", "expired", "exhausted", "revoked"}

// EnrollmentToken is one enrollment token without its secret. State is
// derived: revoked, then expired, then exhausted (uses reached max_uses),
// else active.
type EnrollmentToken struct {
	ID          string           `json:"id"`
	Label       string           `json:"label"`
	State       string           `json:"state"`
	Ownership   string           `json:"ownership"`
	Owner       *contract.IDName `json:"owner"`
	AutoApprove bool             `json:"auto_approve"`
	IsAnchor    bool             `json:"is_anchor"`
	DefaultTags []string         `json:"default_tags"`
	MaxUses     *int             `json:"max_uses"`
	Uses        int              `json:"uses"`
	ExpiresAt   *contract.Time   `json:"expires_at"`
	RevokedAt   *contract.Time   `json:"revoked_at"`
	CreatedBy   *string          `json:"created_by"`
	CreatedAt   contract.Time    `json:"created_at"`
}

// EnrollmentTokenInput is the body of POST /enrollment-tokens.
type EnrollmentTokenInput struct {
	Label       string     `json:"label"`
	Ownership   string     `json:"ownership"`
	OwnerUserID *string    `json:"owner_user_id"`
	AutoApprove *bool      `json:"auto_approve"`
	IsAnchor    bool       `json:"is_anchor"`
	DefaultTags []string   `json:"default_tags"`
	MaxUses     *int       `json:"max_uses"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

// EnrollmentTokenCreated is the answer to POST /enrollment-tokens. Token is
// the secret the agent enrolls with. It is shown here once and never again:
// the database keeps its SHA-256 only.
type EnrollmentTokenCreated struct {
	EnrollmentToken
	Token string `json:"token"`
}

func (a *API) mountEnrollment(rt *httpx.Router) {
	route(rt, "GET", "/enrollment-tokens", auth.PermEnrollmentRead, a.listEnrollmentTokens, httpx.Doc{Summary: "List enrollment tokens, newest first",
		Tag: tagEnrollment, Query: []string{"state", "sort", "limit", "cursor"}, Sort: enrollmentSorts.Values(), SortDefault: enrollmentSorts.Default,
		Response: []EnrollmentToken{}})
	route(rt, "POST", "/enrollment-tokens", auth.PermEnrollmentWrite, a.createEnrollmentToken, httpx.Doc{Summary: "Create an enrollment token. The secret is part of this answer only",
		Tag: tagEnrollment, Body: EnrollmentTokenInput{}, Response: EnrollmentTokenCreated{}, Status: http.StatusCreated})
	route(rt, "DELETE", "/enrollment-tokens/{id}", auth.PermEnrollmentWrite, a.revokeEnrollmentToken, httpx.Doc{Summary: "Revoke an enrollment token. Enrolled nodes stay",
		Tag: tagEnrollment, Status: http.StatusNoContent})
}

const enrollmentStateExpr = `CASE WHEN t.revoked_at IS NOT NULL THEN 'revoked' WHEN t.expires_at IS NOT NULL AND t.expires_at <= $1 THEN 'expired'
	WHEN t.max_uses IS NOT NULL AND t.uses >= t.max_uses THEN 'exhausted' ELSE 'active' END`

const enrollmentCols = `SELECT t.id, t.label, ` + enrollmentStateExpr + `, t.ownership, o.id::text, o.email::text, t.auto_approve, t.is_anchor,
		t.default_tags, t.max_uses, t.uses, t.expires_at, t.revoked_at, c.email::text, t.created_at`

const enrollmentFrom = ` FROM enrollment_tokens t LEFT JOIN users o ON o.id = t.owner_user_id LEFT JOIN users c ON c.id = t.created_by`

const enrollmentSelect = enrollmentCols + enrollmentFrom

// enrollmentSorts are the orders of GET /enrollment-tokens. The state
// expression reads the clock from $1, which every list query binds first.
var enrollmentSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		// IDs are UUIDv7: the primary key gives the order of creation, as
		// the list always had it. created_at can come from another clock.
		"created_at": {Expr: "t.id", Kind: httpx.KeyUUID},
		"label":      {Expr: "t.label", Kind: httpx.KeyText},
		"state":      {Expr: enrollmentStateExpr, Kind: httpx.KeyText},
		"uses":       {Expr: "t.uses", Kind: httpx.KeyInt},
		"expires_at": {Expr: "t.expires_at", Kind: httpx.KeyTime, Nullable: true},
	},
	Default: "-created_at",
	ID:      "t.id",
	IDKind:  httpx.KeyUUID,
}

func scanEnrollmentToken(row pgx.Row, extra ...any) (EnrollmentToken, error) {
	var (
		t                  EnrollmentToken
		id                 uuid.UUID
		ownerID, ownerMail *string
		expires, revoked   *time.Time
		created            time.Time
	)
	err := row.Scan(append([]any{&id, &t.Label, &t.State, &t.Ownership, &ownerID, &ownerMail, &t.AutoApprove, &t.IsAnchor, &t.DefaultTags, &t.MaxUses, &t.Uses,
		&expires, &revoked, &t.CreatedBy, &created}, extra...)...)
	if err != nil {
		return t, err
	}
	t.ID, t.CreatedAt = id.String(), contract.T(created)
	if ownerID != nil && ownerMail != nil {
		t.Owner = &contract.IDName{ID: *ownerID, Name: *ownerMail}
	}
	if t.DefaultTags == nil {
		t.DefaultTags = []string{}
	}
	if expires != nil {
		v := contract.T(*expires)
		t.ExpiresAt = &v
	}
	if revoked != nil {
		v := contract.T(*revoked)
		t.RevokedAt = &v
	}
	return t, nil
}

func (a *API) listEnrollmentTokens(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	states := q.Enums("state", enrollmentStates...)
	k := q.Keyset(enrollmentSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.arg(a.d.Clock())
	if len(states) > 0 {
		c.add(enrollmentStateExpr+" = ANY(?)", states)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), enrollmentCols+", "+k.Expr()+enrollmentFrom+c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]EnrollmentToken, 0, limit)
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		t, err := scanEnrollmentToken(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, t), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], uuid.MustParse(out[limit-1].ID))
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) createEnrollmentToken(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in EnrollmentTokenInput
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var err error
	if in.Label, err = cleanText("label", in.Label, 1, 100); err != nil {
		return err
	}
	if in.Ownership == "" {
		in.Ownership = "platform"
	}
	valid := false
	for _, o := range ownerships {
		valid = valid || o == in.Ownership
	}
	if !valid {
		return httpx.Validation("The ownership is not valid.", httpx.Field("ownership", "must be platform, community or enterprise"))
	}
	var owner *uuid.UUID
	if in.OwnerUserID != nil && *in.OwnerUserID != "" {
		id, err := uuid.Parse(*in.OwnerUserID)
		if err != nil {
			return httpx.Validation("The owner is not valid.", httpx.Field("owner_user_id", "must be the UUID of a user"))
		}
		owner = &id
	}
	if in.IsAnchor && in.Ownership != "platform" {
		return httpx.Validation("Only platform nodes can be anchors.", httpx.Field("is_anchor", "needs ownership platform"))
	}
	if in.DefaultTags, err = cleanTags("default_tags", in.DefaultTags); err != nil {
		return err
	}
	if in.MaxUses != nil && (*in.MaxUses < 1 || *in.MaxUses > 100_000) {
		return httpx.Validation("The number of uses is not valid.", httpx.Field("max_uses", "must be between 1 and 100000, or null for no limit"))
	}
	now := a.d.Clock()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return httpx.Validation("The expiry is not valid.", httpx.Field("expires_at", "must be in the future, or null for no expiry"))
	}
	autoApprove := in.AutoApprove == nil || *in.AutoApprove
	actor := auth.MustIdentity(r).UserID
	id, token := uuid.Must(uuid.NewV7()), auth.NewToken()
	var out EnrollmentTokenCreated
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		if owner != nil {
			var exists bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, *owner).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return httpx.Validation("The owner does not exist.", httpx.Field("owner_user_id", "must be the UUID of a user"))
			}
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO enrollment_tokens (id, token_hash, label, owner_user_id, ownership, auto_approve, is_anchor,
				default_tags, max_uses, expires_at, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			id, auth.HashToken(token), in.Label, owner, in.Ownership, autoApprove, in.IsAnchor, in.DefaultTags, in.MaxUses, in.ExpiresAt, actor, now); err != nil {
			return err
		}
		t, err := scanEnrollmentToken(tx.QueryRow(r.Context(), enrollmentSelect+` WHERE t.id = $2`, now, id))
		if err != nil {
			return err
		}
		out.EnrollmentToken = t
		details := map[string]any{"label": t.Label, "ownership": t.Ownership, "auto_approve": t.AutoApprove, "is_anchor": t.IsAnchor,
			"default_tags": t.DefaultTags, "max_uses": t.MaxUses, "expires_at": t.ExpiresAt}
		if owner != nil {
			details["owner_user_id"] = owner.String()
		}
		return auth.AuditRequest(r.Context(), tx, r, "enrollment_token.create", "enrollment_token", id.String(), details)
	})
	if err != nil {
		return err
	}
	out.Token = token
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) revokeEnrollmentToken(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Enrollment token")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var label string
		var revoked *time.Time
		err := tx.QueryRow(r.Context(), `SELECT label, revoked_at FROM enrollment_tokens WHERE id = $1 FOR UPDATE`, id).Scan(&label, &revoked)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Enrollment token")
		}
		if err != nil || revoked != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE enrollment_tokens SET revoked_at = $2 WHERE id = $1`, id, a.d.Clock()); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "enrollment_token.revoke", "enrollment_token", id.String(), map[string]any{"label": label})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
