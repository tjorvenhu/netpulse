package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
)

// ChannelVerifier confirms that a channel reaches its owner. Implemented by
// the notify engine, which only a process with the role notify has.
type ChannelVerifier interface {
	// Verify sends a test message ("test", the channel is verified when it
	// is accepted) or, for an email channel, a code ("code").
	Verify(ctx context.Context, id uuid.UUID) (string, error)
	// ConfirmChannel checks the code of an email channel.
	ConfirmChannel(ctx context.Context, id uuid.UUID, code string) error
}

// VerifyChannelResult is the answer of POST /me/notifications/channels/{id}/verify.
type VerifyChannelResult struct {
	// Method is "test" (a test message was sent) or "code" (a code was
	// mailed to the address; confirm it with .../confirm).
	Method string `json:"method"`
	// Sent is false when the channel did not accept the message. Error then
	// says why, without the secret parts of the channel.
	Sent    bool    `json:"sent"`
	Error   string  `json:"error"`
	Channel Channel `json:"channel"`
}

// ConfirmChannelRequest is the body of POST /me/notifications/channels/{id}/confirm.
type ConfirmChannelRequest struct {
	Code string `json:"code"`
}

func (a *API) mountChannelVerify(me *httpx.Router) {
	const needs = "SecretKey, ChannelVerifier"
	me.Post("/me/notifications/channels/{id}/verify", a.verifyChannel, httpx.Doc{
		Summary: "Send a test message, or for an email channel a code, to confirm an own channel", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: VerifyChannelResult{}, Needs: needs})
	me.Post("/me/notifications/channels/{id}/confirm", a.confirmChannel, httpx.Doc{
		Summary: "Confirm an own email channel with the mailed code", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: ConfirmChannelRequest{}, Response: Channel{}, Needs: needs})
}

func (a *API) verifierReady() error {
	if err := a.channelsReady(); err != nil {
		return err
	}
	if a.d.Verifier == nil {
		return httpx.Unavailable("The notifier is not connected to this process. Run the role notify next to the role api.")
	}
	return nil
}

// ownChannel returns the channel when it belongs to the caller.
func (a *API) ownChannel(ctx context.Context, channelID, userID uuid.UUID) (Channel, error) {
	c, err := a.scanChannel(a.d.Pool.QueryRow(ctx, `SELECT `+channelColumns+` FROM notification_channels WHERE id = $1 AND owner_user_id = $2`,
		channelID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, httpx.NotFound("Notification channel")
	}
	if err != nil {
		return c, fmt.Errorf("account: load channel: %w", err)
	}
	return c, nil
}

func (a *API) verifyChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.verifierReady(); err != nil {
		return err
	}
	channelID, err := pathID(r, "Notification channel")
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	ctx := r.Context()
	if _, err := a.ownChannel(ctx, channelID, id.UserID); err != nil {
		return err
	}
	// Each attempt sends a message to an address the caller chose.
	if d := a.lim.Allow("channel-verify|"+id.UserID.String(), 10, time.Hour); !d.Allowed {
		return httpx.RateLimited(d.ResetSec())
	}
	out := VerifyChannelResult{Sent: true}
	out.Method, err = a.d.Verifier.Verify(ctx, channelID)
	switch {
	case errors.Is(err, notify.ErrTooManyRequests):
		return httpx.RateLimited(int(time.Minute / time.Second))
	case errors.Is(err, notify.ErrNotFound):
		return httpx.NotFound("Notification channel")
	case err != nil:
		out.Sent, out.Error = false, strings.TrimPrefix(err.Error(), "notify: ")
	}
	if out.Method == "" {
		out.Method = "test"
	}
	if out.Channel, err = a.ownChannel(ctx, channelID, id.UserID); err != nil {
		return err
	}
	if err := a.inTx(ctx, func(tx pgx.Tx) error {
		return auth.AuditRequest(ctx, tx, r, "notification_channel.verify", "notification_channel", channelID.String(),
			map[string]any{"method": out.Method, "sent": out.Sent})
	}); err != nil {
		return err
	}
	return httpx.OK(w, out, httpx.NewMeta(a.d.Clock()))
}

func (a *API) confirmChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.verifierReady(); err != nil {
		return err
	}
	channelID, err := pathID(r, "Notification channel")
	if err != nil {
		return err
	}
	var in ConfirmChannelRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	code := strings.TrimSpace(in.Code)
	if code == "" || len(code) > 32 {
		return httpx.Validation("The code is not valid.", httpx.Field("code", "Enter the code from the mail."))
	}
	id := auth.MustIdentity(r)
	ctx := r.Context()
	if _, err := a.ownChannel(ctx, channelID, id.UserID); err != nil {
		return err
	}
	switch err := a.d.Verifier.ConfirmChannel(ctx, channelID, code); {
	case errors.Is(err, notify.ErrVerification):
		return httpx.Validation("The code is wrong or expired.", httpx.Field("code", "The code is wrong or expired. Request a new one."))
	case errors.Is(err, notify.ErrNotFound):
		return httpx.NotFound("Notification channel")
	case err != nil:
		return err
	}
	c, err := a.ownChannel(ctx, channelID, id.UserID)
	if err != nil {
		return err
	}
	if err := a.inTx(ctx, func(tx pgx.Tx) error {
		return auth.AuditRequest(ctx, tx, r, "notification_channel.confirm", "notification_channel", channelID.String(), nil)
	}); err != nil {
		return err
	}
	return httpx.OK(w, c, httpx.NewMeta(a.d.Clock()))
}
