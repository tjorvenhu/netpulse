package manage

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagNotifications = "Notifications"

// Channel is a platform notification channel (owner_user_id IS NULL). The
// configuration holds secrets and is never returned: ConfigSummary shows
// enough to recognize the channel.
type Channel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	ConfigSummary string `json:"config_summary"`
	// ConfigReadable is false when the stored configuration cannot be
	// decrypted with the current secret key. The channel must be configured
	// again.
	ConfigReadable bool           `json:"config_readable"`
	Enabled        bool           `json:"enabled"`
	VerifiedAt     *contract.Time `json:"verified_at"`
	LastSuccessAt  *contract.Time `json:"last_success_at"`
	LastError      string         `json:"last_error"`
	CreatedAt      contract.Time  `json:"created_at"`
	UpdatedAt      contract.Time  `json:"updated_at"`
}

// ChannelCreate is the body of POST /notifications/channels.
type ChannelCreate struct {
	Name    string             `json:"name"`
	Kind    string             `json:"kind"`
	Config  auth.ChannelConfig `json:"config"`
	Enabled *bool              `json:"enabled"`
}

// ChannelPatch is the body of PATCH /notifications/channels/{id}. A config
// replaces the stored one as a whole and clears verified_at.
type ChannelPatch struct {
	Name    *string             `json:"name"`
	Config  *auth.ChannelConfig `json:"config"`
	Enabled *bool               `json:"enabled"`
}

// RuleFilter selects the events a rule forwards. Empty lists do not filter.
type RuleFilter struct {
	Events      []string `json:"events"`
	MinSeverity string   `json:"min_severity,omitempty"`
	Categories  []string `json:"categories"`
	Countries   []string `json:"countries"`
	ASNs        []int64  `json:"asns"`
	Providers   []string `json:"providers"`
}

// Rule is a platform notification rule.
type Rule struct {
	ID          string        `json:"id"`
	ChannelID   string        `json:"channel_id"`
	Name        string        `json:"name"`
	Enabled     bool          `json:"enabled"`
	Filter      RuleFilter    `json:"filter"`
	CooldownSec int           `json:"cooldown_sec"`
	Digest      string        `json:"digest"`
	CreatedAt   contract.Time `json:"created_at"`
	UpdatedAt   contract.Time `json:"updated_at"`
}

// RuleCreate is the body of POST /notifications/rules.
type RuleCreate struct {
	ChannelID   string          `json:"channel_id"`
	Name        string          `json:"name"`
	Enabled     *bool           `json:"enabled"`
	Filter      json.RawMessage `json:"filter"`
	CooldownSec *int            `json:"cooldown_sec"`
	Digest      string          `json:"digest"`
}

// RulePatch is the body of PATCH /notifications/rules/{id}.
type RulePatch struct {
	ChannelID   *string         `json:"channel_id"`
	Name        *string         `json:"name"`
	Enabled     *bool           `json:"enabled"`
	Filter      json.RawMessage `json:"filter"`
	CooldownSec *int            `json:"cooldown_sec"`
	Digest      *string         `json:"digest"`
}

// Delivery is one attempt to deliver a notification. The payload is not
// shown: it is the rendered message for the channel.
type Delivery struct {
	ID            string         `json:"id"`
	RuleID        *string        `json:"rule_id"`
	ChannelID     string         `json:"channel_id"`
	EventType     string         `json:"event_type"`
	Subject       string         `json:"subject"`
	Status        string         `json:"status"`
	Attempts      int            `json:"attempts"`
	NextAttemptAt *contract.Time `json:"next_attempt_at"`
	Error         string         `json:"error"`
	CreatedAt     contract.Time  `json:"created_at"`
	SentAt        *contract.Time `json:"sent_at"`
}

const (
	maxPlatformChannels = 50
	maxPlatformRules    = 200
)

