package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
	"github.com/tjorvenhu/netpulse/protocol"
)

const targetCols = `t.id::text, t.slug::text, t.name, t.category, coalesce(t.provider_id::text, ''), coalesce(t.entity_id::text, ''), t.host, t.ip_version,
       t.asn, t.country::text, t.continent::text, t.region_name, t.city, t.latitude, t.longitude, t.geo_accuracy_km, t.scope, t.anycast, t.is_anchor,
       coalesce(t.anchor_node_id::text, ''), t.protocols, t.ports, t.measurement_config, t.priority, t.max_requests_per_min, t.max_nodes, t.min_nodes,
       t.status, t.approval_basis, t.approval_note, coalesce(t.source_id, ''), t.source_ref, t.source_url, t.license, t.enabled, t.last_validated_at,
       t.validation_status, t.validation_detail, t.tags, coalesce(t.merged_into::text, ''), coalesce(t.created_by::text, ''), t.created_at, t.updated_at,
       coalesce(p.name, ''), coalesce(e.name, ''), coalesce(e.kind, ''), coalesce(s.name, ''), coalesce(s.url, ''), coalesce(s.license, '')`

const targetFrom = `
FROM targets t
LEFT JOIN providers p ON p.id = t.provider_id
LEFT JOIN infrastructure_entities e ON e.id = t.entity_id
LEFT JOIN external_sources s ON s.id = t.source_id`

func scanTarget(row pgx.Row) (Target, error) {
	var t Target
	var ipVersion int16
	var accuracy *int32
	var ports []int32
	var config []byte
	var providerName, entityName, entityKind, sourceName, sourceURL, sourceLicense string
	err := row.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.ProviderID, &t.EntityID, &t.Host, &ipVersion,
		&t.ASN, &t.Country, &t.Continent, &t.RegionName, &t.City, &t.Latitude, &t.Longitude, &accuracy, &t.Scope, &t.Anycast, &t.IsAnchor,
		&t.AnchorNodeID, &t.Protocols, &ports, &config, &t.Priority, &t.MaxRequestsPerMin, &t.MaxNodes, &t.MinNodes,
		&t.Status, &t.ApprovalBasis, &t.ApprovalNote, &t.SourceID, &t.SourceRef, &t.SourceURL, &t.License, &t.Enabled, &t.LastValidatedAt,
		&t.ValidationStatus, &t.ValidationDetail, &t.Tags, &t.MergedInto, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
		&providerName, &entityName, &entityKind, &sourceName, &sourceURL, &sourceLicense)
	if err != nil {
		return t, err
	}
	t.IPVersion = int(ipVersion)
	if accuracy != nil {
		v := int(*accuracy)
		t.GeoAccuracyKm = &v
	}
	t.Ports = make([]int, 0, len(ports))
	for _, p := range ports {
		t.Ports = append(t.Ports, int(p))
	}
	t.MeasurementConfig = map[string]TypeConfig{}
	if len(config) > 0 {
		// A config written by hand that does not parse is shown as empty; the
		// next edit replaces it.
		_ = json.Unmarshal(config, &t.MeasurementConfig)
	}
	if t.Protocols == nil {
		t.Protocols = []string{}
	}
	if t.Tags == nil {
		t.Tags = []string{}
	}
	if t.ProviderID != "" {
		t.Provider = &Ref{ID: t.ProviderID, Name: providerName}
	}
	if t.EntityID != "" {
		t.Entity = &EntityRef{ID: t.EntityID, Name: entityName, Kind: entityKind}
	}
	if t.SourceID != "" {
		t.Source = &SourceRef{ID: t.SourceID, Name: sourceName, URL: sourceURL, License: sourceLicense}
	}
	return t, nil
}

