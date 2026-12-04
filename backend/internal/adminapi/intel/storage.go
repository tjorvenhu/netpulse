package intel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/cleanup"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// retentionDef ties a retention setting to the table whose TTL it controls.
// Table and column go into ALTER TABLE as text, so they exist only here.
// def is the TTL of the table in backend/migrations/clickhouse/0001_init.sql.
//
// chain marks the measurement rollup chain: the days of each chain member
// must not exceed the days of the next one, so a coarser rollup never
// expires before a finer one. unlimited allows 0, which removes the TTL.
// postgres marks a setting of a PostgreSQL table: nothing is altered, the
// cleanup job (internal/cleanup) reads the stored value at every run.
type retentionDef struct {
	key, table, column string
	def, min, max      int
	chain              bool
	unlimited          bool
	postgres           bool
}

// retentionDefs lists the chain from the finest to the coarsest data first,
// then the tables that stand alone.
var retentionDefs = []retentionDef{
	{key: "retention.raw_days", table: "measurements", column: "toDateTime(started_at)", def: 7, min: 1, max: 90, chain: true},
	{key: "retention.agg_1m_days", table: "agg_1m", column: "bucket", def: 30, min: 1, max: 365, chain: true},
	{key: "retention.agg_5m_days", table: "agg_5m", column: "bucket", def: 90, min: 1, max: 1095, chain: true},
	{key: "retention.agg_1h_days", table: "agg_1h", column: "bucket", def: 730, min: 30, max: 3650, chain: true},
	{key: "retention.agg_1d_days", table: "agg_1d", column: "bucket", def: 0, min: 0, max: 36500, chain: true, unlimited: true},
	{key: "retention.traceroute_days", table: "traceroutes", column: "toDateTime(started_at)", def: 30, min: 1, max: 365},
	{key: "retention.node_metrics_days", table: "node_metrics", column: "toDateTime(at)", def: 30, min: 1, max: 365},
	{key: "retention.agg_node_1h_days", table: "agg_node_1h", column: "bucket", def: 730, min: 30, max: 3650},
	{key: "retention.routing_raw_days", table: "routing_events", column: "toDateTime(at)", def: 7, min: 1, max: 90},
	{key: cleanup.AuditLogDaysKey, table: "audit_logs", def: cleanup.DefaultAuditLogDays, min: cleanup.MinAuditLogDays, max: cleanup.MaxAuditLogDays, postgres: true},
}

// chainViolation returns the index of the first chain member whose days
// exceed those of the chain member before it, or -1. 0 days of an unlimited
// member is longer than any number.
func chainViolation(days []int) (fine, coarse int) {
	prev := -1
	for i, d := range retentionDefs {
		if !d.chain {
			continue
		}
		if prev >= 0 {
			fineUnlimited := retentionDefs[prev].unlimited && days[prev] == 0
			coarseUnlimited := d.unlimited && days[i] == 0
			if !coarseUnlimited && (fineUnlimited || days[prev] > days[i]) {
				return prev, i
			}
		}
		prev = i
	}
	return -1, -1
}

// ttlStatement is the ALTER TABLE that applies days to the table of d, or ""
// when nothing is to be done. Identifiers come from retentionDefs, the number
// from a validated integer.
func ttlStatement(d retentionDef, days int, hasTTL bool) string {
	switch {
	case d.postgres:
		return ""
	case days == 0 && d.unlimited:
		if !hasTTL {
			return ""
		}
		return "ALTER TABLE " + d.table + " REMOVE TTL"
	}
	return "ALTER TABLE " + d.table + " MODIFY TTL " + d.column + " + INTERVAL " + strconv.Itoa(days) + " DAY SETTINGS materialize_ttl_after_modify = 0"
}

func daysText(n int) string {
	if n == 0 {
		return "unlimited"
	}
	return strconv.Itoa(n) + " days"
}

