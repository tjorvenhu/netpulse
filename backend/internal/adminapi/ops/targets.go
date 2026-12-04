package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/nodectl"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

const tagTargets = "Targets"

// TargetInput is the body of POST /targets and PATCH /targets/{id}. A PATCH
// changes the fields it names; null clears a nullable field. The status is
// not part of it: it changes through POST /targets/{id}/review.
type TargetInput struct {
	Slug              string          `json:"slug,omitempty"`
	Name              string          `json:"name"`
	Category          string          `json:"category"`
	Host              string          `json:"host"`
	IPVersion         int             `json:"ip_version,omitempty"`
	ProviderID        *string         `json:"provider_id,omitempty"`
	EntityID          *string         `json:"entity_id,omitempty"`
	ASN               *int64          `json:"asn,omitempty"`
	Country           *string         `json:"country,omitempty"`
	City              string          `json:"city,omitempty"`
	Latitude          *float64        `json:"latitude,omitempty"`
	Longitude         *float64        `json:"longitude,omitempty"`
	Scope             string          `json:"scope,omitempty"`
	Anycast           bool            `json:"anycast,omitempty"`
	IsAnchor          bool            `json:"is_anchor,omitempty"`
	Protocols         []string        `json:"protocols"`
	Ports             []int           `json:"ports,omitempty"`
	MeasurementConfig contract.Object `json:"measurement_config,omitempty"`
	Priority          int             `json:"priority,omitempty"`
	MaxRequestsPerMin int             `json:"max_requests_per_min,omitempty"`
	MaxNodes          int             `json:"max_nodes,omitempty"`
	MinNodes          int             `json:"min_nodes,omitempty"`
	ApprovalBasis     string          `json:"approval_basis,omitempty"`
	ApprovalNote      string          `json:"approval_note,omitempty"`
	SourceURL         string          `json:"source_url,omitempty"`
	Enabled           bool            `json:"enabled,omitempty"`
	Tags              []string        `json:"tags,omitempty"`
}

// TargetReview is the body of POST /targets/{id}/review.
type TargetReview struct {
	Action string `json:"action"` // approve, reject, disable, opt_out
	Note   string `json:"note"`
	// ApprovalBasis sets the basis together with an approval. A target
	// without a basis cannot be approved.
	ApprovalBasis string `json:"approval_basis,omitempty"`
}

// TargetMerge is the body of POST /targets/merge: source_id is merged into
// target_id, which survives.
type TargetMerge struct {
	SourceID string `json:"source_id"`
	TargetID string `json:"target_id"`
}

// TargetHistoryEntry is one row of GET /targets/{id}/history: a review of the
// target or an audit log entry about it.
type TargetHistoryEntry struct {
	ID      string            `json:"id"`
	At      contract.Time     `json:"at"`
	Source  string            `json:"source"` // review, audit
	Action  string            `json:"action"`
	Actor   *contract.IDLabel `json:"actor"`
	Note    string            `json:"note"`
	Details contract.Object   `json:"details"`
}

// TargetNode is one row of GET /targets/{id}/nodes: an active assignment of
// the target with its node.
type TargetNode struct {
	AssignmentID    string          `json:"assignment_id"`
	Node            contract.IDName `json:"node"`
	Status          string          `json:"status"`
	Country         *string         `json:"country"`
	ASN             *int64          `json:"asn"`
	NetworkType     string          `json:"network_type"`
	Plan            contract.IDName `json:"plan"`
	MeasurementType string          `json:"measurement_type"`
	IPVersion       int             `json:"ip_version"`
	IntervalSec     int             `json:"interval_sec"`
	Bucket          string          `json:"bucket"`
	DistanceKm      *int64          `json:"distance_km"`
	Score           float64         `json:"score"`
}

var targetFilterParams = []string{"q", "category", "country", "provider", "asn", "enabled", "protocol", "tag", "source", "scope", "anchor"}

