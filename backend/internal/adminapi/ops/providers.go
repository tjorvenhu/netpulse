package ops

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagRegistry = "Registry"

// Provider is an operator of infrastructure (ISP, cloud, CDN, DNS).
type Provider struct {
	ID            string        `json:"id"`
	Slug          string        `json:"slug"`
	Name          string        `json:"name"`
	Kind          string        `json:"kind"`
	Website       string        `json:"website"`
	StatusPageURL string        `json:"status_page_url"`
	StatusAPIURL  string        `json:"status_api_url"`
	StatusAPIKind string        `json:"status_api_kind"`
	Country       *string       `json:"country"`
	Source        string        `json:"source"`
	CreatedAt     contract.Time `json:"created_at"`
	UpdatedAt     contract.Time `json:"updated_at"`
	// Targets counts the targets of the provider.
	Targets int `json:"targets"`
}

// ProviderInput is the body of POST /providers and PATCH /providers/{id}.
type ProviderInput struct {
	Slug          string  `json:"slug,omitempty"`
	Name          string  `json:"name"`
	Kind          string  `json:"kind,omitempty"`
	Website       string  `json:"website,omitempty"`
	StatusPageURL string  `json:"status_page_url,omitempty"`
	StatusAPIURL  string  `json:"status_api_url,omitempty"`
	StatusAPIKind string  `json:"status_api_kind,omitempty"`
	Country       *string `json:"country,omitempty"`
}

// Entity is one row of the infrastructure registry: something that exists on
// the Internet. It is not measurable by itself; targets refer to it.
type Entity struct {
	ID          string           `json:"id"`
	Kind        string           `json:"kind"`
	Slug        string           `json:"slug"`
	Name        string           `json:"name"`
	Provider    *contract.IDName `json:"provider"`
	ParentID    *string          `json:"parent_id"`
	ASN         *int64           `json:"asn"`
	Country     *string          `json:"country"`
	Continent   *string          `json:"continent"`
	RegionName  string           `json:"region_name"`
	City        string           `json:"city"`
	Latitude    *float64         `json:"latitude"`
	Longitude   *float64         `json:"longitude"`
	Website     string           `json:"website"`
	ExternalIDs contract.Object  `json:"external_ids"`
	Attributes  contract.Object  `json:"attributes"`
	Tags        []string         `json:"tags"`
	SourceID    *string          `json:"source_id"`
	SourceRef   string           `json:"source_ref"`
	License     string           `json:"license"`
	Active      bool             `json:"active"`
	CreatedAt   contract.Time    `json:"created_at"`
	UpdatedAt   contract.Time    `json:"updated_at"`
	// Targets counts the targets that refer to the entity.
	Targets int `json:"targets"`
}

// statusAPIKinds are the formats of internal/discovery (discovery.StatusAPIKinds).
var statusAPIKinds = []string{"", "statuspage_io", "incident_io", "instatus", "betterstack", "status_io", "google_cloud", "aws_health_rss", "azure_rss", "rss", "atom", "cachet", "cachet_v3", "custom"}

func (a *API) mountProviders(rt *httpx.Router) {
	route(rt, "GET", "/providers", auth.PermTargetsRead, a.listProviders, httpx.Doc{Summary: "List providers", Tag: tagRegistry,
		Query: []string{"q", "kind", "country", "sort", "limit", "cursor"}, Sort: providerSorts.Values(), SortDefault: providerSorts.Default, Response: []Provider{}})
	route(rt, "POST", "/providers", auth.PermTargetsWrite, a.createProvider, httpx.Doc{Summary: "Create a provider", Tag: tagRegistry,
		Body: ProviderInput{}, Response: Provider{}, Status: 201})
	route(rt, "GET", "/providers/{id}", auth.PermTargetsRead, a.getProvider, httpx.Doc{Summary: "One provider", Tag: tagRegistry, Response: Provider{}})
	route(rt, "PATCH", "/providers/{id}", auth.PermTargetsWrite, a.updateProvider, httpx.Doc{Summary: "Change a provider", Tag: tagRegistry,
		Body: ProviderInput{}, Response: Provider{}})
	route(rt, "DELETE", "/providers/{id}", auth.PermTargetsWrite, a.deleteProvider, httpx.Doc{Summary: "Delete a provider that no target refers to", Tag: tagRegistry, Status: 204})
	route(rt, "GET", "/entities", auth.PermTargetsRead, a.listEntities, httpx.Doc{Summary: "Infrastructure registry: resolvers, regions, exchanges, facilities", Tag: tagRegistry,
		Query: []string{"q", "kind", "country", "provider", "source", "active", "sort", "limit", "cursor"}, Sort: entitySorts.Values(), SortDefault: entitySorts.Default, Response: []Entity{}})
}

