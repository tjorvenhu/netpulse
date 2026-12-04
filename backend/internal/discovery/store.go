package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store holds the upsert helpers. All writes of connectors go through it.
//
// Administrator edits are preserved like this: next to every imported row the
// store keeps a hash of the last imported value per field
// (attributes->'_import'->'h' for entities, import_state for autonomous
// systems). A field is only overwritten while its current value still has that
// hash. A field that was never imported is only filled while it is empty.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// NewStore returns a store on the pool.
func NewStore(pool *pgxpool.Pool, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{pool: pool, now: now}
}

// Entity is one infrastructure entity as a connector sees it.
type Entity struct {
	Kind string
	// Slug is optional. Empty: derived from the name. An existing row keeps
	// its slug for good.
	Slug          string
	Name          string
	ProviderID    *uuid.UUID
	ParentID      *uuid.UUID
	ASN           *int64
	Country       string
	Continent     string
	RegionName    string
	City          string
	Latitude      *float64
	Longitude     *float64
	GeoAccuracyKm *int64
	// KeepLocation leaves latitude, longitude and accuracy alone: the
	// position of this entity comes from somewhere else (FillEntityLocation).
	KeepLocation bool
	// AltSlugs are other slugs under which the same thing may already exist
	// (rows of the built-in catalog). Such a row is adopted, not duplicated.
	AltSlugs []string
	Website  string
	// ExternalIDs identify the row in its source, e.g. {"peeringdb_ix": 26}.
	ExternalIDs map[string]any
	Attributes  map[string]any
	Tags        []string
	SourceRef   string
	License     string
	Inactive    bool
}

// UpsertResult says what an upsert did.
type UpsertResult struct {
	ID      uuid.UUID
	Created bool
	Updated bool
	// Preserved lists fields that were left alone because their value no
	// longer equals the last import.
	Preserved []string
	// Changed lists fields whose value was replaced by this import.
	Changed []string
}

const importKey = "_import"

type entityRow struct {
	id                         uuid.UUID
	slug, name                 string
	providerID, parentID       *uuid.UUID
	asn                        *int64
	country, continent         *string
	regionName, city           string
	lat, lon                   *float64
	acc                        *int64
	website                    string
	externalIDs, attributesRaw []byte
	tags                       []string
	sourceID                   *string
	sourceRef, license         string
	active                     bool
}

const entityCols = `id, slug::text, name, provider_id, parent_id, asn, country::text, continent::text, region_name, city,
	latitude, longitude, geo_accuracy_km::bigint, website, external_ids, attributes, tags, source_id, source_ref, license, active`

func scanEntity(row pgx.Row) (*entityRow, error) {
	var r entityRow
	err := row.Scan(&r.id, &r.slug, &r.name, &r.providerID, &r.parentID, &r.asn, &r.country, &r.continent, &r.regionName, &r.city,
		&r.lat, &r.lon, &r.acc, &r.website, &r.externalIDs, &r.attributesRaw, &r.tags, &r.sourceID, &r.sourceRef, &r.license, &r.active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func canonUUID(u *uuid.UUID) string {
	if u == nil {
		return ""
	}
	return u.String()
}

func canonJSON(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// UpsertEntity inserts or updates one entity. The row is found by its external
// IDs first, then by the natural key (kind, slug).
func (s *Store) UpsertEntity(ctx context.Context, sourceID string, e Entity) (UpsertResult, error) {
	if e.Kind == "" || strings.TrimSpace(e.Name) == "" {
		return UpsertResult{}, fmt.Errorf("discovery: entity needs kind and name")
	}
	e.Country = NormalizeCountry(e.Country)
	if e.Latitude != nil && e.Longitude != nil && !validCoordinates(*e.Latitude, *e.Longitude) {
		e.Latitude, e.Longitude, e.GeoAccuracyKm = nil, nil, nil
	}
	if e.Latitude == nil || e.Longitude == nil {
		e.Latitude, e.Longitude, e.GeoAccuracyKm = nil, nil, nil
	}
	var res UpsertResult
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var ierr error
			res, ierr = s.upsertEntityTx(ctx, tx, sourceID, e)
			return ierr
		})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			continue // lost a race on (kind, slug): the second pass finds the row
		}
		break
	}
	if err != nil {
		return UpsertResult{}, fmt.Errorf("discovery: upsert %s %q: %w", e.Kind, e.Name, err)
	}
	return res, nil
}

