package publicapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// targetPublic is the condition every target query of the public API
// carries (alias t). Targets that point at an anchor are left out: their
// host is the address of a node. Throughput endpoints are anchors as well.
const targetPublic = `t.status = 'approved' AND t.enabled AND t.merged_into IS NULL AND t.category NOT IN ('test', 'anchor', 'throughput')
	AND NOT t.is_anchor AND t.anchor_node_id IS NULL`

var (
	dnsListCategories   = []string{"dns_resolver", "dns_root", "dns_tld"}
	dnsDetailCategories = []string{"dns_resolver", "dns_root", "dns_tld", "dns_authoritative"}
	serviceCategories   = []string{"service", "cdn", "ntp"}
	cloudCategories     = []string{"cloud"}
)

// pubTarget is a public target as stored.
type pubTarget struct {
	ID            uuid.UUID
	Slug, Name    string
	Category      string
	Provider      *string
	ProviderSlug  string
	Host          string
	Protocols     []string
	ASN           *int64
	Country       string
	Lat, Lon      *float64
	Anycast       bool
	ApprovalBasis string
	SourceID      *string
	EntityID      *uuid.UUID
}

const targetColumns = `t.id, t.slug::text, t.name, t.category, p.name, coalesce(p.slug::text, ''), t.host, t.protocols, t.asn,
	coalesce(t.country::text, ''), t.latitude, t.longitude, t.anycast, t.approval_basis, t.source_id, t.entity_id`

func (a *API) loadTargets(ctx context.Context, where, order string, limit int, args ...any) ([]pubTarget, error) {
	sql := `SELECT ` + targetColumns + ` FROM targets t LEFT JOIN providers p ON p.id = t.provider_id WHERE ` + targetPublic
	if where != "" {
		sql += ` AND ` + where
	}
	sql += ` ORDER BY ` + order + fmt.Sprintf(` LIMIT %d`, limit)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("publicapi: load targets: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pubTarget, error) {
		var t pubTarget
		return t, row.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.Provider, &t.ProviderSlug, &t.Host, &t.Protocols, &t.ASN,
			&t.Country, &t.Lat, &t.Lon, &t.Anycast, &t.ApprovalBasis, &t.SourceID, &t.EntityID)
	})
}

// loadTargetsKeyed is loadTargets in the order of k, with the sort key of
// every row for the cursor.
func (a *API) loadTargetsKeyed(ctx context.Context, where string, k httpx.Keyset, limit int, args ...any) ([]pubTarget, []any, error) {
	sql := `SELECT ` + targetColumns + `, ` + k.Expr() + ` FROM targets t LEFT JOIN providers p ON p.id = t.provider_id WHERE ` + targetPublic
	if where != "" {
		sql += ` AND ` + where
	}
	sql += ` ORDER BY ` + k.OrderBy() + fmt.Sprintf(` LIMIT %d`, limit)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("publicapi: load targets: %w", err)
	}
	defer rows.Close()
	var out []pubTarget
	var keys []any
	for rows.Next() {
		var t pubTarget
		key := k.NewKey()
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.Provider, &t.ProviderSlug, &t.Host, &t.Protocols, &t.ASN,
			&t.Country, &t.Lat, &t.Lon, &t.Anycast, &t.ApprovalBasis, &t.SourceID, &t.EntityID, key); err != nil {
			return nil, nil, fmt.Errorf("publicapi: load targets: %w", err)
		}
		out, keys = append(out, t), append(keys, key)
	}
	return out, keys, rows.Err()
}

