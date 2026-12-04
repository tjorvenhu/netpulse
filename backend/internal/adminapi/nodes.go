package adminapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/rules"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const tagNodes = "Nodes"

var (
	nodeStatuses = []string{"pending", "online", "degraded", "offline", "maintenance", "updating", "quarantined", "revoked", "retired"}
	nodeHealths  = []string{"ok", "measurements_failing", "overloaded", "stale_config", "suspicious", "unknown"}
	networkTypes = []string{"DC", "RES", "MOB", "ENT", "EDU", "UNK"}
	ownerships   = []string{"platform", "community", "enterprise"}
	nodeRoles    = []string{"probe", "anchor"}
	trustLevels  = []string{"pending", "trusted", "reduced", "quarantined", "revoked"}
)

// Heartbeat metrics older than this say nothing about the node now: the live
// fields derived from them are null.
const liveMaxAge = 10 * time.Minute

// Caps of the node list.
const (
	// A filtered total is only counted up to this many rows.
	nodeTotalCap   = 10_000
	exportMaxRows  = 50_000
	exportPageSize = 1000
)

var nodeFilterParams = []string{"q", "status", "health", "country", "asn", "network_type", "ownership", "role", "trust_level", "tag", "version", "group", "ipv6"}

func (a *API) mountNodes(rt *httpx.Router) {
	route(rt, "GET", "/nodes", auth.PermNodesRead, a.listNodes, httpx.Doc{Summary: "List nodes", Tag: tagNodes,
		Query: append(append([]string(nil), nodeFilterParams...), "sort", "limit", "cursor"), Sort: nodeSortValues, SortDefault: nodeSortDefault, Response: []contract.AdminNode{}})
	route(rt, "GET", "/nodes/export.csv", auth.PermNodesRead, a.exportNodes, httpx.Doc{Summary: "Export the filtered node list as CSV (at most 50000 rows)",
		Tag: tagNodes, Query: append(append([]string(nil), nodeFilterParams...), "sort"), Sort: nodeSortValues, SortDefault: nodeSortDefault, Produces: "text/csv"})
	route(rt, "GET", "/nodes/{id}", auth.PermNodesRead, a.getNode, httpx.Doc{Summary: "One node with capabilities, limits, identities, groups and policy trace",
		Tag: tagNodes, Response: contract.AdminNodeDetail{}})
}

// ---------------------------------------------------------------------------
// Filters
// ---------------------------------------------------------------------------

type nodeFilter struct {
	q                                                string
	statuses, healths, networkTypes, ownerships      []string
	roles, trustLevels, tags, versions, countryCodes []string
	asns                                             []int64
	groups                                           []uuid.UUID
	ipv6                                             *bool
}

func parseNodeFilter(q *httpx.Query) nodeFilter {
	return nodeFilter{
		q:            q.String("q"),
		statuses:     q.Enums("status", nodeStatuses...),
		healths:      q.Enums("health", nodeHealths...),
		countryCodes: q.Countries("country"),
		asns:         q.Int64s("asn", 0, 4294967295),
		networkTypes: q.Enums("network_type", networkTypes...),
		ownerships:   q.Enums("ownership", ownerships...),
		roles:        q.Enums("role", nodeRoles...),
		trustLevels:  q.Enums("trust_level", trustLevels...),
		tags:         q.Strings("tag"),
		versions:     q.Strings("version"),
		groups:       q.UUIDs("group"),
		ipv6:         q.Bool("ipv6"),
	}
}

