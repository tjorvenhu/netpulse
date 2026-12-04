package intel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagIntelligence = "Intelligence"

var (
	anomalyStatuses = []string{"open", "closed", "dismissed"}
	anomalyScopes   = []string{"target", "provider", "asn", "country", "region", "prefix", "global"}
)

// settingsPrefix selects the system_settings rows shown as intelligence settings.
const settingsPrefix = "intelligence."

// Anomaly is one row of anomalies.
type Anomaly struct {
	ID          string        `json:"id"`
	DetectedAt  contract.Time `json:"detected_at"`
	WindowStart contract.Time `json:"window_start"`
	WindowEnd   contract.Time `json:"window_end"`
	Kind        string        `json:"kind"`
	Metric      string        `json:"metric"`
	ScopeType   string        `json:"scope_type"`
	ScopeID     string        `json:"scope_id"`
	// ScopeLabel is the name of the target for the scope type target, else null.
	ScopeLabel        *string         `json:"scope_label"`
	Dimension         contract.Object `json:"dimension"`
	Observed          *float64        `json:"observed"`
	Baseline          *float64        `json:"baseline"`
	Deviation         *float64        `json:"deviation"`
	Severity          string          `json:"severity"`
	NodesAffected     int             `json:"nodes_affected"`
	NodesObserving    int             `json:"nodes_observing"`
	ASNsAffected      int             `json:"asns_affected"`
	CountriesAffected int             `json:"countries_affected"`
	Status            string          `json:"status"`
	ClosedAt          *contract.Time  `json:"closed_at"`
	IncidentID        *string         `json:"incident_id"`
	IncidentPublicID  *string         `json:"incident_public_id"`
	Fingerprint       string          `json:"fingerprint"`
	Details           contract.Object `json:"details"`
}

// AnomalyGroup counts the open anomalies of one kind and scope type.
type AnomalyGroup struct {
	Kind      string `json:"kind"`
	ScopeType string `json:"scope_type"`
	Count     int    `json:"count"`
	// Unattached of them belong to no incident yet.
	Unattached       int           `json:"unattached"`
	OldestDetectedAt contract.Time `json:"oldest_detected_at"`
}

// CorrelationActivity holds the newest traces the engine left in the tables.
// A null means that there is no such row.
type CorrelationActivity struct {
	LastAnomalyDetectedAt  *contract.Time `json:"last_anomaly_detected_at"`
	LastAnomalyClosedAt    *contract.Time `json:"last_anomaly_closed_at"`
	LastIncidentDetectedAt *contract.Time `json:"last_incident_detected_at"`
	LastAutomaticEventAt   *contract.Time `json:"last_automatic_event_at"`
	LastEvidenceAt         *contract.Time `json:"last_evidence_at"`
}

// CorrelationSetting is a stored setting of the intelligence engine.
type CorrelationSetting struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt contract.Time   `json:"updated_at"`
	UpdatedBy *string         `json:"updated_by"`
}

// Correlation is GET /correlation: what the tables hold about the anomaly
// detection and the correlator.
type Correlation struct {
	OpenAnomalies       []AnomalyGroup `json:"open_anomalies"`
	OpenAnomaliesTotal  int            `json:"open_anomalies_total"`
	UnattachedAnomalies int            `json:"unattached_anomalies"`
	// IncidentsByStatus has every status, also those without an incident.
	IncidentsByStatus map[string]int       `json:"incidents_by_status"`
	OpenIncidents     int                  `json:"open_incidents"`
	Activity          CorrelationActivity  `json:"activity"`
	Settings          []CorrelationSetting `json:"settings"`
	// Notes say what this response cannot show.
	Notes []string `json:"notes"`
}

// ExternalStatusEvent is an entry of an official status page.
type ExternalStatusEvent struct {
	ID           string         `json:"id"`
	ProviderID   string         `json:"provider_id"`
	Provider     string         `json:"provider"`
	ProviderName string         `json:"provider_name"`
	ExternalID   string         `json:"external_id"`
	Title        string         `json:"title"`
	Status       string         `json:"status"`
	Impact       string         `json:"impact"`
	URL          string         `json:"url"`
	StartedAt    *contract.Time `json:"started_at"`
	ResolvedAt   *contract.Time `json:"resolved_at"`
	UpdatedAt    contract.Time  `json:"updated_at"`
}

