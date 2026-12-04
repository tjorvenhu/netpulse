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

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// Purposes of user_tokens that other packages issue and consume.
const (
	// PurposeStepUp is a short code mailed to the account, proof of presence
	// for an account without a password (StepUp.MailCode).
	PurposeStepUp = "step_up"
	// PurposeCancelDeletion is the link in the mail that confirms a requested
	// account deletion.
	PurposeCancelDeletion = "cancel_deletion"
)

// StepUpCodeTTL is how long a mailed step-up code works.
const StepUpCodeTTL = 15 * time.Minute

// StepUp is the proof a destructive change of the own account asks for, in
// the way RegenerateRecoveryCodes asks for a factor: the current password, a
// passkey (an answer to BeginPasskeyMFA) or a code mailed to the account
// (SendStepUpCode). Exactly one is used; a passkey wins over a code, a code
// over the password.
type StepUp struct {
	Password string
	Passkey  *PasskeyAssertion
	MailCode string
}

// ErrNoStepUp answers a request that brought no proof at all.
var ErrNoStepUp = httpx.Validation("Confirm with your password, a passkey or a code sent by mail.",
	httpx.Field("password", "is required"))

var errWrongMailCode = httpx.Validation("The code is not valid.", httpx.Field("code", "is wrong, expired or was already used"))

// HasPassword reports whether the account can confirm with a password.
func (s *Service) HasPassword(ctx context.Context, q Querier, userID uuid.UUID) (bool, error) {
	var has bool
	if err := q.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE id = $1`, userID).Scan(&has); err != nil {
		return false, fmt.Errorf("auth: load user: %w", err)
	}
	return has, nil
}

// SendStepUpCode mails a single-use code to the address of the account. It
// replaces an earlier open code. what names the change in the mail ("delete
// your account"). At most three mails per account in 10 minutes.
func (s *Service) SendStepUpCode(ctx context.Context, id *Identity, what string, ip netip.Addr) error {
	if d := s.limiter.Allow("step-up-mail|"+id.UserID.String(), 3, 10*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	code := NewOneTimeCode()
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.storeUserToken(ctx, tx, id.UserID, PurposeStepUp, normalizeStepUpCode(code), StepUpCodeTTL); err != nil {
			return err
		}
		return WriteAudit(ctx, tx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.step_up_code_sent",
			EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"purpose": what}})
	})
	if err != nil {
		return err
	}
	s.send(ctx, Message{To: id.Email, Subject: s.opt.BrandName + ": your confirmation code",
		Text: "Somebody signed in to your " + s.opt.BrandName + " account asked to " + what + ".\n\n" +
			"The confirmation code is: " + code + "\n\n" +
			"It is valid for 15 minutes and works once. If this was not you, do not pass the code on, and change your password.\n"})
	return nil
}

// normalizeStepUpCode keeps the letters and digits of a typed code, lower
// case: "ABCDE-FGHIJ", "abcde fghij" and "abcdefghij" are the same code.
func normalizeStepUpCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(code) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CheckStepUp verifies the proof for the identity's account and consumes it
// (the passkey challenge, the mailed code). A failure is audited with the
// given phase and answered with a validation problem on the field of the
// proof that failed. Callers throttle the attempts per account.
func (s *Service) CheckStepUp(ctx context.Context, id *Identity, in StepUp, phase string, ip netip.Addr) error {
	switch {
	case in.Passkey != nil:
		err := s.inTx(ctx, func(tx pgx.Tx) error { return s.checkPasskeyAssertion(ctx, tx, id, *in.Passkey, phase, ip) })
		if err != nil {
			s.markCloned(ctx, err, &id.UserID, id.Email, ip)
			var c errCloned
			if errors.As(err, &c) {
				return errPasskeyInvalid
			}
		}
		return err
	case strings.TrimSpace(in.MailCode) != "":
		code := normalizeStepUpCode(in.MailCode)
		var used uuid.UUID
		err := s.pool.QueryRow(ctx, `UPDATE user_tokens SET used_at = $4
			WHERE user_id = $1 AND purpose = $2 AND token_hash = $3 AND used_at IS NULL AND expires_at > $4 RETURNING id`,
			id.UserID, PurposeStepUp, HashToken(code), s.now()).Scan(&used)
		if errors.Is(err, pgx.ErrNoRows) {
			s.stepUpFailed(ctx, id, phase, "mail_code", ip)
			return errWrongMailCode
		}
		if err != nil {
			return fmt.Errorf("auth: consume step-up code: %w", err)
		}
		return nil
	case in.Password != "":
		var hash *string
		if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, id.UserID).Scan(&hash); err != nil {
			return fmt.Errorf("auth: load user: %w", err)
		}
		if hash == nil {
			// Spend the time of a real check: the answer must not be faster
			// for an account without a password.
			_, _, _ = VerifyPassword(in.Password, s.dummyHash)
			s.stepUpFailed(ctx, id, phase, "no_password", ip)
			return httpx.Validation("This account has no password. Confirm with a passkey or a code sent by mail.",
				httpx.Field("password", "the account has no password"))
		}
		ok := false
		if len(in.Password) <= 4*MaxPasswordLen {
			var err error
			if ok, _, err = VerifyPassword(in.Password, *hash); err != nil {
				return fmt.Errorf("auth: stored hash of user %s: %w", id.UserID, err)
			}
		}
		if !ok {
			s.stepUpFailed(ctx, id, phase, "password", ip)
			return httpx.Validation("The password is wrong.", httpx.Field("password", "does not match"))
		}
		return nil
	}
	s.stepUpFailed(ctx, id, phase, "missing", ip)
	return ErrNoStepUp
}

func (s *Service) stepUpFailed(ctx context.Context, id *Identity, phase, reason string, ip netip.Addr) {
	s.auditBestEffort(ctx, AuditEntry{ActorType: ActorUser, ActorID: &id.UserID, ActorLabel: id.Email, Action: "auth.step_up_failed",
		EntityType: "user", EntityID: id.UserID.String(), IP: ip, Details: map[string]any{"phase": phase, "reason": reason}})
}

// storeUserToken writes a token of the purpose for the user. Like
// newUserToken it retires the open tokens of the same purpose first.
func (s *Service) storeUserToken(ctx context.Context, q Querier, userID uuid.UUID, purpose, token string, ttl time.Duration) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	now := s.now()
	if _, err := q.Exec(ctx, `UPDATE user_tokens SET used_at = $3 WHERE user_id = $1 AND purpose = $2 AND used_at IS NULL`, userID, purpose, now); err != nil {
		return fmt.Errorf("auth: retire tokens: %w", err)
	}
	if _, err := q.Exec(ctx, `INSERT INTO user_tokens (id, user_id, purpose, token_hash, expires_at, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, userID, purpose, HashToken(token), now.Add(ttl), now); err != nil {
		return fmt.Errorf("auth: create token: %w", err)
	}
	return nil
}

