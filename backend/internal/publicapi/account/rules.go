package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const (
	maxRulesPerUser    = 50
	minCooldownSec     = 60
	maxCooldownSec     = 86400
	defaultCooldownSec = 900
	maxFilterASNs      = 100
	maxFilterProviders = 100
	maxFilterCountries = 250
)

// Vocabulary of a rule. RuleEvents are the two events named by the schema of
// notification_rules.filter; severities and categories are Severity and
// IncidentCategory of the contract.
var (
	RuleEvents     = []string{"incident.created", "incident.resolved"}
	RuleDigests    = []string{"immediate", "hourly", "daily"}
	RuleSeverities = []string{"informational", "minor", "moderate", "major", "critical"}
	RuleCategories = []string{
		"global_internet_outage", "regional_internet_outage", "isp_outage", "cloud_region_outage",
		"datacenter_connectivity", "dns_resolver_outage", "authoritative_dns_issue", "cdn_degradation",
		"routing_anomaly", "ipv6_connectivity", "ipv4_connectivity", "tls_infrastructure", "service_outage",
		"elevated_latency", "packet_loss", "potential_bgp_hijack", "measurement_infrastructure"}
)

// RuleFilter selects the events a rule reports. An empty list does not
// restrict; min_severity null means every severity.
type RuleFilter struct {
	Events      []string `json:"events"`
	MinSeverity *string  `json:"min_severity"`
	Categories  []string `json:"categories"`
	// Countries are ISO 3166-1 alpha-2 codes, ASNs AS numbers, Providers
	// provider slugs.
	Countries []string `json:"countries"`
	ASNs      []int64  `json:"asns"`
	Providers []string `json:"providers"`
}

// Rule is a notification rule as its owner sees it.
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

// CreateRuleRequest is the body of POST /me/notifications/rules.
type CreateRuleRequest struct {
	// ChannelID must be one of the caller's own channels.
	ChannelID string `json:"channel_id"`
	Name      string `json:"name"`
	// Enabled defaults to true, CooldownSec to 900 (60 to 86400), Digest to
	// immediate (immediate, hourly, daily).
	Enabled *bool `json:"enabled"`
	// Filter with a key outside RuleFilter is refused.
	Filter      *RuleFilter `json:"filter"`
	CooldownSec *int        `json:"cooldown_sec"`
	Digest      *string     `json:"digest"`
}

// UpdateRuleRequest is the body of PATCH /me/notifications/rules/{id}. Absent
// fields stay as they are; a filter replaces the stored one as a whole.
type UpdateRuleRequest struct {
	ChannelID   *string     `json:"channel_id"`
	Name        *string     `json:"name"`
	Enabled     *bool       `json:"enabled"`
	Filter      *RuleFilter `json:"filter"`
	CooldownSec *int        `json:"cooldown_sec"`
	Digest      *string     `json:"digest"`
}

func (a *API) mountRules(me *httpx.Router) {
	me.Get("/me/notifications/rules", a.listRules, httpx.Doc{Summary: "List own notification rules", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: []Rule{}})
	me.Post("/me/notifications/rules", a.createRule, httpx.Doc{Summary: "Create a notification rule on an own channel", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: CreateRuleRequest{}, Response: Rule{}, Status: http.StatusCreated})
	me.Patch("/me/notifications/rules/{id}", a.updateRule, httpx.Doc{Summary: "Change an own notification rule", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: UpdateRuleRequest{}, Response: Rule{}})
	me.Delete("/me/notifications/rules/{id}", a.deleteRule, httpx.Doc{Summary: "Delete an own notification rule", Tag: tagAccount,
		Auth: httpx.AuthUser, Status: http.StatusNoContent})
}

var providerSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func subset(field string, values, allowed []string) ([]string, *contract.ProblemField) {
	out := dedupe(values)
	for _, v := range out {
		if !slices.Contains(allowed, v) {
			f := httpx.Field(field, "must be a subset of: "+strings.Join(allowed, ", "))
			return nil, &f
		}
	}
	return out, nil
}

