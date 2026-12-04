package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// StatusPages polls the public status API or feed of every provider whose
// status_api_kind names a supported format and mirrors their incidents into
// external_status_events. The other formats are in statusformats.go; this
// file holds Atlassian Statuspage (statuspage_io).
//
// Statuspage, per provider and run: one conditional request for
// /api/v2/incidents/unresolved.json. Only when an incident that was open is
// no longer listed, one more request for /api/v2/incidents.json fetches its
// final state. Scheduled maintenances are ignored. The text of incident
// updates is not stored: it belongs to the page owner. Title, status, impact,
// times and the link are.
//
// The URLs come from the providers table, so every request goes through the
// address guard (https only, public addresses only).
type StatusPages struct{}

func (StatusPages) ID() string { return "status_pages" }

func (StatusPages) Describe() SourceInfo {
	return SourceInfo{
		Name:               "Provider status pages (official status APIs and feeds)",
		Kind:               "status",
		URL:                "https://support.atlassian.com/statuspage/docs/what-are-the-different-apis-under-statuspage/",
		License:            "No license statement. Incident content belongs to each page owner",
		LicenseURL:         "https://support.atlassian.com/statuspage/docs/what-are-the-different-apis-under-statuspage/",
		Attribution:        "Status information from the official status page of each provider, linked per incident",
		CommercialUse:      CommercialUnknown,
		DefaultInterval:    5 * time.Minute,
		DefaultEnabled:     true,
		DefaultReason:      "No credentials. Only the public status API or feed configured on a provider is polled, one conditional request per page and run.",
		Implemented:        true,
		MinRequestInterval: time.Second,
	}
}

type statusPagesConfig struct {
	// MaxProviders bounds one run. Default 100.
	MaxProviders int `json:"max_providers"`
	// MaxAgeDays: feed items (RSS, Atom, AWS) older than this are ignored. Default 14.
	MaxAgeDays int `json:"max_age_days"`
	// FeedVanishMinutes: an open incident of a generic RSS or Atom feed that
	// is no longer listed is closed after this many minutes. Default 60.
	FeedVanishMinutes int `json:"feed_vanish_minutes"`
}

type statuspageIncident struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	Impact     string  `json:"impact"`
	Shortlink  string  `json:"shortlink"`
	CreatedAt  *string `json:"created_at"`
	UpdatedAt  *string `json:"updated_at"`
	StartedAt  *string `json:"started_at"`
	ResolvedAt *string `json:"resolved_at"`
	Updates    []struct {
		ID string `json:"id"`
	} `json:"incident_updates"`
	Components []struct {
		Name string `json:"name"`
	} `json:"components"`
}

