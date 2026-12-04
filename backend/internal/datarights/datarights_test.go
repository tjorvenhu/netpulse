package datarights

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	ch    driver.Conn
	clock *clock
	w     *Worker
}

func newEnv(t *testing.T, withCH bool) *env {
	t.Helper()
	e := &env{t: t, pool: testdb.Postgres(t), clock: &clock{t: time.Now().UTC().Truncate(time.Second)}}
	if withCH {
		e.ch = testdb.ClickHouse(t)
	}
	e.w = New(Deps{Pool: e.pool, CH: e.ch, Now: e.clock.Now}, Config{})
	return e
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) node(name, status string, owner *uuid.UUID) uuid.UUID {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO nodes (id, name, public_id, status, owner_user_id, plan_version) VALUES ($1, $2, $3, $4, $5, 'v0')`,
		id, name, "pub-"+name, status, owner)
	return id
}

func (e *env) target(slug, host string, asn int64) uuid.UUID {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	var a any
	if asn > 0 {
		a = asn
	}
	e.exec(`INSERT INTO targets (id, slug, name, category, host, asn, status) VALUES ($1, $2, $5, 'service', $3, $4, 'approved')`, id, slug, host, a, slug)
	return id
}

// measure writes one raw measurement of a recurring task (job_id zero, as
// agg_perspective_1m expects) and the rows that come with it:
// the materialized views fill the rollups from it, and a traceroute,
// a throughput test and a heartbeat row carry the node ID as well.
func (e *env) measure(node, target uuid.UUID, at time.Time, resolved string) {
	e.t.Helper()
	ctx := context.Background()
	ts := at.UTC().Format("2006-01-02 15:04:05.000")
	stmts := []string{
		fmt.Sprintf(`INSERT INTO measurements (result_id, node_id, target_id, task_id, job_id, type, scheduled_at, started_at, received_at,
			success, ip_version, resolved_ip, node_country, node_asn, latency_ms) VALUES
			(generateUUIDv4(), '%s', '%s', generateUUIDv4(), toUUID('00000000-0000-0000-0000-000000000000'), 'ping', '%s', '%s', '%s', 1, 4, '%s', 'DE', 64500, 12.5)`,
			node, target, ts, ts, ts, resolved),
		fmt.Sprintf(`INSERT INTO traceroutes (result_id, node_id, target_id, task_id, job_id, started_at, received_at, ip_version, reached, hop_count)
			VALUES (generateUUIDv4(), '%s', '%s', generateUUIDv4(), generateUUIDv4(), '%s', '%s', 4, 1, 5)`, node, target, ts, ts),
		fmt.Sprintf(`INSERT INTO throughputs (result_id, node_id, target_id, task_id, job_id, started_at, received_at, ip_version, success, direction, quality)
			VALUES (generateUUIDv4(), '%s', '%s', generateUUIDv4(), generateUUIDv4(), '%s', '%s', 4, 1, 'download', 100)`, node, target, ts, ts),
		fmt.Sprintf(`INSERT INTO node_metrics (node_id, at, status) VALUES ('%s', '%s', 'online')`, node, ts),
	}
	for _, s := range stmts {
		if err := e.ch.Exec(ctx, s); err != nil {
			e.t.Fatal(err)
		}
	}
}

// rows counts the rows of a ClickHouse table that match cond.
func (e *env) rows(table, cond string) uint64 {
	e.t.Helper()
	var n uint64
	if err := e.ch.QueryRow(context.Background(), `SELECT count() FROM `+table+` WHERE `+cond).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", table, err)
	}
	return n
}

func (e *env) nodeRows(node uuid.UUID) map[string]uint64 {
	out := map[string]uint64{}
	for _, name := range NodeTables() {
		out[name] = e.rows(name, "node_id = '"+node.String()+"'")
	}
	return out
}

func (e *env) run() {
	e.t.Helper()
	ran, err := e.w.RunOnce(context.Background())
	if err != nil || !ran {
		e.t.Fatalf("worker pass: ran %v, %v", ran, err)
	}
}

func (e *env) queueNode(node uuid.UUID, origin string) (MeasurementErasure, bool) {
	e.t.Helper()
	var out MeasurementErasure
	var created bool
	err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		var err error
		out, created, err = QueueNodeErasure(context.Background(), tx, node, origin, System, e.clock.Now())
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out, created
}

func TestParseGrace(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 14 * 24 * time.Hour, "1": 24 * time.Hour, " 30 ": 30 * 24 * time.Hour, "90": 90 * 24 * time.Hour} {
		if got, err := ParseGrace(v); err != nil || got != want {
			t.Errorf("%q: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"0", "91", "-3", "two weeks", "1.5"} {
		if _, err := ParseGrace(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestConditions(t *testing.T) {
	cut := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	node := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	j := job{kind: KindNode, nodeID: node, cutoff: &cut}
	m, _ := tableByName("measurements")
	a1, _ := tableByName("agg_1m")
	if c, ok := j.condition(m); !ok || c != "node_id = toUUID('01900000-0000-7000-8000-000000000001') AND started_at <= fromUnixTimestamp64Milli(toInt64(1796378400000), 'UTC')" {
		t.Errorf("node condition: %q", c)
	}
	if _, ok := j.condition(a1); ok {
		t.Error("a node erasure must not touch the rollups per target")
	}
	nj := job{kind: KindNetwork}
	if _, ok := nj.condition(m); ok {
		t.Error("a network erasure without targets or prefixes matches rows")
	}
	if got := NodeTables(); !slices.Equal(got, []string{"measurements", "traceroutes", "throughputs", "node_metrics", "agg_node_1h", "agg_node_target_1m", "agg_perspective_1m"}) {
		t.Errorf("node tables: %v", got)
	}
}

func TestNodeErasure(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	gone := e.node("DE-FRA-RES-001", "retired", nil)
	kept := e.node("DE-FRA-RES-002", "online", nil)
	target := e.target("resolver", "192.0.2.53", 64500)
	// Spread over almost two days, so the rows lie in several daily
	// partitions, and inside the shortest TTL (agg_node_target_1m, 2 days).
	for d := range 3 {
		at := e.clock.Now().Add(-time.Duration(d)*20*time.Hour - time.Hour)
		e.measure(gone, target, at, "192.0.2.53")
		e.measure(kept, target, at, "192.0.2.53")
	}
	before := e.nodeRows(gone)
	for name, n := range before {
		if n == 0 {
			t.Fatalf("fixture: no %s rows of the node", name)
		}
	}
	keptBefore := e.nodeRows(kept)
	aggBefore := e.rows("agg_1m", "target_id = '"+target.String()+"'")

	er, created := e.queueNode(gone, OriginAdmin)
	if !created || er.Status != StatusPending || er.Cutoff != nil || len(er.Tables) != 7 {
		t.Fatalf("queued: %+v", er)
	}
	// Asking again returns the open request.
	again, created := e.queueNode(gone, OriginOwner)
	if created || again.ID != er.ID {
		t.Fatalf("second request: created %v, %s vs %s", created, again.ID, er.ID)
	}
	e.run()

	for name, n := range e.nodeRows(gone) {
		if n != 0 {
			t.Errorf("%s still holds %d rows of the erased node", name, n)
		}
	}
	for name, n := range e.nodeRows(kept) {
		if n != keptBefore[name] {
			t.Errorf("%s rows of the other node: %d, before %d", name, n, keptBefore[name])
		}
	}
	if n := e.rows("agg_1m", "target_id = '"+target.String()+"'"); n != aggBefore {
		t.Errorf("rollup per target changed: %d, before %d", n, aggBefore)
	}
	done, err := GetErasure(ctx, e.pool, uuid.MustParse(er.ID))
	if err != nil {
		t.Fatal(err)
	}
	var total uint64
	for _, n := range before {
		total += n
	}
	if done.Status != StatusDone || done.FinishedAt == nil || len(done.TablesDone) != 7 || done.RowsDeleted != int64(total) || done.Attempts != 0 {
		t.Errorf("finished: %+v (rows before %d)", done, total)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'measurements.erased' AND entity_type = 'node' AND entity_id = $1`, gone.String()); n != 1 {
		t.Errorf("audit rows of the erasure: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'measurements.erase_requested' AND entity_id = $1`, gone.String()); n != 1 {
		t.Errorf("audit rows of the request: %d", n)
	}
	// A new request after the first finished starts over and finds nothing.
	third, created := e.queueNode(gone, OriginAdmin)
	if !created || third.ID == er.ID {
		t.Fatal("a finished request blocked a new one")
	}
	e.run()
	if d, _ := GetErasure(ctx, e.pool, uuid.MustParse(third.ID)); d.Status != StatusDone || d.RowsDeleted != 0 {
		t.Errorf("repeated erasure: %+v", d)
	}
}

