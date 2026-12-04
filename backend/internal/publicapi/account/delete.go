package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// CancelDeletionPath is the page of the website that takes the cancel link
// of the deletion mail.
const CancelDeletionPath = "/account/cancel-deletion"

// DeleteAccountRequest is the body of DELETE /me. It proves presence with
// exactly one of: the current password, a passkey (challenge_id and
// credential of an answer to POST /auth/mfa/passkey/begin) or a code mailed
// by POST /me/deletion/code. An account without a password uses one of the
// latter two.
type DeleteAccountRequest struct {
	Password    string          `json:"password"`
	Code        string          `json:"code,omitempty"`
	ChallengeID string          `json:"challenge_id,omitempty"`
	Credential  json.RawMessage `json:"credential,omitempty"`
	// Immediately deletes the account now instead of after the grace
	// period. It cannot be undone.
	Immediately bool `json:"immediately,omitempty"`
	// EraseMeasurements also deletes the stored measurements of every own
	// node from the measurement store when the account is deleted.
	EraseMeasurements bool `json:"erase_measurements,omitempty"`
}

// AccountDeletionResult answers DELETE /me.
type AccountDeletionResult struct {
	// Status is scheduled (deleted at scheduled_at unless the user signs in
	// again or uses the link of the confirmation mail) or deleted.
	Status      string         `json:"status"`
	ScheduledAt *contract.Time `json:"scheduled_at"`
	// NodesPaused were measuring and are paused until the deletion or its
	// cancellation.
	NodesPaused int `json:"nodes_paused"`
	// MeasurementErasures counts the erasures queued by an immediate
	// deletion.
	MeasurementErasures int `json:"measurement_erasures"`
}

// AccountDeletionOptions tells the account page what a deletion would do
// and which proof the account can give.
type AccountDeletionOptions struct {
	// Allowed is false for staff accounts: an administrator removes them.
	Allowed bool `json:"allowed"`
	// GraceDays is the time between the request and the deletion.
	GraceDays int `json:"grace_days"`
	// HasPassword: the account can confirm with its password. Otherwise it
	// confirms with a passkey or a mailed code.
	HasPassword bool `json:"has_password"`
	// ActiveNodes would be paused by the request, OwnedNodes are all nodes
	// of the account.
	ActiveNodes int `json:"active_nodes"`
	OwnedNodes  int `json:"owned_nodes"`
}

// CancelDeletionRequest is the body of POST /account/deletion/cancel.
type CancelDeletionRequest struct {
	Token string `json:"token"`
}

// DeletionStatus acknowledges a request about a deletion.
type DeletionStatus struct {
	// Status: code_sent, cancelled.
	Status string `json:"status"`
}

func (a *API) mountDelete(me *httpx.Router, rt *httpx.Router) {
	me.Get("/me/deletion", a.deletionOptions, httpx.Doc{Summary: "What deleting the own account would do, and how the account can confirm it", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: AccountDeletionOptions{}})
	me.Post("/me/deletion/code", a.sendDeletionCode, httpx.Doc{Summary: "Mail a single-use code that confirms deleting the own account (3 per 10 minutes)", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: DeletionStatus{}, Status: http.StatusAccepted})
	me.Delete("/me", a.deleteAccount, httpx.Doc{Summary: "Delete the own account after the grace period, or at once: confirm with the password, a passkey or a mailed code; own nodes are paused, then retired", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: DeleteAccountRequest{}, Response: AccountDeletionResult{}})
	perIP := httpx.RateLimit(a.lim, "deletion-cancel", time.Minute, httpx.PerIP(10))
	rt.With(perIP).Post("/account/deletion/cancel", a.cancelDeletion, httpx.Doc{Summary: "Cancel a requested account deletion with the link of the confirmation mail (10 per minute and address)", Tag: tagAccount,
		Body: CancelDeletionRequest{}, Response: DeletionStatus{}})
}

func (a *API) graceDays() int { return int(a.d.DeletionGrace / (24 * time.Hour)) }

