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
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/namecheck"
)

// errInvalidCredentials is the one answer for an unknown address, a wrong
// password, a locked and a disabled account. It never says which.
var errInvalidCredentials = httpx.Unauthenticated("Email or password is wrong, or the account is temporarily locked.")

// LoginInput is one login attempt.
type LoginInput struct {
	Email     string
	Password  string
	Scope     string
	IP        netip.Addr
	UserAgent string
	// RateKey identifies the client for the per-address limit (httpx.RateKey).
	RateKey string
}

// LoginResult is a new session.
type LoginResult struct {
	Token    string
	Identity *Identity
}

// Login checks the credentials and creates a session with mfa_verified =
// false. Throttling: a per-address limit, and a temporary account lock after
// MaxFailedLogins wrong passwords in a row.
func (s *Service) Login(ctx context.Context, in LoginInput) (*LoginResult, error) {
	if d := s.limiter.Allow("login|"+in.RateKey, s.opt.LoginPerIPPerMin, time.Minute); !d.Allowed {
		return nil, httpx.RateLimited(d.ResetSec())
	}
	now := s.now()
	email := strings.ToLower(strings.TrimSpace(in.Email))
	fail := func(userID *uuid.UUID, reason string) (*LoginResult, error) {
		e := AuditEntry{ActorType: ActorSystem, Action: "auth.login_failed", IP: in.IP,
			Details: map[string]any{"reason": reason, "scope": in.Scope}}
		if userID != nil {
			e.ActorType, e.ActorID, e.ActorLabel, e.EntityType, e.EntityID = ActorUser, userID, email, "user", userID.String()
		}
		s.auditBestEffort(ctx, e)
		return nil, errInvalidCredentials
	}

	var (
		u           User
		hash        *string
		lockedUntil *time.Time
	)
	err := s.pool.QueryRow(ctx, `SELECT `+userColumns+`, u.password_hash, u.locked_until
		FROM users u WHERE u.email = $1 AND u.deleted_at IS NULL`, email).Scan(
		&u.ID, &u.Email, &u.DisplayName, &u.Role, &u.Status, &u.Locale, &u.EmailVerified,
		&u.MFAEnabled, &u.MustChangePassword, &u.CreatedAt, &u.LastLoginAt, &hash, &lockedUntil)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("auth: load user: %w", err)
	}
	known := err == nil
	locked := known && lockedUntil != nil && lockedUntil.After(now)
	if !known || locked || hash == nil || len(in.Password) > 4*MaxPasswordLen {
		// Spend the same time as a real verification.
		_, _, _ = VerifyPassword(in.Password, s.dummyHash)
		switch {
		case !known:
			return fail(nil, "unknown_account")
		case locked:
			return fail(&u.ID, "locked")
		}
		return fail(&u.ID, "no_password")
	}
	ok, params, err := VerifyPassword(in.Password, *hash)
	if err != nil {
		return nil, fmt.Errorf("auth: stored hash of user %s: %w", u.ID, err)
	}
	if !ok {
		// Count the failure. Reaching the limit locks the account and resets
		// the counter, so after the lock the user gets the full number of
		// attempts again.
		_, err := s.pool.Exec(ctx, `UPDATE users SET
			locked_until = CASE WHEN failed_logins + 1 >= $2 THEN $3::timestamptz ELSE locked_until END,
			failed_logins = CASE WHEN failed_logins + 1 >= $2 THEN 0 ELSE failed_logins + 1 END
			WHERE id = $1`, u.ID, s.opt.MaxFailedLogins, now.Add(s.opt.LockoutDuration))
		if err != nil {
			return nil, fmt.Errorf("auth: count failed login: %w", err)
		}
		return fail(&u.ID, "wrong_password")
	}
	// From here on the caller has proven knowledge of the password, so
	// specific answers do not help an attacker enumerate accounts.
	switch {
	case u.Status == "disabled":
		return fail(&u.ID, "disabled")
	case u.Status == "pending_verification":
		return nil, httpx.Forbidden("Confirm your email address first. Use the link in the verification mail.")
	case in.Scope == ScopeAdmin && !u.Role.AtLeast(RoleAnalyst):
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &u.ID, ActorLabel: u.Email, Action: "auth.login_failed",
			EntityType: "user", EntityID: u.ID.String(), IP: in.IP, Details: map[string]any{"reason": "role_not_allowed", "scope": in.Scope}})
		return nil, httpx.Forbidden("This account has no access to the operations center.")
	}

	var res LoginResult
	after := func() {}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		newHash := *hash
		if params.weakerThan(s.opt.Argon2) {
			if newHash, err = HashPassword(in.Password, s.opt.Argon2); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET failed_logins = 0, locked_until = NULL, last_login_at = $2, password_hash = $3 WHERE id = $1`,
			u.ID, now, newHash); err != nil {
			return fmt.Errorf("auth: update login state: %w", err)
		}
		token, sid, expires, err := s.createSession(ctx, tx, u.ID, in.Scope, in.IP, in.UserAgent)
		if err != nil {
			return err
		}
		res.Token = token
		res.Identity = &Identity{UserID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Role: u.Role, Locale: u.Locale,
			MFAEnabled: u.MFAEnabled, MustChangePassword: u.MustChangePassword, SessionID: sid, Scope: in.Scope, ExpiresAt: expires, AbsoluteExpiresAt: expires}
		if idle, _ := s.lifetimes(in.Scope); now.Add(idle).Before(expires) {
			res.Identity.ExpiresAt = now.Add(idle)
		}
		// With a second factor the sign-in completes in VerifyMFA.
		if !u.MFAEnabled {
			if after, err = s.signedIn(ctx, tx, u.ID, u.Email, in.IP); err != nil {
				return err
			}
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &u.ID, ActorLabel: u.Email, Action: "auth.login",
			EntityType: "user", EntityID: u.ID.String(), IP: in.IP, Details: map[string]any{"scope": in.Scope, "session_id": sid.String()}})
	})
	if err != nil {
		return nil, err
	}
	after()
	return &res, nil
}

// Logout revokes the session of the identity.
func (s *Service) Logout(ctx context.Context, id *Identity, ip netip.Addr) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id.SessionID, s.now()); err != nil {
			return fmt.Errorf("auth: logout: %w", err)
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.logout",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip})
	})
}

// CreateUserInput describes a new account.
type CreateUserInput struct {
	Email       string
	DisplayName string
	// Password may be empty for an invited account: the user then sets one
	// through the reset mail (SendPasswordReset).
	Password           string
	Role               Role
	Locale             string
	Status             string // active (default) or pending_verification
	EmailVerified      bool
	MustChangePassword bool
}

// ErrEmailTaken is returned by CreateUser for a duplicate address. Public
// registration must not pass it on to the client.
var ErrEmailTaken = httpx.Conflict("An account with this email address exists already.")

// CreateUser inserts an account. It does not write an audit row: the caller
// knows the actor.
func (s *Service) CreateUser(ctx context.Context, q Querier, in CreateUserInput) (uuid.UUID, error) {
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return uuid.Nil, err
	}
	if !in.Role.Valid() {
		return uuid.Nil, httpx.Validation("The role is not valid.", httpx.Field("role", "must be a known role"))
	}
	var hash *string
	if in.Password != "" {
		if err := ValidatePassword(in.Password, email); err != nil {
			return uuid.Nil, err
		}
		h, err := HashPassword(in.Password, s.opt.Argon2)
		if err != nil {
			return uuid.Nil, err
		}
		hash = &h
	}
	if in.Status == "" {
		in.Status = "active"
	}
	if in.Locale == "" {
		in.Locale = "en"
	}
	if len(in.DisplayName) > 80 {
		return uuid.Nil, httpx.Validation("The display name is too long.", httpx.Field("display_name", "must have at most 80 characters"))
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("auth: user id: %w", err)
	}
	now := s.now()
	var verifiedAt *time.Time
	if in.EmailVerified {
		verifiedAt = &now
	}
	_, err = q.Exec(ctx, `INSERT INTO users (id, email, display_name, password_hash, role, status, email_verified_at, locale,
			must_change_password, password_changed_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10, $10)`,
		id, email, strings.TrimSpace(in.DisplayName), hash, string(in.Role), in.Status, verifiedAt, in.Locale, in.MustChangePassword, now)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return uuid.Nil, ErrEmailTaken
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("auth: create user: %w", err)
	}
	return id, nil
}

// Token purposes of user_tokens.
const (
	purposeVerifyEmail   = "verify_email"
	purposeResetPassword = "reset_password"
)

func (s *Service) newUserToken(ctx context.Context, q Querier, userID uuid.UUID, purpose string, ttl time.Duration) (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	token := NewToken()
	now := s.now()
	// A new token replaces the open ones of the same purpose.
	if _, err := q.Exec(ctx, `UPDATE user_tokens SET used_at = $3 WHERE user_id = $1 AND purpose = $2 AND used_at IS NULL`, userID, purpose, now); err != nil {
		return "", fmt.Errorf("auth: retire tokens: %w", err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO user_tokens (id, user_id, purpose, token_hash, expires_at, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, userID, purpose, HashToken(token), now.Add(ttl), now); err != nil {
		return "", fmt.Errorf("auth: create token: %w", err)
	}
	return token, nil
}

// consumeUserToken marks a token used and returns its user. A token works
// once, only before it expires, and only for its purpose.
func (s *Service) consumeUserToken(ctx context.Context, q Querier, token, purpose string) (uuid.UUID, error) {
	var userID uuid.UUID
	err := q.QueryRow(ctx, `UPDATE user_tokens SET used_at = $3
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3 RETURNING user_id`,
		HashToken(token), purpose, s.now()).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, httpx.Validation("The link is not valid or has expired. Request a new one.", httpx.Field("token", "is invalid or expired"))
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("auth: consume token: %w", err)
	}
	return userID, nil
}

func (s *Service) siteLink(scope, path, token string) string {
	base := s.opt.PublicURL
	if scope == ScopeAdmin && s.opt.AdminURL != "" {
		base = s.opt.AdminURL
	}
	return strings.TrimRight(base, "/") + path + "?token=" + token
}

// Register creates a contributor account that must confirm its address before
// it can sign in. The outcome is the same whether or not the address was
// already registered: the owner of an existing account gets a notice by mail
// instead, and the caller learns nothing.
func (s *Service) Register(ctx context.Context, email, password, displayName, locale string, ip netip.Addr) error {
	if !s.opt.PublicRegistration {
		return httpx.Forbidden("Registration is not open on this installation.")
	}
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if err := ValidatePassword(password, email); err != nil {
		return err
	}
	if err := s.registerNameProblem(ctx, displayName); err != nil {
		return err
	}
	if locale != "de" {
		locale = "en"
	}
	var token string
	var userID uuid.UUID
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// A failed INSERT aborts a PostgreSQL transaction, so the duplicate is
		// detected in a savepoint.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		userID, err = s.CreateUser(ctx, sp, CreateUserInput{Email: email, DisplayName: displayName, Password: password,
			Role: RoleContributor, Locale: locale, Status: "pending_verification"})
		if err != nil {
			_ = sp.Rollback(ctx)
			return err
		}
		if err := sp.Commit(ctx); err != nil {
			return err
		}
		if token, err = s.newUserToken(ctx, tx, userID, purposeVerifyEmail, 48*time.Hour); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &userID, ActorLabel: email, Action: "auth.register",
			EntityType: "user", EntityID: userID.String(), IP: ip})
	})
	switch {
	case errors.Is(err, ErrEmailTaken):
		// Hash once so that this branch costs about as much as the other.
		_, _ = HashPassword(password, s.opt.Argon2)
		s.send(ctx, Message{To: email, Subject: s.opt.BrandName + ": sign-up attempt",
			Text: "Someone tried to create a " + s.opt.BrandName + " account with this email address, but you already have one.\n\n" +
				"If that was you, sign in or reset your password. If not, you can ignore this mail.\n"})
		return nil
	case err != nil:
		return err
	}
	s.send(ctx, Message{To: email, Subject: s.opt.BrandName + ": confirm your email address",
		Text: "Confirm your email address to activate your " + s.opt.BrandName + " account:\n\n" +
			s.siteLink(ScopeWeb, s.opt.VerifyEmailPath, token) + "\n\nThe link is valid for 48 hours. If you did not sign up, ignore this mail.\n"})
	return nil
}

// registerNameProblem refuses a display name that passes for the platform or
// an official role, or matches a row of reserved_handles. Only for
// self-service sign-up: administrators name accounts freely.
func (s *Service) registerNameProblem(ctx context.Context, displayName string) error {
	if strings.TrimSpace(displayName) == "" {
		return nil
	}
	var reserved []string
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(array_agg(handle::text), '{}') FROM reserved_handles`).Scan(&reserved); err != nil {
		return fmt.Errorf("auth: reserved names: %w", err)
	}
	p := namecheck.Check(displayName, namecheck.Options{Subject: "display name", BrandName: s.opt.BrandName, Reserved: reserved})
	if p.OK() {
		return nil
	}
	return httpx.Validation("The display name cannot be used.",
		contract.ProblemField{Field: "display_name", Message: p.Message, Code: p.FieldCode()})
}