// IssueUserToken creates a single-use token of the purpose inside q and
// returns it. Only its hash is stored. An open token of the same purpose
// stops working.
func (s *Service) IssueUserToken(ctx context.Context, q Querier, userID uuid.UUID, purpose string, ttl time.Duration) (string, error) {
	return s.newUserToken(ctx, q, userID, purpose, ttl)
}

// ConsumeUserToken marks a token used inside q and returns its user. A
// token works once, before it expires and for its purpose only.
func (s *Service) ConsumeUserToken(ctx context.Context, q Querier, token, purpose string) (uuid.UUID, error) {
	return s.consumeUserToken(ctx, q, token, purpose)
}

// SiteLink returns the absolute link to a page of the website that takes a
// token from a mail.
func (s *Service) SiteLink(path, token string) string { return s.siteLink(ScopeWeb, path, token) }

// Now is the clock of the service.
func (s *Service) Now() time.Time { return s.now() }

// SignInHook runs inside the transaction that completes a sign-in: after a
// password without second factor, after the second factor, or after a
// passkey sign-in. cancelled reports that it cancelled a requested account
// deletion; the user then gets a mail about it.
type SignInHook func(ctx context.Context, tx pgx.Tx, userID uuid.UUID, ip netip.Addr) (cancelled bool, err error)

// signedIn runs the sign-in hook. The returned function sends the mail after
// the transaction committed; it does nothing when there is nothing to say.
func (s *Service) signedIn(ctx context.Context, tx pgx.Tx, userID uuid.UUID, email string, ip netip.Addr) (after func(), err error) {
	after = func() {}
	if s.onSignIn == nil {
		return after, nil
	}
	cancelled, err := s.onSignIn(ctx, tx, userID, ip)
	if err != nil || !cancelled {
		return after, err
	}
	return func() {
		s.send(ctx, Message{To: email, Subject: s.opt.BrandName + ": account deletion cancelled",
			Text: "You signed in to your " + s.opt.BrandName + " account. The deletion you had requested is cancelled and the account stays.\n\n" +
				"Nodes that were paused for the deletion measure again. To delete the account, request it again on the account page.\n"})
	}, nil
}
