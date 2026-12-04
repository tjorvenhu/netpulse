package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// DiagnosticsState is the bookkeeping of diagnostics in analysis.diagnostics.
type DiagnosticsState struct {
	Requests            int         `json:"requests"`
	Attempts            int         `json:"attempts"`
	LastRequestedAt     *time.Time  `json:"last_requested_at,omitempty"`
	RequestTimes        []time.Time `json:"request_times,omitempty"`
	LastError           string      `json:"last_error,omitempty"`
	TargetIDs           []uuid.UUID `json:"target_ids,omitempty"`
	ComparisonTargetIDs []uuid.UUID `json:"comparison_target_ids,omitempty"`
	AffectedASNs        []uint32    `json:"affected_asns,omitempty"`
	AffectedCountries   []string    `json:"affected_countries,omitempty"`
	Types               []string    `json:"types,omitempty"`
	Label               string      `json:"label,omitempty"`
	// LabelText is Label as a client phrases it: a name or a
	// LocalizedText. Absent on requests made before keys existed.
	LabelText       any             `json:"label_text,omitempty"`
	ComparisonLabel string          `json:"comparison_label,omitempty"`
	Findings        []FoldedFinding `json:"findings,omitempty"`
}

// FoldedFinding is a diagnosis finding that is already part of the incident.
type FoldedFinding struct {
	Rule       string `json:"rule"`
	Summary    string `json:"summary"`
	Hypothesis string `json:"hypothesis"`
	// HypothesisText is Hypothesis as a key with params, nil when there is
	// none.
	HypothesisText *loctext.LocalizedText `json:"hypothesis_text,omitempty"`
}

// Analysis is the JSON object in incidents.analysis. The first four keys are
// the API contract, the rest is additive.
type Analysis struct {
	Observations         []string          `json:"observations"`
	Hypotheses           []string          `json:"hypotheses"`
	ConfirmedCause       *string           `json:"confirmed_cause"`
	Explanation          []string          `json:"explanation"`
	Rule                 string            `json:"rule,omitempty"`
	CategoryRule         string            `json:"category_rule,omitempty"`
	ConfidenceTerms      *ConfidenceTerms  `json:"confidence_terms,omitempty"`
	SeverityTerms        *SeverityTerms    `json:"severity_terms,omitempty"`
	Diagnostics          *DiagnosticsState `json:"diagnostics,omitempty"`
	MergedInto           string            `json:"merged_into,omitempty"`
	ClosedBy             string            `json:"closed_by,omitempty"`
	ConfirmedCauseSource string            `json:"confirmed_cause_source,omitempty"` // operator or status_page

	// The generated texts as keys with params, so that a client can phrase
	// them in its own language (package loctext). The lists run parallel to
	// Observations and Hypotheses, with null where a text has no key. They
	// are absent on incidents stored before keys existed, and an operator who
	// edits a text removes its key (adminapi).
	TitleText        *loctext.LocalizedText   `json:"title_text,omitempty"`
	SummaryText      *loctext.LocalizedText   `json:"summary_text,omitempty"`
	ObservationsText []*loctext.LocalizedText `json:"observations_text,omitempty"`
	HypothesesText   []*loctext.LocalizedText `json:"hypotheses_text,omitempty"`
}

func (a *Analysis) normalize() {
	if a.Observations == nil {
		a.Observations = []string{}
	}
	if a.Hypotheses == nil {
		a.Hypotheses = []string{}
	}
	if a.Explanation == nil {
		a.Explanation = []string{}
	}
}

// Incident is one row of the incidents table.
type Incident struct {
	ID                uuid.UUID
	PublicID          string
	Title             string
	Summary           string
	Category          string
	Status            string
	Severity          string
	Impact            string
	Confidence        float64
	Visibility        string
	Origin            string
	StartedAt         time.Time
	DetectedAt        time.Time
	ConfirmedAt       *time.Time
	RecoveringSince   *time.Time
	ResolvedAt        *time.Time
	UpdatedAt         time.Time
	AffectedCountries []string
	AffectedASNs      []int64
	AffectedProviders []string
	AffectedTargets   []uuid.UUID
	NodesAffected     int
	NodesObserving    int
	ASNsAffected      int
	Analysis          Analysis
	CorrelationKey    string
}

func (i *Incident) state() State {
	return State{Status: i.Status, StartedAt: i.StartedAt, DetectedAt: i.DetectedAt,
		ConfirmedAt: i.ConfirmedAt, RecoveringSince: i.RecoveringSince, ResolvedAt: i.ResolvedAt}
}