// send delivers a mail in the background and logs a failure. Mail is never
// sent inline: the response time must not show whether an address exists,
// and a slow relay must not hold a request. Flush waits for pending mails.
func (s *Service) send(ctx context.Context, m Message) {
	s.mailWG.Add(1)
	go func() {
		defer s.mailWG.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if err := s.mailer.Send(sctx, m); err != nil {
			s.log.Error("mail not sent", "subject", m.Subject, "error", err)
		}
	}()
}

// Flush waits until all mails queued so far were handed to the mailer. Call
// it on shutdown (and in tests).
func (s *Service) Flush() { s.mailWG.Wait() }

// VerifyEmail activates the account the token belongs to.
func (s *Service) VerifyEmail(ctx context.Context, token string, ip netip.Addr) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		userID, err := s.consumeUserToken(ctx, tx, token, purposeVerifyEmail)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET email_verified_at = COALESCE(email_verified_at, $2),
			status = CASE WHEN status = 'pending_verification' THEN 'active' ELSE status END, updated_at = $2
			WHERE id = $1 AND deleted_at IS NULL`, userID, s.now()); err != nil {
			return fmt.Errorf("auth: verify email: %w", err)
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &userID, Action: "auth.email_verified",
			EntityType: "user", EntityID: userID.String(), IP: ip})
	})
}

// ForgotPassword sends a reset link if the address belongs to an account
// that may sign in. It reports nothing either way.
func (s *Service) ForgotPassword(ctx context.Context, email, scope string, ip netip.Addr) error {
	email = strings.ToLower(strings.TrimSpace(email))
	var userID uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1 AND deleted_at IS NULL AND status <> 'disabled'`, email).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("auth: load user: %w", err)
	}
	return s.SendPasswordReset(ctx, userID, scope, ip)
}

