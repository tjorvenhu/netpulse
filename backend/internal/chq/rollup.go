package chq

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Dim is a dimension of the measurement rollups (agg_1m, agg_5m, agg_1h,
// agg_1d). The list is closed: these are the only column names that ever
// reach GROUP BY.
type Dim string

const (
	DimTime      Dim = "time"
	DimTarget    Dim = "target"
	DimType      Dim = "type"
	DimIPVersion Dim = "ip_version"
	DimCountry   Dim = "country"
	DimASN       Dim = "asn"
)

// Dims lists the dimensions in their canonical order.
var Dims = []Dim{DimTime, DimTarget, DimType, DimIPVersion, DimCountry, DimASN}

var dimColumns = map[Dim]struct{ column, zero string }{
	DimTime:      {"bucket", "toDateTime(0, 'UTC')"},
	DimTarget:    {"target_id", "toUUID('00000000-0000-0000-0000-000000000000')"},
	DimType:      {"type", "''"},
	DimIPVersion: {"ip_version", "toUInt8(0)"},
	DimCountry:   {"node_country", "''"},
	DimASN:       {"node_asn", "toUInt32(0)"},
}

// ValidDim reports whether s names a dimension.
func ValidDim(s string) bool {
	_, ok := dimColumns[Dim(s)]
	return ok
}

// Filter narrows a rollup query. Empty fields do not filter. Category and
// provider are not rollup columns: resolve them to target IDs in PostgreSQL
// first.
type Filter struct {
	Targets   []uuid.UUID
	Types     []string
	Countries []string
	ASNs      []uint32
	IPVersion int // 0: both
}

func (f Filter) where(conds *[]string, args *[]any) {
	if len(f.Targets) > 0 {
		ids := make([]string, len(f.Targets))
		for i, t := range f.Targets {
			ids[i] = t.String()
		}
		*conds = append(*conds, "target_id IN (SELECT toUUID(arrayJoin(@f_targets)))")
		*args = append(*args, Named("f_targets", ids))
	}
	if len(f.Types) > 0 {
		*conds = append(*conds, "type IN @f_types")
		*args = append(*args, Named("f_types", f.Types))
	}
	if len(f.Countries) > 0 {
		*conds = append(*conds, "node_country IN @f_countries")
		*args = append(*args, Named("f_countries", f.Countries))
	}
	if len(f.ASNs) > 0 {
		*conds = append(*conds, "node_asn IN @f_asns")
		*args = append(*args, Named("f_asns", f.ASNs))
	}
	if f.IPVersion == 4 || f.IPVersion == 6 {
		*conds = append(*conds, "ip_version = @f_ipv")
		*args = append(*args, Named("f_ipv", uint8(f.IPVersion)))
	}
}

// Order of an aggregate result.
const (
	OrderTime      = "time"    // ascending by bucket (default with DimTime)
	OrderTotalDesc = "total"   // most measurements first (default otherwise)
	OrderNodesDesc = "nodes"   // most reporting nodes first
	OrderWorst     = "worst"   // lowest success rate first
	OrderSlowest   = "slowest" // highest median latency first
)

// Query describes one aggregation over a rollup table.
type Query struct {
	Res      Resolution
	From, To time.Time
	Filter   Filter
	GroupBy  []Dim
	// Errors adds the error class counts to every row.
	Errors bool
	Order  string
	Limit  int // rows, default 1000, at most 20000
}

// Row is one group of an aggregation. Dimension fields that were not grouped
// by are zero.
type Row struct {
	Time      time.Time
	Target    uuid.UUID
	Type      string
	IPVersion int
	Country   string
	ASN       uint32

	Total uint64
	OK    uint64
	// Latency quantiles in ms. nil when no measurement in the group produced
	// a latency (a failed measurement never counts as 0 ms).
	P50, P90, P95, P99 *float64
	LatencyAvg         *float64
	LossPct            *float64
	// Nodes, ASNs and Countries are the distinct reporting perspectives.
	Nodes, ASNs, Countries int
	Errors                 map[string]uint64
}

// SuccessRate returns ok/total, nil without measurements.
func (r Row) SuccessRate() *float64 {
	if r.Total == 0 {
		return nil
	}
	v := float64(r.OK) / float64(r.Total)
	return &v
}

// Coverage returns the coverage summary of the group.
func (r Row) Coverage() contract.CoverageSummary { return CoverageOf(r.Nodes, r.ASNs, r.Countries) }

// State returns the observed state of the group.
func (r Row) State() string { return StateOf(r.Total, r.SuccessRate(), r.LossPct, r.Nodes, r.ASNs) }

// Aggregate runs q. Without GroupBy it returns exactly one row (all zero
// when nothing matched).
func (c *Client) Aggregate(ctx context.Context, q Query) ([]Row, error) {
	table := q.Res.Table()
	if table == "" {
		return nil, fmt.Errorf("chq: unknown resolution %q", q.Res)
	}
	grouped := map[Dim]bool{}
	for _, d := range q.GroupBy {
		if _, ok := dimColumns[d]; !ok {
			return nil, fmt.Errorf("chq: unknown dimension %q", d)
		}
		grouped[d] = true
	}
	var sel, group []string
	for _, d := range Dims {
		col := dimColumns[d]
		if grouped[d] {
			sel = append(sel, col.column+" AS d_"+string(d))
			group = append(group, "d_"+string(d))
		} else {
			sel = append(sel, col.zero+" AS d_"+string(d))
		}
	}
	sel = append(sel,
		"countMerge(total) AS m_total", "countIfMerge(ok) AS m_ok",
		"quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency) AS m_q",
		"countMerge(latency_count) AS m_lat_n", "sumMerge(latency_sum) AS m_lat_sum",
		"avgMerge(loss) AS m_loss",
		"uniqMerge(nodes) AS m_nodes", "uniqExact(node_asn) AS m_asns", "uniqExact(node_country) AS m_countries")
	if q.Errors {
		sel = append(sel, "tupleElement(sumMapMerge(errors), 1) AS m_err_k", "tupleElement(sumMapMerge(errors), 2) AS m_err_v")
	}
	conds := []string{"bucket >= toDateTime(@t_from, 'UTC')", "bucket < toDateTime(@t_to, 'UTC')"}
	args := []any{Named("t_from", q.From.Unix()), Named("t_to", q.To.Unix())}
	q.Filter.where(&conds, &args)

	order := q.Order
	if order == "" {
		order = OrderTotalDesc
		if grouped[DimTime] {
			order = OrderTime
		}
	}
	var orderBy string
	switch order {
	case OrderTime:
		orderBy = "d_time ASC, m_total DESC"
	case OrderNodesDesc:
		orderBy = "m_nodes DESC, m_total DESC"
	case OrderWorst:
		orderBy = "m_ok / m_total ASC, m_total DESC"
	case OrderSlowest:
		orderBy = "m_q[1] DESC, m_total DESC"
	default:
		orderBy = "m_total DESC"
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	if limit > 20000 {
		limit = 20000
	}
	sql := "SELECT " + strings.Join(sel, ", ") + " FROM " + table + " WHERE " + strings.Join(conds, " AND ")
	if len(group) > 0 {
		sql += " GROUP BY " + strings.Join(group, ", ")
	}
	sql += " ORDER BY " + orderBy + fmt.Sprintf(" LIMIT %d", limit)

	rs, err := c.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Row
	for rs.Next() {
		var (
			r                    Row
			ipv                  uint8
			quant                []float32
			latN                 uint64
			latSum, loss         *float64
			nodes, asns, country uint64
			errKeys              []string
			errVals              []uint64
		)
		dest := []any{&r.Time, &r.Target, &r.Type, &ipv, &r.Country, &r.ASN, &r.Total, &r.OK, &quant, &latN, &latSum, &loss, &nodes, &asns, &country}
		if q.Errors {
			dest = append(dest, &errKeys, &errVals)
		}
		if err := rs.Scan(dest...); err != nil {
			return nil, Err(err)
		}
		r.IPVersion = int(ipv)
		r.Nodes, r.ASNs, r.Countries = int(nodes), int(asns), int(country)
		if latN > 0 && len(quant) == 4 {
			r.P50, r.P90, r.P95, r.P99 = finite(float64(quant[0])), finite(float64(quant[1])), finite(float64(quant[2])), finite(float64(quant[3]))
			if latSum != nil {
				r.LatencyAvg = finite(*latSum / float64(latN))
			}
		}
		if loss != nil {
			r.LossPct = finite(*loss)
		}
		if q.Errors {
			r.Errors = map[string]uint64{}
			for i, k := range errKeys {
				if k != "" && i < len(errVals) {
					r.Errors[k] = errVals[i]
				}
			}
		}
		if r.Total == 0 && len(group) > 0 {
			continue
		}
		r.Time = r.Time.UTC()
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		return nil, Err(err)
	}
	return out, nil
}

// One runs q without grouping and returns its single row.
func (c *Client) One(ctx context.Context, res Resolution, from, to time.Time, f Filter, withErrors bool) (Row, error) {
	rows, err := c.Aggregate(ctx, Query{Res: res, From: from, To: to, Filter: f, Errors: withErrors, Limit: 1})
	if err != nil {
		return Row{}, err
	}
	if len(rows) == 0 {
		return Row{}, nil
	}
	return rows[0], nil
}

// Throughput is the platform-wide measurement volume of a window, from
// agg_global_1m (bucketed by the time the controller received the result).
type Throughput struct {
	Total, OK      uint64
	Nodes, Targets int
}

// Global returns the measurement volume between from and to.
func (c *Client) Global(ctx context.Context, from, to time.Time) (Throughput, error) {
	var t Throughput
	var nodes, targets uint64
	err := c.Scan(ctx, `SELECT countMerge(total), countIfMerge(ok), uniqMerge(nodes), uniqMerge(targets)
		FROM agg_global_1m WHERE bucket >= toDateTime(@t_from, 'UTC') AND bucket < toDateTime(@t_to, 'UTC')`,
		[]any{Named("t_from", from.Unix()), Named("t_to", to.Unix())}, &t.Total, &t.OK, &nodes, &targets)
	t.Nodes, t.Targets = int(nodes), int(targets)
	return t, err
}

// GlobalPoint is one bucket of GlobalSeries.
type GlobalPoint struct {
	Time      time.Time
	Total, OK uint64
	Nodes     int
}

// GlobalSeries returns the measurement volume per step. step must be a whole
// number of minutes.
func (c *Client) GlobalSeries(ctx context.Context, from, to time.Time, step time.Duration) ([]GlobalPoint, error) {
	sec := int64(step / time.Second)
	if sec < 60 || sec%60 != 0 {
		return nil, fmt.Errorf("chq: step %s is not a whole number of minutes", step)
	}
	rs, err := c.Query(ctx, `SELECT toStartOfInterval(bucket, toIntervalSecond(@step), 'UTC') AS t, countMerge(total), countIfMerge(ok), uniqMerge(nodes)
		FROM agg_global_1m WHERE bucket >= toDateTime(@t_from, 'UTC') AND bucket < toDateTime(@t_to, 'UTC')
		GROUP BY t ORDER BY t LIMIT 2000`,
		Named("step", sec), Named("t_from", from.Unix()), Named("t_to", to.Unix()))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []GlobalPoint
	for rs.Next() {
		var p GlobalPoint
		var nodes uint64
		if err := rs.Scan(&p.Time, &p.Total, &p.OK, &nodes); err != nil {
			return nil, Err(err)
		}
		p.Time, p.Nodes = p.Time.UTC(), int(nodes)
		out = append(out, p)
	}
	return out, Err(rs.Err())
}

// Newest returns the start of the newest minute in which the controller
// received results, looking back two days. nil: nothing in that time. The
// precision is one minute, which is what the freshness states need.
func (c *Client) Newest(ctx context.Context, now time.Time) (*time.Time, error) {
	var t time.Time
	var n uint64
	err := c.Scan(ctx, `SELECT max(bucket), count() FROM agg_global_1m WHERE bucket >= toDateTime(@t_from, 'UTC')`,
		[]any{Named("t_from", now.Add(-48*time.Hour).Unix())}, &t, &n)
	if err != nil {
		return nil, err
	}
	if n == 0 || t.Unix() <= 0 {
		return nil, nil
	}
	t = t.UTC()
	return &t, nil
}

// Freshness is Newest classified.
func (c *Client) Freshness(ctx context.Context, now time.Time) (contract.Freshness, error) {
	newest, err := c.Newest(ctx, now)
	if err != nil {
		return contract.Freshness{State: contract.FreshNoData}, err
	}
	return FreshnessOf(now, newest), nil
}