// setSummary writes Summary and its key form. obsText runs parallel to obs.
func (i *Incident) setSummary(obs []string, obsText []*ltext, s State) {
	i.Summary = Summary(obs, s)
	var first *ltext
	if len(obs) > 0 && len(obsText) == len(obs) {
		first = obsText[0]
	}
	i.Analysis.SummaryText = SummaryText(obs, first, s)
}

func (i *Incident) apply(s State) {
	i.Status, i.StartedAt, i.DetectedAt = s.Status, s.StartedAt, s.DetectedAt
	i.ConfirmedAt, i.RecoveringSince, i.ResolvedAt = s.ConfirmedAt, s.RecoveringSince, s.ResolvedAt
}

// IncidentSummary is the payload of the np.events.incident.* subjects. Its
// JSON matches IncidentSummary in packages/api-client/src/types.ts, plus
// visibility so that a public consumer can drop internal incidents.
type IncidentSummary struct {
	ID                string     `json:"id"`
	PublicID          string     `json:"public_id"`
	Title             string     `json:"title"`
	Category          string     `json:"category"`
	Status            string     `json:"status"`
	Severity          string     `json:"severity"`
	Impact            string     `json:"impact"`
	Confidence        float64    `json:"confidence"`
	StartedAt         time.Time  `json:"started_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	ResolvedAt        *time.Time `json:"resolved_at"`
	AffectedCountries []string   `json:"affected_countries"`
	AffectedASNs      []int64    `json:"affected_asns"`
	AffectedProviders []string   `json:"affected_providers"`
	NodesAffected     int        `json:"nodes_affected"`
	NodesObserving    int        `json:"nodes_observing"`
	ASNsAffected      int        `json:"asns_affected"`
	Visibility        string     `json:"visibility"`
	// TitleText is Title as a key with params, null when there is none.
	TitleText *loctext.LocalizedText `json:"title_text"`
}

func (i *Incident) summary() IncidentSummary {
	s := IncidentSummary{ID: i.ID.String(), PublicID: i.PublicID, Title: i.Title, Category: i.Category, Status: i.Status,
		Severity: i.Severity, Impact: i.Impact, Confidence: i.Confidence, StartedAt: i.StartedAt, UpdatedAt: i.UpdatedAt,
		ResolvedAt: i.ResolvedAt, AffectedCountries: i.AffectedCountries, AffectedASNs: i.AffectedASNs,
		AffectedProviders: i.AffectedProviders, NodesAffected: i.NodesAffected, NodesObserving: i.NodesObserving,
		ASNsAffected: i.ASNsAffected, Visibility: i.Visibility, TitleText: i.Analysis.TitleText}
	if s.AffectedCountries == nil {
		s.AffectedCountries = []string{}
	}
	if s.AffectedASNs == nil {
		s.AffectedASNs = []int64{}
	}
	if s.AffectedProviders == nil {
		s.AffectedProviders = []string{}
	}
	return s
}

const incidentColumns = `id, public_id, title, summary, category, status, severity, impact, confidence, visibility, origin,
	started_at, detected_at, confirmed_at, recovering_since, resolved_at, updated_at,
	affected_countries, affected_asns, affected_providers, affected_targets,
	nodes_affected, nodes_observing, asns_affected, analysis, correlation_key`

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func scanIncident(row pgx.Row) (*Incident, error) {
	var i Incident
	var analysis []byte
	var targets []string
	err := row.Scan(&i.ID, &i.PublicID, &i.Title, &i.Summary, &i.Category, &i.Status, &i.Severity, &i.Impact, &i.Confidence,
		&i.Visibility, &i.Origin, &i.StartedAt, &i.DetectedAt, &i.ConfirmedAt, &i.RecoveringSince, &i.ResolvedAt, &i.UpdatedAt,
		&i.AffectedCountries, &i.AffectedASNs, &i.AffectedProviders, &targets,
		&i.NodesAffected, &i.NodesObserving, &i.ASNsAffected, &analysis, &i.CorrelationKey)
	if err != nil {
		return nil, err
	}
	for _, s := range targets {
		if id, err := uuid.Parse(s); err == nil {
			i.AffectedTargets = append(i.AffectedTargets, id)
		}
	}
	if len(analysis) > 0 {
		if err := json.Unmarshal(analysis, &i.Analysis); err != nil {
			return nil, fmt.Errorf("incident %s: analysis: %w", i.PublicID, err)
		}
	}
	i.Analysis.normalize()
	i.Confidence = round2(i.Confidence)
	return &i, nil
}

const incidentSelect = `SELECT id, public_id, title, summary, category, status, severity, impact, confidence, visibility, origin,
	started_at, detected_at, confirmed_at, recovering_since, resolved_at, updated_at,
	affected_countries, affected_asns, affected_providers, affected_targets::text[],
	nodes_affected, nodes_observing, asns_affected, analysis, correlation_key FROM incidents`

func queryIncidents(ctx context.Context, q querier, where string, args ...any) ([]*Incident, error) {
	rows, err := q.Query(ctx, incidentSelect+" "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("incidents: load incidents: %w", err)
	}
	defer rows.Close()
	var out []*Incident
	for rows.Next() {
		i, err := scanIncident(rows)
		if err != nil {
			return nil, fmt.Errorf("incidents: scan incident: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func queryAnomalies(ctx context.Context, q querier, where string, args ...any) ([]anomaly.Anomaly, error) {
	rows, err := q.Query(ctx, "SELECT "+anomaly.Columns+" FROM anomalies "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("incidents: load anomalies: %w", err)
	}
	defer rows.Close()
	var out []anomaly.Anomaly
	for rows.Next() {
		var r anomaly.Row
		if err := rows.Scan(r.ScanArgs()...); err != nil {
			return nil, fmt.Errorf("incidents: scan anomaly: %w", err)
		}
		a, err := r.Finish()
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func loadWorld(ctx context.Context, q querier) (WorldContext, error) {
	wc := WorldContext{Targets: map[uuid.UUID]TargetInfo{}, Providers: map[string]ProviderInfo{}}
	rows, err := q.Query(ctx, `SELECT slug::text, name, kind FROM providers`)
	if err != nil {
		return wc, fmt.Errorf("incidents: load providers: %w", err)
	}
	for rows.Next() {
		var p ProviderInfo
		if err := rows.Scan(&p.Slug, &p.Name, &p.Kind); err != nil {
			rows.Close()
			return wc, fmt.Errorf("incidents: scan provider: %w", err)
		}
		wc.Providers[p.Slug] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wc, err
	}

	rows, err = q.Query(ctx, `
		SELECT t.id, t.slug::text, t.name, t.category, COALESCE(p.slug::text, ''), COALESCE(t.asn, 0), t.priority,
		       (t.enabled AND t.status = 'approved')
		FROM targets t LEFT JOIN providers p ON p.id = t.provider_id
		WHERE t.merged_into IS NULL`)
	if err != nil {
		return wc, fmt.Errorf("incidents: load targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t TargetInfo
		var asn int64
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.ProviderSlug, &asn, &t.Priority, &t.Monitored); err != nil {
			return wc, fmt.Errorf("incidents: scan target: %w", err)
		}
		t.ASN = uint32(asn)
		wc.Targets[t.ID] = t
		if t.Monitored {
			wc.MonitoredTargets++
			if p, ok := wc.Providers[t.ProviderSlug]; ok {
				p.MonitoredTargets++
				wc.Providers[t.ProviderSlug] = p
			}
		}
	}
	return wc, rows.Err()
}

type eventRow struct {
	Kind    string
	From    string
	To      string
	Message string
	Public  bool
	Actor   *uuid.UUID
	Details map[string]any
}

func insertEvent(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, at time.Time, ev eventRow) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	details := []byte("{}")
	if ev.Details != nil {
		if details, err = json.Marshal(ev.Details); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO incident_events (id, incident_id, at, kind, from_value, to_value, message, public, actor_user_id, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, incidentID, at, ev.Kind, ev.From, ev.To, ev.Message, ev.Public, ev.Actor, details)
	if err != nil {
		return fmt.Errorf("incidents: insert event %s: %w", ev.Kind, err)
	}
	return nil
}

var errConcurrentChange = errors.New("incidents: incident was changed concurrently")

func insertIncident(ctx context.Context, tx pgx.Tx, i *Incident) error {
	analysis, err := json.Marshal(i.Analysis)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO incidents (id, public_id, title, summary, category, status, severity, impact, confidence,
			visibility, origin, started_at, detected_at, confirmed_at, recovering_since, resolved_at, updated_at,
			affected_countries, affected_asns, affected_providers, affected_targets,
			nodes_affected, nodes_observing, asns_affected, analysis, correlation_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21::uuid[], $22, $23, $24, $25, $26)`,
		i.ID, i.PublicID, i.Title, i.Summary, i.Category, i.Status, i.Severity, i.Impact, i.Confidence, i.Visibility, i.Origin,
		i.StartedAt, i.DetectedAt, i.ConfirmedAt, i.RecoveringSince, i.ResolvedAt, i.UpdatedAt,
		nonNil(i.AffectedCountries), nonNilInt(i.AffectedASNs), nonNil(i.AffectedProviders), uuidStrings(i.AffectedTargets),
		i.NodesAffected, i.NodesObserving, i.ASNsAffected, analysis, i.CorrelationKey)
	if err != nil {
		return fmt.Errorf("incidents: insert incident %s: %w", i.PublicID, err)
	}
	return nil
}

