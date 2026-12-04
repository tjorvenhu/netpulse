package publicapi

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Only incidents with visibility 'public' leave this API. Every incident
// query of the package goes through queryIncidents, which adds the condition.
const (
	incidentColumns = `i.id::text, i.public_id, i.title, i.category, i.status, i.severity, i.impact,
		round(i.confidence::numeric, 2)::float8, i.started_at, i.updated_at, i.resolved_at,
		i.affected_countries::text[], i.affected_asns, i.affected_providers, i.nodes_affected, i.nodes_observing, i.asns_affected,
		i.analysis->'title_text'`
	incidentPublic  = `i.visibility = 'public'`
	incidentOpen    = `i.status NOT IN ('resolved', 'false_positive')`
	incidentBySever = `array_position(ARRAY['critical','major','moderate','minor','informational'], i.severity), i.started_at DESC, i.id DESC`
	incidentByStart = `i.started_at DESC, i.id DESC`
)

var (
	incidentStatuses   = []string{"suspected", "investigating", "confirmed", "monitoring", "resolved", "false_positive"}
	severities         = []string{"informational", "minor", "moderate", "major", "critical"}
	incidentCategories = []string{"global_internet_outage", "regional_internet_outage", "isp_outage", "cloud_region_outage",
		"datacenter_connectivity", "dns_resolver_outage", "authoritative_dns_issue", "cdn_degradation", "routing_anomaly",
		"ipv6_connectivity", "ipv4_connectivity", "tls_infrastructure", "service_outage", "elevated_latency", "packet_loss",
		"potential_bgp_hijack", "measurement_infrastructure"}
)

func severityRank(s string) int {
	for i, v := range severities {
		if v == s {
			return i
		}
	}
	return -1
}

func incidentDest(s *contract.IncidentSummary) []any {
	return []any{&s.ID, &s.PublicID, &s.Title, &s.Category, &s.Status, &s.Severity, &s.Impact, &s.Confidence, &s.StartedAt,
		&s.UpdatedAt, &s.ResolvedAt, &s.AffectedCountries, &s.AffectedASNs, &s.AffectedProviders, &s.NodesAffected, &s.NodesObserving, &s.ASNsAffected,
		&s.TitleText}
}

