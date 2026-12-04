package auth

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Identity is the signed-in user of a request.
type Identity struct {
	UserID      uuid.UUID
	Email       string
	DisplayName string
	Role        Role
	Locale      string
	// MFAEnabled: the account has a second factor. MFAVerified: it was
	// presented in this session.
	MFAEnabled         bool
	MFAVerified        bool
	MustChangePassword bool

	SessionID uuid.UUID
	Scope     string
	// ExpiresAt is when the session ends if it stays idle or reaches its
	// absolute limit, whichever comes first. AbsoluteExpiresAt is the latter
	// and the lifetime of the cookie.
	ExpiresAt         time.Time
	AbsoluteExpiresAt time.Time

	// TokenID is set when the request carries an operator access token
	// instead of a session. ReadOnly is set for a token of scope "read": the
	// identity then holds only the read permissions of its role. A token of
	// scope "write" (TokenScope) holds those plus the permissions of
	// OperatorTokenWritePermissions that its role holds.
	ReadOnly    bool
	TokenID     uuid.UUID
	TokenScope  string
	TokenName   string
	TokenPrefix string
}

// IsToken reports whether the identity comes from an operator access token.
func (i *Identity) IsToken() bool { return i.TokenID != uuid.Nil }

// CanWriteThroughToken reports whether the identity is a token of scope
// "write".
func (i *Identity) CanWriteThroughToken() bool {
	return i.IsToken() && !i.ReadOnly && i.TokenScope == OperatorTokenScopeWrite
}

// Can reports whether the identity's role holds the permission. A read-only
// identity holds only read permissions, a write token only read permissions
// and OperatorTokenWritePermissions.
func (i *Identity) Can(permission string) bool {
	if !i.tokenAllows(permission) {
		return false
	}
	return i.Role.Can(permission)
}

// tokenAllows is the limit an access token puts on top of the role.
func (i *Identity) tokenAllows(permission string) bool {
	if IsReadPermission(permission) {
		return true
	}
	if i.ReadOnly {
		return false
	}
	if i.IsToken() {
		return i.TokenScope == OperatorTokenScopeWrite && IsOperatorTokenWritePermission(permission)
	}
	return true
}

// MFAProblem returns the reason the session may not act yet, or nil. An
// enabled second factor must be verified in every scope. In the admin scope
// administrators must also have one at all.
func (i *Identity) MFAProblem() error {
	switch {
	case i.MFAEnabled && !i.MFAVerified:
		return httpx.MFARequired("Enter the code of your second factor to continue.")
	case i.mfaSetupRequired():
		return httpx.MFARequired("This role requires a second factor. Set it up before using the operations center.")
	}
	return nil
}

func (i *Identity) mfaSetupRequired() bool {
	return i.Scope == ScopeAdmin && i.Role.RequiresMFA() && !i.MFAEnabled
}

// Info returns the SessionInfo of the contract.
func (i *Identity) Info() contract.SessionInfo {
	perms := PermissionsOf(i.Role)
	perms = slices.DeleteFunc(perms, func(p string) bool { return !i.tokenAllows(p) })
	return contract.SessionInfo{
		User: contract.SessionUser{ID: i.UserID.String(), Email: i.Email, DisplayName: i.DisplayName,
			Role: string(i.Role), Locale: i.Locale, MFAEnabled: i.MFAEnabled},
		MFAVerified: i.MFAVerified, Permissions: perms, ExpiresAt: contract.T(i.ExpiresAt),
		PasswordChangeRequired: i.MustChangePassword, MFASetupRequired: i.mfaSetupRequired(),
	}
}

func (s *Service) lifetimes(scope string) (idle, max time.Duration) {
	if scope == ScopeAdmin {
		return s.opt.AdminSessionIdle, s.opt.AdminSessionMax
	}
	return s.opt.WebSessionIdle, s.opt.WebSessionMax
}

// createSession inserts a session and returns its token. The token is shown
// to the client once (in the cookie); the database holds only its hash.
func (s *Service) createSession(ctx context.Context, q Querier, userID uuid.UUID, scope string, ip netip.Addr, userAgent string) (string, uuid.UUID, time.Time, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", uuid.Nil, time.Time{}, fmt.Errorf("auth: session id: %w", err)
	}
	token := NewToken()
	now := s.now()
	_, max := s.lifetimes(scope)
	expires := now.Add(max)
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	_, err = q.Exec(ctx, `INSERT INTO sessions (id, user_id, token_hash, scope, mfa_verified, ip, user_agent, created_at, last_seen_at, expires_at)
		VALUES ($1, $2, $3, $4, false, $5, $6, $7, $7, $8)`,
		id, userID, HashToken(token), scope, ipArg(ip), userAgent, now, expires)
	if err != nil {
		return "", uuid.Nil, time.Time{}, fmt.Errorf("auth: create session: %w", err)
	}
	return token, id, expires, nil
}

// errNoSession is the uniform answer for a missing, expired or revoked session.
var errNoSession = httpx.Unauthenticated("Sign in to continue.")