// updateIncident writes all mutable columns. It only succeeds while the row
// still has the status the pass loaded, so a concurrent operator action is
// never overwritten.
func updateIncident(ctx context.Context, tx pgx.Tx, i *Incident, loadedStatus string) error {
	analysis, err := json.Marshal(i.Analysis)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE incidents SET title = $2, summary = $3, category = $4, status = $5, severity = $6, impact = $7,
			confidence = $8, visibility = $9, started_at = $10, confirmed_at = $11, recovering_since = $12, resolved_at = $13,
			updated_at = $14, affected_countries = $15, affected_asns = $16, affected_providers = $17, affected_targets = $18::uuid[],
			nodes_affected = $19, nodes_observing = $20, asns_affected = $21, analysis = $22, correlation_key = $23
		WHERE id = $1 AND status = $24`,
		i.ID, i.Title, i.Summary, i.Category, i.Status, i.Severity, i.Impact, i.Confidence, i.Visibility, i.StartedAt,
		i.ConfirmedAt, i.RecoveringSince, i.ResolvedAt, i.UpdatedAt,
		nonNil(i.AffectedCountries), nonNilInt(i.AffectedASNs), nonNil(i.AffectedProviders), uuidStrings(i.AffectedTargets),
		i.NodesAffected, i.NodesObserving, i.ASNsAffected, analysis, i.CorrelationKey, loadedStatus)
	if err != nil {
		return fmt.Errorf("incidents: update incident %s: %w", i.PublicID, err)
	}
	if tag.RowsAffected() == 0 {
		return errConcurrentChange
	}
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilInt(s []int64) []int64 {
	if s == nil {
		return []int64{}
	}
	return s
}

type evidenceRow struct {
	ID             uuid.UUID
	Kind           string
	Classification string
	AnomalyID      *uuid.UUID
	Summary        string
	Rule           string
}

func loadEvidence(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID) ([]evidenceRow, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, classification, anomaly_id, summary, COALESCE(data->>'rule', '')
		FROM incident_evidence WHERE incident_id = $1`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("incidents: load evidence: %w", err)
	}
	defer rows.Close()
	var out []evidenceRow
	for rows.Next() {
		var r evidenceRow
		if err := rows.Scan(&r.ID, &r.Kind, &r.Classification, &r.AnomalyID, &r.Summary, &r.Rule); err != nil {
			return nil, fmt.Errorf("incidents: scan evidence: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func insertEvidence(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, at time.Time, kind, classification string,
	anomalyID *uuid.UUID, summary string, weight float64, data any) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO incident_evidence (id, incident_id, at, kind, classification, anomaly_id, summary, weight, data)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, incidentID, at, kind, classification, anomalyID, summary, weight, raw)
	if err != nil {
		return fmt.Errorf("incidents: insert evidence: %w", err)
	}
	return nil
}

