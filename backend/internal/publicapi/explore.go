package publicapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// ExploreRow is one group of GET /measurements. Dimension fields that were
// not grouped by are null. Values holds the requested metrics. Measured
// values are null when the group rests on too few nodes or networks
// (coverage_level "insufficient"), counts are always given.
type ExploreRow struct {
	Time          *contract.Time      `json:"time"`
	TargetID      *string             `json:"target_id"`
	Target        *string             `json:"target"`
	Type          *string             `json:"type"`
	IPVersion     *int                `json:"ip_version"`
	Country       *string             `json:"country"`
	ASN           *int64              `json:"asn"`
	Values        map[string]*float64 `json:"values"`
	Nodes         int                 `json:"nodes"`
	CoverageLevel string              `json:"coverage_level"`
}

// ExploreResult is GET /measurements.
type ExploreResult struct {
	Range      string       `json:"range"`
	Resolution string       `json:"resolution"`
	GroupBy    []string     `json:"group_by"`
	Metrics    []string     `json:"metrics"`
	Rows       []ExploreRow `json:"rows"`
	// Truncated is true when more groups exist than the limit allows.
	Truncated bool `json:"truncated"`
}

// exploreMetric is a metric of the Explore query. fact marks counts, which
// are published whatever the coverage is.
type exploreMetric struct {
	name  string
	value func(chq.Row) *float64
	fact  bool
}

// throughputMetrics are the Explore metrics with the median Mbit/s of the
// throughput tests of a group, by direction (docs/architecture/throughput.md).
// They come from the throughputs table and their coverage is judged on those
// tests alone.
var throughputMetrics = map[string]string{"throughput_mbps": "download", "throughput_upload_mbps": "upload"}

var exploreMetrics = []exploreMetric{
	{"measurements", func(r chq.Row) *float64 { return contract.F(float64(r.Total)) }, true},
	{"success_rate", func(r chq.Row) *float64 { return r4(r.SuccessRate()) }, false},
	{"latency_p50", func(r chq.Row) *float64 { return r2(r.P50) }, false},
	{"latency_p90", func(r chq.Row) *float64 { return r2(r.P90) }, false},
	{"latency_p95", func(r chq.Row) *float64 { return r2(r.P95) }, false},
	{"latency_p99", func(r chq.Row) *float64 { return r2(r.P99) }, false},
	{"latency_avg", func(r chq.Row) *float64 { return r2(r.LatencyAvg) }, false},
	{"loss_pct", func(r chq.Row) *float64 { return r2(r.LossPct) }, false},
	{"nodes", func(r chq.Row) *float64 { return contract.F(float64(r.Nodes)) }, true},
	{"asns", func(r chq.Row) *float64 { return contract.F(float64(r.ASNs)) }, true},
	{"throughput_mbps", nil, false},
	{"throughput_upload_mbps", nil, false},
}

var exploreDefaultMetrics = []string{"measurements", "success_rate", "latency_p50"}

// exploreSorts maps ?sort= to the orders chq offers. Each has one direction.
var exploreSorts = map[string]string{"time": chq.OrderTime, "-measurements": chq.OrderTotalDesc, "-nodes": chq.OrderNodesDesc,
	"success_rate": chq.OrderWorst, "-latency_p50": chq.OrderSlowest}

// exploreSortValues documents exploreSorts. Without ?sort= the order is
// -measurements, or time when group_by contains time.
var exploreSortValues = []string{"-latency_p50", "-measurements", "-nodes", "success_rate", "time"}

const (
	exploreDefaultRows = 100
	exploreMaxRows     = 1000
	// exploreMaxRowsKey applies to API keys with the scope "explore".
	exploreMaxRowsKey = 5000
)

var exploreParams = append([]string{"group_by", "metric", "sort", "limit", "range", "from", "to"}, rollupFilterParams...)

type exploreQuery struct {
	tr      httpx.TimeRange
	filter  rollupFilter
	dims    []chq.Dim
	metrics []exploreMetric
	order   string
	limit   int
	byTime  bool
}

func names[T any](list []T, name func(T) string) []string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = name(v)
	}
	return out
}

