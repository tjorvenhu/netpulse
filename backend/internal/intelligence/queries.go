package intelligence

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// GROUPING(target_id, type, ip_version, node_country, node_asn): a set bit
// means the column is aggregated away.
const (
	gTarget        = 0b00111
	gTargetIPV     = 0b00011
	gTargetCountry = 0b00101
	gTargetASN     = 0b00110
	gCountry       = 0b11101
	gASN           = 0b11110
)

const groupingExpr = "GROUPING(target_id, type, ip_version, node_country, node_asn)"

func keyFromGrouping(g uint64, target uuid.UUID, typ string, ipv uint8, country string, asn uint32) (SeriesKey, bool) {
	switch g {
	case gTarget:
		return SeriesKey{Kind: KindTarget, TargetID: target, Type: typ}, true
	case gTargetIPV:
		return SeriesKey{Kind: KindTargetIPV, TargetID: target, Type: typ, IPVersion: ipv}, true
	case gTargetCountry:
		return SeriesKey{Kind: KindTargetCountry, TargetID: target, Type: typ, Country: country}, true
	case gTargetASN:
		return SeriesKey{Kind: KindTargetASN, TargetID: target, Type: typ, ASN: asn}, true
	case gCountry:
		return SeriesKey{Kind: KindCountry, Country: country}, true
	case gASN:
		return SeriesKey{Kind: KindASN, ASN: asn}, true
	}
	return SeriesKey{}, false
}

// SeriesSample is one series with its window.
type SeriesSample struct {
	Key    SeriesKey
	Window WindowStats
}

func (e *Engine) chQuery(ctx context.Context, name, sql string, args ...any) (driver.Rows, error) {
	e.queries.Add(1)
	rows, err := e.ch.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("intelligence: query %s: %w", name, err)
	}
	return rows, nil
}

func q32(q []float32, i int) float64 {
	if i >= len(q) {
		return math.NaN()
	}
	return float64(q[i])
}