func (s *Store) upsertEntityTx(ctx context.Context, tx pgx.Tx, sourceID string, e Entity) (UpsertResult, error) {
	var row *entityRow
	var err error
	for _, k := range sortedKeys(e.ExternalIDs) {
		probe, _ := json.Marshal(map[string]any{k: e.ExternalIDs[k]})
		row, err = scanEntity(tx.QueryRow(ctx, `SELECT `+entityCols+` FROM infrastructure_entities
			WHERE kind = $1 AND external_ids @> $2::jsonb ORDER BY created_at LIMIT 1 FOR UPDATE`, e.Kind, string(probe)))
		if err != nil {
			return UpsertResult{}, err
		}
		if row != nil {
			break
		}
	}
	base := explicitSlug(e.Slug)
	if base == "" {
		base = Slugify(e.Name)
	}
	if base == "" {
		base = e.Kind
	}
	slug := base
	for _, alt := range e.AltSlugs {
		if row != nil {
			break
		}
		cand, err := scanEntity(tx.QueryRow(ctx, `SELECT `+entityCols+` FROM infrastructure_entities
			WHERE kind = $1 AND slug = $2 FOR UPDATE`, e.Kind, alt))
		if err != nil {
			return UpsertResult{}, err
		}
		if cand != nil && !conflictingIDs(cand.externalIDs, e.ExternalIDs) {
			row = cand
		}
	}
	if row == nil {
		candidates := []string{base}
		if e.Country != "" {
			candidates = append(candidates, base+"-"+strings.ToLower(e.Country))
		}
		for _, k := range sortedKeys(e.ExternalIDs) {
			candidates = append(candidates, base+"-"+Slugify(fmt.Sprint(e.ExternalIDs[k])))
		}
		candidates = append(candidates, base+"-"+uuid.NewString()[:8])
		for _, c := range candidates {
			cand, err := scanEntity(tx.QueryRow(ctx, `SELECT `+entityCols+` FROM infrastructure_entities
				WHERE kind = $1 AND slug = $2 FOR UPDATE`, e.Kind, c))
			if err != nil {
				return UpsertResult{}, err
			}
			if cand == nil {
				slug = c
				break
			}
			if !conflictingIDs(cand.externalIDs, e.ExternalIDs) {
				row = cand // same natural key and no contradicting external id: the same thing
				break
			}
		}
	}
	if row == nil {
		return s.insertEntity(ctx, tx, sourceID, slug, e)
	}
	return s.mergeEntity(ctx, tx, sourceID, row, e)
}

// explicitSlug keeps a slug a connector chose as it is when it is already
// clean (an IDN TLD such as xn--p1ai keeps its double hyphen).
func explicitSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 80 || strings.HasPrefix(s, "-") || strings.HasSuffix(s, "-") {
		return Slugify(s)
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return Slugify(s)
		}
	}
	return s
}

// conflictingIDs reports whether a row carries a different value for one of
// the external ID keys of the import.
func conflictingIDs(rowIDs []byte, ids map[string]any) bool {
	var have map[string]any
	_ = json.Unmarshal(rowIDs, &have)
	for k, v := range ids {
		if old, ok := have[k]; ok && canonJSON(old) != canonJSON(v) {
			return true
		}
	}
	return false
}

type fieldOp struct {
	name      string
	cur, next string
	apply     func()
}

