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

// API key scopes. A key never grants more than reading public data: it
// exists to give a caller its own, higher rate limit and to make use
// attributable.
const (
	KeyScopeRead    = "read"    // public API with the key's own rate limit
	KeyScopeExplore = "explore" // larger result caps on GET /measurements
)

// KeyScopes lists the valid scopes.
var KeyScopes = []string{KeyScopeRead, KeyScopeExplore}

const (
	keyPrefixLen       = 8
	maxKeysPerUser     = 10
	defaultKeyRate     = 120
	maxKeyRatePerMin   = 6000
	keyLastUsedRefresh = time.Minute
)

// APIKey is the public description of a key. The secret is not part of it.
type APIKey struct {
	ID              string         `json:"id"`
	UserID          *string        `json:"user_id"`
	Name            string         `json:"name"`
	Prefix          string         `json:"prefix"`
	Scopes          []string       `json:"scopes"`
	RateLimitPerMin int            `json:"rate_limit_per_min"`
	LastUsedAt      *contract.Time `json:"last_used_at"`
	ExpiresAt       *contract.Time `json:"expires_at"`
	RevokedAt       *contract.Time `json:"revoked_at"`
	CreatedAt       contract.Time  `json:"created_at"`
}

// CreatedAPIKey is the answer to a create or rotate request. Key is the only
// time the full key is shown.
type CreatedAPIKey struct {
	APIKey
	Key string `json:"key"`
}

// CreateAPIKeyInput describes a new key.
type CreateAPIKeyInput struct {
	UserID          *uuid.UUID
	Name            string
	Scopes          []string
	RateLimitPerMin int
	ExpiresAt       *time.Time
}

const apiKeyColumns = `id, user_id, name, prefix, scopes, rate_limit_per_min, last_used_at, expires_at, revoked_at, created_at`

func scanAPIKey(row pgx.Row) (APIKey, error) {
	var k APIKey
	var id uuid.UUID
	var userID *uuid.UUID
	err := row.Scan(&id, &userID, &k.Name, &k.Prefix, &k.Scopes, &k.RateLimitPerMin, &k.LastUsedAt, &k.ExpiresAt, &k.RevokedAt, &k.CreatedAt)
	k.ID = id.String()
	if userID != nil {
		s := userID.String()
		k.UserID = &s
	}
	return k, err
}

// CreateAPIKey creates a key np_<prefix>_<secret>. Only the SHA-256 of the
// full key is stored.
func (s *Service) CreateAPIKey(ctx context.Context, q Querier, in CreateAPIKeyInput) (*CreatedAPIKey, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return nil, httpx.Validation("The key needs a name.", httpx.Field("name", "must have 1 to 80 characters"))
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{KeyScopeRead}
	}
	for _, sc := range in.Scopes {
		if sc != KeyScopeRead && sc != KeyScopeExplore {
			return nil, httpx.Validation("Unknown scope.", httpx.Field("scopes", "must be a subset of: "+strings.Join(KeyScopes, ", ")))
		}
	}
	if in.RateLimitPerMin == 0 {
		in.RateLimitPerMin = defaultKeyRate
	}
	if in.RateLimitPerMin < 1 || in.RateLimitPerMin > maxKeyRatePerMin {
		return nil, httpx.Validation("The rate limit is out of range.", httpx.Field("rate_limit_per_min", fmt.Sprintf("must be between 1 and %d", maxKeyRatePerMin)))
	}
	now := s.now()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return nil, httpx.Validation("The expiry lies in the past.", httpx.Field("expires_at", "must be in the future"))
	}
	if in.UserID != nil {
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE user_id = $1 AND revoked_at IS NULL`, *in.UserID).Scan(&n); err != nil {
			return nil, fmt.Errorf("auth: count keys: %w", err)
		}
		if n >= maxKeysPerUser {
			return nil, httpx.Conflict(fmt.Sprintf("An account can have at most %d active API keys. Revoke one first.", maxKeysPerUser))
		}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("auth: key id: %w", err)
	}
	prefix := randomBase32(5)[:keyPrefixLen]
	plain := "np_" + prefix + "_" + randomBase32(32)
	k, err := scanAPIKey(q.QueryRow(ctx, `INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes, rate_limit_per_min, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING `+apiKeyColumns,
		id, in.UserID, in.Name, prefix, HashToken(plain), in.Scopes, in.RateLimitPerMin, in.ExpiresAt, now))
	if err != nil {
		return nil, fmt.Errorf("auth: create api key: %w", err)
	}
	return &CreatedAPIKey{APIKey: k, Key: plain}, nil
}

// KeyIdentity is the API key of a request.
type KeyIdentity struct {
	ID              uuid.UUID
	UserID          *uuid.UUID
	Prefix          string
	Scopes          []string
	RateLimitPerMin int
}

// HasScope reports whether the key carries the scope.
func (k *KeyIdentity) HasScope(scope string) bool {
	for _, s := range k.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

var errBadKey = httpx.Unauthenticated("The API key is not valid, expired or revoked.")

// AuthenticateAPIKey resolves a key of the form np_<prefix>_<secret>. The row
// is found by the public prefix; the hash is then compared in constant time.
func (s *Service) AuthenticateAPIKey(ctx context.Context, plain string) (*KeyIdentity, error) {
	parts := strings.Split(plain, "_")
	if len(parts) != 3 || parts[0] != "np" || len(parts[1]) != keyPrefixLen || len(plain) > 100 {
		return nil, errBadKey
	}
	now := s.now()
	var (
		k        KeyIdentity
		hash     []byte
		lastUsed *time.Time
	)
	err := s.pool.QueryRow(ctx, `SELECT k.id, k.user_id, k.prefix, k.scopes, k.rate_limit_per_min, k.key_hash, k.last_used_at
		FROM api_keys k LEFT JOIN users u ON u.id = k.user_id
		WHERE k.prefix = $1 AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > $2)
		  AND (k.user_id IS NULL OR (u.deleted_at IS NULL AND u.deletion_requested_at IS NULL AND u.status = 'active'))`, parts[1], now).Scan(
		&k.ID, &k.UserID, &k.Prefix, &k.Scopes, &k.RateLimitPerMin, &hash, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errBadKey
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load api key: %w", err)
	}
	if !constantTimeEqual(hash, HashToken(plain)) {
		return nil, errBadKey
	}
	if lastUsed == nil || now.Sub(*lastUsed) > keyLastUsedRefresh {
		_, _ = s.pool.Exec(ctx, `UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, k.ID, now)
	}
	return &k, nil
}

