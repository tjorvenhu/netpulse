package platform

import (
	"bytes"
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

// ParseSecretKeyList decodes NETPULSE_SECRET_KEY_PREVIOUS: zero or more
// keys in the form of ParseSecretKey, separated by commas. Errors name the
// position of a key, never its value.
func ParseSecretKeyList(s string) ([][]byte, error) {
	var out [][]byte
	for i, part := range strings.Split(s, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		key, err := ParseSecretKey(part)
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i+1, err)
		}
		out = append(out, key)
	}
	return out, nil
}

// Sealer encrypts values stored in *_enc columns with AES-256-GCM. It holds a
// key ring: the current server secret seals, previous secrets only open, so
// NETPULSE_SECRET_KEY can be replaced without losing what the old key sealed
// (see docs/operations/secret-key-rotation.md).
type Sealer struct {
	// aeads[0] belongs to the current key.
	aeads []cipher.AEAD
}

// NewSealer builds a Sealer from the 32 byte server secret and, optionally,
// previous secrets that may still open values but never seal new ones.
func NewSealer(secret []byte, previous ...[]byte) (*Sealer, error) {
	s := &Sealer{}
	for i, k := range append([][]byte{secret}, previous...) {
		if i > 0 && bytes.Equal(k, secret) {
			continue
		}
		key, err := DeriveKey(k, "seal/v1")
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
		s.aeads = append(s.aeads, aead)
	}
	return s, nil
}

// Seal encrypts plaintext with the current key. The result is version byte,
// nonce, ciphertext.
func (s *Sealer) Seal(plaintext []byte) []byte {
	aead := s.aeads[0]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("platform: no randomness: " + err.Error())
	}
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+aead.Overhead())
	out = append(out, sealVersion)
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plaintext, []byte{sealVersion})
}

// Open decrypts a value produced by Seal with any key of the ring.
func (s *Sealer) Open(ciphertext []byte) ([]byte, error) {
	plain, _, err := s.open(ciphertext)
	return plain, err
}

// open returns the plaintext and the position of the key that opened it.
func (s *Sealer) open(ciphertext []byte) ([]byte, int, error) {
	for i, aead := range s.aeads {
		n := aead.NonceSize()
		if len(ciphertext) < 1+n+aead.Overhead() || ciphertext[0] != sealVersion {
			return nil, -1, ErrSealed
		}
		if plain, err := aead.Open(nil, ciphertext[1:1+n], ciphertext[1+n:], []byte{sealVersion}); err == nil {
			return plain, i, nil
		}
	}
	return nil, -1, ErrSealed
}

// Reseal makes sure a value is sealed with the current key. A value the
// current key opens comes back unchanged with resealed false. A value only a
// previous key opens comes back sealed with the current key. A value no key
// opens returns ErrSealed.
func (s *Sealer) Reseal(ciphertext []byte) (out []byte, resealed bool, err error) {
	plain, i, err := s.open(ciphertext)
	if err != nil {
		return nil, false, err
	}
	if i == 0 {
		return ciphertext, false, nil
	}
	return s.Seal(plain), true, nil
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
