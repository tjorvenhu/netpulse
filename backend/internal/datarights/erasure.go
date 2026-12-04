package datarights

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
)

// chTable is a ClickHouse table that can hold rows an erasure removes.
// Every table of backend/migrations/clickhouse that has a node_id or a
// target_id column is listed. Materialized views store nothing of their
// own: their rows live in the tables named here.
type chTable struct {
	Name string
	// Time is the column the cutoff is compared with.
	Time string
	// Node: the table has node_id. Target: it has target_id. Address: it
	// has resolved_ip, the address a measurement used.
	Node, Target, Address bool
}

// chTables are in the order they are cleared: raw rows first, then the
// rollups.
var chTables = []chTable{
	{Name: "measurements", Time: "started_at", Node: true, Target: true, Address: true},
	{Name: "traceroutes", Time: "started_at", Node: true, Target: true},
	{Name: "throughputs", Time: "started_at", Node: true, Target: true},
	{Name: "node_metrics", Time: "at", Node: true},
	{Name: "agg_node_1h", Time: "bucket", Node: true},
	{Name: "agg_node_target_1m", Time: "bucket", Node: true, Target: true},
	{Name: "agg_perspective_1m", Time: "bucket", Node: true, Target: true},
	{Name: "agg_1m", Time: "bucket", Target: true},
	{Name: "agg_5m", Time: "bucket", Target: true},
	{Name: "agg_1h", Time: "bucket", Target: true},
	{Name: "agg_1d", Time: "bucket", Target: true},
}

func tableByName(name string) (chTable, bool) {
	for _, t := range chTables {
		if t.Name == name {
			return t, true
		}
	}
	return chTable{}, false
}

// NodeTables are the tables an erasure of one node clears: every table
// with a node_id. The rollups per target have none and stay
// (docs/privacy.md, "Limits of this design").
func NodeTables() []string {
	var out []string
	for _, t := range chTables {
		if t.Node {
			out = append(out, t.Name)
		}
	}
	return out
}

// networkTables are the tables an erasure for a network clears: with
// targets, every table with a target_id, and with prefixes measurements,
// the one table that records the address used.
func networkTables(targets bool, cidrs bool) []string {
	var out []string
	for _, t := range chTables {
		if (targets && t.Target) || (cidrs && t.Address) {
			out = append(out, t.Name)
		}
	}
	return out
}

// MaxNetworkTargets bounds the targets of one network erasure. The IDs go
// into the statement.
const MaxNetworkTargets = 5000

var errNoNode = httpx.NotFound("Node")

const erasureCols = `e.id, e.kind, e.node_id, e.blocklist_id, e.scope_kind, e.scope_value, cardinality(e.target_ids), e.origin, e.status,
	e.tables, e.tables_done, e.rows_deleted, e.cutoff, e.attempts, e.last_error, e.requested_by, e.created_at, e.started_at, e.finished_at`

func scanErasure(row pgx.Row) (MeasurementErasure, error) {
	var e MeasurementErasure
	var id uuid.UUID
	var node, entry, by *uuid.UUID
	var cutoff, started, finished *time.Time
	var created time.Time
	err := row.Scan(&id, &e.Kind, &node, &entry, &e.ScopeKind, &e.ScopeValue, &e.Targets, &e.Origin, &e.Status,
		&e.Tables, &e.TablesDone, &e.RowsDeleted, &cutoff, &e.Attempts, &e.LastError, &by, &created, &started, &finished)
	if err != nil {
		return e, err
	}
	e.ID, e.NodeID, e.BlocklistID, e.RequestedBy = id.String(), uuidText(node), uuidText(entry), uuidText(by)
	e.Cutoff, e.StartedAt, e.FinishedAt, e.CreatedAt = contract.TP(cutoff), contract.TP(started), contract.TP(finished), contract.T(created)
	if e.Tables == nil {
		e.Tables = []string{}
	}
	if e.TablesDone == nil {
		e.TablesDone = []string{}
	}
	return e, nil
}

