package auth

import (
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
// replayed as another.
type Box struct{ aead cipher.AEAD }

// NewBox derives the key for purpose from the 32-byte server secret.
func NewBox(secretKey []byte, purpose string) (*Box, error) {
	if len(secretKey) != 32 {
		return nil, fmt.Errorf("auth: secret key must be 32 bytes, got %d", len(secretKey))
	}
	block, err := aes.NewCipher(deriveKey(secretKey, "enc/"+purpose))
	if err != nil {
		return nil, fmt.Errorf("auth: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("auth: gcm: %w", err)
	}
	return &Box{aead: aead}, nil
}

func deriveKey(secret []byte, label string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("netpulse/v1/" + label))
	return m.Sum(nil)
}

// boxVersion prefixes every ciphertext so the format can change later.
const boxVersion = 1

// Seal encrypts plaintext. aad binds the ciphertext to its row (for example
// the user ID): moved to another row it does not decrypt.
func (b *Box) Seal(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("auth: nonce: %w", err)
	}
	out := append([]byte{boxVersion}, nonce...)
	return b.aead.Seal(out, nonce, plaintext, aad), nil
}

// ErrDecrypt is returned for any ciphertext that cannot be opened.
var ErrDecrypt = errors.New("auth: cannot decrypt stored secret")

// Open decrypts a value produced by Seal with the same aad.
func (b *Box) Open(ciphertext, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(ciphertext) < 1+n+b.aead.Overhead() || ciphertext[0] != boxVersion {
		return nil, ErrDecrypt
	}
	pt, err := b.aead.Open(nil, ciphertext[1:1+n], ciphertext[1+n:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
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

func (s *Service) recoveryHash(code string) string {
	m := hmac.New(sha256.New, s.macKey)
	m.Write([]byte(NormalizeCode(code)))
	return hex.EncodeToString(m.Sum(nil))
}
