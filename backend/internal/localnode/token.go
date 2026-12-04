// Package localnode supports the measurement node that runs inside the server
// stack (docs/operations/deployment.md, "Built-in node"): the enrollment
// token it enrolls with and the public address the server sees it with.
//
// The node connects to the internal agent listener (NETPULSE_AGENT_INTERNAL_LISTEN)
// inside the compose network, never through the public domain. The agent API
// accepts its token on that listener only.
package localnode

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// Purpose is the value of enrollment_tokens.purpose for the token of the
// built-in node.
const Purpose = "local_node"

// TokenLabel is the label of the token in the operations center.
const TokenLabel = "Built-in node"

// TokenTag is put on the node that enrolls with the token.
const TokenTag = "built-in"

// MinTokenLength is the shortest token accepted from NETPULSE_LOCAL_NODE_TOKEN.
// The installer writes 64 hexadecimal characters.
const MinTokenLength = 32

// tokenLockKey serializes EnsureToken between server processes that start at
// the same time.
const tokenLockKey = 0x4e505f4c4f43414c // "NP_LOCAL"

// TokenState says what EnsureToken found or did.
type TokenState string

const (
	// TokenCreated: the token did not exist and was stored. Earlier tokens of
	// the built-in node were revoked.
	TokenCreated TokenState = "created"
	// TokenActive: the token exists and can be used.
	TokenActive TokenState = "active"
	// TokenRevoked: an operator revoked the token. It stays revoked.
	TokenRevoked TokenState = "revoked"
)

// ErrTokenTaken means the configured value is already the secret of an
// ordinary enrollment token. It is not turned into the token of the built-in
// node.
var ErrTokenTaken = errors.New("localnode: NETPULSE_LOCAL_NODE_TOKEN is the secret of another enrollment token")

// EnsureToken makes sure the enrollment token of the built-in node exists,
// stored like every enrollment token: as SHA-256 only. It is idempotent:
//
//   - A token with this secret that exists is left as it is. A token an
//     operator revoked stays revoked; a new secret in .env makes a new token.
//   - A new secret replaces the previous one: the token is created and every
//     earlier token of the built-in node that is still active is revoked.
//
// The token enrolls a platform node that is approved at once (the operator
// runs it on the own server), with the role probe: a node on the controller's
// host shares its fate and is no reference point for other nodes. It has no
// use limit; the agent API admits one active node per such token at a time
// instead (agentapi, enrollment).
func EnsureToken(ctx context.Context, pool *pgxpool.Pool, token string, now time.Time) (TokenState, uuid.UUID, error) {
	if len(token) < MinTokenLength {
		return "", uuid.Nil, fmt.Errorf("localnode: the token must have at least %d characters", MinTokenLength)
	}
	var (
		state TokenState
		id    uuid.UUID
	)
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(tokenLockKey)); err != nil {
			return fmt.Errorf("localnode: lock: %w", err)
		}
		hash := platform.HashToken(token)
		var (
			purpose string
			revoked *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT id, purpose, revoked_at FROM enrollment_tokens WHERE token_hash = $1`, hash).Scan(&id, &purpose, &revoked)
		switch {
		case err == nil && purpose != Purpose:
			return ErrTokenTaken
		case err == nil && revoked != nil:
			state = TokenRevoked
			return nil
		case err == nil:
			state = TokenActive
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("localnode: look up token: %w", err)
		}

		rows, err := tx.Query(ctx, `UPDATE enrollment_tokens SET revoked_at = $1
			WHERE purpose = $2 AND revoked_at IS NULL RETURNING id`, now, Purpose)
		if err != nil {
			return fmt.Errorf("localnode: revoke earlier tokens: %w", err)
		}
		replaced, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("localnode: revoke earlier tokens: %w", err)
		}
		id = platform.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO enrollment_tokens (id, token_hash, label, ownership, auto_approve, is_anchor,
				default_tags, purpose, created_at)
			VALUES ($1, $2, $3, 'platform', true, false, $4, $5, $6)`,
			id, hash, TokenLabel, []string{TokenTag}, Purpose, now); err != nil {
			return fmt.Errorf("localnode: store token: %w", err)
		}
		for _, old := range replaced {
			if err := auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, Action: "enrollment_token.revoke",
				EntityType: "enrollment_token", EntityID: old.String(),
				Details: map[string]any{"label": TokenLabel, "reason": "replaced by a new NETPULSE_LOCAL_NODE_TOKEN"}}); err != nil {
				return err
			}
		}
		state = TokenCreated
		return auth.WriteAudit(ctx, tx, auth.AuditEntry{ActorType: auth.ActorSystem, Action: "enrollment_token.create",
			EntityType: "enrollment_token", EntityID: id.String(),
			Details: map[string]any{"label": TokenLabel, "ownership": "platform", "auto_approve": true, "is_anchor": false,
				"default_tags": []string{TokenTag}, "purpose": Purpose}})
	})
	if err != nil {
		return "", uuid.Nil, err
	}
	return state, id, nil
}
