package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/catalog"
)

// CatalogSourceID is the external_sources row that built-in entries point at.
const CatalogSourceID = "netpulse_catalog"

// catalogActor is the actor of catalog loads. The catalog is reviewed in the
// repository, so a changed host of a built-in target does not go back to
// review.
var catalogActor = Actor{Admin: true}

// LoadCounts counts what a catalog load did to one kind of row.
type LoadCounts struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	// Skipped entries were not written: deleted by an administrator, covered
	// by the blocklist, or in conflict with another row. Notes say which.
	Skipped int `json:"skipped"`
	// Removed entries are no longer in the catalog. Targets were disabled,
	// plans paused.
	Removed int `json:"removed"`
	// FieldsKept counts fields the catalog wanted to change but an
	// administrator had edited.
	FieldsKept int `json:"fields_kept"`
}

// LoadReport is the result of a catalog load.
type LoadReport struct {
	Providers LoadCounts `json:"providers"`
	Entities  LoadCounts `json:"entities"`
	Targets   LoadCounts `json:"targets"`
	Plans     LoadCounts `json:"plans"`
	Notes     []string   `json:"notes"`
}

// LoadEmbeddedCatalog loads the catalog compiled into the binary. Call it at
// every controller start: a second load of the same catalog writes nothing.
func (s *Service) LoadEmbeddedCatalog(ctx context.Context) (LoadReport, error) {
	cat, err := catalog.Embedded()
	if err != nil {
		return LoadReport{}, fmt.Errorf("registry: %w", err)
	}
	return s.LoadCatalog(ctx, cat)
}

// LoadCatalog writes a catalog into the database.
//
// Rows are matched by slug through registry_catalog_state, which remembers
// what the loader wrote last time. A field is only updated when the row
// still holds the value the loader wrote: anything an administrator changed
// stays, and so does a status an administrator set. New targets start
// approved, with the basis and note of their catalog entry. A target that
// left the catalog is disabled, a plan that left it is paused.
//
// The load runs in one transaction. A catalog that fails catalog.Check is
// not loaded at all.
func (s *Service) LoadCatalog(ctx context.Context, cat *catalog.Catalog) (LoadReport, error) {
	if issues := catalog.Check(cat); len(issues) > 0 {
		parts := make([]string, 0, 5)
		for i, issue := range issues {
			if i == 5 {
				parts = append(parts, fmt.Sprintf("and %d more", len(issues)-5))
				break
			}
			parts = append(parts, issue.String())
		}
		return LoadReport{}, fmt.Errorf("registry: catalog has %d problems: %s", len(issues), strings.Join(parts, "; "))
	}
	var report LoadReport
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		report = LoadReport{Notes: []string{}}
		l := &loader{s: s, tx: tx, now: s.now(), report: &report}
		return l.run(ctx, cat)
	})
	if err != nil {
		return LoadReport{}, err
	}
	if c := report.Plans; c.Created+c.Updated+c.Removed > 0 {
		s.changed(ChangePlan)
	}
	if c := report.Targets; c.Created+c.Updated+c.Removed > 0 {
		s.changed(ChangeTarget)
	}
	s.log.Info("registry: catalog loaded",
		"targets_created", report.Targets.Created, "targets_updated", report.Targets.Updated, "targets_skipped", report.Targets.Skipped,
		"plans_created", report.Plans.Created, "plans_updated", report.Plans.Updated, "fields_kept", report.Targets.FieldsKept+report.Plans.FieldsKept)
	return report, nil
}

type fields = map[string]json.RawMessage

type catalogState struct {
	rowID   string
	hash    string
	applied fields
}

type loader struct {
	s      *Service
	tx     pgx.Tx
	now    time.Time
	report *LoadReport

	providerIDs map[string]string // slug -> row ID
	entityIDs   map[string]string // kind/slug -> row ID
	targetIDs   map[string]string // slug -> row ID
}

func (l *loader) note(format string, args ...any) {
	l.report.Notes = append(l.report.Notes, fmt.Sprintf(format, args...))
}

func (l *loader) run(ctx context.Context, cat *catalog.Catalog) error {
	// Two controllers starting at the same time load one after the other.
	if _, err := l.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('registry-catalog', 0))`); err != nil {
		return fmt.Errorf("registry: catalog lock: %w", err)
	}
	if _, err := l.tx.Exec(ctx, `
