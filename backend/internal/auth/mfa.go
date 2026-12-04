package auth

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

const (
	totpPeriod        = 30
	totpSkewSteps     = 1 // accept the previous and the next step for clock drift
	recoveryCodeCount = 10
)

var totpOpts = totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}

// totpMatch returns the time step a code is valid for, or ok = false.
func totpMatch(secret, code string, now time.Time) (step int64, ok bool) {
	code = strings.Join(strings.Fields(code), "")
	if len(code) != 6 {
		return 0, false
	}
	current := now.Unix() / totpPeriod
	for d := int64(-totpSkewSteps); d <= totpSkewSteps; d++ {
		want, err := totp.GenerateCodeCustom(secret, time.Unix((current+d)*totpPeriod, 0), totpOpts)
		if err != nil {
			return 0, false
		}
		if constantTimeEqual([]byte(want), []byte(code)) {
			step, ok = current+d, true
		}
	}
	return step, ok
}

// TOTPSetup is the answer to a setup request.
type TOTPSetup struct {
	Secret          string `json:"secret"`
	ProvisioningURI string `json:"provisioning_uri"`
}

// SetupTOTP creates a new TOTP secret for the user and stores it encrypted,
// not yet enabled. It becomes the second factor when EnableTOTP proves that
// the authenticator works. A factor that is already enabled cannot be
// replaced here: that would let a stolen session take over the account.
func (s *Service) SetupTOTP(ctx context.Context, id *Identity, ip netip.Addr) (*TOTPSetup, error) {
	if id.MFAEnabled {
		return nil, httpx.Conflict("A second factor is already enabled for this account.")
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: s.opt.BrandName, AccountName: id.Email, Period: totpPeriod,
		Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		return nil, fmt.Errorf("auth: generate totp secret: %w", err)
	}
	enc, err := s.totpBox.Seal([]byte(key.Secret()), id.UserID[:])
	if err != nil {
		return nil, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE users SET totp_secret_enc = $2, updated_at = $3 WHERE id = $1 AND totp_enabled_at IS NULL`,
		id.UserID, enc, s.now())
	if err != nil {
		return nil, fmt.Errorf("auth: store totp secret: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, httpx.Conflict("A second factor is already enabled for this account.")
	}
	s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_setup_started",
		EntityType: "user", EntityID: id.UserID.String(), IP: ip})
	return &TOTPSetup{Secret: key.Secret(), ProvisioningURI: key.URL()}, nil
}

func (s *Service) mfaThrottle(userID uuid.UUID) error {
	if d := s.limiter.Allow("mfa|"+userID.String(), 6, 5*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	return nil
}

func (s *Service) loadTOTP(ctx context.Context, q Querier, userID uuid.UUID) (secret string, enabled bool, lastStep int64, recovery []string, err error) {
	var enc []byte
	err = q.QueryRow(ctx, `SELECT totp_secret_enc, totp_enabled_at IS NOT NULL, totp_last_step, recovery_codes_hash
		FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&enc, &enabled, &lastStep, &recovery)
	if err != nil {
		return "", false, 0, nil, fmt.Errorf("auth: load totp: %w", err)
	}
	if len(enc) == 0 {
		return "", enabled, lastStep, recovery, nil
	}
	pt, err := s.totpBox.Open(enc, userID[:])
	if err != nil {
		return "", false, 0, nil, err
	}
	return string(pt), enabled, lastStep, recovery, nil
}

var errWrongCode = httpx.Validation("The code is not valid.", httpx.Field("code", "is wrong or was already used"))