func (s *Store) entityOps(r *entityRow, e Entity, attrs map[string]any) []fieldOp {
	ops := []fieldOp{
		{"name", r.name, CleanText(e.Name, 200), func() { r.name = CleanText(e.Name, 200) }},
		{"provider_id", canonUUID(r.providerID), canonUUID(e.ProviderID), func() { r.providerID = e.ProviderID }},
		{"parent_id", canonUUID(r.parentID), canonUUID(e.ParentID), func() { r.parentID = e.ParentID }},
		{"asn", canonInt(r.asn), canonInt(e.ASN), func() { r.asn = e.ASN }},
		{"country", deref(r.country), e.Country, func() { r.country = strPtr(e.Country) }},
		{"continent", deref(r.continent), e.Continent, func() { r.continent = strPtr(e.Continent) }},
		{"region_name", r.regionName, e.RegionName, func() { r.regionName = e.RegionName }},
		{"city", r.city, e.City, func() { r.city = e.City }},
		{"website", r.website, e.Website, func() { r.website = e.Website }},
		{"tags", canonTags(r.tags), canonTags(e.Tags), func() { r.tags = append([]string{}, e.Tags...) }},
		{"active", fmt.Sprint(r.active), fmt.Sprint(!e.Inactive), func() { r.active = !e.Inactive }},
	}
	if !e.KeepLocation {
		ops = append(ops, fieldOp{"location", canonLocation(r.lat, r.lon, r.acc), canonLocation(e.Latitude, e.Longitude, e.GeoAccuracyKm),
			func() { r.lat, r.lon, r.acc = e.Latitude, e.Longitude, e.GeoAccuracyKm }})
	}
	for _, k := range sortedKeys(e.Attributes) {
		if k == importKey {
			continue
		}
		k, v := k, e.Attributes[k]
		ops = append(ops, fieldOp{"attr:" + k, canonJSON(attrs[k]), canonJSON(v), func() { attrs[k] = v }})
	}
	return ops
}

// emptyCanon reports whether a canonical value means "nothing there".
func emptyCanon(name, v string) bool {
	switch name {
	case "location":
		return v == ",,"
	case "active":
		return false
	}
	return v == "" || v == "null"
}

func (s *Store) insertEntity(ctx context.Context, tx pgx.Tx, sourceID, slug string, e Entity) (UpsertResult, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return UpsertResult{}, err
	}
	r := &entityRow{id: id, slug: slug, active: true, tags: []string{}}
	attrs := map[string]any{}
	hashes := map[string]string{}
	for _, op := range s.entityOps(r, e, attrs) {
		op.apply()
		hashes[op.name] = valueHash(op.next)
	}
	attrs[importKey] = map[string]any{"h": hashes, "at": s.now().UTC().Format(time.RFC3339), "source": sourceID}
	ext := e.ExternalIDs
	if ext == nil {
		ext = map[string]any{}
	}
	extJSON, _ := json.Marshal(ext)
	attrJSON, _ := json.Marshal(attrs)
	_, err = tx.Exec(ctx, `INSERT INTO infrastructure_entities
		(id, kind, slug, name, provider_id, parent_id, asn, country, continent, region_name, city, latitude, longitude,
		 geo_accuracy_km, website, external_ids, attributes, tags, source_id, source_ref, license, active, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16::jsonb,$17::jsonb,$18,$19,$20,$21,$22,$23,$23)`,
		r.id, e.Kind, slug, r.name, r.providerID, r.parentID, r.asn, r.country, r.continent, r.regionName, r.city, r.lat, r.lon,
		r.acc, r.website, string(extJSON), string(attrJSON), r.tags, sourceID, e.SourceRef, e.License, r.active, s.now().UTC())
	if err != nil {
		return UpsertResult{}, err
	}
	return UpsertResult{ID: id, Created: true}, nil
}