// An active node keeps what it measures after the request.
func TestNodeErasureCutoff(t *testing.T) {
	e := newEnv(t, true)
	n := e.node("DE-BER-RES-003", "online", nil)
	target := e.target("web", "web.example.org", 0)
	e.measure(n, target, e.clock.Now().Add(-2*time.Hour), "198.51.100.7")
	er, _ := e.queueNode(n, OriginOwner)
	if er.Cutoff == nil || !er.Cutoff.Equal(e.clock.Now()) {
		t.Fatalf("cutoff of an active node: %+v", er.Cutoff)
	}
	e.clock.Add(time.Minute)
	e.measure(n, target, e.clock.Now(), "198.51.100.7")
	e.run()
	if got := e.rows("measurements", "node_id = '"+n.String()+"'"); got != 1 {
		t.Errorf("measurements left: %d, want the one after the cutoff", got)
	}
	if got := e.rows("node_metrics", "node_id = '"+n.String()+"'"); got != 1 {
		t.Errorf("heartbeats left: %d", got)
	}
	// Retiring the node and asking again widens an open request to every
	// row; here the first one is done, so a new one takes the rest.
	e.exec(`UPDATE nodes SET status = 'retired' WHERE id = $1`, n)
	er2, created := e.queueNode(n, OriginOwner)
	if !created || er2.Cutoff != nil {
		t.Fatalf("request for the retired node: %+v", er2)
	}
	e.run()
	for name, c := range e.nodeRows(n) {
		if c != 0 {
			t.Errorf("%s: %d rows left", name, c)
		}
	}
}

