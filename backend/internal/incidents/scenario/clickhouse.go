package scenario

import (
	"context"
	"fmt"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// FreezeTTL stops TTL merges on every MergeTree table of the connection's
// database. The TTLs of the schema compare row times with the clock of the
// ClickHouse server, not with the injected clock of a test. Without this,
// ClickHouse 26.8 discards rows older than the TTL (3 days for
// agg_perspective_1m, 7 days for measurements) already at insert: a write
// dated a year back left both tables empty. Call it right after creating the
// database and before the first Write.
func FreezeTTL(ctx context.Context, conn driver.Conn) error {
	rows, err := conn.Query(ctx, `SELECT name FROM system.tables
		WHERE database = currentDatabase() AND engine LIKE '%MergeTree'`)
	if err != nil {
		return fmt.Errorf("scenario: list tables: %w", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return fmt.Errorf("scenario: list tables: %w", err)
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("scenario: list tables: %w", err)
	}
	for _, name := range names {
		if err := conn.Exec(ctx, "SYSTEM STOP TTL MERGES `"+name+"`"); err != nil {
			return fmt.Errorf("scenario: stop TTL merges on %s: %w", name, err)
		}
	}
	return nil
}