func (s *Store) mergeEntity(ctx context.Context, tx pgx.Tx, sourceID string, r *entityRow, e Entity) (UpsertResult, error) {
	res := UpsertResult{ID: r.id}
	attrs := map[string]any{}
	_ = json.Unmarshal(r.attributesRaw, &attrs)
	hashes := map[string]string{}
	if imp, ok := attrs[importKey].(map[string]any); ok {
		if h, ok := imp["h"].(map[string]any); ok {
			for k, v := range h {
				if sv, ok := v.(string); ok {
					hashes[k] = sv
				}
			}
		}
	}
	dirty := false
	for _, op := range s.entityOps(r, e, attrs) {
		last, imported := hashes[op.name]
		nextHash := valueHash(op.next)
		switch {
		case op.cur == op.next:
			if last != nextHash {
				hashes[op.name] = nextHash
				dirty = true
			}
		case imported && valueHash(op.cur) == last, !imported && emptyCanon(op.name, op.cur):
			op.apply()
			hashes[op.name] = nextHash
			res.Changed = append(res.Changed, op.name)
			dirty = true
		default:
			res.Preserved = append(res.Preserved, op.name)
		}
	}
	ext := map[string]any{}
	_ = json.Unmarshal(r.externalIDs, &ext)
	for k, v := range e.ExternalIDs {
		if canonJSON(ext[k]) != canonJSON(v) {
			ext[k] = v
			dirty = true
		}
	}
	// Provenance stays with the source that created the row.
	owned := r.sourceID == nil || *r.sourceID == sourceID
	if owned && (r.sourceRef != e.SourceRef || r.license != e.License || r.sourceID == nil) {
		r.sourceRef, r.license = e.SourceRef, e.License
		r.sourceID = &sourceID
		dirty = true
	}
	if !dirty {
		return res, nil
	}
	attrs[importKey] = map[string]any{"h": hashes, "at": s.now().UTC().Format(time.RFC3339), "source": sourceID}
	extJSON, _ := json.Marshal(ext)
	attrJSON, _ := json.Marshal(attrs)
	if r.tags == nil {
		r.tags = []string{}
	}
	_, err := tx.Exec(ctx, `UPDATE infrastructure_entities SET name=$2, provider_id=$3, parent_id=$4, asn=$5, country=$6,
		continent=$7, region_name=$8, city=$9, latitude=$10, longitude=$11, geo_accuracy_km=$12, website=$13,
		external_ids=$14::jsonb, attributes=$15::jsonb, tags=$16, source_id=$17, source_ref=$18, license=$19, active=$20,
		updated_at=$21 WHERE id=$1`,
		r.id, r.name, r.providerID, r.parentID, r.asn, r.country, r.continent, r.regionName, r.city, r.lat, r.lon, r.acc,
		r.website, string(extJSON), string(attrJSON), r.tags, r.sourceID, r.sourceRef, r.license, r.active, s.now().UTC())
	if err != nil {
		return UpsertResult{}, err
	}
	res.Updated = true
	return res, nil
}

func canonLocation(lat, lon *float64, acc *int64) string {
	return canonFloat(lat) + "," + canonFloat(lon) + "," + canonInt(acc)
}

// FillEntityLocation gives an entity a position if it has none. It records the
// import hash and where the position came from (attributes.location_source).
// An entity that already has coordinates, imported or edited, is left alone.
func (s *Store) FillEntityLocation(ctx context.Context, sourceID string, id uuid.UUID, lat, lon float64, accuracyKm int64, origin string) (bool, error) {
	if !validCoordinates(lat, lon) {
		return false, nil
	}
	changed := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var raw []byte
		var curLat *float64
		err := tx.QueryRow(ctx, `SELECT latitude, attributes FROM infrastructure_entities WHERE id = $1 FOR UPDATE`, id).Scan(&curLat, &raw)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && curLat != nil) {
			return nil
		}
		if err != nil {
			return err
		}
		attrs := map[string]any{}
		_ = json.Unmarshal(raw, &attrs)
		imp, _ := attrs[importKey].(map[string]any)
		if imp == nil {
			imp = map[string]any{"source": sourceID}
		}
		h, _ := imp["h"].(map[string]any)
		if h == nil {
			h = map[string]any{}
		}
		h["location"] = valueHash(canonLocation(&lat, &lon, &accuracyKm))
		h["attr:location_source"] = valueHash(canonJSON(origin))
		imp["h"], imp["at"] = h, s.now().UTC().Format(time.RFC3339)
		attrs[importKey], attrs["location_source"] = imp, origin
		b, _ := json.Marshal(attrs)
		_, err = tx.Exec(ctx, `UPDATE infrastructure_entities SET latitude=$2, longitude=$3, geo_accuracy_km=$4,
			attributes=$5::jsonb, updated_at=$6 WHERE id=$1`, id, lat, lon, accuracyKm, string(b), s.now().UTC())
		changed = err == nil
		return err
	})
	if err != nil {
		return false, fmt.Errorf("discovery: fill location: %w", err)
	}
	return changed, nil
}

