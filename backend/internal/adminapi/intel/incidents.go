package intel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagIncidents = "Incidents"

// Vocabularies of the CHECK constraints of incidents and incident_events.
var (
	incidentStatuses   = []string{"suspected", "investigating", "confirmed", "monitoring", "resolved", "false_positive"}
	severities         = []string{"informational", "minor", "moderate", "major", "critical"}
	incidentImpacts    = []string{"degraded", "outage", "unknown"}
	incidentCategories = []string{"global_internet_outage", "regional_internet_outage", "isp_outage", "cloud_region_outage",
		"datacenter_connectivity", "dns_resolver_outage", "authoritative_dns_issue", "cdn_degradation", "routing_anomaly",
		"ipv6_connectivity", "ipv4_connectivity", "tls_infrastructure", "service_outage", "elevated_latency", "packet_loss",
		"potential_bgp_hijack", "measurement_infrastructure"}
)

const (
	visibilityPublic   = "public"
	visibilityInternal = "internal"
	maxAffected        = 100
	maxMessageLen      = 4000
)

// IncidentInternal are the fields of an incident the public API does not show.
type IncidentInternal struct {
	Visibility string `json:"visibility"`
	// Public is visibility == "public".
	Public          bool           `json:"public"`
	Origin          string         `json:"origin"`
	RecoveringSince *contract.Time `json:"recovering_since"`
	CorrelationKey  string         `json:"correlation_key"`
	CreatedBy       *string        `json:"created_by"`
	AffectedTargets []string       `json:"affected_targets"`
}

// AdminIncident is the list form of an incident in the operations center.
type AdminIncident struct {
	contract.IncidentSummary
	IncidentInternal
	DetectedAt  contract.Time  `json:"detected_at"`
	ConfirmedAt *contract.Time `json:"confirmed_at"`
}

// AdminIncidentEvent is a timeline entry including the internal ones.
type AdminIncidentEvent struct {
	contract.IncidentEvent
	Public      bool            `json:"public"`
	ActorUserID *string         `json:"actor_user_id"`
	ActorEmail  *string         `json:"actor_email"`
	Details     contract.Object `json:"details"`
}

// AdminIncidentEvidence is a piece of evidence with its unfiltered data.
type AdminIncidentEvidence struct {
	contract.IncidentEvidence
	AnomalyID *string `json:"anomaly_id"`
	Weight    float64 `json:"weight"`
}

// AdminIncidentDetail is GET /incidents/{id}: the keys of
// contract.IncidentDetail, with timeline and evidence in their admin forms
// (which is why the contract type is not embedded), plus the internal fields.
type AdminIncidentDetail struct {
	contract.IncidentSummary
	IncidentInternal
	Summary        string                            `json:"summary"`
	DetectedAt     contract.Time                     `json:"detected_at"`
	ConfirmedAt    *contract.Time                    `json:"confirmed_at"`
	Analysis       contract.IncidentAnalysis         `json:"analysis"`
	Timeline       []AdminIncidentEvent              `json:"timeline"`
	Evidence       []AdminIncidentEvidence           `json:"evidence"`
	Entities       []contract.IncidentEntity         `json:"entities"`
	Charts         []contract.Series                 `json:"charts"`
	ExternalStatus []contract.IncidentExternalStatus `json:"external_status"`
	// ExternalSignals are the signals of external observatories linked as
	// evidence, also those the public page leaves out.
	ExternalSignals []AdminIncidentSignal `json:"external_signals"`
	// Anomalies are the anomalies attached to the incident, newest first.
	Anomalies []Anomaly `json:"anomalies"`
	// ChartsAvailable is false when the measurement store could not be asked:
	// an empty charts list then does not mean that nothing was measured.
	ChartsAvailable bool `json:"charts_available"`
	// SummaryText is Summary as a key with params, null when there is none.
	SummaryText *contract.LocalizedText `json:"summary_text,omitempty"`
}

// AdminIncidentSignal is an external signal of an incident with the reason
// the public page would leave it out.
type AdminIncidentSignal struct {
	contract.IncidentExternalSignal
	// Public is false when the source is switched off or the signal has no
	// attribution: the public page does not show it then.
	Public bool `json:"public"`
}

// IncidentCreate is the body of POST /incidents.
type IncidentCreate struct {
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Category string `json:"category"`
	Severity string `json:"severity"`
	// Status is one of suspected, investigating, confirmed, monitoring.
	Status string `json:"status"`
	// Impact defaults to unknown.
	Impact     string   `json:"impact"`
	Confidence *float64 `json:"confidence"`
	// Public defaults to false: a manual incident is internal until someone
	// publishes it.
	Public            bool           `json:"public"`
	StartedAt         *contract.Time `json:"started_at"`
	AffectedCountries []string       `json:"affected_countries"`
	AffectedASNs      []int64        `json:"affected_asns"`
	AffectedProviders []string       `json:"affected_providers"`
	AffectedTargets   []string       `json:"affected_targets"`
	// Message is the text of the first timeline entry.
	Message string `json:"message"`
}

// IncidentPatch is the body of PATCH /incidents/{id}. Absent fields stay.
type IncidentPatch struct {
	Title             *string                    `json:"title"`
	Summary           *string                    `json:"summary"`
	Category          *string                    `json:"category"`
	Severity          *string                    `json:"severity"`
	Status            *string                    `json:"status"`
	Impact            *string                    `json:"impact"`
	Confidence        *float64                   `json:"confidence"`
	Public            *bool                      `json:"public"`
	StartedAt         *contract.Time             `json:"started_at"`
	AffectedCountries *[]string                  `json:"affected_countries"`
	AffectedASNs      *[]int64                   `json:"affected_asns"`
	AffectedProviders *[]string                  `json:"affected_providers"`
	AffectedTargets   *[]string                  `json:"affected_targets"`
	Analysis          *contract.IncidentAnalysis `json:"analysis"`
	// Message is the text of the timeline entry a status or severity change writes.
	Message string `json:"message"`
	// EventPublic overrides whether that entry is public. Default: as the incident.
	EventPublic *bool `json:"event_public"`
}