// apply adds the conditions over the nodes row (alias n).
func (f nodeFilter) apply(c *conds) {
	if f.q != "" {
		// The expression is the one of the trigram index nodes_search_trgm.
		cond := `((n.name || ' ' || n.display_name || ' ' || n.as_name || ' ' || n.city) ILIKE ? ESCAPE '\' OR n.public_id = ?`
		args := []any{like(f.q), f.q}
		if id, err := uuid.Parse(f.q); err == nil {
			cond += " OR n.id = ?"
			args = append(args, id)
		}
		if ip, err := netip.ParseAddr(f.q); err == nil {
			cond += " OR n.ipv4 = ? OR n.ipv6 = ?"
			args = append(args, ip, ip)
		}
		c.add(cond+")", args...)
	}
	list := func(expr string, vals []string) {
		if len(vals) > 0 {
			c.add(expr+" = ANY(?)", vals)
		}
	}
	list("n.status", f.statuses)
	list("n.health", f.healths)
	list("n.network_type", f.networkTypes)
	list("n.ownership", f.ownerships)
	list("n.role", f.roles)
	list("n.trust_level", f.trustLevels)
	list("n.agent_version", f.versions)
	if len(f.countryCodes) > 0 {
		c.add("n.country = ANY(?::bpchar[])", f.countryCodes)
	}
	if len(f.asns) > 0 {
		c.add("n.asn = ANY(?)", f.asns)
	}
	if len(f.tags) > 0 {
		c.add("n.tags && ?", f.tags)
	}
	if len(f.groups) > 0 {
		c.add("EXISTS (SELECT 1 FROM node_group_members gm WHERE gm.node_id = n.id AND gm.group_id = ANY(?))", f.groups)
	}
	if f.ipv6 != nil {
		c.add("n.has_ipv6 = ?", *f.ipv6)
	}
}

// ---------------------------------------------------------------------------
// Sorting and keyset pagination
// ---------------------------------------------------------------------------

// nodeSortDef is one sort order of the node list. The expressions are the
// only ones that reach ORDER BY.
//
// Index use (see the migrations):
//   - registered_at: nodes_registered_idx (registered_at DESC, id DESC), in
//     both directions. This is the default.
//   - name: the unique index of nodes.name, in both directions.
//   - last_heartbeat_at, status, country, asn ascending: the single-column
//     index gives the first key, the tie-break on id is an incremental sort.
//     Descending wants NULLS LAST, which a backward scan of those indexes
//     does not give: PostgreSQL then sorts the filtered rows (top-N).
//   - trust_score: no index, top-N sort.
//
// Whatever the order, a page costs the same at any depth: the cursor is the
// sort key of the last row, there is no OFFSET.
type nodeSortDef struct {
	expr     string
	kind     byte // t: timestamp, s: text, i: integer, f: float
	nullable bool
	unique   bool
}

var nodeSorts = map[string]nodeSortDef{
	"registered_at":     {expr: "n.registered_at", kind: 't'},
	"name":              {expr: "n.name", kind: 's', unique: true},
	"last_heartbeat_at": {expr: "n.last_heartbeat_at", kind: 't', nullable: true},
	"status":            {expr: "n.status", kind: 's'},
	"country":           {expr: "n.country", kind: 's', nullable: true},
	"asn":               {expr: "n.asn", kind: 'i', nullable: true},
	"trust_score":       {expr: "n.trust_score", kind: 'f'},
}

const nodeSortDefault = "-registered_at"

// nodeSortValues are the accepted values of ?sort=, for the OpenAPI document.
var nodeSortValues = func() []string {
	fields := make(map[string]httpx.SortField, len(nodeSorts))
	for k := range nodeSorts {
		fields[k] = httpx.SortField{}
	}
	return httpx.Sorts{Fields: fields}.Values()
}()

type nodeSort struct {
	field string
	desc  bool
	def   nodeSortDef
}

func parseNodeSort(q *httpx.Query) nodeSort {
	allowed := make(map[string]string, len(nodeSorts))
	for k, d := range nodeSorts {
		allowed[k] = d.expr
	}
	field, _, desc := q.Sort(nodeSortDefault, allowed)
	return nodeSort{field: field, desc: desc, def: nodeSorts[field]}
}

func (s nodeSort) spec() string {
	if s.desc {
		return "-" + s.field
	}
	return s.field
}

func (s nodeSort) orderBy() string {
	dir := " ASC"
	if s.desc {
		dir = " DESC"
	}
	switch {
	case s.def.unique:
		return s.def.expr + dir
	case s.def.nullable:
		return s.def.expr + dir + " NULLS LAST, n.id" + dir
	}
	return s.def.expr + dir + ", n.id" + dir
}