// EntityRef is a lightweight view of an entity for joins inside a connector.
type EntityRef struct {
	ID        uuid.UUID
	Latitude  *float64
	Longitude *float64
	City      string
	Country   string
}

// FindEntity looks an entity up by one external ID.
func (s *Store) FindEntity(ctx context.Context, kind, key string, value any) (*EntityRef, error) {
	probe, _ := json.Marshal(map[string]any{key: value})
	var r EntityRef
	var country *string
	err := s.pool.QueryRow(ctx, `SELECT id, latitude, longitude, city, country::text FROM infrastructure_entities
		WHERE kind = $1 AND external_ids @> $2::jsonb ORDER BY created_at LIMIT 1`, kind, string(probe)).
		Scan(&r.ID, &r.Latitude, &r.Longitude, &r.City, &country)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("discovery: find %s by %s: %w", kind, key, err)
	}
	r.Country = deref(country)
	return &r, nil
}

// ---------------------------------------------------------------------------
// Autonomous systems
// ---------------------------------------------------------------------------

// ASRow carries the values of one autonomous system. Only the columns named in
// the fields argument of UpsertASNs are written.
type ASRow struct {
	ASN               int64
	Name              string
	OrgName           string
	Country           string
	RIR               string
	Website           string
	PeeringDBID       string // decimal or ""
	PeeringDBInfoType string
	PrefixesV4        string // decimal or ""
	PrefixesV6        string // decimal or ""
}

var asColumns = map[string]struct {
	cast string
	get  func(*ASRow) string
}{
	"name":                {"%s", func(r *ASRow) string { return r.Name }},
	"org_name":            {"%s", func(r *ASRow) string { return r.OrgName }},
	"country":             {"NULLIF(%s,'')::char(2)", func(r *ASRow) string { return NormalizeCountry(r.Country) }},
	"rir":                 {"%s", func(r *ASRow) string { return r.RIR }},
	"website":             {"%s", func(r *ASRow) string { return r.Website }},
	"peeringdb_id":        {"NULLIF(%s,'')::integer", func(r *ASRow) string { return r.PeeringDBID }},
	"peeringdb_info_type": {"%s", func(r *ASRow) string { return r.PeeringDBInfoType }},
	"prefixes_v4":         {"NULLIF(%s,'')::integer", func(r *ASRow) string { return r.PrefixesV4 }},
	"prefixes_v6":         {"NULLIF(%s,'')::integer", func(r *ASRow) string { return r.PrefixesV6 }},
}

const sqlHash = "left(encode(sha256(convert_to(coalesce(%s,''),'UTF8')),'hex'),16)"

