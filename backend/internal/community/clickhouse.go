package community

// Reads from ClickHouse. Every function is only called when a connection was
// injected. Times always come from the injected clock, never from now() in SQL.

import (
	"context"
	"fmt"
	"time"
)

const slot = 5 * time.Minute

// Heartbeat statuses that count as "up" for uptime.
const upStatuses = "('online','degraded','updating')"

type volume struct {
	Total, OK, Bytes uint64
}

// chVolumes returns measurements, successes and traffic per node since a time.
func (s *Service) chVolumes(ctx context.Context, since time.Time) (map[string]volume, error) {
	rows, err := s.ch.Query(ctx, `SELECT toString(node_id), countMerge(total), countIfMerge(ok), sumMerge(bytes)
		FROM agg_node_1h WHERE bucket >= ? GROUP BY node_id`, since)
	if err != nil {
		return nil, fmt.Errorf("community: node volumes: %w", err)
	}
	defer rows.Close()
	out := map[string]volume{}
	for rows.Next() {
		var id string
		var v volume
		if err := rows.Scan(&id, &v.Total, &v.OK, &v.Bytes); err != nil {
			return nil, fmt.Errorf("community: node volumes: %w", err)
		}
		out[id] = v
	}
	return out, rows.Err()
}

// chDailyVolumes returns the same per node and UTC day ("2006-01-02").
func (s *Service) chDailyVolumes(ctx context.Context, since time.Time) (map[string]map[string]volume, error) {
	rows, err := s.ch.Query(ctx, `SELECT toString(node_id), toString(toDate(bucket)) AS d, countMerge(total), countIfMerge(ok), sumMerge(bytes)
		FROM agg_node_1h WHERE bucket >= ? GROUP BY node_id, d`, since)
	if err != nil {
		return nil, fmt.Errorf("community: daily volumes: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]volume{}
	for rows.Next() {
		var id, day string
		var v volume
		if err := rows.Scan(&id, &day, &v.Total, &v.OK, &v.Bytes); err != nil {
			return nil, fmt.Errorf("community: daily volumes: %w", err)
		}
		if out[day] == nil {
			out[day] = map[string]volume{}
		}
		out[day][id] = v
	}
	return out, rows.Err()
}

type heartbeatDay struct {
	SlotsUp, Heartbeats, Late, Interruptions int
}

// chHeartbeatDays reads the heartbeat history per UTC day and node: slots of
// five minutes with at least one heartbeat in an "up" status, heartbeats,
// late heartbeats (gap above 150 s) and interruptions (gap above 10 minutes).
func (s *Service) chHeartbeatDays(ctx context.Context, from, to time.Time) (map[string]map[string]heartbeatDay, error) {
	rows, err := s.ch.Query(ctx, `SELECT toString(node_id), toString(toDate(at)) AS d,
			uniqExactIf(toStartOfFiveMinutes(at), status IN `+upStatuses+`),
			count(), countIf(heartbeat_gap_ms > 150000), countIf(heartbeat_gap_ms > 600000)
		FROM node_metrics WHERE at >= ? AND at < ? GROUP BY node_id, d`, from, to)
	if err != nil {
		return nil, fmt.Errorf("community: heartbeat history: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]heartbeatDay{}
	for rows.Next() {
		var id, day string
		var up, hb, late, intr uint64
		if err := rows.Scan(&id, &day, &up, &hb, &late, &intr); err != nil {
			return nil, fmt.Errorf("community: heartbeat history: %w", err)
		}
		if out[day] == nil {
			out[day] = map[string]heartbeatDay{}
		}
		out[day][id] = heartbeatDay{int(up), int(hb), int(late), int(intr)}
	}
	return out, rows.Err()
}

// Agreement compares the success rate of a node with the rate all nodes
// reach on the same targets. Targets seen by fewer than agreementMinNodes
// nodes are left out, and so are nodes with fewer than agreementMinResults
// results in the window: below that the comparison says nothing.
const (
	agreementWindow     = 24 * time.Hour
	agreementMinNodes   = 3
	agreementMinResults = 30
	agreementTolerance  = 0.02 // success rate may be this much below the expectation without loss
	agreementRange      = 0.10 // from tolerance to tolerance+range the value falls from 1 to 0
	agreementRefresh    = time.Hour
	agreementMaxAge     = 3 * time.Hour
)

func agreementValue(own, expected float64) float64 {
	return clamp01(1 - (expected-own-agreementTolerance)/agreementRange)
}

// chAgreement returns the agreement value per node.
func (s *Service) chAgreement(ctx context.Context, since time.Time) (map[string]float64, error) {
	rows, err := s.ch.Query(ctx, `SELECT toString(m.node_id), avg(m.success), avg(t.rate)
		FROM measurements AS m
		INNER JOIN (
			SELECT target_id, type, avg(success) AS rate
			FROM measurements WHERE started_at >= ? AND quality >= 50
			GROUP BY target_id, type HAVING uniqExact(node_id) >= ?
		) AS t ON t.target_id = m.target_id AND t.type = m.type
		WHERE m.started_at >= ? AND m.quality >= 50
		GROUP BY m.node_id HAVING count() >= ?`, since, uint64(agreementMinNodes), since, uint64(agreementMinResults))
	if err != nil {
		return nil, fmt.Errorf("community: agreement: %w", err)
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var id string
		var own, expected float64
		if err := rows.Scan(&id, &own, &expected); err != nil {
			return nil, fmt.Errorf("community: agreement: %w", err)
		}
		out[id] = agreementValue(own, expected)
	}
	return out, rows.Err()
}

// ownerVolume is what the dashboard shows per node.
type ownerVolume struct {
	M24, M30, MAll, OK30, B24, B30 uint64
}

// chOwnerVolumes reads the rollup for a handful of nodes (one operator).
func (s *Service) chOwnerVolumes(ctx context.Context, nodeIDs []string, now time.Time) (map[string]ownerVolume, error) {
	out := map[string]ownerVolume{}
	if len(nodeIDs) == 0 {
		return out, nil
	}
	d1, d30 := now.Add(-24*time.Hour), now.Add(-30*24*time.Hour)
	rows, err := s.ch.Query(ctx, `SELECT id, sumIf(t, b >= ?), sumIf(t, b >= ?), sum(t), sumIf(o, b >= ?), sumIf(bt, b >= ?), sumIf(bt, b >= ?)
		FROM (
			SELECT toString(node_id) AS id, bucket AS b, countMerge(total) AS t, countIfMerge(ok) AS o, sumMerge(bytes) AS bt
			FROM agg_node_1h WHERE node_id IN (SELECT toUUID(arrayJoin(?))) GROUP BY node_id, bucket
		) GROUP BY id`, d1, d30, d30, d1, d30, nodeIDs)
	if err != nil {
		return nil, fmt.Errorf("community: owner volumes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var v ownerVolume
		if err := rows.Scan(&id, &v.M24, &v.M30, &v.MAll, &v.OK30, &v.B24, &v.B30); err != nil {
			return nil, fmt.Errorf("community: owner volumes: %w", err)
		}
		out[id] = v
	}
	return out, rows.Err()
}

// chNodeDaily returns the measurements of one node per UTC day.
func (s *Service) chNodeDaily(ctx context.Context, nodeID string, since time.Time) (map[string]float64, error) {
	rows, err := s.ch.Query(ctx, `SELECT toString(toDate(bucket)) AS d, countMerge(total)
		FROM agg_node_1h WHERE node_id = toUUID(?) AND bucket >= ? GROUP BY d`, nodeID, since)
	if err != nil {
		return nil, fmt.Errorf("community: node history: %w", err)
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var day string
		var n uint64
		if err := rows.Scan(&day, &n); err != nil {
			return nil, fmt.Errorf("community: node history: %w", err)
		}
		out[day] = float64(n)
	}
	return out, rows.Err()
}

// chNetworkTotal returns the measurements of all nodes since a time.
func (s *Service) chNetworkTotal(ctx context.Context, since time.Time) (uint64, error) {
	var n uint64
	if err := s.ch.QueryRow(ctx, `SELECT countMerge(total) FROM agg_node_1h WHERE bucket >= ?`, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("community: network total: %w", err)
	}
	return n, nil
}