const (
	providerCols = `SELECT p.id, p.slug::text, p.name, p.kind, p.website, p.status_page_url, p.status_api_url, p.status_api_kind, p.country::text,
	p.source, p.created_at, p.updated_at, (SELECT count(*) FROM targets t WHERE t.provider_id = p.id)`
	providerFrom   = ` FROM providers p`
	providerSelect = providerCols + providerFrom
)

var providerSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"slug":       {Expr: "p.slug::text", Kind: httpx.KeyText},
		"name":       {Expr: "p.name", Kind: httpx.KeyText},
		"kind":       {Expr: "p.kind", Kind: httpx.KeyText},
		"country":    {Expr: "p.country::text", Kind: httpx.KeyText, Nullable: true},
		"source":     {Expr: "p.source", Kind: httpx.KeyText},
		"created_at": {Expr: "p.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "p.updated_at", Kind: httpx.KeyTime},
		"targets":    {Expr: "(SELECT count(*) FROM targets t WHERE t.provider_id = p.id)", Kind: httpx.KeyInt},
	},
	Default: "slug", ID: "p.id", IDKind: httpx.KeyUUID,
}

const (
	entityCols = `SELECT e.id, e.kind, e.slug::text, e.name, e.provider_id, p.name, e.parent_id, e.asn, e.country::text, e.continent::text,
			e.region_name, e.city, e.latitude, e.longitude, e.website, e.external_ids, e.attributes, e.tags, e.source_id, e.source_ref, e.license,
			e.active, e.created_at, e.updated_at, (SELECT count(*) FROM targets t WHERE t.entity_id = e.id)`
	entityFrom = `
		FROM infrastructure_entities e LEFT JOIN providers p ON p.id = e.provider_id`
)

var entitySorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":       {Expr: "e.name", Kind: httpx.KeyText},
		"slug":       {Expr: "e.slug::text", Kind: httpx.KeyText},
		"kind":       {Expr: "e.kind", Kind: httpx.KeyText},
		"country":    {Expr: "e.country::text", Kind: httpx.KeyText, Nullable: true},
		"asn":        {Expr: "e.asn", Kind: httpx.KeyInt, Nullable: true},
		"provider":   {Expr: "p.name", Kind: httpx.KeyText, Nullable: true},
		"source":     {Expr: "e.source_id", Kind: httpx.KeyText, Nullable: true},
		"active":     {Expr: "e.active", Kind: httpx.KeyBool},
		"created_at": {Expr: "e.created_at", Kind: httpx.KeyTime},
		"updated_at": {Expr: "e.updated_at", Kind: httpx.KeyTime},
		"targets":    {Expr: "(SELECT count(*) FROM targets t WHERE t.entity_id = e.id)", Kind: httpx.KeyInt},
	},
	Default: "name", ID: "e.id", IDKind: httpx.KeyUUID,
}

func scanProvider(row pgx.Row, extra ...any) (Provider, error) {
	var p Provider
	var id uuid.UUID
	err := row.Scan(append([]any{&id, &p.Slug, &p.Name, &p.Kind, &p.Website, &p.StatusPageURL, &p.StatusAPIURL, &p.StatusAPIKind, &p.Country,
		&p.Source, &p.CreatedAt, &p.UpdatedAt, &p.Targets}, extra...)...)
	p.ID = id.String()
	return p, err
}