// UpsertASNs writes the named columns of many autonomous systems in one
// statement. A column is only overwritten while it still holds the last
// imported value (import_state), or while it is empty and was never imported.
func (s *Store) UpsertASNs(ctx context.Context, sourceID string, fields []string, rows []ASRow) (created, updated int, err error) {
	if len(rows) == 0 || len(fields) == 0 {
		return 0, 0, nil
	}
	asns := make([]int64, len(rows))
	for i := range rows {
		asns[i] = rows[i].ASN
	}
	args := []any{asns, sourceID}
	var tcols, insCols, insVals, hashPairs, sets, statePairs, changed []string
	for _, f := range fields {
		col, ok := asColumns[f]
		if !ok {
			return 0, 0, fmt.Errorf("discovery: unknown autonomous system column %q", f)
		}
		vals := make([]string, len(rows))
		for i := range rows {
			vals[i] = CleanText(col.get(&rows[i]), 300)
		}
		args = append(args, vals)
		t := "t." + f
		editable := fmt.Sprintf("(CASE WHEN a.import_state ? '%[1]s' THEN a.import_state->>'%[1]s' = "+sqlHash+
			" ELSE coalesce(a.%[1]s::text,'') = '' END)", f, "a."+f+"::text")
		tcols = append(tcols, fmt.Sprintf("$%d::text[]", len(args)))
		insCols = append(insCols, f)
		insVals = append(insVals, fmt.Sprintf(col.cast, t))
		hashPairs = append(hashPairs, fmt.Sprintf("'%s', "+sqlHash, f, t))
		sets = append(sets, fmt.Sprintf("%[1]s = CASE WHEN %[2]s THEN EXCLUDED.%[1]s ELSE a.%[1]s END", f, editable))
		statePairs = append(statePairs, fmt.Sprintf("'%[1]s', CASE WHEN %[2]s THEN "+sqlHash+" END", f, editable, "EXCLUDED."+f+"::text"))
		changed = append(changed, fmt.Sprintf("(%[2]s AND coalesce(a.%[1]s::text,'') IS DISTINCT FROM coalesce(EXCLUDED.%[1]s::text,''))", f, editable))
	}
	q := fmt.Sprintf(`INSERT INTO autonomous_systems AS a (asn, %s, source, import_state)
		SELECT t.asn, %s, $2, jsonb_build_object(%s)
		FROM unnest($1::bigint[], %s) AS t(asn, %s)
		ON CONFLICT (asn) DO UPDATE SET %s,
			import_state = a.import_state || jsonb_strip_nulls(jsonb_build_object(%s)),
			updated_at = now()
		WHERE %s
		RETURNING (xmax = 0)`,
		strings.Join(insCols, ", "), strings.Join(insVals, ", "), strings.Join(hashPairs, ", "),
		strings.Join(tcols, ", "), strings.Join(insCols, ", "),
		strings.Join(sets, ", "), strings.Join(statePairs, ", "), strings.Join(changed, " OR "))
	rs, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return 0, 0, fmt.Errorf("discovery: upsert autonomous systems: %w", err)
	}
	defer rs.Close()
	for rs.Next() {
		var inserted bool
		if err := rs.Scan(&inserted); err != nil {
			return created, updated, err
		}
		if inserted {
			created++
		} else {
			updated++
		}
	}
	if err := rs.Err(); err != nil {
		return created, updated, fmt.Errorf("discovery: upsert autonomous systems: %w", err)
	}
	return created, updated, nil
}