func (a *API) deletionOptions(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	out := AccountDeletionOptions{Allowed: id.Role == auth.RoleContributor, GraceDays: a.graceDays()}
	err := a.d.Pool.QueryRow(r.Context(), `SELECT u.password_hash IS NOT NULL,
			(SELECT count(*) FROM nodes n WHERE n.owner_user_id = u.id AND n.status NOT IN ('revoked', 'retired')),
			(SELECT count(*) FROM nodes n WHERE n.owner_user_id = u.id)
		FROM users u WHERE u.id = $1`, id.UserID).Scan(&out.HasPassword, &out.ActiveNodes, &out.OwnedNodes)
	if err != nil {
		return fmt.Errorf("account: deletion options: %w", err)
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) sendDeletionCode(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	if id.Role != auth.RoleContributor {
		return datarights.ErrStaffAccount
	}
	if err := a.d.Auth.SendStepUpCode(r.Context(), id, "delete the account", httpx.ClientIP(r)); err != nil {
		return err
	}
	return httpx.Data(w, http.StatusAccepted, DeletionStatus{Status: "code_sent"}, a.meta(), nil)
}

// deleteAccount checks the proof and then either schedules the deletion
// (the default) or deletes at once. A scheduled deletion signs the account
// out everywhere, pauses its nodes and mails a confirmation with a cancel
// link; the data rights worker deletes the account when the grace period is
// over (internal/datarights).
//
// The session cookie is not cleared here (the cookie helpers of package auth
// are private). Its session row is revoked or gone, so the next request
// with it is anonymous and the session middleware clears it then.
func (a *API) deleteAccount(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	var in DeleteAccountRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	id := auth.MustIdentity(r)
	ip := httpx.ClientIP(r)
	if id.Role != auth.RoleContributor {
		return datarights.ErrStaffAccount
	}
	if d := a.lim.Allow("account-delete|"+id.UserID.String(), 5, 10*time.Minute); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	proof := auth.StepUp{Password: in.Password, MailCode: in.Code}
	if in.ChallengeID != "" || len(in.Credential) > 0 {
		proof.Passkey = &auth.PasskeyAssertion{ChallengeID: in.ChallengeID, Credential: in.Credential}
	}
	if err := a.d.Auth.CheckStepUp(ctx, id, proof, "account_delete", ip); err != nil {
		if e := httpx.AsError(err); e.Status == http.StatusBadRequest {
			if err := auth.AuditRequest(context.WithoutCancel(ctx), a.d.Pool, r, "account.delete_failed", "user", id.UserID.String(), nil); err != nil {
				a.d.Logger.Error("audit log write failed", "action", "account.delete_failed", "error", err)
			}
		}
		return err
	}

	now := a.d.Clock()
	if in.Immediately {
		var res datarights.Deleted
		err := a.inTx(ctx, func(tx pgx.Tx) error {
			var err error
			res, err = datarights.DeleteAccount(ctx, tx, id.UserID, now, in.EraseMeasurements, "self", datarights.UserActor(id, ip))
			return err
		})
		if errors.Is(err, datarights.ErrNoAccount) {
			return httpx.Unauthenticated("Sign in to continue.")
		}
		if err != nil {
			return err
		}
		return httpx.OK(w, AccountDeletionResult{Status: "deleted", MeasurementErasures: res.Erasures}, a.meta())
	}

	var (
		sched datarights.Scheduled
		token string
	)
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		sched, err = datarights.RequestDeletion(ctx, tx, id.UserID, now, a.d.DeletionGrace, in.EraseMeasurements, datarights.UserActor(id, ip))
		if err != nil || sched.Already {
			return err
		}
		// The link stays valid a day beyond the deletion: a mail that
		// arrives late must not show a dead link while the account exists.
		token, err = a.d.Auth.IssueUserToken(ctx, tx, id.UserID, auth.PurposeCancelDeletion, a.d.DeletionGrace+24*time.Hour)
		return err
	})
	if errors.Is(err, datarights.ErrNoAccount) {
		return httpx.Unauthenticated("Sign in to continue.")
	}
	if err != nil {
		return err
	}
	if token != "" {
		a.d.Auth.Mail(ctx, a.deletionMail(id.Email, sched, in.EraseMeasurements, token))
	}
	at := contract.T(sched.ScheduledAt)
	return httpx.OK(w, AccountDeletionResult{Status: "scheduled", ScheduledAt: &at, NodesPaused: sched.NodesPaused}, a.meta())
}

func (a *API) deletionMail(to string, s datarights.Scheduled, erase bool, token string) auth.Message {
	brand := a.d.Auth.Options().BrandName
	when := s.ScheduledAt.UTC().Format("2 January 2006, 15:04") + " UTC"
	text := "You asked to delete your " + brand + " account. It will be deleted on " + when + ".\n\n" +
		"Until then you are signed out everywhere, your nodes are paused (" + strconv.Itoa(s.NodesPaused) + " were measuring), " +
		"API keys do not work and no notification is sent.\n\n" +
		"To keep the account, sign in again before that time, or open this link. It works once:\n\n" +
		a.d.Auth.SiteLink(CancelDeletionPath, token) + "\n\n"
	if erase {
		text += "When the account is deleted, the stored measurements of your nodes are deleted as well.\n\n"
	}
	text += "If you did not ask for this, open the link and then change your password.\n"
	return auth.Message{To: to, Subject: brand + ": your account will be deleted on " + s.ScheduledAt.UTC().Format("2 January 2006"), Text: text}
}

// cancelDeletion takes the token of the cancel link. It works once and
// only while the deletion is pending.
func (a *API) cancelDeletion(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	var in CancelDeletionRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Token == "" || len(in.Token) > 200 {
		return httpx.Validation("The link is not valid or has expired.", httpx.Field("token", "is invalid or expired"))
	}
	ctx := r.Context()
	var email string
	err := a.inTx(ctx, func(tx pgx.Tx) error {
		userID, err := a.d.Auth.ConsumeUserToken(ctx, tx, in.Token, auth.PurposeCancelDeletion)
		if err != nil {
			return err
		}
		cancelled, err := datarights.CancelDeletion(ctx, tx, userID, a.d.Clock(), "link",
			datarights.Actor{Type: auth.ActorUser, ID: &userID, IP: httpx.ClientIP(r)})
		if err != nil {
			return err
		}
		if !cancelled {
			return httpx.Conflict("No deletion is pending for this account.")
		}
		return tx.QueryRow(ctx, `SELECT email::text FROM users WHERE id = $1`, userID).Scan(&email)
	})
	if err != nil {
		return err
	}
	brand := a.d.Auth.Options().BrandName
	a.d.Auth.Mail(ctx, auth.Message{To: email, Subject: brand + ": account deletion cancelled",
		Text: "The deletion of your " + brand + " account is cancelled. The account stays and the nodes that were paused for the deletion measure again.\n\n" +
			"Sign in to use the account. If you did not cancel it yourself, change your password.\n"})
	return httpx.OK(w, DeletionStatus{Status: "cancelled"}, a.meta())
}