INSERT INTO external_sources (id, name, kind, url, license, attribution, commercial_use, enabled, health)
VALUES ($1, 'NetPulse built-in catalog', 'builtin', '', '', 'Compiled from the operators'' own documentation, see docs/targets.md', 'allowed', false, 'ok')
ON CONFLICT (id) DO NOTHING`, CatalogSourceID); err != nil {
		return fmt.Errorf("registry: catalog source: %w", err)
	}
	if err := l.providers(ctx, cat); err != nil {
		return err
	}
	if err := l.entities(ctx, cat); err != nil {
		return err
	}
	if err := l.targets(ctx, cat); err != nil {
		return err
	}
	return l.plans(ctx, cat)
}

// ---------------------------------------------------------------------------
// State and three-way merge
// ---------------------------------------------------------------------------

func (l *loader) state(ctx context.Context, kind string) (map[string]catalogState, error) {
	rows, err := l.tx.Query(ctx, `SELECT slug, row_id::text, hash, applied FROM registry_catalog_state WHERE kind = $1`, kind)
	if err != nil {
		return nil, fmt.Errorf("registry: catalog state: %w", err)
	}
	defer rows.Close()
	out := map[string]catalogState{}
	for rows.Next() {
		var slug string
		var st catalogState
		var applied []byte
		if err := rows.Scan(&slug, &st.rowID, &st.hash, &applied); err != nil {
			return nil, fmt.Errorf("registry: catalog state: %w", err)
		}
		st.applied = fields{}
		_ = json.Unmarshal(applied, &st.applied)
		out[slug] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("registry: catalog state: %w", err)
	}
	return out, nil
}

func (l *loader) saveState(ctx context.Context, kind, slug, rowID, hash string, applied fields) error {
	raw, err := json.Marshal(applied)
	if err != nil {
		return fmt.Errorf("registry: catalog state: %w", err)
	}
	if _, err := l.tx.Exec(ctx, `
