package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Service is the target registry.
type Service struct {
	pool     *pgxpool.Pool
	log      *slog.Logger
	now      func() time.Time
	resolver HostResolver
	onChange func(reason string)
}

// New creates the registry service.
func New(deps Deps) *Service {
	s := &Service{pool: deps.Pool, log: deps.Logger, now: deps.Now, resolver: deps.Resolver, onChange: deps.OnPlanChange}
	if s.log == nil {
		s.log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Reasons passed to Deps.OnPlanChange.
const (
	ChangeTarget = "target_change"
	ChangePlan   = "plan_change"
)

func (s *Service) changed(reason string) {
	if s.onChange != nil {
		s.onChange(reason)
	}
}

type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func newID() string {
	return uuid.Must(uuid.NewV7()).String()
}

func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

// nullable turns the empty string into SQL NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func invalid(field, code, format string, args ...any) error {
	return &ValidationError{Fields: []FieldError{{Field: field, Code: code, Message: fmt.Sprintf(format, args...)}}}
}

// inTx runs fn in a transaction and commits when fn returns nil. fn runs
// again when PostgreSQL picked the transaction as the victim of a deadlock:
// the registry and the scheduler both update node rows.
func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = s.inTxOnce(ctx, fn)
		var pe *pgconn.PgError
		if err == nil || !errors.As(err, &pe) || (pe.Code != "40P01" && pe.Code != "40001") {
			return err
		}
	}
	return err
}

func (s *Service) inTxOnce(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("registry: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("registry: commit: %w", err)
	}
	return nil
}

// pgErr maps constraint violations to the registry errors.
func pgErr(err error, what string) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505":
			return &ConflictError{What: "slug"}
		case "23503":
			return invalid(pe.ConstraintName, "unknown_reference", "a referenced row does not exist (%s)", pe.ConstraintName)
		case "23514":
			return invalid(pe.ConstraintName, "invalid", "value not allowed (%s)", pe.ConstraintName)
		}
	}
	return fmt.Errorf("registry: %s: %w", what, err)
}

// ---------------------------------------------------------------------------
// Paging
// ---------------------------------------------------------------------------

const (
	defaultLimit = 50
	maxLimit     = 500
)

func limitOf(n int) int {
	switch {
	case n <= 0:
		return defaultLimit
	case n > maxLimit:
		return maxLimit
	}
	return n
}

func encodeCursor(name, id string) string {
	raw, _ := json.Marshal([2]string{name, id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(c string) (name, id string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	var pair [2]string
	if err != nil || json.Unmarshal(raw, &pair) != nil || !validID(pair[1]) {
		return "", "", invalid("cursor", "invalid", "cursor is not valid")
	}
	return pair[0], pair[1], nil
}

// likePattern escapes a search term for ILIKE ... ESCAPE '\'.
func likePattern(term string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.TrimSpace(term)) + "%"
}

// where collects conditions and their arguments.
type where struct {
	conds []string
	args  []any
}

// add appends a condition. Every "?" is replaced by the next placeholder.
func (w *where) add(cond string, args ...any) {
	for _, a := range args {
		w.args = append(w.args, a)
		cond = strings.Replace(cond, "?", fmt.Sprintf("$%d", len(w.args)), 1)
	}
	w.conds = append(w.conds, cond)
}

func (w *where) sql() string {
	if len(w.conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.conds, " AND ")
}

// ---------------------------------------------------------------------------
// Plan versions and assignments
// ---------------------------------------------------------------------------

// bumpPlanVersions gives the nodes a fresh plan version. The agent API hands
// a new plan to every node whose version differs from the one it reported.
func bumpPlanVersions(ctx context.Context, q querier, nodeIDs []string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	ids := append([]string(nil), nodeIDs...)
	sort.Strings(ids)
	versions := make([]string, len(ids))
	for i := range ids {
		versions[i] = newID()
	}
	if _, err := q.Exec(ctx, `
UPDATE nodes n SET plan_version = v.version
FROM unnest($1::text[]::uuid[], $2::text[]) AS v(id, version)
WHERE n.id = v.id`, ids, versions); err != nil {
		return fmt.Errorf("registry: bump plan versions: %w", err)
	}
	return nil
}

// stopMeasuring removes every piece of planned work for the targets at once:
// recurring assignments are deactivated, open one-off jobs are cancelled. It
// returns the nodes that had such work, sorted.
func stopMeasuring(ctx context.Context, q querier, now time.Time, targetIDs []string) ([]string, error) {
	if len(targetIDs) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `
WITH a AS (
  UPDATE measurement_assignments SET active = false, updated_at = $2
  WHERE target_id = ANY($1::text[]::uuid[]) AND active
  RETURNING node_id
), j AS (
  UPDATE measurement_jobs SET status = 'cancelled', completed_at = $2
  WHERE target_id = ANY($1::text[]::uuid[]) AND status IN ('queued','leased')
  RETURNING node_id
)
SELECT DISTINCT node_id::text FROM (SELECT node_id FROM a UNION ALL SELECT node_id FROM j) x ORDER BY 1`, targetIDs, now)
	if err != nil {
		return nil, fmt.Errorf("registry: stop measuring: %w", err)
	}
	nodes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("registry: stop measuring: %w", err)
	}
	return nodes, nil
}