func (a *API) mountTargets(rt *httpx.Router) {
	listQuery := append(append([]string{"status"}, targetFilterParams...), "sort", "limit", "cursor")
	pendingQuery := append(append([]string(nil), targetFilterParams...), "sort", "limit", "cursor")
	route(rt, "GET", "/targets", auth.PermTargetsRead, a.listTargets, httpx.Doc{Summary: "List targets with their live assignment and result figures", Tag: tagTargets,
		Query: listQuery, Sort: targetSorts.Values(), SortDefault: targetSorts.Default, Response: []contract.AdminTarget{}})
	route(rt, "POST", "/targets", auth.PermTargetsWrite, a.createTarget, httpx.Doc{Summary: "Create a target (it starts in review)", Tag: tagTargets,
		Body: TargetInput{}, Response: contract.AdminTarget{}, Status: 201})
	route(rt, "GET", "/targets/pending", auth.PermTargetsRead, a.pendingTargets, httpx.Doc{Summary: "Review queue: targets waiting for a decision, oldest first", Tag: tagTargets,
		Query: pendingQuery, Sort: pendingSorts.Values(), SortDefault: pendingSorts.Default, Response: []contract.AdminTarget{}})
	route(rt, "POST", "/targets/merge", auth.PermTargetsWrite, a.mergeTargets, httpx.Doc{Summary: "Merge a duplicate target into another one", Tag: tagTargets,
		Body: TargetMerge{}, Response: contract.AdminTarget{}})
	route(rt, "GET", "/targets/{id}", auth.PermTargetsRead, a.getTarget, httpx.Doc{Summary: "One target", Tag: tagTargets, Response: contract.AdminTarget{}})
	route(rt, "PATCH", "/targets/{id}", auth.PermTargetsWrite, a.updateTarget, httpx.Doc{Summary: "Change a target (a new host sends an approved target back to review)", Tag: tagTargets,
		Body: TargetInput{}, Response: contract.AdminTarget{}})
	route(rt, "DELETE", "/targets/{id}", auth.PermTargetsWrite, a.deleteTarget, httpx.Doc{Summary: "Delete a target with its assignments and jobs", Tag: tagTargets, Status: 204})
	route(rt, "POST", "/targets/{id}/review", auth.PermTargetsReview, a.reviewTarget, httpx.Doc{Summary: "Decide on a target: approve, reject, disable or opt_out", Tag: tagTargets,
		Body: TargetReview{}, Response: contract.AdminTarget{}})
	route(rt, "POST", "/targets/{id}/validate", auth.PermTargetsWrite, a.validateTarget, httpx.Doc{Summary: "Check now that a target resolves and may be measured", Tag: tagTargets,
		Response: core.TargetValidation{}, Needs: "Validator"})
	route(rt, "GET", "/targets/{id}/history", auth.PermTargetsRead, a.targetHistory, httpx.Doc{Summary: "Reviews and audit log entries of a target, newest first", Tag: tagTargets,
		Query: []string{"limit", "cursor"}, Response: []TargetHistoryEntry{}})
	route(rt, "GET", "/targets/{id}/nodes", auth.PermTargetsRead, a.targetNodes, httpx.Doc{Summary: "Nodes that measure a target (active assignments)", Tag: tagTargets,
		Query: []string{"sort", "limit", "cursor"}, Sort: targetNodeSorts.Values(), SortDefault: targetNodeSorts.Default, Response: []TargetNode{}})
}

// ---------------------------------------------------------------------------
// Reading
// ---------------------------------------------------------------------------

const targetSelect = `SELECT t.id, t.slug::text, t.name, t.category, t.host, t.ip_version, t.provider_id, p.name, t.entity_id, e.name, e.kind,
	t.asn, t.country::text, t.city, t.latitude, t.longitude, t.scope, t.anycast, t.is_anchor, t.protocols, t.ports, t.measurement_config,
	t.priority, t.max_requests_per_min, t.max_nodes, t.min_nodes, t.status, t.approval_basis, t.approval_note,
	t.source_id, s.name, s.url, s.license, t.source_url, t.enabled, t.last_validated_at, t.validation_status, t.validation_detail, t.tags,
	t.created_at, t.updated_at`

const targetFrom = ` FROM targets t LEFT JOIN providers p ON p.id = t.provider_id LEFT JOIN infrastructure_entities e ON e.id = t.entity_id
	LEFT JOIN external_sources s ON s.id = t.source_id`

