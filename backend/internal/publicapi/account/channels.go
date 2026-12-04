package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const maxChannelsPerUser = 10

// Channel is a notification channel as its owner sees it. The configuration
// (address, webhook URL, tokens) is write-only: ConfigSummary is all that is
// ever returned of it.
type Channel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// ConfigSummary is the address of an email channel, the host of a webhook
	// URL, or room and homeserver of a Matrix channel. null: the stored
	// configuration cannot be read (the server key changed).
	ConfigSummary *string        `json:"config_summary"`
	Enabled       bool           `json:"enabled"`
	VerifiedAt    *contract.Time `json:"verified_at"`
	LastSuccessAt *contract.Time `json:"last_success_at"`
	LastError     string         `json:"last_error"`
	CreatedAt     contract.Time  `json:"created_at"`
	UpdatedAt     contract.Time  `json:"updated_at"`
}

// CreateChannelRequest is the body of POST /me/notifications/channels.
type CreateChannelRequest struct {
	Name string `json:"name"`
	// Kind is one of auth.ChannelKinds.
	Kind   string             `json:"kind"`
	Config auth.ChannelConfig `json:"config"`
	// Enabled defaults to true.
	Enabled *bool `json:"enabled"`
}

// UpdateChannelRequest is the body of PATCH /me/notifications/channels/{id}.
// Absent fields stay as they are. A config replaces the stored one as a whole
// and the channel has to be verified again. The kind cannot change.
type UpdateChannelRequest struct {
	Name    *string             `json:"name"`
	Kind    *string             `json:"kind"`
	Config  *auth.ChannelConfig `json:"config"`
	Enabled *bool               `json:"enabled"`
}

func (a *API) mountChannels(me *httpx.Router) {
	const needs = "SecretKey"
	me.Get("/me/notifications/channels", a.listChannels, httpx.Doc{Summary: "List own notification channels", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: []Channel{}, Needs: needs})
	me.Post("/me/notifications/channels", a.createChannel, httpx.Doc{Summary: "Create a notification channel", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: CreateChannelRequest{}, Response: Channel{}, Status: http.StatusCreated, Needs: needs})
	me.Patch("/me/notifications/channels/{id}", a.updateChannel, httpx.Doc{Summary: "Change an own notification channel", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: UpdateChannelRequest{}, Response: Channel{}, Needs: needs})
	me.Delete("/me/notifications/channels/{id}", a.deleteChannel, httpx.Doc{Summary: "Delete an own notification channel and its rules", Tag: tagAccount,
		Auth: httpx.AuthUser, Status: http.StatusNoContent, Needs: needs})
	a.mountChannelVerify(me)
}

func (a *API) channelsReady() error {
	if a.box == nil {
		return httpx.Unavailable("Notification channels need the server secret key, which is not configured.")
	}
	return a.ready()
}

const channelColumns = `id, name, kind, config_enc, enabled, verified_at, last_success_at, last_error, created_at, updated_at`

// scanChannel builds the owner view of a row. The config is opened only to
// derive the summary and to keep its values out of last_error, which the
// sender fills with transport errors that may quote the URL. Where the config
// cannot be opened, last_error cannot be checked and is withheld.
func (a *API) scanChannel(row pgx.Row) (Channel, error) {
	var (
		c   Channel
		id  uuid.UUID
		enc []byte
	)
	if err := row.Scan(&id, &c.Name, &c.Kind, &enc, &c.Enabled, &c.VerifiedAt, &c.LastSuccessAt, &c.LastError, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return c, err
	}
	c.ID = id.String()
	var cfg auth.ChannelConfig
	err := auth.ErrDecrypt
	if a.box != nil {
		cfg, err = auth.OpenChannelConfig(a.box, enc)
	}
	if err != nil {
		c.LastError = ""
		return c, nil
	}
	c.ConfigSummary = contract.S(cfg.Summary(c.Kind))
	for _, secret := range []string{cfg.URL, cfg.Secret, cfg.AccessToken} {
		if secret != "" {
			c.LastError = strings.ReplaceAll(c.LastError, secret, "[redacted]")
		}
	}
	return c, nil
}

