package manage

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// ChannelTestResult is the answer of POST /notifications/channels/{id}/test.
// A message the channel refused is not an error of the request: Sent is false
// and Error says why, in the words of the channel with secrets removed.
type ChannelTestResult struct {
	Sent    bool    `json:"sent"`
	Error   string  `json:"error"`
	Channel Channel `json:"channel"`
}

func (a *API) mountChannelTest(rt *httpx.Router) {
	route(rt, "POST", "/notifications/channels/{id}/test", auth.PermNotificationsWrite, a.testChannel, httpx.Doc{
		Summary: "Send a test message to a platform channel now (a channel verified by test becomes verified)",
		Tag:     tagNotifications, Response: ChannelTestResult{}, Needs: "ChannelTester"})
}

func (a *API) testChannel(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Channel")
	if err != nil {
		return err
	}
	if a.d.ChannelTester == nil {
		return httpx.Unavailable("The notifier is not connected to this process. Run the role notify next to the role api.")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	ctx := r.Context()
	// Only platform channels: a contributor's channel is not the business of the operations center.
	var owned bool
	if err := pool.QueryRow(ctx, `SELECT owner_user_id IS NOT NULL FROM notification_channels WHERE id = $1`, id).Scan(&owned); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Channel")
		}
		return err
	}
	if owned {
		return httpx.NotFound("Channel")
	}

	out := ChannelTestResult{Sent: true}
	if sendErr := a.d.ChannelTester.SendTest(ctx, id); sendErr != nil {
		out.Sent, out.Error = false, sendErr.Error()
	}
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		ch, err := a.scanChannel(tx.QueryRow(ctx, `SELECT `+channelCols+` FROM notification_channels WHERE id = $1`, id))
		if err != nil {
			return err
		}
		out.Channel = ch
		return auth.AuditRequest(ctx, tx, r, "notification_channel.test", "notification_channel", id.String(),
			map[string]any{"sent": out.Sent})
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}