// ASNsInUse lists the AS numbers that nodes or targets are in.
func (s *Store) ASNsInUse(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT asn FROM nodes WHERE asn IS NOT NULL AND asn > 0
		UNION SELECT asn FROM targets WHERE asn IS NOT NULL AND asn > 0 ORDER BY asn`)
	if err != nil {
		return nil, fmt.Errorf("discovery: autonomous systems in use: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var a int64
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// FillASNames sets the name of autonomous systems that have none. It never
// replaces a name. The import hash is recorded, so a source that owns the name
// column (PeeringDB) can still replace the filled value later.
func (s *Store) FillASNames(ctx context.Context, asns []int64, names []string) (int, error) {
	if len(asns) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE autonomous_systems a SET name = t.name, updated_at = now(),
			import_state = a.import_state || jsonb_build_object('name', `+fmt.Sprintf(sqlHash, "t.name")+`)
		FROM unnest($1::bigint[], $2::text[]) AS t(asn, name)
		WHERE a.asn = t.asn AND a.name = '' AND t.name <> ''`, asns, names)
	if err != nil {
		return 0, fmt.Errorf("discovery: fill autonomous system names: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// DeactivateMissing marks the active entities of one source and kind inactive
// whose external ID is not in seen (the source no longer lists them). It
// returns their slugs.
func (s *Store) DeactivateMissing(ctx context.Context, sourceID, kind, key string, seen []string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `UPDATE infrastructure_entities SET active = false, updated_at = $5,
			attributes = jsonb_set(attributes, '{_import,h,active}', to_jsonb(`+fmt.Sprintf(sqlHash, "'false'")+`), true)
		WHERE kind = $1 AND source_id = $2 AND active AND external_ids ? $3 AND attributes ? '_import'
		  AND NOT (external_ids->>$3 = ANY($4))
		RETURNING slug::text`, kind, sourceID, key, seen, s.now().UTC())
	if err != nil {
		return nil, fmt.Errorf("discovery: deactivate missing %s: %w", kind, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		out = append(out, slug)
	}
	sort.Strings(out)
	return out, rows.Err()
}

// SetNetworkTypes applies PeeringDB classifications. A manual classification
// is never touched, and a known heuristic type is not replaced by UNK.
func (s *Store) SetNetworkTypes(ctx context.Context, asns []int64, types []string) (int, error) {
	if len(asns) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE autonomous_systems a SET network_type = t.nt, network_type_source = 'peeringdb', updated_at = now()
		FROM unnest($1::bigint[], $2::text[]) AS t(asn, nt)
		WHERE a.asn = t.asn AND a.network_type_source <> 'manual'
		  AND NOT (t.nt = 'UNK' AND a.network_type <> 'UNK' AND a.network_type_source <> 'peeringdb')
		  AND (a.network_type, a.network_type_source) IS DISTINCT FROM (t.nt, 'peeringdb')`, asns, types)
	if err != nil {
		return 0, fmt.Errorf("discovery: set network types: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// ---------------------------------------------------------------------------
// Providers and target proposals
// ---------------------------------------------------------------------------

// EnsureProvider returns the provider with one of the slugs and creates it
// under the first slug when none exists. An existing provider is not changed.
func (s *Store) EnsureProvider(ctx context.Context, sourceID string, slugs []string, name, kind, website string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT id FROM providers WHERE slug::text = ANY($1) ORDER BY created_at LIMIT 1`, slugs).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("discovery: find provider: %w", err)
	}
	nid, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	err = s.pool.QueryRow(ctx, `INSERT INTO providers (id, slug, name, kind, website, source) VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (slug) DO UPDATE SET slug = providers.slug RETURNING id`, nid, slugs[0], name, kind, website, sourceID).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("discovery: create provider %s: %w", slugs[0], err)
	}
	return id, nil
}

// TargetProposal is a measurable endpoint a connector suggests. It is never
// more than a suggestion: ProposeTarget always writes status pending_review.
type TargetProposal struct {
	Slug       string
	Name       string
	Category   string
	Host       string // taken literally from the source, never resolved
	EntityID   *uuid.UUID
	ProviderID *uuid.UUID
	ASN        *int64
	Country    string
	City       string
	RegionName string
	Latitude   *float64
	Longitude  *float64
	AccuracyKm *int64
	Scope      string
	Anycast    bool
	Protocols  []string
	Ports      []int32
	// ApprovalBasis is the suggested basis: public_service or operator_documented.
	ApprovalBasis string
	// ApprovalNote explains why the endpoint is believed to be meant for
	// public measurement. Required.
	ApprovalNote string
	SourceRef    string
	SourceURL    string // required
	License      string
	Tags         []string
}