func scanTarget(row pgx.Row, extra ...any) (contract.AdminTarget, uuid.UUID, error) {
	var (
		t                              contract.AdminTarget
		id                             uuid.UUID
		providerID, entityID           *uuid.UUID
		providerName, entityName, kind *string
		sourceID, sourceName           *string
		sourceURL, sourceLicense       *string
		ports                          []int32
	)
	dest := append([]any{&id, &t.Slug, &t.Name, &t.Category, &t.Host, &t.IPVersion, &providerID, &providerName, &entityID, &entityName, &kind,
		&t.ASN, &t.Country, &t.City, &t.Latitude, &t.Longitude, &t.Scope, &t.Anycast, &t.IsAnchor, &t.Protocols, &ports, &t.MeasurementConfig,
		&t.Priority, &t.MaxRequestsPerMin, &t.MaxNodes, &t.MinNodes, &t.Status, &t.ApprovalBasis, &t.ApprovalNote,
		&sourceID, &sourceName, &sourceURL, &sourceLicense, &t.SourceURL, &t.Enabled, &t.LastValidatedAt, &t.ValidationStatus, &t.ValidationDetail, &t.Tags,
		&t.CreatedAt, &t.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return t, id, err
	}
	t.ID = id.String()
	t.Ports = make([]int, len(ports))
	for i, p := range ports {
		t.Ports[i] = int(p)
	}
	if providerID != nil && providerName != nil {
		t.Provider = &contract.IDName{ID: providerID.String(), Name: *providerName}
	}
	if entityID != nil && entityName != nil && kind != nil {
		t.Entity = &contract.TargetEntityRef{ID: entityID.String(), Name: *entityName, Kind: *kind}
	}
	if sourceID != nil && sourceName != nil {
		t.Source = &contract.TargetSourceRef{ID: *sourceID, Name: *sourceName}
		if sourceURL != nil {
			t.Source.URL = *sourceURL
		}
		if sourceLicense != nil {
			t.Source.License = *sourceLicense
		}
	}
	return t, id, nil
}

// fillTargetLive sets the live block: planned load from the active
// assignments, results of the last hour from the rollup. Without ClickHouse
// the result figures stay null.
func (a *API) fillTargetLive(ctx context.Context, q auth.Querier, targets []contract.AdminTarget, ids []uuid.UUID) error {
	if len(targets) == 0 {
		return nil
	}
	byID := make(map[string]*contract.AdminTarget, len(targets))
	for i := range targets {
		byID[targets[i].ID] = &targets[i]
	}
	rows, err := q.Query(ctx, `SELECT target_id::text, count(DISTINCT node_id), COALESCE(sum(60.0 / NULLIF(interval_sec, 0)), 0)::float8
		FROM measurement_assignments WHERE active AND target_id = ANY($1) GROUP BY target_id`, ids)
	if err != nil {
		return err
	}
	var id string
	var nodes int
	var perMin float64
	if _, err := pgx.ForEachRow(rows, []any{&id, &nodes, &perMin}, func() error {
		if t := byID[id]; t != nil {
			t.Live.NodesAssigned, t.Live.RequestsPerMin = nodes, round2(perMin)
		}
		return nil
	}); err != nil {
		return err
	}
	if !a.ch.Ready() {
		return nil
	}
	now := a.d.Clock().UTC()
	agg, err := a.ch.Aggregate(ctx, chq.Query{Res: chq.Res1m, From: now.Add(-time.Hour), To: now.Add(time.Minute),
		Filter: chq.Filter{Targets: ids}, GroupBy: []chq.Dim{chq.DimTarget}, Limit: len(ids)})
	if err != nil {
		a.d.Logger.Warn("targets: live results unavailable", "error", err)
		return nil
	}
	for _, r := range agg {
		if t := byID[r.Target.String()]; t != nil {
			t.Live.SuccessRate1h, t.Live.MedianLatencyMs = chq.Round(r.SuccessRate(), 4), chq.Round(r.P50, 3)
		}
	}
	return nil
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

func (a *API) loadTarget(ctx context.Context, q auth.Querier, id uuid.UUID) (contract.AdminTarget, error) {
	t, _, err := scanTarget(q.QueryRow(ctx, targetSelect+targetFrom+` WHERE t.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, httpx.NotFound("Target")
	}
	if err != nil {
		return t, err
	}
	one := []contract.AdminTarget{t}
	if err := a.fillTargetLive(ctx, q, one, []uuid.UUID{id}); err != nil {
		return t, err
	}
	return one[0], nil
}

var targetSortFields = map[string]httpx.SortField{
	"name":       {Expr: "t.name", Kind: httpx.KeyText},
	"slug":       {Expr: "t.slug::text", Kind: httpx.KeyText},
	"host":       {Expr: "t.host", Kind: httpx.KeyText},
	"priority":   {Expr: "t.priority", Kind: httpx.KeyInt},
	"created_at": {Expr: "t.created_at", Kind: httpx.KeyTime},
	"updated_at": {Expr: "t.updated_at", Kind: httpx.KeyTime},
}

var (
	targetSorts  = httpx.Sorts{Fields: targetSortFields, Default: "name", ID: "t.id", IDKind: httpx.KeyUUID}
	pendingSorts = httpx.Sorts{Fields: targetSortFields, Default: "created_at", ID: "t.id", IDKind: httpx.KeyUUID}
)

func targetFilter(q *httpx.Query, c *conds) {
	if term := q.String("q"); term != "" {
		p := like(term)
		c.add(`(t.name ILIKE ? ESCAPE '\' OR t.host ILIKE ? ESCAPE '\' OR t.slug::text ILIKE ? ESCAPE '\')`, p, p, p)
	}
	if v := q.Enums("category", targetCategories...); len(v) > 0 {
		c.add("t.category = ANY(?)", v)
	}
	if v := q.Countries("country"); len(v) > 0 {
		c.add("t.country = ANY(?)", v)
	}
	if v := q.UUIDs("provider"); len(v) > 0 {
		c.add("t.provider_id = ANY(?)", v)
	}
	if v := q.Int64s("asn", 1, maxASN); len(v) > 0 {
		c.add("t.asn = ANY(?)", v)
	}
	if v := q.Bool("enabled"); v != nil {
		c.add("t.enabled = ?", *v)
	}
	if v := q.Enums("protocol", typeNames()...); len(v) > 0 {
		c.add("t.protocols && ?", v)
	}
	if v := q.Strings("tag"); len(v) > 0 {
		c.add("t.tags && ?", v)
	}
	if v := q.Strings("source"); len(v) > 0 {
		c.add("t.source_id = ANY(?)", v)
	}
	if v := q.Enums("scope", targetScopes...); len(v) > 0 {
		c.add("t.scope = ANY(?)", v)
	}
	if v := q.Bool("anchor"); v != nil {
		c.add("t.is_anchor = ?", *v)
	}
}

func (a *API) listTargets(w http.ResponseWriter, r *http.Request) error {
	return a.targetList(w, r, false)
}

func (a *API) pendingTargets(w http.ResponseWriter, r *http.Request) error {
	return a.targetList(w, r, true)
}

func (a *API) targetList(w http.ResponseWriter, r *http.Request, pending bool) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	sorts := targetSorts
	if pending {
		sorts = pendingSorts
		c.add("t.status = 'pending_review'")
	} else if v := q.Enums("status", targetStatuses...); len(v) > 0 {
		c.add("t.status = ANY(?)", v)
	}
	targetFilter(q, c)
	k := q.Keyset(sorts)
	if err := q.Err(); err != nil {
		return err
	}
	ctx := r.Context()
	var total *int64
	if cursor == "" {
		var n int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM targets t`+c.where(), c.args...).Scan(&n); err != nil {
			return err
		}
		total = &n
	}
	out, ids, next, err := keysetPage(ctx, pool, targetSelect, targetFrom, c, k, cursor, limit, func(row pgx.Row, key any) (contract.AdminTarget, uuid.UUID, error) {
		return scanTarget(row, key)
	})
	if err != nil {
		return err
	}
	if err := a.fillTargetLive(ctx, pool, out, ids); err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, total))
}

func (a *API) getTarget(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	t, err := a.loadTarget(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, t, a.d.Meta())
}

// ---------------------------------------------------------------------------
// Writing
// ---------------------------------------------------------------------------

// targetCols are the columns TargetInput writes, in the order of args.
const targetCols = `slug, name, category, host, ip_version, provider_id, entity_id, asn, country, city, latitude, longitude, scope, anycast, is_anchor,
	protocols, ports, measurement_config, priority, max_requests_per_min, max_nodes, min_nodes, approval_basis, approval_note, source_url, enabled, tags`

const targetColCount = 27

func (in *TargetInput) args() []any {
	parse := func(s *string) *uuid.UUID {
		if s == nil {
			return nil
		}
		id, err := uuid.Parse(*s)
		if err != nil {
			return nil
		}
		return &id
	}
	ports := make([]int32, len(in.Ports))
	for i, p := range in.Ports {
		ports[i] = int32(p)
	}
	cfg := []byte(in.MeasurementConfig)
	if isEmptyObject(cfg) {
		cfg = []byte("{}")
	}
	return []any{in.Slug, in.Name, in.Category, in.Host, in.IPVersion, parse(in.ProviderID), parse(in.EntityID), in.ASN, in.Country, in.City,
		in.Latitude, in.Longitude, in.Scope, in.Anycast, in.IsAnchor, in.Protocols, ports, cfg, in.Priority, in.MaxRequestsPerMin,
		in.MaxNodes, in.MinNodes, in.ApprovalBasis, in.ApprovalNote, in.SourceURL, in.Enabled, in.Tags}
}

// loadTargetInput reads the editable fields of a target and locks the row.
func loadTargetInput(ctx context.Context, tx pgx.Tx, id uuid.UUID) (in TargetInput, status string, err error) {
	var providerID, entityID *uuid.UUID
	var ports []int32
	err = tx.QueryRow(ctx, `SELECT slug::text, name, category, host, ip_version, provider_id, entity_id, asn, country::text, city, latitude, longitude,
			scope, anycast, is_anchor, protocols, ports, measurement_config, priority, max_requests_per_min, max_nodes, min_nodes,
			approval_basis, approval_note, source_url, enabled, tags, status
		FROM targets WHERE id = $1 FOR UPDATE`, id).Scan(&in.Slug, &in.Name, &in.Category, &in.Host, &in.IPVersion, &providerID, &entityID, &in.ASN,
		&in.Country, &in.City, &in.Latitude, &in.Longitude, &in.Scope, &in.Anycast, &in.IsAnchor, &in.Protocols, &ports, &in.MeasurementConfig,
		&in.Priority, &in.MaxRequestsPerMin, &in.MaxNodes, &in.MinNodes, &in.ApprovalBasis, &in.ApprovalNote, &in.SourceURL, &in.Enabled, &in.Tags, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, "", httpx.NotFound("Target")
	}
	if err != nil {
		return in, "", err
	}
	in.ProviderID, in.EntityID = uuidString(providerID), uuidString(entityID)
	in.Ports = make([]int, len(ports))
	for i, p := range ports {
		in.Ports[i] = int(p)
	}
	return in, status, nil
}

// loadBlocklist returns the entries that are in force.
func loadBlocklist(ctx context.Context, q auth.Querier, now time.Time) ([]blockEntry, error) {
	rows, err := q.Query(ctx, `SELECT kind, value FROM target_blocklist WHERE expires_at IS NULL OR expires_at > $1`, now)
	if err != nil {
		return nil, err
	}
	var out []blockEntry
	var e blockEntry
	_, err = pgx.ForEachRow(rows, []any{&e.Kind, &e.Value}, func() error {
		out = append(out, e)
		return nil
	})
	return out, err
}

// blockedBy returns the blocklist entry that covers the host or the ASN.
func (a *API) blockedBy(ctx context.Context, q auth.Querier, host string, asn *int64) (*blockEntry, error) {
	entries, err := loadBlocklist(ctx, q, a.d.Clock())
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].matches(host, asn) {
			return &entries[i], nil
		}
	}
	return nil, nil
}

// checkTarget normalizes and validates the fields. checkBlocklist is false
// for an edit that leaves host and ASN alone, so that the notes of a target
// the blocklist has switched off can still be changed.
func (a *API) checkTarget(ctx context.Context, q auth.Querier, in *TargetInput, checkBlocklist bool) error {
	var p problems
	p.text("name", &in.Name, 1, 120)
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if in.Slug == "" {
		in.Slug = slugify(in.Name)
	}
	if !slugRe.MatchString(in.Slug) {
		p.add("slug", "must have 2 to 63 lower-case letters, digits or hyphens and start with a letter or digit")
	}
	p.oneOf("category", in.Category, targetCategories)
	p.oneOf("scope", in.Scope, targetScopes)
	if !contains(approvalBases, in.ApprovalBasis) {
		p.add("approval_basis", "must be empty or one of: "+strings.Join(approvalBases[1:], ", "))
	}
	if in.IsAnchor && in.ApprovalBasis != "own_infrastructure" {
		// Anchors are exempt from the port list and may be throughput targets.
		p.add("is_anchor", "needs the approval basis own_infrastructure: only endpoints the platform operates are anchors")
	}
	host, addr, msg := normalizeHost(in.Host, in.IsAnchor)
	if msg != "" {
		p.add("host", msg)
	} else {
		in.Host = host
	}
	switch {
	case in.IPVersion != 0 && in.IPVersion != 4 && in.IPVersion != 6:
		p.add("ip_version", "must be 0, 4 or 6")
	case addr.IsValid() && (addr.Is4() && in.IPVersion == 6 || addr.Is6() && in.IPVersion == 4):
		p.add("ip_version", "does not match the address family of the host")
	}

	protocols := make([]string, 0, len(in.Protocols))
	for _, name := range in.Protocols {
		if !isType(name) {
			p.add("protocols", "must contain measurement types: "+strings.Join(typeNames(), ", "))
			break
		}
		if !contains(protocols, name) {
			protocols = append(protocols, name)
		}
	}
	in.Protocols = protocols
	if len(protocols) == 0 {
		p.add("protocols", "needs at least one measurement type")
	}
	if contains(protocols, "throughput") && in.Category != "throughput" {
		p.add("protocols", "throughput is only measured against targets of the category throughput")
	}
	// A throughput endpoint is a netpulse-server the platform runs
	// (docs/architecture/throughput.md): an anchor, named by host name so the
	// agent can verify its certificate, on port 443.
	if in.Category == "throughput" {
		if !in.IsAnchor {
			p.add("is_anchor", "a throughput endpoint is an anchor")
		}
		if addr.IsValid() {
			p.add("host", "a throughput endpoint is named by host name, not by address")
		}
		if !contains(protocols, "throughput") {
			p.add("protocols", "a throughput endpoint lists the protocol throughput")
		}
		if !slices.Contains(in.Ports, protocol.ThroughputPort) {
			p.add("ports", "a throughput endpoint offers port 443")
		}
	}
	if in.Ports == nil {
		in.Ports = []int{}
	}
	for _, msg := range portProblems(protocols, in.Ports, in.IsAnchor) {
		p.add("ports", msg)
	}
	for _, msg := range measurementConfigProblems(in.MeasurementConfig, protocols) {
		p.add("measurement_config", msg)
	}
	p.intRange("priority", in.Priority, 0, 100)
	p.intRange("max_requests_per_min", in.MaxRequestsPerMin, 1, maxTargetRequestsPerMin)
	p.intRange("max_nodes", in.MaxNodes, 1, maxTargetNodes)
	if in.MinNodes < 0 || in.MinNodes > in.MaxNodes {
		p.add("min_nodes", "must be between 0 and max_nodes")
	}
	p.text("approval_note", &in.ApprovalNote, 0, 500)
	p.text("city", &in.City, 0, 100)
	in.SourceURL = strings.TrimSpace(in.SourceURL)
	if msg := urlProblem(in.SourceURL); msg != "" {
		p.add("source_url", msg)
	}
	in.Tags = p.tags("tags", in.Tags)
	if in.Country != nil {
		c := strings.ToUpper(strings.TrimSpace(*in.Country))
		switch {
		case c == "":
			in.Country = nil
		case countryProblem(c) != "":
			p.add("country", countryProblem(c))
		default:
			in.Country = &c
		}
	}
	switch {
	case (in.Latitude == nil) != (in.Longitude == nil):
		p.add("latitude", "latitude and longitude are set together")
	case in.Latitude != nil && (*in.Latitude < -90 || *in.Latitude > 90 || *in.Longitude < -180 || *in.Longitude > 180):
		p.add("latitude", "must be a position: latitude -90 to 90, longitude -180 to 180")
	}
	if in.ASN != nil && (*in.ASN < 1 || *in.ASN > maxASN) {
		p.add("asn", "must be an AS number")
	}
	var providerID, entityID *uuid.UUID
	for _, ref := range []struct {
		field string
		in    **string
		out   **uuid.UUID
	}{{"provider_id", &in.ProviderID, &providerID}, {"entity_id", &in.EntityID, &entityID}} {
		if *ref.in == nil || strings.TrimSpace(**ref.in) == "" {
			*ref.in = nil
			continue
		}
		id, err := uuid.Parse(strings.TrimSpace(**ref.in))
		if err != nil {
			p.add(ref.field, "must be a UUID")
			continue
		}
		*ref.out = &id
	}
	if err := p.err("The target is not valid."); err != nil {
		return err
	}

	for _, ref := range []struct {
		field, sql string
		id         *uuid.UUID
	}{{"provider_id", `SELECT EXISTS (SELECT 1 FROM providers WHERE id = $1)`, providerID},
		{"entity_id", `SELECT EXISTS (SELECT 1 FROM infrastructure_entities WHERE id = $1)`, entityID}} {
		if ref.id == nil {
			continue
		}
		var ok bool
		if err := q.QueryRow(ctx, ref.sql, *ref.id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			p.add(ref.field, "does not exist")
		}
	}
	if checkBlocklist {
		entry, err := a.blockedBy(ctx, q, in.Host, in.ASN)
		if err != nil {
			return err
		}
		if entry != nil {
			p.add("host", "is on the blocklist ("+entry.Kind+" "+entry.Value+") and cannot be a target")
		}
	}
	return p.err("The target is not valid.")
}

func actorID(r *http.Request) *uuid.UUID {
	if id, ok := auth.IdentityFrom(r.Context()); ok {
		return &id.UserID
	}
	return nil
}

func writeReview(ctx context.Context, q auth.Querier, targetID uuid.UUID, reviewer *uuid.UUID, action, note string, changes map[string]any) error {
	if changes == nil {
		changes = map[string]any{}
	}
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO target_reviews (id, target_id, reviewer_id, action, note, changes) VALUES ($1, $2, $3, $4, $5, $6)`,
		core.NewID(), targetID, reviewer, action, note, b)
	return err
}

func (a *API) createTarget(w http.ResponseWriter, r *http.Request) error {
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	in := TargetInput{Scope: "regional", Priority: 50, MaxRequestsPerMin: 60, MaxNodes: 50, MinNodes: 3, Enabled: true}
	if err := apply(raw, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.AdminTarget
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		if err := a.checkTarget(ctx, tx, &in, true); err != nil {
			return err
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM targets WHERE slug = $1)`, in.Slug).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return httpx.Conflict("A target with the slug " + in.Slug + " exists.")
		}
		id := core.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO targets (id, created_by, `+targetCols+`) VALUES (`+marks(1, 2+targetColCount)+`)`,
			append([]any{id, actorID(r)}, in.args()...)...); err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("A target with the slug " + in.Slug + " exists.")
			}
			return err
		}
		if err := writeReview(ctx, tx, id, actorID(r), "submitted", "", nil); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "target.create", "target", id.String(), snapshot(in)); err != nil {
			return err
		}
		out, err = a.loadTarget(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) updateTarget(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.AdminTarget
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		in, status, err := loadTargetInput(ctx, tx, id)
		if err != nil {
			return err
		}
		// apply writes through the pointers of in, so the old ASN is copied.
		before, oldHost, oldASN := snapshot(in), in.Host, int64(0)
		if in.ASN != nil {
			oldASN = *in.ASN
		}
		if err := apply(raw, &in); err != nil {
			return err
		}
		moved := in.Host != oldHost || (in.ASN == nil) != (oldASN == 0) || (in.ASN != nil && *in.ASN != oldASN)
		if err := a.checkTarget(ctx, tx, &in, moved); err != nil {
			return err
		}
		diff := auth.Diff(before, snapshot(in))
		if len(diff) == 0 {
			out, err = a.loadTarget(ctx, tx, id)
			return err
		}
		// The approval was given for the old host.
		newStatus := status
		if in.Host != oldHost && status == "approved" {
			newStatus = "pending_review"
			diff["status"] = map[string]any{"from": status, "to": newStatus}
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET (`+targetCols+`) = (`+marks(3, targetColCount)+`), status = $2, updated_at = now() WHERE id = $1`,
			append([]any{id, newStatus}, in.args()...)...); err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("A target with the slug " + in.Slug + " exists.")
			}
			return err
		}
		if err := writeReview(ctx, tx, id, actorID(r), "edited", "", diff); err != nil {
			return err
		}
		if _, err := nodectl.BumpPlansForTarget(ctx, tx, id); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "target.update", "target", id.String(), diff); err != nil {
			return err
		}
		out, err = a.loadTarget(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteTarget(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var slug, name, host, status string
		err := tx.QueryRow(ctx, `SELECT slug::text, name, host, status FROM targets WHERE id = $1 FOR UPDATE`, id).Scan(&slug, &name, &host, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Target")
		}
		if err != nil {
			return err
		}
		// Before the delete: the assignments that name the nodes go with the row.
		nodes, err := nodectl.BumpPlansForTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM targets WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "target.delete", "target", id.String(),
			map[string]any{"slug": slug, "name": name, "host": host, "status": status, "nodes_assigned": nodes})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// reviewActions maps the action of a review to the status it sets, the
// statuses it may start from and the action recorded in target_reviews.
var reviewActions = map[string]struct {
	status, recorded string
	from             []string
	needsNote        bool
}{
	"approve": {"approved", "approved", []string{"pending_review", "rejected", "disabled"}, false},
	"reject":  {"rejected", "rejected", []string{"pending_review"}, true},
	"disable": {"disabled", "disabled", []string{"pending_review", "approved"}, true},
	"opt_out": {"opted_out", "opted_out", []string{"pending_review", "approved", "rejected", "disabled"}, true},
}

func (a *API) reviewTarget(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	var in TargetReview
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var p problems
	act, known := reviewActions[in.Action]
	if !known {
		p.add("action", "must be one of: approve, reject, disable, opt_out")
	}
	min := 0
	if act.needsNote {
		min = 3
	}
	p.text("note", &in.Note, min, 500)
	if in.ApprovalBasis != "" && (in.Action != "approve" || !contains(approvalBases, in.ApprovalBasis)) {
		p.add("approval_basis", "is set with an approval and must be one of: "+strings.Join(approvalBases[1:], ", "))
	}
	if err := p.err("The review is not valid."); err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.AdminTarget
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var status, basis, host string
		var asn *int64
		var mergedInto *uuid.UUID
		var isAnchor bool
		err := tx.QueryRow(ctx, `SELECT status, approval_basis, host, asn, merged_into, is_anchor FROM targets WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &basis, &host, &asn, &mergedInto, &isAnchor)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Target")
		}
		if err != nil {
			return err
		}
		if !contains(act.from, status) {
			return httpx.Conflict("A target with the status " + status + " cannot take the action " + in.Action + ".")
		}
		changes := map[string]any{"status": map[string]any{"from": status, "to": act.status}}
		newBasis := basis
		if in.Action == "approve" {
			if mergedInto != nil {
				return httpx.Conflict("The target was merged into another one and cannot be approved.")
			}
			if in.ApprovalBasis != "" {
				newBasis = in.ApprovalBasis
			}
			if newBasis == "" {
				return httpx.Validation("A target needs a basis for being measured.", httpx.Field("approval_basis", "is required to approve this target"))
			}
			if isAnchor && newBasis != "own_infrastructure" {
				return httpx.Validation("An anchor is infrastructure of the platform.", httpx.Field("approval_basis", "must be own_infrastructure for an anchor"))
			}
			entry, err := a.blockedBy(ctx, tx, host, asn)
			if err != nil {
				return err
			}
			if entry != nil {
				return httpx.Conflict("The target is on the blocklist (" + entry.Kind + " " + entry.Value + ") and cannot be approved.")
			}
			if newBasis != basis {
				changes["approval_basis"] = map[string]any{"from": basis, "to": newBasis}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET status = $2, approval_basis = $3, updated_at = now() WHERE id = $1`, id, act.status, newBasis); err != nil {
			return err
		}
		if err := writeReview(ctx, tx, id, actorID(r), act.recorded, in.Note, changes); err != nil {
			return err
		}
		if _, err := nodectl.BumpPlansForTarget(ctx, tx, id); err != nil {
			return err
		}
		changes["note"] = in.Note
		if err := auth.AuditRequest(ctx, tx, r, "target."+in.Action, "target", id.String(), changes); err != nil {
			return err
		}
		out, err = a.loadTarget(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) validateTarget(w http.ResponseWriter, r *http.Request) error {
	if a.d.Validator == nil {
		return core.NotWired("The target registry", "Validator")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM targets WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("Target")
	}
	res, err := a.d.Validator.Validate(ctx, id)
	if err != nil {
		return err
	}
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		details := map[string]any{"status": res.Status, "detail": res.Detail}
		if err := writeReview(ctx, tx, id, actorID(r), "validated", res.Detail, map[string]any{"validation_status": res.Status}); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "target.validate", "target", id.String(), details)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, res, a.d.Meta())
}

func (a *API) mergeTargets(w http.ResponseWriter, r *http.Request) error {
	var in TargetMerge
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var p problems
	source, err := uuid.Parse(in.SourceID)
	if err != nil {
		p.add("source_id", "must be the ID of a target")
	}
	survivor, err := uuid.Parse(in.TargetID)
	if err != nil {
		p.add("target_id", "must be the ID of a target")
	}
	if len(p) == 0 && source == survivor {
		p.add("target_id", "must differ from source_id")
	}
	if err := p.err("The merge is not valid."); err != nil {
		return err
	}
	ctx := r.Context()
	var out contract.AdminTarget
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		type row struct {
			slug, status string
			enabled      bool
			mergedInto   *uuid.UUID
			protocols    []string
		}
		found := map[uuid.UUID]row{}
		rows, err := tx.Query(ctx, `SELECT id, slug::text, status, enabled, merged_into, protocols FROM targets WHERE id = ANY($1) ORDER BY id FOR UPDATE`,
			[]uuid.UUID{source, survivor})
		if err != nil {
			return err
		}
		var id uuid.UUID
		var t row
		if _, err := pgx.ForEachRow(rows, []any{&id, &t.slug, &t.status, &t.enabled, &t.mergedInto, &t.protocols}, func() error {
			found[id] = t
			return nil
		}); err != nil {
			return err
		}
		src, ok := found[source]
		if !ok {
			return httpx.Validation("The source target does not exist.", httpx.Field("source_id", "does not exist"))
		}
		dst, ok := found[survivor]
		if !ok {
			return httpx.Validation("The surviving target does not exist.", httpx.Field("target_id", "does not exist"))
		}
		if src.mergedInto != nil || dst.mergedInto != nil {
			return httpx.Conflict("One of the targets was already merged into another one.")
		}

		var nodes []uuid.UUID
		rows, err = tx.Query(ctx, `SELECT DISTINCT node_id FROM measurement_assignments WHERE target_id = ANY($1) AND active`, []uuid.UUID{source, survivor})
		if err != nil {
			return err
		}
		if nodes, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return err
		}

		// An assignment moves when the survivor offers its measurement type and
		// has no assignment of the same node, plan and address family. It stays
		// active only if the survivor may be measured.
		measurable := dst.status == "approved" && dst.enabled
		tag, err := tx.Exec(ctx, `UPDATE measurement_assignments a SET target_id = $2, active = a.active AND $3, updated_at = now()
			WHERE a.target_id = $1 AND a.measurement_type = ANY($4) AND NOT EXISTS (SELECT 1 FROM measurement_assignments b
				WHERE b.target_id = $2 AND b.node_id = a.node_id AND b.plan_id = a.plan_id AND b.ip_version = a.ip_version)`,
			source, survivor, measurable, dst.protocols)
		if err != nil {
			return err
		}
		moved := tag.RowsAffected()
		if _, err := tx.Exec(ctx, `UPDATE measurement_assignments SET active = false, updated_at = now() WHERE target_id = $1 AND active`, source); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_jobs SET status = 'cancelled' WHERE target_id = $1 AND status IN ('queued', 'leased')
			AND NOT (measurement_type = ANY($2) AND $3)`, source, dst.protocols, measurable); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_jobs SET target_id = $2 WHERE target_id = $1`, source, survivor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_campaigns SET updated_at = now(),
				target_ids = ARRAY(SELECT DISTINCT x FROM unnest(array_replace(target_ids, $1, $2)) x)
			WHERE $1 = ANY(target_ids)`, source, survivor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE measurement_plans SET updated_at = now(), target_selector = jsonb_set(target_selector, '{target_ids}',
				(SELECT jsonb_agg(DISTINCT CASE WHEN x = $1 THEN $2 ELSE x END) FROM jsonb_array_elements_text(target_selector->'target_ids') x))
			WHERE jsonb_typeof(target_selector->'target_ids') = 'array' AND target_selector->'target_ids' ? $1`, source.String(), survivor.String()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE incidents SET affected_targets = ARRAY(SELECT DISTINCT x FROM unnest(array_replace(affected_targets, $1, $2)) x)
			WHERE $1 = ANY(affected_targets)`, source, survivor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM incident_entities s WHERE s.entity_type = 'target' AND s.entity_id = $1 AND EXISTS (
			SELECT 1 FROM incident_entities d WHERE d.incident_id = s.incident_id AND d.entity_type = 'target' AND d.entity_id = $2)`,
			source.String(), survivor.String()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE incident_entities SET entity_id = $2 WHERE entity_type = 'target' AND entity_id = $1`,
			source.String(), survivor.String()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET merged_into = $2, status = 'disabled', enabled = false, updated_at = now() WHERE id = $1`, source, survivor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET updated_at = now() WHERE id = $1`, survivor); err != nil {
			return err
		}
		if err := writeReview(ctx, tx, source, actorID(r), "merged", "Merged into "+dst.slug, map[string]any{
			"merged_into": survivor.String(), "status": map[string]any{"from": src.status, "to": "disabled"}}); err != nil {
			return err
		}
		if err := writeReview(ctx, tx, survivor, actorID(r), "merged", "Absorbed "+src.slug, map[string]any{
			"merged_from": source.String(), "assignments_moved": moved}); err != nil {
			return err
		}
		if _, err := nodectl.BumpPlan(ctx, tx, nodes...); err != nil {
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "target.merge", "target", survivor.String(), map[string]any{
			"source_id": source.String(), "source_slug": src.slug, "target_slug": dst.slug, "assignments_moved": moved, "nodes": len(nodes)}); err != nil {
			return err
		}
		out, err = a.loadTarget(ctx, tx, survivor)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

// ---------------------------------------------------------------------------
// History and nodes
// ---------------------------------------------------------------------------

func (a *API) targetExists(ctx context.Context, id uuid.UUID) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM targets WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("Target")
	}
	return nil
}

