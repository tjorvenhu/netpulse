package publicapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

const maxASN = 4294967295

type networkRow struct {
	contract.NetworkSummary
	website, rir string
	peeringDB    *int64
	providerID   *uuid.UUID
}

const networkColumns = `a.asn, a.name, a.org_name, a.country::text, a.network_type, a.prefixes_v4, a.prefixes_v6, a.website, a.rir, a.peeringdb_id, a.provider_id`

func scanNetworkKeyed(row pgx.Row, extra ...any) (networkRow, error) {
	var n networkRow
	err := row.Scan(append([]any{&n.ASN, &n.Name, &n.OrgName, &n.Country, &n.NetworkType, &n.PrefixesV4, &n.PrefixesV6, &n.website, &n.rir, &n.peeringDB, &n.providerID}, extra...)...)
	return n, err
}

func scanNetwork(row pgx.CollectableRow) (networkRow, error) {
	var n networkRow
	err := row.Scan(&n.ASN, &n.Name, &n.OrgName, &n.Country, &n.NetworkType, &n.PrefixesV4, &n.PrefixesV6, &n.website, &n.rir, &n.peeringDB, &n.providerID)
	return n, err
}

// networkStats fills the measured values of networks from the rollups of the
// last hour (measurements made by nodes in the network). A network the gate
// withholds is marked as suppressed, with no count and no numbers. The
// second result is the number of such networks.
func (a *API) networkStats(ctx context.Context, now time.Time, view *nodeView, list []networkRow) (chq.Row, int, error) {
	if len(list) == 0 {
		return chq.Row{}, 0, nil
	}
	asns := make([]int64, len(list))
	for i, n := range list {
		asns[i] = n.ASN
	}
	f := chq.Filter{ASNs: asnFilter(asns)}
	res, from, to := window(now, statsWindow)
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{chq.DimASN}, Limit: len(list) + 10})
	if err != nil {
		return chq.Row{}, 0, err
	}
	total, err := a.ch.One(ctx, res, from, to, f, false)
	if err != nil {
		return chq.Row{}, 0, err
	}
	by := map[int64]chq.Row{}
	for _, r := range rows {
		by[int64(r.ASN)] = r
	}
	withheld := 0
	for i := range list {
		key := privacy.ASN(list[i].ASN)
		if !view.Gate.Allows(key) {
			list[i].State, list[i].Suppressed = contract.StateInsufficient, true
			withheld++
			continue
		}
		n := gatedNumbers(view.Gate, key, by[list[i].ASN], true)
		list[i].State, list[i].MedianLatencyMs, list[i].LossPct = n.State, n.P50, n.Loss
		if as := view.ASNs[list[i].ASN]; as != nil {
			list[i].NodesOnline = as.Online
		}
	}
	return total, withheld, nil
}

// onlineOrderSQL is the number of online nodes of network a.asn as the list
// sorts and pages by it. A network the gate would withhold sorts as 0: the
// order and the cursor must not carry the count either.
func onlineOrderSQL(k int, cutoff time.Time) string {
	return fmt.Sprintf(`coalesce((SELECT CASE
			WHEN count(*) FILTER (WHERE NOT g.platform) = 0
				OR (count(*) FILTER (WHERE NOT g.platform) >= %[1]d AND count(DISTINCT g.operator) FILTER (WHERE NOT g.platform) >= %[1]d)
			THEN count(*) FILTER (WHERE g.online) ELSE 0 END
		FROM (SELECT %[2]s AS platform, %[3]s AS operator, n.status IN ('online', 'degraded') AS online
			FROM nodes n WHERE n.asn = a.asn AND %[4]s) g), 0)`,
		k, privacy.PlatformSQL("n"), privacy.OperatorSQL("n"),
		privacy.MemberSQL("n", "'"+cutoff.UTC().Format(time.RFC3339Nano)+"'::timestamptz"))
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

var networkListParams = []string{"q", "sort", "limit", "cursor"}

// networkSorts is the whitelist of ?sort= on GET /networks. online is the
// expression of onlineOrderSQL: a network the gate withholds sorts as 0
// online nodes, so neither the order nor the cursor carries its count. The
// measured values (state, latency, loss) come from ClickHouse after paging
// and cannot be sorted on.
//
// The tie-breaker is the negated AS number: the default order (most nodes
// online first) keeps ties in ascending AS number as before.
func networkSorts(online string) httpx.Sorts {
	return httpx.Sorts{
		Fields: map[string]httpx.SortField{
			"nodes_online": {Expr: online, Kind: httpx.KeyInt},
			"asn":          {Expr: "a.asn", Kind: httpx.KeyInt},
			"name":         {Expr: "a.name", Kind: httpx.KeyText},
			"country":      {Expr: "a.country::text", Kind: httpx.KeyText, Nullable: true},
			"network_type": {Expr: "a.network_type", Kind: httpx.KeyText},
			"prefixes_v4":  {Expr: "a.prefixes_v4", Kind: httpx.KeyInt, Nullable: true},
			"prefixes_v6":  {Expr: "a.prefixes_v6", Kind: httpx.KeyInt, Nullable: true},
		},
		Default: "-nodes_online",
		ID:      "(-a.asn)",
		IDKind:  httpx.KeyInt,
	}
}

// networkSortDoc documents networkSorts in the OpenAPI document.
var networkSortDoc = networkSorts("")

func (a *API) networks(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	q := httpx.Q(r)
	search := q.String("q")
	limit, cursor := q.Page()
	online := onlineOrderSQL(a.d.Options.MinGroup, a.now().Add(-privacy.MemberWindow))
	k := q.Keyset(networkSorts(online))
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	var conds []string
	var args []any
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1)
		}
		conds = append(conds, cond)
	}
	if search != "" {
		asn, _ := strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(search), "AS"), 10, 64)
		p := likePattern(search)
		add(`(a.name ILIKE ? OR a.org_name ILIKE ? OR a.asn = ?)`, p, p, asn)
	}
	if cursor != "" {
		if err := k.After(cursor, add); err != nil {
			return httpx.Result{}, err
		}
	}
	sql := `SELECT ` + networkColumns + `, ` + k.Expr() + ` FROM autonomous_systems a`
	if len(conds) > 0 {
		sql += ` WHERE ` + strings.Join(conds, " AND ")
	}
	sql += ` ORDER BY ` + k.OrderBy() + fmt.Sprintf(` LIMIT %d`, limit+1)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: list networks: %w", err)
	}
	var list []networkRow
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		n, err := scanNetworkKeyed(rows, key)
		if err != nil {
			rows.Close()
			return httpx.Result{}, fmt.Errorf("publicapi: list networks: %w", err)
		}
		list, keys = append(list, n), append(keys, key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: list networks: %w", err)
	}
	more := len(list) > limit
	if more {
		list = list[:limit]
	}
	now := a.now()
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	total, withheld, err := a.networkStats(ctx, now, view, list)
	if err != nil {
		return httpx.Result{}, err
	}
	out := make([]contract.NetworkSummary, len(list))
	for i, n := range list {
		out[i] = n.NetworkSummary
	}
	next := ""
	if more {
		// The cursor carries the key the page was sorted by, as SQL computed
		// it: the fleet view may be a few seconds older.
		next = k.Cursor(keys[limit-1], -list[limit-1].ASN)
	}
	m, err := a.aggMeta(ctx, now, total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, view.Gate.K(), withheld)
	page := httpx.NextPage(limit, next, nil)
	return httpx.Result{Data: out, Meta: m, Page: &page}, nil
}

