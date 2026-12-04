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
// the authenticator works. An authenticator that is already enabled cannot
// be replaced here: that would let a stolen session take over the account. A
// passkey does not stop the setup; the handler makes sure that a session
// with a factor has presented it.
func (s *Service) SetupTOTP(ctx context.Context, id *Identity, ip netip.Addr) (*TOTPSetup, error) {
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
		return nil, httpx.Conflict("An authenticator app is already enabled for this account.")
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
			return httpx.Conflict("An authenticator app is already enabled for this account.")
		}
		if secret == "" {
			return httpx.Conflict("Start the setup first.")
		}
		step, ok := totpMatch(secret, code, s.now())
		if !ok {
			return errWrongCode
		}
		codes, hashes := s.newRecoveryCodes()
		recovery = codes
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
// one.
func (s *Service) VerifyMFA(ctx context.Context, id *Identity, code string, ip netip.Addr) (string, error) {
	if !id.MFAEnabled {
		return "", httpx.Conflict("No second factor is enabled for this account.")
	}
	if err := s.mfaThrottle(id.UserID); err != nil {
		return "", err
	}
	var token, method string
	after := func() {}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if method, err = s.consumeFactor(ctx, tx, id.UserID, code, true); err != nil {
			return err
		}
		if token, err = s.rotateSession(ctx, tx, id.SessionID, true); err != nil {
			return err
		}
		if after, err = s.signedIn(ctx, tx, id.UserID, id.Email, ip); err != nil {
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
	after()
	id.MFAVerified = true
	return token, nil
}

// consumeFactor checks a TOTP code, or a recovery code when allowRecovery is
// set, inside tx. A TOTP code is accepted once: its time step is remembered.
// A recovery code is deleted when used. It returns "totp" or "recovery_code".
// Recovery codes belong to the account: they also work when the only other
// factor is a passkey.
func (s *Service) consumeFactor(ctx context.Context, tx pgx.Tx, userID uuid.UUID, code string, allowRecovery bool) (string, error) {
	secret, enabled, lastStep, recovery, err := s.loadTOTP(ctx, tx, userID)
	if err != nil {
		return "", err
	}
	totpOn := enabled && secret != ""
	if !totpOn && (!allowRecovery || len(recovery) == 0) {
		if allowRecovery {
			return "", httpx.Conflict("No second factor is enabled for this account.")
		}
		return "", httpx.Conflict("No authenticator app is enabled for this account. Confirm with a passkey instead.")
	}
	if step, ok := totpMatch(secret, code, s.now()); totpOn && ok && step > lastStep {
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_last_step = $2 WHERE id = $1`, userID, step); err != nil {
			return "", fmt.Errorf("auth: store totp step: %w", err)
		}
		return "totp", nil
	}
	if !allowRecovery {
		return "", errWrongCode
	}
	want, found := s.matchRecovery(code, recovery)
	if !found {
		return "", errWrongCode
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET recovery_codes_hash = array_remove(recovery_codes_hash, $2) WHERE id = $1`, userID, want); err != nil {
		return "", fmt.Errorf("auth: use recovery code: %w", err)
	}
	return "recovery_code", nil
}

func (s *Service) newRecoveryCodes() (codes, hashes []string) {
	codes, hashes = make([]string, recoveryCodeCount), make([]string, recoveryCodeCount)
	for i := range codes {
		codes[i] = NewOneTimeCode()
		hashes[i] = s.recoveryHash(codes[i])
	}
	return codes, hashes
}

// RegenerateRecoveryCodes replaces all recovery codes after a fresh TOTP
// code or a passkey (an answer to BeginPasskeyMFA). The old codes stop
// working at once. A recovery code is not accepted here: whoever holds only
// the codes must not be able to renew them.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, id *Identity, code string, passkey *PasskeyAssertion, ip netip.Addr) ([]string, error) {
	if err := s.mfaThrottle(id.UserID); err != nil {
		return nil, err
	}
	var recovery []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if passkey != nil {
			if err := s.checkPasskeyAssertion(ctx, tx, id, *passkey, "recovery_codes", ip); err != nil {
				return err
			}
		} else if _, err := s.consumeFactor(ctx, tx, id.UserID, code, false); err != nil {
			return err
		}
		codes, hashes := s.newRecoveryCodes()
		if _, err := tx.Exec(ctx, `UPDATE users SET recovery_codes_hash = $2, updated_at = $3 WHERE id = $1`, id.UserID, hashes, s.now()); err != nil {
			return fmt.Errorf("auth: store recovery codes: %w", err)
		}
		recovery = codes
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_recovery_codes_renewed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip})
	})
	if errors.Is(err, errWrongCode) {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": "recovery_codes"}})
	}
	if err != nil {
		s.markCloned(ctx, err, &id.UserID, id.Email, ip)
		var c errCloned
		if errors.As(err, &c) {
			return nil, errPasskeyInvalid
		}
		return nil, err
	}
	return recovery, nil
}