// EnableTOTP verifies the first code of a pending setup, enables the factor,
// creates recovery codes (returned once, stored as keyed hashes) and marks
// the session as verified with a new token.
func (s *Service) EnableTOTP(ctx context.Context, id *Identity, code string, ip netip.Addr) (recovery []string, token string, err error) {
	if err := s.mfaThrottle(id.UserID); err != nil {
		return nil, "", err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		secret, enabled, _, _, err := s.loadTOTP(ctx, tx, id.UserID)
		if err != nil {
			return err
		}
		if enabled {
			return httpx.Conflict("A second factor is already enabled for this account.")
		}
		if secret == "" {
			return httpx.Conflict("Start the setup first.")
		}
		step, ok := totpMatch(secret, code, s.now())
		if !ok {
			return errWrongCode
		}
		hashes := make([]string, recoveryCodeCount)
		recovery = make([]string, recoveryCodeCount)
		for i := range recovery {
			recovery[i] = NewOneTimeCode()
			hashes[i] = s.recoveryHash(recovery[i])
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_enabled_at = $2, totp_last_step = $3, recovery_codes_hash = $4, updated_at = $2 WHERE id = $1`,
			id.UserID, s.now(), step, hashes); err != nil {
			return fmt.Errorf("auth: enable totp: %w", err)
		}
		// Other sessions were opened without the factor: end them.
		if err := s.RevokeAllSessions(ctx, tx, id.UserID, id.SessionID); err != nil {
			return err
		}
		if token, err = s.rotateSession(ctx, tx, id.SessionID, true); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_enabled",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip})
	})
	if errors.Is(err, errWrongCode) {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": "enable"}})
	}
	if err != nil {
		return nil, "", err
	}
	id.MFAEnabled, id.MFAVerified = true, true
	return recovery, token, nil
}

// VerifyMFA checks a TOTP code or a recovery code for the session and, on
// success, rotates the session token (privilege change) and returns the new
// one. A TOTP code is accepted once: its time step is remembered. A recovery
// code is deleted when used.
func (s *Service) VerifyMFA(ctx context.Context, id *Identity, code string, ip netip.Addr) (string, error) {
	if !id.MFAEnabled {
		return "", httpx.Conflict("No second factor is enabled for this account.")
	}
	if err := s.mfaThrottle(id.UserID); err != nil {
		return "", err
	}
	var token, method string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		secret, enabled, lastStep, recovery, err := s.loadTOTP(ctx, tx, id.UserID)
		if err != nil {
			return err
		}
		if !enabled || secret == "" {
			return httpx.Conflict("No second factor is enabled for this account.")
		}
		if step, ok := totpMatch(secret, code, s.now()); ok && step > lastStep {
			method = "totp"
			if _, err := tx.Exec(ctx, `UPDATE users SET totp_last_step = $2 WHERE id = $1`, id.UserID, step); err != nil {
				return fmt.Errorf("auth: store totp step: %w", err)
			}
		} else {
			want := s.recoveryHash(code)
			found := false
			for _, h := range recovery {
				if constantTimeEqual([]byte(h), []byte(want)) {
					found = true
				}
			}
			if !found {
				return errWrongCode
			}
			method = "recovery_code"
			if _, err := tx.Exec(ctx, `UPDATE users SET recovery_codes_hash = array_remove(recovery_codes_hash, $2) WHERE id = $1`, id.UserID, want); err != nil {
				return fmt.Errorf("auth: use recovery code: %w", err)
			}
		}
		if token, err = s.rotateSession(ctx, tx, id.SessionID, true); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_verified",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"method": method}})
	})
	if errors.Is(err, errWrongCode) {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": "verify"}})
	}
	if err != nil {
		return "", err
	}
	id.MFAVerified = true
	return token, nil
}

// ResetMFA removes the second factor of a user and ends all of the user's
// sessions. For administrators acting on another account (lost device). The
// caller checks permission and writes the audit row.
func (s *Service) ResetMFA(ctx context.Context, q Querier, userID uuid.UUID) error {
	if _, err := q.Exec(ctx, `UPDATE users SET totp_secret_enc = NULL, totp_enabled_at = NULL, totp_last_step = 0,
		recovery_codes_hash = '{}', updated_at = $2 WHERE id = $1`, userID, s.now()); err != nil {
		return fmt.Errorf("auth: reset mfa: %w", err)
	}
	return s.RevokeAllSessions(ctx, q, userID, uuid.Nil)
}