func (a *API) networkDetail(ctx context.Context, r *http.Request) (httpx.Result, error) {
	raw := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(r.PathValue("asn"))), "AS")
	asn, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || asn < 1 || asn > maxASN {
		return httpx.Result{}, httpx.Validation("Invalid AS number.", httpx.Field("asn", "must be an AS number between 1 and 4294967295"))
	}
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	rows, err := a.d.Pool.Query(ctx, `SELECT `+networkColumns+` FROM autonomous_systems a WHERE a.asn = $1`, asn)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: network: %w", err)
	}
	n, err := pgx.CollectExactlyOneRow(rows, scanNetwork)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Result{}, httpx.NotFound("Network")
	}
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: network: %w", err)
	}
	now := a.now()
	view, err := a.nodeView(ctx)
	if err != nil {
		return httpx.Result{}, err
	}
	list := []networkRow{n}
	total, withheld, err := a.networkStats(ctx, now, view, list)
	if err != nil {
		return httpx.Result{}, err
	}
	suppressed := withheld > 0
	if suppressed {
		// meta.coverage would count the nodes of the network.
		total = chq.Row{}
	}
	d := contract.NetworkDetail{NetworkSummary: list[0].NetworkSummary, Website: n.website, RIR: n.rir}
	if n.peeringDB != nil {
		d.PeeringDBURL = contract.S("https://www.peeringdb.com/net/" + strconv.FormatInt(*n.peeringDB, 10))
	}

	f := chq.Filter{ASNs: []uint32{uint32(asn)}}
	res, from, to := window(now, statsWindow)
	if !suppressed {
		versions, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{chq.DimIPVersion}, Limit: 10})
		if err != nil {
			return httpx.Result{}, err
		}
		for _, row := range versions {
			if !view.Gate.AllowsMeasured(privacy.ASN(asn), row.Nodes) {
				withheld++
				continue
			}
			nums := numbersOf(row, true)
			d.ByIPVersion = append(d.ByIPVersion, contract.IPVersionStat{IPVersion: row.IPVersion, MedianLatencyMs: nums.P50, SuccessRate: nums.SuccessRate, Nodes: row.Nodes})
		}
	}
	sort.Slice(d.ByIPVersion, func(i, j int) bool { return d.ByIPVersion[i].IPVersion < d.ByIPVersion[j].IPVersion })

	if d.RoutingEvents, _, err = a.routingEvents(ctx, routingQuery{From: now.Add(-30 * day), To: now, ASNs: []int64{asn}, Limit: 20}); err != nil {
		return httpx.Result{}, err
	}
	if d.Incidents, err = a.queryIncidents(ctx, "$1 = ANY(i.affected_asns)", incidentByStart, 20, asn); err != nil {
		return httpx.Result{}, err
	}
	erows, err := a.d.Pool.Query(ctx, `SELECT e.kind, e.name, e.slug::text FROM infrastructure_entities e
		WHERE e.active AND (e.asn = $1 OR ($2::uuid IS NOT NULL AND e.provider_id = $2)) ORDER BY e.kind, e.name LIMIT 50`, asn, n.providerID)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: network entities: %w", err)
	}
	d.RelatedEntities, err = pgx.CollectRows(erows, func(row pgx.CollectableRow) (contract.RelatedEntity, error) {
		var e contract.RelatedEntity
		var slug string
		err := row.Scan(&e.Kind, &e.Name, &slug)
		if e.Kind == "ixp" {
			e.Href = contract.S("/ixps/" + slug)
		}
		return e, err
	})
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: network entities: %w", err)
	}
	// Scoped to one network: its nodes are the perspectives that exist.
	cov := total.Coverage()
	m, err := a.aggMeta(ctx, now, cov)
	if err != nil {
		return httpx.Result{}, err
	}
	withholding(&m, view.Gate.K(), withheld)
	return httpx.Result{Data: d, Meta: m}, nil
}