// A request that reaches further widens the open one and clears its tables
// again; a crash between tables resumes with the tables not done.
func TestErasureWidenAndResume(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	n := e.node("FR-PAR-RES-004", "online", nil)
	target := e.target("t", "t.example.org", 0)
	e.measure(n, target, e.clock.Now().Add(-time.Hour), "198.51.100.9")
	er, _ := e.queueNode(n, OriginOwner)
	// As if a process had cleared two tables and died.
	e.exec(`UPDATE measurement_erasures SET status = 'running', tables_done = '{measurements,traceroutes}' WHERE id = $1`, er.ID)
	e.run()
	if got := e.rows("measurements", "node_id = '"+n.String()+"'"); got != 1 {
		t.Errorf("a table marked done was cleared again: %d rows", got)
	}
	if got := e.rows("throughputs", "node_id = '"+n.String()+"'"); got != 0 {
		t.Errorf("a table not done was skipped: %d rows", got)
	}
	d, _ := GetErasure(ctx, e.pool, uuid.MustParse(er.ID))
	if d.Status != StatusDone {
		t.Fatalf("after resume: %+v", d)
	}

	er2, _ := e.queueNode(n, OriginOwner)
	e.exec(`UPDATE measurement_erasures SET status = 'running', tables_done = '{measurements,traceroutes}' WHERE id = $1`, er2.ID)
	e.exec(`UPDATE nodes SET status = 'retired' WHERE id = $1`, n)
	wide, created := e.queueNode(n, OriginAdmin)
	if created || wide.ID != er2.ID || wide.Cutoff != nil || len(wide.TablesDone) != 0 {
		t.Fatalf("widened: created %v %+v", created, wide)
	}
	e.run()
	for name, c := range e.nodeRows(n) {
		if c != 0 {
			t.Errorf("%s: %d rows left", name, c)
		}
	}
}