INSERT INTO registry_catalog_state (kind, slug, row_id, hash, applied, applied_at)
VALUES ($1, $2, $3::uuid, $4, $5::jsonb, $6)
ON CONFLICT (kind, slug) DO UPDATE SET row_id = EXCLUDED.row_id, hash = EXCLUDED.hash, applied = EXCLUDED.applied, applied_at = EXCLUDED.applied_at`,
		kind, slug, rowID, hash, string(raw), l.now); err != nil {
		return fmt.Errorf("registry: catalog state: %w", err)
	}
	return nil
}

func (l *loader) dropState(ctx context.Context, kind, slug string) error {
	if _, err := l.tx.Exec(ctx, `DELETE FROM registry_catalog_state WHERE kind = $1 AND slug = $2`, kind, slug); err != nil {
		return fmt.Errorf("registry: catalog state: %w", err)
	}
	return nil
}

// fieldsOf returns the JSON fields of a value.
func fieldsOf(v any) fields {
	out := fields{}
	raw, err := json.Marshal(v)
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func emptyJSON(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", `""`, "0", "false", "[]", "{}":
		return true
	}
	return false
}

// sameJSON compares two JSON values by content: key order and spacing do
// not matter (PostgreSQL rewrites jsonb), and all empty values are equal.
func sameJSON(a, b json.RawMessage) bool {
	if emptyJSON(a) || emptyJSON(b) {
		return emptyJSON(a) && emptyJSON(b)
	}
	if bytes.Equal(a, b) {
		return true
	}
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	ac, _ := json.Marshal(av)
	bc, _ := json.Marshal(bv)
	return bytes.Equal(ac, bc)
}

// mergeFields is the three-way merge of one row. cur is the row, applied is
// what the loader wrote last time, desired is the catalog entry now. A
// field is taken from the catalog only if the row still holds the applied
// value. kept counts fields where the catalog and an administrator disagree.
func mergeFields(cur, applied, desired fields) (merged fields, changed bool, kept int) {
	merged = make(fields, len(cur))
	for k, v := range cur {
		merged[k] = v
	}
	keys := map[string]bool{}
	for k := range desired {
		keys[k] = true
	}
	for k := range applied {
		keys[k] = true
	}
	for k := range keys {
		c, a, d := cur[k], applied[k], desired[k]
		if sameJSON(c, d) {
			continue
		}
		if !sameJSON(c, a) {
			if !sameJSON(a, d) {
				kept++
			}
			continue
		}
		changed = true
		if emptyJSON(d) {
			delete(merged, k)
		} else {
			merged[k] = d
		}
	}
	return merged, changed, kept
}

// decodeFields fills dst (a pointer to a zero value) from fields.
func decodeFields(f fields, dst any) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ---------------------------------------------------------------------------
// Providers
// ---------------------------------------------------------------------------

func (l *loader) providers(ctx context.Context, cat *catalog.Catalog) error {
	state, err := l.state(ctx, "provider")
	if err != nil {
		return err
	}
	existing, err := l.existing(ctx, `SELECT id::text, slug::text FROM providers`)
	if err != nil {
		return err
	}
	l.providerIDs = map[string]string{}
	counts := &l.report.Providers
	seen := map[string]bool{}
	for _, entry := range cat.Providers {
		seen[entry.Slug] = true
		hash := catalog.Hash(entry)
		desired := ProviderInput{Slug: entry.Slug, Name: entry.Name, Kind: entry.Kind, Website: entry.Website, StatusPageURL: entry.StatusPageURL,
			StatusAPIURL: entry.StatusAPIURL, StatusAPIKind: entry.StatusAPIKind, Country: strPtr(entry.Country)}
		st, known := state[entry.Slug]
		switch {
		case known && !existing.ids[st.rowID]:
			counts.Skipped++
			l.note("provider %s: deleted by an administrator, not created again", entry.Slug)
			continue
		case known && st.hash == hash:
			counts.Unchanged++
			l.providerIDs[entry.Slug] = st.rowID
			continue
		case !known && existing.bySlug[entry.Slug] != "":
			// A row with this slug that the loader did not write is left as it is.
			id := existing.bySlug[entry.Slug]
			l.providerIDs[entry.Slug] = id
			counts.Unchanged++
			l.note("provider %s: existing row adopted without changes", entry.Slug)
			if err := l.saveState(ctx, "provider", entry.Slug, id, hash, fieldsOf(desired)); err != nil {
				return err
			}
			continue
		case !known:
			p, err := createProvider(ctx, l.tx, l.now, desired, "catalog")
			if err != nil {
				return fmt.Errorf("registry: catalog provider %s: %w", entry.Slug, err)
			}
			counts.Created++
			l.providerIDs[entry.Slug] = p.ID
			if err := l.saveState(ctx, "provider", entry.Slug, p.ID, hash, fieldsOf(desired)); err != nil {
				return err
			}
			continue
		}
		cur, err := scanProvider(l.tx.QueryRow(ctx, `SELECT `+providerCols+` FROM providers WHERE id = $1::uuid`, st.rowID))
		if err != nil {
			return fmt.Errorf("registry: catalog provider %s: %w", entry.Slug, err)
		}
		merged, changed, kept := mergeFields(fieldsOf(cur.ProviderInput), st.applied, fieldsOf(desired))
		counts.FieldsKept += kept
		if changed {
			var in ProviderInput
			if err := decodeFields(merged, &in); err != nil {
				return fmt.Errorf("registry: catalog provider %s: %w", entry.Slug, err)
			}
			if _, err := updateProvider(ctx, l.tx, l.now, st.rowID, in); err != nil {
				return fmt.Errorf("registry: catalog provider %s: %w", entry.Slug, err)
			}
			counts.Updated++
		} else {
			counts.Unchanged++
		}
		l.providerIDs[entry.Slug] = st.rowID
		if err := l.saveState(ctx, "provider", entry.Slug, st.rowID, hash, fieldsOf(desired)); err != nil {
			return err
		}
	}
	for slug := range state {
		if !seen[slug] {
			// The provider stays: targets and incidents may point at it.
			counts.Removed++
			if err := l.dropState(ctx, "provider", slug); err != nil {
				return err
			}
		}
	}
	return nil
}

type existingRows struct {
	ids    map[string]bool
	bySlug map[string]string
}

// existing reads (id, key) pairs of a table.
func (l *loader) existing(ctx context.Context, sql string) (existingRows, error) {
	out := existingRows{ids: map[string]bool{}, bySlug: map[string]string{}}
	rows, err := l.tx.Query(ctx, sql)
	if err != nil {
		return out, fmt.Errorf("registry: catalog: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return out, fmt.Errorf("registry: catalog: %w", err)
		}
		out.ids[id] = true
		out.bySlug[strings.ToLower(key)] = id
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("registry: catalog: %w", err)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Entities
// ---------------------------------------------------------------------------

func (l *loader) entityInput(e catalog.Entity, hash string) EntityInput {
	attributes := map[string]any{}
	for k, v := range e.Attributes {
		attributes[k] = v
	}
	if e.SourceURL != "" {
		attributes["source_url"] = e.SourceURL
	}
	rawAttributes, err := json.Marshal(attributes)
	if err != nil {
		rawAttributes = []byte("{}")
	}
	in := EntityInput{Kind: e.Kind, Slug: e.Slug, Name: e.Name, ProviderID: l.providerIDs[e.Provider], ParentID: l.entityIDs[e.Parent],
		Country: strPtr(e.Country), Continent: strPtr(e.Continent), RegionName: e.RegionName, City: e.City, Latitude: e.Latitude, Longitude: e.Longitude,
		Website: e.Website, ExternalIDs: json.RawMessage("{}"), Attributes: rawAttributes, Tags: cleanTags(e.Tags),
		SourceID: CatalogSourceID, SourceRef: hash, Active: true}
	if e.ASN > 0 {
		asn := e.ASN
		in.ASN = &asn
	}
	if e.GeoAccuracyKm > 0 {
		km := e.GeoAccuracyKm
		in.GeoAccuracyKm = &km
	}
	return in
}

func (l *loader) entities(ctx context.Context, cat *catalog.Catalog) error {
	state, err := l.state(ctx, "entity")
	if err != nil {
		return err
	}
	existing, err := l.existing(ctx, `SELECT id::text, kind || '/' || slug::text FROM infrastructure_entities`)
	if err != nil {
		return err
	}
	l.entityIDs = map[string]string{}
	counts := &l.report.Entities
	seen := map[string]bool{}

	// Parents first. An entity whose parent was skipped is written without one.
	pending := append([]catalog.Entity(nil), cat.Entities...)
	done := map[string]bool{}
	for len(pending) > 0 {
		var next []catalog.Entity
		for _, entry := range pending {
			if entry.Parent != "" && !done[entry.Parent] {
				next = append(next, entry)
				continue
			}
			key := entry.Kind + "/" + entry.Slug
			done[key], seen[key] = true, true
			if err := l.entity(ctx, entry, key, state, existing, counts); err != nil {
				return err
			}
		}
		if len(next) == len(pending) {
			return fmt.Errorf("registry: catalog entities have a parent cycle (%s)", next[0].Kind+"/"+next[0].Slug)
		}
		pending = next
	}
	for key := range state {
		if !seen[key] {
			counts.Removed++
			if err := l.dropState(ctx, "entity", key); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *loader) entity(ctx context.Context, entry catalog.Entity, key string, state map[string]catalogState, existing existingRows, counts *LoadCounts) error {
	hash := catalog.Hash(entry)
	desired := l.entityInput(entry, hash)
	st, known := state[key]
	switch {
	case known && !existing.ids[st.rowID]:
		counts.Skipped++
		l.note("entity %s: deleted by an administrator, not created again", key)
		return nil
	case known && st.hash == hash && sameJSON(st.applied["provider_id"], fieldsOf(desired)["provider_id"]) && sameJSON(st.applied["parent_id"], fieldsOf(desired)["parent_id"]):
		counts.Unchanged++
		l.entityIDs[key] = st.rowID
		return nil
	case !known && existing.bySlug[key] != "":
		id := existing.bySlug[key]
		l.entityIDs[key] = id
		counts.Unchanged++
		l.note("entity %s: existing row adopted without changes", key)
		return l.saveState(ctx, "entity", key, id, hash, fieldsOf(desired))
	case !known:
		e, err := createEntity(ctx, l.tx, l.now, desired)
		if err != nil {
			return fmt.Errorf("registry: catalog entity %s: %w", key, err)
		}
		counts.Created++
		l.entityIDs[key] = e.ID
		return l.saveState(ctx, "entity", key, e.ID, hash, fieldsOf(desired))
	}
	cur, err := scanEntity(l.tx.QueryRow(ctx, `SELECT `+entityCols+` FROM infrastructure_entities WHERE id = $1::uuid`, st.rowID))
	if err != nil {
		return fmt.Errorf("registry: catalog entity %s: %w", key, err)
	}
	merged, changed, kept := mergeFields(fieldsOf(cur.EntityInput), st.applied, fieldsOf(desired))
	counts.FieldsKept += kept
	if changed {
		var in EntityInput
		if err := decodeFields(merged, &in); err != nil {
			return fmt.Errorf("registry: catalog entity %s: %w", key, err)
		}
		if _, err := updateEntity(ctx, l.tx, l.now, st.rowID, in); err != nil {
			return fmt.Errorf("registry: catalog entity %s: %w", key, err)
		}
		counts.Updated++
	} else {
		counts.Unchanged++
	}
	l.entityIDs[key] = st.rowID
	return l.saveState(ctx, "entity", key, st.rowID, hash, fieldsOf(desired))
}

// ---------------------------------------------------------------------------
// Targets
// ---------------------------------------------------------------------------

func (l *loader) targetInput(t catalog.Target, hash string) TargetInput {
	in := TargetInput{Slug: t.Slug, Name: t.Name, Category: t.Category, ProviderID: l.providerIDs[t.Provider], EntityID: l.entityIDs[t.Entity],
		Host: t.Host, IPVersion: t.IPVersion, Country: strPtr(t.Country), Continent: strPtr(t.Continent), RegionName: t.RegionName, City: t.City,
		Latitude: t.Latitude, Longitude: t.Longitude, Scope: t.Scope, Anycast: t.IsAnycast(),
		Protocols: append([]string(nil), t.Protocols...), Ports: append([]int(nil), t.Ports...), MeasurementConfig: map[string]TypeConfig{},
		Priority: t.Priority, MaxRequestsPerMin: t.MaxRequestsPerMin, MaxNodes: t.MaxNodes, MinNodes: t.MinNodes,
		ApprovalBasis: t.ApprovalBasis, ApprovalNote: strings.TrimSpace(t.ApprovalNote), SourceID: CatalogSourceID, SourceRef: hash,
		SourceURL: t.SourceURL, License: t.License, Tags: append([]string(nil), t.Tags...)}
	if t.ASN > 0 {
		asn := t.ASN
		in.ASN = &asn
	}
	if t.GeoAccuracyKm > 0 {
		km := t.GeoAccuracyKm
		in.GeoAccuracyKm = &km
	}
	for typ, cfg := range t.MeasurementConfig {
		tc := TypeConfig{IntervalSec: cfg.IntervalSec, Port: cfg.Port}
		if len(cfg.Params) > 0 {
			tc.Params = cfg.RawParams()
		}
		in.MeasurementConfig[typ] = tc
	}
	NormalizeTarget(&in)
	return in
}

// softError reports whether a failed write of one target should be noted
// and skipped instead of failing the whole load.
func softError(err error) bool {
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrTransition)
}

func (l *loader) targets(ctx context.Context, cat *catalog.Catalog) error {
	state, err := l.state(ctx, "target")
	if err != nil {
		return err
	}
	existing, err := l.existing(ctx, `SELECT id::text, slug::text FROM targets`)
	if err != nil {
		return err
	}
	l.targetIDs = map[string]string{}
	counts := &l.report.Targets
	seen := map[string]bool{}
	for _, entry := range cat.Targets {
		seen[entry.Slug] = true
		hash := catalog.Hash(entry)
		desired := l.targetInput(entry, hash)
		want := fieldsOf(desired)
		st, known := state[entry.Slug]
		switch {
		case known && !existing.ids[st.rowID]:
			counts.Skipped++
			l.note("target %s: row is gone, not created again", entry.Slug)
			continue
		case known && st.hash == hash && sameJSON(st.applied["provider_id"], want["provider_id"]) && sameJSON(st.applied["entity_id"], want["entity_id"]):
			counts.Unchanged++
			l.targetIDs[entry.Slug] = st.rowID
			continue
		case !known && existing.bySlug[entry.Slug] != "":
			id := existing.bySlug[entry.Slug]
			l.targetIDs[entry.Slug] = id
			counts.Unchanged++
			l.note("target %s: existing row adopted without changes, its status is not touched", entry.Slug)
			if err := l.saveState(ctx, "target", entry.Slug, id, hash, want); err != nil {
				return err
			}
			continue
		}

		// One target that cannot be written (blocklist, a manual target with
		// the same host) must not stop the others: its writes are undone and
		// the reason is noted.
		sp, err := l.tx.Begin(ctx)
		if err != nil {
			return fmt.Errorf("registry: catalog target %s: %w", entry.Slug, err)
		}
		id, outcome, kept, err := l.writeTarget(ctx, sp, entry.Slug, desired, st, known)
		if err != nil {
			_ = sp.Rollback(ctx)
			if !softError(err) {
				return fmt.Errorf("registry: catalog target %s: %w", entry.Slug, err)
			}
			counts.Skipped++
			l.note("target %s: not written: %v", entry.Slug, err)
			continue
		}
		if err := sp.Commit(ctx); err != nil {
			return fmt.Errorf("registry: catalog target %s: %w", entry.Slug, err)
		}
		counts.FieldsKept += kept
		switch outcome {
		case "created":
			counts.Created++
		case "updated":
			counts.Updated++
		default:
			counts.Unchanged++
		}
		l.targetIDs[entry.Slug] = id
		if err := l.saveState(ctx, "target", entry.Slug, id, hash, want); err != nil {
			return err
		}
	}

	// A target that left the catalog has lost the basis it was approved on.
	gone := make([]string, 0)
	for slug := range state {
		if !seen[slug] {
			gone = append(gone, slug)
		}
	}
	sort.Strings(gone)
	for _, slug := range gone {
		st := state[slug]
		counts.Removed++
		if err := l.dropState(ctx, "target", slug); err != nil {
			return err
		}
		if !existing.ids[st.rowID] {
			continue
		}
		cur, err := lockTarget(ctx, l.tx, st.rowID)
		if err != nil {
			return fmt.Errorf("registry: catalog target %s: %w", slug, err)
		}
		if cur.Status != StatusApproved || cur.MergedInto != "" {
			continue
		}
		if _, err := l.tx.Exec(ctx, `UPDATE targets SET status = 'disabled', enabled = false, updated_at = $2 WHERE id = $1::uuid`, cur.ID, l.now); err != nil {
			return pgErr(err, "disable removed catalog target")
		}
		changes := map[string]change{"status": {From: cur.Status, To: StatusDisabled}}
		if cur.Enabled {
			changes["enabled"] = change{From: true, To: false}
		}
		if err := addReview(ctx, l.tx, l.now, cur.ID, System, ActionDisabled, "No longer part of the built-in catalog.", changes); err != nil {
			return err
		}
		if _, err := stopAndBump(ctx, l.tx, l.now, []string{cur.ID}); err != nil {
			return err
		}
		l.note("target %s: no longer in the catalog, disabled", slug)
	}
	return nil
}

func (l *loader) writeTarget(ctx context.Context, sp pgx.Tx, slug string, desired TargetInput, st catalogState, known bool) (id, outcome string, kept int, err error) {
	if !known {
		t, err := l.s.createTarget(ctx, sp, desired, OriginCatalog, System)
		if err != nil {
			return "", "", 0, err
		}
		return t.ID, "created", 0, nil
	}
	cur, err := getTarget(ctx, sp, st.rowID)
	if err != nil {
		return "", "", 0, err
	}
	if cur.MergedInto != "" {
		return cur.ID, "unchanged", 0, nil
	}
	before := cur.TargetInput
	NormalizeTarget(&before)
	merged, changed, kept := mergeFields(fieldsOf(before), st.applied, fieldsOf(desired))
	if !changed {
		return cur.ID, "unchanged", kept, nil
	}
	var in TargetInput
	if err := decodeFields(merged, &in); err != nil {
		return "", "", 0, err
	}
	if _, _, err := l.s.updateTarget(ctx, sp, cur.ID, in, catalogActor, "Updated from the built-in catalog.", ActionEdited); err != nil {
		return "", "", 0, err
	}
	return cur.ID, "updated", kept, nil
}

// ---------------------------------------------------------------------------
// Plans
// ---------------------------------------------------------------------------

// planFields are the columns of measurement_plans the catalog manages.
type planFields struct {
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Status          string          `json:"status"`
	MeasurementType string          `json:"measurement_type"`
	Params          json.RawMessage `json:"params"`
	IntervalSec     int             `json:"interval_sec"`
	TimeoutMs       int             `json:"timeout_ms"`
	Priority        int             `json:"priority"`
	Bucket          string          `json:"bucket"`
	TargetSelector  json.RawMessage `json:"target_selector"`
	NodeSelector    json.RawMessage `json:"node_selector"`
	NodesPerTarget  int             `json:"nodes_per_target"`
	MinDistinctASNs int             `json:"min_distinct_asns"`
	MaxDistanceKm   *int            `json:"max_distance_km"`
	IPVersions      []int           `json:"ip_versions"`
}

// The selector shapes the scheduler reads from measurement_plans.
type planTargetSelector struct {
	Categories []string `json:"categories,omitempty"`
	TargetIDs  []string `json:"target_ids,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Countries  []string `json:"countries,omitempty"`
}

