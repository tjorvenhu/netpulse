package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// Channel kinds.
const (
	KindEmail   = "email"
	KindWebhook = "webhook"
	KindDiscord = "discord"
	KindSlack   = "slack"
	KindMatrix  = "matrix"
)

// ChannelConfig is the secret part of a channel. It is stored only sealed, in
// notification_channels.config_enc. Which fields count depends on the kind.
type ChannelConfig struct {
	To          string `json:"to,omitempty"`           // email: recipient address
	URL         string `json:"url,omitempty"`          // webhook, discord, slack
	Secret      string `json:"secret,omitempty"`       // webhook: key of the signature
	Homeserver  string `json:"homeserver,omitempty"`   // matrix: https://matrix.example.org
	AccessToken string `json:"access_token,omitempty"` // matrix
	RoomID      string `json:"room_id,omitempty"`      // matrix: !abc:example.org

	Verify *verifyState `json:"verify,omitempty"`
}

// verifyState is the pending confirmation of an email channel. Only the hash
// of the code is kept.
type verifyState struct {
	CodeHash string      `json:"code_hash"`
	Expires  time.Time   `json:"expires"`
	Attempts int         `json:"attempts"`
	Sent     []time.Time `json:"sent"`
}

const (
	verifyValidity    = 24 * time.Hour
	verifyMaxAttempts = 5
	verifyMinInterval = time.Minute
	verifyMaxPerDay   = 5
)

var (
	discordHosts = []string{"discord.com", "discordapp.com", "canary.discord.com", "ptb.discord.com"}
	slackHosts   = []string{"hooks.slack.com", "hooks.slack-gov.com"}
	matrixHosts  = []string{"matrix.org", "matrix-client.matrix.org"}
)

// policyFor returns the address guard of one channel. Every kind is limited
// to https and public addresses. Discord and Slack are limited to the hosts
// of these services, and to their webhook paths. Matrix channels of users are
// limited to matrix.org and the homeservers the administrator listed; a
// platform channel is created by an administrator and may use any public
// homeserver.
func (e *Engine) policyFor(kind string, platform bool) safedial.Policy {
	p := e.policy
	switch kind {
	case KindDiscord:
		p.AllowedHosts = discordHosts
		if len(e.o.DiscordHosts) > 0 {
			p.AllowedHosts = e.o.DiscordHosts
		}
	case KindSlack:
		p.AllowedHosts = slackHosts
		if len(e.o.SlackHosts) > 0 {
			p.AllowedHosts = e.o.SlackHosts
		}
	case KindMatrix:
		if !platform {
			p.AllowedHosts = append(append([]string{}, matrixHosts...), e.o.MatrixHomeservers...)
		}
	}
	return p
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidChannel, fmt.Sprintf(format, args...))
}

// checkConfig validates a configuration and returns it normalized. It is
// called when a channel is written and again before every send.
func (e *Engine) checkConfig(kind string, c ChannelConfig, platform bool) (ChannelConfig, error) {
	out := ChannelConfig{Verify: c.Verify}
	policy := e.policyFor(kind, platform)
	checkURL := func(raw string) (*url.URL, error) {
		u, err := policy.CheckURL(raw)
		if err != nil {
			// The text of the guard names the host but never the path, which is the secret part.
			return nil, fmt.Errorf("%w: %w", ErrInvalidChannel, err)
		}
		if u.Fragment != "" {
			return nil, invalid("url has a fragment")
		}
		return u, nil
	}
	switch kind {
	case KindEmail:
		if strings.ContainsAny(c.To, "\r\n") || len(c.To) > 254 {
			return out, invalid("email address")
		}
		a, err := mail.ParseAddress(strings.TrimSpace(c.To))
		if err != nil || !strings.Contains(a.Address, "@") {
			return out, invalid("email address")
		}
		out.To = a.Address
	case KindWebhook:
		u, err := checkURL(c.URL)
		if err != nil {
			return out, err
		}
		if len(c.Secret) < 16 || len(c.Secret) > 256 {
			return out, invalid("webhook secret must have 16 to 256 characters")
		}
		out.URL, out.Secret = u.String(), c.Secret
	case KindDiscord, KindSlack:
		u, err := checkURL(c.URL)
		if err != nil {
			return out, err
		}
		prefix, custom := "/api/webhooks/", len(e.o.DiscordHosts) > 0
		if kind == KindSlack {
			prefix, custom = "/services/", len(e.o.SlackHosts) > 0
		}
		if !custom && (!strings.HasPrefix(u.Path, prefix) || len(u.Path) == len(prefix)) {
			return out, invalid("not a %s webhook url", kind)
		}
		out.URL = u.String()
	case KindMatrix:
		u, err := checkURL(c.Homeserver)
		if err != nil {
			return out, err
		}
		if u.RawQuery != "" {
			return out, invalid("homeserver url has a query")
		}
		room := strings.TrimSpace(c.RoomID)
		if !strings.HasPrefix(room, "!") || !strings.Contains(room, ":") || strings.ContainsAny(room, " \r\n/") || len(room) > 255 {
			return out, invalid("matrix room id must look like !id:server")
		}
		token := strings.TrimSpace(c.AccessToken)
		if token == "" || strings.ContainsAny(token, " \r\n") {
			return out, invalid("matrix access token")
		}
		out.Homeserver, out.RoomID, out.AccessToken = u.Scheme+"://"+u.Host+strings.TrimRight(u.Path, "/"), room, token
	default:
		return out, invalid("unknown kind %q", kind)
	}
	return out, nil
}