// targetStats computes the list row of every target over the last hour,
// optionally as seen from some countries only. The second result is the
// aggregate over all of them, for meta.coverage.
func (a *API) targetStats(ctx context.Context, now time.Time, targets []pubTarget, countries []string) ([]contract.TargetStats, chq.Row, error) {
	if len(targets) == 0 {
		return nil, chq.Row{}, nil
	}
	ids := make([]uuid.UUID, len(targets))
	for i, t := range targets {
		ids[i] = t.ID
	}
	f := chq.Filter{Targets: ids, Countries: countries}
	res, from, to := window(now, statsWindow)
	byTarget := func(res chq.Resolution, from, to time.Time, dims ...chq.Dim) ([]chq.Row, error) {
		return a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: dims, Limit: 4*len(ids) + 10})
	}
	cur, err := byTarget(res, from, to, chq.DimTarget)
	if err != nil {
		return nil, chq.Row{}, err
	}
	pFrom, pTo := from.Add(-day), to.Add(-day)
	prev, err := byTarget(chq.Pick(pFrom, pTo, now, chq.MaxPoints), pFrom, pTo, chq.DimTarget)
	if err != nil {
		return nil, chq.Row{}, err
	}
	versions, err := byTarget(res, from, to, chq.DimTarget, chq.DimIPVersion)
	if err != nil {
		return nil, chq.Row{}, err
	}
	total, err := a.ch.One(ctx, res, from, to, f, false)
	if err != nil {
		return nil, chq.Row{}, err
	}
	curBy, prevBy, ipv := map[uuid.UUID]chq.Row{}, map[uuid.UUID]chq.Row{}, map[uuid.UUID][]int{}
	for _, r := range cur {
		curBy[r.Target] = r
	}
	for _, r := range prev {
		prevBy[r.Target] = r
	}
	for _, r := range versions {
		ipv[r.Target] = append(ipv[r.Target], r.IPVersion)
	}
	out := make([]contract.TargetStats, 0, len(targets))
	for _, t := range targets {
		row := curBy[t.ID]
		n := numbersOf(row, false)
		s := contract.TargetStats{TargetID: t.ID.String(), Slug: t.Slug, Name: t.Name, Category: t.Category, Provider: t.Provider,
			HostDisplay: t.Host, State: n.State, MedianLatencyMs: n.P50, P95LatencyMs: n.P95, SuccessRate: n.SuccessRate, LossPct: n.Loss,
			NodesReporting: row.Nodes, ASNsReporting: row.ASNs, Measurements: int64(row.Total), Protocols: t.Protocols, IPVersions: ipv[t.ID]}
		sort.Ints(s.IPVersions)
		if before := numbersOf(prevBy[t.ID], false); n.SuccessRate != nil && before.SuccessRate != nil {
			s.SuccessRateChange24h = r4(contract.F(*n.SuccessRate - *before.SuccessRate))
		}
		out = append(out, s)
	}
	return out, total, nil
}