var errRoleNeedsFactor = httpx.Conflict("This role requires a second factor. An administrator can reset it if the device is lost.")

func countPasskeys(ctx context.Context, q Querier, userID uuid.UUID) (int, error) {
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM webauthn_credentials WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("auth: count passkeys: %w", err)
	}
	return n, nil
}

// DisableTOTP removes the own authenticator app after the password and a
// code. A recovery code is accepted, so that a lost device can be replaced:
// disable with a recovery code, then set up the new one. When passkeys
// remain, they stay the second factor with the recovery codes and the
// session stays verified. Without one, roles that require a second factor
// keep the app; for them an administrator resets it. All other sessions end.
func (s *Service) DisableTOTP(ctx context.Context, id *Identity, password, code string, ip netip.Addr) (string, error) {
	passkeys, err := countPasskeys(ctx, s.pool, id.UserID)
	if err != nil {
		return "", err
	}
	if id.Role.RequiresMFA() && passkeys == 0 {
		return "", errRoleNeedsFactor
	}
	if err := s.mfaThrottle(id.UserID); err != nil {
		return "", err
	}
	var hash *string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id.UserID).Scan(&hash); err != nil {
		return "", fmt.Errorf("auth: load user: %w", err)
	}
	stored := s.dummyHash
	if hash != nil {
		stored = *hash
	}
	if ok, _, _ := VerifyPassword(password, stored); !ok || hash == nil {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": "disable", "reason": "password"}})
		return "", httpx.Validation("The password is wrong.", httpx.Field("password", "does not match"))
	}
	var token string
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var totpOn bool
		if err := tx.QueryRow(ctx, `SELECT totp_enabled_at IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, id.UserID).Scan(&totpOn); err != nil {
			return fmt.Errorf("auth: lock user: %w", err)
		}
		if !totpOn {
			return httpx.Conflict("No authenticator app is enabled for this account.")
		}
		method, err := s.consumeFactor(ctx, tx, id.UserID, code, true)
		if err != nil {
			return err
		}
		if passkeys, err = countPasskeys(ctx, tx, id.UserID); err != nil {
			return err
		}
		if id.Role.RequiresMFA() && passkeys == 0 {
			return errRoleNeedsFactor
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_secret_enc = NULL, totp_enabled_at = NULL, totp_last_step = 0,
			recovery_codes_hash = CASE WHEN $3 THEN recovery_codes_hash ELSE '{}' END, updated_at = $2 WHERE id = $1`,
			id.UserID, s.now(), passkeys > 0); err != nil {
			return fmt.Errorf("auth: disable totp: %w", err)
		}
		if err := s.RevokeAllSessions(ctx, tx, id.UserID, id.SessionID); err != nil {
			return err
		}
		if token, err = s.rotateSession(ctx, tx, id.SessionID, passkeys > 0); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_disabled",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"method": method, "passkeys_left": passkeys}})
	})
	if errors.Is(err, errWrongCode) {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.mfa_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": "disable"}})
	}
	if err != nil {
		return "", err
	}
	id.MFAEnabled, id.MFAVerified = passkeys > 0, passkeys > 0
	return token, nil
}

// ResetMFA removes every second factor of a user (authenticator app,
// passkeys, recovery codes) and ends all of the user's sessions. For
// administrators acting on another account (lost device). The caller checks
// permission and writes the audit row.
func (s *Service) ResetMFA(ctx context.Context, q Querier, userID uuid.UUID) error {
	if _, err := q.Exec(ctx, `UPDATE users SET totp_secret_enc = NULL, totp_enabled_at = NULL, totp_last_step = 0,
		recovery_codes_hash = '{}', updated_at = $2 WHERE id = $1`, userID, s.now()); err != nil {
		return fmt.Errorf("auth: reset mfa: %w", err)
	}
	if _, err := q.Exec(ctx, `DELETE FROM webauthn_credentials WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("auth: reset passkeys: %w", err)
	}
	return s.RevokeAllSessions(ctx, q, userID, uuid.Nil)
}
