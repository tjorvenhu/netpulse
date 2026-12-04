package datarights

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// job is an erasure as the worker needs it.
type job struct {
	id         uuid.UUID
	kind       string
	nodeID     uuid.UUID
	targets    []uuid.UUID
	cidrs      []netip.Prefix
	cutoff     *time.Time
	tables     []string
	tablesDone []string
}

// condition is the WHERE clause that selects the rows of the job in table
// t. ok is false when the table can hold none of them. Every value in it
// is a UUID, a re-rendered prefix or a number, never request text.
func (j job) condition(t chTable) (cond string, ok bool) {
	var parts []string
	switch j.kind {
	case KindNode:
		if !t.Node {
			return "", false
		}
		parts = append(parts, "node_id = toUUID('"+j.nodeID.String()+"')")
	case KindNetwork:
		var alts []string
		if t.Target && len(j.targets) > 0 {
			ids := make([]string, len(j.targets))
			for i, id := range j.targets {
				ids[i] = "'" + id.String() + "'"
			}
			alts = append(alts, "target_id IN ("+strings.Join(ids, ", ")+")")
		}
		if t.Address {
			for _, p := range j.cidrs {
				// isIPAddressInRange fails on text that is no address; an
				// empty or broken resolved_ip becomes '::', which no
				// plausible blocklist prefix contains.
				alts = append(alts, "isIPAddressInRange(if(isIPv4String(resolved_ip) OR isIPv6String(resolved_ip), resolved_ip, '::'), '"+p.String()+"')")
			}
		}
		if len(alts) == 0 {
			return "", false
		}
		parts = append(parts, "("+strings.Join(alts, " OR ")+")")
	default:
		return "", false
	}
	if j.cutoff != nil {
		parts = append(parts, fmt.Sprintf("%s <= fromUnixTimestamp64Milli(toInt64(%d), 'UTC')", t.Time, j.cutoff.UnixMilli()))
	}
	return strings.Join(parts, " AND "), true
}

// clearTable deletes the rows of the job from one table and returns how
// many there were. It asks which partitions hold them and runs one
// mutation per partition (ALTER TABLE ... DELETE IN PARTITION ID), waiting
// for each to finish, so that parts without such rows are not rewritten.
// A mutation rewrites the parts it touches: the rows are gone from disk
// afterwards, not only hidden as with a lightweight DELETE. Running it again
// finds nothing and changes nothing. A table that still holds rows of the
// job afterwards is an error; the worker tries again later.
func clearTable(ctx context.Context, ch driver.Conn, t chTable, cond string) (found uint64, err error) {
	if err := ch.QueryRow(ctx, `SELECT count() FROM `+t.Name+` WHERE `+cond).Scan(&found); err != nil {
		return 0, fmt.Errorf("count %s: %w", t.Name, err)
	}
	if found == 0 {
		return 0, nil
	}
	rows, err := ch.Query(ctx, `SELECT DISTINCT _partition_id FROM `+t.Name+` WHERE `+cond+` ORDER BY _partition_id`)
	if err != nil {
		return found, fmt.Errorf("partitions of %s: %w", t.Name, err)
	}
	var parts []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return found, fmt.Errorf("partitions of %s: %w", t.Name, err)
		}
		parts = append(parts, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return found, fmt.Errorf("partitions of %s: %w", t.Name, err)
	}
	// mutations_sync = 2: the statement returns when the mutation finished
	// on every replica.
	mctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"mutations_sync": 2}))
	for _, p := range parts {
		stmt := `ALTER TABLE ` + t.Name + ` DELETE IN PARTITION ID '` + quote(p) + `' WHERE ` + cond
		if err := ch.Exec(mctx, stmt); err != nil {
			return found, fmt.Errorf("delete from %s, partition %s: %w", t.Name, p, err)
		}
	}
	var left uint64
	if err := ch.QueryRow(ctx, `SELECT count() FROM `+t.Name+` WHERE `+cond).Scan(&left); err != nil {
		return found, fmt.Errorf("count %s: %w", t.Name, err)
	}
	if left > 0 {
		return found, fmt.Errorf("%s still holds %d rows after the deletion", t.Name, left)
	}
	return found, nil
}

// quote escapes a value for a single-quoted ClickHouse string literal.
func quote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s)
}
