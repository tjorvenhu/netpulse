package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func TestBoxKeyRing(t *testing.T) {
	oldKey, newKey, otherKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32)
	aad := []byte("row-1")
	old, _ := NewBox(oldKey, "totp")
	sealedOld, _ := old.Seal([]byte("secret"), aad)

	ring, err := NewBox(newKey, "totp", oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := ring.Open(sealedOld, aad); err != nil || string(pt) != "secret" {
		t.Fatalf("a previous key must open: %q %v", pt, err)
	}
	if _, err := ring.Open(sealedOld, []byte("row-2")); !errors.Is(err, ErrDecrypt) {
		t.Fatal("the row binding must hold for previous keys too")
	}
	sealedNew, _ := ring.Seal([]byte("secret"), aad)
	if _, err := old.Open(sealedNew, aad); err == nil {
		t.Fatal("the ring must seal with the current key, not a previous one")
	}

	out, resealed, err := ring.Reseal(sealedOld, aad)
	if err != nil || !resealed {
		t.Fatalf("reseal of an old value: %v %v", resealed, err)
	}
	onlyNew, _ := NewBox(newKey, "totp")
	if pt, err := onlyNew.Open(out, aad); err != nil || string(pt) != "secret" {
		t.Fatalf("resealed value must open with the current key alone: %v", err)
	}
	if again, resealed, err := ring.Reseal(out, aad); err != nil || resealed || !bytes.Equal(again, out) {
		t.Fatal("a value on the current key must stay unchanged")
	}
	foreign, _ := NewBox(otherKey, "totp")
	sealedForeign, _ := foreign.Seal([]byte("x"), aad)
	if _, _, err := ring.Reseal(sealedForeign, aad); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("a value of an unknown key: %v", err)
	}
	if _, err := NewBox(newKey, "totp", []byte("short")); err == nil {
		t.Fatal("a previous key of the wrong length was accepted")
	}
}

// TestSecretKeyRotation: TOTP and recovery codes keep working after
// NETPULSE_SECRET_KEY changes while the old key is a previous key. Recovery
// codes carry the id of their key, codes from before the id existed still
// work, new codes are bound to the new key, and CountStaleRecoveryCodes sees
// the accounts that still depend on the old key.
func TestSecretKeyRotation(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{7}, 32), bytes.Repeat([]byte{8}, 32)
	e := newEnv(t, nil)
	ctx := context.Background()
	uid := e.user(t, "rota@example.org", RoleContributor)
	res, _ := e.login(t, "rota@example.org", "a good password", ScopeWeb)
	setup, err := e.s.SetupTOTP(ctx, res.Identity, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	gen := func() string {
		c, _ := totp.GenerateCodeCustom(setup.Secret, e.clock.Now(), totpOpts)
		return c
	}
	codes, _, err := e.s.EnableTOTP(ctx, res.Identity, gen(), netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	var hashes []string
	e.pool.QueryRow(ctx, `SELECT recovery_codes_hash FROM users WHERE id = $1`, uid).Scan(&hashes)
	if !strings.HasPrefix(hashes[0], RecoveryKeyID(oldKey)+":") {
		t.Fatalf("a new recovery code must name its key: %q", hashes[0])
	}
	// A code stored before hashes carried a key id: plain hex.
	legacy := "aaaaa-bbbbb"
	if _, err := e.pool.Exec(ctx, `UPDATE users SET recovery_codes_hash = recovery_codes_hash || $2::text WHERE id = $1`,
		uid, recoveryMAC(deriveKey(oldKey, "mac/recovery"), legacy)); err != nil {
		t.Fatal(err)
	}

	rotated := func(previous ...[]byte) *Service {
		opt := e.s.Options()
		opt.SecretKey, opt.PreviousSecretKeys = newKey, previous
		s, err := New(Deps{Pool: e.pool, Logger: slog.New(slog.NewJSONHandler(e.log, nil)), Clock: e.clock.Now, Mailer: e.mail, Options: opt})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	login := func(s *Service) *Identity {
		t.Helper()
		e.clock.Add(time.Minute)
		r, err := s.Login(ctx, LoginInput{Email: "rota@example.org", Password: "a good password", Scope: ScopeWeb,
			IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: "rota" + e.clock.Now().String()})
		if err != nil {
			t.Fatal(err)
		}
		return r.Identity
	}

	if n, _ := CountStaleRecoveryCodes(ctx, e.pool, newKey); n != 1 {
		t.Fatalf("accounts with codes on an older key = %d, want 1", n)
	}
	s2 := rotated(oldKey)
	if _, err := s2.VerifyMFA(ctx, login(s2), gen(), netip.Addr{}); err != nil {
		t.Fatalf("TOTP after the rotation: %v", err)
	}
	if _, err := s2.VerifyMFA(ctx, login(s2), codes[0], netip.Addr{}); err != nil {
		t.Fatalf("recovery code of the old key: %v", err)
	}
	if _, err := s2.VerifyMFA(ctx, login(s2), legacy, netip.Addr{}); err != nil {
		t.Fatalf("recovery code without key id: %v", err)
	}
	if _, err := s2.VerifyMFA(ctx, login(s2), legacy, netip.Addr{}); code(err) != "validation" {
		t.Fatalf("a recovery code without key id used twice: %v", err)
	}

	// The rekey command moves the TOTP secret to the new key. Without the old
	// key TOTP still works, the old recovery codes do not.
	var enc []byte
	e.pool.QueryRow(ctx, `SELECT totp_secret_enc FROM users WHERE id = $1`, uid).Scan(&enc)
	moved, resealed, err := s2.totpBox.Reseal(enc, uid[:])
	if err != nil || !resealed {
		t.Fatalf("reseal TOTP secret: %v %v", resealed, err)
	}
	e.pool.Exec(ctx, `UPDATE users SET totp_secret_enc = $2 WHERE id = $1`, uid, moved)
	s3 := rotated()
	if _, err := s3.VerifyMFA(ctx, login(s3), codes[1], netip.Addr{}); code(err) != "validation" {
		t.Fatalf("a recovery code of a removed key: %v", err)
	}
	if _, err := s3.VerifyMFA(ctx, login(s3), gen(), netip.Addr{}); err != nil {
		t.Fatalf("TOTP with the new key alone: %v", err)
	}

	// New codes are bound to the new key.
	e.clock.Add(6 * time.Minute)
	id := login(s2)
	if _, err := s2.VerifyMFA(ctx, id, gen(), netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(time.Minute)
	fresh, err := s2.RegenerateRecoveryCodes(ctx, id, gen(), nil, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := CountStaleRecoveryCodes(ctx, e.pool, newKey); n != 0 {
		t.Fatalf("accounts with codes on an older key after renewal = %d, want 0", n)
	}
	if _, err := s2.VerifyMFA(ctx, login(s2), fresh[0], netip.Addr{}); err != nil {
		t.Fatalf("new recovery code: %v", err)
	}
}