// IncidentEventCreate is the body of POST /incidents/{id}/events.
type IncidentEventCreate struct {
	// Kind is note (default) or status_change.
	Kind    string `json:"kind"`
	Message string `json:"message"`
	// Public defaults to false for a note and to the visibility of the
	// incident for a status change.
	Public *bool `json:"public"`
	// Status is the new status of a status_change.
	Status string `json:"status"`
}

func (a *API) mountIncidents(rt *httpx.Router) {
	route(rt, "GET", "/incidents", auth.PermIncidentsRead, a.listIncidents, httpx.Doc{Summary: "List incidents including internal ones", Tag: tagIncidents,
		Query: []string{"status", "severity", "category", "country", "asn", "public", "origin", "from", "to", "q", "sort", "limit", "cursor"},
		Sort:  incidentSorts.Values(), SortDefault: incidentSorts.Default, Response: []AdminIncident{}})
	route(rt, "POST", "/incidents", auth.PermIncidentsWrite, a.createIncident, httpx.Doc{Summary: "Create a manual incident", Tag: tagIncidents,
		Body: IncidentCreate{}, Response: AdminIncident{}, Status: 201})
	route(rt, "GET", "/incidents/{id}", auth.PermIncidentsRead, a.getIncident, httpx.Doc{Summary: "Incident by ID or public ID with timeline, evidence and internal fields",
		Tag: tagIncidents, Response: AdminIncidentDetail{}})
	route(rt, "PATCH", "/incidents/{id}", auth.PermIncidentsWrite, a.patchIncident, httpx.Doc{Summary: "Edit an incident or change its status (a status change writes a timeline entry)",
		Tag: tagIncidents, Body: IncidentPatch{}, Response: AdminIncident{}})
	route(rt, "POST", "/incidents/{id}/events", auth.PermIncidentsWrite, a.addIncidentEvent, httpx.Doc{Summary: "Add a note or a status change to the timeline of an incident",
		Tag: tagIncidents, Body: IncidentEventCreate{}, Response: AdminIncidentEvent{}, Status: 201})
}

// incidentSorts are the orders of GET /incidents. Severity and status sort by
// their rank (informational to critical, suspected to false_positive), not
// alphabetically.
var incidentSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"started_at":      {Expr: "i.started_at", Kind: httpx.KeyTime},
		"detected_at":     {Expr: "i.detected_at", Kind: httpx.KeyTime},
		"updated_at":      {Expr: "i.updated_at", Kind: httpx.KeyTime},
		"resolved_at":     {Expr: "i.resolved_at", Kind: httpx.KeyTime, Nullable: true},
		"severity":        {Expr: rankExpr("i.severity", severities), Kind: httpx.KeyInt},
		"status":          {Expr: rankExpr("i.status", incidentStatuses), Kind: httpx.KeyInt},
		"category":        {Expr: "i.category", Kind: httpx.KeyText},
		"title":           {Expr: "i.title", Kind: httpx.KeyText},
		"public_id":       {Expr: "i.public_id", Kind: httpx.KeyText},
		"confidence":      {Expr: "i.confidence::float8", Kind: httpx.KeyFloat},
		"nodes_affected":  {Expr: "i.nodes_affected::bigint", Kind: httpx.KeyInt},
		"nodes_observing": {Expr: "i.nodes_observing::bigint", Kind: httpx.KeyInt},
		"asns_affected":   {Expr: "i.asns_affected::bigint", Kind: httpx.KeyInt},
	},
	Default: "-started_at",
	ID:      "i.id",
	IDKind:  httpx.KeyUUID,
}

const incidentColumns = `i.id::text, i.public_id, i.title, i.category, i.status, i.severity, i.impact,
	round(i.confidence::numeric, 2)::float8, i.started_at, i.updated_at, i.resolved_at,
	i.affected_countries, i.affected_asns, i.affected_providers, i.nodes_affected, i.nodes_observing, i.asns_affected,
	i.visibility, i.origin, i.recovering_since, i.correlation_key, i.created_by::text, i.affected_targets::text[],
	i.detected_at, i.confirmed_at, i.analysis->'title_text'`

func incidentDest(s *AdminIncident) []any {
	return []any{&s.ID, &s.PublicID, &s.Title, &s.Category, &s.Status, &s.Severity, &s.Impact, &s.Confidence, &s.StartedAt, &s.UpdatedAt, &s.ResolvedAt,
		&s.AffectedCountries, &s.AffectedASNs, &s.AffectedProviders, &s.NodesAffected, &s.NodesObserving, &s.ASNsAffected,
		&s.Visibility, &s.Origin, &s.RecoveringSince, &s.CorrelationKey, &s.CreatedBy, &s.AffectedTargets, &s.DetectedAt, &s.ConfirmedAt,
		&s.TitleText}
}

// incidentKey resolves the {id} segment: a UUID or a public ID.
func incidentKey(r *http.Request) (cond string, arg any, err error) {
	key := strings.TrimSpace(r.PathValue("id"))
	if key == "" || len(key) > 64 {
		return "", nil, httpx.NotFound("Incident")
	}
	if id, err := uuid.Parse(key); err == nil {
		return "i.id = $1", id, nil
	}
	return "i.public_id = $1", key, nil
}

