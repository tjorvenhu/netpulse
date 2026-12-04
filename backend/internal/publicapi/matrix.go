package publicapi

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/api"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// MatrixRegion is a region of the latency matrix (a continent).
type MatrixRegion struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// MatrixCell is the latency from the nodes of one region to the targets
// located in another. Numbers are null when the state is unknown or
// insufficient_data.
type MatrixCell struct {
	From            string   `json:"from"`
	To              string   `json:"to"`
	State           string   `json:"state"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
	P95LatencyMs    *float64 `json:"p95_latency_ms"`
	SuccessRate     *float64 `json:"success_rate"`
	Nodes           int      `json:"nodes"`
	ASNs            int      `json:"asns"`
	Measurements    int64    `json:"measurements"`
}

// LatencyMatrix is GET /latency-matrix. Only pairs with measurements appear
// in Cells. Targets without a country (anycast services) are in no region.
type LatencyMatrix struct {
	Range      string         `json:"range"`
	Resolution string         `json:"resolution"`
	Regions    []MatrixRegion `json:"regions"`
	Cells      []MatrixCell   `json:"cells"`
}

var matrixParams = []string{"range", "from", "to", "ip_version", "type"}

func (a *API) latencyMatrix(ctx context.Context, r *http.Request) (httpx.Result, error) {
	now := a.now()
	q := httpx.Q(r)
	tr := q.Range(now, "24h")
	ipv := q.Enum("ip_version", "", "4", "6")
	types := q.Strings("type")
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	out := LatencyMatrix{Range: tr.Label}
	for code, name := range continentNames {
		if code != "AN" {
			out.Regions = append(out.Regions, MatrixRegion{Code: code, Name: name})
		}
	}
	sort.Slice(out.Regions, func(i, j int) bool { return out.Regions[i].Code < out.Regions[j].Code })

	res := chq.Pick(tr.From, tr.To, now, chq.MaxPoints)
	out.Resolution = string(res)
	from := tr.From.Truncate(res.Step())
	targets, err := a.loadTargets(ctx, "t.country IS NOT NULL AND NOT t.anycast", "t.priority DESC, t.id", maxFilterTargets)
	if err != nil {
		return httpx.Result{}, err
	}
	var tids, tregions []string
	for _, t := range targets {
		if region := continentOf(t.Country); region != "" {
			tids, tregions = append(tids, t.ID.String()), append(tregions, region)
		}
	}
	var total chq.Row
	note := privacy.Note{}
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	if len(tids) > 0 {
		var countries, continents []string
		for code, c := range countryTable {
			countries, continents = append(countries, code), append(continents, c.Continent)
		}
		// The table name comes from the closed list in chq. Everything else is bound.
		conds := []string{"bucket >= toDateTime(@t_from, 'UTC')", "bucket < toDateTime(@t_to, 'UTC')", "target_id IN (SELECT toUUID(arrayJoin(@tids)))"}
		args := []any{chq.Named("t_from", from.Unix()), chq.Named("t_to", tr.To.Unix()), chq.Named("tids", tids), chq.Named("tregions", tregions),
			chq.Named("countries", countries), chq.Named("continents", continents)}
		if len(types) > 0 {
			conds = append(conds, "type IN @types")
			args = append(args, chq.Named("types", types))
		}
		if ipv != "" {
			conds = append(conds, "ip_version = @ipv")
			args = append(args, chq.Named("ipv", uint8(ipv[0]-'0')))
		}
		rows, err := a.ch.Query(ctx, `SELECT transform(toString(node_country), @countries, @continents, '') AS src,
				transform(toString(target_id), @tids, @tregions, '') AS dst,
				countMerge(total), countIfMerge(ok), quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency), countMerge(latency_count),
				uniqMerge(nodes), uniqExact(node_asn), uniqExact(node_country)
			FROM `+res.Table()+` WHERE `+strings.Join(conds, " AND ")+` GROUP BY src, dst ORDER BY src, dst LIMIT 200`, args...)
		if err != nil {
			return httpx.Result{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				src, dst                     string
				row                          chq.Row
				quant                        []float32
				latN, nodes, asns, countries uint64
			)
			if err := rows.Scan(&src, &dst, &row.Total, &row.OK, &quant, &latN, &nodes, &asns, &countries); err != nil {
				return httpx.Result{}, chq.Err(err)
			}
			if src == "" || dst == "" {
				continue
			}
			row.Nodes, row.ASNs, row.Countries = int(nodes), int(asns), int(countries)
			// The row of a continent is its nodes: a continent with few
			// operators is withheld like a country.
			if !view.Gate.AllowsMeasured(privacy.Continent(src), row.Nodes) {
				note.Withhold()
				continue
			}
			if latN > 0 && len(quant) == 4 {
				row.P50, row.P95 = finiteF(quant[0]), finiteF(quant[2])
			}
			n := numbersOf(row, false)
			out.Cells = append(out.Cells, MatrixCell{From: src, To: dst, State: n.State, MedianLatencyMs: n.P50, P95LatencyMs: n.P95,
				SuccessRate: n.SuccessRate, Nodes: row.Nodes, ASNs: row.ASNs, Measurements: int64(row.Total)})
		}
		if err := rows.Err(); err != nil {
			return httpx.Result{}, chq.Err(err)
		}
		f := chq.Filter{Types: types}
		if ipv != "" {
			f.IPVersion = int(ipv[0] - '0')
		}
		for _, t := range targets {
			f.Targets = append(f.Targets, t.ID)
		}
		if total, err = a.ch.One(ctx, res, from, tr.To, f, false); err != nil {
			return httpx.Result{}, err
		}
	}
	m, err := a.aggMeta(ctx, now, total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, view.Gate.K(), note.Suppressed)
	return httpx.Result{Data: out, Meta: m}, nil
}

func finiteF(v float32) *float64 {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

func (a *API) openAPI(w http.ResponseWriter, r *http.Request) error {
	return a.cache.ServeRaw(w, r, r.URL.Path, 60*time.Second, func(context.Context) (*httpx.Body, error) {
		b, err := api.OpenAPIJSON()
		if err != nil {
			return nil, httpx.Internal(err)
		}
		return httpx.NewBody(b, "application/json; charset=utf-8"), nil
	})
}