func (a *API) targetHistory(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	if err := q.Err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.targetExists(ctx, id); err != nil {
		return err
	}
	c := &conds{}
	union := `(SELECT v.id, v.at, 'review' AS source, v.action, v.reviewer_id AS actor_id, COALESCE(u.email::text, '') AS actor_label, v.note, v.changes AS details
			FROM target_reviews v LEFT JOIN users u ON u.id = v.reviewer_id WHERE v.target_id = ` + c.arg(id) + `
		UNION ALL
		SELECT l.id, l.at, 'audit', l.action, l.actor_id, l.actor_label, '', l.details
			FROM audit_logs l WHERE l.entity_type = 'target' AND l.entity_id = ` + c.arg(id.String()) + `) h`
	if cursor != "" {
		var at time.Time
		var last uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &last); err != nil {
			return err
		}
		c.add("(h.at, h.id) < (?, ?)", at, last)
	}
	rows, err := a.d.Pool.Query(ctx, `SELECT h.id, h.at, h.source, h.action, h.actor_id, h.actor_label, h.note, h.details FROM `+union+
		c.where()+` ORDER BY h.at DESC, h.id DESC LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []TargetHistoryEntry{}
	for rows.Next() {
		var e TargetHistoryEntry
		var entryID uuid.UUID
		var actor *uuid.UUID
		var label string
		if err := rows.Scan(&entryID, &e.At, &e.Source, &e.Action, &actor, &label, &e.Note, &e.Details); err != nil {
			return err
		}
		e.ID = entryID.String()
		if actor != nil {
			e.Actor = &contract.IDLabel{ID: actor.String(), Label: label}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = httpx.EncodeCursor(out[limit-1].At.Time, out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

var targetNodeSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"node":         {Expr: "n.name", Kind: httpx.KeyText},
		"status":       {Expr: "n.status", Kind: httpx.KeyText},
		"country":      {Expr: "n.country::text", Kind: httpx.KeyText, Nullable: true},
		"asn":          {Expr: "n.asn", Kind: httpx.KeyInt, Nullable: true},
		"network_type": {Expr: "n.network_type", Kind: httpx.KeyText},
		"plan":         {Expr: "p.name", Kind: httpx.KeyText},
		"type":         {Expr: "a.measurement_type", Kind: httpx.KeyText},
		"interval_sec": {Expr: "a.interval_sec", Kind: httpx.KeyInt},
		"distance_km":  {Expr: "a.distance_km", Kind: httpx.KeyInt, Nullable: true},
		"score":        {Expr: "a.score::float8", Kind: httpx.KeyFloat},
	},
	Default: "node", ID: "a.id", IDKind: httpx.KeyUUID,
}

func (a *API) targetNodes(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Target")
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	k := q.Keyset(targetNodeSorts)
	if err := q.Err(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.targetExists(ctx, id); err != nil {
		return err
	}
	c := &conds{}
	c.add("a.target_id = ? AND a.active", id)
	out, _, next, err := keysetPage(ctx, a.d.Pool, `SELECT a.id, n.id, n.name, n.status, n.country::text, n.asn, n.network_type, p.id, p.name,
			a.measurement_type, a.ip_version, a.interval_sec, a.bucket, a.distance_km, a.score`,
		` FROM measurement_assignments a JOIN nodes n ON n.id = a.node_id JOIN measurement_plans p ON p.id = a.plan_id`,
		c, k, cursor, limit, func(row pgx.Row, key any) (TargetNode, uuid.UUID, error) {
			var n TargetNode
			var assignment, node, plan uuid.UUID
			if err := row.Scan(&assignment, &node, &n.Node.Name, &n.Status, &n.Country, &n.ASN, &n.NetworkType, &plan, &n.Plan.Name,
				&n.MeasurementType, &n.IPVersion, &n.IntervalSec, &n.Bucket, &n.DistanceKm, &n.Score, key); err != nil {
				return n, assignment, err
			}
			n.AssignmentID, n.Node.ID, n.Plan.ID = assignment.String(), node.String(), plan.String()
			return n, assignment, nil
		})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
