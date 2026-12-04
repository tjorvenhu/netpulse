package trust

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/protocol"
)

// nodeRow is what the engine reads of a node in service.
type nodeRow struct {
	ID              uuid.UUID
	Name            string
	Status          string
	Level           string
	Health          string
	Ownership       string
	ASN             int64
	Country         string
	Loc             *Point
	NetworkType     string
	Prefix24        string
	Prefix48        string
	HasIPv4         bool
	AgentVersion    string
	Channel         string
	OS              string
	OSFamily        string
	Arch            string
	Runtime         string
	ProtocolVersion int
	Types           []string
	CPUCores        int
	MemoryMB        int
	RegisteredAt    time.Time
	FirstResultAt   *time.Time
	Score           float64
	LastHeartbeatAt *time.Time
	UptimeSec       *int64 // uptime_sec of the last heartbeat, nil when not reported
}

type stateRow struct {
	EvaluatedAt     time.Time
	BelowDemote     int
	BelowQuarantine int
	StandardSince   *time.Time
	HistoryAt       *time.Time
	Sybil           string
}

type targetRow struct {
	Loc     *Point
	Anycast bool
}

// excludedErrorClasses say nothing about the network: the node refused or
// could not run the measurement.
var excludedErrorClasses = []string{
	string(protocol.ErrBlockedByPolicy), string(protocol.ErrLocalLimit), string(protocol.ErrUnsupported),
	string(protocol.ErrExpired), string(protocol.ErrInvalidParams),
}

