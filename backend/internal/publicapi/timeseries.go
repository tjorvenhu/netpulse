package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

// MaxSeries is the cap on series per response of the public API.
const MaxSeries = 20

var timeseriesMetrics = []string{"availability", "latency", "loss", "measurements", "nodes", "dns_latency"}

// seriesDef describes one line of a metric. fact marks values that describe
// the measurement network itself (how many measurements, how many nodes):
// they are published whatever the coverage is.
type seriesDef struct {
	key, label, unit string
	value            func(chq.Row) *float64
	fact             bool
}

func metricDefs(metric string) []seriesDef {
	p50 := seriesDef{"p50", "Median latency", "ms", func(r chq.Row) *float64 { return r2(r.P50) }, false}
	p95 := seriesDef{"p95", "95th percentile latency", "ms", func(r chq.Row) *float64 { return r2(r.P95) }, false}
	switch metric {
	case "availability":
		return []seriesDef{{"availability", "Successful measurements", "ratio", func(r chq.Row) *float64 { return r4(r.SuccessRate()) }, false}}
	case "latency", "dns_latency":
		return []seriesDef{p50, p95}
	case "loss":
		return []seriesDef{{"loss", "Packet loss", "percent", func(r chq.Row) *float64 { return r2(r.LossPct) }, false}}
	case "measurements":
		return []seriesDef{{"measurements", "Measurements", "count", func(r chq.Row) *float64 { return contract.F(float64(r.Total)) }, true}}
	case "nodes":
		return []seriesDef{{"nodes", "Reporting nodes", "count", func(r chq.Row) *float64 { return contract.F(float64(r.Nodes)) }, true}}
	}
	return nil
}

// insufficient reports whether an aggregate rests on too little to publish
// its measured values.
func insufficient(total chq.Row, singleASN bool) bool {
	s := numbersOf(total, singleASN).State
	return s == contract.StateUnknown || s == contract.StateInsufficient
}

func fillSeries(tr httpx.TimeRange, res chq.Resolution, values map[int64]*float64) []contract.Point {
	pts := chq.Fill(tr.From, tr.To, res, values)
	if len(pts) > chq.MaxPoints {
		pts = pts[len(pts)-chq.MaxPoints:]
	}
	return pts
}

type seriesResult struct {
	Series     []contract.Series
	Resolution chq.Resolution
	// Total is the aggregate over the whole window, for meta.coverage.
	Total chq.Row
	// Withheld counts series left empty because they would describe a group
	// below the privacy threshold.
	Withheld int
}

// metricSeries returns the series of the given metrics over tr, one point per
// rollup bucket and null where nothing was measured. When the window as a
// whole has insufficient coverage, measured values are withheld entirely.
// When it rests on fewer than minNodes distinct nodes (see minNodesFor),
// everything is withheld, counts included, and Total is cleared.
func (a *API) metricSeries(ctx context.Context, now time.Time, tr httpx.TimeRange, f chq.Filter, singleASN bool, minNodes int, metrics ...string) (seriesResult, error) {
	res := chq.Pick(tr.From, tr.To, now, chq.MaxPoints)
	tr.From = tr.From.Truncate(res.Step())
	out := seriesResult{Resolution: res}
	total, err := a.ch.One(ctx, res, tr.From, tr.To, f, false)
	if err != nil {
		return out, err
	}
	out.Total = total
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: tr.From, To: tr.To, Filter: f, GroupBy: []chq.Dim{chq.DimTime}, Limit: 2 * chq.MaxPoints})
	if err != nil {
		return out, err
	}
	withhold := insufficient(total, singleASN)
	private := total.Total > 0 && total.Nodes < minNodes
	if private {
		out.Total, out.Withheld = chq.Row{}, 1
	}
	for _, metric := range metrics {
		for _, def := range metricDefs(metric) {
			values := map[int64]*float64{}
			if !private && (def.fact || !withhold) {
				for _, r := range rows {
					values[r.Time.Unix()] = def.value(r)
				}
			}
			out.Series = append(out.Series, contract.Series{Key: def.key, Label: def.label, Unit: def.unit, Points: fillSeries(tr, res, values)})
		}
	}
	return out, nil
}