func (a *API) targetListResult(ctx context.Context, now time.Time, data any, total chq.Row, page *contract.Page) (httpx.Result, error) {
	m, err := a.aggMeta(ctx, now, total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	return httpx.Result{Data: data, Meta: m, Page: page}, nil
}

// targetList serves a paginated list of the targets of some categories.
func (a *API) targetList(categories []string) buildFunc {
	return func(ctx context.Context, r *http.Request) (httpx.Result, error) {
		if err := a.needBoth(); err != nil {
			return httpx.Result{}, err
		}
		q := httpx.Q(r)
		limit, cursor := q.Page()
		k := q.Keyset(targetSorts)
		if err := q.Err(); err != nil {
			return httpx.Result{}, err
		}
		c := &conds{}
		c.add("t.category = ANY(?::text[])", categories)
		if cursor != "" {
			if err := k.After(cursor, c.add); err != nil {
				return httpx.Result{}, err
			}
		}
		targets, keys, err := a.loadTargetsKeyed(ctx, strings.Join(c.parts, " AND "), k, limit+1, c.args...)
		if err != nil {
			return httpx.Result{}, err
		}
		next := ""
		if len(targets) > limit {
			targets = targets[:limit]
			next = k.Cursor(keys[limit-1], targets[limit-1].ID)
		}
		now := a.now()
		stats, total, err := a.targetStats(ctx, now, targets, nil)
		if err != nil {
			return httpx.Result{}, err
		}
		page := httpx.NextPage(limit, next, nil)
		return a.targetListResult(ctx, now, stats, total, &page)
	}
}

// CloudProvider is one entry of GET /cloud: a provider with its regions.
type CloudProvider struct {
	Provider string                 `json:"provider"`
	Name     string                 `json:"name"`
	Regions  []contract.TargetStats `json:"regions"`
}

func (a *API) cloud(ctx context.Context, _ *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	targets, err := a.loadTargets(ctx, "t.category = ANY($1::text[])", "t.name, t.id", 1000, cloudCategories)
	if err != nil {
		return httpx.Result{}, err
	}
	now := a.now()
	stats, total, err := a.targetStats(ctx, now, targets, nil)
	if err != nil {
		return httpx.Result{}, err
	}
	var out []CloudProvider
	index := map[string]int{}
	for i, t := range targets {
		name := "Other"
		if t.Provider != nil {
			name = *t.Provider
		}
		at, ok := index[t.ProviderSlug]
		if !ok {
			at = len(out)
			index[t.ProviderSlug] = at
			out = append(out, CloudProvider{Provider: t.ProviderSlug, Name: name})
		}
		out[at].Regions = append(out[at].Regions, stats[i])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return a.targetListResult(ctx, now, out, total, nil)
}

// targetDetail serves one target by slug. categories restricts the route to
// some categories (nil: any public target).
func (a *API) targetDetail(categories []string) buildFunc {
	return func(ctx context.Context, r *http.Request) (httpx.Result, error) {
		if err := a.needBoth(); err != nil {
			return httpx.Result{}, err
		}
		slug := strings.TrimSpace(r.PathValue("slug"))
		if slug == "" || len(slug) > 200 {
			return httpx.Result{}, httpx.NotFound("Target")
		}
		where, args := "t.slug::text = lower($1)", []any{slug}
		if categories != nil {
			where += " AND t.category = ANY($2::text[])"
			args = append(args, categories)
		}
		targets, err := a.loadTargets(ctx, where, "t.id", 1, args...)
		if err != nil {
			return httpx.Result{}, err
		}
		if len(targets) == 0 {
			return httpx.Result{}, httpx.NotFound("Target")
		}
		t := targets[0]
		now := a.now()
		stats, total, err := a.targetStats(ctx, now, targets, nil)
		if err != nil {
			return httpx.Result{}, err
		}
		d := contract.TargetDetail{TargetStats: stats[0], Operator: t.Provider, ASN: t.ASN, Anycast: t.Anycast,
			Country: contract.SNE(t.Country), ApprovalBasis: t.ApprovalBasis}
		m, err := a.aggMeta(ctx, now, total.Coverage())
		if err != nil {
			return httpx.Result{}, err
		}
		if t.SourceID != nil {
			var s contract.SourceRef
			err := a.d.Pool.QueryRow(ctx, `SELECT id, name, license, url FROM external_sources WHERE id = $1`, *t.SourceID).Scan(&s.ID, &s.Name, &s.License, &s.URL)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return httpx.Result{}, fmt.Errorf("publicapi: target source: %w", err)
			}
			if err == nil {
				d.Source = &s
				m.Sources = []contract.SourceRef{s}
			}
		}

		f := chq.Filter{Targets: []uuid.UUID{t.ID}}
		res, from, to := window(now, statsWindow)
		group := func(dim chq.Dim) ([]chq.Row, error) {
			return a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{dim}, Order: chq.OrderNodesDesc, Limit: 300})
		}
		regions, err := group(chq.DimCountry)
		if err != nil {
			return httpx.Result{}, err
		}
		view, err := a.nodeView(ctx)
		if err != nil {
			return httpx.Result{}, err
		}
		withheld := 0
		for _, row := range regions {
			if row.Country != "" && !view.Gate.AllowsMeasured(privacy.Country(row.Country), row.Nodes) {
				withheld++
				continue
			}
			n := numbersOf(row, false)
			d.ByRegion = append(d.ByRegion, contract.TargetRegionStat{Continent: continentOf(row.Country), Country: contract.SNE(row.Country),
				MedianLatencyMs: n.P50, SuccessRate: n.SuccessRate, Nodes: row.Nodes})
		}
		versions, err := group(chq.DimIPVersion)
		if err != nil {
			return httpx.Result{}, err
		}
		for _, row := range versions {
			n := numbersOf(row, false)
			d.ByIPVersion = append(d.ByIPVersion, contract.IPVersionStat{IPVersion: row.IPVersion, MedianLatencyMs: n.P50, SuccessRate: n.SuccessRate, Nodes: row.Nodes})
		}
		sort.Slice(d.ByIPVersion, func(i, j int) bool { return d.ByIPVersion[i].IPVersion < d.ByIPVersion[j].IPVersion })
		types, err := group(chq.DimType)
		if err != nil {
			return httpx.Result{}, err
		}
		for _, row := range types {
			n := numbersOf(row, false)
			d.ByProtocol = append(d.ByProtocol, contract.ProtocolStat{Key: row.Type, MedianLatencyMs: n.P50, SuccessRate: n.SuccessRate, Measurements: int64(row.Total)})
		}
		sort.Slice(d.ByProtocol, func(i, j int) bool { return d.ByProtocol[i].Key < d.ByProtocol[j].Key })
		withErrors, err := a.ch.One(ctx, res, from, to, f, true)
		if err != nil {
			return httpx.Result{}, err
		}
		for class, count := range withErrors.Errors {
			d.Errors = append(d.Errors, contract.ErrorClassCount{ErrorClass: class, Count: int64(count)})
		}
		sort.Slice(d.Errors, func(i, j int) bool {
			if d.Errors[i].Count != d.Errors[j].Count {
				return d.Errors[i].Count > d.Errors[j].Count
			}
			return d.Errors[i].ErrorClass < d.Errors[j].ErrorClass
		})
		d.Incidents, err = a.queryIncidents(ctx, "$1 = ANY(i.affected_targets)", incidentByStart, 10, t.ID)
		if err != nil {
			return httpx.Result{}, err
		}
		withholding(&m, view.Gate.K(), withheld)
		return httpx.Result{Data: d, Meta: m}, nil
	}
}
