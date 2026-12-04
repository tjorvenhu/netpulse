package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Operator access tokens let an AI assistant read the operations center
// through the MCP endpoint. A token belongs to one staff account, acts with
// the read permissions of that account only (Identity.ReadOnly) and is
// accepted by nothing but the MCP endpoint: the session middleware of the
// admin API ignores the Authorization header.
const (
	OperatorTokenPrefix         = "npo"
	OperatorTokenDefaultDays    = 30
	OperatorTokenMaxDays        = 90
	operatorTokenPrefixLen      = 8
	maxOperatorTokensPerUser    = 10
	maxOperatorTokensListed     = 100
	operatorTokenLastUsedUpdate = time.Minute
)

// OperatorToken is the public description of a token. The secret is not part
// of it.
type OperatorToken struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Prefix     string         `json:"prefix"`
	CreatedAt  contract.Time  `json:"created_at"`
	LastUsedAt *contract.Time `json:"last_used_at"`
	ExpiresAt  contract.Time  `json:"expires_at"`
	RevokedAt  *contract.Time `json:"revoked_at"`
}

// CreatedOperatorToken is the answer to a create request. Token is the only
// time the full token is shown.
type CreatedOperatorToken struct {
	OperatorToken
	Token string `json:"token"`
}

// OperatorTokenCreate is the body of POST /operator-tokens.
type OperatorTokenCreate struct {
	Name string `json:"name"`
	// ExpiresInDays is 1 to 90, 30 when absent or 0.
	ExpiresInDays int `json:"expires_in_days"`
}

const operatorTokenColumns = `id, name, prefix, created_at, last_used_at, expires_at, revoked_at`

func scanOperatorToken(row pgx.Row) (OperatorToken, error) {
	var t OperatorToken
	var id uuid.UUID
	err := row.Scan(&id, &t.Name, &t.Prefix, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt)
	t.ID = id.String()
	return t, err
}

// CreateOperatorToken creates a token npo_<prefix>_<secret> for the user.
// Only the SHA-256 of the full token is stored. The caller writes the audit
// row in the same transaction.
func (s *Service) CreateOperatorToken(ctx context.Context, q Querier, userID uuid.UUID, in OperatorTokenCreate) (*CreatedOperatorToken, error) {
	in.Name = strings.TrimSpace(in.Name)
	var fields []contract.ProblemField
	if in.Name == "" || len([]rune(in.Name)) > 80 {
		fields = append(fields, httpx.Field("name", "must have 1 to 80 characters"))
	}
	if in.ExpiresInDays == 0 {
		in.ExpiresInDays = OperatorTokenDefaultDays
	}
	if in.ExpiresInDays < 1 || in.ExpiresInDays > OperatorTokenMaxDays {
		fields = append(fields, httpx.Field("expires_in_days", fmt.Sprintf("must be between 1 and %d", OperatorTokenMaxDays)))
	}
	if len(fields) > 0 {
		return nil, httpx.Validation("The token needs a name and an expiry of 1 to 90 days.", fields...)
	}
	now := s.now()
	// The lock keeps the per-account cap exact under concurrent creates.
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoSession
	}
	if err != nil {
		return nil, fmt.Errorf("auth: lock token owner: %w", err)
	}
	if status != "active" {
		return nil, httpx.Conflict("The account is not active.")
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM operator_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2`,
		userID, now).Scan(&n); err != nil {
		return nil, fmt.Errorf("auth: count operator tokens: %w", err)
	}
	if n >= maxOperatorTokensPerUser {
		return nil, httpx.Conflict(fmt.Sprintf("An account can have at most %d active access tokens. Revoke one first.", maxOperatorTokensPerUser))
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("auth: token id: %w", err)
	}
	prefix := randomBase32(5)[:operatorTokenPrefixLen]
	plain := OperatorTokenPrefix + "_" + prefix + "_" + randomBase32(32)
	expires := now.Add(time.Duration(in.ExpiresInDays) * 24 * time.Hour)
	t, err := scanOperatorToken(q.QueryRow(ctx, `INSERT INTO operator_tokens (id, user_id, name, prefix, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+operatorTokenColumns,
		id, userID, in.Name, prefix, HashToken(plain), expires, now))
	if err != nil {
		return nil, fmt.Errorf("auth: create operator token: %w", err)
	}
	return &CreatedOperatorToken{OperatorToken: t, Token: plain}, nil
}