type planNodeSelector struct {
	Countries    []string `json:"countries,omitempty"`
	NetworkTypes []string `json:"network_types,omitempty"`
	MinTrust     string   `json:"min_trust,omitempty"`
	RequireIPv6  bool     `json:"require_ipv6,omitempty"`
}

// planInput converts a catalog plan. ok is false when the plan names targets
// by slug and none of them exists: written like that, the selector would
// select every target instead of none.
func (l *loader) planInput(p catalog.Plan) (planFields, bool) {
	sel := planTargetSelector{Categories: p.TargetSelector.Categories, Tags: p.TargetSelector.Tags, Countries: p.TargetSelector.Countries}
	for _, slug := range p.TargetSelector.TargetSlugs {
		if id := l.targetIDs[slug]; id != "" {
			sel.TargetIDs = append(sel.TargetIDs, id)
		}
	}
	if len(p.TargetSelector.TargetSlugs) > 0 && len(sel.TargetIDs) == 0 {
		return planFields{}, false
	}
	sort.Strings(sel.TargetIDs)
	rawSel, _ := json.Marshal(sel)
	rawNodes, _ := json.Marshal(planNodeSelector{Countries: p.NodeSelector.Countries, NetworkTypes: p.NodeSelector.NetworkTypes,
		MinTrust: p.NodeSelector.MinTrust, RequireIPv6: p.NodeSelector.RequireIPv6})
	versions := append([]int(nil), p.IPVersions...)
	if len(versions) == 0 {
		versions = []int{4, 6}
	}
	sort.Ints(versions)
	return planFields{Name: p.Name, Description: strings.TrimSpace(p.Description), Status: p.Status, MeasurementType: p.MeasurementType,
		Params: p.RawParams(), IntervalSec: p.IntervalSec, TimeoutMs: p.TimeoutMs, Priority: p.Priority, Bucket: p.Bucket,
		TargetSelector: rawSel, NodeSelector: rawNodes, NodesPerTarget: p.NodesPerTarget, MinDistinctASNs: p.MinDistinctASNs,
		MaxDistanceKm: p.MaxDistanceKm, IPVersions: versions}, true
}