func (a *API) listIncidents(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	statuses := q.Enums("status", incidentStatuses...)
	sev := q.Enums("severity", severities...)
	cats := q.Enums("category", incidentCategories...)
	countries := q.Countries("country")
	asns := q.Int64s("asn", 1, 4294967295)
	public := q.Bool("public")
	origins := q.Enums("origin", "automatic", "manual")
	from, to := q.Time("from"), q.Time("to")
	term := q.String("q")
	k := q.Keyset(incidentSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(statuses) > 0 {
		c.add("i.status = ANY(?)", statuses)
	}
	if len(sev) > 0 {
		c.add("i.severity = ANY(?)", sev)
	}
	if len(cats) > 0 {
		c.add("i.category = ANY(?)", cats)
	}
	if len(countries) > 0 {
		c.add("i.affected_countries && ?::text[]", countries)
	}
	if len(asns) > 0 {
		c.add("i.affected_asns && ?::bigint[]", asns)
	}
	if public != nil {
		v := visibilityInternal
		if *public {
			v = visibilityPublic
		}
		c.add("i.visibility = ?", v)
	}
	if len(origins) > 0 {
		c.add("i.origin = ANY(?)", origins)
	}
	// from and to select the incidents that were ongoing in the window.
	if from != nil {
		c.add("coalesce(i.resolved_at, 'infinity') >= ?", *from)
	}
	if to != nil {
		c.add("i.started_at < ?", *to)
	}
	if term != "" {
		p := like(term)
		c.add(`(i.title ILIKE ? ESCAPE '\' OR i.public_id ILIKE ? ESCAPE '\' OR i.summary ILIKE ? ESCAPE '\')`, p, p, p)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT `+incidentColumns+`, `+k.Expr()+` FROM incidents i`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AdminIncident{}
	var keys []any
	for rows.Next() {
		var s AdminIncident
		key := k.NewKey()
		if err := rows.Scan(append(incidentDest(&s), key)...); err != nil {
			return err
		}
		s.Public = s.Visibility == visibilityPublic
		out, keys = append(out, s), append(keys, key)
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

// loadIncident reads one incident in its list form. cond uses the alias i
// and the parameter $1.
func loadIncident(ctx context.Context, q auth.Querier, cond string, arg any) (AdminIncident, error) {
	var s AdminIncident
	err := q.QueryRow(ctx, `SELECT `+incidentColumns+` FROM incidents i WHERE `+cond, arg).Scan(incidentDest(&s)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, httpx.NotFound("Incident")
	}
	s.Public = s.Visibility == visibilityPublic
	return s, err
}

func (a *API) getIncident(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	cond, arg, err := incidentKey(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	inc, err := loadIncident(ctx, pool, cond, arg)
	if err != nil {
		return err
	}
	d := AdminIncidentDetail{IncidentInternal: inc.IncidentInternal}
	d.IncidentSummary, d.DetectedAt, d.ConfirmedAt = inc.IncidentSummary, inc.DetectedAt, inc.ConfirmedAt
	var analysis []byte
	if err := pool.QueryRow(ctx, `SELECT summary, analysis FROM incidents WHERE id = $1`, d.ID).Scan(&d.Summary, &analysis); err != nil {
		return err
	}
	d.SummaryText = contract.DecodeAnalysis(analysis, &d.Analysis)

	rows, err := pool.Query(ctx, `SELECT e.id::text, e.at, e.kind, e.from_value, e.to_value, e.message, e.public, e.actor_user_id::text, u.email::text, e.details
		FROM incident_events e LEFT JOIN users u ON u.id = e.actor_user_id
		WHERE e.incident_id = $1 ORDER BY e.at, e.id LIMIT 1000`, d.ID)
	if err != nil {
		return err
	}
	d.Timeline, err = pgx.CollectRows(rows, scanIncidentEvent)
	if err != nil {
		return err
	}

	rows, err = pool.Query(ctx, `SELECT id::text, at, kind, classification, summary, data, anomaly_id::text, weight::float8
		FROM incident_evidence WHERE incident_id = $1 ORDER BY at, id LIMIT 500`, d.ID)
	if err != nil {
		return err
	}
	d.Evidence, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminIncidentEvidence, error) {
		var e AdminIncidentEvidence
		return e, row.Scan(&e.ID, &e.At, &e.Kind, &e.Classification, &e.Summary, &e.Data, &e.AnomalyID, &e.Weight)
	})
	if err != nil {
		return err
	}

	attached := &conds{}
	attached.add("a.incident_id = ?", d.ID)
	if d.Anomalies, _, err = queryAnomalies(ctx, pool, attached, nil, 200); err != nil {
		return err
	}

	rows, err = pool.Query(ctx, `SELECT entity_type, entity_id, label, role FROM incident_entities
		WHERE incident_id = $1 ORDER BY entity_type, entity_id LIMIT 500`, d.ID)
	if err != nil {
		return err
	}
	d.Entities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentEntity, error) {
		var e contract.IncidentEntity
		return e, row.Scan(&e.Type, &e.ID, &e.Label, &e.Role)
	})
	if err != nil {
		return err
	}

	now := a.d.Clock()
	end := now
	if d.ResolvedAt != nil {
		end = d.ResolvedAt.Time
	}
	rows, err = pool.Query(ctx, `SELECT p.name, e.title, e.status, e.url, e.updated_at FROM external_status_events e
		JOIN providers p ON p.id = e.provider_id
		WHERE lower(p.slug::text) IN (SELECT lower(s) FROM unnest($1::text[]) AS s)
			AND coalesce(e.started_at, e.updated_at) <= $3 AND (e.resolved_at IS NULL OR e.resolved_at >= $2)
		ORDER BY e.updated_at DESC LIMIT 20`, d.AffectedProviders, d.StartedAt.Time, end)
	if err != nil {
		return err
	}
	d.ExternalStatus, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentExternalStatus, error) {
		var e contract.IncidentExternalStatus
		return e, row.Scan(&e.Provider, &e.Title, &e.Status, &e.URL, &e.UpdatedAt)
	})
	if err != nil {
		return err
	}

	rows, err = pool.Query(ctx, `SELECT src.name, s.source_id, s.signal_type, s.scope_type, s.scope_name, s.country, s.asn, s.title,
			s.status, s.started_at, s.ended_at, s.url, s.license, src.license_url, s.attribution, src.enabled AND s.attribution <> ''
		FROM external_signals s JOIN external_sources src ON src.id = s.source_id
		WHERE s.id::text IN (SELECT e.data->>'signal_id' FROM incident_evidence e WHERE e.incident_id = $1 AND e.data ? 'signal_id')
		ORDER BY s.started_at, s.id LIMIT 50`, d.ID)
	if err != nil {
		return err
	}
	d.ExternalSignals, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminIncidentSignal, error) {
		var x AdminIncidentSignal
		return x, row.Scan(&x.Source, &x.SourceID, &x.SignalType, &x.ScopeType, &x.ScopeName, &x.Country, &x.ASN, &x.Title,
			&x.Status, &x.StartedAt, &x.EndedAt, &x.URL, &x.License, &x.LicenseURL, &x.Attribution, &x.Public)
	})
	if err != nil {
		return err
	}

	m := a.d.Meta()
	d.Charts, m.Coverage, d.ChartsAvailable = a.incidentCharts(ctx, &d, now, end)
	return httpx.OK(w, d, m)
}

func scanIncidentEvent(row pgx.CollectableRow) (AdminIncidentEvent, error) {
	var e AdminIncidentEvent
	return e, row.Scan(&e.ID, &e.At, &e.Kind, &e.FromValue, &e.ToValue, &e.Message, &e.Public, &e.ActorUserID, &e.ActorEmail, &e.Details)
}

// incidentCharts returns availability and latency over the incident window
// for its targets, or for its countries when it names no target. A failing
// measurement store must not block incident handling, so an error only
// clears the available flag.
func (a *API) incidentCharts(ctx context.Context, d *AdminIncidentDetail, now, end time.Time) ([]contract.Series, *contract.CoverageSummary, bool) {
	if !a.ch.Ready() {
		return nil, nil, false
	}
	var f chq.Filter
	for _, t := range d.AffectedTargets {
		if id, err := uuid.Parse(t); err == nil {
			f.Targets = append(f.Targets, id)
		}
	}
	if len(f.Targets) == 0 {
		f.Countries = d.AffectedCountries
	}
	if len(f.Targets) == 0 && len(f.Countries) == 0 {
		return nil, nil, true
	}
	from, to := d.StartedAt.Add(-time.Hour), end.Add(time.Hour)
	if to.After(now) {
		to = now
	}
	if span := to.Sub(from); span <= 0 || span > 90*24*time.Hour {
		return nil, nil, false
	}
	res := chq.Pick(from, to, now, chq.MaxPoints)
	from = from.Truncate(res.Step())
	total, err := a.ch.One(ctx, res, from, to, f, false)
	if err == nil {
		var rows []chq.Row
		rows, err = a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{chq.DimTime}, Limit: 2 * chq.MaxPoints})
		if err == nil {
			series := []struct {
				key, label, unit string
				value            func(chq.Row) *float64
			}{
				{"availability", "Successful measurements", "ratio", func(r chq.Row) *float64 { return chq.Round(r.SuccessRate(), 4) }},
				{"p50", "Median latency", "ms", func(r chq.Row) *float64 { return chq.Round(r.P50, 2) }},
				{"p95", "95th percentile latency", "ms", func(r chq.Row) *float64 { return chq.Round(r.P95, 2) }},
			}
			out := make([]contract.Series, 0, len(series))
			for _, s := range series {
				values := map[int64]*float64{}
				for _, row := range rows {
					values[row.Time.Unix()] = s.value(row)
				}
				pts := chq.Fill(from, to, res, values)
				if len(pts) > chq.MaxPoints {
					pts = pts[len(pts)-chq.MaxPoints:]
				}
				out = append(out, contract.Series{Key: s.key, Label: s.label, Unit: s.unit, Points: pts})
			}
			cov := total.Coverage()
			return out, &cov, true
		}
	}
	a.d.Logger.WarnContext(ctx, "incident charts not available", "incident", d.ID, "error", err)
	return nil, nil, false
}

// ---------------------------------------------------------------------------
// Mutations
// ---------------------------------------------------------------------------

// incidentRow is the editable state of an incident, read under a row lock.
type incidentRow struct {
	ID              uuid.UUID
	PublicID        string
	Title           string
	Summary         string
	Category        string
	Status          string
	Severity        string
	Impact          string
	Confidence      float64
	Visibility      string
	StartedAt       time.Time
	ConfirmedAt     *time.Time
	RecoveringSince *time.Time
	ResolvedAt      *time.Time
	Countries       []string
	ASNs            []int64
	Providers       []string
	Targets         []string
}

func lockIncident(ctx context.Context, tx pgx.Tx, cond string, arg any) (incidentRow, error) {
	var x incidentRow
	err := tx.QueryRow(ctx, `SELECT i.id, i.public_id, i.title, i.summary, i.category, i.status, i.severity, i.impact, i.confidence::float8, i.visibility,
		i.started_at, i.confirmed_at, i.recovering_since, i.resolved_at, i.affected_countries, i.affected_asns, i.affected_providers, i.affected_targets::text[]
		FROM incidents i WHERE `+cond+` FOR UPDATE`, arg).Scan(&x.ID, &x.PublicID, &x.Title, &x.Summary, &x.Category, &x.Status, &x.Severity, &x.Impact,
		&x.Confidence, &x.Visibility, &x.StartedAt, &x.ConfirmedAt, &x.RecoveringSince, &x.ResolvedAt, &x.Countries, &x.ASNs, &x.Providers, &x.Targets)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, httpx.NotFound("Incident")
	}
	// The diff of the audit row compares JSON: an absent list must not differ
	// from an empty one.
	x.Countries, x.ASNs, x.Providers, x.Targets = filled(x.Countries), filled(x.ASNs), filled(x.Providers), filled(x.Targets)
	return x, err
}

func filled[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func timeValue(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// audit returns the fields of the row an audit diff compares.
func (x incidentRow) audit() map[string]any {
	return map[string]any{"title": x.Title, "summary": x.Summary, "category": x.Category, "status": x.Status, "severity": x.Severity,
		"impact": x.Impact, "confidence": x.Confidence, "visibility": x.Visibility, "started_at": timeValue(&x.StartedAt),
		"confirmed_at": timeValue(x.ConfirmedAt), "recovering_since": timeValue(x.RecoveringSince), "resolved_at": timeValue(x.ResolvedAt),
		"affected_countries": x.Countries, "affected_asns": x.ASNs, "affected_providers": x.Providers, "affected_targets": x.Targets}
}

// store writes the editable state. updated_at always moves forward, also when
// two changes fall into the same clock reading: the public API finds changed
// incidents by polling this column.
//
// drop names keys of analysis to remove: the key forms of texts an operator
// has edited (title_text, summary_text), which no longer match.
func (x incidentRow) store(ctx context.Context, tx pgx.Tx, analysis []byte, drop []string, now time.Time) error {
	if analysis == nil {
		analysis = []byte("{}")
	}
	if drop == nil {
		drop = []string{}
	}
	_, err := tx.Exec(ctx, `UPDATE incidents SET title = $2, summary = $3, category = $4, status = $5, severity = $6, impact = $7, confidence = $8,
		visibility = $9, started_at = $10, confirmed_at = $11, recovering_since = $12, resolved_at = $13, affected_countries = $14, affected_asns = $15,
		affected_providers = $16, affected_targets = $17::uuid[], analysis = (analysis || $18::jsonb) - $20::text[],
		updated_at = GREATEST($19::timestamptz, updated_at + interval '1 millisecond') WHERE id = $1`,
		x.ID, x.Title, x.Summary, x.Category, x.Status, x.Severity, x.Impact, x.Confidence, x.Visibility, x.StartedAt, x.ConfirmedAt, x.RecoveringSince,
		x.ResolvedAt, x.Countries, x.ASNs, x.Providers, x.Targets, analysis, now, drop)
	if pgCode(err) == pgUniqueViolation {
		return httpx.Conflict("Another open incident has the same correlation key. Resolve or merge that one first.")
	}
	return err
}

func closedStatus(s string) bool { return s == "resolved" || s == "false_positive" }

// statusEventKind names the timeline entry of a status change.
func statusEventKind(from, to string) string {
	switch {
	case to == "resolved":
		return "resolved"
	case closedStatus(from) && !closedStatus(to):
		return "reopened"
	case to == "monitoring":
		return "recovery_started"
	}
	return "status_change"
}

// setStatus moves the row to a new status and sets the timestamps that
// belong to it. The caller has checked that to is a known status.
func (x *incidentRow) setStatus(to string, now time.Time) {
	from := x.Status
	x.Status = to
	if to == "confirmed" && x.ConfirmedAt == nil {
		x.ConfirmedAt = &now
	}
	if to == "monitoring" && x.RecoveringSince == nil {
		x.RecoveringSince = &now
	}
	switch {
	case closedStatus(to) && !closedStatus(from):
		x.ResolvedAt = &now
	case !closedStatus(to):
		x.ResolvedAt = nil
		if to != "monitoring" {
			x.RecoveringSince = nil
		}
	}
}

func insertIncidentEvent(ctx context.Context, tx pgx.Tx, incident uuid.UUID, at time.Time, kind, from, to, message string, public bool, actor uuid.UUID) (AdminIncidentEvent, error) {
	id := uuid.Must(uuid.NewV7())
	if _, err := tx.Exec(ctx, `INSERT INTO incident_events (id, incident_id, at, kind, from_value, to_value, message, public, actor_user_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, incident, at, kind, from, to, message, public, actor); err != nil {
		return AdminIncidentEvent{}, err
	}
	rows, err := tx.Query(ctx, `SELECT e.id::text, e.at, e.kind, e.from_value, e.to_value, e.message, e.public, e.actor_user_id::text, u.email::text, e.details
		FROM incident_events e LEFT JOIN users u ON u.id = e.actor_user_id WHERE e.id = $1`, id)
	if err != nil {
		return AdminIncidentEvent{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanIncidentEvent)
}

func fieldErr(fields *[]contract.ProblemField, field, message string) {
	*fields = append(*fields, httpx.Field(field, message))
}

func cleanCountries(in []string, fields *[]contract.ProblemField) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, c := range in {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
			fieldErr(fields, "affected_countries", "must contain ISO 3166-1 alpha-2 country codes")
			return nil
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if len(out) > maxAffected {
		fieldErr(fields, "affected_countries", "accepts at most "+strconv.Itoa(maxAffected)+" values")
	}
	sort.Strings(out)
	return out
}

func cleanASNs(in []int64, fields *[]contract.ProblemField) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, n := range in {
		if n < 1 || n > 4294967295 {
			fieldErr(fields, "affected_asns", "must contain AS numbers between 1 and 4294967295")
			return nil
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) > maxAffected {
		fieldErr(fields, "affected_asns", "accepts at most "+strconv.Itoa(maxAffected)+" values")
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func cleanSlugs(in []string, fields *[]contract.ProblemField) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || len(s) > 100 || hasControl(s, false) {
			fieldErr(fields, "affected_providers", "must contain provider slugs")
			return nil
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) > maxAffected {
		fieldErr(fields, "affected_providers", "accepts at most "+strconv.Itoa(maxAffected)+" values")
	}
	sort.Strings(out)
	return out
}

func cleanTargetIDs(in []string, fields *[]contract.ProblemField) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			fieldErr(fields, "affected_targets", "must contain target IDs")
			return nil
		}
		if !seen[id.String()] {
			seen[id.String()] = true
			out = append(out, id.String())
		}
	}
	if len(out) > maxAffected {
		fieldErr(fields, "affected_targets", "accepts at most "+strconv.Itoa(maxAffected)+" values")
	}
	sort.Strings(out)
	return out
}

// syncEntities makes the affected entities of one type in incident_entities
// (the normalized form) match the denormalized list on the incident. Entities
// with another role belong to the correlator and stay.
func syncEntities(ctx context.Context, tx pgx.Tx, incident uuid.UUID, typ string, ids, labels []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM incident_entities WHERE incident_id = $1 AND entity_type = $2 AND role = 'affected'
		AND NOT (entity_id = ANY($3::text[]))`, incident, typ, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO incident_entities (incident_id, entity_type, entity_id, label, role)
		SELECT $1, $2, n.id, n.label, 'affected' FROM unnest($3::text[], $4::text[]) AS n(id, label)
		ON CONFLICT (incident_id, entity_type, entity_id) DO NOTHING`, incident, typ, ids, labels)
	return err
}