// secrets lists the values of a configuration that must never show up in an
// error text, a log line or a table other than config_enc.
func (c ChannelConfig) secrets() []string {
	var out []string
	add := func(s string) {
		if len(s) >= 4 {
			out = append(out, s)
		}
	}
	add(c.Secret)
	add(c.AccessToken)
	if u, err := url.Parse(c.URL); err == nil && c.URL != "" {
		add(c.URL)
		add(u.RequestURI())
		add(strings.TrimPrefix(u.Path, "/"))
		add(u.RawQuery)
	}
	return out
}

// ChannelInput describes a new channel.
type ChannelInput struct {
	OwnerUserID *uuid.UUID // nil: platform channel
	Name        string
	Kind        string
	Config      ChannelConfig
}

// ChannelInfo is a channel without its secrets.
type ChannelInfo struct {
	ID            uuid.UUID
	OwnerUserID   *uuid.UUID
	Name          string
	Kind          string
	Enabled       bool
	Verified      bool
	VerifiedAt    *time.Time
	LastSuccessAt *time.Time
	LastError     string
	// Target says where messages go, without the secret part: the email
	// address, the host of a webhook, the room of a Matrix channel.
	Target string
	// Verification is how the channel becomes usable: "code" (the owner
	// confirms a code sent to the address) or "test" (a test message must be
	// accepted by the channel).
	Verification string
	// Secret is set once, by CreateChannel, when it generated the signing
	// secret of a webhook. It is not readable later.
	Secret string
}

func target(kind string, c ChannelConfig) string {
	switch kind {
	case KindEmail:
		return c.To
	case KindMatrix:
		return c.RoomID
	default:
		if u, err := url.Parse(c.URL); err == nil {
			return u.Host
		}
	}
	return ""
}

func verification(kind string, owner *uuid.UUID) string {
	if kind == KindEmail && owner != nil {
		return "code"
	}
	return "test"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// CreateChannel validates and stores a channel. The channel is not used
// until it is verified: see Verify.
func (e *Engine) CreateChannel(ctx context.Context, in ChannelInput) (ChannelInfo, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 120 {
		return ChannelInfo{}, invalid("name must have 1 to 120 characters")
	}
	var generated string
	if in.Kind == KindWebhook && in.Config.Secret == "" {
		generated = randomHex(32)
		in.Config.Secret = generated
	}
	in.Config.Verify = nil
	cfg, err := e.checkConfig(in.Kind, in.Config, in.OwnerUserID == nil)
	if err != nil {
		return ChannelInfo{}, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: create channel: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: create channel: %w", err)
	}
	now := e.now()
	if _, err := e.pool.Exec(ctx, `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, true, $6, $6)`, id, in.OwnerUserID, name, in.Kind, e.sealer.Seal(raw), now); err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: create channel: %w", err)
	}
	return ChannelInfo{ID: id, OwnerUserID: in.OwnerUserID, Name: name, Kind: in.Kind, Enabled: true, Target: target(in.Kind, cfg),
		Verification: verification(in.Kind, in.OwnerUserID), Secret: generated}, nil
}