// stopAndBump is stopMeasuring followed by a plan version bump of the nodes
// that lost work.
func stopAndBump(ctx context.Context, q querier, now time.Time, targetIDs []string) ([]string, error) {
	nodes, err := stopMeasuring(ctx, q, now, targetIDs)
	if err != nil {
		return nil, err
	}
	return nodes, bumpPlanVersions(ctx, q, nodes)
}

// ---------------------------------------------------------------------------
// Providers
// ---------------------------------------------------------------------------

const providerCols = `id::text, slug::text, name, kind, website, status_page_url, status_api_url, status_api_kind, country::text, source, created_at, updated_at`

func scanProvider(row pgx.Row) (Provider, error) {
	var p Provider
	err := row.Scan(&p.ID, &p.Slug, &p.Name, &p.Kind, &p.Website, &p.StatusPageURL, &p.StatusAPIURL, &p.StatusAPIKind, &p.Country, &p.Source, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// CreateProvider adds a provider.
func (s *Service) CreateProvider(ctx context.Context, in ProviderInput) (Provider, error) {
	return createProvider(ctx, s.pool, s.now(), in, "admin")
}

func createProvider(ctx context.Context, q querier, now time.Time, in ProviderInput, source string) (Provider, error) {
	if errs := checkProvider(&in); len(errs) > 0 {
		return Provider{}, &ValidationError{Fields: errs}
	}
	p, err := scanProvider(q.QueryRow(ctx, `
INSERT INTO providers (id, slug, name, kind, website, status_page_url, status_api_url, status_api_kind, country, source, created_at, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
RETURNING `+providerCols, newID(), in.Slug, in.Name, in.Kind, in.Website, in.StatusPageURL, in.StatusAPIURL, in.StatusAPIKind, in.Country, source, now))
	if err != nil {
		return Provider{}, pgErr(err, "create provider")
	}
	return p, nil
}

// UpdateProvider replaces the editable fields of a provider.
func (s *Service) UpdateProvider(ctx context.Context, id string, in ProviderInput) (Provider, error) {
	return updateProvider(ctx, s.pool, s.now(), id, in)
}

func updateProvider(ctx context.Context, q querier, now time.Time, id string, in ProviderInput) (Provider, error) {
	if !validID(id) {
		return Provider{}, ErrNotFound
	}
	if errs := checkProvider(&in); len(errs) > 0 {
		return Provider{}, &ValidationError{Fields: errs}
	}
	p, err := scanProvider(q.QueryRow(ctx, `
UPDATE providers SET slug = $2, name = $3, kind = $4, website = $5, status_page_url = $6, status_api_url = $7,
       status_api_kind = $8, country = $9, updated_at = $10
WHERE id = $1::uuid
RETURNING `+providerCols, id, in.Slug, in.Name, in.Kind, in.Website, in.StatusPageURL, in.StatusAPIURL, in.StatusAPIKind, in.Country, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, pgErr(err, "update provider")
	}
	return p, nil
}

// GetProvider returns one provider.
func (s *Service) GetProvider(ctx context.Context, id string) (Provider, error) {
	if !validID(id) {
		return Provider{}, ErrNotFound
	}
	p, err := scanProvider(s.pool.QueryRow(ctx, `SELECT `+providerCols+` FROM providers WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("registry: get provider: %w", err)
	}
	return p, nil
}

// DeleteProvider removes a provider. Entities and targets that pointed at it
// keep existing without a provider.
func (s *Service) DeleteProvider(ctx context.Context, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM providers WHERE id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("registry: delete provider: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListProviders returns providers ordered by name.
func (s *Service) ListProviders(ctx context.Context, f ProviderFilter) (Page[Provider], error) {
	var w where
	if strings.TrimSpace(f.Search) != "" {
		w.add(`(name ILIKE ? ESCAPE '\' OR slug::text ILIKE ? ESCAPE '\')`, likePattern(f.Search), likePattern(f.Search))
	}
	if len(f.Kinds) > 0 {
		w.add(`kind = ANY(?::text[])`, f.Kinds)
	}
	if f.Cursor != "" {
		name, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return Page[Provider]{}, err
		}
		w.add(`(name, id) > (?, ?::uuid)`, name, id)
	}
	limit := limitOf(f.Limit)
	w.args = append(w.args, limit+1)
	rows, err := s.pool.Query(ctx, `SELECT `+providerCols+` FROM providers`+w.sql()+fmt.Sprintf(` ORDER BY name, id LIMIT $%d`, len(w.args)), w.args...)
	if err != nil {
		return Page[Provider]{}, fmt.Errorf("registry: list providers: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Provider, error) { return scanProvider(row) })
	if err != nil {
		return Page[Provider]{}, fmt.Errorf("registry: list providers: %w", err)
	}
	page := Page[Provider]{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.Name, last.ID)
	}
	if page.Items == nil {
		page.Items = []Provider{}
	}
	return page, nil
}

// ---------------------------------------------------------------------------
// Infrastructure entities
// ---------------------------------------------------------------------------

const entityCols = `id::text, kind, slug::text, name, coalesce(provider_id::text, ''), coalesce(parent_id::text, ''), asn, country::text, continent::text,
       region_name, city, latitude, longitude, geo_accuracy_km, website, external_ids, attributes, tags, coalesce(source_id, ''), source_ref, license, active, created_at, updated_at`

func scanEntity(row pgx.Row) (Entity, error) {
	var e Entity
	var accuracy *int32
	var externalIDs, attributes []byte
	err := row.Scan(&e.ID, &e.Kind, &e.Slug, &e.Name, &e.ProviderID, &e.ParentID, &e.ASN, &e.Country, &e.Continent,
		&e.RegionName, &e.City, &e.Latitude, &e.Longitude, &accuracy, &e.Website, &externalIDs, &attributes, &e.Tags, &e.SourceID, &e.SourceRef, &e.License, &e.Active, &e.CreatedAt, &e.UpdatedAt)
	if accuracy != nil {
		v := int(*accuracy)
		e.GeoAccuracyKm = &v
	}
	e.ExternalIDs, e.Attributes = externalIDs, attributes
	if e.Tags == nil {
		e.Tags = []string{}
	}
	return e, err
}

func checkEntityRefs(in *EntityInput) []FieldError {
	var errs []FieldError
	if in.ProviderID != "" && !validID(in.ProviderID) {
		errs = append(errs, FieldError{Field: "provider_id", Code: "invalid", Message: "provider_id is not an ID"})
	}
	if in.ParentID != "" && !validID(in.ParentID) {
		errs = append(errs, FieldError{Field: "parent_id", Code: "invalid", Message: "parent_id is not an ID"})
	}
	return errs
}

// CreateEntity adds an infrastructure entity. Creating an entity never makes
// anything measurable.
func (s *Service) CreateEntity(ctx context.Context, in EntityInput) (Entity, error) {
	return createEntity(ctx, s.pool, s.now(), in)
}

func createEntity(ctx context.Context, q querier, now time.Time, in EntityInput) (Entity, error) {
	errs := append(checkEntity(&in), checkEntityRefs(&in)...)
	if len(errs) > 0 {
		return Entity{}, &ValidationError{Fields: errs}
	}
	e, err := scanEntity(q.QueryRow(ctx, `
INSERT INTO infrastructure_entities (id, kind, slug, name, provider_id, parent_id, asn, country, continent, region_name, city,
       latitude, longitude, geo_accuracy_km, website, external_ids, attributes, tags, source_id, source_ref, license, active, created_at, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6::uuid, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16::jsonb, $17::jsonb, $18, $19, $20, $21, $22, $23, $23)
RETURNING `+entityCols, newID(), in.Kind, in.Slug, in.Name, nullable(in.ProviderID), nullable(in.ParentID), in.ASN, in.Country, in.Continent, in.RegionName, in.City,
		in.Latitude, in.Longitude, in.GeoAccuracyKm, in.Website, string(in.ExternalIDs), string(in.Attributes), in.Tags, nullable(in.SourceID), in.SourceRef, in.License, in.Active, now))
	if err != nil {
		return Entity{}, pgErr(err, "create entity")
	}
	return e, nil
}

// UpdateEntity replaces the editable fields of an entity.
func (s *Service) UpdateEntity(ctx context.Context, id string, in EntityInput) (Entity, error) {
	return updateEntity(ctx, s.pool, s.now(), id, in)
}

func updateEntity(ctx context.Context, q querier, now time.Time, id string, in EntityInput) (Entity, error) {
	if !validID(id) {
		return Entity{}, ErrNotFound
	}
	errs := append(checkEntity(&in), checkEntityRefs(&in)...)
	if in.ParentID == id {
		errs = append(errs, FieldError{Field: "parent_id", Code: "invalid", Message: "an entity cannot be its own parent"})
	}
	if len(errs) > 0 {
		return Entity{}, &ValidationError{Fields: errs}
	}
	e, err := scanEntity(q.QueryRow(ctx, `
UPDATE infrastructure_entities SET kind = $2, slug = $3, name = $4, provider_id = $5::uuid, parent_id = $6::uuid, asn = $7, country = $8,
       continent = $9, region_name = $10, city = $11, latitude = $12, longitude = $13, geo_accuracy_km = $14, website = $15,
       external_ids = $16::jsonb, attributes = $17::jsonb, tags = $18, source_id = $19, source_ref = $20, license = $21, active = $22, updated_at = $23
WHERE id = $1::uuid
RETURNING `+entityCols, id, in.Kind, in.Slug, in.Name, nullable(in.ProviderID), nullable(in.ParentID), in.ASN, in.Country, in.Continent, in.RegionName, in.City,
		in.Latitude, in.Longitude, in.GeoAccuracyKm, in.Website, string(in.ExternalIDs), string(in.Attributes), in.Tags, nullable(in.SourceID), in.SourceRef, in.License, in.Active, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entity{}, ErrNotFound
	}
	if err != nil {
		return Entity{}, pgErr(err, "update entity")
	}
	return e, nil
}

// GetEntity returns one entity.
func (s *Service) GetEntity(ctx context.Context, id string) (Entity, error) {
	if !validID(id) {
		return Entity{}, ErrNotFound
	}
	e, err := scanEntity(s.pool.QueryRow(ctx, `SELECT `+entityCols+` FROM infrastructure_entities WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entity{}, ErrNotFound
	}
	if err != nil {
		return Entity{}, fmt.Errorf("registry: get entity: %w", err)
	}
	return e, nil
}

// DeleteEntity removes an entity. Targets that pointed at it keep existing
// without an entity.
func (s *Service) DeleteEntity(ctx context.Context, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM infrastructure_entities WHERE id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("registry: delete entity: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListEntities returns entities ordered by name.
func (s *Service) ListEntities(ctx context.Context, f EntityFilter) (Page[Entity], error) {
	var w where
	if strings.TrimSpace(f.Search) != "" {
		w.add(`name ILIKE ? ESCAPE '\'`, likePattern(f.Search))
	}
	if len(f.Kinds) > 0 {
		w.add(`kind = ANY(?::text[])`, f.Kinds)
	}
	if f.Country != "" {
		w.add(`country = ?`, strings.ToUpper(f.Country))
	}
	if f.ProviderID != "" {
		if !validID(f.ProviderID) {
			return Page[Entity]{Items: []Entity{}}, nil
		}
		w.add(`provider_id = ?::uuid`, f.ProviderID)
	}
	if f.Cursor != "" {
		name, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return Page[Entity]{}, err
		}
		w.add(`(name, id) > (?, ?::uuid)`, name, id)
	}
	limit := limitOf(f.Limit)
	w.args = append(w.args, limit+1)
	rows, err := s.pool.Query(ctx, `SELECT `+entityCols+` FROM infrastructure_entities`+w.sql()+fmt.Sprintf(` ORDER BY name, id LIMIT $%d`, len(w.args)), w.args...)
	if err != nil {
		return Page[Entity]{}, fmt.Errorf("registry: list entities: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entity, error) { return scanEntity(row) })
	if err != nil {
		return Page[Entity]{}, fmt.Errorf("registry: list entities: %w", err)
	}
	page := Page[Entity]{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.Name, last.ID)
	}
	if page.Items == nil {
		page.Items = []Entity{}
	}
	return page, nil
}
