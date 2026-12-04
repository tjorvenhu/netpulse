package auth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Box encrypts small secrets at rest (TOTP secrets, notification channel
// configuration) with AES-256-GCM. Every purpose gets its own key, derived
// from the server secret key, so a ciphertext of one purpose cannot be
// replayed as another. Like platform.Sealer it holds a key ring: the current
// secret seals, previous secrets (NETPULSE_SECRET_KEY_PREVIOUS) only open.
type Box struct {
	// aeads[0] belongs to the current key.
	aeads []cipher.AEAD
}

// NewBox derives the key for purpose from the 32-byte server secret and from
// each previous secret.
func NewBox(secretKey []byte, purpose string, previous ...[]byte) (*Box, error) {
	b := &Box{}
	for i, k := range append([][]byte{secretKey}, previous...) {
		if len(k) != 32 {
			return nil, fmt.Errorf("auth: secret key must be 32 bytes, got %d", len(k))
		}
		if i > 0 && bytes.Equal(k, secretKey) {
			continue
		}
		block, err := aes.NewCipher(deriveKey(k, "enc/"+purpose))
		if err != nil {
			return nil, fmt.Errorf("auth: cipher: %w", err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("auth: gcm: %w", err)
		}
		b.aeads = append(b.aeads, aead)
	}
	return b, nil
}

func deriveKey(secret []byte, label string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("netpulse/v1/" + label))
	return m.Sum(nil)
}

// boxVersion prefixes every ciphertext so the format can change later.
const boxVersion = 1

// Seal encrypts plaintext with the current key. aad binds the ciphertext to
// its row (for example the user ID): moved to another row it does not
// decrypt.
func (b *Box) Seal(plaintext, aad []byte) ([]byte, error) {
	aead := b.aeads[0]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("auth: nonce: %w", err)
	}
	out := append([]byte{boxVersion}, nonce...)
	return aead.Seal(out, nonce, plaintext, aad), nil
}

// ErrDecrypt is returned for any ciphertext that cannot be opened.
var ErrDecrypt = errors.New("auth: cannot decrypt stored secret")

// Open decrypts a value produced by Seal with the same aad and any key of
// the ring.
func (b *Box) Open(ciphertext, aad []byte) ([]byte, error) {
	pt, _, err := b.open(ciphertext, aad)
	return pt, err
}

func (b *Box) open(ciphertext, aad []byte) ([]byte, int, error) {
	for i, aead := range b.aeads {
		n := aead.NonceSize()
		if len(ciphertext) < 1+n+aead.Overhead() || ciphertext[0] != boxVersion {
			return nil, -1, ErrDecrypt
		}
		if pt, err := aead.Open(nil, ciphertext[1:1+n], ciphertext[1+n:], aad); err == nil {
			return pt, i, nil
		}
	}
	return nil, -1, ErrDecrypt
}

// Reseal makes sure a value is sealed with the current key, see
// platform.Sealer.Reseal.
func (b *Box) Reseal(ciphertext, aad []byte) (out []byte, resealed bool, err error) {
	pt, i, err := b.open(ciphertext, aad)
	if err != nil {
		return nil, false, err
	}
	if i == 0 {
		return ciphertext, false, nil
	}
	out, err = b.Seal(pt, aad)
	return out, err == nil, err
}

// NewToken returns a random 256-bit token in URL-safe text form.
func NewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("auth: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken returns the SHA-256 of a token. Only this is stored.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func randomBase32(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic("auth: no randomness: " + err.Error())
	}
	return lowerBase32.EncodeToString(b)
}

// NewOneTimeCode returns a short code for people to type (node claim codes,
// recovery codes): 50 bits as xxxxx-xxxxx.
func NewOneTimeCode() string {
	s := randomBase32(7)[:10]
	return s[:5] + "-" + s[5:]
}

// NormalizeCode lower-cases a typed code and drops spaces.
func NormalizeCode(code string) string {
	return strings.ToLower(strings.Join(strings.Fields(code), ""))
}

func constantTimeEqual(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }

// Recovery codes are stored as an HMAC under a key derived from the server
// secret. The MAC cannot be recomputed without the code, so a rotation of
// NETPULSE_SECRET_KEY cannot move existing hashes to the new key. Each stored
// hash therefore names its key ("<key id>:<hex>"), every key of the ring is
// tried when a code is used, and the rekey command counts the accounts whose
// codes still depend on an older key. Hashes from before the key id existed
// are plain hex and are checked against every key.

// recoveryKeyID names a recovery MAC key without revealing it.
func recoveryKeyID(macKey []byte) string {
	m := hmac.New(sha256.New, macKey)
	m.Write([]byte("netpulse/v1/key-id"))
	return hex.EncodeToString(m.Sum(nil)[:4])
}

// RecoveryKeyID is the key id that recovery codes made with secretKey carry.
func RecoveryKeyID(secretKey []byte) string {
	return recoveryKeyID(deriveKey(secretKey, "mac/recovery"))
}

func recoveryMAC(macKey []byte, code string) string {
	m := hmac.New(sha256.New, macKey)
	m.Write([]byte(NormalizeCode(code)))
	return hex.EncodeToString(m.Sum(nil))
}

// CountStaleRecoveryCodes counts the accounts with at least one recovery
// code that is not bound to the key of secretKey: made with an older key, or
// before hashes carried a key id.
func CountStaleRecoveryCodes(ctx context.Context, q Querier, secretKey []byte) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM users u
		WHERE EXISTS (SELECT 1 FROM unnest(u.recovery_codes_hash) h WHERE NOT starts_with(h, $1))`,
		RecoveryKeyID(secretKey)+":").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("auth: count recovery codes: %w", err)
	}
	return n, nil
}

// recoveryHash is the stored form of a new recovery code: current key.
func (s *Service) recoveryHash(code string) string {
	return recoveryKeyID(s.macKeys[0]) + ":" + recoveryMAC(s.macKeys[0], code)
}

// matchRecovery returns the stored hash that code matches.
func (s *Service) matchRecovery(code string, stored []string) (string, bool) {
	macs := make(map[string]string, len(s.macKeys))
	var match string
	for _, h := range stored {
		id, sum, tagged := strings.Cut(h, ":")
		for _, k := range s.macKeys {
			kid := recoveryKeyID(k)
			if tagged && id != kid {
				continue
			}
			if !tagged {
				sum = h
			}
			if _, ok := macs[kid]; !ok {
				macs[kid] = recoveryMAC(k, code)
			}
			if constantTimeEqual([]byte(sum), []byte(macs[kid])) {
				match = h
			}
		}
	}
	return match, match != ""
}