func (a *API) channelsOf(ctx context.Context, q auth.Querier, userID uuid.UUID) ([]Channel, error) {
	rows, err := q.Query(ctx, `SELECT `+channelColumns+` FROM notification_channels
		WHERE owner_user_id = $1 ORDER BY created_at, id LIMIT $2`, userID, maxOwnedRows)
	if err != nil {
		return nil, fmt.Errorf("account: list channels: %w", err)
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		c, err := a.scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("account: scan channel: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (a *API) listChannels(w http.ResponseWriter, r *http.Request) error {
	if err := a.channelsReady(); err != nil {
		return err
	}
	channels, err := a.channelsOf(r.Context(), a.d.Pool, auth.MustIdentity(r).UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, channels, a.meta())
}

func (a *API) createChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.channelsReady(); err != nil {
		return err
	}
	var in CreateChannelRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	name, nameProblem := cleanName("name", in.Name)
	cfg, err := auth.ValidateChannelConfig(in.Kind, in.Config)
	if err := joinProblems("The channel is not valid.", nameProblem, err); err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	id := auth.MustIdentity(r)
	channelID, err := newID()
	if err != nil {
		return err
	}
	sealed, err := auth.SealChannelConfig(a.box, cfg)
	if err != nil {
		return err
	}
	var out Channel
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := lockUser(ctx, tx, id.UserID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_channels WHERE owner_user_id = $1`, id.UserID).Scan(&n); err != nil {
			return fmt.Errorf("account: count channels: %w", err)
		}
		if n >= maxChannelsPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can have at most %d notification channels. Delete one first.", maxChannelsPerUser))
		}
		now := a.d.Clock()
		out, err = a.scanChannel(tx.QueryRow(ctx, `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7) RETURNING `+channelColumns, channelID, id.UserID, name, in.Kind, sealed, enabled, now))
		if err != nil {
			return fmt.Errorf("account: create channel: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "notification_channel.create", "notification_channel", out.ID,
			map[string]any{"name": name, "kind": in.Kind, "enabled": enabled})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.meta())
}

func (a *API) updateChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.channelsReady(); err != nil {
		return err
	}
	channelID, err := pathID(r, "Notification channel")
	if err != nil {
		return err
	}
	var in UpdateChannelRequest
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Name == nil && in.Enabled == nil && in.Config == nil {
		return httpx.Validation("The request changes nothing. Send name, enabled or config.")
	}
	var nameProblem *contract.ProblemField
	if in.Name != nil {
		var name string
		name, nameProblem = cleanName("name", *in.Name)
		in.Name = &name
	}
	id := auth.MustIdentity(r)
	var out Channel
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var before struct {
			name, kind string
			enabled    bool
		}
		err := tx.QueryRow(ctx, `SELECT name, kind, enabled FROM notification_channels WHERE id = $1 AND owner_user_id = $2 FOR UPDATE`,
			channelID, id.UserID).Scan(&before.name, &before.kind, &before.enabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Notification channel")
		}
		if err != nil {
			return fmt.Errorf("account: load channel: %w", err)
		}
		var kindProblem *contract.ProblemField
		if in.Kind != nil && *in.Kind != before.kind {
			f := httpx.Field("kind", "cannot be changed; create a new channel instead")
			kindProblem = &f
		}
		var sealed []byte
		var cfgErr error
		if in.Config != nil {
			var stored []byte
			if err := tx.QueryRow(ctx, `SELECT config_enc FROM notification_channels WHERE id = $1`, channelID).Scan(&stored); err != nil {
				return fmt.Errorf("account: load channel: %w", err)
			}
			var cfg auth.ChannelConfig
			if cfg, cfgErr = auth.ValidateChannelConfig(before.kind, auth.KeepChannelSecrets(a.box, stored, *in.Config)); cfgErr == nil {
				if sealed, err = auth.SealChannelConfig(a.box, cfg); err != nil {
					return err
				}
			}
		}
		if err := joinProblems("The channel is not valid.", nameProblem, kindProblem, cfgErr); err != nil {
			return err
		}
		// A new config is a new destination: it has to be verified again, and
		// the last error belonged to the old one (it may quote the old URL,
		// which could no longer be recognized and cut out).
		out, err = a.scanChannel(tx.QueryRow(ctx, `UPDATE notification_channels SET
				name = COALESCE($3, name), enabled = COALESCE($4, enabled),
				config_enc = COALESCE($5, config_enc), verified_at = CASE WHEN $5::bytea IS NULL THEN verified_at END,
				last_error = CASE WHEN $5::bytea IS NULL THEN last_error ELSE '' END,
				updated_at = $6
			WHERE id = $1 AND owner_user_id = $2 RETURNING `+channelColumns,
			channelID, id.UserID, in.Name, in.Enabled, sealed, a.d.Clock()))
		if err != nil {
			return fmt.Errorf("account: update channel: %w", err)
		}
		details := auth.Diff(map[string]any{"name": before.name, "enabled": before.enabled},
			map[string]any{"name": out.Name, "enabled": out.Enabled})
		if in.Config != nil {
			details["config_replaced"] = true
		}
		return auth.AuditRequest(ctx, tx, r, "notification_channel.update", "notification_channel", out.ID, details)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) deleteChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.channelsReady(); err != nil {
		return err
	}
	channelID, err := pathID(r, "Notification channel")
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var name, kind string
		var rules int
		// The rules of the channel go with it (ON DELETE CASCADE).
		err := tx.QueryRow(ctx, `WITH gone AS (
				DELETE FROM notification_channels WHERE id = $1 AND owner_user_id = $2 RETURNING name, kind)
			SELECT name, kind, (SELECT count(*) FROM notification_rules WHERE channel_id = $1) FROM gone`,
			channelID, id.UserID).Scan(&name, &kind, &rules)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Notification channel")
		}
		if err != nil {
			return fmt.Errorf("account: delete channel: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "notification_channel.delete", "notification_channel", channelID.String(),
			map[string]any{"name": name, "kind": kind, "rules_deleted": rules})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// joinProblems merges field problems and validation errors into one 400, so
// that a form gets all its mistakes in one answer. Any other error wins.
func joinProblems(detail string, parts ...any) error {
	var fields []contract.ProblemField
	for _, p := range parts {
		switch v := p.(type) {
		case nil:
		case *contract.ProblemField:
			if v != nil {
				fields = append(fields, *v)
			}
		case []contract.ProblemField:
			fields = append(fields, v...)
		case error:
			var he *httpx.Error
			if !errors.As(v, &he) || he.Code != "validation" {
				return v
			}
			if len(he.Fields) == 0 {
				return v
			}
			fields = append(fields, he.Fields...)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return httpx.Validation(detail, fields...)
}