// queryIncidents lists public incidents. where may be "" and uses the alias i.
func (a *API) queryIncidents(ctx context.Context, where, order string, limit int, args ...any) ([]contract.IncidentSummary, error) {
	sql := `SELECT ` + incidentColumns + ` FROM incidents i WHERE ` + incidentPublic
	if where != "" {
		sql += ` AND ` + where
	}
	sql += ` ORDER BY ` + order + fmt.Sprintf(` LIMIT %d`, limit)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("publicapi: query incidents: %w", err)
	}
	defer rows.Close()
	var out []contract.IncidentSummary
	for rows.Next() {
		var s contract.IncidentSummary
		if err := rows.Scan(incidentDest(&s)...); err != nil {
			return nil, fmt.Errorf("publicapi: scan incident: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// queryIncidentsKeyed is queryIncidents in the order of k, with the sort key
// of every row for the cursor.
func (a *API) queryIncidentsKeyed(ctx context.Context, where string, k httpx.Keyset, limit int, args ...any) ([]contract.IncidentSummary, []any, error) {
	sql := `SELECT ` + incidentColumns + `, ` + k.Expr() + ` FROM incidents i WHERE ` + incidentPublic
	if where != "" {
		sql += ` AND ` + where
	}
	sql += ` ORDER BY ` + k.OrderBy() + fmt.Sprintf(` LIMIT %d`, limit)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("publicapi: query incidents: %w", err)
	}
	defer rows.Close()
	var out []contract.IncidentSummary
	var keys []any
	for rows.Next() {
		var s contract.IncidentSummary
		key := k.NewKey()
		if err := rows.Scan(append(incidentDest(&s), key)...); err != nil {
			return nil, nil, fmt.Errorf("publicapi: scan incident: %w", err)
		}
		out, keys = append(out, s), append(keys, key)
	}
	return out, keys, rows.Err()
}

// openIncidents returns the open public incidents, most severe first.
func (a *API) openIncidents(ctx context.Context) ([]contract.IncidentSummary, error) {
	v, err := a.cache.Do(ctx, "~open-incidents", 5*time.Second, func(ctx context.Context) (any, error) {
		return a.queryIncidents(ctx, incidentOpen, incidentBySever, 200)
	})
	if err != nil {
		return nil, err
	}
	return v.([]contract.IncidentSummary), nil
}

var incidentListParams = []string{"status", "severity", "category", "country", "asn", "from", "to", "sort", "limit", "cursor"}

// incidentSorts is the whitelist of ?sort= on GET /incidents. severity sorts
// by rank (informational lowest), so -severity puts critical first.
var incidentSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"started_at":     {Expr: "i.started_at", Kind: httpx.KeyTime},
		"updated_at":     {Expr: "i.updated_at", Kind: httpx.KeyTime},
		"resolved_at":    {Expr: "i.resolved_at", Kind: httpx.KeyTime, Nullable: true},
		"severity":       {Expr: "array_position(ARRAY['informational','minor','moderate','major','critical'], i.severity)", Kind: httpx.KeyInt},
		"status":         {Expr: "i.status", Kind: httpx.KeyText},
		"title":          {Expr: "i.title", Kind: httpx.KeyText},
		"nodes_affected": {Expr: "i.nodes_affected", Kind: httpx.KeyInt},
		"asns_affected":  {Expr: "i.asns_affected", Kind: httpx.KeyInt},
	},
	Default: "-started_at",
	ID:      "i.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) incidentList(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needPool(); err != nil {
		return httpx.Result{}, err
	}
	q := httpx.Q(r)
	statuses := q.Enums("status", incidentStatuses...)
	sev := q.Enums("severity", severities...)
	cats := q.Enums("category", incidentCategories...)
	countries := q.Countries("country")
	asns := q.Int64s("asn", 1, 4294967295)
	from, to := q.Time("from"), q.Time("to")
	limit, cursor := q.Page()
	k := q.Keyset(incidentSorts)
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	addQ := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		conds = append(conds, cond)
	}
	if len(statuses) > 0 {
		add("i.status = ANY($%d)", statuses)
	}
	if len(sev) > 0 {
		add("i.severity = ANY($%d)", sev)
	}
	if len(cats) > 0 {
		add("i.category = ANY($%d)", cats)
	}
	if len(countries) > 0 {
		add("i.affected_countries && $%d::text[]", countries)
	}
	if len(asns) > 0 {
		add("i.affected_asns && $%d::bigint[]", asns)
	}
	if from != nil {
		add("coalesce(i.resolved_at, 'infinity') >= $%d", *from)
	}
	if to != nil {
		add("i.started_at < $%d", *to)
	}
	if cursor != "" {
		if err := k.After(cursor, addQ); err != nil {
			return httpx.Result{}, err
		}
	}
	list, keys, err := a.queryIncidentsKeyed(ctx, strings.Join(conds, " AND "), k, limit+1, args...)
	if err != nil {
		return httpx.Result{}, err
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		next = k.Cursor(keys[limit-1], uuid.MustParse(list[limit-1].ID))
	}
	page := httpx.NextPage(limit, next, nil)
	return httpx.Result{Data: list, Meta: a.meta(a.now()), Page: &page}, nil
}

// evidenceStringKeys are the keys of incident_evidence.data whose string
// values are passed on. Everything else that is not a number or a boolean is
// dropped: evidence is written by the detection engine for operators and may
// name nodes.
var evidenceStringKeys = map[string]bool{"metric": true, "unit": true, "kind": true, "rpki": true, "country": true,
	"provider": true, "status": true, "ip_version": true, "error_class": true}

// evidenceKinds are the kinds of evidence that describe aggregates. manual,
// diagnostic_result and node_dropout describe single nodes or are operator
// text and stay internal.
var evidenceKinds = []string{"anomaly", "measurement_summary", "bgp_event", "traceroute_change", "external_status"}

func publicEvidenceData(raw []byte) contract.Object {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := map[string]json.RawMessage{}
	for k, v := range in {
		var f float64
		var b bool
		var s string
		switch {
		case json.Unmarshal(v, &f) == nil, json.Unmarshal(v, &b) == nil:
			out[k] = v
		case evidenceStringKeys[k] && json.Unmarshal(v, &s) == nil:
			out[k] = v
		}
	}
	return contract.ObjectOf(out)
}

// signalShown is true for an evidence row e whose external signal may be
// shown publicly: the signal still exists, its source is enabled, and it
// carries the attribution its terms require. Switching a source off hides
// its signals and the evidence that names them.
const signalShown = `EXISTS (SELECT 1 FROM external_signals s JOIN external_sources src ON src.id = s.source_id
	WHERE s.id::text = e.data->>'signal_id' AND src.enabled AND s.attribution <> '')`