func TestErasureRetriesAndFails(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	n := e.node("NL-AMS-DC-005", "retired", nil)
	target := e.target("x", "x.example.org", 0)
	e.measure(n, target, e.clock.Now().Add(-time.Hour), "198.51.100.10")
	er, _ := e.queueNode(n, OriginAdmin)
	e.exec(`UPDATE measurement_erasures SET tables = array_append(tables, 'no_such_table') WHERE id = $1`, er.ID)
	// The unknown name is skipped like a table without matching rows.
	e.run()
	d, _ := GetErasure(ctx, e.pool, uuid.MustParse(er.ID))
	if d.Status != StatusDone {
		t.Fatalf("unknown table: %+v", d)
	}

	// A table that ClickHouse refuses: the erasure waits and then fails.
	e.measure(n, target, e.clock.Now().Add(-time.Hour), "198.51.100.10")
	er2, _ := e.queueNode(n, OriginAdmin)
	if err := e.ch.Exec(ctx, `RENAME TABLE traceroutes TO traceroutes_away`); err != nil {
		t.Fatal(err)
	}
	w := New(Deps{Pool: e.pool, CH: e.ch, Now: e.clock.Now}, Config{MaxAttempts: 2})
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatalf("a retry is not an error of the pass: %v", err)
	}
	d, _ = GetErasure(ctx, e.pool, uuid.MustParse(er2.ID))
	if d.Status != StatusRunning || d.Attempts != 1 || !strings.Contains(d.LastError, "traceroutes") || !slices.Contains(d.TablesDone, "measurements") {
		t.Fatalf("after one failure: %+v", d)
	}
	// Not due yet.
	_, _ = w.RunOnce(ctx)
	if d, _ = GetErasure(ctx, e.pool, uuid.MustParse(er2.ID)); d.Attempts != 1 {
		t.Fatalf("retried before its time: %+v", d)
	}
	e.clock.Add(2 * time.Minute)
	if _, err := w.RunOnce(ctx); err == nil {
		t.Error("a failed erasure is not reported")
	}
	if d, _ = GetErasure(ctx, e.pool, uuid.MustParse(er2.ID)); d.Status != StatusFailed || d.FinishedAt == nil {
		t.Fatalf("after the last attempt: %+v", d)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'measurements.erase_failed'`); n != 1 {
		t.Errorf("failure audit rows: %d", n)
	}
	if err := e.ch.Exec(ctx, `RENAME TABLE traceroutes_away TO traceroutes`); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkErasure(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	n1 := e.node("DE-FRA-RES-010", "online", nil)
	n2 := e.node("US-NYC-DC-011", "online", nil)
	inside := e.target("inside", "192.0.2.10", 0)        // address in the prefix
	byName := e.target("by-name", "www.example.net", 0)  // resolves into the prefix sometimes
	byASN := e.target("by-asn", "as.example.com", 64511) // other entry kind, untouched here
	outside := e.target("outside", "198.51.100.20", 0)
	at := e.clock.Now().Add(-time.Hour)
	for _, n := range []uuid.UUID{n1, n2} {
		e.measure(n, inside, at, "192.0.2.10")
		e.measure(n, byName, at, "192.0.2.77")
		e.measure(n, byName, at.Add(time.Minute), "203.0.113.5")
		e.measure(n, byASN, at, "203.0.113.9")
		e.measure(n, outside, at, "198.51.100.20")
	}
	entry := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO target_blocklist (id, kind, value, origin, reason) VALUES ($1, 'cidr', '192.0.2.0/24', 'opt_out', 'operator asked')`, entry)
	outsideAgg := e.rows("agg_1m", "target_id = '"+outside.String()+"'")
	byNameAgg := e.rows("agg_1m", "target_id = '"+byName.String()+"'")

	var er MeasurementErasure
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		var err error
		er, _, err = QueueNetworkErasure(ctx, tx, BlocklistRef{ID: entry, Kind: "cidr", Value: "192.0.2.0/24"}, OriginOptOut, System, e.clock.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if er.Kind != KindNetwork || er.Targets != 1 || er.ScopeValue != "192.0.2.0/24" || !slices.Contains(er.Tables, "agg_1d") {
		t.Fatalf("queued: %+v", er)
	}
	e.run()

	if got := e.rows("measurements", "target_id = '"+inside.String()+"'"); got != 0 {
		t.Errorf("raw rows of the covered target: %d", got)
	}
	for _, table := range []string{"traceroutes", "throughputs", "agg_1m", "agg_5m", "agg_1h", "agg_1d", "agg_node_target_1m", "agg_perspective_1m"} {
		if got := e.rows(table, "target_id = '"+inside.String()+"'"); got != 0 {
			t.Errorf("%s rows of the covered target: %d", table, got)
		}
	}
	if got := e.rows("measurements", "target_id = '"+byName.String()+"' AND resolved_ip = '192.0.2.77'"); got != 0 {
		t.Errorf("raw rows that measured an address in the prefix: %d", got)
	}
	if got := e.rows("measurements", "target_id = '"+byName.String()+"' AND resolved_ip = '203.0.113.5'"); got != 2 {
		t.Errorf("raw rows of the named target outside the prefix: %d, want 2", got)
	}
	for _, tg := range []uuid.UUID{outside, byASN} {
		if got := e.rows("measurements", "target_id = '"+tg.String()+"'"); got != 2 {
			t.Errorf("rows of an uncovered target: %d", got)
		}
	}
	if got := e.rows("agg_1m", "target_id = '"+outside.String()+"'"); got != outsideAgg {
		t.Errorf("rollup of an uncovered target: %d, before %d", got, outsideAgg)
	}
	if got := e.rows("agg_1m", "target_id = '"+byName.String()+"'"); got != byNameAgg {
		t.Errorf("rollup of the named target changed: %d, before %d", got, byNameAgg)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'measurements.erased' AND entity_type = 'blocklist' AND entity_id = $1`, entry.String()); n != 1 {
		t.Errorf("audit rows: %d", n)
	}

	// An AS entry covers the targets with that AS number.
	asEntry := uuid.Must(uuid.NewV7())
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		var err error
		er, _, err = QueueNetworkErasure(ctx, tx, BlocklistRef{ID: asEntry, Kind: "asn", Value: "AS64511"}, OriginAdmin, System, e.clock.Now())
		return err
	})
	if err != nil || er.Targets != 1 || slices.Contains(er.Tables, "node_metrics") {
		t.Fatalf("AS erasure: %v %+v", err, er)
	}
	e.run()
	if got := e.rows("measurements", "target_id = '"+byASN.String()+"'"); got != 0 {
		t.Errorf("rows of the AS target: %d", got)
	}
	// An entry that matches nothing is refused.
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		_, _, err := QueueNetworkErasure(ctx, tx, BlocklistRef{ID: uuid.Must(uuid.NewV7()), Kind: "hostname", Value: "nothing.example"}, OriginAdmin, System, e.clock.Now())
		return err
	})
	if err == nil {
		t.Error("an entry without targets was queued")
	}
}

func (e *env) user(email string) uuid.UUID {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO users (id, email, role, password_hash) VALUES ($1, $2, 'contributor', 'x')`, id, email)
	return id
}