// newKey returns the scan destination of the sort key of one row.
func (s nodeSort) newKey() any {
	switch s.def.kind {
	case 't':
		return new(*time.Time)
	case 'i':
		return new(*int64)
	case 'f':
		return new(*float64)
	}
	return new(*string)
}

func (s nodeSort) cursor(key any, id uuid.UUID) string {
	var v any
	switch k := key.(type) {
	case **time.Time:
		if *k != nil {
			v = **k
		}
	case **int64:
		if *k != nil {
			v = **k
		}
	case **float64:
		if *k != nil {
			v = **k
		}
	case **string:
		if *k != nil {
			v = **k
		}
	}
	return httpx.EncodeCursor(s.spec(), v, id)
}

// after adds the condition "rows behind the cursor in this sort order".
func (s nodeSort) after(cursor string, c *conds) error {
	bad := httpx.Validation("The cursor is not valid.", httpx.Field("cursor", "must be a next_cursor value returned by this endpoint with the same sort"))
	var spec string
	var raw json.RawMessage
	var id uuid.UUID
	if err := httpx.DecodeCursor(cursor, &spec, &raw, &id); err != nil {
		return err
	}
	if spec != s.spec() {
		return bad
	}
	isNull := strings.TrimSpace(string(raw)) == "null"
	var v any
	if !isNull {
		var err error
		switch s.def.kind {
		case 't':
			var t time.Time
			err, v = json.Unmarshal(raw, &t), &t
		case 'i':
			var n int64
			err, v = json.Unmarshal(raw, &n), &n
		case 'f':
			var f float64
			err, v = json.Unmarshal(raw, &f), &f
		default:
			var str string
			err, v = json.Unmarshal(raw, &str), &str
		}
		if err != nil {
			return bad
		}
	}
	op, e := ">", s.def.expr
	if s.desc {
		op = "<"
	}
	switch {
	case isNull && !s.def.nullable:
		return bad
	case s.def.unique:
		c.add(e+" "+op+" ?", v)
	case !s.def.nullable:
		c.add("("+e+", n.id) "+op+" (?, ?)", v, id)
	case isNull:
		c.add("("+e+" IS NULL AND n.id "+op+" ?)", id)
	default:
		// NULLS LAST in both directions: every row without a value comes
		// after the rows with one.
		c.add("("+e+" "+op+" ? OR ("+e+" = ? AND n.id "+op+" ?) OR "+e+" IS NULL)", v, v, id)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Rows
// ---------------------------------------------------------------------------

const nodeFrom = ` FROM nodes n LEFT JOIN users u ON u.id = n.owner_user_id LEFT JOIN organizations o ON o.id = n.organization_id`

const nodeCols = `n.id, n.name, n.display_name, n.public_id, n.status, n.status_reason, n.health, n.ownership,
	n.owner_user_id, COALESCE(NULLIF(u.display_name, ''), u.email::text), n.organization_id, o.name,
	n.role, n.trust_level, round(n.trust_score::numeric, 2)::float8, n.tags, n.country::text, n.continent::text, n.region_code, n.region_name, n.city,
	n.latitude, n.longitude, round(n.geo_confidence::numeric, 3)::float8, n.geo_source, n.network_type, n.asn, n.as_name, n.isp,
	host(n.ipv4), host(n.ipv6), n.has_ipv4, n.has_ipv6, n.agent_version, n.agent_os, n.agent_os_family, n.agent_arch, n.agent_runtime,
	n.agent_channel, n.profile, n.paused, n.plan_version = n.plan_version_reported, n.registered_at, n.last_heartbeat_at, n.last_result_at,
	n.online_since, n.last_metrics, n.clock_offset_ms`

type nodeRow struct {
	contract.AdminNode
	id uuid.UUID
}

// heartbeatMetrics is the part of protocol.NodeMetrics the list shows.
type heartbeatMetrics struct {
	UptimeSec       *int64   `json:"uptime_sec"`
	CPUPercent      *float64 `json:"cpu_percent"`
	MemoryRSSMB     *float64 `json:"memory_rss_mb"`
	QueueResults    *int64   `json:"queue_results"`
	TrafficBytesDay *int64   `json:"traffic_bytes_day"`
}

func scanNode(row pgx.Row, now time.Time, extra ...any) (nodeRow, error) {
	var (
		n                   nodeRow
		ownerID, orgID      *uuid.UUID
		ownerLabel, orgName *string
		metrics             []byte
		clockOffset         *int64
	)
	dst := append([]any{&n.id, &n.Name, &n.DisplayName, &n.PublicID, &n.Status, &n.StatusReason, &n.Health, &n.Ownership,
		&ownerID, &ownerLabel, &orgID, &orgName,
		&n.Role, &n.TrustLevel, &n.TrustScore, &n.Tags, &n.Country, &n.Continent, &n.RegionCode, &n.RegionName, &n.City,
		&n.Latitude, &n.Longitude, &n.GeoConfidence, &n.GeoSource, &n.NetworkType, &n.ASN, &n.ASName, &n.ISP,
		&n.IPv4, &n.IPv6, &n.HasIPv4, &n.HasIPv6, &n.AgentVersion, &n.AgentOS, &n.AgentOSFamily, &n.AgentArch, &n.AgentRuntime,
		&n.AgentChannel, &n.Profile, &n.Paused, &n.PlanInSync, &n.RegisteredAt, &n.LastHeartbeatAt, &n.LastResultAt,
		&n.OnlineSince, &metrics, &clockOffset}, extra...)
	if err := row.Scan(dst...); err != nil {
		return n, err
	}
	n.ID = n.id.String()
	switch {
	case ownerID != nil && ownerLabel != nil:
		n.Owner = &contract.IDLabel{ID: ownerID.String(), Label: *ownerLabel}
	case orgID != nil && orgName != nil:
		n.Owner = &contract.IDLabel{ID: orgID.String(), Label: *orgName}
	}
	if n.LastHeartbeatAt != nil && now.Sub(n.LastHeartbeatAt.Time) <= liveMaxAge {
		var m heartbeatMetrics
		if json.Unmarshal(metrics, &m) == nil {
			n.Live.UptimeSec, n.Live.CPUPercent, n.Live.MemoryRSSMB = m.UptimeSec, m.CPUPercent, m.MemoryRSSMB
			n.Live.QueueResults, n.Live.TrafficBytesDay = m.QueueResults, m.TrafficBytesDay
		}
		n.Live.ClockOffsetMs = clockOffset
	}
	return n, nil
}

// nodePage reads one page in the given order. next is "" on the last page.
func (a *API) nodePage(ctx context.Context, pool *pgxpool.Pool, f nodeFilter, s nodeSort, cursor string, limit int) (page []nodeRow, next string, err error) {
	c := &conds{}
	f.apply(c)
	if cursor != "" {
		if err := s.after(cursor, c); err != nil {
			return nil, "", err
		}
	}
	rows, err := pool.Query(ctx, `SELECT `+nodeCols+`, `+s.def.expr+nodeFrom+c.where()+` ORDER BY `+s.orderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	now := a.d.Clock()
	var keys []any
	for rows.Next() {
		key := s.newKey()
		n, err := scanNode(rows, now, key)
		if err != nil {
			return nil, "", err
		}
		page, keys = append(page, n), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if len(page) > limit {
		page = page[:limit]
		next = s.cursor(keys[limit-1], page[limit-1].id)
	}
	return page, next, nil
}

// nodeTotal counts the matching nodes where that is cheap: all nodes without
// a filter (one index-only scan), otherwise at most nodeTotalCap rows. nil
// means "more than the cap".
func nodeTotal(ctx context.Context, pool *pgxpool.Pool, f nodeFilter) (*int64, error) {
	c := &conds{}
	f.apply(c)
	var n int64
	if len(c.parts) == 0 {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM nodes`).Scan(&n); err != nil {
			return nil, err
		}
		return &n, nil
	}
	err := pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM nodes n`+c.where()+` LIMIT `+c.arg(nodeTotalCap+1)+`) t`, c.args...).Scan(&n)
	if err != nil {
		return nil, err
	}
	if n > nodeTotalCap {
		return nil, nil
	}
	return &n, nil
}

func (a *API) listNodes(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	f, s := parseNodeFilter(q), parseNodeSort(q)
	if err := q.Err(); err != nil {
		return err
	}
	page, next, err := a.nodePage(r.Context(), pool, f, s, cursor, limit)
	if err != nil {
		return err
	}
	var total *int64
	if cursor == "" {
		if total, err = nodeTotal(r.Context(), pool, f); err != nil {
			return err
		}
	}
	nodes := make([]*contract.AdminNode, len(page))
	for i := range page {
		nodes[i] = &page[i].AdminNode
	}
	if err := a.enrichLive(r.Context(), pool, nodes); err != nil {
		return err
	}
	return httpx.List(w, nodes, a.d.Meta(), httpx.NextPage(limit, next, total))
}

// enrichLive fills the live fields that do not come from the nodes row, for
// the nodes of one page: active assignments from PostgreSQL, throughput and
// error rate from the hourly node rollup. Without ClickHouse the two rates
// stay null.
func (a *API) enrichLive(ctx context.Context, pool *pgxpool.Pool, nodes []*contract.AdminNode) error {
	if len(nodes) == 0 {
		return nil
	}
	byID := make(map[string]*contract.AdminNode, len(nodes))
	ids, uuids := make([]string, len(nodes)), make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		byID[n.ID], ids[i], uuids[i] = n, n.ID, uuid.MustParse(n.ID)
	}
	rows, err := pool.Query(ctx, `SELECT node_id::text, count(*) FROM measurement_assignments WHERE active AND node_id = ANY($1) GROUP BY node_id`, uuids)
	if err != nil {
		return err
	}
	var id string
	var count int
	if _, err := pgx.ForEachRow(rows, []any{&id, &count}, func() error {
		if n := byID[id]; n != nil {
			n.Live.Assignments = count
		}
		return nil
	}); err != nil {
		return err
	}
	if !a.ch.Ready() {
		return nil
	}
	// The rollup has hourly buckets: the window is the running hour plus the
	// one before, and the rate is taken over its real length.
	now := a.d.Clock().UTC()
	from := now.Add(-time.Hour).Truncate(time.Hour)
	minutes := now.Sub(from).Minutes()
	rs, err := a.ch.Query(ctx, `SELECT node_id, countMerge(total), countIfMerge(ok) FROM agg_node_1h
		WHERE node_id IN (SELECT toUUID(arrayJoin(@ids))) AND bucket >= toDateTime(@t_from, 'UTC') GROUP BY node_id`,
		chq.Named("ids", ids), chq.Named("t_from", from.Unix()))
	if err != nil {
		a.d.Logger.Warn("node list: live rates unavailable", "error", err)
		return nil
	}
	defer rs.Close()
	for rs.Next() {
		var nodeID uuid.UUID
		var total, ok uint64
		if err := rs.Scan(&nodeID, &total, &ok); err != nil {
			a.d.Logger.Warn("node list: live rates unavailable", "error", err)
			return nil
		}
		n := byID[nodeID.String()]
		if n == nil || total == 0 || minutes <= 0 {
			continue
		}
		n.Live.MeasurementsPerMin = chq.Round(contract.F(float64(total)/minutes), 2)
		n.Live.ErrorRate = chq.Round(contract.F(1-float64(ok)/float64(total)), 4)
	}
	return nil
}

// ---------------------------------------------------------------------------
// CSV export
// ---------------------------------------------------------------------------

var exportHeader = []string{"id", "name", "display_name", "public_id", "status", "status_reason", "health", "ownership", "owner", "role",
	"trust_level", "trust_score", "tags", "country", "continent", "region_code", "region_name", "city", "latitude", "longitude",
	"network_type", "asn", "as_name", "isp", "ipv4", "ipv6", "has_ipv6", "agent_version", "agent_os", "agent_arch", "agent_runtime",
	"agent_channel", "profile", "paused", "plan_in_sync", "registered_at", "last_heartbeat_at", "last_result_at"}

// csvText protects a text cell against formula injection: a spreadsheet
// evaluates a cell that starts with one of these characters. Numbers the
// server formats itself (coordinates, scores) are not passed through here.
func csvText(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func exportRecord(n *contract.AdminNode) []string {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return csvText(*p)
	}
	num := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	ts := func(t *contract.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	owner, asn := "", ""
	if n.Owner != nil {
		owner = csvText(n.Owner.Label)
	}
	if n.ASN != nil {
		asn = strconv.FormatInt(*n.ASN, 10)
	}
	return []string{n.ID, csvText(n.Name), csvText(n.DisplayName), csvText(n.PublicID), n.Status, csvText(n.StatusReason), n.Health, n.Ownership, owner, n.Role,
		n.TrustLevel, strconv.FormatFloat(n.TrustScore, 'f', -1, 64), csvText(strings.Join(n.Tags, ";")), str(n.Country), str(n.Continent),
		csvText(n.RegionCode), csvText(n.RegionName), csvText(n.City), num(n.Latitude), num(n.Longitude),
		n.NetworkType, asn, csvText(n.ASName), csvText(n.ISP), str(n.IPv4), str(n.IPv6), strconv.FormatBool(n.HasIPv6), csvText(n.AgentVersion),
		csvText(n.AgentOS), csvText(n.AgentArch), csvText(n.AgentRuntime), csvText(n.AgentChannel), n.Profile, strconv.FormatBool(n.Paused),
		strconv.FormatBool(n.PlanInSync), n.RegisteredAt.UTC().Format(time.RFC3339), ts(n.LastHeartbeatAt), ts(n.LastResultAt)}
}

func (a *API) exportNodes(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	f, s := parseNodeFilter(q), parseNodeSort(q)
	if err := q.Err(); err != nil {
		return err
	}
	// The first page is read before the status line is written, so that a
	// database error is still a problem response.
	page, next, err := a.nodePage(r.Context(), pool, f, s, "", exportPageSize)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="nodes-`+a.d.Clock().UTC().Format("20060102-150405")+`.csv"`)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Export-Row-Limit", strconv.Itoa(exportMaxRows))
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	if err := cw.Write(exportHeader); err != nil {
		return nil
	}
	rc := http.NewResponseController(w)
	written := 0
	for {
		for i := range page {
			if written == exportMaxRows {
				break
			}
			if err := cw.Write(exportRecord(&page[i].AdminNode)); err != nil {
				return nil
			}
			written++
		}
		cw.Flush()
		_ = rc.Flush()
		if next == "" || written == exportMaxRows || cw.Error() != nil {
			return nil
		}
		// Pages are separate statements: a slow client does not hold a
		// database connection while it reads.
		if page, next, err = a.nodePage(r.Context(), pool, f, s, next, exportPageSize); err != nil {
			if !errors.Is(err, context.Canceled) {
				a.d.Logger.Error("node export aborted", "error", err, "rows", written)
			}
			return nil
		}
	}
}

// ---------------------------------------------------------------------------
// Detail
// ---------------------------------------------------------------------------

func (a *API) getNode(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Node")
	if err != nil {
		return err
	}
	d, err := a.nodeDetail(r.Context(), pool, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, d, a.d.Meta())
}

func (a *API) nodeDetail(ctx context.Context, pool *pgxpool.Pool, id uuid.UUID) (*contract.AdminNodeDetail, error) {
	var (
		d          contract.AdminNodeDetail
		autoUpdate bool
	)
	n, err := scanNode(pool.QueryRow(ctx, `SELECT `+nodeCols+`, n.capabilities, n.local_limits, n.prefix_v4::text, n.prefix_v6::text, n.timezone,
			n.geo_accuracy_km, n.location_override, n.plan_version, n.plan_version_reported, n.plan_generated_at, n.agent_auto_update`+
		nodeFrom+` WHERE n.id = $1`, id), a.d.Clock(),
		&d.Capabilities, &d.LocalLimits, &d.PrefixV4, &d.PrefixV6, &d.Timezone, &d.GeoAccuracyKm, &d.LocationOverride,
		&d.PlanVersion, &d.PlanVersionReported, &d.PlanGeneratedAt, &autoUpdate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("Node")
	}
	if err != nil {
		return nil, err
	}
	d.AdminNode = n.AdminNode
	if err := a.enrichLive(ctx, pool, []*contract.AdminNode{&d.AdminNode}); err != nil {
		return nil, err
	}
	var caps struct {
		Missing map[string]string `json:"missing"`
	}
	_ = json.Unmarshal(d.Capabilities, &caps)
	d.MissingCapabilities = caps.Missing

	rows, err := pool.Query(ctx, `SELECT id::text, fingerprint, created_at, last_used_at, revoked_at FROM node_identities
		WHERE node_id = $1 ORDER BY created_at DESC, id DESC LIMIT 50`, id)
	if err != nil {
		return nil, err
	}
	if d.Identities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.NodeIdentity, error) {
		var i contract.NodeIdentity
		return i, row.Scan(&i.ID, &i.Fingerprint, &i.CreatedAt, &i.LastUsedAt, &i.RevokedAt)
	}); err != nil {
		return nil, err
	}
	rows, err = pool.Query(ctx, `SELECT name, valid_from, valid_to, reason FROM node_name_history WHERE node_id = $1 ORDER BY valid_from DESC, id DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	if d.NameHistory, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.NodeNameEntry, error) {
		var e contract.NodeNameEntry
		return e, row.Scan(&e.Name, &e.ValidFrom, &e.ValidTo, &e.Reason)
	}); err != nil {
		return nil, err
	}
	rows, err = pool.Query(ctx, `SELECT g.id::text, g.name, m.source FROM node_group_members m JOIN node_groups g ON g.id = m.group_id
		WHERE m.node_id = $1 ORDER BY g.name, g.id`, id)
	if err != nil {
		return nil, err
	}
	if d.Groups, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (contract.NodeGroupRef, error) {
		var g contract.NodeGroupRef
		return g, row.Scan(&g.ID, &g.Name, &g.Source)
	}); err != nil {
		return nil, err
	}
	if d.PolicyTrace, err = PolicyTrace(ctx, pool, id); err != nil {
		return nil, err
	}
	d.EffectiveLimits = effectiveLimits(d.LocalLimits, d.PolicyTrace)

	d.Trust = contract.NodeTrust{Score: d.TrustScore, Level: d.TrustLevel, Components: map[string]float64{}}
	var components []byte
	err = pool.QueryRow(ctx, `SELECT computed_at, components FROM node_trust_scores WHERE node_id = $1 ORDER BY computed_at DESC LIMIT 1`, id).
		Scan(&d.Trust.ComputedAt, &components)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		_ = json.Unmarshal(components, &d.Trust.Components)
	}

	d.Update = contract.NodeUpdate{Installed: d.AgentVersion, Channel: d.AgentChannel, AutoUpdate: autoUpdate}
	rows, err = pool.Query(ctx, `SELECT version FROM agent_releases WHERE channel = $1 AND status = 'available' ORDER BY released_at DESC LIMIT 50`, d.AgentChannel)
	if err != nil {
		return nil, err
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	// Without a comparable installed version it is not known whether a
	// release is newer: available stays null.
	best := d.AgentVersion
	for _, v := range versions {
		if c, ok := rules.CompareVersions(v, best); ok && c > 0 {
			best = v
		}
	}
	if best != d.AgentVersion {
		d.Update.Available = &best
	}
	return &d, nil
}

// effectiveLimits combines the limits the operator set on the host with the
// limits of the policies: for every max_* setting the smaller value counts,
// because the controller can never raise a local limit. A local limit of 0
// means "not set".
func effectiveLimits(local contract.Object, trace []contract.PolicyTraceItem) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(local, &out)
	for _, item := range trace {
		if !strings.HasPrefix(item.Setting, "max_") {
			continue
		}
		raw, _ := item.Value.(json.RawMessage)
		var policy float64
		if json.Unmarshal(raw, &policy) != nil {
			continue
		}
		if own, ok := out[item.Setting].(float64); ok && own > 0 && own < policy {
			continue
		}
		out[item.Setting] = policy
	}
	return out
}