// incidentSignals lists the external signals linked to an incident as
// evidence, each with source, license and attribution.
func incidentSignals(ctx context.Context, pool *pgxpool.Pool, incidentID string) ([]contract.IncidentExternalSignal, error) {
	rows, err := pool.Query(ctx, `SELECT src.name, s.source_id, s.signal_type, s.scope_type, s.scope_name, s.country, s.asn, s.title,
			s.status, s.started_at, s.ended_at, s.url, s.license, src.license_url, s.attribution
		FROM external_signals s JOIN external_sources src ON src.id = s.source_id
		WHERE src.enabled AND s.attribution <> '' AND s.id::text IN (
			SELECT e.data->>'signal_id' FROM incident_evidence e WHERE e.incident_id = $1::uuid AND e.data ? 'signal_id')
		ORDER BY s.started_at, s.id LIMIT 20`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("publicapi: incident external signals: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentExternalSignal, error) {
		var x contract.IncidentExternalSignal
		return x, row.Scan(&x.Source, &x.SourceID, &x.SignalType, &x.ScopeType, &x.ScopeName, &x.Country, &x.ASN, &x.Title,
			&x.Status, &x.StartedAt, &x.EndedAt, &x.URL, &x.License, &x.LicenseURL, &x.Attribution)
	})
	if err != nil {
		return nil, fmt.Errorf("publicapi: incident external signals: %w", err)
	}
	return out, nil
}

func (a *API) incidentDetail(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needPool(); err != nil {
		return httpx.Result{}, err
	}
	key := strings.TrimSpace(r.PathValue("id"))
	if key == "" || len(key) > 64 {
		return httpx.Result{}, httpx.NotFound("Incident")
	}
	cond, arg := "i.public_id = $1", any(key)
	if id, err := uuid.Parse(key); err == nil {
		cond, arg = "i.id = $1", id
	}
	var d contract.IncidentDetail
	var analysis []byte
	var targets []uuid.UUID
	dest := append(incidentDest(&d.IncidentSummary), &d.Summary, &d.DetectedAt, &d.ConfirmedAt, &analysis, &targets)
	err := a.d.Pool.QueryRow(ctx, `SELECT `+incidentColumns+`, i.summary, i.detected_at, i.confirmed_at, i.analysis, i.affected_targets
		FROM incidents i WHERE `+incidentPublic+` AND `+cond, arg).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Result{}, httpx.NotFound("Incident")
	}
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident: %w", err)
	}
	d.SummaryText = contract.DecodeAnalysis(analysis, &d.Analysis)

	rows, err := a.d.Pool.Query(ctx, `SELECT id::text, at, kind, from_value, to_value, message FROM incident_events
		WHERE incident_id = $1 AND public ORDER BY at, id LIMIT 500`, d.ID)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident timeline: %w", err)
	}
	d.Timeline, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentEvent, error) {
		var e contract.IncidentEvent
		return e, row.Scan(&e.ID, &e.At, &e.Kind, &e.FromValue, &e.ToValue, &e.Message)
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident timeline: %w", err)
	}

	rows, err = a.d.Pool.Query(ctx, `SELECT id::text, at, kind, classification, summary, data FROM incident_evidence e
		WHERE incident_id = $1 AND kind = ANY($2) AND (coalesce(data->>'anomaly_kind', '') <> 'external_signal' OR `+signalShown+`)
		ORDER BY at, id LIMIT 200`, d.ID, evidenceKinds)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident evidence: %w", err)
	}
	d.Evidence, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentEvidence, error) {
		var e contract.IncidentEvidence
		var data []byte
		err := row.Scan(&e.ID, &e.At, &e.Kind, &e.Classification, &e.Summary, &data)
		e.Data = publicEvidenceData(data)
		return e, err
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident evidence: %w", err)
	}

	rows, err = a.d.Pool.Query(ctx, `SELECT e.entity_type, e.entity_id, e.label, e.role FROM incident_entities e
		WHERE e.incident_id = $1 AND (e.entity_type <> 'target'
			OR EXISTS (SELECT 1 FROM targets t WHERE t.id::text = e.entity_id AND `+targetPublic+`))
		ORDER BY e.entity_type, e.entity_id LIMIT 200`, d.ID)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident entities: %w", err)
	}
	d.Entities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentEntity, error) {
		var e contract.IncidentEntity
		return e, row.Scan(&e.Type, &e.ID, &e.Label, &e.Role)
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident entities: %w", err)
	}

	now := a.now()
	end := now
	if d.ResolvedAt != nil {
		end = d.ResolvedAt.Time
	}
	rows, err = a.d.Pool.Query(ctx, `SELECT p.name, e.title, e.status, e.url, e.updated_at FROM external_status_events e
		JOIN providers p ON p.id = e.provider_id
		WHERE p.slug::text = ANY($1::text[]) AND coalesce(e.started_at, e.updated_at) <= $3 AND (e.resolved_at IS NULL OR e.resolved_at >= $2)
		ORDER BY e.updated_at DESC LIMIT 20`, d.AffectedProviders, d.StartedAt.Time, end)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident external status: %w", err)
	}
	d.ExternalStatus, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.IncidentExternalStatus, error) {
		var e contract.IncidentExternalStatus
		return e, row.Scan(&e.Provider, &e.Title, &e.Status, &e.URL, &e.UpdatedAt)
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: incident external status: %w", err)
	}

	d.ExternalSignals, err = incidentSignals(ctx, a.d.Pool, d.ID)
	if err != nil {
		return httpx.Result{}, err
	}

	m := a.meta(now)
	if a.ch.Ready() && (len(targets) > 0 || len(d.AffectedCountries) > 0) {
		f := chq.Filter{Targets: targets}
		if len(targets) == 0 {
			f.Countries = d.AffectedCountries
		}
		tr := httpx.TimeRange{From: d.StartedAt.Add(-time.Hour), To: end.Add(time.Hour)}
		if tr.To.After(now) {
			tr.To = now
		}
		if tr.Span() > 0 && tr.Span() <= 90*day {
			minNodes := 0
			if len(f.Countries) > 0 {
				view, err := a.nodeView(ctx)
				if err != nil {
					return httpx.Result{}, err
				}
				minNodes = minNodesFor(view.Gate, scope{countries: f.Countries})
			}
			res, err := a.metricSeries(ctx, now, tr, f, false, minNodes, "availability", "latency")
			if err != nil {
				return httpx.Result{}, err
			}
			d.Charts = res.Series
			cov := res.Total.Coverage()
			m.Coverage = &cov
			fr, err := a.freshness(ctx, now)
			if err != nil {
				return httpx.Result{}, err
			}
			m.Freshness = &fr
		}
	}
	return httpx.Result{Data: d, Meta: m}, nil
}