func (a *API) mountIntelligence(rt *httpx.Router) {
	route(rt, "GET", "/anomalies", auth.PermIncidentsRead, a.listAnomalies, httpx.Doc{Summary: "List anomalies", Tag: tagIntelligence,
		Query: []string{"status", "kind", "severity", "scope_type", "target", "country", "asn", "incident", "attached", "from", "to", "sort", "limit", "cursor"},
		Sort:  anomalySorts.Values(), SortDefault: anomalySorts.Default, Response: []Anomaly{}})
	route(rt, "GET", "/correlation", auth.PermIncidentsRead, a.getCorrelation, httpx.Doc{Summary: "State of anomaly detection and correlation as the tables show it",
		Tag: tagIntelligence, Response: Correlation{}})
	route(rt, "GET", "/external-status", auth.PermIncidentsRead, a.listExternalStatus, httpx.Doc{Summary: "List entries of official status pages", Tag: tagIntelligence,
		Query: []string{"provider", "status", "resolved", "from", "to", "q", "sort", "limit", "cursor"},
		Sort:  externalSorts.Values(), SortDefault: externalSorts.Default, Response: []ExternalStatusEvent{}})
}

const anomalyColumns = `a.id::text, a.detected_at, a.window_start, a.window_end, a.kind, a.metric, a.scope_type, a.scope_id, t.name, a.dimension,
	a.observed, a.baseline, a.deviation, a.severity, a.nodes_affected, a.nodes_observing, a.asns_affected, a.countries_affected, a.status, a.closed_at,
	a.incident_id::text, i.public_id, a.fingerprint, a.details`

const anomalyFrom = `
	FROM anomalies a LEFT JOIN incidents i ON i.id = a.incident_id
	LEFT JOIN targets t ON a.scope_type = 'target' AND t.id::text = a.scope_id`

// anomalySorts are the orders of GET /anomalies. Severity and status sort by
// their rank, not alphabetically.
var anomalySorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"detected_at":     {Expr: "a.detected_at", Kind: httpx.KeyTime},
		"window_start":    {Expr: "a.window_start", Kind: httpx.KeyTime},
		"closed_at":       {Expr: "a.closed_at", Kind: httpx.KeyTime, Nullable: true},
		"severity":        {Expr: rankExpr("a.severity", severities), Kind: httpx.KeyInt},
		"status":          {Expr: rankExpr("a.status", anomalyStatuses), Kind: httpx.KeyInt},
		"kind":            {Expr: "a.kind", Kind: httpx.KeyText},
		"scope_type":      {Expr: "a.scope_type", Kind: httpx.KeyText},
		"deviation":       {Expr: "a.deviation", Kind: httpx.KeyFloat, Nullable: true},
		"nodes_affected":  {Expr: "a.nodes_affected::bigint", Kind: httpx.KeyInt},
		"asns_affected":   {Expr: "a.asns_affected::bigint", Kind: httpx.KeyInt},
		"nodes_observing": {Expr: "a.nodes_observing::bigint", Kind: httpx.KeyInt},
	},
	Default: "-detected_at",
	ID:      "a.id",
	IDKind:  httpx.KeyUUID,
}