func (a *API) parseExplore(ctx context.Context, r *http.Request, now time.Time) (exploreQuery, error) {
	var e exploreQuery
	q := httpx.Q(r)
	dimNames := names(chq.Dims, func(d chq.Dim) string { return string(d) })
	metricNames := names(exploreMetrics, func(m exploreMetric) string { return m.name })
	grouped := map[chq.Dim]bool{}
	for _, g := range q.Enums("group_by", dimNames...) {
		grouped[chq.Dim(g)] = true
	}
	for _, d := range chq.Dims {
		if grouped[d] {
			e.dims = append(e.dims, d)
		}
	}
	e.byTime = grouped[chq.DimTime]
	wanted := q.Enums("metric", metricNames...)
	if len(wanted) == 0 {
		wanted = exploreDefaultMetrics
	}
	seen := map[string]bool{}
	for _, m := range exploreMetrics {
		for _, w := range wanted {
			if m.name == w && !seen[w] {
				seen[w] = true
				e.metrics = append(e.metrics, m)
			}
		}
	}
	sortKey := q.String("sort")
	if sortKey == "" {
		sortKey = "-measurements"
		if e.byTime {
			sortKey = "time"
		}
	}
	order, ok := exploreSorts[sortKey]
	if !ok {
		q.Fail("sort", "must be one of: time, -measurements, -nodes, success_rate, -latency_p50")
	}
	if e.byTime && ok && order != chq.OrderTime {
		q.Fail("sort", "must be time when group_by contains time")
	}
	if !e.byTime && order == chq.OrderTime {
		q.Fail("sort", "time needs group_by=time")
	}
	e.order = order
	maxRows := exploreMaxRows
	if k, ok := auth.APIKeyFrom(r.Context()); ok && k.HasScope(auth.KeyScopeExplore) {
		maxRows = exploreMaxRowsKey
	}
	e.limit = q.Int("limit", exploreDefaultRows, 1, maxRows)
	e.tr = q.Range(now, "24h")
	if err := q.Err(); err != nil {
		return e, err
	}
	var err error
	e.filter, err = a.parseRollupFilter(ctx, q)
	return e, err
}

// exploreOutcome is what explore returns besides the rows.
type exploreOutcome struct {
	Total chq.Row
	Now   time.Time
	// Note counts the groups withheld by the privacy gate.
	Note privacy.Note
}

// explore runs the Explore query: one aggregation over the rollup that fits
// the time range, grouped by whitelisted dimensions only. A row that
// describes a country, a network or a network inside a country (by its own
// dimensions or by the filter) is published only when its groups pass the
// privacy gate and it rests on at least k nodes.
func (a *API) explore(ctx context.Context, r *http.Request) (*ExploreResult, exploreOutcome, error) {
	now := a.now()
	o := exploreOutcome{Now: now}
	if err := a.needBoth(); err != nil {
		return nil, o, err
	}
	e, err := a.parseExplore(ctx, r, now)
	if err != nil {
		return nil, o, err
	}
	view, err := a.nodeView(ctx)
	if err != nil {
		return nil, o, err
	}
	gate := view.Gate
	o.Note.K = gate.K()
	res := chq.Pick(e.tr.From, e.tr.To, now, chq.MaxPoints)
	from := e.tr.From.Truncate(res.Step())
	total, err := a.ch.One(ctx, res, from, e.tr.To, e.filter.Filter, false)
	if err != nil {
		return nil, o, err
	}
	grouped := map[chq.Dim]bool{}
	for _, d := range e.dims {
		grouped[d] = true
	}
	// rowScope is the set of groups one row describes.
	rowScope := func(row chq.Row) scope {
		s := e.filter.scope()
		if grouped[chq.DimCountry] {
			s.countries = []string{row.Country}
			if row.Country == "" {
				s.countries = nil
			}
		}
		if grouped[chq.DimASN] {
			s.asns = []int64{int64(row.ASN)}
			if row.ASN == 0 {
				s.asns = nil
			}
		}
		return s
	}
	published := func(row chq.Row) bool { return rowScope(row).allowsMeasured(gate, row.Nodes) }
	if !e.filter.scope().allowsMeasured(gate, total.Nodes) && total.Total > 0 {
		// The filter itself names a group that is too small: nothing about
		// it is published, not even its coverage.
		o.Note.Withhold()
		return &ExploreResult{Range: e.tr.Label, Resolution: string(res), GroupBy: names(e.dims, func(d chq.Dim) string { return string(d) }),
			Metrics: names(e.metrics, func(m exploreMetric) string { return m.name }), Rows: []ExploreRow{}}, o, nil
	}
	o.Total = total
	singleASN := e.filter.SingleASN || grouped[chq.DimASN]
	limit := e.limit
	// Over time, coverage is judged per series and not per bucket: a single
	// minute rarely holds enough nodes, the series as a whole may.
	seriesWithheld, seriesPrivate := map[string]bool{}, map[string]bool{}
	if e.byTime {
		// A time series query answers at most MaxSeries series of MaxPoints
		// points. More series are refused, not cut: a cut would silently drop
		// the newest buckets.
		limit = MaxSeries * (chq.MaxPoints + 1)
		seriesWithheld[seriesKey(chq.Row{})] = insufficient(total, singleASN)
		if len(e.dims) > 1 {
			groups, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: e.tr.To, Filter: e.filter.Filter, GroupBy: e.dims[1:], Limit: MaxSeries + 1})
			if err != nil {
				return nil, o, err
			}
			if len(groups) > MaxSeries {
				return nil, o, httpx.Validation("The query yields more than 20 series. Add filters or remove a dimension.",
					httpx.Field("group_by", fmt.Sprintf("yields more than %d series over time", MaxSeries)))
			}
			for _, g := range groups {
				seriesWithheld[seriesKey(g)] = insufficient(g, singleASN)
				if !published(g) {
					seriesPrivate[seriesKey(g)] = true
					o.Note.Withhold()
				}
			}
		}
	}
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: e.tr.To, Filter: e.filter.Filter, GroupBy: e.dims, Order: e.order, Limit: limit + 1})
	if err != nil {
		return nil, o, err
	}
	out := &ExploreResult{Range: e.tr.Label, Resolution: string(res), GroupBy: names(e.dims, func(d chq.Dim) string { return string(d) }),
		Metrics: names(e.metrics, func(m exploreMetric) string { return m.name })}
	if len(rows) > limit {
		rows, out.Truncated = rows[:limit], true
	}
	tp, err := a.exploreThroughput(ctx, e, res, from)
	if err != nil {
		return nil, o, err
	}
	slugs := map[uuid.UUID]string{}
	if grouped[chq.DimTarget] {
		if slugs, err = a.publicSlugs(ctx, rows); err != nil {
			return nil, o, err
		}
	}
	for _, row := range rows {
		if e.byTime {
			series := row
			series.Time = time.Time{}
			if seriesPrivate[seriesKey(series)] {
				continue
			}
		} else if !published(row) {
			o.Note.Withhold()
			continue
		}
		x := ExploreRow{Values: map[string]*float64{}, Nodes: row.Nodes, CoverageLevel: row.Coverage().Level}
		if grouped[chq.DimTarget] {
			slug, public := slugs[row.Target]
			if !public {
				// Measurements against targets that are not public stay out
				// of per-target rows.
				continue
			}
			x.TargetID, x.Target = contract.S(row.Target.String()), contract.S(slug)
		}
		if grouped[chq.DimTime] {
			x.Time = contract.TP(&row.Time)
		}
		if grouped[chq.DimType] {
			x.Type = contract.S(row.Type)
		}
		if grouped[chq.DimIPVersion] {
			v := row.IPVersion
			x.IPVersion = &v
		}
		if grouped[chq.DimCountry] {
			x.Country = contract.S(row.Country)
		}
		if grouped[chq.DimASN] {
			x.ASN = contract.I(int64(row.ASN))
		}
		withhold := insufficient(row, singleASN)
		if e.byTime {
			series := row
			series.Time = time.Time{}
			withhold = seriesWithheld[seriesKey(series)]
		}
		for _, m := range e.metrics {
			switch dir := throughputMetrics[m.name]; {
			case dir != "":
				x.Values[m.name] = tp.value(row, dir, e.byTime, singleASN, published)
			case m.fact || !withhold:
				x.Values[m.name] = m.value(row)
			default:
				x.Values[m.name] = nil
			}
		}
		out.Rows = append(out.Rows, x)
	}
	return out, o, nil
}

