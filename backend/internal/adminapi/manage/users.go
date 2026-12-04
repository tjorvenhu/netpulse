package manage

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagUsers = "Users"

// User is an account as the admin API shows it. No hash, secret or token is
// part of it.
type User struct {
	ID                 string         `json:"id"`
	Email              string         `json:"email"`
	DisplayName        string         `json:"display_name"`
	Role               string         `json:"role"`
	Status             string         `json:"status"`
	Locale             string         `json:"locale"`
	EmailVerified      bool           `json:"email_verified"`
	MFAEnabled         bool           `json:"mfa_enabled"`
	HasPassword        bool           `json:"has_password"`
	MustChangePassword bool           `json:"must_change_password"`
	LockedUntil        *contract.Time `json:"locked_until"`
	LastLoginAt        *contract.Time `json:"last_login_at"`
	CreatedAt          contract.Time  `json:"created_at"`
	UpdatedAt          contract.Time  `json:"updated_at"`
	// DeletionScheduledAt is set while the user's own deletion request
	// waits for its grace period (GET /account-deletions).
	DeletionScheduledAt *contract.Time `json:"deletion_scheduled_at"`
}

// UserDetail adds what an administrator needs before acting on an account.
type UserDetail struct {
	User
	ActiveSessions int `json:"active_sessions"`
	APIKeys        int `json:"api_keys"`
	OwnedNodes     int `json:"owned_nodes"`
}

// UserCreate is the body of POST /users. The account gets no password: the
// user sets one through the mailed link.
type UserCreate struct {
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Locale      string `json:"locale"`
}

// UserPatch is the body of PATCH /users/{id}. Absent fields stay unchanged.
type UserPatch struct {
	DisplayName *string `json:"display_name"`
	Locale      *string `json:"locale"`
	Role        *string `json:"role"`
	Status      *string `json:"status"` // active, disabled
}

// RoleInfo describes a role. The model is code (auth/rbac.go), so it is
// read only.
type RoleInfo struct {
	Role        string   `json:"role"`
	Rank        int      `json:"rank"`
	RequiresMFA bool     `json:"requires_mfa"`
	Permissions []string `json:"permissions"`
}

const userCols = `u.id, u.email::text, u.display_name, u.role, u.status, u.locale, u.email_verified_at IS NOT NULL,
	` + auth.MFAEnabledSQL + `, u.password_hash IS NOT NULL, u.must_change_password, u.locked_until, u.last_login_at,
	u.created_at, u.updated_at, u.deletion_scheduled_at`

func scanUser(row pgx.Row, extra ...any) (User, error) {
	var u User
	var id uuid.UUID
	dst := append([]any{&id, &u.Email, &u.DisplayName, &u.Role, &u.Status, &u.Locale, &u.EmailVerified, &u.MFAEnabled,
		&u.HasPassword, &u.MustChangePassword, &u.LockedUntil, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt, &u.DeletionScheduledAt}, extra...)
	err := row.Scan(dst...)
	u.ID = id.String()
	return u, err
}

func (a *API) mountUsers(rt *httpx.Router) {
	route(rt, "GET", "/users", auth.PermUsersRead, a.listUsers, httpx.Doc{Summary: "List accounts", Tag: tagUsers,
		Query: []string{"q", "role", "status", "sort", "limit", "cursor"}, Sort: userSorts.Values(), SortDefault: userSorts.Default, Response: []User{}})
	route(rt, "GET", "/users/{id}", auth.PermUsersRead, a.getUser, httpx.Doc{Summary: "One account", Tag: tagUsers, Response: UserDetail{}})
	route(rt, "POST", "/users", auth.PermUsersWrite, a.createUser, httpx.Doc{Summary: "Invite an account (a link to set the password is mailed)",
		Tag: tagUsers, Body: UserCreate{}, Response: User{}, Status: 201})
	route(rt, "PATCH", "/users/{id}", auth.PermUsersWrite, a.patchUser, httpx.Doc{Summary: "Change name, locale, role or status of an account",
		Tag: tagUsers, Body: UserPatch{}, Response: User{}})
	route(rt, "POST", "/users/{id}/reset-mfa", auth.PermUsersWrite, a.resetMFA, httpx.Doc{Summary: "Remove the second factor of an account and end its sessions",
		Tag: tagUsers, Status: 204})
	route(rt, "POST", "/users/{id}/revoke-sessions", auth.PermUsersWrite, a.revokeSessions, httpx.Doc{Summary: "End all sessions of an account",
		Tag: tagUsers, Status: 204})
	route(rt, "POST", "/users/{id}/send-password-reset", auth.PermUsersWrite, a.sendReset, httpx.Doc{Summary: "Mail a link to set a new password",
		Tag: tagUsers, Status: 204})
	route(rt, "DELETE", "/users/{id}", auth.PermUsersWrite, a.deleteUser, httpx.Doc{Summary: "Delete an account", Tag: tagUsers, Status: 204})
	route(rt, "GET", "/roles", auth.PermUsersRead, a.listRoles, httpx.Doc{Summary: "Roles with their permissions", Tag: tagUsers, Response: []RoleInfo{}})
}

var userSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"email":         {Expr: "u.email::text", Kind: httpx.KeyText},
		"display_name":  {Expr: "u.display_name", Kind: httpx.KeyText},
		"role":          {Expr: "u.role", Kind: httpx.KeyText},
		"status":        {Expr: "u.status", Kind: httpx.KeyText},
		"last_login_at": {Expr: "u.last_login_at", Kind: httpx.KeyTime, Nullable: true},
		"created_at":    {Expr: "u.created_at", Kind: httpx.KeyTime},
		"updated_at":    {Expr: "u.updated_at", Kind: httpx.KeyTime},
	},
	Default: "-created_at",
	ID:      "u.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) listUsers(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	roles := q.Enums("role", roleNames()...)
	statuses := q.Enums("status", "active", "disabled", "pending_verification")
	term := q.String("q")
	k := q.Keyset(userSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("u.deleted_at IS NULL")
	if len(roles) > 0 {
		c.add("u.role = ANY(?)", roles)
	}
	if len(statuses) > 0 {
		c.add("u.status = ANY(?)", statuses)
	}
	if term != "" {
		p := like(term)
		c.add(`(u.email::text ILIKE ? ESCAPE '\' OR u.display_name ILIKE ? ESCAPE '\')`, p, p)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT `+userCols+`, `+k.Expr()+` FROM users u`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []User{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		u, err := scanUser(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, u), append(keys, key)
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

func (a *API) getUser(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "User")
	if err != nil {
		return err
	}
	var d UserDetail
	d.User, err = scanUser(pool.QueryRow(r.Context(), `SELECT `+userCols+`,
		(SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND s.revoked_at IS NULL AND s.expires_at > now()),
		(SELECT count(*) FROM api_keys k WHERE k.user_id = u.id AND k.revoked_at IS NULL),
		(SELECT count(*) FROM nodes n WHERE n.owner_user_id = u.id)
		FROM users u WHERE u.id = $1 AND u.deleted_at IS NULL`, id), &d.ActiveSessions, &d.APIKeys, &d.OwnedNodes)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("User")
	}
	if err != nil {
		return err
	}
	return httpx.OK(w, d, a.d.Meta())
}

func roleNames() []string {
	out := make([]string, 0, len(auth.Roles))
	for _, r := range auth.Roles {
		out = append(out, string(r))
	}
	return out
}

func (a *API) listRoles(w http.ResponseWriter, r *http.Request) error {
	out := make([]RoleInfo, 0, len(auth.Roles))
	for _, role := range auth.Roles {
		out = append(out, RoleInfo{Role: string(role), Rank: role.Rank(), RequiresMFA: role.RequiresMFA(), Permissions: auth.PermissionsOf(role)})
	}
	return httpx.OK(w, out, a.d.Meta())
}

var localeRegexp = regexp.MustCompile(`^[a-z]{2}(-[A-Z]{2})?$`)

func checkLocale(l string) error {
	if !localeRegexp.MatchString(l) {
		return httpx.Validation("The locale is not valid.", httpx.Field("locale", "must look like en or de-DE"))
	}
	return nil
}

// scopeFor is the site whose reset page a mail link points to: staff sign in
// to the operations center, contributors to the website.
func scopeFor(role auth.Role) string {
	if role.AtLeast(auth.RoleAnalyst) {
		return auth.ScopeAdmin
	}
	return auth.ScopeWeb
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	var in UserCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	actor := auth.MustIdentity(r)
	role := auth.Role(in.Role)
	if !role.Valid() {
		return httpx.Validation("The role is not valid.", httpx.Field("role", "must be a known role"))
	}
	if !auth.CanAssignRole(actor.Role, role) {
		return httpx.Forbidden("Your role may not create an account with the role " + in.Role + ".")
	}
	name, err := cleanText("display_name", in.DisplayName, 0, 80)
	if err != nil {
		return err
	}
	if in.Locale == "" {
		in.Locale = "en"
	}
	if err := checkLocale(in.Locale); err != nil {
		return err
	}
	var id uuid.UUID
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var err error
		if id, err = svc.CreateUser(r.Context(), tx, auth.CreateUserInput{Email: in.Email, DisplayName: name, Role: role, Locale: in.Locale}); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "user.create", "user", id.String(),
			map[string]any{"role": in.Role, "locale": in.Locale, "invited": true})
	})
	if err != nil {
		return err
	}
	if err := svc.SendPasswordReset(r.Context(), id, scopeFor(role), httpx.ClientIP(r)); err != nil {
		return err
	}
	u, err := scanUser(a.d.Pool.QueryRow(r.Context(), `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
	if err != nil {
		return err
	}
	return httpx.Created(w, u, a.d.Meta())
}

// target is the account a mutation acts on, locked for the transaction.
type target struct {
	id     uuid.UUID
	email  string
	name   string
	role   auth.Role
	status string
	locale string
}

func (t target) fields() map[string]any {
	return map[string]any{"display_name": t.name, "role": string(t.role), "status": t.status, "locale": t.locale}
}

// lockTarget loads and locks the account and checks that the actor may
// manage an account of its current role.
func lockTarget(ctx context.Context, tx pgx.Tx, actor *auth.Identity, id uuid.UUID) (target, error) {
	t := target{id: id}
	err := tx.QueryRow(ctx, `SELECT email::text, display_name, role, status, locale FROM users
		WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&t.email, &t.name, &t.role, &t.status, &t.locale)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, httpx.NotFound("User")
	}
	if err != nil {
		return t, err
	}
	if id != actor.UserID && !auth.CanManageUser(actor.Role, t.role) {
		return t, httpx.Forbidden("Your role may not manage an account with the role " + string(t.role) + ".")
	}
	return t, nil
}

// keepSuperAdmin refuses a change that would leave the system without an
// active super administrator. The rows are locked, so two concurrent
// demotions cannot both pass.
func keepSuperAdmin(ctx context.Context, tx pgx.Tx, t target) error {
	if t.role != auth.RoleSuperAdmin || t.status != "active" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE role = 'super_administrator' AND status = 'active'
		AND deleted_at IS NULL FOR UPDATE`)
	if err != nil {
		return err
	}
	n := 0
	for rows.Next() {
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if n <= 1 {
		return httpx.Conflict("This is the last active super administrator. Appoint another one first.")
	}
	return nil
}

func (a *API) patchUser(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	id, err := pathID(r, "User")
	if err != nil {
		return err
	}
	var in UserPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.DisplayName == nil && in.Locale == nil && in.Role == nil && in.Status == nil {
		return httpx.Validation("Nothing to change.")
	}
	actor := auth.MustIdentity(r)
	var out User
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		t, err := lockTarget(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		after := t
		if in.DisplayName != nil {
			if after.name, err = cleanText("display_name", *in.DisplayName, 0, 80); err != nil {
				return err
			}
		}
		if in.Locale != nil {
			if err := checkLocale(*in.Locale); err != nil {
				return err
			}
			after.locale = *in.Locale
		}
		if in.Role != nil && auth.Role(*in.Role) != t.role {
			after.role = auth.Role(*in.Role)
			if !after.role.Valid() {
				return httpx.Validation("The role is not valid.", httpx.Field("role", "must be a known role"))
			}
			if id == actor.UserID {
				return httpx.Forbidden("You cannot change your own role.")
			}
			if !auth.CanAssignRole(actor.Role, after.role) {
				return httpx.Forbidden("Your role may not assign the role " + *in.Role + ".")
			}
		}
		if in.Status != nil && *in.Status != t.status {
			if *in.Status != "active" && *in.Status != "disabled" {
				return httpx.Validation("The status is not valid.", httpx.Field("status", "must be active or disabled"))
			}
			if id == actor.UserID {
				return httpx.Forbidden("You cannot change your own status.")
			}
			after.status = *in.Status
		}
		losesPower := after.role != t.role || after.status != t.status
		if losesPower && (after.role != auth.RoleSuperAdmin || after.status != "active") {
			if err := keepSuperAdmin(ctx, tx, t); err != nil {
				return err
			}
		}
		diff := auth.Diff(t.fields(), after.fields())
		if len(diff) == 0 {
			out, err = scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2, locale = $3, role = $4, status = $5, updated_at = $6 WHERE id = $1`,
			id, after.name, after.locale, string(after.role), after.status, a.d.Clock()); err != nil {
			return err
		}
		// A session carries the role it was created with in the eyes of the
		// user; ending it makes the change effective at once.
		if losesPower {
			if err := svc.RevokeAllSessions(ctx, tx, id, uuid.Nil); err != nil {
				return err
			}
		}
		action := "user.update"
		if after.role != t.role {
			action = "user.role_change"
		} else if after.status != t.status {
			action = "user." + map[string]string{"active": "enable", "disabled": "disable"}[after.status]
		}
		if err := auth.AuditRequest(ctx, tx, r, action, "user", id.String(), diff); err != nil {
			return err
		}
		out, err = scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

// onOther runs a mutation on an account other than the actor's own.
func (a *API) onOther(r *http.Request, action string, fn func(ctx context.Context, tx pgx.Tx, svc *auth.Service, t target) error) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	id, err := pathID(r, "User")
	if err != nil {
		return err
	}
	actor := auth.MustIdentity(r)
	return a.inTx(r.Context(), func(tx pgx.Tx) error {
		t, err := lockTarget(r.Context(), tx, actor, id)
		if err != nil {
			return err
		}
		if id == actor.UserID {
			return httpx.Forbidden("Use your own account settings for this.")
		}
		if err := fn(r.Context(), tx, svc, t); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, action, "user", id.String(), map[string]any{"role": string(t.role)})
	})
}

func (a *API) resetMFA(w http.ResponseWriter, r *http.Request) error {
	err := a.onOther(r, "user.mfa_reset", func(ctx context.Context, tx pgx.Tx, svc *auth.Service, t target) error {
		return svc.ResetMFA(ctx, tx, t.id)
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) revokeSessions(w http.ResponseWriter, r *http.Request) error {
	err := a.onOther(r, "user.sessions_revoked", func(ctx context.Context, tx pgx.Tx, svc *auth.Service, t target) error {
		return svc.RevokeAllSessions(ctx, tx, t.id, uuid.Nil)
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) sendReset(w http.ResponseWriter, r *http.Request) error {
	var t target
	err := a.onOther(r, "user.password_reset_sent", func(ctx context.Context, tx pgx.Tx, svc *auth.Service, tt target) error {
		if tt.status == "disabled" {
			return httpx.Conflict("The account is disabled.")
		}
		t = tt
		return nil
	})
	if err != nil {
		return err
	}
	if err := a.d.Auth.SendPasswordReset(r.Context(), t.id, scopeFor(t.role), httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) deleteUser(w http.ResponseWriter, r *http.Request) error {
	err := a.onOther(r, "user.delete", func(ctx context.Context, tx pgx.Tx, svc *auth.Service, t target) error {
		if err := keepSuperAdmin(ctx, tx, t); err != nil {
			return err
		}
		var nodes int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE owner_user_id = $1 AND status NOT IN ('revoked', 'retired')`, t.id).Scan(&nodes); err != nil {
			return err
		}
		if nodes > 0 {
			return httpx.Conflict("The account owns nodes that are still in service. Retire or revoke them first.")
		}
		// A contributor's address does not outlive the account in the audit
		// log. Actions of staff stay attributable by name.
		if t.role == auth.RoleContributor {
			if _, err := tx.Exec(ctx, `UPDATE audit_logs SET actor_label = 'deleted user' WHERE actor_id = $1`, t.id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, t.id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