// targetSeries returns one series per target (the first line of the metric).
// A target measured by fewer than minNodes nodes gets an empty series.
func (a *API) targetSeries(ctx context.Context, now time.Time, tr httpx.TimeRange, f chq.Filter, targets []targetRef, singleASN bool, minNodes int, metric string) (seriesResult, error) {
	res := chq.Pick(tr.From, tr.To, now, chq.MaxPoints)
	tr.From = tr.From.Truncate(res.Step())
	out := seriesResult{Resolution: res}
	def := metricDefs(metric)[0]
	total, err := a.ch.One(ctx, res, tr.From, tr.To, f, false)
	if err != nil {
		return out, err
	}
	out.Total = total
	perTarget, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: tr.From, To: tr.To, Filter: f, GroupBy: []chq.Dim{chq.DimTarget}, Limit: MaxSeries + 1})
	if err != nil {
		return out, err
	}
	withhold, private := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	for _, r := range perTarget {
		withhold[r.Target] = insufficient(r, singleASN)
		if r.Nodes < minNodes {
			private[r.Target] = true
			out.Withheld++
		}
	}
	if total.Nodes < minNodes {
		out.Total = chq.Row{}
	}
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: tr.From, To: tr.To, Filter: f, GroupBy: []chq.Dim{chq.DimTime, chq.DimTarget},
		Limit: MaxSeries * 2 * chq.MaxPoints})
	if err != nil {
		return out, err
	}
	values := map[uuid.UUID]map[int64]*float64{}
	for _, r := range rows {
		if private[r.Target] || (!def.fact && withhold[r.Target]) {
			continue
		}
		if values[r.Target] == nil {
			values[r.Target] = map[int64]*float64{}
		}
		values[r.Target][r.Time.Unix()] = def.value(r)
	}
	for _, t := range targets {
		out.Series = append(out.Series, contract.Series{Key: t.Slug, Label: t.Name, Unit: def.unit, Points: fillSeries(tr, res, values[t.ID])})
	}
	return out, nil
}

// targetRef names a public target.
type targetRef struct {
	ID   uuid.UUID
	Slug string
	Name string
}

// resolveTargets maps slugs or IDs and categories to public targets. Both
// lists are bound parameters. limit bounds the result.
func (a *API) resolveTargets(ctx context.Context, refs, categories []string, limit int) ([]targetRef, error) {
	sql := `SELECT t.id, t.slug::text, t.name FROM targets t WHERE ` + targetPublic
	var args []any
	if len(refs) > 0 {
		args = append(args, refs)
		sql += fmt.Sprintf(` AND (t.slug::text = ANY($%d::text[]) OR t.id::text = ANY($%d::text[]))`, len(args), len(args))
	}
	if len(categories) > 0 {
		args = append(args, categories)
		sql += fmt.Sprintf(` AND t.category = ANY($%d::text[])`, len(args))
	}
	sql += fmt.Sprintf(` ORDER BY t.name, t.id LIMIT %d`, limit)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("publicapi: resolve targets: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (targetRef, error) {
		var t targetRef
		return t, row.Scan(&t.ID, &t.Slug, &t.Name)
	})
}

// maxFilterTargets bounds the targets a category filter may expand to.
const maxFilterTargets = 2000

// rollupFilter is the parsed form of the filters shared by the time series,
// the Explore query and the latency matrix.
type rollupFilter struct {
	Filter chq.Filter
	// Named are the targets the request listed explicitly, in name order.
	Named []targetRef
	// NamedCount is the number of target values in the request.
	NamedCount int
	// SingleASN is true when the request is scoped to one network.
	SingleASN bool
	Countries []string
	ASNs      []int64
}

var rollupFilterParams = []string{"target", "category", "country", "asn", "ip_version", "type"}

// parseRollupFilter reads target, category, country, asn, ip_version and
// type. Values only ever travel as bound parameters. A target or category
// filter that matches no public target matches no rows, never all rows.
func (a *API) parseRollupFilter(ctx context.Context, q *httpx.Query) (rollupFilter, error) {
	var f rollupFilter
	targets, categories := q.Strings("target"), q.Strings("category")
	f.Countries = q.Countries("country")
	f.ASNs = q.Int64s("asn", 1, 4294967295)
	ipv := q.Enum("ip_version", "", "4", "6")
	types := q.Strings("type")
	if err := q.Err(); err != nil {
		return f, err
	}
	f.NamedCount = len(targets)
	f.Filter = chq.Filter{Types: types, Countries: f.Countries, ASNs: asnFilter(f.ASNs)}
	if ipv != "" {
		f.Filter.IPVersion = int(ipv[0] - '0')
	}
	f.SingleASN = len(f.ASNs) == 1
	if len(targets) > 0 || len(categories) > 0 {
		refs, err := a.resolveTargets(ctx, targets, categories, maxFilterTargets)
		if err != nil {
			return f, err
		}
		if len(targets) > 0 {
			f.Named = refs
		}
		f.Filter.Targets = []uuid.UUID{uuid.Nil}
		if len(refs) > 0 {
			f.Filter.Targets = f.Filter.Targets[:0]
			for _, t := range refs {
				f.Filter.Targets = append(f.Filter.Targets, t.ID)
			}
		}
	}
	return f, nil
}