func loadProvider(ctx context.Context, q auth.Querier, id uuid.UUID) (Provider, error) {
	p, err := scanProvider(q.QueryRow(ctx, providerSelect+` WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.NotFound("Provider")
	}
	return p, err
}

func (a *API) listProviders(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if term := q.String("q"); term != "" {
		p := like(term)
		c.add(`(p.name ILIKE ? ESCAPE '\' OR p.slug::text ILIKE ? ESCAPE '\')`, p, p)
	}
	if v := q.Enums("kind", providerKinds...); len(v) > 0 {
		c.add("p.kind = ANY(?)", v)
	}
	if v := q.Countries("country"); len(v) > 0 {
		c.add("p.country = ANY(?)", v)
	}
	k := q.Keyset(providerSorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, providerCols, providerFrom, c, k, cursor, limit, func(row pgx.Row, key any) (Provider, uuid.UUID, error) {
		p, err := scanProvider(row, key)
		return p, idOf(p.ID), err
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getProvider(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Provider")
	if err != nil {
		return err
	}
	p, err := loadProvider(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, p, a.d.Meta())
}

func checkProvider(in *ProviderInput) error {
	var p problems
	p.text("name", &in.Name, 1, 120)
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if in.Slug == "" {
		in.Slug = slugify(in.Name)
	}
	if !slugRe.MatchString(in.Slug) {
		p.add("slug", "must have 2 to 63 lower-case letters, digits or hyphens and start with a letter or digit")
	}
	p.oneOf("kind", in.Kind, providerKinds)
	if !contains(statusAPIKinds, in.StatusAPIKind) {
		p.add("status_api_kind", "must be empty or one of: "+strings.Join(statusAPIKinds[1:], ", "))
	}
	for _, u := range []struct {
		field string
		v     *string
	}{{"website", &in.Website}, {"status_page_url", &in.StatusPageURL}, {"status_api_url", &in.StatusAPIURL}} {
		*u.v = strings.TrimSpace(*u.v)
		if msg := urlProblem(*u.v); msg != "" {
			p.add(u.field, msg)
		}
	}
	if (in.StatusAPIURL == "") != (in.StatusAPIKind == "") {
		p.add("status_api_kind", "status_api_url and status_api_kind are set together")
	}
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
	return p.err("The provider is not valid.")
}

func (a *API) createProvider(w http.ResponseWriter, r *http.Request) error {
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	in := ProviderInput{Kind: "other"}
	if err := apply(raw, &in); err != nil {
		return err
	}
	if err := checkProvider(&in); err != nil {
		return err
	}
	ctx := r.Context()
	var out Provider
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM providers WHERE slug = $1)`, in.Slug).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return httpx.Conflict("A provider with the slug " + in.Slug + " exists.")
		}
		id := core.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO providers (id, slug, name, kind, website, status_page_url, status_api_url, status_api_kind, country, source)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'admin')`,
			id, in.Slug, in.Name, in.Kind, in.Website, in.StatusPageURL, in.StatusAPIURL, in.StatusAPIKind, in.Country); err != nil {
			if isUniqueViolation(err) {
				return httpx.Conflict("A provider with the slug " + in.Slug + " exists.")
			}
			return err
		}
		if err := auth.AuditRequest(ctx, tx, r, "provider.create", "provider", id.String(), snapshot(in)); err != nil {
			return err
		}
		out, err = loadProvider(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) updateProvider(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Provider")
	if err != nil {
		return err
	}
	raw, err := readObject(w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out Provider
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var in ProviderInput
		err := tx.QueryRow(ctx, `SELECT slug::text, name, kind, website, status_page_url, status_api_url, status_api_kind, country::text
			FROM providers WHERE id = $1 FOR UPDATE`, id).Scan(&in.Slug, &in.Name, &in.Kind, &in.Website, &in.StatusPageURL, &in.StatusAPIURL, &in.StatusAPIKind, &in.Country)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Provider")
		}
		if err != nil {
			return err
		}
		before := snapshot(in)
		if err := apply(raw, &in); err != nil {
			return err
		}
		if err := checkProvider(&in); err != nil {
			return err
		}
		diff := auth.Diff(before, snapshot(in))
		if len(diff) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE providers SET slug = $2, name = $3, kind = $4, website = $5, status_page_url = $6, status_api_url = $7,
				status_api_kind = $8, country = $9, updated_at = now() WHERE id = $1`,
				id, in.Slug, in.Name, in.Kind, in.Website, in.StatusPageURL, in.StatusAPIURL, in.StatusAPIKind, in.Country); err != nil {
				if isUniqueViolation(err) {
					return httpx.Conflict("A provider with the slug " + in.Slug + " exists.")
				}
				return err
			}
			if err := auth.AuditRequest(ctx, tx, r, "provider.update", "provider", id.String(), diff); err != nil {
				return err
			}
		}
		out, err = loadProvider(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteProvider(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "Provider")
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = a.inTx(ctx, func(tx pgx.Tx) error {
		var slug, name string
		err := tx.QueryRow(ctx, `SELECT slug::text, name FROM providers WHERE id = $1 FOR UPDATE`, id).Scan(&slug, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Provider")
		}
		if err != nil {
			return err
		}
		// The schema would detach the targets (ON DELETE SET NULL). They would
		// then lose their grouping on the public pages without anyone noticing.
		var targets int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM targets WHERE provider_id = $1`, id).Scan(&targets); err != nil {
			return err
		}
		if targets > 0 {
			return httpx.Conflict("The provider still has targets. Move them to another provider first.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM providers WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "provider.delete", "provider", id.String(), map[string]any{"slug": slug, "name": name})
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) listEntities(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	c := &conds{}
	if term := q.String("q"); term != "" {
		p := like(term)
		c.add(`(e.name ILIKE ? ESCAPE '\' OR e.slug::text ILIKE ? ESCAPE '\')`, p, p)
	}
	if v := q.Enums("kind", entityKinds...); len(v) > 0 {
		c.add("e.kind = ANY(?)", v)
	}
	if v := q.Countries("country"); len(v) > 0 {
		c.add("e.country = ANY(?)", v)
	}
	if v := q.UUIDs("provider"); len(v) > 0 {
		c.add("e.provider_id = ANY(?)", v)
	}
	if v := q.Strings("source"); len(v) > 0 {
		c.add("e.source_id = ANY(?)", v)
	}
	if v := q.Bool("active"); v != nil {
		c.add("e.active = ?", *v)
	}
	k := q.Keyset(entitySorts)
	if err := q.Err(); err != nil {
		return err
	}
	out, _, next, err := keysetPage(r.Context(), pool, entityCols, entityFrom, c, k, cursor, limit, func(row pgx.Row, key any) (Entity, uuid.UUID, error) {
		var e Entity
		var id uuid.UUID
		var providerID, parentID *uuid.UUID
		var providerName *string
		if err := row.Scan(&id, &e.Kind, &e.Slug, &e.Name, &providerID, &providerName, &parentID, &e.ASN, &e.Country, &e.Continent,
			&e.RegionName, &e.City, &e.Latitude, &e.Longitude, &e.Website, &e.ExternalIDs, &e.Attributes, &e.Tags, &e.SourceID, &e.SourceRef, &e.License,
			&e.Active, &e.CreatedAt, &e.UpdatedAt, &e.Targets, key); err != nil {
			return e, id, err
		}
		e.ID, e.ParentID = id.String(), uuidString(parentID)
		if providerID != nil && providerName != nil {
			e.Provider = &contract.IDName{ID: providerID.String(), Name: *providerName}
		}
		return e, id, nil
	})
	if err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