func updateEvidence(ctx context.Context, tx pgx.Tx, id uuid.UUID, summary string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE incident_evidence SET summary = $2, data = $3 WHERE id = $1`, id, summary, raw); err != nil {
		return fmt.Errorf("incidents: update evidence: %w", err)
	}
	return nil
}

type entityRow struct {
	Type  string
	ID    string
	Label string
	Role  string
}

func replaceEntities(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, want []entityRow) error {
	rows, err := tx.Query(ctx, `SELECT entity_type, entity_id, label, role FROM incident_entities WHERE incident_id = $1`, incidentID)
	if err != nil {
		return fmt.Errorf("incidents: load entities: %w", err)
	}
	have := map[[2]string]entityRow{}
	for rows.Next() {
		var r entityRow
		if err := rows.Scan(&r.Type, &r.ID, &r.Label, &r.Role); err != nil {
			rows.Close()
			return fmt.Errorf("incidents: scan entity: %w", err)
		}
		have[[2]string{r.Type, r.ID}] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Entities only accumulate while an incident lives: a network that was
	// affected an hour ago is still part of the incident.
	for _, w := range want {
		h, ok := have[[2]string{w.Type, w.ID}]
		if ok && h == w {
			continue
		}
		_, err := tx.Exec(ctx, `INSERT INTO incident_entities (incident_id, entity_type, entity_id, label, role)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (incident_id, entity_type, entity_id) DO UPDATE SET label = EXCLUDED.label, role = EXCLUDED.role`,
			incidentID, w.Type, w.ID, w.Label, w.Role)
		if err != nil {
			return fmt.Errorf("incidents: upsert entity: %w", err)
		}
	}
	return nil
}
