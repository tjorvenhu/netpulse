package notify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// Sealer encrypts and decrypts channel configurations. The engine never
// writes a configuration to the database without it.
type Sealer interface {
	Seal(plain []byte) []byte
	Open(sealed []byte) ([]byte, error)
}

// ErrSealed is returned by Open for data that was not sealed with this key or
// was changed afterwards.
var ErrSealed = errors.New("notify: sealed data cannot be opened")

const sealVersion = 0x01

type aesGCMSealer struct {
	aead cipher.AEAD
}

// NewAESGCMSealer returns a Sealer that uses AES-256-GCM with a random nonce
// per message. The key must be 32 bytes. The sealed form is one version byte,
// the 12 byte nonce and the ciphertext with its tag.
func NewAESGCMSealer(key []byte) (Sealer, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("notify: sealer key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("notify: sealer: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("notify: sealer: %w", err)
	}
	return &aesGCMSealer{aead: aead}, nil
}

func (s *aesGCMSealer) Seal(plain []byte) []byte {
	out := make([]byte, 1+s.aead.NonceSize(), 1+s.aead.NonceSize()+len(plain)+s.aead.Overhead())
	out[0] = sealVersion
	// crypto/rand.Read does not fail: the runtime aborts the program instead.
	_, _ = rand.Read(out[1:])
	return s.aead.Seal(out, out[1:], plain, out[:1])
}

func (s *aesGCMSealer) Open(sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < 1+n+s.aead.Overhead() || sealed[0] != sealVersion {
		return nil, ErrSealed
	}
	plain, err := s.aead.Open(nil, sealed[1:1+n], sealed[1+n:], sealed[:1])
	if err != nil {
		return nil, ErrSealed
	}
	return plain, nil
}
