package adminapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	tagCoverage = "Coverage"
	// A network is overrepresented when more than this share of the
	// reporting nodes sits in it. Below coverageMinNodes nodes a share says
	// nothing.
	overrepresentedShare = 0.15
	coverageMinNodes     = 10
	coverageGapRows      = 200
	summaryNodeNames     = 10
)

// reporting are the states in which a node delivers results.
const reporting = `('online', 'degraded')`

// The network types a country should have nodes in.
var wantedNetworkTypes = []string{"DC", "MOB", "RES"}

// RegionSummary is one row of GET /regions: the nodes of a country, of a
// region or of a city, depending on level. Fields below the level are empty.
// Country is null for nodes whose location is not known.
type RegionSummary struct {
	Level      string         `json:"level"`
	Country    *string        `json:"country"`
	Continent  *string        `json:"continent"`
	RegionCode string         `json:"region_code"`
	RegionName string         `json:"region_name"`
	City       string         `json:"city"`
	Nodes      int            `json:"nodes"`
	ASNs       int            `json:"asns"`
	IPv6Nodes  int            `json:"ipv6_nodes"`
	Status     map[string]int `json:"status"`
	// NodeNames are the first ten node names in alphabetical order.
	NodeNames []string `json:"node_names"`
}

// NetworkSummary is one row of GET /networks: the nodes in one autonomous
// system. Nodes without a known network are not part of the list.
type NetworkSummary struct {
	ASN       int64          `json:"asn"`
	Name      string         `json:"name"`
	Nodes     int            `json:"nodes"`
	Countries int            `json:"countries"`
	IPv6Nodes int            `json:"ipv6_nodes"`
	Status    map[string]int `json:"status"`
	NodeNames []string       `json:"node_names"`
}

func (a *API) mountCoverage(rt *httpx.Router) {
	route(rt, "GET", "/coverage", auth.PermCoverageRead, a.coverage, httpx.Doc{Summary: "Coverage report with score, totals and gaps",
		Tag: tagCoverage, Response: contract.CoverageReport{}, Needs: "Coverage"})
	route(rt, "GET", "/regions", auth.PermCoverageRead, a.regions, httpx.Doc{Summary: "Nodes per country, region or city with status counts",
		Tag: tagCoverage, Query: []string{"level", "country", "sort", "limit", "cursor"}, Sort: regionSorts.Values(), SortDefault: regionSorts.Default,
		Response: []RegionSummary{}})
	route(rt, "GET", "/networks", auth.PermCoverageRead, a.networks, httpx.Doc{Summary: "Nodes per autonomous system with status counts, largest first",
		Tag: tagCoverage, Query: []string{"country", "sort", "limit", "cursor"}, Sort: networkSorts.Values(), SortDefault: networkSorts.Default,
		Response: []NetworkSummary{}})
}

func (a *API) coverage(w http.ResponseWriter, r *http.Request) error {
	if a.d.Coverage == nil {
		return core.NotWired("The coverage engine", "Coverage")
	}
	pool, err := a.pool()
	if err != nil {
		return err
	}
	report, err := a.coverageFacts(r.Context(), pool)
	if err != nil {
		return err
	}
	if err := a.d.Coverage.Score(r.Context(), &report); err != nil {
		return err
	}
	fillCoverage(&report)
	return httpx.OK(w, report, a.d.Meta())
}

// fillCoverage makes the lists of a report non-nil.
func fillCoverage(r *contract.CoverageReport) {
	if r.Components == nil {
		r.Components = []contract.CoverageComponent{}
	}
	g := &r.Gaps
	if g.CountriesWithoutNodes == nil {
		g.CountriesWithoutNodes = []string{}
	}
	if g.UnderrepresentedCountries == nil {
		g.UnderrepresentedCountries = []contract.UnderrepresentedCountry{}
	}
	if g.OverrepresentedASNs == nil {
		g.OverrepresentedASNs = []contract.OverrepresentedASN{}
	}
	if g.MissingNetworkTypes == nil {
		g.MissingNetworkTypes = []contract.MissingNetworkType{}
	}
	if g.TargetsUnderObserved == nil {
		g.TargetsUnderObserved = []contract.TargetUnderObserved{}
	}
}