// querySeries reads the evaluation window of all series from agg_1m in one
// scan. Per scope kind only the max_series_per_scope largest series come
// back, truncated says for which kinds the limit was hit.
func (e *Engine) querySeries(ctx context.Context, from, recent, to time.Time, cfg Config) (samples []SeriesSample, truncated map[ScopeKind]bool, err error) {
	limit := cfg.MaxSeriesPerScope
	if limit <= 0 {
		limit = 1 << 30
	}
	rows, err := e.chQuery(ctx, "series_window", `
		SELECT `+groupingExpr+` AS g, target_id, type, ip_version, node_country, node_asn,
			countMerge(total) AS n, countIfMerge(ok) AS okc,
			countMergeIf(total, bucket >= toDateTime(?, 'UTC')) AS rn,
			countIfMergeIf(ok, bucket >= toDateTime(?, 'UTC')) AS rok,
			countMerge(latency_count) AS ln,
			quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency) AS q,
			quantilesTDigestMergeIf(0.5, 0.9, 0.95, 0.99)(latency, bucket >= toDateTime(?, 'UTC')) AS rq,
			avgMerge(loss) AS loss_avg, uniqMerge(nodes) AS node_count,
			tupleElement(sumMapMerge(errors), 1) AS err_keys, tupleElement(sumMapMerge(errors), 2) AS err_values
		FROM agg_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC')
		GROUP BY GROUPING SETS ((target_id, type), (target_id, type, ip_version), (target_id, type, node_country),
			(target_id, type, node_asn), (node_country), (node_asn))
		ORDER BY n DESC
		LIMIT ? BY g`,
		recent.Unix(), recent.Unix(), recent.Unix(), from.Unix(), to.Unix(), limit+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	truncated = map[ScopeKind]bool{}
	counts := map[ScopeKind]int{}
	for rows.Next() {
		var (
			g               uint64
			target          uuid.UUID
			typ, country    string
			ipv             uint8
			asn             uint32
			n, okc, rn, rok uint64
			ln, nodes       uint64
			q, rq           []float32
			loss            *float64
			errKeys         []string
			errValues       []uint64
		)
		if err := rows.Scan(&g, &target, &typ, &ipv, &country, &asn, &n, &okc, &rn, &rok, &ln, &q, &rq, &loss, &nodes, &errKeys, &errValues); err != nil {
			return nil, nil, fmt.Errorf("intelligence: scan series_window: %w", err)
		}
		key, ok := keyFromGrouping(g, target, typ, ipv, country, asn)
		if !ok {
			continue
		}
		counts[key.Kind]++
		if counts[key.Kind] > limit {
			truncated[key.Kind] = true
			continue
		}
		w := WindowStats{Total: n, OK: okc, RecentTotal: rn, RecentOK: rok, LatencyN: ln, Nodes: nodes,
			P50: q32(q, 0), P95: q32(q, 2), RecentP50: q32(rq, 0), RecentP95: q32(rq, 2), Loss: math.NaN()}
		if loss != nil {
			w.Loss = partialLoss(*loss, n, okc)
		}
		if len(errKeys) > 0 {
			w.Errors = make(map[string]uint64, len(errKeys))
			for i, k := range errKeys {
				if i < len(errValues) {
					w.Errors[k] = errValues[i]
				}
			}
		}
		samples = append(samples, SeriesSample{Key: key, Window: w})
	}
	return samples, truncated, rows.Err()
}

// partialLoss is the packet loss beyond outright failures. The rollups average
// loss_pct over all pings, and a failed ping counts as 100 % loss there, so
// the mean would repeat the availability signal. Subtracting the failed share
// leaves the loss of the pings that got an answer. Where failed pings carry
// no loss value the result is a little too low, never too high.
func partialLoss(lossAvg float64, total, ok uint64) float64 {
	if total == 0 || !finite(lossAvg) {
		return math.NaN()
	}
	failed := total - min(ok, total)
	return math.Max(0, lossAvg-100*float64(failed)/float64(total))
}

// queryHistory streams the history buckets of one rollup table, ordered by
// series and bucket, so the baseline builder can finish one series at a time.
func (e *Engine) queryHistory(ctx context.Context, table string, cross bool, from, to time.Time, fn func(HistoryRow)) error {
	gExpr, ipExpr := groupingExpr, "ip_version"
	sets := `(target_id, type, bucket), (target_id, type, ip_version, bucket), (node_country, bucket), (node_asn, bucket)`
	if cross {
		// ip_version is in none of these sets, so it can be neither selected nor passed to GROUPING.
		gExpr = fmt.Sprintf("if(GROUPING(node_country) = 0, toUInt64(%d), toUInt64(%d))", gTargetCountry, gTargetASN)
		ipExpr = "toUInt8(0)"
		sets = `(target_id, type, node_country, bucket), (target_id, type, node_asn, bucket)`
	}
	rows, err := e.chQuery(ctx, "history_"+table, `
		SELECT `+gExpr+` AS g, target_id, type, `+ipExpr+` AS ipv, node_country, node_asn, bucket,
			countMerge(total) AS n, countIfMerge(ok) AS okc,
			quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency) AS q, avgMerge(loss) AS loss_avg
		FROM `+table+`
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC')
		GROUP BY GROUPING SETS (`+sets+`)
		ORDER BY g, target_id, type, ipv, node_country, node_asn, bucket`, from.Unix(), to.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			g            uint64
			target       uuid.UUID
			typ, country string
			ipv          uint8
			asn          uint32
			bucket       time.Time
			n, okc       uint64
			q            []float32
			loss         *float64
		)
		if err := rows.Scan(&g, &target, &typ, &ipv, &country, &asn, &bucket, &n, &okc, &q, &loss); err != nil {
			return fmt.Errorf("intelligence: scan history: %w", err)
		}
		key, ok := keyFromGrouping(g, target, typ, ipv, country, asn)
		if !ok {
			continue
		}
		r := HistoryRow{Key: key, Bucket: bucket.UTC(), Total: n, OK: okc, P50: q32(q, 0), P95: q32(q, 2), Loss: math.NaN()}
		if loss != nil {
			r.Loss = partialLoss(*loss, n, okc)
		}
		fn(r)
	}
	return rows.Err()
}