// dailyTables are partitioned by day, so their partitions show how much data
// each day brought.
var dailyTables = []string{"measurements", "traceroutes", "node_metrics", "agg_1m", "routing_events"}

const (
	growthDays       = 14
	retentionTimeout = 2 * time.Minute
	noRewriteNote    = "The tables were altered with materialize_ttl_after_modify = 0: existing parts are not rewritten now. Rows older than the new retention disappear when ClickHouse next merges their part."
)

var ttlDays = regexp.MustCompile(`(?i)\bTTL\s.+?\+\s*(?:toIntervalDay\((\d+)\)|INTERVAL\s+(\d+)\s+DAY)`)

// PostgresTable is one of the largest tables of the PostgreSQL database.
type PostgresTable struct {
	Name string `json:"name"`
	// RowsEstimate is the estimate of the planner statistics, null before the
	// table was analyzed for the first time.
	RowsEstimate *int64 `json:"rows_estimate"`
	TotalBytes   int64  `json:"total_bytes"`
	TableBytes   int64  `json:"table_bytes"`
	IndexBytes   int64  `json:"index_bytes"`
}

type PostgresStorage struct {
	Database      string          `json:"database"`
	DatabaseBytes int64           `json:"database_bytes"`
	Tables        []PostgresTable `json:"tables"`
}

// ClickHouseTable sums the active parts of one table.
type ClickHouseTable struct {
	Name              string `json:"name"`
	Rows              int64  `json:"rows"`
	BytesOnDisk       int64  `json:"bytes_on_disk"`
	UncompressedBytes int64  `json:"uncompressed_bytes"`
	// CompressionRatio is uncompressed by compressed column data, null for an
	// empty table.
	CompressionRatio *float64 `json:"compression_ratio"`
	Parts            int      `json:"parts"`
	// TTLDays is the TTL of the table as ClickHouse reports it, null for a
	// table that keeps its rows.
	TTLDays *int `json:"ttl_days"`
}

// StorageDay is what one day of data occupies now.
type StorageDay struct {
	Day         string `json:"day"`
	Rows        int64  `json:"rows"`
	BytesOnDisk int64  `json:"bytes_on_disk"`
}

type ClickHouseStorage struct {
	Database          string            `json:"database"`
	Rows              int64             `json:"rows"`
	BytesOnDisk       int64             `json:"bytes_on_disk"`
	UncompressedBytes int64             `json:"uncompressed_bytes"`
	CompressionRatio  *float64          `json:"compression_ratio"`
	Tables            []ClickHouseTable `json:"tables"`
	// Growth has one entry per day of the last 14 days.
	Growth []StorageDay `json:"growth"`
}

// RetentionSetting is one of the retention settings with its bounds.
type RetentionSetting struct {
	Key string `json:"key"`
	// Days is the stored setting, or the default while none is stored.
	Days        int    `json:"days"`
	DefaultDays int    `json:"default_days"`
	MinDays     int    `json:"min_days"`
	MaxDays     int    `json:"max_days"`
	Stored      bool   `json:"stored"`
	Table       string `json:"table"`
	// AppliedDays is the TTL of the table in ClickHouse. It differs from Days
	// when a change was applied only in part. Null when it cannot be read.
	AppliedDays *int           `json:"applied_days"`
	UpdatedAt   *contract.Time `json:"updated_at"`
	UpdatedBy   *string        `json:"updated_by"`
}

// Storage is GET /storage.
type Storage struct {
	Postgres   PostgresStorage    `json:"postgres"`
	ClickHouse ClickHouseStorage  `json:"clickhouse"`
	Retention  []RetentionSetting `json:"retention"`
	Notes      []string           `json:"notes"`
}