type channelRow struct {
	ChannelInfo
	cfg  ChannelConfig
	lang string
}

// querier is a pool, a connection or a transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (e *Engine) loadChannel(ctx context.Context, q querier, id uuid.UUID, forUpdate bool) (*channelRow, error) {
	sql := `SELECT c.id, c.owner_user_id, c.name, c.kind, c.config_enc, c.enabled, c.verified_at, c.last_success_at, c.last_error, coalesce(u.locale, '')
		FROM notification_channels c LEFT JOIN users u ON u.id = c.owner_user_id WHERE c.id = $1`
	if forUpdate {
		sql += ` FOR UPDATE OF c`
	}
	if q == nil {
		q = e.pool
	}
	row := q.QueryRow(ctx, sql, id)
	var c channelRow
	var sealed []byte
	var locale string
	if err := row.Scan(&c.ID, &c.OwnerUserID, &c.Name, &c.Kind, &sealed, &c.Enabled, &c.VerifiedAt, &c.LastSuccessAt, &c.LastError, &locale); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("notify: load channel: %w", err)
	}
	c.Verified = c.VerifiedAt != nil
	c.Verification = verification(c.Kind, c.OwnerUserID)
	c.lang = e.o.PlatformLocale
	if c.OwnerUserID != nil {
		c.lang = langOf(locale, "en")
	}
	plain, err := e.sealer.Open(sealed)
	if err != nil {
		return &c, fmt.Errorf("notify: channel %s: %w", id, err)
	}
	if err := json.Unmarshal(plain, &c.cfg); err != nil {
		return &c, fmt.Errorf("notify: channel %s: configuration is not readable", id)
	}
	c.Target = target(c.Kind, c.cfg)
	return &c, nil
}

// Channel returns a channel without its secrets.
func (e *Engine) Channel(ctx context.Context, id uuid.UUID) (ChannelInfo, error) {
	c, err := e.loadChannel(ctx, nil, id, false)
	if c == nil {
		return ChannelInfo{}, err
	}
	return c.ChannelInfo, err
}

