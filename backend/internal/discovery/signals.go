package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ExternalSignal is one outage signal of an external observatory, a row of
// external_signals. It is evidence for correlation, never an anomaly or an
// incident by itself: the connectors only record what the source published.
type ExternalSignal struct {
	ExternalID string
	SignalType string // outage, traffic_anomaly
	ScopeType  string // country, region, asn, asn_region, origin, global, other
	ScopeCode  string
	ScopeName  string
	Country    string // ISO 3166-1 alpha-2, empty when unknown
	ASN        int64  // 0 when unknown
	Title      string
	Status     string
	Cause      string
	OutageType string
	Datasource string
	Score      *float64
	StartedAt  time.Time
	EndedAt    *time.Time // nil while ongoing
	URL        string
	// SourceRef is the request that returned the signal, without secrets.
	SourceRef string
	Raw       map[string]any
}

const (
	SignalOutage         = "outage"
	SignalTrafficAnomaly = "traffic_anomaly"
)

var signalScopes = map[string]bool{"country": true, "region": true, "asn": true, "asn_region": true, "origin": true, "global": true, "other": true}

// normalizeCountry returns an upper-case alpha-2 code or "".
func normalizeCountry(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	return s
}

// UpsertSignal writes one signal with the license and attribution of the
// source. An unchanged signal is not written again.
func (s *Store) UpsertSignal(ctx context.Context, sourceID string, info SourceInfo, sig ExternalSignal) (UpsertResult, error) {
	if sig.ExternalID == "" || sig.StartedAt.IsZero() || !signalScopes[sig.ScopeType] {
		return UpsertResult{}, fmt.Errorf("%w: signal without id, start or valid scope", ErrMalformedSource)
	}
	if sig.EndedAt != nil && sig.EndedAt.Before(sig.StartedAt) {
		e := sig.StartedAt
		sig.EndedAt = &e
	}
	id, err := uuid.NewV7()
	if err != nil {
		return UpsertResult{}, err
	}
	raw := sig.Raw
	if raw == nil {
		raw = map[string]any{}
	}
	rawJSON, err := json.Marshal(raw)
	if err != nil {
		return UpsertResult{}, fmt.Errorf("discovery: signal raw: %w", err)
	}
	var country *string
	if c := normalizeCountry(sig.Country); c != "" {
		country = &c
	}
	var asn *int64
	if sig.ASN > 0 && sig.ASN <= 4294967295 {
		asn = &sig.ASN
	}
	now := s.now().UTC()
	var inserted bool
	var rowID uuid.UUID
	err = s.pool.QueryRow(ctx, `INSERT INTO external_signals AS e
		(id, source_id, external_id, signal_type, scope_type, scope_code, scope_name, country, asn, title, status, cause,
		 outage_type, datasource, score, started_at, ended_at, url, license, attribution, source_ref, first_seen_at, updated_at, raw)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$22,$23::jsonb)
		ON CONFLICT (source_id, external_id) DO UPDATE SET signal_type=EXCLUDED.signal_type, scope_type=EXCLUDED.scope_type,
			scope_code=EXCLUDED.scope_code, scope_name=EXCLUDED.scope_name, country=EXCLUDED.country, asn=EXCLUDED.asn,
			title=EXCLUDED.title, status=EXCLUDED.status, cause=EXCLUDED.cause, outage_type=EXCLUDED.outage_type,
			datasource=EXCLUDED.datasource, score=EXCLUDED.score, started_at=EXCLUDED.started_at, ended_at=EXCLUDED.ended_at,
			url=EXCLUDED.url, license=EXCLUDED.license, attribution=EXCLUDED.attribution, source_ref=EXCLUDED.source_ref,
			updated_at=EXCLUDED.updated_at, raw=EXCLUDED.raw
		WHERE (e.signal_type, e.scope_type, e.scope_code, e.scope_name, e.country, e.asn, e.title, e.status, e.cause,
		       e.outage_type, e.datasource, e.score, e.started_at, e.ended_at, e.url, e.license, e.attribution, e.raw)
		   IS DISTINCT FROM (EXCLUDED.signal_type, EXCLUDED.scope_type, EXCLUDED.scope_code, EXCLUDED.scope_name, EXCLUDED.country,
		       EXCLUDED.asn, EXCLUDED.title, EXCLUDED.status, EXCLUDED.cause, EXCLUDED.outage_type, EXCLUDED.datasource,
		       EXCLUDED.score, EXCLUDED.started_at, EXCLUDED.ended_at, EXCLUDED.url, EXCLUDED.license, EXCLUDED.attribution, EXCLUDED.raw)
		RETURNING id, (xmax = 0)`,
		id, sourceID, CleanText(sig.ExternalID, 200), CleanText(sig.SignalType, 40), sig.ScopeType, CleanText(sig.ScopeCode, 80),
		CleanText(sig.ScopeName, 200), country, asn, CleanText(sig.Title, 300), CleanText(sig.Status, 40), CleanText(sig.Cause, 80),
		CleanText(sig.OutageType, 80), CleanText(sig.Datasource, 80), sig.Score, sig.StartedAt.UTC(), utcPtr(sig.EndedAt),
		NormalizeWebsite(sig.URL), info.License, info.Attribution, CleanText(sig.SourceRef, 500), now, string(rawJSON)).Scan(&rowID, &inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return UpsertResult{}, nil
	}
	if err != nil {
		return UpsertResult{}, fmt.Errorf("discovery: upsert signal: %w", err)
	}
	return UpsertResult{ID: rowID, Created: inserted, Updated: !inserted}, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// openSignals returns the external ids of the ongoing signals of a source
// whose scope type is one of scopes (all scopes when empty).
func (s *Store) openSignals(ctx context.Context, sourceID string, scopes []string) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT external_id FROM external_signals
		WHERE source_id = $1 AND ended_at IS NULL AND (coalesce(cardinality($2::text[]), 0) = 0 OR scope_type = ANY($2))`, sourceID, scopes)
	if err != nil {
		return nil, fmt.Errorf("discovery: open signals: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// endSignalInferred closes an ongoing signal that the source no longer
// lists. The end is the time of observation, and raw says so.
func (s *Store) endSignalInferred(ctx context.Context, sourceID, externalID string, at time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE external_signals SET ended_at = GREATEST($3, started_at), updated_at = $3,
		raw = raw || '{"ended_inferred": true}'::jsonb WHERE source_id = $1 AND external_id = $2 AND ended_at IS NULL`,
		sourceID, externalID, at.UTC())
	if err != nil {
		return false, fmt.Errorf("discovery: end signal: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// pruneSignals deletes the ended signals of a source that ended before the cut.
func (s *Store) pruneSignals(ctx context.Context, sourceID string, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM external_signals WHERE source_id = $1 AND ended_at < $2`, sourceID, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("discovery: prune signals: %w", err)
	}
	return tag.RowsAffected(), nil
}

// reconcileSignals is the common end of a signal sync: every listed signal
// is upserted; an ongoing signal of the queried scopes that is not listed is
// ended as inferred, but only when the listing was complete; ended signals
// older than the retention are deleted.
//
// seen holds ids the source listed but the connector filtered out; they are
// not ended by absence. It may be nil.
func reconcileSignals(ctx context.Context, sc *SyncContext, stats *SyncStats, info SourceInfo, sigs []ExternalSignal,
	seen map[string]bool, scopes []string, complete bool, retention time.Duration) error {
	listed := map[string]bool{}
	for _, sig := range sigs {
		if listed[sig.ExternalID] {
			continue
		}
		listed[sig.ExternalID] = true
		res, err := sc.Store.UpsertSignal(ctx, sc.SourceID, info, sig)
		if err != nil {
			if errors.Is(err, ErrMalformedSource) {
				stats.Warn("%s: %v", sig.ExternalID, err)
				continue
			}
			return err
		}
		stats.add(res)
	}
	now := sc.Now().UTC()
	ended := 0
	if complete {
		open, err := sc.Store.openSignals(ctx, sc.SourceID, scopes)
		if err != nil {
			return err
		}
		for id := range open {
			if listed[id] || seen[id] {
				continue
			}
			ok, err := sc.Store.endSignalInferred(ctx, sc.SourceID, id, now)
			if err != nil {
				return err
			}
			if ok {
				ended++
				stats.Updated++
			}
		}
	}
	stats.Detail("ended_inferred", ended)
	if retention > 0 {
		n, err := sc.Store.pruneSignals(ctx, sc.SourceID, now.Add(-retention))
		if err != nil {
			return err
		}
		stats.Detail("pruned", n)
	}
	return nil
}
