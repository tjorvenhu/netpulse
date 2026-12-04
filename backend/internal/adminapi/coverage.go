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
		Tag: tagCoverage, Query: []string{"level", "country", "limit", "cursor"}, Response: []RegionSummary{}})
	route(rt, "GET", "/networks", auth.PermCoverageRead, a.networks, httpx.Doc{Summary: "Nodes per autonomous system with status counts, largest first",
		Tag: tagCoverage, Query: []string{"country", "limit", "cursor"}, Response: []NetworkSummary{}})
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
		sql += `, count(*) FILTER (WHERE n.status = '` + s + `')`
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

func (a *API) regions(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	level, countries := q.Enum("level", "country", "country", "region", "city"), q.Countries("country")
	if err := q.Err(); err != nil {
		return err
	}
	cols := regionLevels[level]
	c := &conds{}
	if len(countries) > 0 {
		c.add("n.country = ANY(?::bpchar[])", countries)
	}
	if cursor != "" {
		var cl, cc, cr, ct string
		if err := httpx.DecodeCursor(cursor, &cl, &cc, &cr, &ct); err != nil {
			return err
		}
		if cl != level {
			return httpx.Validation("The cursor belongs to another level.", httpx.Field("cursor", "must be a next_cursor value of the same level"))
		}
		c.add(`(COALESCE(n.country::text, ''), `+cols.region+`, `+cols.city+`) > (?, ?, ?)`, cc, cr, ct)
	}
	rows, err := pool.Query(r.Context(), `SELECT COALESCE(n.country::text, '') AS country, `+cols.region+` AS region, `+cols.city+` AS city,
			max(n.continent::text), max(n.region_name), count(*), count(DISTINCT n.asn), count(*) FILTER (WHERE n.has_ipv6),
			(array_agg(n.name ORDER BY n.name))[1:`+strconv.Itoa(summaryNodeNames)+`]`+statusCounts()+`
		FROM nodes n`+c.where()+` GROUP BY 1, 2, 3 ORDER BY 1, 2, 3 LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]RegionSummary, 0, limit)
	next := ""
	for rows.Next() {
		row := RegionSummary{Level: level}
		var country string
		var regionName *string
		counts := make([]int, len(nodeStatuses))
		if err := rows.Scan(scanTargets(counts, &country, &row.RegionCode, &row.City, &row.Continent, &regionName, &row.Nodes, &row.ASNs, &row.IPv6Nodes, &row.NodeNames)...); err != nil {
			return err
		}
		if len(out) == limit {
			last := out[limit-1]
			lastCountry := ""
			if last.Country != nil {
				lastCountry = *last.Country
			}
			next = httpx.EncodeCursor(level, lastCountry, last.RegionCode, last.City)
			break
		}
		row.Country = contract.SNE(country)
		if level != "country" && regionName != nil {
			row.RegionName = *regionName
		}
		row.Status = statusMap(counts)
		out = append(out, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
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
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	c.add("n.asn IS NOT NULL")
	if len(countries) > 0 {
		c.add("n.country = ANY(?::bpchar[])", countries)
	}
	having := ""
	if cursor != "" {
		var nodes, asn int64
		if err := httpx.DecodeCursor(cursor, &nodes, &asn); err != nil {
			return err
		}
		having = ` HAVING (count(*), -n.asn) < (` + c.arg(nodes) + `, ` + c.arg(-asn) + `)`
	}
	rows, err := pool.Query(r.Context(), `SELECT n.asn, max(n.as_name), count(*), count(DISTINCT n.country), count(*) FILTER (WHERE n.has_ipv6),
			(array_agg(n.name ORDER BY n.name))[1:`+strconv.Itoa(summaryNodeNames)+`]`+statusCounts()+`
		FROM nodes n`+c.where()+` GROUP BY n.asn`+having+` ORDER BY count(*) DESC, n.asn LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]NetworkSummary, 0, limit)
	next := ""
	for rows.Next() {
		var row NetworkSummary
		counts := make([]int, len(nodeStatuses))
		if err := rows.Scan(scanTargets(counts, &row.ASN, &row.Name, &row.Nodes, &row.Countries, &row.IPv6Nodes, &row.NodeNames)...); err != nil {
			return err
		}
		if len(out) == limit {
			next = httpx.EncodeCursor(out[limit-1].Nodes, out[limit-1].ASN)
			break
		}
		row.Status = statusMap(counts)
		out = append(out, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