// UpdateChannelConfig replaces the configuration of a channel. The channel
// must be verified again afterwards. An empty webhook secret keeps the
// current one.
func (e *Engine) UpdateChannelConfig(ctx context.Context, id uuid.UUID, cfg ChannelConfig) (ChannelInfo, error) {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: update channel: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := e.loadChannel(ctx, tx, id, true)
	if c == nil {
		return ChannelInfo{}, err
	}
	if c.Kind == KindWebhook && cfg.Secret == "" && err == nil {
		cfg.Secret = c.cfg.Secret
	}
	cfg.Verify = nil
	clean, err := e.checkConfig(c.Kind, cfg, c.OwnerUserID == nil)
	if err != nil {
		return ChannelInfo{}, err
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: update channel: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_channels SET config_enc = $2, verified_at = NULL, last_error = '', updated_at = $3 WHERE id = $1`,
		id, e.sealer.Seal(raw), e.now()); err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: update channel: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ChannelInfo{}, fmt.Errorf("notify: update channel: %w", err)
	}
	info := c.ChannelInfo
	info.Verified, info.VerifiedAt, info.LastError, info.Target = false, nil, "", target(c.Kind, clean)
	return info, nil
}

// Verify starts the verification of a channel and returns how it completes.
//
// "test": a test message was sent and accepted, the channel is verified now.
// "code": a code was sent to the address of an email channel that belongs to
// a user. The channel stays unused until ConfirmChannel is called with that
// code, so nobody can point notifications at a mailbox that is not theirs.
func (e *Engine) Verify(ctx context.Context, id uuid.UUID) (string, error) {
	c, err := e.loadChannel(ctx, nil, id, false)
	if err != nil {
		return "", err
	}
	if c.Verification == "code" {
		return "code", e.sendCode(ctx, id)
	}
	return "test", e.SendTest(ctx, id)
}

// SendTest sends a test message at once, without the queue. A channel that
// is verified by test becomes verified when the message is accepted.
func (e *Engine) SendTest(ctx context.Context, id uuid.UUID) error {
	c, err := e.loadChannel(ctx, nil, id, false)
	if err != nil {
		return err
	}
	if c.Verification == "code" && !c.Verified {
		return ErrNotVerified
	}
	msg := Message{Version: 1, Kind: kindTest, Audience: audienceOf(c.OwnerUserID), Lang: c.lang}
	now := e.now()
	testID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("notify: test: %w", err)
	}
	sendErr := e.send(ctx, c, testID, "test", msg, now)
	if sendErr != nil {
		text := scrub(sendErr.Error(), c.cfg.secrets())
		_, _ = e.pool.Exec(ctx, `UPDATE notification_channels SET last_error = $2, updated_at = $3 WHERE id = $1`, id, text, now)
		return fmt.Errorf("notify: test message: %s", text)
	}
	_, err = e.pool.Exec(ctx, `UPDATE notification_channels SET last_success_at = $2, last_error = '', updated_at = $2,
		verified_at = CASE WHEN $3 THEN coalesce(verified_at, $2) ELSE verified_at END WHERE id = $1`, id, now, c.Verification == "test")
	if err != nil {
		return fmt.Errorf("notify: test: %w", err)
	}
	return nil
}

func audienceOf(owner *uuid.UUID) string {
	if owner == nil {
		return AudiencePlatform
	}
	return AudienceOwner
}

func codeHash(channel uuid.UUID, code string) string {
	h := sha256.Sum256([]byte(channel.String() + ":" + code))
	return hex.EncodeToString(h[:])
}

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%08d", n.Int64()), nil
}

// sendCode mails a fresh confirmation code. It is limited to one message per
// minute and five per day and channel, so the function cannot be used to
// flood a mailbox.
func (e *Engine) sendCode(ctx context.Context, id uuid.UUID) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := e.loadChannel(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if c.Kind != KindEmail {
		return invalid("only email channels are confirmed by code")
	}
	now := e.now()
	v := c.cfg.Verify
	if v == nil {
		v = &verifyState{}
	}
	var recent []time.Time
	for _, t := range v.Sent {
		if t.After(now.Add(-24 * time.Hour)) {
			recent = append(recent, t)
		}
	}
	if len(recent) >= verifyMaxPerDay || (len(recent) > 0 && recent[len(recent)-1].After(now.Add(-verifyMinInterval))) {
		return ErrTooManyRequests
	}
	code, err := newCode()
	if err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	c.cfg.Verify = &verifyState{CodeHash: codeHash(id, code), Expires: now.Add(verifyValidity), Sent: append(recent, now)}
	raw, err := json.Marshal(c.cfg)
	if err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_channels SET config_enc = $2, updated_at = $3 WHERE id = $1`, id, e.sealer.Seal(raw), now); err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	// The attempt counts even if the mail server refuses the message.
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	link := ""
	if e.o.VerifyURL != "" {
		link = fmt.Sprintf(e.o.VerifyURL, url.QueryEscape(id.String()), url.QueryEscape(code))
	}
	mid, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("notify: verify: %w", err)
	}
	if err := e.sendMail(ctx, c.cfg.To, mid, renderVerification(e.o, c.lang, code, link), now); err != nil {
		return fmt.Errorf("notify: verification message: %s", scrub(err.Error(), nil))
	}
	return nil
}

// ConfirmChannel completes the verification of an email channel. After five
// wrong codes a new code must be requested.
func (e *Engine) ConfirmChannel(ctx context.Context, id uuid.UUID, code string) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("notify: confirm: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := e.loadChannel(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if c.Verified {
		return nil
	}
	now := e.now()
	v := c.cfg.Verify
	if v == nil || v.CodeHash == "" || now.After(v.Expires) || v.Attempts >= verifyMaxAttempts {
		return ErrVerification
	}
	ok := subtle.ConstantTimeCompare([]byte(codeHash(id, strings.TrimSpace(code))), []byte(v.CodeHash)) == 1
	if ok {
		c.cfg.Verify = nil
	} else {
		v.Attempts++
	}
	raw, err := json.Marshal(c.cfg)
	if err != nil {
		return fmt.Errorf("notify: confirm: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_channels SET config_enc = $2, updated_at = $3,
		verified_at = CASE WHEN $4 THEN $3 ELSE verified_at END WHERE id = $1`, id, e.sealer.Seal(raw), now, ok); err != nil {
		return fmt.Errorf("notify: confirm: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("notify: confirm: %w", err)
	}
	if !ok {
		return ErrVerification
	}
	return nil
}