// Authenticate resolves a session token of the given scope. It enforces the
// absolute and the idle expiry and refreshes last_seen_at at most once per
// minute.
func (s *Service) Authenticate(ctx context.Context, token, scope string) (*Identity, error) {
	if token == "" || len(token) > 128 {
		return nil, errNoSession
	}
	now := s.now()
	var (
		id       Identity
		lastSeen time.Time
		status   string
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, s.scope, s.mfa_verified, s.last_seen_at, s.expires_at,
		       u.id, u.email::text, u.display_name, u.role, u.locale, `+MFAEnabledSQL+`, u.must_change_password, u.status
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.scope = $2 AND s.revoked_at IS NULL AND u.deleted_at IS NULL`,
		HashToken(token), scope).Scan(&id.SessionID, &id.Scope, &id.MFAVerified, &lastSeen, &id.ExpiresAt,
		&id.UserID, &id.Email, &id.DisplayName, &id.Role, &id.Locale, &id.MFAEnabled, &id.MustChangePassword, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoSession
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load session: %w", err)
	}
	idle, _ := s.lifetimes(scope)
	if status != "active" || !now.Before(id.ExpiresAt) || now.Sub(lastSeen) > idle {
		_, _ = s.pool.Exec(ctx, `UPDATE sessions SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id.SessionID, now)
		return nil, errNoSession
	}
	if scope == ScopeAdmin && !id.Role.AtLeast(RoleAnalyst) {
		return nil, errNoSession // role was lowered after the login
	}
	if now.Sub(lastSeen) > time.Minute {
		_, _ = s.pool.Exec(ctx, `UPDATE sessions SET last_seen_at = $2 WHERE id = $1`, id.SessionID, now)
	}
	id.AbsoluteExpiresAt = id.ExpiresAt
	// What the client sees as expiry is whichever limit comes first.
	if idleEnd := now.Add(idle); idleEnd.Before(id.ExpiresAt) {
		id.ExpiresAt = idleEnd
	}
	return &id, nil
}

// rotateSession replaces the token of a session (after a privilege change:
// second factor verified, password changed) and returns the new one. The old
// token stops working at once.
func (s *Service) rotateSession(ctx context.Context, q Querier, sessionID uuid.UUID, mfaVerified bool) (string, error) {
	token := NewToken()
	tag, err := q.Exec(ctx, `UPDATE sessions SET token_hash = $2, mfa_verified = $3, last_seen_at = $4
		WHERE id = $1 AND revoked_at IS NULL`, sessionID, HashToken(token), mfaVerified, s.now())
	if err != nil {
		return "", fmt.Errorf("auth: rotate session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", errNoSession
	}
	return token, nil
}

// SessionView is one entry of the "my sessions" list.
type SessionView struct {
	ID          string        `json:"id"`
	Scope       string        `json:"scope"`
	Current     bool          `json:"current"`
	MFAVerified bool          `json:"mfa_verified"`
	IP          *string       `json:"ip"`
	UserAgent   string        `json:"user_agent"`
	CreatedAt   contract.Time `json:"created_at"`
	LastSeenAt  contract.Time `json:"last_seen_at"`
	ExpiresAt   contract.Time `json:"expires_at"`
}

// ListSessions returns the active sessions of the identity's user.
func (s *Service) ListSessions(ctx context.Context, id *Identity) ([]SessionView, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, scope, mfa_verified, host(ip), user_agent, created_at, last_seen_at, expires_at
		FROM sessions WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2 ORDER BY last_seen_at DESC LIMIT 100`,
		id.UserID, s.now())
	if err != nil {
		return nil, fmt.Errorf("auth: list sessions: %w", err)
	}
	defer rows.Close()
	out := []SessionView{}
	for rows.Next() {
		var v SessionView
		var sid uuid.UUID
		if err := rows.Scan(&sid, &v.Scope, &v.MFAVerified, &v.IP, &v.UserAgent, &v.CreatedAt, &v.LastSeenAt, &v.ExpiresAt); err != nil {
			return nil, fmt.Errorf("auth: scan session: %w", err)
		}
		v.ID, v.Current = sid.String(), sid == id.SessionID
		out = append(out, v)
	}
	return out, rows.Err()
}

// RevokeSession ends one session of the identity's own user. Ownership is
// part of the WHERE clause, so a foreign session ID is simply not found.
func (s *Service) RevokeSession(ctx context.Context, id *Identity, sessionID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `UPDATE sessions SET revoked_at = $3 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`,
		sessionID, id.UserID, s.now())
	if err != nil {
		return fmt.Errorf("auth: revoke session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound("Session")
	}
	return nil
}

// RevokeAllSessions ends every session of a user except one (uuid.Nil: all).
// Call it when a password changes, a role is lowered or an account is
// disabled.
func (s *Service) RevokeAllSessions(ctx context.Context, q Querier, userID, except uuid.UUID) error {
	_, err := q.Exec(ctx, `UPDATE sessions SET revoked_at = $3 WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
		userID, except, s.now())
	if err != nil {
		return fmt.Errorf("auth: revoke sessions: %w", err)
	}
	return nil
}