// exploreThroughputs holds the throughput groups of an Explore query, by
// group and, over time, by series.
type exploreThroughputs struct {
	groups map[string]chq.ThroughputRow
	series map[string]chq.ThroughputRow
}

// exploreThroughput reads the throughput groups when a throughput metric is
// asked for.
func (a *API) exploreThroughput(ctx context.Context, e exploreQuery, res chq.Resolution, from time.Time) (exploreThroughputs, error) {
	var tp exploreThroughputs
	wanted := false
	for _, m := range e.metrics {
		wanted = wanted || throughputMetrics[m.name] != ""
	}
	if !wanted {
		return tp, nil
	}
	q := chq.Query{Res: res, From: from, To: e.tr.To, Filter: e.filter.Filter, GroupBy: e.dims, Limit: 20000}
	rows, err := a.ch.ThroughputAggregate(ctx, q)
	if err != nil {
		return tp, err
	}
	tp.groups = map[string]chq.ThroughputRow{}
	for _, r := range rows {
		tp.groups[groupKey(r.Counts(""))] = r
	}
	if e.byTime {
		q.GroupBy = e.dims[1:]
		rows, err := a.ch.ThroughputAggregate(ctx, q)
		if err != nil {
			return tp, err
		}
		tp.series = map[string]chq.ThroughputRow{}
		for _, r := range rows {
			tp.series[seriesKey(r.Counts(""))] = r
		}
	}
	return tp, nil
}