func (l *loader) readPlan(ctx context.Context, id string) (planFields, error) {
	var p planFields
	var params, targetSel, nodeSel []byte
	var maxDistance *int32
	var versions []int16
	err := l.tx.QueryRow(ctx, `
SELECT name, description, status, measurement_type, params, interval_sec, timeout_ms, priority, bucket, target_selector, node_selector,
       nodes_per_target, min_distinct_asns, max_distance_km, ip_versions
FROM measurement_plans WHERE id = $1::uuid FOR UPDATE`, id).Scan(&p.Name, &p.Description, &p.Status, &p.MeasurementType, &params, &p.IntervalSec, &p.TimeoutMs,
		&p.Priority, &p.Bucket, &targetSel, &nodeSel, &p.NodesPerTarget, &p.MinDistinctASNs, &maxDistance, &versions)
	if err != nil {
		return p, err
	}
	p.Params, p.TargetSelector, p.NodeSelector = params, targetSel, nodeSel
	if maxDistance != nil {
		v := int(*maxDistance)
		p.MaxDistanceKm = &v
	}
	for _, v := range versions {
		p.IPVersions = append(p.IPVersions, int(v))
	}
	sort.Ints(p.IPVersions)
	return p, nil
}

func planArgs(p planFields) []any {
	versions := make([]int16, len(p.IPVersions))
	for i, v := range p.IPVersions {
		versions[i] = int16(v)
	}
	object := func(raw json.RawMessage) string {
		if emptyJSON(raw) {
			return "{}"
		}
		return string(raw)
	}
	return []any{p.Name, p.Description, p.Status, p.MeasurementType, object(p.Params), p.IntervalSec, p.TimeoutMs, p.Priority, p.Bucket,
		object(p.TargetSelector), object(p.NodeSelector), p.NodesPerTarget, p.MinDistinctASNs, p.MaxDistanceKm, versions}
}

