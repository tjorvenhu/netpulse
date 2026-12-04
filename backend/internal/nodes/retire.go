package nodes

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// The steps of docs/privacy.md, "Deleting a node". They run in the
// transaction that retires the node, or in the cleanup job.

// StopWork deactivates the active assignments of the nodes and cancels their
// open one-off jobs, so that nothing is planned for a retired node until the
// next scheduler run notices it. It returns the number of assignments that
// were active.
func StopWork(ctx context.Context, q platform.Querier, at time.Time, ids ...uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := q.Exec(ctx, `UPDATE measurement_assignments SET active = false, updated_at = $2 WHERE node_id = ANY($1) AND active`, ids, at)
	if err != nil {
		return 0, fmt.Errorf("nodes: deactivate assignments: %w", err)
	}
	if _, err := q.Exec(ctx, `UPDATE measurement_jobs SET status = 'cancelled' WHERE node_id = ANY($1) AND status IN ('queued', 'leased')`, ids); err != nil {
		return 0, fmt.Errorf("nodes: cancel jobs: %w", err)
	}
	return tag.RowsAffected(), nil
}

// personalSet clears what can point to the person behind a node: both
// addresses and prefixes, the coordinates and their accuracy, city, region,
// display name, tags, the last metrics, capabilities and local limits.
// Country, continent, ASN, AS name, ISP, network type, name and location code
// stay: old measurements and incidents need them to be readable, and they
// describe a network, not a household.
const personalSet = `ipv4 = NULL, ipv6 = NULL, prefix_v4 = NULL, prefix_v6 = NULL,
	latitude = NULL, longitude = NULL, geo_accuracy_km = NULL, city = '', region_code = '', region_name = '',
	display_name = '', tags = '{}', last_metrics = '{}', capabilities = '{}', capabilities_hash = '', local_limits = '{}'`

// personalLeft is true for a row that still holds one of the fields of
// personalSet.
const personalLeft = `(ipv4 IS NOT NULL OR ipv6 IS NOT NULL OR prefix_v4 IS NOT NULL OR prefix_v6 IS NOT NULL
	OR latitude IS NOT NULL OR longitude IS NOT NULL OR city <> '' OR region_code <> '' OR region_name <> ''
	OR display_name <> '' OR tags <> '{}' OR last_metrics <> '{}' OR capabilities <> '{}' OR local_limits <> '{}')`

// ClearPersonal clears the personal fields of the nodes (step 3). It returns
// the number of rows that changed.
func ClearPersonal(ctx context.Context, q platform.Querier, at time.Time, ids ...uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := q.Exec(ctx, `UPDATE nodes SET `+personalSet+`, updated_at = $2 WHERE id = ANY($1) AND `+personalLeft, ids, at)
	if err != nil {
		return 0, fmt.Errorf("nodes: clear personal fields: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ClearPersonalRetiredBefore clears the personal fields of at most limit
// nodes that were retired or revoked before cutoff. The cleanup job calls it
// until it returns less than limit.
func ClearPersonalRetiredBefore(ctx context.Context, q platform.Querier, cutoff, at time.Time, limit int) (int64, error) {
	tag, err := q.Exec(ctx, `UPDATE nodes SET `+personalSet+`, updated_at = $2
		WHERE id IN (SELECT id FROM nodes WHERE status IN ('retired', 'revoked') AND COALESCE(retired_at, status_changed_at) < $1
			AND `+personalLeft+` LIMIT $3)`, cutoff, at, limit)
	if err != nil {
		return 0, fmt.Errorf("nodes: clear personal fields of retired nodes: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteHistory deletes the history of a node its owner deleted (step 4):
// address and location history, claim codes, contribution facts, daily
// uptime, trust state, trust history and observed agent starts, and every node event. The trust
// engine and the community recompute skip retired nodes, so nothing comes
// back. The caller writes the final "retired" event afterwards. Measurements
// in ClickHouse stay; they carry the node ID, no address. To delete them too,
// the caller queues an erasure in the same transaction
// (datarights.QueueNodeErasure, ?erase_measurements=true on the owner's
// DELETE route).
func DeleteHistory(ctx context.Context, q platform.Querier, id uuid.UUID) error {
	for _, table := range []string{"node_networks", "node_locations", "node_claims", "node_contributions", "node_uptime_daily",
		"node_trust_state", "node_trust_scores", "node_agent_starts", "node_events"} {
		// The table names are constants of this function.
		if _, err := q.Exec(ctx, `DELETE FROM `+table+` WHERE node_id = $1`, id); err != nil {
			return fmt.Errorf("nodes: delete %s: %w", table, err)
		}
	}
	return nil
}