// RetentionPatch is the body of PATCH /storage/retention: any of the
// settings in whole days. raw_days 1 to 90, agg_1m_days 1 to 365,
// agg_5m_days 1 to 1095, agg_1h_days 30 to 3650, agg_1d_days 0 (unlimited)
// to 36500, and raw_days <= agg_1m_days <= agg_5m_days <= agg_1h_days <=
// agg_1d_days. Standing alone: traceroute_days 1 to 365, node_metrics_days
// 1 to 365, agg_node_1h_days 30 to 3650, routing_raw_days 1 to 90, and
// audit_log_days 90 to 3650, which the PostgreSQL cleanup job applies.
type RetentionPatch struct {
	RawDays         *int `json:"retention.raw_days"`
	Agg1mDays       *int `json:"retention.agg_1m_days"`
	Agg5mDays       *int `json:"retention.agg_5m_days"`
	Agg1hDays       *int `json:"retention.agg_1h_days"`
	Agg1dDays       *int `json:"retention.agg_1d_days"`
	TracerouteDays  *int `json:"retention.traceroute_days"`
	NodeMetricsDays *int `json:"retention.node_metrics_days"`
	AggNode1hDays   *int `json:"retention.agg_node_1h_days"`
	RoutingRawDays  *int `json:"retention.routing_raw_days"`
	AuditLogDays    *int `json:"retention.audit_log_days"`
}

// RetentionChange is one altered table.
type RetentionChange struct {
	Key      string `json:"key"`
	Table    string `json:"table"`
	FromDays int    `json:"from_days"`
	ToDays   int    `json:"to_days"`
}

// RetentionResult is the answer of PATCH /storage/retention.
type RetentionResult struct {
	Retention []RetentionSetting `json:"retention"`
	Changed   []RetentionChange  `json:"changed"`
	Notes     []string           `json:"notes"`
}

func ratio(uncompressed, compressed uint64) *float64 {
	if compressed == 0 {
		return nil
	}
	v := float64(uncompressed) / float64(compressed)
	return chq.Round(&v, 2)
}