func getTarget(ctx context.Context, q querier, id string) (Target, error) {
	if !validID(id) {
		return Target{}, ErrNotFound
	}
	t, err := scanTarget(q.QueryRow(ctx, `SELECT `+targetCols+targetFrom+` WHERE t.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("registry: get target: %w", err)
	}
	return t, nil
}

// lockTarget locks the row for the rest of the transaction and returns it.
func lockTarget(ctx context.Context, tx pgx.Tx, id string) (Target, error) {
	if !validID(id) {
		return Target{}, ErrNotFound
	}
	var found string
	err := tx.QueryRow(ctx, `SELECT id::text FROM targets WHERE id = $1::uuid FOR UPDATE`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("registry: lock target: %w", err)
	}
	return getTarget(ctx, tx, id)
}

// GetTarget returns one target.
func (s *Service) GetTarget(ctx context.Context, id string) (Target, error) {
	return getTarget(ctx, s.pool, id)
}

// GetTargetBySlug returns the target with the slug.
func (s *Service) GetTargetBySlug(ctx context.Context, slug string) (Target, error) {
	t, err := scanTarget(s.pool.QueryRow(ctx, `SELECT `+targetCols+targetFrom+` WHERE t.slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("registry: get target: %w", err)
	}
	return t, nil
}

// ListTargets returns targets ordered by name. The search uses the trigram
// index on name and host.
func (s *Service) ListTargets(ctx context.Context, f TargetFilter) (Page[Target], error) {
	empty := Page[Target]{Items: []Target{}}
	var w where
	if !f.IncludeMerged {
		w.add(`t.merged_into IS NULL`)
	}
	if strings.TrimSpace(f.Search) != "" {
		w.add(`(t.name || ' ' || t.host) ILIKE ? ESCAPE '\'`, likePattern(f.Search))
	}
	if len(f.Categories) > 0 {
		w.add(`t.category = ANY(?::text[])`, f.Categories)
	}
	if len(f.Statuses) > 0 {
		w.add(`t.status = ANY(?::text[])`, f.Statuses)
	}
	if f.Country != "" {
		w.add(`t.country = ?`, strings.ToUpper(f.Country))
	}
	if f.ProviderID != "" {
		if !validID(f.ProviderID) {
			return empty, nil
		}
		w.add(`t.provider_id = ?::uuid`, f.ProviderID)
	}
	if f.EntityID != "" {
		if !validID(f.EntityID) {
			return empty, nil
		}
		w.add(`t.entity_id = ?::uuid`, f.EntityID)
	}
	if f.Tag != "" {
		w.add(`t.tags @> ARRAY[?]::text[]`, strings.ToLower(f.Tag))
	}
	if f.Enabled != nil {
		w.add(`t.enabled = ?`, *f.Enabled)
	}
	if f.Validation != "" {
		w.add(`t.validation_status = ?`, f.Validation)
	}
	if f.Cursor != "" {
		name, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return Page[Target]{}, err
		}
		w.add(`(t.name, t.id) > (?, ?::uuid)`, name, id)
	}
	limit := limitOf(f.Limit)
	w.args = append(w.args, limit+1)
	rows, err := s.pool.Query(ctx, `SELECT `+targetCols+targetFrom+w.sql()+fmt.Sprintf(` ORDER BY t.name, t.id LIMIT $%d`, len(w.args)), w.args...)
	if err != nil {
		return Page[Target]{}, fmt.Errorf("registry: list targets: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Target, error) { return scanTarget(row) })
	if err != nil {
		return Page[Target]{}, fmt.Errorf("registry: list targets: %w", err)
	}
	page := Page[Target]{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.Name, last.ID)
	}
	if page.Items == nil {
		page.Items = []Target{}
	}
	return page, nil
}

// ---------------------------------------------------------------------------
// Reviews
// ---------------------------------------------------------------------------

// change is one entry of target_reviews.changes.
type change struct {
	From any `json:"from"`
	To   any `json:"to"`
}

// diffInputs compares two inputs field by field (by their JSON names).
func diffInputs(before, after *TargetInput) map[string]change {
	return diffJSON(before, after)
}

func diffJSON(before, after any) map[string]change {
	toMap := func(v any) map[string]json.RawMessage {
		m := map[string]json.RawMessage{}
		if v == nil {
			return m
		}
		raw, err := json.Marshal(v)
		if err == nil {
			_ = json.Unmarshal(raw, &m)
		}
		return m
	}
	a, b := toMap(before), toMap(after)
	out := map[string]change{}
	empty := func(raw json.RawMessage) bool {
		switch string(raw) {
		case "", "null", `""`, "0", "false", "[]", "{}":
			return true
		}
		return false
	}
	for k, bv := range b {
		av := a[k]
		if bytes.Equal(av, bv) || (empty(av) && empty(bv)) {
			continue
		}
		c := change{To: bv}
		if len(av) > 0 {
			c.From = av
		}
		out[k] = c
	}
	for k, av := range a {
		if _, ok := b[k]; !ok && !empty(av) {
			out[k] = change{From: av}
		}
	}
	return out
}

func addReview(ctx context.Context, q querier, now time.Time, targetID string, actor Actor, action, note string, changes map[string]change) error {
	if changes == nil {
		changes = map[string]change{}
	}
	raw, err := json.Marshal(changes)
	if err != nil {
		return fmt.Errorf("registry: review: %w", err)
	}
	if len(note) > maxNoteLen {
		note = note[:maxNoteLen]
	}
	if _, err := q.Exec(ctx, `
INSERT INTO target_reviews (id, target_id, at, reviewer_id, action, note, changes)
VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, $7::jsonb)`, newID(), targetID, now, nullable(actor.UserID), action, note, string(raw)); err != nil {
		return pgErr(err, "write review")
	}
	return nil
}

// ListReviews returns the history of a target, newest first.
func (s *Service) ListReviews(ctx context.Context, targetID string, limit int) ([]Review, error) {
	if !validID(targetID) {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `
SELECT id::text, target_id::text, at, coalesce(reviewer_id::text, ''), action, note, changes
FROM target_reviews WHERE target_id = $1::uuid ORDER BY at DESC, id DESC LIMIT $2`, targetID, limitOf(limit))
	if err != nil {
		return nil, fmt.Errorf("registry: list reviews: %w", err)
	}
	reviews, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Review, error) {
		var r Review
		var changes []byte
		err := row.Scan(&r.ID, &r.TargetID, &r.At, &r.ReviewerID, &r.Action, &r.Note, &changes)
		r.Changes = changes
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("registry: list reviews: %w", err)
	}
	if reviews == nil {
		reviews = []Review{}
	}
	return reviews, nil
}