// queryAnomalies selects anomalies with a WHERE clause built by conds and
// returns up to limit rows in the order of k, newest first without k. keys
// holds the sort key of each row when k is given.
func queryAnomalies(ctx context.Context, q auth.Querier, c *conds, k *httpx.Keyset, limit int) (out []Anomaly, keys []any, err error) {
	cols, order := anomalyColumns, "a.detected_at DESC, a.id DESC"
	if k != nil {
		cols, order = anomalyColumns+", "+k.Expr(), k.OrderBy()
	}
	rows, err := q.Query(ctx, `SELECT `+cols+anomalyFrom+c.where()+` ORDER BY `+order+` LIMIT `+c.arg(limit), c.args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out = []Anomaly{}
	for rows.Next() {
		var x Anomaly
		dst := []any{&x.ID, &x.DetectedAt, &x.WindowStart, &x.WindowEnd, &x.Kind, &x.Metric, &x.ScopeType, &x.ScopeID, &x.ScopeLabel, &x.Dimension,
			&x.Observed, &x.Baseline, &x.Deviation, &x.Severity, &x.NodesAffected, &x.NodesObserving, &x.ASNsAffected, &x.CountriesAffected, &x.Status,
			&x.ClosedAt, &x.IncidentID, &x.IncidentPublicID, &x.Fingerprint, &x.Details}
		if k != nil {
			key := k.NewKey()
			dst, keys = append(dst, key), append(keys, key)
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, nil, err
		}
		out = append(out, x)
	}
	return out, keys, rows.Err()
}

func (a *API) listAnomalies(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	statuses := q.Enums("status", anomalyStatuses...)
	kinds := q.Strings("kind")
	sev := q.Enums("severity", severities...)
	scopes := q.Enums("scope_type", anomalyScopes...)
	targets := q.UUIDs("target")
	countries := q.Countries("country")
	asns := q.Int64s("asn", 1, 4294967295)
	incident := q.UUID("incident")
	attached := q.Bool("attached")
	from, to := q.Time("from"), q.Time("to")
	k := q.Keyset(anomalySorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(statuses) > 0 {
		c.add("a.status = ANY(?)", statuses)
	}
	if len(kinds) > 0 {
		c.add("a.kind = ANY(?)", kinds)
	}
	if len(sev) > 0 {
		c.add("a.severity = ANY(?)", sev)
	}
	if len(scopes) > 0 {
		c.add("a.scope_type = ANY(?)", scopes)
	}
	if len(targets) > 0 {
		ids := make([]string, len(targets))
		for i, t := range targets {
			ids[i] = t.String()
		}
		c.add("a.scope_type = 'target' AND a.scope_id = ANY(?::text[])", ids)
	}
	// A country matches as the scope of the anomaly and as the country of the
	// observing nodes in its dimension.
	if len(countries) > 0 {
		c.add("((a.scope_type = 'country' AND upper(a.scope_id) = ANY(?::text[])) OR upper(a.dimension->>'node_country') = ANY(?::text[]))", countries, countries)
	}
	if len(asns) > 0 {
		ids := make([]string, len(asns))
		for i, n := range asns {
			ids[i] = strconv.FormatInt(n, 10)
		}
		c.add("a.scope_type = 'asn' AND a.scope_id = ANY(?::text[])", ids)
	}
	if incident != nil {
		c.add("a.incident_id = ?", *incident)
	}
	if attached != nil {
		if *attached {
			c.add("a.incident_id IS NOT NULL")
		} else {
			c.add("a.incident_id IS NULL")
		}
	}
	if from != nil {
		c.add("a.detected_at >= ?", *from)
	}
	if to != nil {
		c.add("a.detected_at < ?", *to)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	out, keys, err := queryAnomalies(r.Context(), pool, c, &k, limit+1)
	if err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getCorrelation(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := Correlation{OpenAnomalies: []AnomalyGroup{}, IncidentsByStatus: map[string]int{}, Settings: []CorrelationSetting{}}

	rows, err := pool.Query(ctx, `SELECT kind, scope_type, count(*), count(*) FILTER (WHERE incident_id IS NULL), min(detected_at)
		FROM anomalies WHERE status = 'open' GROUP BY kind, scope_type ORDER BY count(*) DESC, kind, scope_type LIMIT 500`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g AnomalyGroup
		if err := rows.Scan(&g.Kind, &g.ScopeType, &g.Count, &g.Unattached, &g.OldestDetectedAt); err != nil {
			rows.Close()
			return err
		}
		out.OpenAnomalies = append(out.OpenAnomalies, g)
		out.OpenAnomaliesTotal += g.Count
		out.UnattachedAnomalies += g.Unattached
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, s := range incidentStatuses {
		out.IncidentsByStatus[s] = 0
	}
	rows, err = pool.Query(ctx, `SELECT status, count(*) FROM incidents GROUP BY status`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			rows.Close()
			return err
		}
		out.IncidentsByStatus[s] = n
		if !closedStatus(s) {
			out.OpenIncidents += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	if err := pool.QueryRow(ctx, `SELECT (SELECT max(detected_at) FROM anomalies), (SELECT max(closed_at) FROM anomalies),
		(SELECT max(detected_at) FROM incidents WHERE origin = 'automatic'),
		(SELECT max(at) FROM incident_events WHERE actor_user_id IS NULL),
		(SELECT max(at) FROM incident_evidence WHERE kind <> 'manual')`).Scan(&out.Activity.LastAnomalyDetectedAt, &out.Activity.LastAnomalyClosedAt,
		&out.Activity.LastIncidentDetectedAt, &out.Activity.LastAutomaticEventAt, &out.Activity.LastEvidenceAt); err != nil {
		return err
	}

	rows, err = pool.Query(ctx, `SELECT key, value, updated_at, updated_by::text FROM system_settings WHERE key LIKE $1 ORDER BY key LIMIT 200`, settingsPrefix+"%")
	if err != nil {
		return err
	}
	for rows.Next() {
		var s CorrelationSetting
		var value []byte
		if err := rows.Scan(&s.Key, &value, &s.UpdatedAt, &s.UpdatedBy); err != nil {
			rows.Close()
			return err
		}
		s.Value = value
		out.Settings = append(out.Settings, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	out.Notes = []string{
		"The schema has no table of correlation rules. The rules are part of the intelligence engine and cannot be listed here.",
		"The activity timestamps are the newest rows the engine wrote. They do not tell whether the engine is running now.",
	}
	if len(out.Settings) == 0 {
		out.Notes = append(out.Notes, "No setting with a key starting with \""+settingsPrefix+"\" is stored. The engine then uses its built-in values, which this API does not know.")
	}
	return httpx.OK(w, out, a.d.Meta())
}

// externalSorts are the orders of GET /external-status.
var externalSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"updated_at":  {Expr: "e.updated_at", Kind: httpx.KeyTime},
		"started_at":  {Expr: "e.started_at", Kind: httpx.KeyTime, Nullable: true},
		"resolved_at": {Expr: "e.resolved_at", Kind: httpx.KeyTime, Nullable: true},
		"provider":    {Expr: "p.slug::text", Kind: httpx.KeyText},
		"title":       {Expr: "e.title", Kind: httpx.KeyText},
		"status":      {Expr: "e.status", Kind: httpx.KeyText},
		"impact":      {Expr: "e.impact", Kind: httpx.KeyText},
	},
	Default: "-updated_at",
	ID:      "e.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) listExternalStatus(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	providers := q.Strings("provider")
	statuses := q.Strings("status")
	resolved := q.Bool("resolved")
	from, to := q.Time("from"), q.Time("to")
	term := q.String("q")
	k := q.Keyset(externalSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(providers) > 0 {
		c.add("lower(p.slug::text) IN (SELECT lower(s) FROM unnest(?::text[]) AS s)", providers)
	}
	if len(statuses) > 0 {
		c.add("e.status = ANY(?)", statuses)
	}
	if resolved != nil {
		if *resolved {
			c.add("e.resolved_at IS NOT NULL")
		} else {
			c.add("e.resolved_at IS NULL")
		}
	}
	// from and to select the entries that were ongoing in the window.
	if from != nil {
		c.add("coalesce(e.resolved_at, 'infinity') >= ?", *from)
	}
	if to != nil {
		c.add("coalesce(e.started_at, e.updated_at) < ?", *to)
	}
	if term != "" {
		c.add(`e.title ILIKE ? ESCAPE '\'`, like(term))
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT e.id::text, p.id::text, p.slug::text, p.name, e.external_id, e.title, e.status, e.impact, e.url,
		e.started_at, e.resolved_at, e.updated_at, `+k.Expr()+`
		FROM external_status_events e JOIN providers p ON p.id = e.provider_id`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []ExternalStatusEvent{}
	var keys []any
	for rows.Next() {
		var x ExternalStatusEvent
		key := k.NewKey()
		if err := rows.Scan(&x.ID, &x.ProviderID, &x.Provider, &x.ProviderName, &x.ExternalID, &x.Title, &x.Status, &x.Impact, &x.URL,
			&x.StartedAt, &x.ResolvedAt, &x.UpdatedAt, key); err != nil {
			return err
		}
		out, keys = append(out, x), append(keys, key)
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
