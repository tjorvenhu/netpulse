package platform

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// SecretKeySize is the length of NETPULSE_SECRET_KEY after decoding.
const SecretKeySize = 32

// sealVersion prefixes every sealed value so the format can change later.
const sealVersion = 0x01

// ErrSealed is returned by Open for anything that is not a value sealed with
// this key: truncated, tampered, or sealed with another key.
var ErrSealed = errors.New("platform: sealed value cannot be opened")

// ParseSecretKey decodes NETPULSE_SECRET_KEY (32 bytes, base64, standard or
// URL alphabet, with or without padding).
func ParseSecretKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("secret key is empty")
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != SecretKeySize {
				return nil, fmt.Errorf("secret key must decode to %d bytes, got %d", SecretKeySize, len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("secret key is not valid base64")
}

// DeriveKey derives a purpose-bound 32 byte key from the server secret, so
// that sealing, session signing and other uses never share key material.
func DeriveKey(secret []byte, purpose string) ([]byte, error) {
	if len(secret) != SecretKeySize {
		return nil, fmt.Errorf("platform: secret key must be %d bytes", SecretKeySize)
	}
	return hkdf.Key(sha256.New, secret, nil, "netpulse/"+purpose, 32)
}

// Sealer encrypts values stored in *_enc columns with AES-256-GCM.
type Sealer struct {
	aead cipher.AEAD
}

// NewSealer builds a Sealer from the 32 byte server secret.
func NewSealer(secret []byte) (*Sealer, error) {
	key, err := DeriveKey(secret, "seal/v1")
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("platform: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("platform: gcm: %w", err)
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts plaintext. The result is version byte, nonce, ciphertext.
func (s *Sealer) Seal(plaintext []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("platform: no randomness: " + err.Error())
	}
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+s.aead.Overhead())
	out = append(out, sealVersion)
	out = append(out, nonce...)
	return s.aead.Seal(out, nonce, plaintext, []byte{sealVersion})
}

// Open decrypts a value produced by Seal.
func (s *Sealer) Open(ciphertext []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(ciphertext) < 1+n+s.aead.Overhead() || ciphertext[0] != sealVersion {
		return nil, ErrSealed
	}
	plain, err := s.aead.Open(nil, ciphertext[1:1+n], ciphertext[1+n:], []byte{sealVersion})
	if err != nil {
		return nil, ErrSealed
	}
	return plain, nil
}

// HashToken returns the SHA-256 of a bearer secret (enrollment token, claim
// code, session token). Only the hash is stored.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// RandomString returns n characters drawn uniformly from alphabet.
func RandomString(n int, alphabet string) string {
	if len(alphabet) == 0 || len(alphabet) > 256 {
		panic("platform: alphabet must have 1..256 characters")
	}
	limit := 256 - 256%len(alphabet) // rejection sampling, no modulo bias
	out := make([]byte, 0, n)
	buf := make([]byte, n*2)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			panic("platform: no randomness: " + err.Error())
		}
		for _, b := range buf {
			if int(b) < limit {
				out = append(out, alphabet[int(b)%len(alphabet)])
				if len(out) == n {
					break
				}
			}
		}
	}
	return string(out)
}