func uuidText(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

// GetErasure loads one erasure.
func GetErasure(ctx context.Context, q auth.Querier, id uuid.UUID) (MeasurementErasure, error) {
	e, err := scanErasure(q.QueryRow(ctx, `SELECT `+erasureCols+` FROM measurement_erasures e WHERE e.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, httpx.NotFound("Erasure")
	}
	if err != nil {
		return e, fmt.Errorf("datarights: load erasure: %w", err)
	}
	return e, nil
}

// QueueNodeErasure records a request to erase the stored measurements of a
// node, inside tx, and audits it. A request that is still open for the node
// is returned instead of a second one (created false); if the new request
// reaches further (the node retired since, or a later cutoff), the open
// one is widened and its tables are cleared again. For a node that can
// still measure, rows measured after at stay: they are new data the owner
// did not ask about. For a retired or revoked node every row goes.
func QueueNodeErasure(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, origin string, actor Actor, at time.Time) (MeasurementErasure, bool, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM nodes WHERE id = $1`, nodeID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return MeasurementErasure{}, false, errNoNode
	}
	if err != nil {
		return MeasurementErasure{}, false, fmt.Errorf("datarights: load node: %w", err)
	}
	var cutoff *time.Time
	if status != "retired" && status != "revoked" {
		cutoff = &at
	}
	id, err := uuid.NewV7()
	if err != nil {
		return MeasurementErasure{}, false, err
	}
	var got uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO measurement_erasures (id, kind, node_id, cutoff, origin, requested_by, tables, created_at, next_attempt_at)
		VALUES ($1, 'node', $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (node_id) WHERE kind = 'node' AND status IN ('pending', 'running') DO NOTHING RETURNING id`,
		id, nodeID, cutoff, origin, actor.requester(), NodeTables(), at).Scan(&got)
	created := err == nil
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if got, err = widen(ctx, tx, `node_id = $1 AND kind = 'node'`, cutoff, nil, nodeID); err != nil {
			return MeasurementErasure{}, false, err
		}
	case err != nil:
		return MeasurementErasure{}, false, fmt.Errorf("datarights: queue erasure: %w", err)
	}
	if created {
		details := map[string]any{"erasure_id": got.String(), "origin": origin}
		if cutoff != nil {
			details["cutoff"] = cutoff.UTC().Format(time.RFC3339)
		}
		if err := auth.WriteAudit(ctx, tx, actor.entry("measurements.erase_requested", "node", nodeID.String(), details)); err != nil {
			return MeasurementErasure{}, false, err
		}
	}
	e, err := GetErasure(ctx, tx, got)
	return e, created, err
}

// widen finds the open erasure matched by where and args and makes it
// reach as far as a new request: a NULL cutoff or a later one replaces the
// stored one, more targets are added, and the tables are cleared again.
func widen(ctx context.Context, tx pgx.Tx, where string, cutoff *time.Time, targets []uuid.UUID, args ...any) (uuid.UUID, error) {
	var id uuid.UUID
	var old *time.Time
	var oldTargets []uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id, cutoff, target_ids FROM measurement_erasures WHERE `+where+` AND status IN ('pending', 'running') FOR UPDATE`, args...).
		Scan(&id, &old, &oldTargets)
	if err != nil {
		return id, fmt.Errorf("datarights: load open erasure: %w", err)
	}
	further := old != nil && (cutoff == nil || cutoff.After(*old))
	merged := oldTargets
	for _, t := range targets {
		if !slices.Contains(merged, t) {
			merged = append(merged, t)
			further = true
		}
	}
	if !further {
		return id, nil
	}
	newCutoff := cutoff
	if cutoff != nil && old != nil && old.After(*cutoff) {
		newCutoff = old
	}
	if _, err := tx.Exec(ctx, `UPDATE measurement_erasures SET cutoff = $2, target_ids = $3, tables_done = '{}' WHERE id = $1`,
		id, newCutoff, merged); err != nil {
		return id, fmt.Errorf("datarights: widen erasure: %w", err)
	}
	return id, nil
}

// BlocklistRef names a blocklist entry.
type BlocklistRef struct {
	ID    uuid.UUID
	Kind  string
	Value string
}

// errNothingToErase answers a network erasure that cannot match any row.
var errNothingToErase = httpx.Conflict("No stored measurement can belong to this entry: no target matches it.")

// QueueNetworkErasure records a request to erase the stored measurements
// about a network that opted out, inside tx, and audits it. The rows that
// go are those of every target the entry covers (by host, address or AS
// number, as the blocklist matches targets), from every table with a
// target_id, and for a prefix also the raw rows whose measured address lies
// in it. Rows measured after at stay; the agents refuse the network from
// the moment the entry is in force.
func QueueNetworkErasure(ctx context.Context, tx pgx.Tx, entry BlocklistRef, origin string, actor Actor, at time.Time) (MeasurementErasure, bool, error) {
	value, err := netpolicy.NormalizeEntry(entry.Kind, entry.Value)
	if err != nil {
		return MeasurementErasure{}, false, httpx.Validation("The blocklist entry is not valid.", httpx.Field("value", err.Error()))
	}
	list, _ := netpolicy.NewBlocklist([]netpolicy.Entry{{ID: entry.ID.String(), Kind: entry.Kind, Value: value}})
	rows, err := tx.Query(ctx, `SELECT id, host, coalesce(asn, 0) FROM targets ORDER BY id`)
	if err != nil {
		return MeasurementErasure{}, false, fmt.Errorf("datarights: list targets: %w", err)
	}
	var targets []uuid.UUID
	var (
		tid  uuid.UUID
		host string
		asn  int64
	)
	if _, err := pgx.ForEachRow(rows, []any{&tid, &host, &asn}, func() error {
		if _, ok := list.Match(host, asn); ok {
			targets = append(targets, tid)
		}
		return nil
	}); err != nil {
		return MeasurementErasure{}, false, fmt.Errorf("datarights: match targets: %w", err)
	}
	if len(targets) > MaxNetworkTargets {
		return MeasurementErasure{}, false, httpx.Conflict(fmt.Sprintf("The entry covers %d targets, more than %d. Split it into smaller entries.", len(targets), MaxNetworkTargets))
	}
	cidrs := []string{}
	if entry.Kind == netpolicy.KindCIDR {
		cidrs = append(cidrs, netip.MustParsePrefix(value).String())
	}
	if targets == nil {
		targets = []uuid.UUID{}
	}
	tables := networkTables(len(targets) > 0, len(cidrs) > 0)
	if len(tables) == 0 {
		return MeasurementErasure{}, false, errNothingToErase
	}
	id, err := uuid.NewV7()
	if err != nil {
		return MeasurementErasure{}, false, err
	}
	var got uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO measurement_erasures (id, kind, blocklist_id, scope_kind, scope_value, target_ids, cidrs, cutoff,
			origin, requested_by, tables, created_at, next_attempt_at)
		VALUES ($1, 'network', $2, $3, $4, $5, $6, $7, $8, $9, $10, $7, $7)
		ON CONFLICT (scope_kind, scope_value) WHERE kind = 'network' AND status IN ('pending', 'running') DO NOTHING RETURNING id`,
		id, entry.ID, entry.Kind, value, targets, cidrs, at, origin, actor.requester(), tables).Scan(&got)
	created := err == nil
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if got, err = widen(ctx, tx, `scope_kind = $1 AND scope_value = $2 AND kind = 'network'`, &at, targets, entry.Kind, value); err != nil {
			return MeasurementErasure{}, false, err
		}
		// More targets can need more tables.
		if _, err := tx.Exec(ctx, `UPDATE measurement_erasures SET tables = $2 WHERE id = $1`, got, tables); err != nil {
			return MeasurementErasure{}, false, fmt.Errorf("datarights: widen erasure: %w", err)
		}
	case err != nil:
		return MeasurementErasure{}, false, fmt.Errorf("datarights: queue erasure: %w", err)
	}
	if created {
		if err := auth.WriteAudit(ctx, tx, actor.entry("measurements.erase_requested", "blocklist", entry.ID.String(), map[string]any{
			"erasure_id": got.String(), "origin": origin, "kind": entry.Kind, "value": value, "targets": len(targets),
			"cutoff": at.UTC().Format(time.RFC3339)})); err != nil {
			return MeasurementErasure{}, false, err
		}
	}
	e, err := GetErasure(ctx, tx, got)
	return e, created, err
}

// ErasureFilter selects erasures. Zero fields do not filter.
type ErasureFilter struct {
	Kind   string
	Status []string
	NodeID *uuid.UUID
	// Owner limits the list to node erasures of nodes the user owns.
	Owner *uuid.UUID
	// Before is the (created_at, id) of the last row of the previous page.
	BeforeAt *time.Time
	BeforeID uuid.UUID
	Limit    int
}

// ListErasures returns erasures, newest first.
func ListErasures(ctx context.Context, q auth.Querier, f ErasureFilter) ([]MeasurementErasure, error) {
	where := []string{"true"}
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.Kind != "" {
		add("e.kind = $%d", f.Kind)
	}
	if len(f.Status) > 0 {
		add("e.status = ANY($%d)", f.Status)
	}
	if f.NodeID != nil {
		add("e.node_id = $%d", *f.NodeID)
	}
	if f.Owner != nil {
		add("e.kind = 'node' AND e.node_id IN (SELECT id FROM nodes WHERE owner_user_id = $%d)", *f.Owner)
	}
	if f.BeforeAt != nil {
		args = append(args, *f.BeforeAt, f.BeforeID)
		where = append(where, fmt.Sprintf("(e.created_at, e.id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	args = append(args, f.Limit)
	sql := `SELECT ` + erasureCols + ` FROM measurement_erasures e WHERE ` + joinAnd(where) +
		fmt.Sprintf(` ORDER BY e.created_at DESC, e.id DESC LIMIT $%d`, len(args))
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("datarights: list erasures: %w", err)
	}
	defer rows.Close()
	out := []MeasurementErasure{}
	for rows.Next() {
		e, err := scanErasure(rows)
		if err != nil {
			return nil, fmt.Errorf("datarights: scan erasure: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func joinAnd(parts []string) string {
	out := parts[0]
	for _, p := range parts[1:] {
		out += " AND " + p
	}
	return out
}