// parseFilter decodes and normalizes a filter. Unknown keys are refused: a
// misspelled key would otherwise give a rule that silently matches more than
// its owner meant.
func parseFilter(raw json.RawMessage) (RuleFilter, []contract.ProblemField) {
	f := RuleFilter{}
	var problems []contract.ProblemField
	add := func(p *contract.ProblemField) {
		if p != nil {
			problems = append(problems, *p)
		}
	}
	if b := bytes.TrimSpace(raw); len(b) > 0 && !bytes.Equal(b, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			msg := "must be an object with the keys events, min_severity, categories, countries, asns, providers"
			if detail, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
				msg = "unknown key " + detail + "; allowed: events, min_severity, categories, countries, asns, providers"
			}
			return RuleFilter{}, []contract.ProblemField{httpx.Field("filter", msg)}
		}
	}
	var p *contract.ProblemField
	f.Events, p = subset("filter.events", f.Events, RuleEvents)
	add(p)
	f.Categories, p = subset("filter.categories", f.Categories, RuleCategories)
	add(p)
	if f.MinSeverity != nil && *f.MinSeverity == "" {
		f.MinSeverity = nil
	}
	if f.MinSeverity != nil && !slices.Contains(RuleSeverities, *f.MinSeverity) {
		problems = append(problems, httpx.Field("filter.min_severity", "must be one of: "+strings.Join(RuleSeverities, ", ")))
	}

	countries := make([]string, 0, len(f.Countries))
	for _, c := range f.Countries {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
			problems = append(problems, httpx.Field("filter.countries", "must be ISO 3166-1 alpha-2 codes"))
			break
		}
		countries = append(countries, c)
	}
	if f.Countries = dedupe(countries); len(f.Countries) > maxFilterCountries {
		problems = append(problems, httpx.Field("filter.countries", fmt.Sprintf("at most %d entries", maxFilterCountries)))
	}

	asns := make([]int64, 0, len(f.ASNs))
	for _, n := range f.ASNs {
		if n < 1 || n > 4294967295 {
			problems = append(problems, httpx.Field("filter.asns", "must be AS numbers between 1 and 4294967295"))
			break
		}
		if !slices.Contains(asns, n) {
			asns = append(asns, n)
		}
	}
	if f.ASNs = asns; len(asns) > maxFilterASNs {
		problems = append(problems, httpx.Field("filter.asns", fmt.Sprintf("at most %d entries", maxFilterASNs)))
	}

	providers := make([]string, 0, len(f.Providers))
	for _, s := range f.Providers {
		s = strings.ToLower(strings.TrimSpace(s))
		if !providerSlug.MatchString(s) {
			problems = append(problems, httpx.Field("filter.providers", "must be provider slugs"))
			break
		}
		providers = append(providers, s)
	}
	if f.Providers = dedupe(providers); len(f.Providers) > maxFilterProviders {
		problems = append(problems, httpx.Field("filter.providers", fmt.Sprintf("at most %d entries", maxFilterProviders)))
	}
	return f, problems
}

func checkCooldown(v int) *contract.ProblemField {
	if v < minCooldownSec || v > maxCooldownSec {
		f := httpx.Field("cooldown_sec", fmt.Sprintf("must be between %d and %d", minCooldownSec, maxCooldownSec))
		return &f
	}
	return nil
}

func checkDigest(v string) *contract.ProblemField {
	if !slices.Contains(RuleDigests, v) {
		f := httpx.Field("digest", "must be one of: "+strings.Join(RuleDigests, ", "))
		return &f
	}
	return nil
}

var errForeignChannel = httpx.Validation("The rule needs one of your own notification channels.",
	httpx.Field("channel_id", "is not one of your notification channels"))

const ruleColumns = `id, channel_id, name, enabled, filter, cooldown_sec, digest, created_at, updated_at`

func scanRule(row pgx.Row) (Rule, error) {
	var (
		r         Rule
		id, chID  uuid.UUID
		rawFilter []byte
	)
	if err := row.Scan(&id, &chID, &r.Name, &r.Enabled, &rawFilter, &r.CooldownSec, &r.Digest, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return r, err
	}
	r.ID, r.ChannelID = id.String(), chID.String()
	// A filter this API did not write is shown as far as it fits the type.
	_ = json.Unmarshal(rawFilter, &r.Filter)
	return r, nil
}