// value is the median rate of the group of row in a direction, null without
// tests or when the tests of the group (over time: of its series) come from
// too few nodes or networks. published is the privacy gate of the row: the
// throughput tests of a group come from fewer nodes than its other
// measurements, so they are gated on their own count.
func (tp exploreThroughputs) value(row chq.Row, direction string, byTime, singleASN bool, published func(chq.Row) bool) *float64 {
	g, ok := tp.groups[groupKey(row)]
	if !ok {
		return nil
	}
	judged := g
	if byTime {
		series := row
		series.Time = time.Time{}
		if judged, ok = tp.series[seriesKey(series)]; !ok {
			return nil
		}
	}
	if insufficient(judged.Counts(direction), singleASN) || !published(judged.Counts(direction)) {
		return nil
	}
	return r2(g.Side(direction).Median)
}

// groupKey identifies a group: its time bucket and its dimensions.
func groupKey(r chq.Row) string {
	return strconv.FormatInt(r.Time.Unix(), 10) + "|" + seriesKey(r)
}

// seriesKey identifies the series a time bucket belongs to: its dimensions
// without the time.
func seriesKey(r chq.Row) string {
	return r.Target.String() + "|" + r.Type + "|" + strconv.Itoa(r.IPVersion) + "|" + r.Country + "|" + strconv.FormatUint(uint64(r.ASN), 10)
}

// publicSlugs maps the targets of rows to the slugs of those that are public.
func (a *API) publicSlugs(ctx context.Context, rows []chq.Row) (map[uuid.UUID]string, error) {
	set := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, r := range rows {
		if !set[r.Target] {
			set[r.Target] = true
			ids = append(ids, r.Target)
		}
	}
	out := map[uuid.UUID]string{}
	prows, err := a.d.Pool.Query(ctx, `SELECT t.id, t.slug::text FROM targets t WHERE `+targetPublic+` AND t.id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("publicapi: target slugs: %w", err)
	}
	var id uuid.UUID
	var slug string
	_, err = pgx.ForEachRow(prows, []any{&id, &slug}, func() error {
		out[id] = slug
		return nil
	})
	return out, err
}

// csvSafe keeps a spreadsheet from reading a text cell as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func exploreCSV(res *ExploreResult) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	header := append([]string(nil), res.GroupBy...)
	header = append(append(header, res.Metrics...), "nodes", "coverage_level")
	if err := w.Write(header); err != nil {
		return nil, err
	}
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return csvSafe(*s)
	}
	for _, row := range res.Rows {
		rec := make([]string, 0, len(header))
		for _, d := range res.GroupBy {
			switch chq.Dim(d) {
			case chq.DimTime:
				if row.Time != nil {
					rec = append(rec, row.Time.UTC().Format(time.RFC3339))
				} else {
					rec = append(rec, "")
				}
			case chq.DimTarget:
				rec = append(rec, str(row.Target))
			case chq.DimType:
				rec = append(rec, str(row.Type))
			case chq.DimIPVersion:
				rec = append(rec, strconv.Itoa(*row.IPVersion))
			case chq.DimCountry:
				rec = append(rec, str(row.Country))
			case chq.DimASN:
				rec = append(rec, strconv.FormatInt(*row.ASN, 10))
			}
		}
		for _, m := range res.Metrics {
			if v := row.Values[m]; v != nil {
				rec = append(rec, strconv.FormatFloat(*v, 'f', -1, 64))
			} else {
				rec = append(rec, "")
			}
		}
		rec = append(rec, strconv.Itoa(row.Nodes), row.CoverageLevel)
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func wantsCSV(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/csv")
}

func (a *API) measurements(w http.ResponseWriter, r *http.Request) error {
	key := httpx.CacheKey(r, append([]string(nil), exploreParams...)...)
	// The row cap depends on the scope of the key, so it is part of the cache key.
	if k, ok := auth.APIKeyFrom(r.Context()); ok && k.HasScope(auth.KeyScopeExplore) {
		key += "|explore"
	}
	w.Header().Set("Vary", "Accept")
	const ttl = 30 * time.Second
	if wantsCSV(r) {
		return a.cache.ServeRaw(w, r, key+"|csv", ttl, func(ctx context.Context) (*httpx.Body, error) {
			res, _, err := a.explore(ctx, r)
			if err != nil {
				return nil, err
			}
			b, err := exploreCSV(res)
			if err != nil {
				return nil, httpx.Internal(fmt.Errorf("publicapi: encode csv: %w", err))
			}
			return httpx.NewBody(b, "text/csv; charset=utf-8"), nil
		})
	}
	return a.cache.Serve(w, r, key, ttl, func(ctx context.Context) (httpx.Result, error) {
		res, o, err := a.explore(ctx, r)
		if err != nil {
			return httpx.Result{}, err
		}
		m, err := a.aggMeta(ctx, o.Now, o.Total.Coverage())
		if err != nil {
			return httpx.Result{}, err
		}
		withholding(&m, o.Note.K, o.Note.Suppressed)
		return httpx.Result{Data: res, Meta: m}, nil
	})
}