// ---------------------------------------------------------------------------
// Blocklist lookup and duplicates
// ---------------------------------------------------------------------------

func loadBlocklist(ctx context.Context, q querier, now time.Time) (*netpolicy.Blocklist, error) {
	rows, err := q.Query(ctx, `SELECT id::text, kind, value FROM target_blocklist WHERE expires_at IS NULL OR expires_at > $1`, now)
	if err != nil {
		return nil, fmt.Errorf("registry: load blocklist: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (netpolicy.Entry, error) {
		var e netpolicy.Entry
		err := row.Scan(&e.ID, &e.Kind, &e.Value)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("registry: load blocklist: %w", err)
	}
	list, _ := netpolicy.NewBlocklist(entries)
	return list, nil
}

func asnOf(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// checkBlocked returns a validation error when the blocklist covers the
// host or the AS number.
func checkBlocked(ctx context.Context, q querier, now time.Time, host string, asn *int64) error {
	list, err := loadBlocklist(ctx, q, now)
	if err != nil {
		return err
	}
	if e, hit := list.Match(host, asnOf(asn)); hit {
		return invalid("host", "blocklisted", "the target is covered by the blocklist entry %s %s", e.Kind, e.Value)
	}
	return nil
}

// lockHost serializes changes to targets with the same host, so that two
// concurrent requests cannot create the same endpoint twice.
func lockHost(ctx context.Context, tx pgx.Tx, host string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('registry-host:' || $1, 0))`, host); err != nil {
		return fmt.Errorf("registry: lock host: %w", err)
	}
	return nil
}

// findDuplicate returns the ID of another live target with the same host and
// address family.
func findDuplicate(ctx context.Context, q querier, host string, ipVersion int, exceptID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `
SELECT id::text FROM targets
WHERE lower(host) = $1 AND ip_version = $2 AND merged_into IS NULL AND ($3 = '' OR id::text <> $3)
ORDER BY created_at LIMIT 1`, host, ipVersion, exceptID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("registry: find duplicate: %w", err)
	}
	return id, nil
}

func checkTargetRefs(in *TargetInput) []FieldError {
	var errs []FieldError
	for field, v := range map[string]string{"provider_id": in.ProviderID, "entity_id": in.EntityID, "anchor_node_id": in.AnchorNodeID} {
		if v != "" && !validID(v) {
			errs = append(errs, FieldError{Field: field, Code: "invalid", Message: field + " is not an ID"})
		}
	}
	return errs
}

// initialValidation is the validation state of a target whose input passed
// CheckTarget and whose addresses have not been resolved.
func (s *Service) initialValidation(host string) (status, detail string) {
	if _, err := netip.ParseAddr(host); err == nil || s.resolver == nil {
		return "ok", ""
	}
	return "unknown", "The addresses of the host name have not been checked yet."
}

// ---------------------------------------------------------------------------
// Create and update
// ---------------------------------------------------------------------------

func marshalConfig(c map[string]TypeConfig) string {
	if len(c) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func toInt32s(v []int) []int32 {
	out := make([]int32, len(v))
	for i, x := range v {
		out[i] = int32(x)
	}
	return out
}

// CreateTarget adds a target. The origin decides where it starts:
//
//   - OriginCatalog: approved at once. The input must carry a documented
//     approval basis, a note and a source URL.
//   - OriginAnchor: approved at once, the target of a platform anchor node
//     (SyncAnchors).
//   - OriginAdmin, OriginDiscovery: pending_review.
//   - OriginCommunity: pending_review with the basis community_submitted. A
//     reviewer has to replace the basis when approving.
//
// Nothing is measured before a target is approved.
func (s *Service) CreateTarget(ctx context.Context, in TargetInput, origin string, actor Actor) (Target, error) {
	var out Target
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.createTarget(ctx, tx, in, origin, actor)
		return err
	})
	if err != nil {
		return Target{}, err
	}
	if out.Measurable() {
		s.changed(ChangeTarget)
	}
	return out, nil
}

func (s *Service) createTarget(ctx context.Context, tx pgx.Tx, in TargetInput, origin string, actor Actor) (Target, error) {
	NormalizeTarget(&in)
	status := StatusPendingReview
	switch origin {
	case OriginCatalog, OriginAnchor:
		status = StatusApproved
	case OriginCommunity:
		in.ApprovalBasis = "community_submitted"
	case OriginAdmin, OriginDiscovery:
	default:
		return Target{}, invalid("origin", "unknown", "origin %q unknown", origin)
	}
	errs := append(CheckTarget(&in), checkTargetRefs(&in)...)
	if status == StatusApproved {
		errs = append(errs, checkApprovable(&in)...)
	}
	if len(errs) > 0 {
		return Target{}, &ValidationError{Fields: errs}
	}
	now := s.now()
	if err := lockHost(ctx, tx, in.Host); err != nil {
		return Target{}, err
	}
	if err := checkBlocked(ctx, tx, now, in.Host, in.ASN); err != nil {
		return Target{}, err
	}
	if dup, err := findDuplicate(ctx, tx, in.Host, in.IPVersion, ""); err != nil {
		return Target{}, err
	} else if dup != "" {
		return Target{}, &ConflictError{What: "host", ExistingID: dup}
	}
	id := newID()
	validation, detail := s.initialValidation(in.Host)
	if _, err := tx.Exec(ctx, `
INSERT INTO targets (id, slug, name, category, entity_id, provider_id, host, ip_version, asn, country, continent, region_name, city,
       latitude, longitude, geo_accuracy_km, scope, anycast, is_anchor, anchor_node_id, protocols, ports, measurement_config, priority,
       max_requests_per_min, max_nodes, min_nodes, status, approval_basis, approval_note, source_id, source_ref, source_url, license,
       enabled, last_validated_at, validation_status, validation_detail, tags, created_by, created_at, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6::uuid, $7, $8, $9, $10, $11, $12, $13,
       $14, $15, $16, $17, $18, $19, $20::uuid, $21, $22, $23::jsonb, $24,
       $25, $26, $27, $28, $29, $30, $31, $32, $33, $34,
       true, $35, $36, $37, $38, $39::uuid, $35, $35)`,
		id, in.Slug, in.Name, in.Category, nullable(in.EntityID), nullable(in.ProviderID), in.Host, in.IPVersion, in.ASN, in.Country, in.Continent, in.RegionName, in.City,
		in.Latitude, in.Longitude, in.GeoAccuracyKm, in.Scope, in.Anycast, in.IsAnchor, nullable(in.AnchorNodeID), in.Protocols, toInt32s(in.Ports), marshalConfig(in.MeasurementConfig), in.Priority,
		in.MaxRequestsPerMin, in.MaxNodes, in.MinNodes, status, in.ApprovalBasis, in.ApprovalNote, nullable(in.SourceID), in.SourceRef, in.SourceURL, in.License,
		now, validation, detail, in.Tags, nullable(actor.UserID)); err != nil {
		return Target{}, pgErr(err, "create target")
	}
	changes := diffInputs(nil, &in)
	changes["status"] = change{To: status}
	action, note := ActionSubmitted, "Submitted ("+origin+")."
	switch origin {
	case OriginCatalog:
		action, note = ActionApproved, "Built-in catalog entry. Basis: "+in.ApprovalBasis+". "+in.ApprovalNote
	case OriginAnchor:
		action, note = ActionApproved, "Platform anchor. Basis: "+in.ApprovalBasis+". "+in.ApprovalNote
	}
	if err := addReview(ctx, tx, now, id, actor, action, note, changes); err != nil {
		return Target{}, err
	}
	return getTarget(ctx, tx, id)
}

// checkApprovable returns what stands in the way of approving a target: an
// approval needs a documented basis and a note that says what the basis is.
func checkApprovable(in *TargetInput) []FieldError {
	var errs []FieldError
	if in.ApprovalBasis == "" || in.ApprovalBasis == "community_submitted" {
		errs = append(errs, FieldError{Field: "approval_basis", Code: "basis_required",
			Message: "an approved target needs a basis: public_service, operator_documented, own_infrastructure or explicit_permission"})
	}
	if len(in.ApprovalNote) < 10 {
		errs = append(errs, FieldError{Field: "approval_note", Code: "note_required", Message: "an approved target needs a note that says what the basis rests on"})
	}
	if in.Category == CategoryThroughput && in.ApprovalBasis != "own_infrastructure" {
		errs = append(errs, FieldError{Field: "approval_basis", Code: "throughput_needs_own_infrastructure",
			Message: "a throughput endpoint is approved only as own_infrastructure: the platform runs it itself"})
	}
	return errs
}

// CategoryThroughput is the category of throughput endpoints
// (docs/architecture/throughput.md).
const CategoryThroughput = "throughput"

// checkThroughputTarget returns the rules of the category throughput: an
// anchor, named by host name so the agent can verify the certificate, that
// offers port 443.
func checkThroughputTarget(in *TargetInput) []FieldError {
	var errs []FieldError
	if !in.IsAnchor {
		errs = append(errs, FieldError{Field: "is_anchor", Code: "throughput_needs_anchor", Message: "a throughput endpoint is an anchor"})
	}
	if _, err := netip.ParseAddr(in.Host); err == nil {
		errs = append(errs, FieldError{Field: "host", Code: "throughput_needs_hostname", Message: "a throughput endpoint is named by host name, not by address"})
	}
	if !slices.Contains(in.Protocols, string(protocol.TypeThroughput)) {
		errs = append(errs, FieldError{Field: "protocols", Code: "throughput_needs_protocol", Message: "a throughput endpoint lists the protocol throughput"})
	}
	if !slices.Contains(in.Ports, protocol.ThroughputPort) {
		errs = append(errs, FieldError{Field: "ports", Code: "throughput_needs_port", Message: "a throughput endpoint offers port 443"})
	}
	return errs
}

// identityChanged reports whether an edit changes what is actually measured.
func identityChanged(before, after *TargetInput) bool {
	return before.Host != after.Host || before.IPVersion != after.IPVersion || before.IsAnchor != after.IsAnchor
}

// UpdateTarget replaces the editable fields of a target (the whole input,
// not a patch) and records the difference in the review history.
//
// An edit that changes what is measured (host, address family, anchor flag)
// sends an approved target back to pending_review unless the actor is an
// administrator: an approval is for an endpoint, not for a row.
func (s *Service) UpdateTarget(ctx context.Context, id string, in TargetInput, actor Actor, note string) (Target, error) {
	var out Target
	notify := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, notify, err = s.updateTarget(ctx, tx, id, in, actor, note, ActionEdited)
		return err
	})
	if err != nil {
		return Target{}, err
	}
	if notify {
		s.changed(ChangeTarget)
	}
	return out, nil
}

func (s *Service) updateTarget(ctx context.Context, tx pgx.Tx, id string, in TargetInput, actor Actor, note, action string) (Target, bool, error) {
	NormalizeTarget(&in)
	errs := append(CheckTarget(&in), checkTargetRefs(&in)...)
	if len(errs) > 0 {
		return Target{}, false, &ValidationError{Fields: errs}
	}
	if err := lockHost(ctx, tx, in.Host); err != nil {
		return Target{}, false, err
	}
	cur, err := lockTarget(ctx, tx, id)
	if err != nil {
		return Target{}, false, err
	}
	if cur.MergedInto != "" {
		return Target{}, false, fmt.Errorf("%w: the target was merged into %s", ErrTransition, cur.MergedInto)
	}
	before := cur.TargetInput
	NormalizeTarget(&before)
	changes := diffInputs(&before, &in)
	if len(changes) == 0 {
		return cur, false, nil
	}
	now := s.now()
	identity := identityChanged(&before, &in)
	if identity || asnOf(before.ASN) != asnOf(in.ASN) {
		if err := checkBlocked(ctx, tx, now, in.Host, in.ASN); err != nil {
			return Target{}, false, err
		}
	}
	if identity {
		if dup, err := findDuplicate(ctx, tx, in.Host, in.IPVersion, id); err != nil {
			return Target{}, false, err
		} else if dup != "" {
			return Target{}, false, &ConflictError{What: "host", ExistingID: dup}
		}
	}

	status := cur.Status
	if identity && cur.Status == StatusApproved && !actor.Admin {
		status = StatusPendingReview
		changes["status"] = change{From: cur.Status, To: status}
	}
	if status == StatusApproved {
		if errs := checkApprovable(&in); len(errs) > 0 {
			return Target{}, false, &ValidationError{Fields: errs}
		}
	}
	validation, detail := cur.ValidationStatus, cur.ValidationDetail
	if identity || validation == "failing" {
		validation, detail = s.initialValidation(in.Host)
	}
	if _, err := tx.Exec(ctx, `
UPDATE targets SET slug = $2, name = $3, category = $4, entity_id = $5::uuid, provider_id = $6::uuid, host = $7, ip_version = $8, asn = $9,
       country = $10, continent = $11, region_name = $12, city = $13, latitude = $14, longitude = $15, geo_accuracy_km = $16, scope = $17,
       anycast = $18, is_anchor = $19, anchor_node_id = $20::uuid, protocols = $21, ports = $22, measurement_config = $23::jsonb, priority = $24,
       max_requests_per_min = $25, max_nodes = $26, min_nodes = $27, status = $28, approval_basis = $29, approval_note = $30, source_id = $31,
       source_ref = $32, source_url = $33, license = $34, validation_status = $35, validation_detail = $36, tags = $37, updated_at = $38
WHERE id = $1::uuid`,
		id, in.Slug, in.Name, in.Category, nullable(in.EntityID), nullable(in.ProviderID), in.Host, in.IPVersion, in.ASN,
		in.Country, in.Continent, in.RegionName, in.City, in.Latitude, in.Longitude, in.GeoAccuracyKm, in.Scope,
		in.Anycast, in.IsAnchor, nullable(in.AnchorNodeID), in.Protocols, toInt32s(in.Ports), marshalConfig(in.MeasurementConfig), in.Priority,
		in.MaxRequestsPerMin, in.MaxNodes, in.MinNodes, status, in.ApprovalBasis, in.ApprovalNote, nullable(in.SourceID),
		in.SourceRef, in.SourceURL, in.License, validation, detail, in.Tags, now); err != nil {
		return Target{}, false, pgErr(err, "update target")
	}
	if err := addReview(ctx, tx, now, id, actor, action, note, changes); err != nil {
		return Target{}, false, err
	}
	out, err := getTarget(ctx, tx, id)
	if err != nil {
		return Target{}, false, err
	}
	if cur.Measurable() && !out.Measurable() {
		if _, err := stopAndBump(ctx, tx, now, []string{id}); err != nil {
			return Target{}, false, err
		}
	}
	// The scheduler turns every other difference (ports, params, budget,
	// position) into new assignments on its next run.
	return out, cur.Measurable() || out.Measurable(), nil
}

// setValidation stores a validation result and writes a review row when the
// status changes.
func setValidation(ctx context.Context, q querier, now time.Time, t *Target, status, detail string) error {
	if len(detail) > 500 {
		detail = detail[:500]
	}
	if _, err := q.Exec(ctx, `
UPDATE targets SET validation_status = $2, validation_detail = $3, last_validated_at = $4 WHERE id = $1::uuid`, t.ID, status, detail, now); err != nil {
		return fmt.Errorf("registry: store validation: %w", err)
	}
	if status == t.ValidationStatus {
		return nil
	}
	return addReview(ctx, q, now, t.ID, System, ActionValidated, detail, map[string]change{"validation_status": {From: t.ValidationStatus, To: status}})
}
