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
)

const maxASN = 4294967295

type networkRow struct {
	contract.NetworkSummary
	website, rir string
	peeringDB    *int64
	providerID   *uuid.UUID
}

const networkColumns = `a.asn, a.name, a.org_name, a.country::text, a.network_type, a.prefixes_v4, a.prefixes_v6, a.website, a.rir, a.peeringdb_id, a.provider_id`

func scanNetwork(row pgx.CollectableRow) (networkRow, error) {
	var n networkRow
	err := row.Scan(&n.ASN, &n.Name, &n.OrgName, &n.Country, &n.NetworkType, &n.PrefixesV4, &n.PrefixesV6, &n.website, &n.rir, &n.peeringDB, &n.providerID)
	return n, err
}

// networkStats fills the measured values of networks from the rollups of the
// last hour (measurements made by nodes in the network).
func (a *API) networkStats(ctx context.Context, now time.Time, view *nodeView, list []networkRow) (chq.Row, error) {
	if len(list) == 0 {
		return chq.Row{}, nil
	}
	asns := make([]int64, len(list))
	for i, n := range list {
		asns[i] = n.ASN
	}
	f := chq.Filter{ASNs: asnFilter(asns)}
	res, from, to := window(now, statsWindow)
	rows, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{chq.DimASN}, Limit: len(list) + 10})
	if err != nil {
		return chq.Row{}, err
	}
	total, err := a.ch.One(ctx, res, from, to, f, false)
	if err != nil {
		return chq.Row{}, err
	}
	by := map[int64]chq.Row{}
	for _, r := range rows {
		by[int64(r.ASN)] = r
	}
	for i := range list {
		n := numbersOf(by[list[i].ASN], true)
		list[i].State, list[i].MedianLatencyMs, list[i].LossPct = n.State, n.P50, n.Loss
		if as := view.ASNs[list[i].ASN]; as != nil {
			list[i].NodesOnline = as.Online
		}
	}
	return total, nil
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

var networkListParams = []string{"q", "limit", "cursor"}

func (a *API) networks(ctx context.Context, r *http.Request) (httpx.Result, error) {
	if err := a.needBoth(); err != nil {
		return httpx.Result{}, err
	}
	q := httpx.Q(r)
	search := q.String("q")
	limit, cursor := q.Page()
	if err := q.Err(); err != nil {
		return httpx.Result{}, err
	}
	online := `coalesce((SELECT count(*) FROM nodes n WHERE n.asn = a.asn AND n.status IN ('online', 'degraded')), 0)`
	var conds []string
	var args []any
	if search != "" {
		asn, _ := strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(search), "AS"), 10, 64)
		args = append(args, likePattern(search), asn)
		conds = append(conds, `(a.name ILIKE $1 OR a.org_name ILIKE $1 OR a.asn = $2)`)
	}
	if cursor != "" {
		var n, asn int64
		if err := httpx.DecodeCursor(cursor, &n, &asn); err != nil {
			return httpx.Result{}, err
		}
		args = append(args, n, asn)
		conds = append(conds, fmt.Sprintf(`(%s < $%d OR (%s = $%d AND a.asn > $%d))`, online, len(args)-1, online, len(args)-1, len(args)))
	}
	sql := `SELECT ` + networkColumns + ` FROM autonomous_systems a`
	if len(conds) > 0 {
		sql += ` WHERE ` + strings.Join(conds, " AND ")
	}
	sql += ` ORDER BY ` + online + ` DESC, a.asn ASC` + fmt.Sprintf(` LIMIT %d`, limit+1)
	rows, err := a.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return httpx.Result{}, fmt.Errorf("publicapi: list networks: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanNetwork)
	if err != nil {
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
	total, err := a.networkStats(ctx, now, view, list)
	if err != nil {
		return httpx.Result{}, err
	}
	out := make([]contract.NetworkSummary, len(list))
	for i, n := range list {
		out[i] = n.NetworkSummary
	}
	next := ""
	if more {
		// The cursor carries the count the page was sorted by. The fleet view
		// may be a few seconds older than the SQL count, so read it from SQL.
		var n int64
		if err := a.d.Pool.QueryRow(ctx, `SELECT `+online+` FROM autonomous_systems a WHERE a.asn = $1`, list[limit-1].ASN).Scan(&n); err != nil {
			return httpx.Result{}, fmt.Errorf("publicapi: network cursor: %w", err)
		}
		next = httpx.EncodeCursor(n, list[limit-1].ASN)
	}
	m, err := a.aggMeta(ctx, now, total.Coverage())
	if err != nil {
		return httpx.Result{}, err
	}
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
	total, err := a.networkStats(ctx, now, view, list)
	if err != nil {
		return httpx.Result{}, err
	}
	d := contract.NetworkDetail{NetworkSummary: list[0].NetworkSummary, Website: n.website, RIR: n.rir}
	if n.peeringDB != nil {
		d.PeeringDBURL = contract.S("https://www.peeringdb.com/net/" + strconv.FormatInt(*n.peeringDB, 10))
	}

	f := chq.Filter{ASNs: []uint32{uint32(asn)}}
	res, from, to := window(now, statsWindow)
	versions, err := a.ch.Aggregate(ctx, chq.Query{Res: res, From: from, To: to, Filter: f, GroupBy: []chq.Dim{chq.DimIPVersion}, Limit: 10})
	if err != nil {
		return httpx.Result{}, err
	}
	for _, row := range versions {
		nums := numbersOf(row, true)
		d.ByIPVersion = append(d.ByIPVersion, contract.IPVersionStat{IPVersion: row.IPVersion, MedianLatencyMs: nums.P50, SuccessRate: nums.SuccessRate, Nodes: row.Nodes})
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
	return httpx.Result{Data: d, Meta: m}, nil
}