// ProposeTarget inserts a pending_review target unless a target with the same
// slug or host exists or the host is on the blocklist. It never updates an
// existing target: a reviewed row belongs to the reviewer.
func (s *Store) ProposeTarget(ctx context.Context, sourceID string, p TargetProposal) (bool, error) {
	host := NormalizeHost(p.Host)
	if host == "" {
		return false, fmt.Errorf("discovery: proposal %q: host %q is not a host name or address", p.Slug, p.Host)
	}
	if strings.TrimSpace(p.ApprovalNote) == "" || strings.TrimSpace(p.SourceURL) == "" {
		return false, fmt.Errorf("discovery: proposal %q needs an approval note and a source url", p.Slug)
	}
	switch p.ApprovalBasis {
	case "public_service", "operator_documented":
	default:
		return false, fmt.Errorf("discovery: proposal %q: approval basis %q cannot be suggested by a connector", p.Slug, p.ApprovalBasis)
	}
	slug := Slugify(p.Slug)
	if slug == "" {
		slug = Slugify(host)
	}
	if p.Scope == "" {
		p.Scope = "regional"
	}
	id, err := uuid.NewV7()
	if err != nil {
		return false, err
	}
	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO targets
			(id, slug, name, category, entity_id, provider_id, host, asn, country, region_name, city, latitude, longitude,
			 geo_accuracy_km, scope, anycast, protocols, ports, status, approval_basis, approval_note, source_id, source_ref,
			 source_url, license, tags)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,'pending_review',$19,$20,$21,$22,$23,$24,$25
			WHERE NOT EXISTS (SELECT 1 FROM targets WHERE slug = $2 OR lower(host) = $7)
			  AND NOT EXISTS (SELECT 1 FROM target_blocklist b WHERE (b.expires_at IS NULL OR b.expires_at > now()) AND (
			        (b.kind = 'hostname' AND lower(b.value) = $7)
			     OR (b.kind = 'domain_suffix' AND ($7 = ltrim(lower(b.value), '.') OR $7 LIKE '%.' || ltrim(lower(b.value), '.')))))
			ON CONFLICT DO NOTHING`,
			id, slug, CleanText(p.Name, 200), p.Category, p.EntityID, p.ProviderID, host, p.ASN, strPtr(NormalizeCountry(p.Country)),
			p.RegionName, p.City, p.Latitude, p.Longitude, p.AccuracyKm, p.Scope, p.Anycast, nonNil(p.Protocols), nonNilInts(p.Ports),
			p.ApprovalBasis, p.ApprovalNote, sourceID, p.SourceRef, p.SourceURL, p.License, nonNil(p.Tags))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		created = true
		rid, err := uuid.NewV7()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO target_reviews (id, target_id, action, note, changes) VALUES ($1,$2,'submitted',$3,$4::jsonb)`,
			rid, id, "Proposed by discovery source "+sourceID+". "+p.ApprovalNote, canonJSON(map[string]any{"source_id": sourceID, "source_url": p.SourceURL}))
		return err
	})
	if err != nil {
		return false, fmt.Errorf("discovery: propose target %s: %w", slug, err)
	}
	return created, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilInts(s []int32) []int32 {
	if s == nil {
		return []int32{}
	}
	return s
}

// ---------------------------------------------------------------------------
// Connector state
// ---------------------------------------------------------------------------

// State is the small persistent state of one source (cursors, last seen
// versions). It lives in system_settings under discovery.state.<source>.
type State struct {
	pool *pgxpool.Pool
	key  string
}

// NewState returns the state of a source.
func NewState(pool *pgxpool.Pool, sourceID string) *State {
	return &State{pool: pool, key: "discovery.state." + sourceID}
}

// Get reads one key into v. It reports whether the key exists.
func (st *State) Get(ctx context.Context, key string, v any) (bool, error) {
	var raw []byte
	err := st.pool.QueryRow(ctx, `SELECT value -> $2 FROM system_settings WHERE key = $1`, st.key, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (raw == nil || string(raw) == "null")) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("discovery: read state %s: %w", st.key, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("discovery: decode state %s.%s: %w", st.key, key, err)
	}
	return true, nil
}

// Set writes one key.
func (st *State) Set(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(map[string]any{key: v})
	if err != nil {
		return err
	}
	_, err = st.pool.Exec(ctx, `INSERT INTO system_settings (key, value) VALUES ($1, $2::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = system_settings.value || EXCLUDED.value, updated_at = now()`, st.key, string(b))
	if err != nil {
		return fmt.Errorf("discovery: write state %s: %w", st.key, err)
	}
	return nil
}