var countryRe = regexp.MustCompile(`^[A-Za-z0-9]{1,3}$`)

// perspectiveFilter says for which series node perspectives are needed.
type perspectiveFilter struct {
	Targets   map[uuid.UUID]bool
	ASNs      map[uint32]bool
	Countries map[string]bool
}

func (f perspectiveFilter) empty() bool {
	return len(f.Targets) == 0 && len(f.ASNs) == 0 && len(f.Countries) == 0
}

func (f perspectiveFilter) where() string {
	var parts []string
	if len(f.Targets) > 0 {
		ids := make([]string, 0, len(f.Targets))
		for id := range f.Targets {
			ids = append(ids, "'"+id.String()+"'")
		}
		sort.Strings(ids)
		parts = append(parts, "target_id IN ("+strings.Join(ids, ",")+")")
	}
	if len(f.ASNs) > 0 {
		asns := make([]string, 0, len(f.ASNs))
		for a := range f.ASNs {
			asns = append(asns, fmt.Sprint(a))
		}
		sort.Strings(asns)
		parts = append(parts, "node_asn IN ("+strings.Join(asns, ",")+")")
	}
	if len(f.Countries) > 0 {
		var ccs []string
		for c := range f.Countries {
			if countryRe.MatchString(c) {
				ccs = append(ccs, "'"+c+"'")
			}
		}
		sort.Strings(ccs)
		if len(ccs) > 0 {
			parts = append(parts, "node_country IN ("+strings.Join(ccs, ",")+")")
		}
	}
	if len(parts) == 0 {
		return "0"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// queryPerspectives reads the per-node, per-minute rows of the window for the
// series that fired.
func (e *Engine) queryPerspectives(ctx context.Context, from, to time.Time, f perspectiveFilter) ([]PerspectiveRow, error) {
	if f.empty() {
		return nil, nil
	}
	rows, err := e.chQuery(ctx, "perspectives", `
		SELECT target_id, type, ip_version, node_id, node_country, node_asn, bucket,
			sum(total), sum(ok), sum(lq_total), sum(lq_ok), sum(latency_sum), sum(latency_count), sum(loss_sum), sum(loss_count)
		FROM agg_perspective_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC') AND `+f.where()+`
		GROUP BY target_id, type, ip_version, node_id, node_country, node_asn, bucket`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PerspectiveRow
	for rows.Next() {
		var r PerspectiveRow
		if err := rows.Scan(&r.TargetID, &r.Type, &r.IPVersion, &r.NodeID, &r.Country, &r.ASN, &r.Minute,
			&r.Total, &r.OK, &r.LQTotal, &r.LQOK, &r.LatencySum, &r.LatencyCount, &r.LossSum, &r.LossCount); err != nil {
			return nil, fmt.Errorf("intelligence: scan perspectives: %w", err)
		}
		r.Minute = r.Minute.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

type latencyRefKey struct {
	Target uuid.UUID
	Type   string
	Node   uuid.UUID
}

// queryLatencyRefs returns, per node and series, the hourly mean latencies of
// the reference period before the window.
func (e *Engine) queryLatencyRefs(ctx context.Context, from, to time.Time, targets map[uuid.UUID]bool) (map[latencyRefKey][]float64, error) {
	out := map[latencyRefKey][]float64{}
	if len(targets) == 0 {
		return out, nil
	}
	rows, err := e.chQuery(ctx, "latency_reference", `
		SELECT target_id, type, node_id, toStartOfHour(bucket) AS h, sum(latency_sum) AS s, sum(latency_count) AS c
		FROM agg_perspective_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC') AND `+perspectiveFilter{Targets: targets}.where()+`
		GROUP BY target_id, type, node_id, h HAVING c > 0`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k latencyRefKey
		var h time.Time
		var s float64
		var c uint64
		if err := rows.Scan(&k.Target, &k.Type, &k.Node, &h, &s, &c); err != nil {
			return nil, fmt.Errorf("intelligence: scan latency_reference: %w", err)
		}
		out[k] = append(out[k], s/float64(c))
	}
	return out, rows.Err()
}

// queryLatencyMinutes returns the per-minute latency of the given targets,
// pooled over nodes, for the onset search.
func (e *Engine) queryLatencyMinutes(ctx context.Context, from, to time.Time, targets map[uuid.UUID]bool) (map[SeriesKey][]MinuteCount, error) {
	out := map[SeriesKey][]MinuteCount{}
	if len(targets) == 0 {
		return out, nil
	}
	rows, err := e.chQuery(ctx, "latency_minutes", `
		SELECT target_id, type, bucket, sum(latency_sum) AS s, sum(latency_count) AS c, sum(total) AS n
		FROM agg_perspective_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC') AND `+perspectiveFilter{Targets: targets}.where()+`
		GROUP BY target_id, type, bucket ORDER BY target_id, type, bucket`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		k := SeriesKey{Kind: KindTarget}
		var m MinuteCount
		if err := rows.Scan(&k.TargetID, &k.Type, &m.At, &m.LatencySum, &m.LatencyCount, &m.Total); err != nil {
			return nil, fmt.Errorf("intelligence: scan latency_minutes: %w", err)
		}
		m.At = m.At.UTC()
		out[k] = append(out[k], m)
	}
	return out, rows.Err()
}

// queryNodeTotals reads every node over all targets in the window.
func (e *Engine) queryNodeTotals(ctx context.Context, from, to time.Time) ([]NodeTotals, error) {
	rows, err := e.chQuery(ctx, "node_totals", `
		SELECT node_id, any(node_country), any(node_asn), sum(total) AS n, sum(ok) AS okc,
			uniqExact(target_id), uniqExactIf(target_id, total > ok)
		FROM agg_perspective_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket < toDateTime(?, 'UTC')
		GROUP BY node_id`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeTotals
	for rows.Next() {
		var n NodeTotals
		if err := rows.Scan(&n.NodeID, &n.Country, &n.ASN, &n.Total, &n.OK, &n.Targets, &n.TargetsFailing); err != nil {
			return nil, fmt.Errorf("intelligence: scan node_totals: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// queryIngestLag derives the ingest lag from the newest minute of
// agg_global_1m, which is bucketed by received_at. The newest row was
// received somewhere inside that minute, so the lag is reported from the end
// of the minute: it is never overstated. known is false when there was no
// measurement at all in the last day.
func (e *Engine) queryIngestLag(ctx context.Context, now time.Time) (lagSec float64, known bool, err error) {
	rows, err := e.chQuery(ctx, "ingest_lag", `
		SELECT count(), max(bucket) FROM agg_global_1m
		WHERE bucket >= toDateTime(?, 'UTC') AND bucket <= toDateTime(?, 'UTC')`, now.Add(-24*time.Hour).Unix(), now.Unix())
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	var n uint64
	var newest time.Time
	if rows.Next() {
		if err := rows.Scan(&n, &newest); err != nil {
			return 0, false, fmt.Errorf("intelligence: scan ingest_lag: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if n == 0 {
		return 0, false, nil
	}
	return math.Max(0, now.Sub(newest.Add(time.Minute)).Seconds()), true, nil
}

// queryPathPairs reads, per node, target and IP version with a traceroute in
// the window, the AS path hashes of the window and of the baseline period.
func (e *Engine) queryPathPairs(ctx context.Context, baseFrom, from, to time.Time) ([]PathPair, error) {
	rows, err := e.chQuery(ctx, "path_pairs", `
		SELECT target_id, node_id, ip_version, any(node_asn), any(node_country),
			groupUniqArrayIf(as_path_hash, started_at >= toDateTime(?, 'UTC')) AS cur,
			groupUniqArrayIf(as_path_hash, started_at < toDateTime(?, 'UTC')) AS known
		FROM traceroutes
		WHERE started_at >= toDateTime(?, 'UTC') AND started_at < toDateTime(?, 'UTC') AND as_path_hash != ''
			AND job_id = toUUID('00000000-0000-0000-0000-000000000000')
		GROUP BY target_id, node_id, ip_version
		HAVING length(cur) > 0`, from.Unix(), from.Unix(), baseFrom.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PathPair
	for rows.Next() {
		var p PathPair
		if err := rows.Scan(&p.TargetID, &p.NodeID, &p.IPVersion, &p.ASN, &p.Country, &p.Current, &p.Known); err != nil {
			return nil, fmt.Errorf("intelligence: scan path_pairs: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (e *Engine) queryRoutingEvents(ctx context.Context, from, to time.Time) ([]RoutingEvent, error) {
	rows, err := e.chQuery(ctx, "routing_notable", `
		SELECT at, kind, prefix, origin_asn, previous_origin_asn, rpki, peers_seen, severity, summary,
			JSONExtractRaw(details, 'summary_text')
		FROM routing_notable
		WHERE at >= toDateTime64(?, 3, 'UTC') AND at <= toDateTime64(?, 3, 'UTC')
		ORDER BY at LIMIT 5000`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoutingEvent
	for rows.Next() {
		var ev RoutingEvent
		var peers uint16
		var text string
		if err := rows.Scan(&ev.At, &ev.Kind, &ev.Prefix, &ev.OriginASN, &ev.PreviousOriginASN, &ev.RPKI, &peers, &ev.Severity, &ev.Summary, &text); err != nil {
			return nil, fmt.Errorf("intelligence: scan routing_notable: %w", err)
		}
		ev.PeersSeen, ev.SummaryText = int(peers), loctext.Parse([]byte(text))
		out = append(out, ev)
	}
	return out, rows.Err()
}

// loadWorld reads nodes, targets and names from PostgreSQL.
func (e *Engine) loadWorld(ctx context.Context) (*World, error) {
	w := &World{Nodes: map[uuid.UUID]NodeInfo{}, Targets: map[uuid.UUID]TargetInfo{}, ASNames: map[uint32]string{}, Providers: map[string]string{}}
	rows, err := e.pool.Query(ctx, `
		SELECT id, name, COALESCE(asn, 0), as_name, COALESCE(country::text, ''),
			COALESCE(host(network(set_masklen(ipv4, 24))), host(network(set_masklen(ipv6, 48))), ''),
			trust_level, status, status_changed_at, first_result_at, registered_at
		FROM nodes WHERE status NOT IN ('revoked', 'retired')`)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load nodes: %w", err)
	}
	asns := map[int64]bool{}
	for rows.Next() {
		var n NodeInfo
		var asn int64
		var first *time.Time
		if err := rows.Scan(&n.ID, &n.Name, &asn, &n.ASName, &n.Country, &n.Prefix24, &n.Trust, &n.Status, &n.StatusChangedAt, &first, &n.RegisteredAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("intelligence: scan nodes: %w", err)
		}
		n.ASN = uint32(asn)
		if first != nil {
			n.FirstResultAt = *first
		}
		w.Nodes[n.ID] = n
		if asn != 0 {
			asns[asn] = true
			if n.ASName != "" {
				w.ASNames[n.ASN] = n.ASName
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intelligence: load nodes: %w", err)
	}

	rows, err = e.pool.Query(ctx, `
		SELECT t.id, t.slug::text, t.name, t.category, COALESCE(p.slug::text, ''), COALESCE(p.name, ''),
			COALESCE(t.asn, 0), t.priority, t.created_at, (t.status = 'approved' AND t.enabled)
		FROM targets t LEFT JOIN providers p ON p.id = t.provider_id`)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load targets: %w", err)
	}
	for rows.Next() {
		var t TargetInfo
		var asn int64
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.ProviderSlug, &t.ProviderName, &asn, &t.Priority, &t.CreatedAt, &t.Monitored); err != nil {
			rows.Close()
			return nil, fmt.Errorf("intelligence: scan targets: %w", err)
		}
		t.ASN = uint32(asn)
		w.Targets[t.ID] = t
		if t.ProviderSlug != "" {
			w.Providers[t.ProviderSlug] = t.ProviderName
		}
		if asn != 0 {
			asns[asn] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intelligence: load targets: %w", err)
	}

	list := make([]int64, 0, len(asns))
	for a := range asns {
		list = append(list, a)
	}
	rows, err = e.pool.Query(ctx, `SELECT asn, name FROM autonomous_systems WHERE asn = ANY($1) AND name <> ''`, list)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load AS names: %w", err)
	}
	for rows.Next() {
		var asn int64
		var name string
		if err := rows.Scan(&asn, &name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("intelligence: scan AS names: %w", err)
		}
		w.ASNames[uint32(asn)] = name
	}
	rows.Close()
	return w, rows.Err()
}

// loadMonitored collects what a routing event must touch to be relevant.
func (e *Engine) loadMonitored(ctx context.Context, w *World) (Monitored, error) {
	m := Monitored{TargetASNs: map[uint32][]uuid.UUID{}, NodeASNs: map[uint32]bool{}}
	for _, t := range w.Targets {
		if t.ASN != 0 && t.Monitored {
			m.TargetASNs[t.ASN] = append(m.TargetASNs[t.ASN], t.ID)
		}
	}
	for _, n := range w.Nodes {
		if n.ASN != 0 {
			m.NodeASNs[n.ASN] = true
		}
	}
	rows, err := e.pool.Query(ctx, `
		SELECT prefix::text FROM routing_watchlist
		UNION SELECT prefix_v4::text FROM nodes WHERE prefix_v4 IS NOT NULL AND status NOT IN ('revoked', 'retired')
		UNION SELECT prefix_v6::text FROM nodes WHERE prefix_v6 IS NOT NULL AND status NOT IN ('revoked', 'retired')`)
	if err != nil {
		return m, fmt.Errorf("intelligence: load watched prefixes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return m, fmt.Errorf("intelligence: scan watched prefixes: %w", err)
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			m.Prefixes = append(m.Prefixes, p)
		}
	}
	return m, rows.Err()
}

// loadExclusions reads the time ranges of confirmed incidents since from.
func (e *Engine) loadExclusions(ctx context.Context, from, now time.Time) ([]Exclusion, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT started_at, COALESCE(resolved_at, $2), correlation_key, affected_targets::text[], affected_asns,
			affected_countries, affected_providers
		FROM incidents
		WHERE confirmed_at IS NOT NULL AND status <> 'false_positive' AND category <> 'measurement_infrastructure'
			AND COALESCE(resolved_at, $2) >= $1`, from, now)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load exclusions: %w", err)
	}
	defer rows.Close()
	var out []Exclusion
	for rows.Next() {
		var ex Exclusion
		var key string
		var targets, countries, providers []string
		var asns []int64
		if err := rows.Scan(&ex.From, &ex.To, &key, &targets, &asns, &countries, &providers); err != nil {
			return nil, fmt.Errorf("intelligence: scan exclusions: %w", err)
		}
		ex.Targets, ex.ASNs, ex.Countries, ex.Providers = map[uuid.UUID]bool{}, map[uint32]bool{}, map[string]bool{}, map[string]bool{}
		switch {
		case strings.HasPrefix(key, "asn:"):
			var asn uint32
			if _, err := fmt.Sscan(strings.TrimPrefix(key, "asn:"), &asn); err == nil {
				ex.ASNs[asn] = true
			}
		case strings.HasPrefix(key, "country:"):
			ex.Countries[strings.TrimPrefix(key, "country:")] = true
		default:
			for _, t := range targets {
				if id, err := uuid.Parse(t); err == nil {
					ex.Targets[id] = true
				}
			}
			for _, p := range providers {
				ex.Providers[p] = true
			}
		}
		out = append(out, ex)
	}
	return out, rows.Err()
}

// loadExternalEvents reads unresolved status page events.
func (e *Engine) loadExternalEvents(ctx context.Context, now time.Time, cfg Config) ([]anomaly.External, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT e.id::text, p.slug::text, p.name, e.external_id, e.title, e.status, e.impact, e.url, e.started_at
		FROM external_status_events e JOIN providers p ON p.id = e.provider_id
		WHERE e.resolved_at IS NULL AND e.updated_at >= $1 AND (e.started_at IS NULL OR e.started_at <= $2)
		ORDER BY e.id`, now.Add(-cfg.ExternalMaxAge), now)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load external status events: %w", err)
	}
	defer rows.Close()
	var out []anomaly.External
	for rows.Next() {
		var x anomaly.External
		if err := rows.Scan(&x.EventID, &x.ProviderSlug, &x.ProviderName, &x.ExternalID, &x.Title, &x.Status, &x.Impact, &x.URL, &x.StartedAt); err != nil {
			return nil, fmt.Errorf("intelligence: scan external status events: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// loadExternalSignals reads the signals of external observatories that are
// ongoing, or ended within the grace period. Only enabled sources count, and
// an ongoing signal only while its source synced successfully within
// external_max_age_sec: a source that stopped working cannot end its rows.
func (e *Engine) loadExternalSignals(ctx context.Context, now time.Time, cfg Config) ([]anomaly.ExternalSignal, error) {
	endedAfter, successAfter := signalWindow(cfg, now)
	limit := cfg.ExternalSignalMax
	if limit <= 0 {
		return nil, nil
	}
	rows, err := e.pool.Query(ctx, `
		SELECT s.id::text, s.source_id, src.name, s.external_id, s.signal_type, s.scope_type, s.scope_code, s.scope_name,
			COALESCE(s.country, ''), COALESCE(s.asn, 0), s.title, s.status, s.cause, s.outage_type, s.datasource, s.score,
			s.started_at, s.ended_at, s.url, s.license, s.attribution
		FROM external_signals s JOIN external_sources src ON src.id = s.source_id
		WHERE src.enabled AND s.started_at <= $1
			AND ((s.ended_at IS NULL AND src.last_success_at >= $2) OR s.ended_at >= $3)
		ORDER BY s.started_at DESC, s.id LIMIT $4`, now, successAfter, endedAfter, limit)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load external signals: %w", err)
	}
	defer rows.Close()
	var out []anomaly.ExternalSignal
	for rows.Next() {
		var x anomaly.ExternalSignal
		var asn int64
		if err := rows.Scan(&x.SignalID, &x.SourceID, &x.SourceName, &x.ExternalID, &x.SignalType, &x.ScopeType, &x.ScopeCode,
			&x.ScopeName, &x.Country, &asn, &x.Title, &x.Status, &x.Cause, &x.OutageType, &x.Datasource, &x.Score,
			&x.StartedAt, &x.EndedAt, &x.URL, &x.License, &x.Attribution); err != nil {
			return nil, fmt.Errorf("intelligence: scan external signals: %w", err)
		}
		if asn > 0 && asn <= math.MaxUint32 {
			x.ASN = uint32(asn)
		}
		x.StartedAt = x.StartedAt.UTC()
		if x.EndedAt != nil {
			t := x.EndedAt.UTC()
			x.EndedAt = &t
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// loadOpenAnomalies reads the open anomalies this engine owns. Rows without
// details.family come from other writers (the routing observatory) and keep
// their own life cycle: this engine has no signal for them and would close
// them as no_data and drop their details.
func (e *Engine) loadOpenAnomalies(ctx context.Context) (map[string]*anomaly.Anomaly, error) {
	rows, err := e.pool.Query(ctx, `SELECT `+anomaly.Columns+` FROM anomalies WHERE status = 'open' AND details ? 'family'`)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load open anomalies: %w", err)
	}
	defer rows.Close()
	out := map[string]*anomaly.Anomaly{}
	for rows.Next() {
		var r anomaly.Row
		if err := rows.Scan(r.ScanArgs()...); err != nil {
			return nil, fmt.Errorf("intelligence: scan anomaly: %w", err)
		}
		a, err := r.Finish()
		if err != nil {
			return nil, err
		}
		out[a.Fingerprint] = &a
	}
	return out, rows.Err()
}