// tableTTLs reads the TTL in days of every table of the current ClickHouse
// database that has one.
func (a *API) tableTTLs(ctx context.Context) (map[string]int, []string, error) {
	rows, err := a.ch.Query(ctx, `SELECT name, create_table_query FROM system.tables
		WHERE database = currentDatabase() AND engine LIKE '%MergeTree' ORDER BY name LIMIT 500`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ttl := map[string]int{}
	var names []string
	for rows.Next() {
		var name, create string
		if err := rows.Scan(&name, &create); err != nil {
			return nil, nil, chq.Err(err)
		}
		names = append(names, name)
		if m := ttlDays.FindStringSubmatch(create); m != nil {
			if n, err := strconv.Atoi(m[1] + m[2]); err == nil {
				ttl[name] = n
			}
		}
	}
	return ttl, names, chq.Err(rows.Err())
}

// retention returns the settings: what is stored, the defaults and what
// ClickHouse applies. ttl may be nil. For the PostgreSQL setting the applied
// days are the setting itself: the cleanup job reads it at every run.
func retention(ctx context.Context, q auth.Querier, ttl map[string]int) ([]RetentionSetting, []string, error) {
	keys := make([]string, len(retentionDefs))
	for i, d := range retentionDefs {
		keys[i] = d.key
	}
	rows, err := q.Query(ctx, `SELECT key, value, updated_at, updated_by::text FROM system_settings WHERE key = ANY($1)`, keys)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type stored struct {
		value []byte
		at    contract.Time
		by    *string
	}
	have := map[string]stored{}
	for rows.Next() {
		var k string
		var s stored
		if err := rows.Scan(&k, &s.value, &s.at, &s.by); err != nil {
			return nil, nil, err
		}
		have[k] = s
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var notes []string
	out := make([]RetentionSetting, 0, len(retentionDefs))
	for _, d := range retentionDefs {
		s := RetentionSetting{Key: d.key, Days: d.def, DefaultDays: d.def, MinDays: d.min, MaxDays: d.max, Table: d.table}
		if st, ok := have[d.key]; ok {
			if n, ok := wholeDays(st.value); ok {
				at := st.at
				s.Days, s.Stored, s.UpdatedAt, s.UpdatedBy = n, true, &at, st.by
			} else {
				notes = append(notes, "The stored value of "+d.key+" is not a whole number of days. The default is shown.")
			}
		}
		switch n, ok := ttl[d.table]; {
		case d.postgres:
			days := s.Days
			s.AppliedDays = &days
		case ok:
			s.AppliedDays = &n
		case d.unlimited && ttl != nil && s.Days == 0:
			// A table without TTL is what unlimited means.
			zero := 0
			s.AppliedDays = &zero
		}
		out = append(out, s)
	}
	return out, notes, nil
}

// wholeDays reads a JSON integer. Strings, fractions and exponents are refused.
func wholeDays(raw []byte) (int, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 9 {
		return 0, false
	}
	for i, c := range raw {
		if (c < '0' || c > '9') && !(i == 0 && c == '-' && len(raw) > 1) {
			return 0, false
		}
	}
	n, err := strconv.Atoi(string(raw))
	return n, err == nil
}

func (a *API) getStorage(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	ctx := r.Context()
	var out Storage

	if err := pool.QueryRow(ctx, `SELECT current_database(), pg_database_size(current_database())`).Scan(&out.Postgres.Database, &out.Postgres.DatabaseBytes); err != nil {
		return err
	}
	rows, err := pool.Query(ctx, `SELECT c.relname, CASE WHEN c.reltuples >= 0 THEN c.reltuples::bigint ELSE s.n_live_tup END,
			pg_total_relation_size(c.oid), pg_relation_size(c.oid), pg_indexes_size(c.oid)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
		WHERE n.nspname = current_schema() AND c.relkind = 'r'
		ORDER BY pg_total_relation_size(c.oid) DESC, c.relname LIMIT 20`)
	if err != nil {
		return err
	}
	out.Postgres.Tables, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (PostgresTable, error) {
		var t PostgresTable
		return t, row.Scan(&t.Name, &t.RowsEstimate, &t.TotalBytes, &t.TableBytes, &t.IndexBytes)
	})
	if err != nil {
		return err
	}

	ttl, names, err := a.tableTTLs(ctx)
	if err != nil {
		return err
	}
	if err := a.ch.Scan(ctx, `SELECT currentDatabase()`, nil, &out.ClickHouse.Database); err != nil {
		return err
	}
	type sums struct{ rows, disk, raw, compressed, parts uint64 }
	parts := map[string]sums{}
	rs, err := a.ch.Query(ctx, `SELECT table, sum(rows), sum(bytes_on_disk), sum(data_uncompressed_bytes), sum(data_compressed_bytes), count()
		FROM system.parts WHERE database = currentDatabase() AND active GROUP BY table LIMIT 500`)
	if err != nil {
		return err
	}
	for rs.Next() {
		var name string
		var s sums
		if err := rs.Scan(&name, &s.rows, &s.disk, &s.raw, &s.compressed, &s.parts); err != nil {
			rs.Close()
			return chq.Err(err)
		}
		parts[name] = s
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return chq.Err(err)
	}
	var total sums
	for _, name := range names {
		s := parts[name]
		t := ClickHouseTable{Name: name, Rows: int64(s.rows), BytesOnDisk: int64(s.disk), UncompressedBytes: int64(s.raw),
			CompressionRatio: ratio(s.raw, s.compressed), Parts: int(s.parts)}
		if n, ok := ttl[name]; ok {
			t.TTLDays = &n
		}
		out.ClickHouse.Tables = append(out.ClickHouse.Tables, t)
		total.rows, total.disk, total.raw, total.compressed = total.rows+s.rows, total.disk+s.disk, total.raw+s.raw, total.compressed+s.compressed
	}
	sort.SliceStable(out.ClickHouse.Tables, func(i, j int) bool {
		return out.ClickHouse.Tables[i].BytesOnDisk > out.ClickHouse.Tables[j].BytesOnDisk
	})
	out.ClickHouse.Rows, out.ClickHouse.BytesOnDisk, out.ClickHouse.UncompressedBytes = int64(total.rows), int64(total.disk), int64(total.raw)
	out.ClickHouse.CompressionRatio = ratio(total.raw, total.compressed)

	today := a.d.Clock().UTC().Truncate(24 * time.Hour)
	first := today.AddDate(0, 0, -(growthDays - 1))
	perDay := map[string]StorageDay{}
	rs, err = a.ch.Query(ctx, `SELECT toString(day), sum(rows), sum(bytes_on_disk)
		FROM (SELECT toDateOrNull(partition) AS day, rows, bytes_on_disk FROM system.parts
			WHERE database = currentDatabase() AND active AND table IN @tables)
		WHERE day >= toDate(@first) AND day <= toDate(@last) GROUP BY day LIMIT 100`,
		chq.Named("tables", dailyTables), chq.Named("first", first.Format(time.DateOnly)), chq.Named("last", today.Format(time.DateOnly)))
	if err != nil {
		return err
	}
	for rs.Next() {
		var d StorageDay
		var n, b uint64
		if err := rs.Scan(&d.Day, &n, &b); err != nil {
			rs.Close()
			return chq.Err(err)
		}
		d.Rows, d.BytesOnDisk = int64(n), int64(b)
		perDay[d.Day] = d
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return chq.Err(err)
	}
	for day := first; !day.After(today); day = day.AddDate(0, 0, 1) {
		d := perDay[day.Format(time.DateOnly)]
		d.Day = day.Format(time.DateOnly)
		out.ClickHouse.Growth = append(out.ClickHouse.Growth, d)
	}

	var notes []string
	if out.Retention, notes, err = retention(ctx, pool, ttl); err != nil {
		return err
	}
	out.Notes = append([]string{
		"growth lists the rows and bytes each day of data occupies now, from the daily partitions of " + strings.Join(dailyTables, ", ") +
			". A day beyond the retention of a table no longer counts its rows.",
		"The retention settings control measurements, agg_1m, agg_5m, agg_1h, agg_1d, traceroutes, node_metrics, agg_node_1h, routing_events and the PostgreSQL audit log. The other tables keep the TTL of the schema (ttl_days).",
	}, notes...)
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) patchRetention(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	var in map[string]json.RawMessage
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in) == 0 {
		return httpx.Validation("Nothing to change. Send at least one of the retention settings.")
	}
	want := map[string]int{}
	var fields []contract.ProblemField
	for key, raw := range in {
		var def *retentionDef
		for i := range retentionDefs {
			if retentionDefs[i].key == key {
				def = &retentionDefs[i]
			}
		}
		if def == nil {
			fieldErr(&fields, key, "is not a retention setting")
			continue
		}
		n, ok := wholeDays(raw)
		if !ok || n < def.min || n > def.max {
			fieldErr(&fields, key, fmt.Sprintf("must be a whole number of days between %d and %d", def.min, def.max))
			continue
		}
		want[key] = n
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].Field < fields[j].Field })
	if len(fields) > 0 {
		return httpx.Validation("The retention was not changed.", fields...)
	}

	// Once the first table is altered the change is carried through, also
	// when the client goes away: settings and tables must not drift apart.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), retentionTimeout)
	defer cancel()

	// One change at a time, across all servers: the lock lives in the session
	// of this connection, the settings are written through the pool.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext('netpulse.storage.retention'))`).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return httpx.Conflict("Another retention change is running. Try again when it has finished.")
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext('netpulse.storage.retention'))`)
	}()

	before, _, err := a.tableTTLs(ctx)
	if err != nil {
		return err
	}
	current, _, err := retention(ctx, pool, nil)
	if err != nil {
		return err
	}
	target := make([]int, len(retentionDefs))
	for i, d := range retentionDefs {
		target[i] = current[i].Days
		if n, ok := want[d.key]; ok {
			target[i] = n
		}
	}
	if f, c := chainViolation(target); c >= 0 {
		fine, coarse := retentionDefs[f], retentionDefs[c]
		field := coarse.key
		if _, ok := want[field]; !ok {
			field = fine.key
		}
		return httpx.Validation("The retention was not changed.", httpx.Field(field, fmt.Sprintf(
			"%s (%s) must not be longer than %s (%s): a coarser rollup must not expire before a finer one",
			fine.key, daysText(target[f]), coarse.key, daysText(target[c]))))
	}

	// Longer retentions are applied from the coarsest table down, shorter
	// ones from the finest table up. If an ALTER fails in between, the
	// tables altered so far still satisfy the order rule. 0 days of an
	// unlimited table counts as the longest.
	longer := func(i int) bool {
		if retentionDefs[i].unlimited && (target[i] == 0 || current[i].Days == 0) {
			return target[i] == 0 && current[i].Days != 0
		}
		return target[i] > current[i].Days
	}
	var order []int
	for i := len(retentionDefs) - 1; i >= 0; i-- {
		if _, ok := want[retentionDefs[i].key]; ok && longer(i) {
			order = append(order, i)
		}
	}
	for i := range retentionDefs {
		if _, ok := want[retentionDefs[i].key]; ok && !longer(i) {
			order = append(order, i)
		}
	}
	var changed []RetentionChange
	var failed *retentionDef
	var cause error
	for _, i := range order {
		d := retentionDefs[i]
		_, hasTTL := before[d.table]
		if stmt := ttlStatement(d, target[i], hasTTL); stmt != "" {
			if cause = a.ch.Exec(ctx, stmt); cause != nil {
				failed = &retentionDefs[i]
				break
			}
		}
		changed = append(changed, RetentionChange{Key: d.key, Table: d.table, FromDays: current[i].Days, ToDays: target[i]})
	}

	var out RetentionResult
	if len(changed) > 0 || failed != nil {
		actor := auth.MustIdentity(r)
		err = a.inTx(ctx, func(tx pgx.Tx) error {
			before, after := map[string]any{}, map[string]any{}
			tables := make([]string, len(changed))
			now := a.d.Clock()
			for i, c := range changed {
				before[c.Key], after[c.Key], tables[i] = c.FromDays, c.ToDays, c.Table
				if _, err := tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
					ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
					c.Key, []byte(strconv.Itoa(c.ToDays)), now, actor.UserID); err != nil {
					return err
				}
			}
			details := auth.Diff(before, after)
			details["tables"] = tables
			if failed != nil {
				details["failed_table"] = failed.table
			}
			return auth.AuditRequest(ctx, tx, r, "storage.retention", "system_settings", "", details)
		})
		if err != nil {
			names := make([]string, len(changed))
			for i, c := range changed {
				names[i] = c.Table
			}
			return &httpx.Error{Status: http.StatusInternalServerError, Code: "internal", Title: "Internal error", Err: err,
				Detail: "The TTL of " + strings.Join(names, ", ") + " was changed, but the settings could not be saved. Send the same request again."}
		}
	}
	if failed != nil {
		done := make([]string, len(changed))
		for i, c := range changed {
			done[i] = fmt.Sprintf("%s (%d days)", c.Table, c.ToDays)
		}
		detail := "The measurement store refused to alter " + failed.table + ". "
		if len(done) > 0 {
			detail += "Changed before that: " + strings.Join(done, ", ") + ". "
		} else {
			detail += "No table was changed. "
		}
		detail += "The settings of the tables that were not changed are as before."
		u := httpx.Unavailable(detail)
		u.Err = cause
		return u
	}

	ttl, _, err := a.tableTTLs(ctx)
	if err != nil {
		return err
	}
	if out.Retention, out.Notes, err = retention(ctx, pool, ttl); err != nil {
		return err
	}
	out.Changed = changed
	out.Notes = append([]string{noRewriteNote, "A longer retention does not bring back rows that were already removed."}, out.Notes...)
	return httpx.OK(w, out, a.d.Meta())
}