// SendPasswordReset mails a single-use reset link (valid one hour) to the
// user. Administrators use it to invite an account created without password.
func (s *Service) SendPasswordReset(ctx context.Context, userID uuid.UUID, scope string, ip netip.Addr) error {
	var token, email string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT email::text FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&email); err != nil {
			return fmt.Errorf("auth: load user: %w", err)
		}
		var err error
		if token, err = s.newUserToken(ctx, tx, userID, purposeResetPassword, time.Hour); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorSystem, Action: "auth.password_reset_requested",
			EntityType: "user", EntityID: userID.String(), IP: ip})
	})
	if err != nil {
		return err
	}
	s.send(ctx, Message{To: email, Subject: s.opt.BrandName + ": set a new password",
		Text: "Use this link to set a new password for your " + s.opt.BrandName + " account:\n\n" +
			s.siteLink(scope, s.opt.ResetPasswordPath, token) + "\n\nThe link is valid for one hour and works once. " +
			"If you did not ask for it, ignore this mail. Your password stays unchanged.\n"})
	return nil
}

// ResetPassword sets a new password with a reset token. All sessions of the
// account end. A reset also confirms the address (the mail was received) and
// lifts a lock.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string, ip netip.Addr) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		userID, err := s.consumeUserToken(ctx, tx, token, purposeResetPassword)
		if err != nil {
			return err
		}
		var email string
		if err := tx.QueryRow(ctx, `SELECT email::text FROM users WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&email); err != nil {
			return fmt.Errorf("auth: load user: %w", err)
		}
		if err := s.setPassword(ctx, tx, userID, email, newPassword); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET email_verified_at = COALESCE(email_verified_at, $2),
			status = CASE WHEN status = 'pending_verification' THEN 'active' ELSE status END WHERE id = $1`, userID, s.now()); err != nil {
			return fmt.Errorf("auth: activate after reset: %w", err)
		}
		if err := s.RevokeAllSessions(ctx, tx, userID, uuid.Nil); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &userID, ActorLabel: email, Action: "auth.password_reset",
			EntityType: "user", EntityID: userID.String(), IP: ip})
	})
}