type statuspageIncidents struct {
	Page struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"page"`
	Incidents []statuspageIncident `json:"incidents"`
}

// StatuspageBase turns a configured status URL into the base of the page:
// "https://www.githubstatus.com/api/v2/summary.json" and
// "https://www.githubstatus.com/" both give "https://www.githubstatus.com".
func StatuspageBase(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("discovery: status url %q is not an http(s) url", raw)
	}
	p := u.Path
	if i := strings.Index(p, "/api/v2"); i >= 0 {
		p = p[:i]
	}
	if strings.HasSuffix(p, "/api") {
		p = strings.TrimSuffix(p, "/api")
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(p, "/"), nil
}

func parseTime(s *string) *time.Time {
	if s == nil || *s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

type statusProvider struct {
	id   uuid.UUID
	slug string
	url  string
	kind string
}

func (s *Store) statusProviders(ctx context.Context, kinds []string, limit int) ([]statusProvider, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, slug::text, CASE WHEN status_api_url <> '' THEN status_api_url ELSE status_page_url END, status_api_kind
		FROM providers WHERE status_api_kind = ANY($1) AND (status_api_url <> '' OR status_page_url <> '') ORDER BY slug LIMIT $2`, kinds, limit)
	if err != nil {
		return nil, fmt.Errorf("discovery: status providers: %w", err)
	}
	defer rows.Close()
	var out []statusProvider
	for rows.Next() {
		var p statusProvider
		if err := rows.Scan(&p.id, &p.slug, &p.url, &p.kind); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) upsertStatusEvent(ctx context.Context, providerID uuid.UUID, inc statuspageIncident, page string, now time.Time) (created, updated bool, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return false, false, err
	}
	started := parseTime(inc.StartedAt)
	if started == nil {
		started = parseTime(inc.CreatedAt)
	}
	upd := parseTime(inc.UpdatedAt)
	if upd == nil {
		upd = &now
	}
	components := make([]string, 0, len(inc.Components))
	for _, c := range inc.Components {
		components = append(components, CleanText(c.Name, 120))
	}
	raw, _ := json.Marshal(map[string]any{"page": page, "components": components, "updates": len(inc.Updates), "created_at": inc.CreatedAt})
	link := NormalizeWebsite(inc.Shortlink)
	var inserted bool
	err = s.pool.QueryRow(ctx, `INSERT INTO external_status_events AS e
		(id, provider_id, external_id, title, status, impact, url, started_at, resolved_at, updated_at, raw)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb)
		ON CONFLICT (provider_id, external_id) DO UPDATE SET title=EXCLUDED.title, status=EXCLUDED.status, impact=EXCLUDED.impact,
			url=EXCLUDED.url, started_at=EXCLUDED.started_at, resolved_at=EXCLUDED.resolved_at, updated_at=EXCLUDED.updated_at, raw=EXCLUDED.raw
		WHERE (e.title, e.status, e.impact, e.url, e.started_at, e.resolved_at, e.raw)
		   IS DISTINCT FROM (EXCLUDED.title, EXCLUDED.status, EXCLUDED.impact, EXCLUDED.url, EXCLUDED.started_at, EXCLUDED.resolved_at, EXCLUDED.raw)
		RETURNING (xmax = 0)`,
		id, providerID, inc.ID, CleanText(inc.Name, 300), CleanText(inc.Status, 40), CleanText(inc.Impact, 40), link,
		started, parseTime(inc.ResolvedAt), *upd, string(raw)).Scan(&inserted)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil // unchanged
		}
		return false, false, fmt.Errorf("discovery: upsert status event: %w", err)
	}
	return inserted, !inserted, nil
}

func (s *Store) openStatusEvents(ctx context.Context, providerID uuid.UUID) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT external_id FROM external_status_events WHERE provider_id = $1 AND resolved_at IS NULL`, providerID)
	if err != nil {
		return nil, fmt.Errorf("discovery: open status events: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// openFeedEvent is an open event of a provider with what the feed flow needs.
type openFeedEvent struct {
	id           string
	thread       string
	startedAt    *time.Time
	missingSince *time.Time
}

func (s *Store) openFeedEvents(ctx context.Context, providerID uuid.UUID) ([]openFeedEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT external_id, coalesce(raw->>'thread', ''),
			CASE WHEN raw ? 'started_inferred' THEN NULL ELSE started_at END,
			CASE WHEN jsonb_typeof(raw->'missing_since') = 'string' THEN (raw->>'missing_since')::timestamptz END
		FROM external_status_events WHERE provider_id = $1 AND resolved_at IS NULL ORDER BY started_at, external_id`, providerID)
	if err != nil {
		return nil, fmt.Errorf("discovery: open status events: %w", err)
	}
	defer rows.Close()
	var out []openFeedEvent
	for rows.Next() {
		var e openFeedEvent
		if err := rows.Scan(&e.id, &e.thread, &e.startedAt, &e.missingSince); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// markMissing notes when an open event of a feed was first missed.
func (s *Store) markMissing(ctx context.Context, providerID uuid.UUID, externalID string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE external_status_events SET raw = raw || jsonb_build_object('missing_since', $3::timestamptz)
		WHERE provider_id = $1 AND external_id = $2 AND resolved_at IS NULL AND NOT raw ? 'missing_since'`, providerID, externalID, now)
	if err != nil {
		return fmt.Errorf("discovery: mark status event missing: %w", err)
	}
	return nil
}

// resolveInferred closes an event that vanished from the page without a
// final record. The time is the time of observation, and raw says so.
func (s *Store) resolveInferred(ctx context.Context, providerID uuid.UUID, externalID string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE external_status_events SET status = 'resolved', resolved_at = $3, updated_at = $3,
		raw = raw || '{"resolved_inferred": true}'::jsonb WHERE provider_id = $1 AND external_id = $2 AND resolved_at IS NULL`,
		providerID, externalID, now)
	if err != nil {
		return fmt.Errorf("discovery: resolve status event: %w", err)
	}
	return nil
}

