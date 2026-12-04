package agentapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	// retired are keys past their end of validity or deactivated, newest
	// first. The signed key list names them with their end of validity so
	// that agents which pinned them stop trusting them.
	retired []protocol.ControllerKey
}

// maxRetiredAnnounced bounds how many retired keys the key list names. An
// agent pins at most 8 keys; older retirements reached it long ago or never
// will.
const maxRetiredAnnounced = 16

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

// Reload reads the keys again. The newest key that is still valid signs; all
// active keys are announced to agents so a rotation can overlap, and retired
// or deactivated keys are announced with their end of validity so that
// agents drop them.
func (k *KeyRing) Reload(ctx context.Context) error {
	rows, err := k.pool.Query(ctx, `
		SELECT key_id, public_key, private_key_enc, not_after, active FROM controller_keys
		ORDER BY created_at DESC, key_id`)
	if err != nil {
		return fmt.Errorf("agentapi: load controller keys: %w", err)
	}
	defer rows.Close()
	now := k.clock.Now()
	var signer signingKey
	var signers []signingKey
	var publics, retired []protocol.ControllerKey
	var openErr error
	for rows.Next() {
		var id string
		var pub, enc []byte
		var notAfter *time.Time
		var active bool
		if err := rows.Scan(&id, &pub, &enc, &notAfter, &active); err != nil {
			return fmt.Errorf("agentapi: load controller keys: %w", err)
		}
		if len(pub) != ed25519.PublicKeySize {
			continue
		}
		if !active || (notAfter != nil && !notAfter.After(now)) {
			// A deactivated key ends now at the latest, whatever its
			// row says.
			end := now
			if notAfter != nil && notAfter.Before(now) {
				end = *notAfter
			}
			end = end.UTC()
			if len(retired) < maxRetiredAnnounced {
				retired = append(retired, protocol.ControllerKey{KeyID: id, PublicKey: protocol.EncodePublicKey(pub), NotAfter: &end})
			}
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
	k.signer, k.signers, k.publics, k.retired = signer, signers, publics, retired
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
// an agent that pinned any of them accepts the list during a rotation. The
// list names the valid keys and, after them, the retired ones with their end
// of validity in the past.
func (k *KeyRing) SignKeyList(nodeID string, now time.Time) (*protocol.SignedKeyList, error) {
	k.mu.RLock()
	signers := k.signers
	keys := append(slices.Clone(k.publics), k.retired...)
	k.mu.RUnlock()
	raw, err := json.Marshal(protocol.KeyList{NodeID: nodeID, IssuedAt: now.UTC(), ControllerKeys: keys})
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

// SignResponse signs the message of an answer to an agent
// (protocol.ResponseSigningMessage) with every valid key, newest first, at
// most protocol.MaxResponseSignatures, and returns the value of
// protocol.HeaderResponseSignature. An agent that pinned any of the keys
// verifies the answer, also while a rotation overlaps.
func (k *KeyRing) SignResponse(msg []byte) string {
	k.mu.RLock()
	signers := k.signers
	k.mu.RUnlock()
	sigs := make([]protocol.KeySignature, 0, min(len(signers), protocol.MaxResponseSignatures))
	for _, s := range signers {
		if len(sigs) == protocol.MaxResponseSignatures {
			break
		}
		sigs = append(sigs, protocol.KeySignature{KeyID: s.id, Signature: protocol.Sign(s.priv, msg)})
	}
	return protocol.FormatResponseSignatures(sigs)
}

// KeyInfo describes one controller key for operators.
type KeyInfo struct {
	KeyID       string
	Fingerprint string
	Active      bool
	CreatedAt   time.Time
	NotAfter    *time.Time
}

// ListKeys returns all controller keys, newest first.
func ListKeys(ctx context.Context, pool *pgxpool.Pool) ([]KeyInfo, error) {
	rows, err := pool.Query(ctx, `SELECT key_id, public_key, active, created_at, not_after FROM controller_keys ORDER BY created_at DESC, key_id`)
	if err != nil {
		return nil, fmt.Errorf("agentapi: list controller keys: %w", err)
	}
	defer rows.Close()
	var out []KeyInfo
	for rows.Next() {
		var k KeyInfo
		var pub []byte
		if err := rows.Scan(&k.KeyID, &pub, &k.Active, &k.CreatedAt, &k.NotAfter); err != nil {
			return nil, fmt.Errorf("agentapi: list controller keys: %w", err)
		}
		k.Fingerprint = protocol.KeyFingerprint(pub)
		out = append(out, k)
	}
	return out, rows.Err()
}

// CreateKey adds a new active key. Being the newest, it signs plans once the
// servers reload their keys (within a minute). Agents learn it from the key
// list, which the older keys still sign.
func CreateKey(ctx context.Context, pool *pgxpool.Pool, sealer *platform.Sealer, clock platform.Clock) (KeyInfo, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return KeyInfo{}, err
	}
	k := KeyInfo{KeyID: "ck-" + protocol.KeyFingerprint(pub), Fingerprint: protocol.KeyFingerprint(pub), Active: true, CreatedAt: clock.Now()}
	_, err = pool.Exec(ctx, `
		INSERT INTO controller_keys (key_id, public_key, private_key_enc, active, created_at)
		VALUES ($1, $2, $3, true, $4)`, k.KeyID, []byte(pub), sealer.Seal(priv.Seed()), k.CreatedAt)
	if err != nil {
		return KeyInfo{}, fmt.Errorf("agentapi: create controller key: %w", err)
	}
	return k, nil
}

// ErrLastKey is returned when a change would leave no key that can sign.
var ErrLastKey = errors.New("agentapi: this is the only valid controller key")

// RetireKey sets the end of validity of a key. With notAfter in the past or
// deactivate set, the key stops signing and is no longer announced. Neither is
// allowed for the last key that is active and valid at notAfter.
func RetireKey(ctx context.Context, pool *pgxpool.Pool, keyID string, notAfter time.Time, deactivate bool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(keyLockKey)); err != nil {
			return err
		}
		var others int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM controller_keys
			WHERE active AND key_id <> $1 AND (not_after IS NULL OR not_after > $2)`, keyID, notAfter).Scan(&others); err != nil {
			return fmt.Errorf("agentapi: retire controller key: %w", err)
		}
		if others == 0 {
			return ErrLastKey
		}
		tag, err := tx.Exec(ctx, `UPDATE controller_keys SET not_after = $2, active = active AND NOT $3 WHERE key_id = $1`, keyID, notAfter, deactivate)
		if err != nil {
			return fmt.Errorf("agentapi: retire controller key: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("agentapi: controller key %q not found", keyID)
		}
		return nil
	})
}