func (e *env) tx(fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(context.Background(), e.pool, fn)
}

// The grace period with an injected clock: the worker deletes the account
// only after the scheduled time, a sign-in in between cancels, and the
// erasure flag queues erasures for the nodes.
func TestAccountDeletionSchedule(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	alice := e.user("alice@example.org")
	bob := e.user("bob@example.org")
	a1 := e.node("DE-FRA-RES-020", "online", &alice)
	a2 := e.node("DE-FRA-RES-021", "offline", &alice)
	a3 := e.node("DE-FRA-RES-022", "online", &alice)
	e.exec(`UPDATE nodes SET paused = true, paused_reason = 'on holiday' WHERE id = $1`, a3)
	b1 := e.node("US-NYC-DC-023", "online", &bob)
	e.exec(`INSERT INTO sessions (id, user_id, token_hash, expires_at) VALUES ($1, $2, 'h1', now() + interval '1 day')`, uuid.Must(uuid.NewV7()), alice)
	actor := Actor{Type: auth.ActorUser, ID: &alice, Label: "alice@example.org"}

	var s Scheduled
	if err := e.tx(func(tx pgx.Tx) error {
		var err error
		s, err = RequestDeletion(ctx, tx, alice, e.clock.Now(), 14*24*time.Hour, true, actor)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if s.NodesPaused != 2 || !s.ScheduledAt.Equal(e.clock.Now().Add(14*24*time.Hour)) {
		t.Fatalf("scheduled: %+v", s)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = ANY($1) AND paused AND paused_reason = $2 AND pending_commands @> '[{"type": "pause"}]'`,
		[]uuid.UUID{a1, a2}, PauseReason); n != 2 {
		t.Errorf("nodes paused for the deletion: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = $1 AND revoked_at IS NULL`, alice); n != 0 {
		t.Error("a session survived the request")
	}
	// Requesting again changes nothing.
	if err := e.tx(func(tx pgx.Tx) error {
		again, err := RequestDeletion(ctx, tx, alice, e.clock.Now().Add(time.Hour), 14*24*time.Hour, false, actor)
		if err == nil && (!again.Already || !again.ScheduledAt.Equal(s.ScheduledAt)) {
			t.Errorf("second request: %+v", again)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Not yet.
	e.clock.Add(14*24*time.Hour - time.Minute)
	e.run()
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, alice); n != 1 {
		t.Fatal("deleted before the grace period was over")
	}
	e.clock.Add(2 * time.Minute)
	e.run()
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, alice); n != 0 {
		t.Fatal("not deleted after the grace period")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = ANY($1) AND owner_user_id IS NULL AND status = 'retired'`, []uuid.UUID{a1, a2, a3}); n != 3 {
		t.Errorf("retired nodes of the deleted account: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM measurement_erasures WHERE node_id = ANY($1) AND origin = 'account_deletion' AND cutoff IS NULL AND requested_by IS NULL`,
		[]uuid.UUID{a1, a2, a3}); n != 3 {
		t.Errorf("erasures queued by the deletion: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.delete' AND entity_id = $1 AND actor_type = 'system' AND details->>'by' = 'schedule'`, alice.String()); n != 1 {
		t.Error("no audit row of the scheduled deletion")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND owner_user_id = $2 AND status = 'online' AND NOT paused`, b1, bob); n != 1 {
		t.Error("bob's node changed")
	}
}

func TestAccountDeletionCancel(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	carol := e.user("carol@example.org")
	c1 := e.node("SE-STO-RES-030", "online", &carol)
	c2 := e.node("SE-STO-RES-031", "online", &carol)
	actor := Actor{Type: auth.ActorUser, ID: &carol, Label: "carol@example.org"}
	if err := e.tx(func(tx pgx.Tx) error {
		_, err := RequestDeletion(ctx, tx, carol, e.clock.Now(), 24*time.Hour, false, actor)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The owner's own choice wins over the cancellation: c2 was paused by
	// hand in between and stays paused.
	e.exec(`UPDATE nodes SET paused_reason = 'moving house' WHERE id = $1`, c2)
	hook := CancelOnSignIn(e.clock.Now)
	var cancelled bool
	if err := e.tx(func(tx pgx.Tx) error {
		var err error
		cancelled, err = hook(ctx, tx, carol, actor.IP)
		return err
	}); err != nil || !cancelled {
		t.Fatalf("sign-in hook: %v %v", cancelled, err)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1 AND deletion_requested_at IS NULL AND deletion_scheduled_at IS NULL AND deletion_paused_nodes = '{}'`, carol); n != 1 {
		t.Error("the marks stayed")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND NOT paused AND pending_commands @> '[{"type": "resume"}]'`, c1); n != 1 {
		t.Error("the node paused for the deletion does not measure again")
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE id = $1 AND paused AND paused_reason = 'moving house'`, c2); n != 1 {
		t.Error("a node the owner paused by hand was resumed")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'account.deletion_cancelled' AND details->>'by' = 'sign_in' AND actor_label = 'carol@example.org'`); n != 1 {
		t.Error("no audit row of the cancellation")
	}
	// Nothing pending: the hook does nothing, the worker deletes nothing.
	if err := e.tx(func(tx pgx.Tx) error {
		c, err := hook(ctx, tx, carol, actor.IP)
		if c {
			t.Error("cancelled twice")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(48 * time.Hour)
	e.run()
	if n := e.count(`SELECT count(*) FROM users WHERE id = $1`, carol); n != 1 {
		t.Fatal("a cancelled deletion was carried out")
	}
}

// Staff accounts cannot request their deletion, and an owner of a shared
// organization is told at request time.
func TestAccountDeletionRefusals(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	op := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO users (id, email, role) VALUES ($1, 'op@example.org', 'operator')`, op)
	err := e.tx(func(tx pgx.Tx) error {
		_, err := RequestDeletion(ctx, tx, op, e.clock.Now(), time.Hour, false, System)
		return err
	})
	if err != ErrStaffAccount {
		t.Errorf("staff: %v", err)
	}
	owner, member := e.user("owner@example.org"), e.user("member@example.org")
	org := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO organizations (id, slug, name) VALUES ($1, 'shared', 'Shared')`, org)
	e.exec(`INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'member')`, org, owner, member)
	err = e.tx(func(tx pgx.Tx) error {
		_, err := RequestDeletion(ctx, tx, owner, e.clock.Now(), time.Hour, false, System)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "organization") {
		t.Errorf("owner of a shared organization: %v", err)
	}
}