// ListOperatorTokens returns the tokens of a user, newest first, revoked and
// expired ones included.
func (s *Service) ListOperatorTokens(ctx context.Context, userID uuid.UUID) ([]OperatorToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+operatorTokenColumns+` FROM operator_tokens
		WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, userID, maxOperatorTokensListed)
	if err != nil {
		return nil, fmt.Errorf("auth: list operator tokens: %w", err)
	}
	defer rows.Close()
	out := []OperatorToken{}
	for rows.Next() {
		t, err := scanOperatorToken(rows)
		if err != nil {
			return nil, fmt.Errorf("auth: scan operator token: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeOperatorToken revokes a token of the user. Someone else's token, an
// unknown one and one already revoked are all "not found".
func (s *Service) RevokeOperatorToken(ctx context.Context, q Querier, id, userID uuid.UUID) (OperatorToken, error) {
	t, err := scanOperatorToken(q.QueryRow(ctx, `UPDATE operator_tokens SET revoked_at = $3
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL RETURNING `+operatorTokenColumns, id, userID, s.now()))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, httpx.NotFound("Access token")
	}
	if err != nil {
		return t, fmt.Errorf("auth: revoke operator token: %w", err)
	}
	return t, nil
}

var errBadOperatorToken = httpx.Unauthenticated("The access token is not valid, expired or revoked.")

// AuthenticateOperatorToken resolves a token of the form npo_<prefix>_<secret>
// to a read-only identity of scope admin. It refuses a token that is
// unknown, expired or revoked, and one whose account is disabled, deleted,
// scheduled for deletion, below analyst, must change its password, or has
// no second factor although its role requires one.
func (s *Service) AuthenticateOperatorToken(ctx context.Context, plain string) (*Identity, error) {
	parts := strings.Split(plain, "_")
	if len(plain) > 100 || len(parts) != 3 || parts[0] != OperatorTokenPrefix || len(parts[1]) != operatorTokenPrefixLen || parts[2] == "" {
		return nil, errBadOperatorToken
	}
	now := s.now()
	var (
		id       Identity
		hash     []byte
		lastUsed *time.Time
		status   string
	)
	err := s.pool.QueryRow(ctx, `SELECT t.id, t.token_hash, t.last_used_at, t.expires_at,
			u.id, u.email::text, u.display_name, u.role, u.locale, `+MFAEnabledSQL+`, u.must_change_password, u.status
		FROM operator_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.prefix = $1 AND t.revoked_at IS NULL AND t.expires_at > $2
		  AND u.deleted_at IS NULL AND u.deletion_requested_at IS NULL`, parts[1], now).Scan(
		&id.TokenID, &hash, &lastUsed, &id.ExpiresAt,
		&id.UserID, &id.Email, &id.DisplayName, &id.Role, &id.Locale, &id.MFAEnabled, &id.MustChangePassword, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errBadOperatorToken
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load operator token: %w", err)
	}
	if !constantTimeEqual(hash, HashToken(plain)) {
		return nil, errBadOperatorToken
	}
	id.Scope, id.ReadOnly, id.AbsoluteExpiresAt = ScopeAdmin, true, id.ExpiresAt
	// The token was created in a session that had presented its second
	// factor. Whether the account still has one is checked here.
	id.MFAVerified = id.MFAEnabled
	switch {
	case status != "active", !id.Role.AtLeast(RoleAnalyst):
		return nil, errBadOperatorToken
	case id.mfaSetupRequired():
		return nil, httpx.MFARequired("The role of this account requires a second factor. Set it up in the operations center before using an access token.")
	case id.MustChangePassword:
		return nil, httpx.PasswordChangeRequired()
	}
	if lastUsed == nil || now.Sub(*lastUsed) > operatorTokenLastUsedUpdate {
		_, _ = s.pool.Exec(ctx, `UPDATE operator_tokens SET last_used_at = $2 WHERE id = $1`, id.TokenID, now)
	}
	return &id, nil
}