func (c StatusPages) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	var stats SyncStats
	cfg := statusPagesConfig{MaxProviders: 100}
	if err := sc.DecodeConfig(&cfg); err != nil {
		return stats, err
	}
	if cfg.MaxProviders < 1 || cfg.MaxProviders > 1000 {
		cfg.MaxProviders = 100
	}
	if cfg.MaxAgeDays < 1 {
		cfg.MaxAgeDays = 14
	}
	if cfg.FeedVanishMinutes < 1 {
		cfg.FeedVanishMinutes = 60
	}
	kinds := []string{KindStatuspage}
	for k := range statusFormats {
		kinds = append(kinds, k)
	}
	providers, err := sc.Store.statusProviders(ctx, kinds, cfg.MaxProviders)
	if err != nil {
		return stats, err
	}
	stats.Detail("providers", len(providers))
	failed, unchanged := 0, 0
	perKind := map[string]int{}
	for _, p := range providers {
		perKind[p.kind]++
		var same bool
		var err error
		if f, ok := statusFormats[p.kind]; ok {
			same, err = c.syncFormat(ctx, sc, &stats, p, f, time.Duration(cfg.MaxAgeDays)*24*time.Hour,
				time.Duration(cfg.FeedVanishMinutes)*time.Minute)
		} else {
			same, err = c.syncProvider(ctx, sc, &stats, p)
		}
		if err != nil {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			failed++
			stats.Warn("%s: %v", p.slug, err)
		}
		if same {
			unchanged++
		}
	}
	stats.Detail("providers_not_modified", unchanged)
	stats.Detail("providers_by_format", perKind)
	if failed > 0 && failed == len(providers) {
		return stats, fmt.Errorf("discovery: status pages: every provider failed: %s", stats.Warnings[0])
	}
	return stats, nil
}

func (StatusPages) syncProvider(ctx context.Context, sc *SyncContext, stats *SyncStats, p statusProvider) (unchanged bool, err error) {
	base, err := StatuspageBase(p.url)
	if err != nil {
		return false, err
	}
	var open statuspageIncidents
	resp, err := sc.HTTP.GetJSON(ctx, Request{URL: base + "/api/v2/incidents/unresolved.json", MaxBytes: 4 << 20}, &open)
	if err != nil {
		return false, err
	}
	if resp.Unchanged {
		return true, nil
	}
	now := sc.Now().UTC()
	listed := map[string]bool{}
	for _, inc := range open.Incidents {
		if inc.ID == "" || strings.TrimSpace(inc.Name) == "" {
			stats.Warn("%s: incident without id or name skipped", p.slug)
			continue
		}
		listed[inc.ID] = true
		created, updated, err := sc.Store.upsertStatusEvent(ctx, p.id, inc, open.Page.Name, now)
		if err != nil {
			return false, err
		}
		stats.add(UpsertResult{Created: created, Updated: updated})
	}
	// Events that were open and are no longer listed have ended.
	known, err := sc.Store.openStatusEvents(ctx, p.id)
	if err != nil {
		return false, err
	}
	var gone []string
	for _, id := range known {
		if !listed[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		var recent statuspageIncidents
		final := map[string]statuspageIncident{}
		if _, err := sc.HTTP.GetJSON(ctx, Request{URL: base + "/api/v2/incidents.json", MaxBytes: 16 << 20, NoCache: true}, &recent); err != nil {
			stats.Warn("%s: final state of %d ended incidents not available: %v", p.slug, len(gone), err)
		}
		for _, inc := range recent.Incidents {
			final[inc.ID] = inc
		}
		for _, id := range gone {
			if inc, ok := final[id]; ok && inc.ResolvedAt != nil {
				_, updated, err := sc.Store.upsertStatusEvent(ctx, p.id, inc, recent.Page.Name, now)
				if err != nil {
					return false, err
				}
				if updated {
					stats.Updated++
				}
				continue
			}
			if err := sc.Store.resolveInferred(ctx, p.id, id, now); err != nil {
				return false, err
			}
			stats.Updated++
		}
	}
	return false, resp.Commit()
}