type rssGUID struct {
	IsPermaLink bool   `xml:"isPermaLink,attr"`
	Value       string `xml:",chardata"`
}

type rssItem struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	Description string   `xml:"description"`
	Category    []string `xml:"category"`
	GUID        rssGUID  `xml:"guid"`
	PubDate     string   `xml:"pubDate"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Language      string    `xml:"language"`
	LastBuildDate string    `xml:"lastBuildDate"`
	Items         []rssItem `xml:"item"`
}

type rssDoc struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

func (a *API) brand() string {
	if a.d.Options.BrandName != "" {
		return a.d.Options.BrandName
	}
	return "NetPulse"
}

func (a *API) incidentRSS(w http.ResponseWriter, r *http.Request) error {
	return a.cache.ServeRaw(w, r, r.URL.Path, 60*time.Second, func(ctx context.Context) (*httpx.Body, error) {
		if err := a.needPool(); err != nil {
			return nil, err
		}
		list, err := a.queryIncidents(ctx, "", incidentByStart, 50)
		if err != nil {
			return nil, err
		}
		base := strings.TrimRight(a.d.Options.PublicURL, "/")
		doc := rssDoc{Version: "2.0", Channel: rssChannel{Title: a.brand() + " incidents", Link: base + "/incidents",
			Description: "Incidents observed by the " + a.brand() + " measurement network.", Language: "en",
			LastBuildDate: a.now().Format(time.RFC1123Z)}}
		for _, i := range list {
			desc := fmt.Sprintf("Status: %s. Severity: %s. Observed by %d nodes, %d of them affected.", i.Status, i.Severity, i.NodesObserving, i.NodesAffected)
			if len(i.AffectedCountries) > 0 {
				desc += " Countries: " + strings.Join(i.AffectedCountries, ", ") + "."
			}
			doc.Channel.Items = append(doc.Channel.Items, rssItem{Title: i.Title, Link: base + "/incidents/" + i.PublicID, Description: desc,
				Category: []string{i.Category}, GUID: rssGUID{Value: i.PublicID}, PubDate: i.StartedAt.Format(time.RFC1123Z)})
		}
		b, err := xml.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, httpx.Internal(fmt.Errorf("publicapi: encode rss: %w", err))
		}
		return httpx.NewBody(append([]byte(xml.Header), b...), "application/rss+xml; charset=utf-8"), nil
	})
}