// names reads id -> label pairs. The query returns (text, text).
func names(ctx context.Context, tx pgx.Tx, sql string, arg any) (map[string]string, error) {
	rows, err := tx.Query(ctx, sql, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// syncScope checks that the providers and targets of the row exist and
// rewrites the entities of the scope types named in types.
func (x *incidentRow) syncScope(ctx context.Context, tx pgx.Tx, types map[string]bool) error {
	var fields []contract.ProblemField
	if types["country"] {
		if err := syncEntities(ctx, tx, x.ID, "country", x.Countries, x.Countries); err != nil {
			return err
		}
	}
	if types["asn"] {
		known, err := names(ctx, tx, `SELECT asn::text, name FROM autonomous_systems WHERE asn = ANY($1::bigint[])`, x.ASNs)
		if err != nil {
			return err
		}
		ids, labels := make([]string, len(x.ASNs)), make([]string, len(x.ASNs))
		for i, n := range x.ASNs {
			ids[i] = strconv.FormatInt(n, 10)
			if labels[i] = known[ids[i]]; labels[i] == "" {
				labels[i] = "AS" + ids[i]
			}
		}
		if err := syncEntities(ctx, tx, x.ID, "asn", ids, labels); err != nil {
			return err
		}
	}
	if types["provider"] {
		known, err := names(ctx, tx, `SELECT lower(slug::text), name FROM providers WHERE lower(slug::text) = ANY($1::text[])`, x.Providers)
		if err != nil {
			return err
		}
		labels := make([]string, len(x.Providers))
		for i, s := range x.Providers {
			name, ok := known[s]
			if !ok {
				fieldErr(&fields, "affected_providers", "provider "+strconv.Quote(s)+" does not exist")
			}
			labels[i] = name
		}
		if len(fields) == 0 {
			if err := syncEntities(ctx, tx, x.ID, "provider", x.Providers, labels); err != nil {
				return err
			}
		}
	}
	if types["target"] {
		known, err := names(ctx, tx, `SELECT id::text, name FROM targets WHERE id = ANY($1::uuid[])`, x.Targets)
		if err != nil {
			return err
		}
		labels := make([]string, len(x.Targets))
		missing := false
		for i, s := range x.Targets {
			name, ok := known[s]
			if !ok {
				missing = true
				fieldErr(&fields, "affected_targets", "target "+s+" does not exist")
			}
			labels[i] = name
		}
		if !missing {
			if err := syncEntities(ctx, tx, x.ID, "target", x.Targets, labels); err != nil {
				return err
			}
		}
	}
	if len(fields) > 0 {
		return httpx.Validation("The incident is not valid.", fields...)
	}
	return nil
}

func checkConfidence(v float64, fields *[]contract.ProblemField) {
	if !(v >= 0 && v <= 1) {
		fieldErr(fields, "confidence", "must be between 0 and 1")
	}
}

func (a *API) checkStartedAt(t time.Time, fields *[]contract.ProblemField) {
	if t.After(a.d.Clock().Add(time.Minute)) {
		fieldErr(fields, "started_at", "must not be in the future")
	}
	if t.Year() < 2000 {
		fieldErr(fields, "started_at", "must not be before the year 2000")
	}
}

func visibilityOf(public bool) string {
	if public {
		return visibilityPublic
	}
	return visibilityInternal
}

func (a *API) createIncident(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in IncidentCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	now := a.d.Clock().UTC()
	var fields []contract.ProblemField
	x := incidentRow{ID: uuid.Must(uuid.NewV7()), Category: in.Category, Severity: in.Severity, Impact: in.Impact, Visibility: visibilityOf(in.Public), StartedAt: now}
	var err error
	if x.Title, err = cleanText("title", in.Title, 3, 200); err != nil {
		fieldErr(&fields, "title", "must have 3 to 200 characters on one line")
	}
	if x.Summary, err = cleanBlock("summary", in.Summary, 0, maxMessageLen); err != nil {
		fieldErr(&fields, "summary", "must have at most "+strconv.Itoa(maxMessageLen)+" characters")
	}
	message, err := cleanBlock("message", in.Message, 0, maxMessageLen)
	if err != nil {
		fieldErr(&fields, "message", "must have at most "+strconv.Itoa(maxMessageLen)+" characters")
	}
	if !oneOf(x.Category, incidentCategories) {
		fieldErr(&fields, "category", "must be one of: "+strings.Join(incidentCategories, ", "))
	}
	if !oneOf(x.Severity, severities) {
		fieldErr(&fields, "severity", "must be one of: "+strings.Join(severities, ", "))
	}
	if x.Impact == "" {
		x.Impact = "unknown"
	}
	if !oneOf(x.Impact, incidentImpacts) {
		fieldErr(&fields, "impact", "must be one of: "+strings.Join(incidentImpacts, ", "))
	}
	// A new incident is open. Closing it is a status change with its own
	// timeline entry.
	open := incidentStatuses[:4]
	if !oneOf(in.Status, open) {
		fieldErr(&fields, "status", "must be one of: "+strings.Join(open, ", "))
	}
	if in.Confidence != nil {
		checkConfidence(*in.Confidence, &fields)
		x.Confidence = *in.Confidence
	}
	if in.StartedAt != nil {
		x.StartedAt = in.StartedAt.UTC()
		a.checkStartedAt(x.StartedAt, &fields)
	}
	x.Countries = cleanCountries(in.AffectedCountries, &fields)
	x.ASNs = cleanASNs(in.AffectedASNs, &fields)
	x.Providers = cleanSlugs(in.AffectedProviders, &fields)
	x.Targets = cleanTargetIDs(in.AffectedTargets, &fields)
	if len(fields) > 0 {
		return httpx.Validation("The incident is not valid.", fields...)
	}
	x.Status = "suspected"
	x.setStatus(in.Status, now)
	if message == "" {
		message = "Incident created manually."
	}
	actor := auth.MustIdentity(r)
	var out AdminIncident
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// The sequence may lag behind rows written with an explicit public
		// ID, so a taken number is skipped.
		created := false
		for try := 0; try < 50 && !created; try++ {
			var seq int64
			if err := tx.QueryRow(ctx, `SELECT nextval('incident_public_seq')`).Scan(&seq); err != nil {
				return err
			}
			x.PublicID = fmt.Sprintf("NP-%d-%06d", now.Year(), seq)
			tag, err := tx.Exec(ctx, `INSERT INTO incidents (id, public_id, title, summary, category, status, severity, impact, confidence, visibility, origin,
					started_at, detected_at, confirmed_at, recovering_since, updated_at, affected_countries, affected_asns, affected_providers, affected_targets, created_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'manual', $11, $12, $13, $14, $12, $15, $16, $17, $18::uuid[], $19)
				ON CONFLICT (public_id) DO NOTHING`,
				x.ID, x.PublicID, x.Title, x.Summary, x.Category, x.Status, x.Severity, x.Impact, x.Confidence, x.Visibility,
				x.StartedAt, now, x.ConfirmedAt, x.RecoveringSince, x.Countries, x.ASNs, x.Providers, x.Targets, actor.UserID)
			if err != nil {
				return err
			}
			created = tag.RowsAffected() == 1
		}
		if !created {
			return httpx.Conflict("No free public ID was found for the incident. Try again.")
		}
		if err := x.syncScope(ctx, tx, map[string]bool{"country": true, "asn": true, "provider": true, "target": true}); err != nil {
			return err
		}
		if _, err := insertIncidentEvent(ctx, tx, x.ID, now, "detected", "", x.Status, message, in.Public, actor.UserID); err != nil {
			return err
		}
		details := x.audit()
		details["public_id"] = x.PublicID
		if err := auth.AuditRequest(ctx, tx, r, "incident.create", "incident", x.ID.String(), details); err != nil {
			return err
		}
		var err error
		out, err = loadIncident(ctx, tx, "i.id = $1", x.ID)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

// staleTexts names the key forms in analysis that a cleaned analysis makes
// stale: those of the English lists it changes. They would phrase the old
// sentences.
func staleTexts(clean []byte, stored contract.IncidentAnalysis) []string {
	var c contract.IncidentAnalysis
	if err := json.Unmarshal(clean, &c); err != nil {
		return []string{"observations_text", "hypotheses_text"}
	}
	var out []string
	if !slices.Equal(c.Observations, stored.Observations) {
		out = append(out, "observations_text")
	}
	if !slices.Equal(c.Hypotheses, stored.Hypotheses) {
		out = append(out, "hypotheses_text")
	}
	return out
}

func cleanAnalysis(in *contract.IncidentAnalysis, fields *[]contract.ProblemField) []byte {
	list := func(name string, items []string) []string {
		out := []string{}
		if len(items) > 50 {
			fieldErr(fields, "analysis."+name, "accepts at most 50 entries")
			return out
		}
		for _, s := range items {
			s = strings.TrimSpace(s)
			if n := len([]rune(s)); n == 0 || n > 2000 || hasControl(s, true) {
				fieldErr(fields, "analysis."+name, "entries must have 1 to 2000 characters")
				return out
			}
			out = append(out, s)
		}
		return out
	}
	clean := contract.IncidentAnalysis{Observations: list("observations", in.Observations), Hypotheses: list("hypotheses", in.Hypotheses),
		Explanation: list("explanation", in.Explanation)}
	if in.ConfirmedCause != nil {
		s := strings.TrimSpace(*in.ConfirmedCause)
		if n := len([]rune(s)); n == 0 || n > 2000 || hasControl(s, true) {
			fieldErr(fields, "analysis.confirmed_cause", "must have 1 to 2000 characters or be null")
		}
		clean.ConfirmedCause = &s
	}
	b, _ := json.Marshal(clean)
	return b
}

func (a *API) patchIncident(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	cond, arg, err := incidentKey(r)
	if err != nil {
		return err
	}
	var in IncidentPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	message, err := cleanBlock("message", in.Message, 0, maxMessageLen)
	if err != nil {
		return err
	}
	now := a.d.Clock().UTC()
	actor := auth.MustIdentity(r)
	var out AdminIncident
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		old, err := lockIncident(ctx, tx, cond, arg)
		if err != nil {
			return err
		}
		x := old
		var fields []contract.ProblemField
		if in.Title != nil {
			if x.Title, err = cleanText("title", *in.Title, 3, 200); err != nil {
				fieldErr(&fields, "title", "must have 3 to 200 characters on one line")
			}
		}
		if in.Summary != nil {
			if x.Summary, err = cleanBlock("summary", *in.Summary, 0, maxMessageLen); err != nil {
				fieldErr(&fields, "summary", "must have at most "+strconv.Itoa(maxMessageLen)+" characters")
			}
		}
		if in.Category != nil {
			if x.Category = *in.Category; !oneOf(x.Category, incidentCategories) {
				fieldErr(&fields, "category", "must be one of: "+strings.Join(incidentCategories, ", "))
			}
		}
		if in.Severity != nil {
			if x.Severity = *in.Severity; !oneOf(x.Severity, severities) {
				fieldErr(&fields, "severity", "must be one of: "+strings.Join(severities, ", "))
			}
		}
		if in.Impact != nil {
			if x.Impact = *in.Impact; !oneOf(x.Impact, incidentImpacts) {
				fieldErr(&fields, "impact", "must be one of: "+strings.Join(incidentImpacts, ", "))
			}
		}
		if in.Confidence != nil {
			checkConfidence(*in.Confidence, &fields)
			x.Confidence = *in.Confidence
		}
		if in.Public != nil {
			x.Visibility = visibilityOf(*in.Public)
		}
		if in.StartedAt != nil {
			x.StartedAt = in.StartedAt.UTC()
			a.checkStartedAt(x.StartedAt, &fields)
		}
		scope := map[string]bool{}
		if in.AffectedCountries != nil {
			x.Countries, scope["country"] = cleanCountries(*in.AffectedCountries, &fields), true
		}
		if in.AffectedASNs != nil {
			x.ASNs, scope["asn"] = cleanASNs(*in.AffectedASNs, &fields), true
		}
		if in.AffectedProviders != nil {
			x.Providers, scope["provider"] = cleanSlugs(*in.AffectedProviders, &fields), true
		}
		if in.AffectedTargets != nil {
			x.Targets, scope["target"] = cleanTargetIDs(*in.AffectedTargets, &fields), true
		}
		var analysis []byte
		if in.Analysis != nil {
			analysis = cleanAnalysis(in.Analysis, &fields)
		}
		if in.Status != nil && !oneOf(*in.Status, incidentStatuses) {
			fieldErr(&fields, "status", "must be one of: "+strings.Join(incidentStatuses, ", "))
		}
		if len(fields) > 0 {
			return httpx.Validation("The incident was not changed.", fields...)
		}
		if in.Status != nil && *in.Status != old.Status {
			x.setStatus(*in.Status, now)
		}
		if x.ResolvedAt != nil && x.StartedAt.After(*x.ResolvedAt) {
			return httpx.Validation("The incident was not changed.", httpx.Field("started_at", "must not be after the time the incident was resolved"))
		}
		diff := auth.Diff(old.audit(), x.audit())
		var drop []string
		if analysis != nil {
			var before []byte
			if err := tx.QueryRow(ctx, `SELECT analysis FROM incidents WHERE id = $1`, x.ID).Scan(&before); err != nil {
				return err
			}
			var b contract.IncidentAnalysis
			_ = json.Unmarshal(before, &b)
			drop = staleTexts(analysis, b)
			b.ObservationsText, b.HypothesesText = nil, nil
			bb, _ := httpx.Encode(b)
			if string(bb) != string(analysis) {
				diff["analysis"] = map[string]any{"from": json.RawMessage(bb), "to": json.RawMessage(analysis)}
			}
		}
		if len(diff) == 0 {
			out, err = loadIncident(ctx, tx, "i.id = $1", x.ID)
			return err
		}
		if x.Title != old.Title {
			drop = append(drop, "title_text")
		}
		if x.Summary != old.Summary {
			drop = append(drop, "summary_text")
		}
		if err := x.store(ctx, tx, analysis, drop, now); err != nil {
			return err
		}
		if err := x.syncScope(ctx, tx, scope); err != nil {
			return err
		}
		eventPublic := x.Visibility == visibilityPublic
		if in.EventPublic != nil {
			eventPublic = *in.EventPublic
		}
		if x.Status != old.Status {
			if _, err := insertIncidentEvent(ctx, tx, x.ID, now, statusEventKind(old.Status, x.Status), old.Status, x.Status, message, eventPublic, actor.UserID); err != nil {
				return err
			}
			message = ""
		}
		if x.Severity != old.Severity {
			if _, err := insertIncidentEvent(ctx, tx, x.ID, now, "severity_change", old.Severity, x.Severity, message, eventPublic, actor.UserID); err != nil {
				return err
			}
		}
		if err := auth.AuditRequest(ctx, tx, r, "incident.update", "incident", x.ID.String(), diff); err != nil {
			return err
		}
		out, err = loadIncident(ctx, tx, "i.id = $1", x.ID)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) addIncidentEvent(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	cond, arg, err := incidentKey(r)
	if err != nil {
		return err
	}
	var in IncidentEventCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Kind == "" {
		in.Kind = "note"
	}
	var fields []contract.ProblemField
	minLen := 0
	switch in.Kind {
	case "note":
		minLen = 1
		if in.Status != "" {
			fieldErr(&fields, "status", "is only allowed with kind status_change")
		}
	case "status_change":
		if !oneOf(in.Status, incidentStatuses) {
			fieldErr(&fields, "status", "must be one of: "+strings.Join(incidentStatuses, ", "))
		}
	default:
		fieldErr(&fields, "kind", "must be one of: note, status_change")
	}
	message, err := cleanBlock("message", in.Message, minLen, maxMessageLen)
	if err != nil {
		fieldErr(&fields, "message", "must have "+strconv.Itoa(minLen)+" to "+strconv.Itoa(maxMessageLen)+" characters")
	}
	if len(fields) > 0 {
		return httpx.Validation("The timeline entry is not valid.", fields...)
	}
	now := a.d.Clock().UTC()
	actor := auth.MustIdentity(r)
	var out AdminIncidentEvent
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		old, err := lockIncident(ctx, tx, cond, arg)
		if err != nil {
			return err
		}
		x := old
		if in.Kind == "note" {
			public := in.Public != nil && *in.Public
			if out, err = insertIncidentEvent(ctx, tx, x.ID, now, "note", "", "", message, public, actor.UserID); err != nil {
				return err
			}
			if err := x.store(ctx, tx, nil, nil, now); err != nil {
				return err
			}
			return auth.AuditRequest(ctx, tx, r, "incident.note", "incident", x.ID.String(), map[string]any{"event_id": out.ID, "public": public})
		}
		if in.Status == old.Status {
			return httpx.Conflict("The incident already has the status " + old.Status + ".")
		}
		x.setStatus(in.Status, now)
		if err := x.store(ctx, tx, nil, nil, now); err != nil {
			return err
		}
		public := x.Visibility == visibilityPublic
		if in.Public != nil {
			public = *in.Public
		}
		if out, err = insertIncidentEvent(ctx, tx, x.ID, now, statusEventKind(old.Status, x.Status), old.Status, x.Status, message, public, actor.UserID); err != nil {
			return err
		}
		diff := auth.Diff(old.audit(), x.audit())
		diff["event_id"] = out.ID
		return auth.AuditRequest(ctx, tx, r, "incident.status", "incident", x.ID.String(), diff)
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}