func (e *Engine) loadNodes(ctx context.Context) ([]nodeRow, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT id, name, status, trust_level, health, ownership, COALESCE(asn, 0), COALESCE(country, ''),
		       latitude, longitude, network_type,
		       CASE WHEN ipv4 IS NOT NULL AND family(ipv4) = 4 THEN network(set_masklen(ipv4, 24))::text ELSE '' END,
		       CASE WHEN ipv6 IS NOT NULL AND family(ipv6) = 6 THEN network(set_masklen(ipv6, 48))::text ELSE '' END,
		       has_ipv4, agent_version, agent_channel, agent_os, agent_os_family, agent_arch, agent_runtime,
		       protocol_version, capabilities, registered_at, first_result_at, trust_score, last_heartbeat_at,
		       CASE WHEN jsonb_typeof(last_metrics->'uptime_sec') = 'number' THEN (last_metrics->>'uptime_sec')::numeric::bigint END
		FROM nodes
		WHERE status NOT IN ('revoked', 'retired') AND trust_level <> 'revoked'
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("trust: load nodes: %w", err)
	}
	defer rows.Close()
	var out []nodeRow
	for rows.Next() {
		var n nodeRow
		var lat, lon *float64
		var caps []byte
		var score float32
		if err := rows.Scan(&n.ID, &n.Name, &n.Status, &n.Level, &n.Health, &n.Ownership, &n.ASN, &n.Country,
			&lat, &lon, &n.NetworkType, &n.Prefix24, &n.Prefix48, &n.HasIPv4, &n.AgentVersion, &n.Channel,
			&n.OS, &n.OSFamily, &n.Arch, &n.Runtime, &n.ProtocolVersion, &caps, &n.RegisteredAt, &n.FirstResultAt, &score,
			&n.LastHeartbeatAt, &n.UptimeSec); err != nil {
			return nil, fmt.Errorf("trust: scan node: %w", err)
		}
		if lat != nil && lon != nil {
			n.Loc = &Point{*lat, *lon}
		}
		n.Score = float64(score)
		var c protocol.Capabilities
		if len(caps) > 0 && json.Unmarshal(caps, &c) == nil {
			for _, t := range c.Types {
				n.Types = append(n.Types, string(t))
			}
			n.CPUCores, n.MemoryMB = c.CPUCores, c.MemoryMB
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (e *Engine) loadState(ctx context.Context) (map[uuid.UUID]stateRow, error) {
	rows, err := e.pool.Query(ctx, `SELECT node_id, evaluated_at, below_demote_runs, below_quarantine_runs, standard_since, history_at, sybil FROM node_trust_state`)
	if err != nil {
		return nil, fmt.Errorf("trust: load state: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]stateRow{}
	for rows.Next() {
		var id uuid.UUID
		var s stateRow
		if err := rows.Scan(&id, &s.EvaluatedAt, &s.BelowDemote, &s.BelowQuarantine, &s.StandardSince, &s.HistoryAt, &s.Sybil); err != nil {
			return nil, fmt.Errorf("trust: scan state: %w", err)
		}
		out[id] = s
	}
	return out, rows.Err()
}

// loadManualDecisions returns when an operator last approved a node or
// released it from quarantine. Evidence from before that decision does not
// count against the node in the rules.
func (e *Engine) loadManualDecisions(ctx context.Context, since time.Time) (map[uuid.UUID]time.Time, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT entity_id, max(at) FROM audit_logs
		WHERE entity_type = 'node' AND action IN ('node.approve', 'node.release_quarantine') AND at >= $1
		GROUP BY entity_id`, since)
	if err != nil {
		return nil, fmt.Errorf("trust: load operator decisions: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("trust: scan operator decision: %w", err)
		}
		if u, err := uuid.Parse(id); err == nil {
			out[u] = at
		}
	}
	return out, rows.Err()
}

// loadTargets returns the location of every target and the set of reference
// targets: approved and enabled targets of category reference or anchor, and
// targets measured through plans of bucket global_reference.
func (e *Engine) loadTargets(ctx context.Context, since time.Time) (map[uuid.UUID]targetRow, []string, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT t.id, t.latitude, t.longitude, t.anycast,
		       (t.category IN ('reference', 'anchor') AND t.status = 'approved' AND t.enabled AND t.merged_into IS NULL)
		       OR EXISTS (SELECT 1 FROM measurement_assignments a WHERE a.target_id = t.id AND a.bucket = 'global_reference'
		                  AND (a.active OR a.updated_at >= $1))
		FROM targets t`, since)
	if err != nil {
		return nil, nil, fmt.Errorf("trust: load targets: %w", err)
	}
	defer rows.Close()
	all := map[uuid.UUID]targetRow{}
	var refs []string
	for rows.Next() {
		var id uuid.UUID
		var lat, lon *float64
		var t targetRow
		var ref bool
		if err := rows.Scan(&id, &lat, &lon, &t.Anycast, &ref); err != nil {
			return nil, nil, fmt.Errorf("trust: scan target: %w", err)
		}
		if lat != nil && lon != nil {
			t.Loc = &Point{*lat, *lon}
		}
		all[id] = t
		if ref {
			refs = append(refs, id.String())
		}
	}
	return all, refs, rows.Err()
}

// networkHistory counts per node, for its main address family, the rows of
// node_networks and the ASN changes since since.
func (e *Engine) networkHistory(ctx context.Context, since time.Time) (map[uuid.UUID][2]int, error) {
	rows, err := e.pool.Query(ctx, `
		WITH h AS (
			SELECT nn.node_id, nn.observed_at, nn.asn,
			       lag(nn.asn) OVER (PARTITION BY nn.node_id, nn.ip_version ORDER BY nn.observed_at, nn.id) AS prev
			FROM node_networks nn JOIN nodes n ON n.id = nn.node_id
			WHERE nn.ip_version = CASE WHEN n.has_ipv4 OR NOT n.has_ipv6 THEN 4 ELSE 6 END
		)
		SELECT node_id, count(*), count(*) FILTER (WHERE prev IS NOT NULL AND asn IS NOT NULL AND asn <> prev)
		FROM h WHERE observed_at >= $1 GROUP BY node_id`, since)
	if err != nil {
		return nil, fmt.Errorf("trust: network history: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][2]int{}
	for rows.Next() {
		var id uuid.UUID
		var addr, asn int
		if err := rows.Scan(&id, &addr, &asn); err != nil {
			return nil, fmt.Errorf("trust: scan network history: %w", err)
		}
		out[id] = [2]int{addr, asn}
	}
	return out, rows.Err()
}

func (e *Engine) loadReleases(ctx context.Context) ([]Release, error) {
	rows, err := e.pool.Query(ctx, `SELECT version, channel, status = 'withdrawn', released_at FROM agent_releases`)
	if err != nil {
		return nil, fmt.Errorf("trust: load releases: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Release, error) {
		var rel Release
		err := r.Scan(&rel.Version, &rel.Channel, &rel.Withdrawn, &rel.ReleasedAt)
		return rel, err
	})
}

// platformIncidentOpen reports an open incident of the measurement
// infrastructure. While one is open no level changes automatically.
func (e *Engine) platformIncidentOpen(ctx context.Context) (bool, error) {
	var open bool
	err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM incidents
		WHERE category = 'measurement_infrastructure' AND status NOT IN ('resolved', 'false_positive'))`).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("trust: platform incidents: %w", err)
	}
	return open, nil
}

// recentAutoQuarantines counts the quarantines the engine made since since.
func (e *Engine) recentAutoQuarantines(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := e.pool.QueryRow(ctx, `SELECT count(*) FROM node_trust_scores
		WHERE level = 'quarantined' AND previous_level NOT IN ('', 'quarantined') AND rule <> '' AND computed_at >= $1`, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("trust: recent quarantines: %w", err)
	}
	return n, nil
}

// lookup is a pair of arrays for a ClickHouse lookup with indexOf and
// arrayElement. The first entry is a placeholder so that the arrays are
// never empty (an empty literal has no type); its value is the default.
type lookup[V any] struct {
	keys []string
	vals []V
}

func newLookup[V any](def V) *lookup[V] {
	return &lookup[V]{keys: []string{"-"}, vals: []V{def}}
}

func (l *lookup[V]) add(k string, v V) {
	l.keys = append(l.keys, k)
	l.vals = append(l.vals, v)
}

func pairKey(node, target string) string { return node + "|" + target }

// queryAgreement classifies the reference windows of every node. Peers are
// rows of other nodes that carried node_trust = 'trusted' when they were
// written. since holds, per node, the Unix second from which the node's own
// windows count; floors holds the latency floor of node and target pairs
// whose fastest result was below it.
func (e *Engine) queryAgreement(ctx context.Context, from, to time.Time, refs []string, since *lookup[int64],
	floors *lookup[float64], cfg Config) (map[uuid.UUID][]WindowClass, error) {
	out := map[uuid.UUID][]WindowClass{}
	if len(refs) == 0 {
		return out, nil
	}
	win := int64(cfg.ReferenceWindow / time.Second)
	if win <= 0 {
		win = 300
	}
	sql := `
		WITH per AS (
			SELECT target_id, type, ip_version, toStartOfInterval(started_at, INTERVAL ` + fmt.Sprint(win) + ` SECOND) AS w, node_id,
			       any(node_asn) AS asn, max(node_trust = 'trusted') AS trusted,
			       count() AS n, countIf(success = 1) AS ok, minIf(latency_ms, success = 1) AS minlat
			FROM measurements
			WHERE started_at >= ? AND started_at < ? AND target_id IN (SELECT toUUID(arrayJoin(?)))
			  AND NOT has(?, error_class)
			GROUP BY target_id, type, ip_version, w, node_id
		),
		win AS (
			SELECT target_id, type, ip_version, w, countIf(trusted = 1) AS tnodes,
			       uniqExactIf(asn, trusted = 1 AND asn != 0) AS tasns,
			       sumIf(n, trusted = 1) AS tn, sumIf(ok, trusted = 1) AS tok
			FROM per GROUP BY target_id, type, ip_version, w
		),
		byasn AS (
			SELECT target_id, type, ip_version, w, asn, countIf(trusted = 1) AS an
			FROM per GROUP BY target_id, type, ip_version, w, asn
		),
		joined AS (
			SELECT p.node_id AS node_id, p.target_id AS target_id, p.w AS w, p.n AS n, p.ok AS ok, p.minlat AS minlat,
			       toInt64(win.tnodes) - toInt64(p.trusted) AS peers,
			       toInt64(win.tasns) - if(p.trusted = 1 AND p.asn != 0 AND b.an = 1, 1, 0) AS peer_asns,
			       toInt64(win.tn) - if(p.trusted = 1, toInt64(p.n), 0) AS pn,
			       toInt64(win.tok) - if(p.trusted = 1, toInt64(p.ok), 0) AS pok
			FROM per AS p
			INNER JOIN win ON win.target_id = p.target_id AND win.type = p.type AND win.ip_version = p.ip_version AND win.w = p.w
			INNER JOIN byasn AS b ON b.target_id = p.target_id AND b.type = p.type AND b.ip_version = p.ip_version
			                     AND b.w = p.w AND b.asn = p.asn
		)
		SELECT toString(node_id), toInt64(least(peers, ?)) AS cp, toInt64(least(peer_asns, ?)) AS ca,
		       toInt8(multiIf(pn <= 0, 0, pok >= ? * pn, 1, pok <= ? * pn, -1, 0)) AS expect,
		       toInt8(sign(toInt64(ok) * 2 - toInt64(n))) AS own,
		       toUInt8(ifNull(minlat < arrayElement(?, indexOf(?, concat(toString(node_id), '|', toString(target_id)))), 0)) AS impossible,
		       count()
		FROM joined
		WHERE toInt64(toUnixTimestamp(w)) >= arrayElement(?, indexOf(?, toString(node_id)))
		GROUP BY 1, 2, 3, 4, 5, 6`
	rows, err := e.ch.Query(ctx, sql, from, to, refs, excludedErrorClasses,
		int64(cfg.MinPeers), int64(cfg.MinPeerASNs), cfg.ExpectSuccessShare, cfg.ExpectFailureShare,
		floors.vals, floors.keys, since.vals, since.keys)
	if err != nil {
		return nil, fmt.Errorf("trust: reference windows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var peers, asns int64
		var expect int8
		var own int8
		var imp uint8
		var count uint64
		if err := rows.Scan(&id, &peers, &asns, &expect, &own, &imp, &count); err != nil {
			return nil, fmt.Errorf("trust: scan reference windows: %w", err)
		}
		u, err := uuid.Parse(id)
		if err != nil {
			continue
		}
		out[u] = append(out[u], WindowClass{Peers: int(peers), PeerASNs: int(asns), Expect: int(expect), Own: int(own),
			Impossible: imp == 1, Count: int(count)})
	}
	return out, rows.Err()
}

// pairStat is what one node measured on one target.
type pairStat struct {
	Min      float64 // fastest successful result, -1 none: over the agreement period for reference targets, 24 hours otherwise
	Lat24h   int     // successful results with a latency in the last 24 hours
	Stddev24 float64 // standard deviation of their latency
}

// queryPairs reads the agreement period only for reference targets, which
// the primary key (target_id first) keeps cheap; everything else needs 24
// hours.
func (e *Engine) queryPairs(ctx context.Context, from7, from24, to time.Time, refs []string) (map[[2]uuid.UUID]pairStat, error) {
	if len(refs) == 0 {
		refs = []string{uuid.Nil.String()}
	}
	rows, err := e.ch.Query(ctx, `
		SELECT toString(node_id), toString(target_id),
		       toFloat64(ifNull(minIf(latency_ms, success = 1), -1)),
		       countIf(started_at >= ? AND success = 1 AND isNotNull(latency_ms)),
		       toFloat64(ifNull(stddevPopIf(latency_ms, started_at >= ? AND success = 1 AND isNotNull(latency_ms)), -1))
		FROM measurements
		WHERE started_at < ? AND (started_at >= ?
		      OR started_at >= ? AND target_id IN (SELECT toUUID(arrayJoin(?))))
		GROUP BY node_id, target_id`, from24, from24, to, from24, from7, refs)
	if err != nil {
		return nil, fmt.Errorf("trust: node and target pairs: %w", err)
	}
	defer rows.Close()
	out := map[[2]uuid.UUID]pairStat{}
	for rows.Next() {
		var n, t string
		var p pairStat
		var lat uint64
		if err := rows.Scan(&n, &t, &p.Min, &lat, &p.Stddev24); err != nil {
			return nil, fmt.Errorf("trust: scan pairs: %w", err)
		}
		p.Lat24h = int(lat)
		nu, err1 := uuid.Parse(n)
		tu, err2 := uuid.Parse(t)
		if err1 == nil && err2 == nil {
			out[[2]uuid.UUID{nu, tu}] = p
		}
	}
	return out, rows.Err()
}

// queryImpossible counts per node the successful results of the last 24
// hours below the latency floor of their pair.
func (e *Engine) queryImpossible(ctx context.Context, from, to time.Time, targets []string, floors *lookup[float64],
	since *lookup[int64]) (map[uuid.UUID]int, error) {
	out := map[uuid.UUID]int{}
	if len(targets) == 0 {
		return out, nil
	}
	rows, err := e.ch.Query(ctx, `
		SELECT toString(node_id), count() FROM measurements
		WHERE started_at >= ? AND started_at < ? AND target_id IN (SELECT toUUID(arrayJoin(?)))
		  AND success = 1 AND isNotNull(latency_ms)
		  AND latency_ms < arrayElement(?, indexOf(?, concat(toString(node_id), '|', toString(target_id))))
		  AND toInt64(toUnixTimestamp(started_at)) >= arrayElement(?, indexOf(?, toString(node_id)))
		GROUP BY node_id`, from, to, targets, floors.vals, floors.keys, since.vals, since.keys)
	if err != nil {
		return nil, fmt.Errorf("trust: impossible results: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n uint64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("trust: scan impossible results: %w", err)
		}
		if u, err := uuid.Parse(id); err == nil {
			out[u] = int(n)
		}
	}
	return out, rows.Err()
}

// resultStat summarizes the results of one node over 24 hours.
type resultStat struct {
	Total        int     // results, without the classes that say nothing about the network
	LocalNetwork int     // of which error class local_network
	Compared     int     // results on targets that trusted peers measured too
	Failed       int     // of which failed
	PeerFailSum  float64 // sum over compared results of the peers' failure share on that target
}

func (e *Engine) queryResults(ctx context.Context, from, to time.Time) (map[uuid.UUID]resultStat, error) {
	rows, err := e.ch.Query(ctx, `
		WITH per AS (
			SELECT node_id, target_id, type, count() AS n, countIf(success = 0) AS f,
			       countIf(error_class = 'local_network') AS ln, max(node_trust = 'trusted') AS tr
			FROM measurements
			WHERE started_at >= ? AND started_at < ? AND NOT has(?, error_class)
			GROUP BY node_id, target_id, type
		),
		tgt AS (
			SELECT target_id, type, sumIf(n, tr = 1) AS tn, sumIf(f, tr = 1) AS tf
			FROM per GROUP BY target_id, type
		),
		j AS (
			SELECT p.node_id AS node_id, p.n AS n, p.f AS f, p.ln AS ln,
			       toInt64(t.tn) - if(p.tr = 1, toInt64(p.n), 0) AS pn,
			       toInt64(t.tf) - if(p.tr = 1, toInt64(p.f), 0) AS pf
			FROM per AS p INNER JOIN tgt AS t ON t.target_id = p.target_id AND t.type = p.type
		)
		SELECT toString(node_id), sum(n), sum(ln), sumIf(n, pn > 0), sumIf(f, pn > 0),
		       toFloat64(sumIf(n * pf / pn, pn > 0))
		FROM j GROUP BY node_id`, from, to, excludedErrorClasses)
	if err != nil {
		return nil, fmt.Errorf("trust: result statistics: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]resultStat{}
	for rows.Next() {
		var id string
		var total, ln, cmp, failed uint64
		var peer float64
		if err := rows.Scan(&id, &total, &ln, &cmp, &failed, &peer); err != nil {
			return nil, fmt.Errorf("trust: scan result statistics: %w", err)
		}
		if u, err := uuid.Parse(id); err == nil {
			out[u] = resultStat{Total: int(total), LocalNetwork: int(ln), Compared: int(cmp), Failed: int(failed), PeerFailSum: peer}
		}
	}
	return out, rows.Err()
}

// queryRepeats finds node and target pairs whose ping results repeat the
// minimum, mean and maximum of the previous result exactly.
func (e *Engine) queryRepeats(ctx context.Context, from, to time.Time) (map[uuid.UUID]bool, error) {
	rows, err := e.ch.Query(ctx, `
		SELECT toString(node_id), count() AS n,
		       countIf(rn > 1 AND isNotNull(ping_min_ms) AND isNotNull(pmin) AND ping_min_ms = pmin
		               AND latency_ms = pavg AND ping_max_ms = pmax) AS r
		FROM (
			SELECT node_id, target_id, ping_min_ms, latency_ms, ping_max_ms,
			       lagInFrame(ping_min_ms) OVER w AS pmin, lagInFrame(latency_ms) OVER w AS pavg,
			       lagInFrame(ping_max_ms) OVER w AS pmax, row_number() OVER w AS rn
			FROM measurements
			WHERE type = 'ping' AND success = 1 AND started_at >= ? AND started_at < ?
			WINDOW w AS (PARTITION BY node_id, target_id ORDER BY started_at ROWS BETWEEN 1 PRECEDING AND CURRENT ROW)
		)
		GROUP BY node_id, target_id
		HAVING n >= ? AND r * 2 > n`, from, to, int64(distributionMinRuns))
	if err != nil {
		return nil, fmt.Errorf("trust: repeated values: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]bool{}
	for rows.Next() {
		var id string
		var n, r uint64
		if err := rows.Scan(&id, &n, &r); err != nil {
			return nil, fmt.Errorf("trust: scan repeated values: %w", err)
		}
		if u, err := uuid.Parse(id); err == nil {
			out[u] = true
		}
	}
	return out, rows.Err()
}

// heartbeatStat summarizes node_metrics of one node.
type heartbeatStat struct {
	UpSlots    int
	MaintSlots int
	Clock24    int
	ClockMed24 float64
	Clock1h    int
	ClockMed1h float64
}

func (e *Engine) queryHeartbeats(ctx context.Context, from7, from24, from1h, to time.Time) (map[uuid.UUID]heartbeatStat, error) {
	rows, err := e.ch.Query(ctx, `
		SELECT toString(node_id),
		       uniqExactIf(toStartOfFiveMinutes(at), status != 'maintenance'),
		       uniqExactIf(toStartOfFiveMinutes(at), status = 'maintenance'),
		       countIf(at >= ? AND isNotNull(clock_offset_ms)),
		       toFloat64(quantileExactIf(0.5)(abs(toInt64(ifNull(clock_offset_ms, 0))), at >= ? AND isNotNull(clock_offset_ms))),
		       countIf(at >= ? AND isNotNull(clock_offset_ms)),
		       toFloat64(quantileExactIf(0.5)(abs(toInt64(ifNull(clock_offset_ms, 0))), at >= ? AND isNotNull(clock_offset_ms)))
		FROM node_metrics
		WHERE at >= ? AND at < ?
		GROUP BY node_id`, from24, from24, from1h, from1h, from7, to)
	if err != nil {
		return nil, fmt.Errorf("trust: heartbeats: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]heartbeatStat{}
	for rows.Next() {
		var id string
		var up, maint, c24, c1 uint64
		var h heartbeatStat
		if err := rows.Scan(&id, &up, &maint, &c24, &h.ClockMed24, &c1, &h.ClockMed1h); err != nil {
			return nil, fmt.Errorf("trust: scan heartbeats: %w", err)
		}
		h.UpSlots, h.MaintSlots, h.Clock24, h.Clock1h = int(up), int(maint), int(c24), int(c1)
		if u, err := uuid.Parse(id); err == nil {
			out[u] = h
		}
	}
	return out, rows.Err()
}

// queryOffline returns the periods in [from, to) in which a node sent no
// heartbeat for longer than gap: from node_metrics.heartbeat_gap_ms, and the
// silence since the last heartbeat when it is longer than gap. heard holds
// the nodes with any heartbeat in the period.
func (e *Engine) queryOffline(ctx context.Context, from, to time.Time, gap time.Duration) (offline map[uuid.UUID][]Span, heard map[uuid.UUID]bool, err error) {
	rows, err := e.ch.Query(ctx, `
		SELECT toString(node_id), toInt64(toUnixTimestamp64Milli(at)) - toInt64(heartbeat_gap_ms), toInt64(toUnixTimestamp64Milli(at)), 0
		FROM node_metrics
		WHERE at >= ? AND at < ? AND heartbeat_gap_ms > ?
		UNION ALL
		SELECT toString(node_id), toInt64(toUnixTimestamp64Milli(max(at))), toInt64(?) * 1000, 1
		FROM node_metrics
		WHERE at >= ? AND at < ?
		GROUP BY node_id`,
		from, to, uint32(gap.Milliseconds()), to.Unix(), from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("trust: offline periods: %w", err)
	}
	defer rows.Close()
	offline, heard = map[uuid.UUID][]Span{}, map[uuid.UUID]bool{}
	for rows.Next() {
		var id string
		var a, b int64
		var last uint8
		if err := rows.Scan(&id, &a, &b, &last); err != nil {
			return nil, nil, fmt.Errorf("trust: scan offline periods: %w", err)
		}
		u, err := uuid.Parse(id)
		if err != nil {
			continue
		}
		if last == 1 {
			heard[u] = true
			if time.Duration(b-a)*time.Millisecond <= gap {
				continue
			}
		}
		if b > a {
			offline[u] = append(offline[u], Span{From: time.UnixMilli(a).UTC(), To: time.UnixMilli(b).UTC()})
		}
	}
	return offline, heard, rows.Err()
}

// startTolerance is how far two estimates of one agent start may lie apart:
// the time a heartbeat travels and the whole seconds of uptime_sec.
const startTolerance = 10 * time.Second

// recordStarts derives the agent start of every node from its last
// heartbeat (time received minus the reported uptime) and stores it when it
// is new. The engine runs every trust.interval_sec, so two restarts within
// one interval are one start here.
func (e *Engine) recordStarts(ctx context.Context, list []nodeRow, from time.Time) error {
	type last struct {
		at      time.Time
		version string
	}
	rows, err := e.pool.Query(ctx, `SELECT DISTINCT ON (node_id) node_id, started_at, agent_version
		FROM node_agent_starts ORDER BY node_id, started_at DESC`)
	if err != nil {
		return fmt.Errorf("trust: load agent starts: %w", err)
	}
	newest := map[uuid.UUID]last{}
	for rows.Next() {
		var id uuid.UUID
		var l last
		if err := rows.Scan(&id, &l.at, &l.version); err != nil {
			rows.Close()
			return fmt.Errorf("trust: scan agent starts: %w", err)
		}
		newest[id] = l
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("trust: load agent starts: %w", err)
	}

	batch := &pgx.Batch{}
	for _, n := range list {
		if n.LastHeartbeatAt == nil || n.UptimeSec == nil || *n.UptimeSec < 0 {
			continue
		}
		at := n.LastHeartbeatAt.Add(-time.Duration(*n.UptimeSec) * time.Second).UTC().Truncate(time.Second)
		if at.Before(from) {
			continue
		}
		prev, ok := newest[n.ID]
		if ok && (at.Sub(prev.at).Abs() <= startTolerance || at.Before(prev.at)) {
			continue
		}
		afterUpdate := ok && prev.version != "" && n.AgentVersion != "" && prev.version != n.AgentVersion
		batch.Queue(`INSERT INTO node_agent_starts (node_id, started_at, agent_version, after_update)
			VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, n.ID, at, n.AgentVersion, afterUpdate)
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := e.pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("trust: record agent starts: %w", err)
	}
	return nil
}

// loadStarts returns the recorded agent starts since from.
func (e *Engine) loadStarts(ctx context.Context, from time.Time) (map[uuid.UUID][]AgentStart, error) {
	rows, err := e.pool.Query(ctx, `SELECT node_id, started_at, after_update FROM node_agent_starts WHERE started_at >= $1`, from)
	if err != nil {
		return nil, fmt.Errorf("trust: load agent starts: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][]AgentStart{}
	for rows.Next() {
		var id uuid.UUID
		var s AgentStart
		if err := rows.Scan(&id, &s.At, &s.AfterUpdate); err != nil {
			return nil, fmt.Errorf("trust: scan agent starts: %w", err)
		}
		out[id] = append(out[id], s)
	}
	return out, rows.Err()
}