var (
	severities = []string{"informational", "minor", "moderate", "major", "critical"}
	categories = []string{"global_internet_outage", "regional_internet_outage", "isp_outage", "cloud_region_outage",
		"datacenter_connectivity", "dns_resolver_outage", "authoritative_dns_issue", "cdn_degradation", "routing_anomaly",
		"ipv6_connectivity", "ipv4_connectivity", "tls_infrastructure", "service_outage", "elevated_latency", "packet_loss",
		"potential_bgp_hijack", "measurement_infrastructure"}
	digests = []string{"immediate", "hourly", "daily"}
	// Event names are owned by the notifier ("incident.created"). The API
	// checks their form, not a list it cannot know.
	eventRegexp   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30}){1,2}$`)
	countryRegexp = regexp.MustCompile(`^[A-Z]{2}$`)
)

// parseFilter validates a rule filter. Unknown keys are refused, so a typo
// cannot silently create a rule that matches everything.
func parseFilter(raw json.RawMessage) (RuleFilter, error) {
	f := RuleFilter{}
	if len(bytes.TrimSpace(raw)) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return f, httpx.Validation("The filter is not valid.", httpx.Field("filter",
				"must be an object with the keys events, min_severity, categories, countries, asns, providers"))
		}
	}
	var fields []contract.ProblemField
	bad := func(field, msg string) { fields = append(fields, httpx.Field("filter."+field, msg)) }
	if len(f.Events) > 20 {
		bad("events", "accepts at most 20 values")
	}
	for _, e := range f.Events {
		if !eventRegexp.MatchString(e) {
			bad("events", "each value must look like incident.created")
			break
		}
	}
	if f.MinSeverity != "" && !slices.Contains(severities, f.MinSeverity) {
		bad("min_severity", "must be one of: "+strings.Join(severities, ", "))
	}
	if len(f.Categories) > len(categories) {
		bad("categories", "has too many values")
	}
	for _, c := range f.Categories {
		if !slices.Contains(categories, c) {
			bad("categories", "contains an unknown incident category")
			break
		}
	}
	if len(f.Countries) > 250 {
		bad("countries", "accepts at most 250 values")
	}
	for i, c := range f.Countries {
		f.Countries[i] = strings.ToUpper(c)
		if !countryRegexp.MatchString(f.Countries[i]) {
			bad("countries", "each value must be a two-letter country code")
			break
		}
	}
	if len(f.ASNs) > 200 {
		bad("asns", "accepts at most 200 values")
	}
	for _, n := range f.ASNs {
		if n < 1 || n > 4294967295 {
			bad("asns", "each value must be an AS number")
			break
		}
	}
	if len(f.Providers) > 100 {
		bad("providers", "accepts at most 100 values")
	}
	for _, p := range f.Providers {
		if p == "" || len(p) > 100 || hasControl(p) {
			bad("providers", "each value must have 1 to 100 characters")
			break
		}
	}
	if len(fields) > 0 {
		return f, httpx.Validation("The filter is not valid.", fields...)
	}
	return f, nil
}

func (a *API) mountNotifications(rt *httpx.Router) {
	read, write := auth.PermNotificationsRead, auth.PermNotificationsWrite
	route(rt, "GET", "/notifications/channels", read, a.listChannels, httpx.Doc{Summary: "List platform notification channels",
		Tag: tagNotifications, Response: []Channel{}})
	route(rt, "POST", "/notifications/channels", write, a.createChannel, httpx.Doc{Summary: "Create a platform notification channel",
		Tag: tagNotifications, Body: ChannelCreate{}, Response: Channel{}, Status: 201})
	route(rt, "PATCH", "/notifications/channels/{id}", write, a.patchChannel, httpx.Doc{Summary: "Change a platform notification channel",
		Tag: tagNotifications, Body: ChannelPatch{}, Response: Channel{}})
	route(rt, "DELETE", "/notifications/channels/{id}", write, a.deleteChannel, httpx.Doc{Summary: "Delete a platform notification channel and its rules",
		Tag: tagNotifications, Status: 204})
	route(rt, "GET", "/notifications/rules", read, a.listRules, httpx.Doc{Summary: "List platform notification rules",
		Tag: tagNotifications, Query: []string{"channel"}, Response: []Rule{}})
	route(rt, "POST", "/notifications/rules", write, a.createRule, httpx.Doc{Summary: "Create a platform notification rule",
		Tag: tagNotifications, Body: RuleCreate{}, Response: Rule{}, Status: 201})
	route(rt, "PATCH", "/notifications/rules/{id}", write, a.patchRule, httpx.Doc{Summary: "Change a platform notification rule",
		Tag: tagNotifications, Body: RulePatch{}, Response: Rule{}})
	route(rt, "DELETE", "/notifications/rules/{id}", write, a.deleteRule, httpx.Doc{Summary: "Delete a platform notification rule",
		Tag: tagNotifications, Status: 204})
	route(rt, "GET", "/notifications/deliveries", read, a.listDeliveries, httpx.Doc{Summary: "Recent deliveries of platform channels",
		Tag: tagNotifications, Query: []string{"channel", "status", "sort", "limit", "cursor"}, Sort: deliverySorts.Values(),
		SortDefault: deliverySorts.Default, Response: []Delivery{}})
}

var deliverySorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at": {Expr: "d.created_at", Kind: httpx.KeyTime},
		"sent_at":    {Expr: "d.sent_at", Kind: httpx.KeyTime, Nullable: true},
		"status":     {Expr: "d.status", Kind: httpx.KeyText},
		"event_type": {Expr: "d.event_type", Kind: httpx.KeyText},
		"subject":    {Expr: "d.subject", Kind: httpx.KeyText},
		"attempts":   {Expr: "d.attempts", Kind: httpx.KeyInt},
	},
	Default: "-created_at",
	ID:      "d.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) needBox() error {
	if a.box == nil {
		return httpx.Unavailable("The server secret key is not configured, so channel configurations cannot be stored.")
	}
	return nil
}

const channelCols = `id, name, kind, config_enc, enabled, verified_at, last_success_at, last_error, created_at, updated_at`

func (a *API) scanChannel(row pgx.Row) (Channel, error) {
	var c Channel
	var id uuid.UUID
	var enc []byte
	if err := row.Scan(&id, &c.Name, &c.Kind, &enc, &c.Enabled, &c.VerifiedAt, &c.LastSuccessAt, &c.LastError, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return c, err
	}
	c.ID = id.String()
	if a.box != nil {
		if cfg, err := auth.OpenChannelConfig(a.box, enc); err == nil {
			c.ConfigSummary, c.ConfigReadable = cfg.Summary(c.Kind), true
		}
	}
	return c, nil
}

func (a *API) listChannels(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	rows, err := pool.Query(r.Context(), `SELECT `+channelCols+` FROM notification_channels WHERE owner_user_id IS NULL ORDER BY name, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		c, err := a.scanChannel(rows)
		if err != nil {
			return err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) createChannel(w http.ResponseWriter, r *http.Request) error {
	if err := a.needBox(); err != nil {
		return err
	}
	var in ChannelCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	name, err := cleanText("name", in.Name, 1, 80)
	if err != nil {
		return err
	}
	cfg, err := auth.ValidateChannelConfig(in.Kind, in.Config)
	if err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	id := uuid.Must(uuid.NewV7())
	enc, err := auth.SealChannelConfig(a.box, cfg)
	if err != nil {
		return err
	}
	var out Channel
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// Serializes creates so the cap holds.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notification_channels.platform'))`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_channels WHERE owner_user_id IS NULL`).Scan(&n); err != nil {
			return err
		}
		if n >= maxPlatformChannels {
			return httpx.Conflict("The platform has the maximum number of notification channels.")
		}
		now := a.d.Clock()
		if out, err = a.scanChannel(tx.QueryRow(ctx, `INSERT INTO notification_channels (id, owner_user_id, name, kind, config_enc, enabled, created_at, updated_at)
			VALUES ($1, NULL, $2, $3, $4, $5, $6, $6) RETURNING `+channelCols, id, name, in.Kind, enc, enabled, now)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "notification_channel.create", "notification_channel", id.String(),
			map[string]any{"name": name, "kind": in.Kind, "enabled": enabled})
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchChannel(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Channel")
	if err != nil {
		return err
	}
	var in ChannelPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Config != nil {
		if err := a.needBox(); err != nil {
			return err
		}
	}
	var out Channel
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		var name, kind string
		var enabled bool
		err := tx.QueryRow(ctx, `SELECT name, kind, enabled FROM notification_channels WHERE id = $1 AND owner_user_id IS NULL FOR UPDATE`, id).
			Scan(&name, &kind, &enabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Channel")
		}
		if err != nil {
			return err
		}
		before := map[string]any{"name": name, "enabled": enabled}
		if in.Name != nil {
			if name, err = cleanText("name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		diff := auth.Diff(before, map[string]any{"name": name, "enabled": enabled})
		now := a.d.Clock()
		if in.Config != nil {
			var stored []byte
			if err := tx.QueryRow(ctx, `SELECT config_enc FROM notification_channels WHERE id = $1`, id).Scan(&stored); err != nil {
				return err
			}
			cfg, err := auth.ValidateChannelConfig(kind, auth.KeepChannelSecrets(a.box, stored, *in.Config))
			if err != nil {
				return err
			}
			enc, err := auth.SealChannelConfig(a.box, cfg)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE notification_channels SET config_enc = $2, verified_at = NULL WHERE id = $1`, id, enc); err != nil {
				return err
			}
			// The audit row records that the config changed, never its content.
			diff["config_replaced"] = true
		}
		if out, err = a.scanChannel(tx.QueryRow(ctx, `UPDATE notification_channels SET name = $2, enabled = $3, updated_at = $4
			WHERE id = $1 RETURNING `+channelCols, id, name, enabled, now)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "notification_channel.update", "notification_channel", id.String(), diff)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteChannel(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Channel")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var name, kind string
		err := tx.QueryRow(r.Context(), `DELETE FROM notification_channels WHERE id = $1 AND owner_user_id IS NULL RETURNING name, kind`, id).Scan(&name, &kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Channel")
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "notification_channel.delete", "notification_channel", id.String(),
			map[string]any{"name": name, "kind": kind})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

const ruleCols = `id, channel_id, name, enabled, filter, cooldown_sec, digest, created_at, updated_at`

func scanRule(row pgx.Row) (Rule, error) {
	var ru Rule
	var id, channel uuid.UUID
	var filter []byte
	if err := row.Scan(&id, &channel, &ru.Name, &ru.Enabled, &filter, &ru.CooldownSec, &ru.Digest, &ru.CreatedAt, &ru.UpdatedAt); err != nil {
		return ru, err
	}
	ru.ID, ru.ChannelID = id.String(), channel.String()
	// Rows written by other code may hold keys this type does not know: they
	// are dropped from the view, not from the row.
	_ = json.Unmarshal(filter, &ru.Filter)
	return ru, nil
}

func (ru Rule) audit() map[string]any {
	return map[string]any{"name": ru.Name, "channel_id": ru.ChannelID, "enabled": ru.Enabled, "filter": ru.Filter,
		"cooldown_sec": ru.CooldownSec, "digest": ru.Digest}
}

func (a *API) listRules(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	channel := q.UUID("channel")
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("owner_user_id IS NULL")
	if channel != nil {
		c.add("channel_id = ?", *channel)
	}
	rows, err := pool.Query(r.Context(), `SELECT `+ruleCols+` FROM notification_rules`+c.where()+` ORDER BY name, id`, c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		ru, err := scanRule(rows)
		if err != nil {
			return err
		}
		out = append(out, ru)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func checkCooldown(n int) error {
	if n < 60 || n > 86400 {
		return httpx.Validation("The cooldown is out of range.", httpx.Field("cooldown_sec", "must be between 60 and 86400"))
	}
	return nil
}

func checkDigest(d string) error {
	if !slices.Contains(digests, d) {
		return httpx.Validation("The digest mode is not valid.", httpx.Field("digest", "must be one of: "+strings.Join(digests, ", ")))
	}
	return nil
}

// platformChannel checks, in the transaction, that the channel exists and is
// a platform channel: a rule must not reach into a user's channel.
func platformChannel(r *http.Request, tx pgx.Tx, raw string) (uuid.UUID, error) {
	bad := httpx.Validation("The channel does not exist.", httpx.Field("channel_id", "must be the ID of a platform channel"))
	id, err := uuid.Parse(raw)
	if err != nil {
		return id, bad
	}
	var one int
	err = tx.QueryRow(r.Context(), `SELECT 1 FROM notification_channels WHERE id = $1 AND owner_user_id IS NULL FOR SHARE`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, bad
	}
	return id, err
}

func (a *API) createRule(w http.ResponseWriter, r *http.Request) error {
	var in RuleCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	name, err := cleanText("name", in.Name, 1, 80)
	if err != nil {
		return err
	}
	filter, err := parseFilter(in.Filter)
	if err != nil {
		return err
	}
	cooldown := 900
	if in.CooldownSec != nil {
		cooldown = *in.CooldownSec
	}
	if err := checkCooldown(cooldown); err != nil {
		return err
	}
	if in.Digest == "" {
		in.Digest = "immediate"
	}
	if err := checkDigest(in.Digest); err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	fb, err := json.Marshal(filter)
	if err != nil {
		return err
	}
	var out Rule
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notification_rules.platform'))`); err != nil {
			return err
		}
		channel, err := platformChannel(r, tx, in.ChannelID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_rules WHERE owner_user_id IS NULL`).Scan(&n); err != nil {
			return err
		}
		if n >= maxPlatformRules {
			return httpx.Conflict("The platform has the maximum number of notification rules.")
		}
		id := uuid.Must(uuid.NewV7())
		now := a.d.Clock()
		if out, err = scanRule(tx.QueryRow(ctx, `INSERT INTO notification_rules (id, owner_user_id, channel_id, name, enabled, filter, cooldown_sec, digest, created_at, updated_at)
			VALUES ($1, NULL, $2, $3, $4, $5, $6, $7, $8, $8) RETURNING `+ruleCols, id, channel, name, enabled, fb, cooldown, in.Digest, now)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "notification_rule.create", "notification_rule", id.String(), out.audit())
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchRule(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Rule")
	if err != nil {
		return err
	}
	var in RulePatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var out Rule
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		cur, err := scanRule(tx.QueryRow(ctx, `SELECT `+ruleCols+` FROM notification_rules WHERE id = $1 AND owner_user_id IS NULL FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Rule")
		}
		if err != nil {
			return err
		}
		next := cur
		if in.ChannelID != nil {
			channel, err := platformChannel(r, tx, *in.ChannelID)
			if err != nil {
				return err
			}
			next.ChannelID = channel.String()
		}
		if in.Name != nil {
			if next.Name, err = cleanText("name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		if in.Enabled != nil {
			next.Enabled = *in.Enabled
		}
		if len(in.Filter) > 0 {
			if next.Filter, err = parseFilter(in.Filter); err != nil {
				return err
			}
		}
		if in.CooldownSec != nil {
			if err := checkCooldown(*in.CooldownSec); err != nil {
				return err
			}
			next.CooldownSec = *in.CooldownSec
		}
		if in.Digest != nil {
			if err := checkDigest(*in.Digest); err != nil {
				return err
			}
			next.Digest = *in.Digest
		}
		fb, err := json.Marshal(next.Filter)
		if err != nil {
			return err
		}
		if out, err = scanRule(tx.QueryRow(ctx, `UPDATE notification_rules SET channel_id = $2, name = $3, enabled = $4, filter = $5,
			cooldown_sec = $6, digest = $7, updated_at = $8 WHERE id = $1 RETURNING `+ruleCols,
			id, next.ChannelID, next.Name, next.Enabled, fb, next.CooldownSec, next.Digest, a.d.Clock())); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "notification_rule.update", "notification_rule", id.String(), auth.Diff(cur.audit(), out.audit()))
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteRule(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Rule")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(r.Context(), `DELETE FROM notification_rules WHERE id = $1 AND owner_user_id IS NULL RETURNING name`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Rule")
		}
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "notification_rule.delete", "notification_rule", id.String(), map[string]any{"name": name})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) listDeliveries(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	channel := q.UUID("channel")
	statuses := q.Enums("status", "pending", "sent", "failed", "suppressed", "digested")
	k := q.Keyset(deliverySorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("ch.owner_user_id IS NULL")
	if channel != nil {
		c.add("d.channel_id = ?", *channel)
	}
	if len(statuses) > 0 {
		c.add("d.status = ANY(?)", statuses)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT d.id, d.rule_id, d.channel_id, d.event_type, d.subject, d.status, d.attempts,
		d.next_attempt_at, d.error, d.created_at, d.sent_at, `+k.Expr()+`
		FROM notification_deliveries d JOIN notification_channels ch ON ch.id = d.channel_id`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Delivery{}
	var keys []any
	for rows.Next() {
		var d Delivery
		var id, ch uuid.UUID
		var rule *uuid.UUID
		key := k.NewKey()
		if err := rows.Scan(&id, &rule, &ch, &d.EventType, &d.Subject, &d.Status, &d.Attempts, &d.NextAttemptAt, &d.Error, &d.CreatedAt, &d.SentAt, key); err != nil {
			return err
		}
		d.ID, d.ChannelID, d.RuleID = id.String(), ch.String(), uuidString(rule)
		out, keys = append(out, d), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