func rulesOf(ctx context.Context, q auth.Querier, userID uuid.UUID) ([]Rule, error) {
	rows, err := q.Query(ctx, `SELECT `+ruleColumns+` FROM notification_rules
		WHERE owner_user_id = $1 ORDER BY created_at, id LIMIT $2`, userID, maxRulesPerUser)
	if err != nil {
		return nil, fmt.Errorf("account: list rules: %w", err)
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, fmt.Errorf("account: scan rule: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func ruleAudit(r Rule) map[string]any {
	return map[string]any{"name": r.Name, "channel_id": r.ChannelID, "enabled": r.Enabled, "filter": r.Filter,
		"cooldown_sec": r.CooldownSec, "digest": r.Digest}
}

func (a *API) listRules(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	rules, err := rulesOf(r.Context(), a.d.Pool, auth.MustIdentity(r).UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, rules, a.meta())
}

func (a *API) createRule(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	// The outer Filter shadows the documented one, to see the raw keys.
	var in struct {
		CreateRuleRequest
		Filter json.RawMessage `json:"filter"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	name, nameProblem := cleanName("name", in.Name)
	filter, problems := parseFilter(in.Filter)
	cooldown, digest := defaultCooldownSec, RuleDigests[0]
	if in.CooldownSec != nil {
		cooldown = *in.CooldownSec
	}
	if in.Digest != nil {
		digest = *in.Digest
	}
	channelID, chErr := uuid.Parse(in.ChannelID)
	var chProblem error
	if chErr != nil {
		chProblem = errForeignChannel
	}
	if err := joinProblems("The rule is not valid.", nameProblem, chProblem, problems,
		checkCooldown(cooldown), checkDigest(digest)); err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	rawFilter, err := json.Marshal(filter)
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	ruleID, err := newID()
	if err != nil {
		return err
	}
	var out Rule
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := lockUser(ctx, tx, id.UserID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notification_rules WHERE owner_user_id = $1`, id.UserID).Scan(&n); err != nil {
			return fmt.Errorf("account: count rules: %w", err)
		}
		if n >= maxRulesPerUser {
			return httpx.Conflict(fmt.Sprintf("An account can have at most %d notification rules. Delete one first.", maxRulesPerUser))
		}
		// The channel must belong to the caller: the row is only inserted from
		// a channel that matches both the ID and the owner.
		out, err = scanRule(tx.QueryRow(ctx, `INSERT INTO notification_rules (id, owner_user_id, channel_id, name, enabled, filter, cooldown_sec, digest, created_at, updated_at)
			SELECT $1::uuid, $2::uuid, c.id, $4::text, $5::boolean, $6::jsonb, $7::integer, $8::text, $9::timestamptz, $9::timestamptz
			FROM notification_channels c WHERE c.id = $3 AND c.owner_user_id = $2
			RETURNING `+ruleColumns, ruleID, id.UserID, channelID, name, enabled, rawFilter, cooldown, digest, a.d.Clock()))
		if errors.Is(err, pgx.ErrNoRows) {
			return errForeignChannel
		}
		if err != nil {
			return fmt.Errorf("account: create rule: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "notification_rule.create", "notification_rule", out.ID, ruleAudit(out))
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.meta())
}

func (a *API) updateRule(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	ruleID, err := pathID(r, "Notification rule")
	if err != nil {
		return err
	}
	var in struct {
		UpdateRuleRequest
		Filter json.RawMessage `json:"filter"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	hasFilter := len(bytes.TrimSpace(in.Filter)) > 0 && !bytes.Equal(bytes.TrimSpace(in.Filter), []byte("null"))
	if in.ChannelID == nil && in.Name == nil && in.Enabled == nil && !hasFilter && in.CooldownSec == nil && in.Digest == nil {
		return httpx.Validation("The request changes nothing. Send channel_id, name, enabled, filter, cooldown_sec or digest.")
	}
	var parts []any
	if in.Name != nil {
		name, p := cleanName("name", *in.Name)
		in.Name = &name
		parts = append(parts, p)
	}
	var channelID *uuid.UUID
	if in.ChannelID != nil {
		id, err := uuid.Parse(*in.ChannelID)
		if err != nil {
			parts = append(parts, errForeignChannel)
		}
		channelID = &id
	}
	var rawFilter []byte
	if hasFilter {
		filter, problems := parseFilter(in.Filter)
		parts = append(parts, problems)
		if rawFilter, err = json.Marshal(filter); err != nil {
			return err
		}
	}
	if in.CooldownSec != nil {
		parts = append(parts, checkCooldown(*in.CooldownSec))
	}
	if in.Digest != nil {
		parts = append(parts, checkDigest(*in.Digest))
	}
	if err := joinProblems("The rule is not valid.", parts...); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	var out Rule
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		before, err := scanRule(tx.QueryRow(ctx, `SELECT `+ruleColumns+` FROM notification_rules
			WHERE id = $1 AND owner_user_id = $2 FOR UPDATE`, ruleID, id.UserID))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Notification rule")
		}
		if err != nil {
			return fmt.Errorf("account: load rule: %w", err)
		}
		// The rule exists and is the caller's, so no row here means the new
		// channel is not.
		out, err = scanRule(tx.QueryRow(ctx, `UPDATE notification_rules SET
				channel_id = COALESCE($3, channel_id), name = COALESCE($4, name), enabled = COALESCE($5, enabled),
				filter = COALESCE($6, filter), cooldown_sec = COALESCE($7, cooldown_sec), digest = COALESCE($8, digest),
				updated_at = $9
			WHERE id = $1 AND owner_user_id = $2
			  AND ($3::uuid IS NULL OR EXISTS (SELECT 1 FROM notification_channels c WHERE c.id = $3 AND c.owner_user_id = $2))
			RETURNING `+ruleColumns,
			ruleID, id.UserID, channelID, in.Name, in.Enabled, rawFilter, in.CooldownSec, in.Digest, a.d.Clock()))
		if errors.Is(err, pgx.ErrNoRows) {
			return errForeignChannel
		}
		if err != nil {
			return fmt.Errorf("account: update rule: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "notification_rule.update", "notification_rule", out.ID,
			auth.Diff(ruleAudit(before), ruleAudit(out)))
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.meta())
}

func (a *API) deleteRule(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(); err != nil {
		return err
	}
	ruleID, err := pathID(r, "Notification rule")
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		gone, err := scanRule(tx.QueryRow(ctx, `DELETE FROM notification_rules WHERE id = $1 AND owner_user_id = $2 RETURNING `+ruleColumns,
			ruleID, id.UserID))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Notification rule")
		}
		if err != nil {
			return fmt.Errorf("account: delete rule: %w", err)
		}
		return auth.AuditRequest(ctx, tx, r, "notification_rule.delete", "notification_rule", gone.ID,
			map[string]any{"name": gone.Name, "channel_id": gone.ChannelID})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
