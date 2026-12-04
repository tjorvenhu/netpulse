package agentapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/protocol"
)

// keyLockKey serializes key creation between processes starting together.
const keyLockKey = 0x4e505f4b4559 // "NP_KEY"

// KeyRing holds the controller keys that sign plans (table controller_keys).
// Private keys are stored sealed with the server secret.
type KeyRing struct {
	pool   *pgxpool.Pool
	sealer *platform.Sealer
	clock  platform.Clock

	mu      sync.RWMutex
	signer  signingKey
	signers []signingKey // every valid key that could be opened, newest first
	publics []protocol.ControllerKey
}

type signingKey struct {
	id   string
	priv ed25519.PrivateKey
}

// LoadOrCreateKeys loads the active keys and generates the first one when the
// table is empty.
func LoadOrCreateKeys(ctx context.Context, pool *pgxpool.Pool, sealer *platform.Sealer, clock platform.Clock) (*KeyRing, error) {
	k := &KeyRing{pool: pool, sealer: sealer, clock: clock}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(keyLockKey)); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM controller_keys WHERE active").Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO controller_keys (key_id, public_key, private_key_enc, active, created_at)
			VALUES ($1, $2, $3, true, $4)`,
			"ck-"+protocol.KeyFingerprint(pub), []byte(pub), sealer.Seal(priv.Seed()), clock.Now())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("agentapi: controller key: %w", err)
	}
	if err := k.Reload(ctx); err != nil {
		return nil, err
	}
	return k, nil
}

// Reload reads the active keys again. The newest key that is still valid
// signs; all active keys are announced to agents so a rotation can overlap.
func (k *KeyRing) Reload(ctx context.Context) error {
	rows, err := k.pool.Query(ctx, `
		SELECT key_id, public_key, private_key_enc, not_after FROM controller_keys
		WHERE active ORDER BY created_at DESC, key_id`)
	if err != nil {
		return fmt.Errorf("agentapi: load controller keys: %w", err)
	}
	defer rows.Close()
	now := k.clock.Now()
	var signer signingKey
	var signers []signingKey
	var publics []protocol.ControllerKey
	var openErr error
	for rows.Next() {
		var id string
		var pub, enc []byte
		var notAfter *time.Time
		if err := rows.Scan(&id, &pub, &enc, &notAfter); err != nil {
			return fmt.Errorf("agentapi: load controller keys: %w", err)
		}
		if len(pub) != ed25519.PublicKeySize || (notAfter != nil && !notAfter.After(now)) {
			continue
		}
		publics = append(publics, protocol.ControllerKey{KeyID: id, PublicKey: protocol.EncodePublicKey(pub), NotAfter: notAfter})
		seed, err := k.sealer.Open(enc)
		if err != nil || len(seed) != ed25519.SeedSize {
			openErr = fmt.Errorf("agentapi: controller key %s cannot be opened with NETPULSE_SECRET_KEY", id)
			continue
		}
		priv := ed25519.NewKeyFromSeed(seed)
		if !priv.Public().(ed25519.PublicKey).Equal(ed25519.PublicKey(pub)) {
			openErr = fmt.Errorf("agentapi: controller key %s does not match its public key", id)
			continue
		}
		signers = append(signers, signingKey{id: id, priv: priv})
		if signer.priv == nil {
			signer = signers[0]
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("agentapi: load controller keys: %w", err)
	}
	if signer.priv == nil {
		if openErr != nil {
			return openErr
		}
		return errors.New("agentapi: no usable controller key")
	}
	k.mu.Lock()
	k.signer, k.signers, k.publics = signer, signers, publics
	k.mu.Unlock()
	return nil
}

// Public returns the keys agents should trust.
func (k *KeyRing) Public() []protocol.ControllerKey {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return append([]protocol.ControllerKey(nil), k.publics...)
}

// SignPlan signs the exact plan bytes.
func (k *KeyRing) SignPlan(planJSON []byte) protocol.SignedPlan {
	k.mu.RLock()
	s := k.signer
	k.mu.RUnlock()
	return protocol.SignedPlan{
		KeyID:     s.id,
		Signature: protocol.Sign(s.priv, protocol.PlanSigningMessage(planJSON)),
		Plan:      planJSON,
	}
}

// SignKeyList signs the announced keys for one node with every valid key, so
// an agent that pinned any of them accepts the list during a rotation.
func (k *KeyRing) SignKeyList(nodeID string, now time.Time) (*protocol.SignedKeyList, error) {
	k.mu.RLock()
	signers, publics := k.signers, k.publics
	k.mu.RUnlock()
	raw, err := json.Marshal(protocol.KeyList{NodeID: nodeID, IssuedAt: now.UTC(), ControllerKeys: publics})
	if err != nil {
		return nil, fmt.Errorf("agentapi: key list: %w", err)
	}
	msg := protocol.KeyListSigningMessage(raw)
	out := &protocol.SignedKeyList{KeyList: raw}
	for _, s := range signers {
		out.Signatures = append(out.Signatures, protocol.KeySignature{KeyID: s.id, Signature: protocol.Sign(s.priv, msg)})
	}
	return out, nil
}
