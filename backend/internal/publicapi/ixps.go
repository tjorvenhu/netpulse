package publicapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// RegistryEntity is an entry of the infrastructure registry (an IXP) with
// what the platform observes of it: the statistics of the public targets
// that belong to it. GET /ixps and GET /ixps/{slug}.
type RegistryEntity struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Slug      string   `json:"slug"`
	Name      string   `json:"name"`
	Provider  *string  `json:"provider"`
	ASN       *int64   `json:"asn"`
	Country   *string  `json:"country"`
	Continent *string  `json:"continent"`
	City      string   `json:"city"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
	Website   string   `json:"website"`
	// State is the worst state among the observations, unknown without any.
	State        string                 `json:"state"`
	Source       *contract.SourceRef    `json:"source"`
	Observations []contract.TargetStats `json:"observations"`

	uuid uuid.UUID
}

var stateRank = map[string]int{contract.StateUnknown: 0, contract.StateInsufficient: 1, contract.StateOperational: 2,
	contract.StateDegraded: 3, contract.StateOutage: 4}

func worstState(a, b string) string {
	if stateRank[b] > stateRank[a] {
		return b
	}
	return a
}

func round3(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r := math.Round(*v*1000) / 1000
	return &r
}

const entityColumns = `e.id, e.kind, e.slug::text, e.name, p.name, e.asn, e.country::text, e.continent::text, e.city, e.latitude, e.longitude,
	e.website, s.id, s.name, s.license, s.url`

func scanEntity(row pgx.CollectableRow) (RegistryEntity, error) { return scanEntityRow(row) }

func scanEntityRow(row pgx.Row, extra ...any) (RegistryEntity, error) {
	var e RegistryEntity
	var sid, sname, slicense, surl *string
	err := row.Scan(append([]any{&e.uuid, &e.Kind, &e.Slug, &e.Name, &e.Provider, &e.ASN, &e.Country, &e.Continent, &e.City, &e.Lat, &e.Lon, &e.Website,
		&sid, &sname, &slicense, &surl}, extra...)...)
	e.ID, e.Lat, e.Lon, e.State = e.uuid.String(), round3(e.Lat), round3(e.Lon), contract.StateUnknown
	if sid != nil {
		e.Source = &contract.SourceRef{ID: *sid, Name: deref(sname), License: deref(slicense), URL: deref(surl)}
	}
	return e, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *API) loadEntities(ctx context.Context, where, order string, limit int, args ...any) ([]RegistryEntity, error) {
	rows, err := a.d.Pool.Query(ctx, `SELECT `+entityColumns+` FROM infrastructure_entities e
		LEFT JOIN providers p ON p.id = e.provider_id LEFT JOIN external_sources s ON s.id = e.source_id
		WHERE e.active AND `+where+` ORDER BY `+order+fmt.Sprintf(` LIMIT %d`, limit), args...)
	if err != nil {
		return nil, fmt.Errorf("publicapi: load entities: %w", err)
	}
	return pgx.CollectRows(rows, scanEntity)
}

// ixpSorts is the whitelist of ?sort= on GET /ixps. The state comes from
// ClickHouse after paging and cannot be sorted on.
var ixpSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":     {Expr: "e.name", Kind: httpx.KeyText},
		"country":  {Expr: "e.country::text", Kind: httpx.KeyText, Nullable: true},
		"city":     {Expr: "e.city", Kind: httpx.KeyText},
		"asn":      {Expr: "e.asn", Kind: httpx.KeyInt, Nullable: true},
		"provider": {Expr: "p.name", Kind: httpx.KeyText, Nullable: true},
	},
	Default: "name",
	ID:      "e.id",
	IDKind:  httpx.KeyUUID,
}

var ixpListParams = []string{"sort", "limit", "cursor"}

func (a *API) loadEntitiesKeyed(ctx context.Context, where string, k httpx.Keyset, limit int, args ...any) ([]RegistryEntity, []any, error) {
	rows, err := a.d.Pool.Query(ctx, `SELECT `+entityColumns+`, `+k.Expr()+` FROM infrastructure_entities e
		LEFT JOIN providers p ON p.id = e.provider_id LEFT JOIN external_sources s ON s.id = e.source_id
		WHERE e.active AND `+where+` ORDER BY `+k.OrderBy()+fmt.Sprintf(` LIMIT %d`, limit), args...)
	if err != nil {
		return nil, nil, fmt.Errorf("publicapi: load entities: %w", err)
	}
	defer rows.Close()
	var out []RegistryEntity
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		e, err := scanEntityRow(rows, key)
		if err != nil {
			return nil, nil, fmt.Errorf("publicapi: load entities: %w", err)
		}
		out, keys = append(out, e), append(keys, key)
	}
	return out, keys, rows.Err()
}

// observe attaches the statistics of the public targets of each entity.
func (a *API) observe(ctx context.Context, list []RegistryEntity) (httpx.Result, error) {
	now := a.now()
	ids := make([]uuid.UUID, len(list))
	at := map[uuid.UUID]int{}
	for i, e := range list {
		ids[i], at[e.uuid] = e.uuid, i
	}
	targets, err := a.loadTargets(ctx, "t.entity_id = ANY($1)", "t.name, t.id", 2000, ids)
	if err != nil {
		return httpx.Result{}, err
	}
	stats, total, err := a.targetStats(ctx, now, targets, nil)
	if err != nil {
		return httpx.Result{}, err
	}
	for i, t := range targets {
		e := &list[at[*t.EntityID]]
		e.Observations = append(e.Observations, stats[i])
		e.State = worstState(e.State, stats[i].State)
	}
	m, err := a.aggMeta(ctx, now, total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	seen := map[string]bool{}
	for _, e := range list {
		if e.Source != nil && !seen[e.Source.ID] {
			seen[e.Source.ID] = true
			m.Sources = append(m.Sources, *e.Source)
		}
	}
	return httpx.Result{Meta: m}, nil
}

func (a *API) ixpList(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	k := q.Keyset(ixpSorts)
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	c := &conds{}
	c.add("e.kind = 'ixp'")
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return httpx.Result{}, err
		}
	}
	list, keys, err := a.loadEntitiesKeyed(ctx, strings.Join(c.parts, " AND "), k, limit+1, c.args...)
	if err != nil {
		return httpx.Result{}, err
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		next = k.Cursor(keys[limit-1], list[limit-1].uuid)
	}
	res, err := a.observe(ctx, list)
	if err != nil {
		return httpx.Result{}, err
	}
	page := httpx.NextPage(limit, next, nil)
	res.Data, res.Page = list, &page
	return res, nil
}

func (a *API) ixpDetail(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	slug := strings.TrimSpace(r.PathValue("slug"))
	if slug == "" || len(slug) > 200 {
		return httpx.Result{}, httpx.NotFound("IXP")
	}
	list, err := a.loadEntities(ctx, "e.kind = 'ixp' AND e.slug::text = lower($1)", "e.id", 1, slug)
	if err != nil {
		return httpx.Result{}, err
	}
	if len(list) == 0 {
		return httpx.Result{}, httpx.NotFound("IXP")
	}
	res, err := a.observe(ctx, list)
	if err != nil {
		return httpx.Result{}, err
	}
	res.Data = list[0]
	return res, nil
}