func (s *Service) setPassword(ctx context.Context, q Querier, userID uuid.UUID, email, password string) error {
	if err := ValidatePassword(password, email); err != nil {
		return err
	}
	hash, err := HashPassword(password, s.opt.Argon2)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = false, password_changed_at = $3,
		failed_logins = 0, locked_until = NULL, updated_at = $3 WHERE id = $1`, userID, hash, s.now()); err != nil {
		return fmt.Errorf("auth: set password: %w", err)
	}
	return nil
}

// ChangePassword replaces the password of the signed-in user after checking
// the current one. Other sessions end and this one gets a new token, which is
// returned.
func (s *Service) ChangePassword(ctx context.Context, id *Identity, current, newPassword string, ip netip.Addr) (string, error) {
	if d := s.limiter.Allow("pwchange|"+id.UserID.String(), 5, 10*time.Minute); !d.Allowed {
		return "", httpx.RateLimited(d.ResetSec())
	}
	var hash *string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id.UserID).Scan(&hash); err != nil {
		return "", fmt.Errorf("auth: load user: %w", err)
	}
	stored := s.dummyHash
	if hash != nil {
		stored = *hash
	}
	if ok, _, _ := VerifyPassword(current, stored); !ok || hash == nil {
		s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.password_change_failed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip})
		return "", httpx.Validation("The current password is wrong.", httpx.Field("current_password", "does not match"))
	}
	if current == newPassword {
		return "", httpx.Validation("The new password must differ from the current one.", httpx.Field("new_password", "must be different"))
	}
	var token string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.setPassword(ctx, tx, id.UserID, id.Email, newPassword); err != nil {
			return err
		}
		if err := s.RevokeAllSessions(ctx, tx, id.UserID, id.SessionID); err != nil {
			return err
		}
		var err error
		if token, err = s.rotateSession(ctx, tx, id.SessionID, id.MFAVerified); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.password_changed",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip})
	})
	if err != nil {
		return "", err
	}
	id.MustChangePassword = false
	return token, nil
}