func (l *loader) plans(ctx context.Context, cat *catalog.Catalog) error {
	state, err := l.state(ctx, "plan")
	if err != nil {
		return err
	}
	existing, err := l.existing(ctx, `SELECT id::text, id::text FROM measurement_plans`)
	if err != nil {
		return err
	}
	counts := &l.report.Plans
	seen := map[string]bool{}
	for _, entry := range cat.Plans {
		seen[entry.Slug] = true
		desired, ok := l.planInput(entry)
		if !ok {
			counts.Skipped++
			l.note("plan %s: none of its targets exists, not written", entry.Slug)
			continue
		}
		// The hash covers the resolved target IDs as well.
		hash := catalog.Hash(desired)
		st, known := state[entry.Slug]
		switch {
		case known && !existing.ids[st.rowID]:
			counts.Skipped++
			l.note("plan %s: row is gone, not created again", entry.Slug)
			continue
		case known && st.hash == hash:
			counts.Unchanged++
			continue
		case !known:
			id := newID()
			args := append([]any{id}, planArgs(desired)...)
			args = append(args, l.now)
			if _, err := l.tx.Exec(ctx, `
INSERT INTO measurement_plans (id, name, description, status, measurement_type, params, interval_sec, timeout_ms, priority, bucket,
       target_selector, node_selector, nodes_per_target, min_distinct_asns, max_distance_km, ip_versions, built_in, created_at, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11::jsonb, $12::jsonb, $13, $14, $15, $16, true, $17, $17)`, args...); err != nil {
				return pgErr(err, "create plan "+entry.Slug)
			}
			counts.Created++
			if err := l.saveState(ctx, "plan", entry.Slug, id, hash, fieldsOf(desired)); err != nil {
				return err
			}
			continue
		}
		cur, err := l.readPlan(ctx, st.rowID)
		if err != nil {
			return fmt.Errorf("registry: catalog plan %s: %w", entry.Slug, err)
		}
		merged, changed, kept := mergeFields(fieldsOf(cur), st.applied, fieldsOf(desired))
		counts.FieldsKept += kept
		if changed {
			var next planFields
			if err := decodeFields(merged, &next); err != nil {
				return fmt.Errorf("registry: catalog plan %s: %w", entry.Slug, err)
			}
			args := append([]any{st.rowID}, planArgs(next)...)
			args = append(args, l.now)
			if _, err := l.tx.Exec(ctx, `
UPDATE measurement_plans SET name = $2, description = $3, status = $4, measurement_type = $5, params = $6::jsonb, interval_sec = $7,
       timeout_ms = $8, priority = $9, bucket = $10, target_selector = $11::jsonb, node_selector = $12::jsonb, nodes_per_target = $13,
       min_distinct_asns = $14, max_distance_km = $15, ip_versions = $16, config_version = config_version + 1, updated_at = $17
WHERE id = $1::uuid`, args...); err != nil {
				return pgErr(err, "update plan "+entry.Slug)
			}
			counts.Updated++
		} else {
			counts.Unchanged++
		}
		if err := l.saveState(ctx, "plan", entry.Slug, st.rowID, hash, fieldsOf(desired)); err != nil {
			return err
		}
	}
	for slug, st := range state {
		if seen[slug] {
			continue
		}
		counts.Removed++
		if err := l.dropState(ctx, "plan", slug); err != nil {
			return err
		}
		tag, err := l.tx.Exec(ctx, `UPDATE measurement_plans SET status = 'paused', updated_at = $2 WHERE id = $1::uuid AND status = 'active'`, st.rowID, l.now)
		if err != nil {
			return pgErr(err, "pause removed plan "+slug)
		}
		if tag.RowsAffected() > 0 {
			l.note("plan %s: no longer in the catalog, paused", slug)
		}
	}
	return nil
}