func (f rollupFilter) targetIDs() []uuid.UUID {
	if len(f.Filter.Targets) == 1 && f.Filter.Targets[0] == uuid.Nil {
		return nil
	}
	return f.Filter.Targets
}

// annotations lists public incidents that overlap the window and, when the
// request is filtered, touch what it is filtered by.
func (a *API) annotations(ctx context.Context, tr httpx.TimeRange, f rollupFilter) ([]contract.Annotation, error) {
	conds := []string{incidentPublic, "i.status <> 'false_positive'", "i.started_at < $2", "coalesce(i.resolved_at, 'infinity') >= $1"}
	args := []any{tr.From, tr.To}
	if len(f.Countries) > 0 {
		args = append(args, f.Countries)
		conds = append(conds, fmt.Sprintf("i.affected_countries && $%d::text[]", len(args)))
	}
	if len(f.ASNs) > 0 {
		args = append(args, f.ASNs)
		conds = append(conds, fmt.Sprintf("i.affected_asns && $%d::bigint[]", len(args)))
	}
	if ids := f.targetIDs(); len(ids) > 0 {
		args = append(args, ids)
		conds = append(conds, fmt.Sprintf("i.affected_targets && $%d::uuid[]", len(args)))
	}
	rows, err := a.d.Pool.Query(ctx, `SELECT i.id::text, i.public_id, i.title, i.analysis->'title_text', i.severity, i.started_at, i.resolved_at FROM incidents i
		WHERE `+strings.Join(conds, " AND ")+` ORDER BY i.started_at, i.id LIMIT 50`, args...)
	if err != nil {
		return nil, fmt.Errorf("publicapi: annotations: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.Annotation, error) {
		var an contract.Annotation
		return an, row.Scan(&an.IncidentID, &an.PublicID, &an.Title, &an.TitleText, &an.Severity, &an.From, &an.To)
	})
}

var timeseriesParams = append([]string{"range", "from", "to"}, rollupFilterParams...)

func (a *API) timeseries(ctx context.Context, r *http.Request) (httpx.Result, error) {
	metric := r.PathValue("metric")
	if metricDefs(metric) == nil {
		return httpx.Result{}, httpx.Validation("Unknown metric.", httpx.Field("metric", "must be one of: "+strings.Join(timeseriesMetrics, ", ")))
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	now := a.now()
	q := httpx.Q(r)
	tr := q.Range(now, "24h")
	f, err := a.parseRollupFilter(ctx, q)
	if err != nil {
		return httpx.Result{}, err
	}
	if f.NamedCount > MaxSeries || len(f.Named) > MaxSeries {
		return httpx.Result{}, httpx.Validation("Too many series.", httpx.Field("target", fmt.Sprintf("accepts at most %d targets", MaxSeries)))
	}
	if metric == "dns_latency" {
		f.Filter.Types = []string{"dns"}
	}
	minNodes := 0
	var gate *privacy.Gate
	if !f.scope().empty() {
		view, err := a.nodeView(ctx)
		if err != nil {
			return httpx.Result{}, err
		}
		gate = view.Gate
		minNodes = minNodesFor(gate, f.scope())
	}
	var res seriesResult
	if len(f.Named) > 1 {
		res, err = a.targetSeries(ctx, now, tr, f.Filter, f.Named, f.SingleASN, minNodes, metric)
	} else {
		res, err = a.metricSeries(ctx, now, tr, f.Filter, f.SingleASN, minNodes, metric)
	}
	if err != nil {
		return httpx.Result{}, err
	}
	ann, err := a.annotations(ctx, tr, f)
	if err != nil {
		return httpx.Result{}, err
	}
	m, err := a.aggMeta(ctx, now, res.Total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, gate.K(), res.Withheld)
	return httpx.Result{Data: contract.TimeseriesResponse{Range: tr.Label, Resolution: string(res.Resolution), Series: res.Series, Annotations: ann}, Meta: m}, nil
}
