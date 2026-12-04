package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

var routingKinds = []string{"origin_change", "mass_withdrawal", "leak_suspected", "rpki_invalid", "visibility_loss", "new_prefix", "instability", "path_change"}

// suspectedKinds are interpretations of what the collectors saw. The other
// kinds are plain observations.
var suspectedKinds = map[string]bool{"origin_change": true, "leak_suspected": true, "path_change": true}

type routingQuery struct {
	From, To   time.Time
	Kinds      []string
	Severities []string
	ASNs       []int64
	// After excludes events up to and including this time (stream poller).
	After *time.Time
	// Cursor of the previous page: time in milliseconds, prefix, kind.
	CursorAt     int64
	CursorPrefix string
	CursorKind   string
	HasCursor    bool
	Ascending    bool
	Limit        int
}

type routingRow struct {
	contract.RoutingEventSummary
	atMilli int64
	kindRaw string
	prefix  string
}

// routingEvents reads notable routing events and names their origin network.
// The second result is the cursor of the next page, "" on the last one.
// Prefixes here are announcements seen by public route collectors.
func (a *API) routingEvents(ctx context.Context, q routingQuery) ([]contract.RoutingEventSummary, string, error) {
	conds := []string{"at >= fromUnixTimestamp64Milli(toInt64(@t_from))", "at < fromUnixTimestamp64Milli(toInt64(@t_to))"}
	args := []any{chq.Named("t_from", q.From.UnixMilli()), chq.Named("t_to", q.To.UnixMilli())}
	if len(q.Kinds) > 0 {
		conds = append(conds, "kind IN @kinds")
		args = append(args, chq.Named("kinds", q.Kinds))
	}
	if len(q.Severities) > 0 {
		conds = append(conds, "severity IN @sevs")
		args = append(args, chq.Named("sevs", q.Severities))
	}
	if len(q.ASNs) > 0 {
		conds = append(conds, "(origin_asn IN @asns OR previous_origin_asn IN @asns)")
		args = append(args, chq.Named("asns", asnFilter(q.ASNs)))
	}
	if q.After != nil {
		conds = append(conds, "at > fromUnixTimestamp64Milli(toInt64(@t_after))")
		args = append(args, chq.Named("t_after", q.After.UnixMilli()))
	}
	if q.HasCursor {
		conds = append(conds, "(at, prefix, kind) < (fromUnixTimestamp64Milli(toInt64(@c_at)), @c_prefix, @c_kind)")
		args = append(args, chq.Named("c_at", q.CursorAt), chq.Named("c_prefix", q.CursorPrefix), chq.Named("c_kind", q.CursorKind))
	}
	order := "at DESC, prefix DESC, kind DESC"
	if q.Ascending {
		order = "at ASC, prefix ASC, kind ASC"
	}
	limit := min(max(q.Limit, 1), httpx.MaxLimit)
	rows, err := a.ch.Query(ctx, `SELECT at, toString(kind), prefix, origin_asn, previous_origin_asn, peers_seen, toString(rpki), toString(severity), summary,
		JSONExtractRaw(details, 'summary_text')
		FROM routing_notable WHERE `+strings.Join(conds, " AND ")+` ORDER BY `+order+fmt.Sprintf(" LIMIT %d", limit+1), args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var list []routingRow
	var asns []int64
	for rows.Next() {
		var (
			e            routingRow
			at           time.Time
			origin, prev uint32
			peers        uint16
			rpki, text   string
		)
		if err := rows.Scan(&at, &e.kindRaw, &e.prefix, &origin, &prev, &peers, &rpki, &e.Severity, &e.Summary, &text); err != nil {
			return nil, "", chq.Err(err)
		}
		e.SummaryText = loctext.Parse([]byte(text))
		e.At, e.atMilli, e.Kind, e.Prefix, e.PeersSeen = contract.T(at), at.UnixMilli(), e.kindRaw, contract.SNE(e.prefix), int(peers)
		e.Suspected = suspectedKinds[e.Kind]
		switch rpki {
		case "valid", "invalid", "not_found":
			e.RPKI = rpki
		default:
			e.RPKI = "unknown"
		}
		if origin != 0 {
			e.OriginASN = contract.I(int64(origin))
			asns = append(asns, int64(origin))
		}
		if prev != 0 {
			e.PreviousOriginASN = contract.I(int64(prev))
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", chq.Err(err)
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		next = httpx.EncodeCursor(last.atMilli, last.prefix, last.kindRaw)
	}
	info := map[int64]asRow{}
	if a.d.Pool != nil {
		if info, err = a.asInfo(ctx, asns); err != nil {
			return nil, "", err
		}
	}
	out := make([]contract.RoutingEventSummary, len(list))
	for i, e := range list {
		if e.OriginASN != nil {
			if as, ok := info[*e.OriginASN]; ok {
				e.OriginName, e.Country = contract.SNE(as.Name), contract.SNE(as.Country)
			}
		}
		out[i] = e.RoutingEventSummary
	}
	return out, next, nil
}

// routingMeta describes what routing data rests on. The perspectives of the
// routing observatory are route collectors and their peer networks, not
// measurement nodes: nodes_reporting counts collectors, asns counts peers.
func (a *API) routingMeta(ctx context.Context, now, from, to time.Time) (contract.Meta, error) {
	m := a.meta(now)
	var newest time.Time
	var buckets, collectors, peers uint64
	err := a.ch.Scan(ctx, `SELECT max(bucket), count(), uniqExact(collector), uniqMerge(peers) FROM routing_stats_1m
		WHERE bucket >= toDateTime(@t_from, 'UTC') AND bucket < toDateTime(@t_to, 'UTC')`,
		[]any{chq.Named("t_from", from.Unix()), chq.Named("t_to", to.Unix())}, &newest, &buckets, &collectors, &peers)
	if err != nil {
		return m, err
	}
	var f contract.Freshness
	if buckets == 0 {
		f = chq.FreshnessOf(now, nil)
	} else {
		f = chq.FreshnessOf(now, &newest)
	}
	cov := chq.CoverageOf(int(collectors), int(peers), 0)
	m.Freshness, m.Coverage = &f, &cov
	return m, nil
}

var routingEventParams = []string{"kind", "severity", "asn", "range", "from", "to", "limit", "cursor"}

func (a *API) routingList(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	now := a.now()
	q := httpx.Q(r)
	rq := routingQuery{Kinds: q.Enums("kind", routingKinds...), Severities: q.Enums("severity", severities...), ASNs: q.Int64s("asn", 1, maxASN)}
	tr := q.Range(now, "7d")
	limit, cursor := q.Page()
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	rq.From, rq.To, rq.Limit = tr.From, tr.To, limit
	if cursor != "" {
		if err := httpx.DecodeCursor(cursor, &rq.CursorAt, &rq.CursorPrefix, &rq.CursorKind); err != nil {
			return httpx.Result{}, err
		}
		rq.HasCursor = true
	}
	list, next, err := a.routingEvents(ctx, rq)
	if err != nil {
		return httpx.Result{}, err
	}
	m, err := a.routingMeta(ctx, now, tr.From, tr.To)
	if err != nil {
		return httpx.Result{}, err
	}
	page := httpx.NextPage(limit, next, nil)
	return httpx.Result{Data: list, Meta: m, Page: &page}, nil
}

var routingStatsParams = []string{"range", "from", "to", "ip_version"}

func (a *API) routingStats(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if !a.ch.Ready() {
		return httpx.Result{}, chq.ErrNotConnected
	}
	now := a.now()
	q := httpx.Q(r)
	tr := q.Range(now, "24h")
	ipv := q.Enum("ip_version", "", "4", "6")
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	res := chq.Pick(tr.From, tr.To, now, chq.MaxPoints)
	step := res.Step()
	tr.From = tr.From.Truncate(step)
	conds := []string{"bucket >= toDateTime(@t_from, 'UTC')", "bucket < toDateTime(@t_to, 'UTC')"}
	args := []any{chq.Named("t_from", tr.From.Unix()), chq.Named("t_to", tr.To.Unix()), chq.Named("step", int64(step/time.Second))}
	if ipv != "" {
		conds = append(conds, "ip_version = @ipv")
		args = append(args, chq.Named("ipv", uint8(ipv[0]-'0')))
	}
	rows, err := a.ch.Query(ctx, `SELECT toStartOfInterval(bucket, toIntervalSecond(@step), 'UTC') AS t, sum(announcements), sum(withdrawals)
		FROM routing_stats_1m WHERE `+strings.Join(conds, " AND ")+` GROUP BY t ORDER BY t LIMIT 1000`, args...)
	if err != nil {
		return httpx.Result{}, err
	}
	defer rows.Close()
	minutes := step.Minutes()
	ann, wd := map[int64]*float64{}, map[int64]*float64{}
	for rows.Next() {
		var t time.Time
		var an, w uint64
		if err := rows.Scan(&t, &an, &w); err != nil {
			return httpx.Result{}, chq.Err(err)
		}
		ann[t.Unix()], wd[t.Unix()] = r2(contract.F(float64(an)/minutes)), r2(contract.F(float64(w)/minutes))
	}
	if err := rows.Err(); err != nil {
		return httpx.Result{}, chq.Err(err)
	}
	m, err := a.routingMeta(ctx, now, tr.From, tr.To)
	if err != nil {
		return httpx.Result{}, err
	}
	data := contract.TimeseriesResponse{Range: tr.Label, Resolution: string(res), Series: []contract.Series{
		{Key: "announcements", Label: "Announcements per minute", Unit: "per_minute", Points: fillSeries(tr, res, ann)},
		{Key: "withdrawals", Label: "Withdrawals per minute", Unit: "per_minute", Points: fillSeries(tr, res, wd)},
	}}
	return httpx.Result{Data: data, Meta: m}, nil
}