func coverageTotals(ctx context.Context, pool *pgxpool.Pool) (contract.CoverageTotals, error) {
	var t contract.CoverageTotals
	err := pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT country), count(DISTINCT asn), count(*) FILTER (WHERE has_ipv6),
			count(*) FILTER (WHERE network_type = 'RES'), count(*) FILTER (WHERE network_type = 'MOB')
		FROM nodes WHERE status IN `+reporting).Scan(&t.NodesOnline, &t.Countries, &t.ASNs, &t.IPv6Nodes, &t.ResidentialNodes, &t.MobileNodes)
	return t, err
}

// coverageFacts builds the part of the coverage report that is plain data:
// the totals and the gaps that follow from counting. Which countries lack
// nodes and how many a country should have is the scorer's knowledge.
func (a *API) coverageFacts(ctx context.Context, pool *pgxpool.Pool) (contract.CoverageReport, error) {
	var report contract.CoverageReport
	fillCoverage(&report)
	var err error
	if report.Totals, err = coverageTotals(ctx, pool); err != nil {
		return report, err
	}
	total := report.Totals.NodesOnline

	if total >= coverageMinNodes {
		rows, err := pool.Query(ctx, `SELECT asn, max(as_name), count(*) FROM nodes WHERE status IN `+reporting+` AND asn IS NOT NULL
			GROUP BY asn HAVING count(*) > $1::float8 * $2 ORDER BY count(*) DESC, asn LIMIT $3`, overrepresentedShare, total, coverageGapRows)
		if err != nil {
			return report, err
		}
		var o contract.OverrepresentedASN
		var count int
		if _, err := pgx.ForEachRow(rows, []any{&o.ASN, &o.Name, &count}, func() error {
			o.Share = *chq.Round(contract.F(float64(count)/float64(total)), 4)
			report.Gaps.OverrepresentedASNs = append(report.Gaps.OverrepresentedASNs, o)
			return nil
		}); err != nil {
			return report, err
		}
	}

	rows, err := pool.Query(ctx, `SELECT c.country, t.type FROM (SELECT DISTINCT country::text AS country FROM nodes WHERE status IN `+reporting+` AND country IS NOT NULL) c
		CROSS JOIN unnest($1::text[]) AS t(type)
		WHERE NOT EXISTS (SELECT 1 FROM nodes n WHERE n.country::text = c.country AND n.network_type = t.type AND n.status IN `+reporting+`)
		ORDER BY 1, 2 LIMIT $2`, wantedNetworkTypes, coverageGapRows)
	if err != nil {
		return report, err
	}
	var m contract.MissingNetworkType
	if _, err := pgx.ForEachRow(rows, []any{&m.Country, &m.NetworkType}, func() error {
		report.Gaps.MissingNetworkTypes = append(report.Gaps.MissingNetworkTypes, m)
		return nil
	}); err != nil {
		return report, err
	}

	rows, err = pool.Query(ctx, `SELECT t.id::text, t.name, COALESCE(a.nodes, 0), t.min_nodes FROM targets t
		LEFT JOIN (SELECT target_id, count(DISTINCT node_id) AS nodes FROM measurement_assignments WHERE active GROUP BY target_id) a ON a.target_id = t.id
		WHERE t.status = 'approved' AND t.enabled AND t.merged_into IS NULL AND COALESCE(a.nodes, 0) < t.min_nodes
		ORDER BY t.min_nodes - COALESCE(a.nodes, 0) DESC, t.name, t.id LIMIT $1`, coverageGapRows)
	if err != nil {
		return report, err
	}
	var u contract.TargetUnderObserved
	if _, err := pgx.ForEachRow(rows, []any{&u.TargetID, &u.Name, &u.Nodes, &u.Wanted}, func() error {
		report.Gaps.TargetsUnderObserved = append(report.Gaps.TargetsUnderObserved, u)
		return nil
	}); err != nil {
		return report, err
	}
	return report, nil
}

// statusCounts are the count columns shared by /regions and /networks, one
// per node status in the order of nodeStatuses.
func statusCounts() string {
	sql := ""
	for _, s := range nodeStatuses {
		sql += `, count(*) FILTER (WHERE n.status = '` + s + `') AS status_` + s
	}
	return sql
}

func statusMap(counts []int) map[string]int {
	out := make(map[string]int, len(nodeStatuses))
	for i, s := range nodeStatuses {
		out[s] = counts[i]
	}
	return out
}

func scanTargets(counts []int, dest ...any) []any {
	for i := range counts {
		dest = append(dest, &counts[i])
	}
	return dest
}

// regionLevels maps ?level= to the grouping columns below the country.
var regionLevels = map[string]struct{ region, city string }{
	"country": {`''`, `''`},
	"region":  {`n.region_code`, `''`},
	"city":    {`n.region_code`, `n.city`},
}

// regionSorts are the orders of GET /regions. They apply to the grouped
// rows (alias s). The place key joins country, region and city with a
// separator below every printable character and compares bytewise, so it
// orders like the three columns one after the other.
var regionSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"country":    {Expr: "s.country", Kind: httpx.KeyText},
		"nodes":      {Expr: "s.nodes", Kind: httpx.KeyInt},
		"asns":       {Expr: "s.asns", Kind: httpx.KeyInt},
		"ipv6_nodes": {Expr: "s.ipv6_nodes", Kind: httpx.KeyInt},
	},
	Default: "country",
	ID:      `(s.country || chr(1) || s.region || chr(1) || s.city) COLLATE "C"`,
	IDKind:  httpx.KeyText,
}

// networkSorts are the orders of GET /networks over the grouped rows. The
// tie-breaker is the negated AS number, so that the default (largest first)
// lists networks of equal size by ascending number, as it always did.
var networkSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"asn":        {Expr: "s.asn", Kind: httpx.KeyInt},
		"name":       {Expr: "s.name", Kind: httpx.KeyText},
		"nodes":      {Expr: "s.nodes", Kind: httpx.KeyInt},
		"countries":  {Expr: "s.countries", Kind: httpx.KeyInt},
		"ipv6_nodes": {Expr: "s.ipv6_nodes", Kind: httpx.KeyInt},
	},
	Default: "-nodes",
	ID:      "(-s.asn)",
	IDKind:  httpx.KeyInt,
}

func (a *API) regions(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	level, countries := q.Enum("level", "country", "country", "region", "city"), q.Countries("country")
	k := q.Keyset(regionSorts)
	if err := q.Err(); err != nil {
		return err
	}
	cols := regionLevels[level]
	c := &conds{}
	if len(countries) > 0 {
		c.add("n.country = ANY(?::bpchar[])", countries)
	}
	inner := `SELECT COALESCE(n.country::text, '') AS country, ` + cols.region + ` AS region, ` + cols.city + ` AS city,
			max(n.continent::text) AS continent, max(n.region_name) AS region_name, count(*) AS nodes, count(DISTINCT n.asn) AS asns,
			count(*) FILTER (WHERE n.has_ipv6) AS ipv6_nodes, (array_agg(n.name ORDER BY n.name))[1:` + strconv.Itoa(summaryNodeNames) + `] AS node_names` +
		statusCounts() + ` FROM nodes n` + c.where() + ` GROUP BY 1, 2, 3`
	outer := &conds{args: c.args}
	if cursor != "" {
		var cl, rest string
		if err := httpx.DecodeCursor(cursor, &cl, &rest); err != nil {
			return err
		}
		if cl != level {
			return httpx.Validation("The cursor belongs to another level.", httpx.Field("cursor", "must be a next_cursor value of the same level"))
		}
		if err := k.After(rest, outer.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT s.*, `+regionSorts.ID+`, `+k.Expr()+` FROM (`+inner+`) s`+outer.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+outer.arg(limit+1), outer.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]RegionSummary, 0, limit)
	var keys []any
	var ids []string
	for rows.Next() {
		row := RegionSummary{Level: level}
		var country, id string
		var regionName *string
		counts := make([]int, len(nodeStatuses))
		key := k.NewKey()
		dest := append([]any{&country, &row.RegionCode, &row.City, &row.Continent, &regionName, &row.Nodes, &row.ASNs, &row.IPv6Nodes, &row.NodeNames},
			scanTargets(counts)...)
		if err := rows.Scan(append(dest, &id, key)...); err != nil {
			return err
		}
		row.Country = contract.SNE(country)
		if level != "country" && regionName != nil {
			row.RegionName = *regionName
		}
		row.Status = statusMap(counts)
		out, keys, ids = append(out, row), append(keys, key), append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = httpx.EncodeCursor(level, k.Cursor(keys[limit-1], ids[limit-1]))
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) networks(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	countries := q.Countries("country")
	k := q.Keyset(networkSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("n.asn IS NOT NULL")
	if len(countries) > 0 {
		c.add("n.country = ANY(?::bpchar[])", countries)
	}
	inner := `SELECT n.asn AS asn, max(n.as_name) AS name, count(*) AS nodes, count(DISTINCT n.country) AS countries,
			count(*) FILTER (WHERE n.has_ipv6) AS ipv6_nodes, (array_agg(n.name ORDER BY n.name))[1:` + strconv.Itoa(summaryNodeNames) + `] AS node_names` +
		statusCounts() + ` FROM nodes n` + c.where() + ` GROUP BY n.asn`
	outer := &conds{args: c.args}
	if cursor != "" {
		if err := k.After(cursor, outer.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT s.*, `+k.Expr()+` FROM (`+inner+`) s`+outer.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+outer.arg(limit+1), outer.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]NetworkSummary, 0, limit)
	var keys []any
	for rows.Next() {
		var row NetworkSummary
		var name *string
		counts := make([]int, len(nodeStatuses))
		key := k.NewKey()
		dest := append([]any{&row.ASN, &name, &row.Nodes, &row.Countries, &row.IPv6Nodes, &row.NodeNames}, scanTargets(counts)...)
		if err := rows.Scan(append(dest, key)...); err != nil {
			return err
		}
		if name != nil {
			row.Name = *name
		}
		row.Status = statusMap(counts)
		out, keys = append(out, row), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], -out[limit-1].ASN)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
