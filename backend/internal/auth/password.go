package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// Argon2Params are the cost parameters of argon2id. They are encoded in every
// hash, so they can be raised later: a login with an older hash still
// verifies and is re-hashed with the current parameters.
type Argon2Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
	SaltLen   uint32
	KeyLen    uint32
}

// DefaultArgon2 follows the OWASP Password Storage Cheat Sheet: argon2id with
// 19 MiB of memory, 2 iterations and 1 degree of parallelism.
var DefaultArgon2 = Argon2Params{MemoryKiB: 19 * 1024, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}

// Password length bounds. The upper bound keeps hashing cost predictable.
const (
	MinPasswordLen = 10
	MaxPasswordLen = 128
)

// ValidatePassword checks the password policy: length only, as recommended by
// NIST SP 800-63B, plus "not the email address".
func ValidatePassword(password, email string) error {
	n := utf8.RuneCountInString(password)
	switch {
	case n < MinPasswordLen:
		return httpx.Validation("The password is too short.", httpx.Field("password", fmt.Sprintf("must have at least %d characters", MinPasswordLen)))
	case n > MaxPasswordLen || len(password) > 4*MaxPasswordLen:
		return httpx.Validation("The password is too long.", httpx.Field("password", fmt.Sprintf("must have at most %d characters", MaxPasswordLen)))
	case email != "" && strings.EqualFold(password, email):
		return httpx.Validation("The password must differ from the email address.", httpx.Field("password", "must not be the email address"))
	}
	return nil
}

// HashPassword returns the PHC string of password:
// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>.
func HashPassword(password string, p Argon2Params) (string, error) {
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, p.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.MemoryKiB, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

var errBadHash = errors.New("auth: malformed password hash")

func decodeHash(encoded string) (p Argon2Params, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return p, nil, nil, errBadHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, errBadHash
	}
	// Bounds protect against a corrupted row turning a login into a memory bomb.
	if p.MemoryKiB < 8 || p.MemoryKiB > 1<<20 || p.Time < 1 || p.Time > 16 || p.Threads < 1 {
		return p, nil, nil, errBadHash
	}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil || len(salt) < 8 {
		return p, nil, nil, errBadHash
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(key) < 16 {
		return p, nil, nil, errBadHash
	}
	p.SaltLen, p.KeyLen = uint32(len(salt)), uint32(len(key))
	return p, salt, key, nil
}

// VerifyPassword compares password with a PHC string in constant time. It
// also returns the parameters of the stored hash so the caller can decide to
// re-hash.
func VerifyPassword(password, encoded string) (bool, Argon2Params, error) {
	p, salt, key, err := decodeHash(encoded)
	if err != nil {
		return false, p, err
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, p.KeyLen)
	return constantTimeEqual(got, key), p, nil
}

// weakerThan reports whether a stored hash should be upgraded to want.
func (p Argon2Params) weakerThan(want Argon2Params) bool {
	return p.MemoryKiB < want.MemoryKiB || p.Time < want.Time || p.KeyLen < want.KeyLen
}
