package nodes

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type monitorEnv struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	ch    driver.Conn
	bus   *bus.Bus
	clock *platform.FakeClock
	seq   int

	mu     sync.Mutex
	events []bus.Message
}

// newMonitorEnv starts the fake clock at the real time: the ClickHouse rollup
// the monitor reads has a TTL, so its rows must not lie in the past.
func newMonitorEnv(t *testing.T) *monitorEnv {
	t.Helper()
	e := &monitorEnv{t: t, pool: testdb.Postgres(t), ch: testdb.ClickHouse(t), clock: platform.NewFakeClock(time.Now().UTC().Truncate(time.Second))}
	url, prefix := testdb.NATS(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.ctx = ctx
	b, err := bus.Connect(bus.Options{URL: url, Prefix: prefix, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		cancel()
		t.Fatalf("nats: %v", err)
	}
	e.bus = b
	t.Cleanup(func() {
		cancel()
		c, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		b.DeleteStreams(c)
		b.Close()
	})
	if err := b.EnsureStreams(ctx); err != nil {
		t.Fatalf("streams: %v", err)
	}
	if _, err := b.Subscribe(ctx, bus.SubjectNodeEvents+".>", func(_ context.Context, m bus.Message) error {
		e.mu.Lock()
		e.events = append(e.events, m)
		e.mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *monitorEnv) monitor(cfg MonitorConfig) *Monitor {
	if cfg.OfflineGrace == 0 {
		cfg.OfflineGrace = 15 * time.Second
	}
	if cfg.FailingEvery == 0 {
		cfg.FailingEvery = time.Second
	}
	settings := platform.NewSettings(e.pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := settings.Refresh(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	return NewMonitor(MonitorDeps{
		Pool: e.pool, ClickHouse: e.ch, Bus: e.bus, Settings: settings, Clock: e.clock,
		Logger: slog.New(slog.NewTextHandler(testLog{e.t}, nil)), Config: cfg,
	})
}

type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(string(p))
	return len(p), nil
}

func (e *monitorEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("exec: %v\n%s", err, sql)
	}
}

// node inserts a node that sent its last heartbeat just now.
func (e *monitorEnv) node(status string) uuid.UUID {
	e.t.Helper()
	e.seq++
	id := platform.NewID()
	e.exec(`INSERT INTO nodes (id, name, public_id, status, trust_level, last_heartbeat_at, online_since)
	        VALUES ($1, $2, $3, $4, 'trusted', $5, $5)`, id, FormatName(NewNameKey("DE", "FRA", "DC"), e.seq), NewPublicID(), status, e.clock.Now())
	return id
}

func (e *monitorEnv) beat(ids ...uuid.UUID) {
	e.t.Helper()
	e.exec(`UPDATE nodes SET last_heartbeat_at = $2 WHERE id = ANY($1)`, ids, e.clock.Now())
}

func (e *monitorEnv) state(id uuid.UUID) (status, health string) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.ctx, `SELECT status, health FROM nodes WHERE id = $1`, id).Scan(&status, &health); err != nil {
		e.t.Fatal(err)
	}
	return status, health
}

func (e *monitorEnv) want(id uuid.UUID, what, status, health string) {
	e.t.Helper()
	if s, h := e.state(id); s != status || h != health {
		e.t.Fatalf("%s: status=%s health=%s, want %s and %s", what, s, h, status, health)
	}
}

func (e *monitorEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("query: %v\n%s", err, sql)
	}
	return n
}

func (e *monitorEnv) tick(m *Monitor) {
	e.t.Helper()
	if err := m.Tick(e.ctx); err != nil {
		e.t.Fatalf("tick: %v", err)
	}
}

func (e *monitorEnv) busEvents(kind string) []bus.Message {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []bus.Message
	for _, m := range e.events {
		if m.Subject == bus.NodeSubject(kind) {
			out = append(out, m)
		}
	}
	return out
}

func (e *monitorEnv) waitBusEvents(kind string, n int) []bus.Message {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := e.busEvents(kind)
		if len(got) == n {
			return got
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%d %s events on the bus, want %d", len(got), kind, n)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// TestOfflineDetection uses an injected clock: a node is offline after three
// heartbeat intervals plus the grace time without a heartbeat, not before, and
// statuses an operator set are left alone.
func TestOfflineDetection(t *testing.T) {
	e := newMonitorEnv(t)
	m := e.monitor(MonitorConfig{})
	if got := m.OfflineAfter(); got != 105*time.Second {
		t.Fatalf("OfflineAfter = %s, want 1m45s (3 x 30 s + 15 s)", got)
	}
	silent := e.node("online")
	degraded := e.node("degraded")
	alive := e.node("online")
	suspicious := e.node("online")
	maintenance := e.node("maintenance")
	pending := e.node("pending")
	quarantined := e.node("quarantined")
	e.exec(`UPDATE nodes SET health = 'ok' WHERE id = ANY($1)`, []uuid.UUID{silent, alive})
	e.exec(`UPDATE nodes SET health = 'overloaded', agent_state = 'limited' WHERE id = $1`, degraded)
	e.exec(`UPDATE nodes SET health = 'suspicious' WHERE id = $1`, suspicious)

	e.clock.Advance(105 * time.Second)
	e.beat(alive)
	e.tick(m)
	e.want(silent, "exactly at the limit", "online", "ok")
	e.want(degraded, "exactly at the limit", "degraded", "overloaded")
	if n := e.count(`SELECT count(*) FROM node_events`); n != 0 {
		t.Fatalf("events before anything happened: %d", n)
	}

	e.clock.Advance(time.Second)
	e.tick(m)
	e.want(silent, "past the limit", "offline", "unknown")
	e.want(degraded, "past the limit", "offline", "unknown")
	e.want(suspicious, "past the limit", "offline", "suspicious")
	e.want(alive, "heartbeating node", "online", "ok")
	e.want(maintenance, "maintenance", "maintenance", "unknown")
	e.want(pending, "pending", "pending", "unknown")
	e.want(quarantined, "quarantined", "quarantined", "unknown")

	var reason string
	var onlineSince *time.Time
	var changedAt time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT status_reason, online_since, status_changed_at FROM nodes WHERE id = $1`, silent).Scan(&reason, &onlineSince, &changedAt); err != nil {
		t.Fatal(err)
	}
	if reason != ReasonNoHeartbeat || onlineSince != nil || !changedAt.Equal(e.clock.Now()) {
		t.Fatalf("offline node: reason=%q online_since=%v status_changed_at=%s", reason, onlineSince, changedAt)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE kind = 'status_change' AND severity = 'warning'
	                 AND details->>'to' = 'offline' AND details->>'reason' = 'no heartbeat'`); n != 3 {
		t.Fatalf("offline events = %d, want 3", n)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND details->>'from' = 'degraded'`, degraded); n != 1 {
		t.Fatalf("event of the degraded node does not name its previous status")
	}
	msgs := e.waitBusEvents(bus.NodeEventStatus, 3)
	var ev Event
	if err := msgs[0].Decode(&ev); err != nil || ev.Kind != KindStatusChange || ev.Details["to"] != "offline" {
		t.Fatalf("bus event: %+v (%v)", ev, err)
	}
	// Three of four online nodes lost, but below the minimum of five: no alarm.
	if n := e.count(`SELECT count(*) FROM audit_logs`); n != 0 {
		t.Fatalf("audit entries = %d, want 0", n)
	}

	// Nothing happens twice.
	e.clock.Advance(10 * time.Second)
	e.beat(alive)
	e.tick(m)
	if n := e.count(`SELECT count(*) FROM node_events`); n != 3 {
		t.Fatalf("events after a second evaluation = %d, want 3", n)
	}

	// The interval is a setting.
	e.exec(`INSERT INTO system_settings (key, value) VALUES ($1, '60'::jsonb)`, platform.SettingHeartbeatIntervalSec)
	if got := e.monitor(MonitorConfig{}).OfflineAfter(); got != 195*time.Second {
		t.Fatalf("OfflineAfter with a 60 s interval = %s, want 3m15s", got)
	}
}

// TestOfflineAfterControllerStart: a controller that was down could not
// receive heartbeats. It waits one offline period before it judges anybody.
func TestOfflineAfterControllerStart(t *testing.T) {
	e := newMonitorEnv(t)
	loyal := e.node("online")
	gone := e.node("online")
	e.clock.Advance(time.Hour) // controller outage

	m := e.monitor(MonitorConfig{})
	e.tick(m)
	e.want(loyal, "right after the start", "online", "ok")
	e.want(gone, "right after the start", "online", "ok")

	e.clock.Advance(50 * time.Second)
	e.beat(loyal)
	e.clock.Advance(56 * time.Second)
	e.tick(m)
	e.want(loyal, "one period after the start", "online", "ok")
	e.want(gone, "one period after the start", "offline", "unknown")
}

func TestMassOffline(t *testing.T) {
	e := newMonitorEnv(t)
	m := e.monitor(MonitorConfig{})
	var all []uuid.UUID
	for range 10 {
		all = append(all, e.node("online"))
	}

	// Two of ten: an ordinary loss.
	e.clock.Advance(106 * time.Second)
	e.beat(all[2:]...)
	e.tick(m)
	if n := e.count(`SELECT count(*) FROM nodes WHERE status = 'offline'`); n != 2 {
		t.Fatalf("offline = %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, AuditMassOffline); n != 0 {
		t.Fatal("alarm for two lost nodes")
	}

	// Five of the remaining eight at once: the platform is the suspect.
	e.clock.Advance(5 * time.Minute)
	e.beat(all[7:]...)
	e.tick(m)
	if n := e.count(`SELECT count(*) FROM nodes WHERE status = 'offline'`); n != 7 {
		t.Fatalf("offline = %d, want 7", n)
	}
	var lost, before int
	if err := e.pool.QueryRow(e.ctx, `SELECT (details->>'lost')::int, (details->>'previously_online')::int FROM audit_logs
	                                  WHERE action = $1 AND actor_type = 'system'`, AuditMassOffline).Scan(&lost, &before); err != nil {
		t.Fatalf("audit entry: %v", err)
	}
	if lost != 5 || before != 8 {
		t.Fatalf("audit entry: lost=%d previously_online=%d, want 5 and 8", lost, before)
	}
	var ev MassOfflineEvent
	if err := e.waitBusEvents(bus.NodeEventMassOffline, 1)[0].Decode(&ev); err != nil || ev.Lost != 5 || ev.PreviouslyOnline != 8 || ev.Share != 0.625 {
		t.Fatalf("bus event: %+v (%v)", ev, err)
	}

	// The alarm is raised once, not on every evaluation.
	e.clock.Advance(10 * time.Second)
	e.beat(all[7:]...)
	e.tick(m)
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, AuditMassOffline); n != 1 {
		t.Fatalf("audit entries = %d, want 1", n)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(e.busEvents(bus.NodeEventMassOffline)); n != 1 {
		t.Fatalf("mass offline events = %d, want 1", n)
	}
	if ev.ProblemID == uuid.Nil || e.count(`SELECT count(*) FROM platform_problems WHERE kind = 'mass_offline' AND resolved_at IS NULL AND id = $1`, ev.ProblemID) != 1 {
		t.Fatalf("no open problem for the mass offline %s", ev.ProblemID)
	}

	// The lost nodes come back one by one, as their agents reach the
	// controller again. Three of five are not enough.
	back := func(ids ...uuid.UUID) {
		e.exec(`UPDATE nodes SET status = 'online', status_changed_at = $2, last_heartbeat_at = $2 WHERE id = ANY($1)`, ids, e.clock.Now())
	}
	e.clock.Advance(10 * time.Second)
	back(all[2:5]...)
	e.beat(all[7:]...)
	e.tick(m)
	time.Sleep(200 * time.Millisecond)
	if n := len(e.busEvents(bus.NodeEventMassOfflineResolved)); n != 0 {
		t.Fatalf("resolved with three of five nodes back")
	}
	// The fourth is 80 percent: the mass offline is over.
	e.clock.Advance(10 * time.Second)
	back(all[5])
	e.beat(append(all[2:6], all[7:]...)...)
	e.tick(m)
	var end MassOfflineResolvedEvent
	if err := e.waitBusEvents(bus.NodeEventMassOfflineResolved, 1)[0].Decode(&end); err != nil || !end.Recovered || end.Lost != 5 ||
		end.Remaining != 1 || end.ProblemID != ev.ProblemID || !end.Since.Equal(ev.At) {
		t.Fatalf("resolved event %+v (%v), alarm %+v", end, err, ev)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, AuditMassOfflineResolved); n != 1 {
		t.Fatalf("audit entries of the end = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM platform_problems WHERE id = $1 AND resolution = 'recovered'`, ev.ProblemID); n != 1 {
		t.Fatal("problem not resolved as recovered")
	}
	// Ended once.
	e.clock.Advance(10 * time.Second)
	e.beat(append(all[2:6], all[7:]...)...)
	e.tick(m)
	time.Sleep(200 * time.Millisecond)
	if n := len(e.busEvents(bus.NodeEventMassOfflineResolved)); n != 1 {
		t.Fatalf("resolved events = %d, want 1", n)
	}
}

// A mass offline whose nodes do not come back is closed after its time limit
// and says so. A second wave while it is open raises no second alarm and
// counts towards the lost nodes.
func TestMassOfflineExpires(t *testing.T) {
	e := newMonitorEnv(t)
	m := e.monitor(MonitorConfig{MassOfflineMaxDuration: 30 * time.Minute})
	var all []uuid.UUID
	for range 20 {
		all = append(all, e.node("online"))
	}
	e.clock.Advance(106 * time.Second)
	e.beat(all[10:]...)
	e.tick(m)
	var ev MassOfflineEvent
	if err := e.waitBusEvents(bus.NodeEventMassOffline, 1)[0].Decode(&ev); err != nil || ev.Lost != 10 {
		t.Fatalf("alarm %+v %v", ev, err)
	}
	// A second wave ten minutes later.
	e.clock.Advance(10 * time.Minute)
	e.beat(all[16:]...)
	e.tick(m)
	time.Sleep(200 * time.Millisecond)
	if n := len(e.busEvents(bus.NodeEventMassOffline)); n != 1 {
		t.Fatalf("alarms = %d, want 1", n)
	}
	e.clock.Advance(21 * time.Minute)
	e.beat(all[16:]...)
	e.tick(m)
	var end MassOfflineResolvedEvent
	if err := e.waitBusEvents(bus.NodeEventMassOfflineResolved, 1)[0].Decode(&end); err != nil || end.Recovered || end.Lost != 16 || end.Remaining != 16 {
		t.Fatalf("resolved event %+v (%v)", end, err)
	}
	if n := e.count(`SELECT count(*) FROM platform_problems WHERE id = $1 AND resolution = 'expired'`, ev.ProblemID); n != 1 {
		t.Fatal("problem not closed as expired")
	}
}

func (e *monitorEnv) rollup(node, target uuid.UUID, total, ok uint64) {
	e.t.Helper()
	if err := e.ch.Exec(e.ctx, `INSERT INTO agg_node_target_1m (bucket, target_id, node_id, total, ok) VALUES (?, ?, ?, ?, ?)`,
		e.clock.Now().Add(-2*time.Minute), target.String(), node.String(), total, ok); err != nil {
		e.t.Fatalf("clickhouse: %v", err)
	}
}

func TestDegradedHealth(t *testing.T) {
	e := newMonitorEnv(t)
	m := e.monitor(MonitorConfig{})
	healthy := e.node("online")
	limited := e.node("online")
	queueFull := e.node("online")
	stale := e.node("online")
	staleShortly := e.node("online")
	failing := e.node("online")
	failingAndLimited := e.node("online")
	failsWithEveryone := e.node("online")
	fewSamples := e.node("online")
	suspicious := e.node("online")
	maintenance := e.node("maintenance")
	all := []uuid.UUID{healthy, limited, queueFull, stale, staleShortly, failing, failingAndLimited, failsWithEveryone, fewSamples, suspicious, maintenance}

	e.exec(`UPDATE nodes SET agent_state = 'limited' WHERE id = ANY($1)`, []uuid.UUID{limited, failingAndLimited, maintenance})
	e.exec(`UPDATE nodes SET last_metrics = '{"queue_results": 9000}', local_limits = '{"max_queue_results": 10000}' WHERE id = $1`, queueFull)
	e.exec(`UPDATE nodes SET last_metrics = '{"queue_results": 8999}', local_limits = '{"max_queue_results": 10000}' WHERE id = $1`, healthy)
	e.exec(`UPDATE nodes SET plan_stale_since = $2 WHERE id = $1`, stale, e.clock.Now().Add(-11*time.Minute))
	e.exec(`UPDATE nodes SET plan_stale_since = $2 WHERE id = $1`, staleShortly, e.clock.Now().Add(-9*time.Minute))
	e.exec(`UPDATE nodes SET health = 'suspicious', agent_state = 'limited' WHERE id = $1`, suspicious)

	// Target A works for everybody but two nodes. Target B is down for
	// everybody, which says nothing about the nodes that measure it.
	targetA, targetB := platform.NewID(), platform.NewID()
	e.rollup(healthy, targetA, 40, 39)
	e.rollup(limited, targetA, 40, 40)
	e.rollup(failing, targetA, 20, 2)
	e.rollup(failingAndLimited, targetA, 20, 0)
	e.rollup(fewSamples, targetA, 9, 0)
	e.rollup(failsWithEveryone, targetB, 30, 1)
	e.rollup(stale, targetB, 30, 0)

	e.tick(m)
	e.want(healthy, "healthy node", "online", "ok")
	e.want(limited, "exhausted budget", "degraded", "overloaded")
	e.want(queueFull, "queue nearly full", "degraded", "overloaded")
	e.want(stale, "stale plan", "degraded", "stale_config")
	e.want(staleShortly, "plan stale for a short time", "online", "ok")
	e.want(failing, "failing where others succeed", "degraded", "measurements_failing")
	e.want(failingAndLimited, "failing and limited", "degraded", "measurements_failing")
	e.want(failsWithEveryone, "failing like everybody else", "online", "ok")
	e.want(fewSamples, "too few samples", "online", "ok")
	e.want(suspicious, "suspicious", "online", "suspicious")
	e.want(maintenance, "maintenance", "maintenance", "unknown")

	// Five nodes became degraded: five events. Health going from unknown to ok
	// on an online node is not an event.
	if n := e.count(`SELECT count(*) FROM node_events WHERE kind = 'status_change' AND details->>'from' = 'online' AND details->>'to' = 'degraded'`); n != 5 {
		t.Fatalf("degraded events = %d, want 5", n)
	}
	if n := e.count(`SELECT count(*) FROM node_events`); n != 5 {
		t.Fatalf("events = %d, want 5", n)
	}
	if n := e.count(`SELECT count(*) FROM node_events WHERE node_id = $1 AND details->>'health' = 'measurements_failing' AND severity = 'warning'`, failing); n != 1 {
		t.Fatal("event of the failing node lacks the health value")
	}
	if reason := ""; e.pool.QueryRow(e.ctx, `SELECT status_reason FROM nodes WHERE id = $1`, stale).Scan(&reason) != nil || reason == "" {
		t.Fatal("status_reason of a degraded node is empty")
	}
	e.waitBusEvents(bus.NodeEventStatus, 5)

	// Causes go away: the budget recovers, the plan is picked up. Nodes whose
	// cause remains stay degraded.
	e.clock.Advance(30 * time.Second)
	e.beat(all...)
	e.exec(`UPDATE nodes SET agent_state = 'running' WHERE id = ANY($1)`, []uuid.UUID{limited, failingAndLimited})
	e.exec(`UPDATE nodes SET plan_stale_since = NULL WHERE id = $1`, stale)
	e.tick(m)
	e.want(limited, "budget recovered", "online", "ok")
	e.want(stale, "plan picked up", "online", "ok")
	e.want(queueFull, "queue still full", "degraded", "overloaded")
	e.want(failingAndLimited, "still failing", "degraded", "measurements_failing")
	if n := e.count(`SELECT count(*) FROM node_events WHERE details->>'from' = 'degraded' AND details->>'to' = 'online' AND severity = 'info'`); n != 2 {
		t.Fatalf("recovery events = %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM node_events`); n != 7 {
		t.Fatalf("events = %d, want 7", n)
	}
}

// TestSingleEvaluator: with several controller processes only the one that
// holds the lock evaluates, so no transition is recorded twice.
func TestSingleEvaluator(t *testing.T) {
	e := newMonitorEnv(t)
	m := e.monitor(MonitorConfig{})
	node := e.node("online")
	e.clock.Advance(106 * time.Second)

	other, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(e.ctx, "SELECT pg_advisory_xact_lock($1)", int64(monitorLockKey)); err != nil {
		t.Fatal(err)
	}
	e.tick(m)
	e.want(node, "while another process evaluates", "online", "unknown")
	if err := other.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.tick(m)
	e.want(node, "after the lock was released", "offline", "unknown")
}