// ListAPIKeys returns the keys of a user, or all keys when userID is nil
// (admin view). Revoked keys are included, newest first.
func (s *Service) ListAPIKeys(ctx context.Context, userID *uuid.UUID) ([]APIKey, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+apiKeyColumns+` FROM api_keys
		WHERE ($1::uuid IS NULL OR user_id = $1) ORDER BY created_at DESC, id DESC LIMIT 500`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list api keys: %w", err)
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("auth: scan api key: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeAPIKey revokes a key. With owner set, the key must belong to that
// user (checked in SQL); nil revokes any key (admin).
func (s *Service) RevokeAPIKey(ctx context.Context, q Querier, id uuid.UUID, owner *uuid.UUID) (APIKey, error) {
	k, err := scanAPIKey(q.QueryRow(ctx, `UPDATE api_keys SET revoked_at = $3
		WHERE id = $1 AND revoked_at IS NULL AND ($2::uuid IS NULL OR user_id = $2) RETURNING `+apiKeyColumns, id, owner, s.now()))
	if errors.Is(err, pgx.ErrNoRows) {
		return k, httpx.NotFound("API key")
	}
	if err != nil {
		return k, fmt.Errorf("auth: revoke api key: %w", err)
	}
	return k, nil
}

// RotateAPIKey replaces a key: it creates a new one with the same name,
// scopes, limit and expiry and revokes the old one, in one transaction.
func (s *Service) RotateAPIKey(ctx context.Context, id uuid.UUID, owner *uuid.UUID) (*CreatedAPIKey, error) {
	var created *CreatedAPIKey
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		created, _, err = s.RotateAPIKeyIn(ctx, tx, id, owner)
		return err
	})
	return created, err
}

// RotateAPIKeyIn is RotateAPIKey inside the caller's transaction, so the
// audit row of the caller commits with it. It also returns the revoked key.
//
// A key that has expired is not rotated: its replacement would carry no
// expiry and so outlive the limit the old key was given. The caller must roll
// back on error, otherwise the old key stays revoked without a replacement.
func (s *Service) RotateAPIKeyIn(ctx context.Context, q Querier, id uuid.UUID, owner *uuid.UUID) (*CreatedAPIKey, APIKey, error) {
	old, err := s.RevokeAPIKey(ctx, q, id, owner)
	if err != nil {
		return nil, old, err
	}
	in := CreateAPIKeyInput{Name: old.Name, Scopes: old.Scopes, RateLimitPerMin: old.RateLimitPerMin}
	if old.UserID != nil {
		uid, err := uuid.Parse(*old.UserID)
		if err != nil {
			return nil, old, fmt.Errorf("auth: key owner: %w", err)
		}
		in.UserID = &uid
	}
	if old.ExpiresAt != nil {
		if !old.ExpiresAt.After(s.now()) {
			return nil, old, httpx.Conflict("The key has expired. Create a new key instead of rotating it.")
		}
		in.ExpiresAt = &old.ExpiresAt.Time
	}
	created, err := s.CreateAPIKey(ctx, q, in)
	return created, old, err
}
