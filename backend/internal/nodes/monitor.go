package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/problems"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// Health values the monitor assigns (nodes.health).
const (
	HealthOK                  = "ok"
	HealthMeasurementsFailing = "measurements_failing"
	HealthOverloaded          = "overloaded"
	HealthStaleConfig         = "stale_config"
	HealthSuspicious          = "suspicious" // owned by trust scoring, never touched here
	HealthUnknown             = "unknown"
)

// ReasonNoHeartbeat is nodes.status_reason of a node the monitor set offline.
const ReasonNoHeartbeat = "no heartbeat"

// AuditMassOffline is the audit_logs.action of a mass offline alarm.
const AuditMassOffline = "platform.mass_offline"

// monitorLockKey makes sure only one process evaluates nodes at a time.
const monitorLockKey = 0x4e505f4e4f4445 // "NP_NODE"

// MonitorConfig tunes the state machine. Zero values select the defaults.
type MonitorConfig struct {
	Interval time.Duration // how often nodes are evaluated, default 10 s

	// A node is offline when no heartbeat arrived for OfflineIntervals
	// heartbeat intervals (default 3) plus OfflineGrace. The grace is used as
	// given, the server passes NETPULSE_NODE_OFFLINE_GRACE (default 15 s).
	OfflineIntervals int
	OfflineGrace     time.Duration

	StaleConfigAfter time.Duration // default 10 min
	QueueNearFull    float64       // share of the agent's result queue, default 0.9

	// measurements_failing: over FailingWindow the node has at least
	// FailingMinSamples results of which at least FailingShare failed, while
	// other nodes have at least FailingMinSamples results against the same
	// targets of which at least OthersOKShare succeeded.
	FailingWindow     time.Duration // default 15 min
	FailingMinSamples int           // default 10
	FailingShare      float64       // default 0.7
	OthersOKShare     float64       // default 0.7
	FailingEvery      time.Duration // how often ClickHouse is asked, default 1 min

	// Mass offline: more than MassOfflineShare of the previously online nodes
	// went offline within one minute, and at least MassOfflineMinimum did.
	MassOfflineShare    float64       // default 0.3
	MassOfflineMinimum  int           // default 5
	MassOfflineCooldown time.Duration // default 5 min
	// The mass offline ends when at least MassOfflineRecoveredShare of the
	// nodes it lost report again (default 0.8), or, without that, after
	// MassOfflineMaxDuration (default 24 h): the nodes still offline then
	// count as single offline nodes. While it is open no second one is
	// raised.
	MassOfflineRecoveredShare float64
	MassOfflineMaxDuration    time.Duration
}

func (c *MonitorConfig) defaults() {
	if c.Interval <= 0 {
		c.Interval = 10 * time.Second
	}
	if c.OfflineIntervals <= 0 {
		c.OfflineIntervals = 3
	}
	if c.OfflineGrace < 0 {
		c.OfflineGrace = 0
	}
	if c.StaleConfigAfter <= 0 {
		c.StaleConfigAfter = 10 * time.Minute
	}
	if c.QueueNearFull <= 0 {
		c.QueueNearFull = 0.9
	}
	if c.FailingWindow <= 0 {
		c.FailingWindow = 15 * time.Minute
	}
	if c.FailingMinSamples <= 0 {
		c.FailingMinSamples = 10
	}
	if c.FailingShare <= 0 {
		c.FailingShare = 0.7
	}
	if c.OthersOKShare <= 0 {
		c.OthersOKShare = 0.7
	}
	if c.FailingEvery <= 0 {
		c.FailingEvery = time.Minute
	}
	if c.MassOfflineShare <= 0 {
		c.MassOfflineShare = 0.3
	}
	if c.MassOfflineMinimum <= 0 {
		c.MassOfflineMinimum = 5
	}
	if c.MassOfflineCooldown <= 0 {
		c.MassOfflineCooldown = 5 * time.Minute
	}
	if c.MassOfflineRecoveredShare <= 0 || c.MassOfflineRecoveredShare > 1 {
		c.MassOfflineRecoveredShare = 0.8
	}
	if c.MassOfflineMaxDuration <= 0 {
		c.MassOfflineMaxDuration = 24 * time.Hour
	}
}

// MonitorDeps are the dependencies of the state machine.
type MonitorDeps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn // optional: without it measurements_failing is never set
	Bus        bus.Publisher
	Settings   *platform.Settings
	Clock      platform.Clock
	Logger     *slog.Logger
	Health     *health.Registry      // optional
	Metrics    prometheus.Registerer // optional
	Config     MonitorConfig
}

// Monitor is the node state machine. It never overwrites the statuses
// pending, maintenance, quarantined, revoked and retired.
type Monitor struct {
	d   MonitorDeps
	cfg MonitorConfig
	// started is when this process began watching. Until one offline period
	// has passed since then, silence proves nothing: the controller itself may
	// have been down and could not have received the heartbeats.
	started time.Time

	mu          sync.Mutex
	failing     map[uuid.UUID]bool
	failingAt   time.Time
	failingOK   bool
	lastTick    time.Time
	lastTickErr error
	lastCounts  map[string]int

	transitions *prometheus.CounterVec
	nodesGauge  *prometheus.GaugeVec
}

// MassOfflineEvent is published on np.events.node.mass_offline.
type MassOfflineEvent struct {
	At               time.Time `json:"at"`
	Lost             int       `json:"lost"`              // nodes that went offline within the window
	PreviouslyOnline int       `json:"previously_online"` // online before the window
	Share            float64   `json:"share"`
	WindowSec        int       `json:"window_sec"`
	// ProblemID is the platform_problems row that stays open until the
	// mass offline is resolved.
	ProblemID uuid.UUID `json:"problem_id"`
}

// MassOfflineResolvedEvent is published on np.events.node.mass_offline_resolved
// when an announced mass offline ends: Recovered when enough of its nodes
// report again, otherwise closed after MassOfflineMaxDuration.
type MassOfflineResolvedEvent struct {
	ProblemID uuid.UUID `json:"problem_id"`
	Since     time.Time `json:"since"` // At of the MassOfflineEvent
	At        time.Time `json:"at"`
	Recovered bool      `json:"recovered"`
	Lost      int       `json:"lost"`      // nodes lost since the alarm began, the largest count seen
	Remaining int       `json:"remaining"` // of those, still offline
}

// AuditMassOfflineResolved is the audit_logs.action of the end of a mass offline.
const AuditMassOfflineResolved = "platform.mass_offline.resolved"

// NewMonitor creates the state machine.
func NewMonitor(d MonitorDeps) *Monitor {
	d.Config.defaults()
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Clock == nil {
		d.Clock = platform.SystemClock()
	}
	m := &Monitor{d: d, cfg: d.Config, started: d.Clock.Now()}
	m.transitions = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "netpulse_node_transitions_total", Help: "Node status transitions made by the state machine, by new status.",
	}, []string{"to"})
	m.nodesGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "netpulse_nodes", Help: "Nodes by status, as of the last evaluation.",
	}, []string{"status"})
	if d.Metrics != nil {
		d.Metrics.MustRegister(m.transitions, m.nodesGauge)
	}
	if d.Health != nil {
		d.Health.Register("nodes", m.healthCheck)
	}
	return m
}

// Run evaluates the nodes every Interval until ctx ends.
func (m *Monitor) Run(ctx context.Context) error {
	t := time.NewTicker(m.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
				m.d.Logger.Error("node state evaluation failed", "error", err)
			}
		}
	}
}

func (m *Monitor) heartbeatInterval() time.Duration {
	if m.d.Settings == nil {
		return 30 * time.Second
	}
	return m.d.Settings.Seconds(platform.SettingHeartbeatIntervalSec, 30*time.Second)
}

// OfflineAfter is the silence after which a node counts as offline.
func (m *Monitor) OfflineAfter() time.Duration {
	return time.Duration(m.cfg.OfflineIntervals)*m.heartbeatInterval() + m.cfg.OfflineGrace
}

// Tick runs one evaluation. Only one process at a time does the work: the
// others return at once.
func (m *Monitor) Tick(ctx context.Context) (err error) {
	now := m.d.Clock.Now()
	defer func() {
		m.mu.Lock()
		m.lastTick, m.lastTickErr = now, err
		m.mu.Unlock()
	}()

	failing, failingKnown := m.failingNodes(ctx, now)

	var out Outbox
	tx, err := m.d.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("nodes: begin: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	var locked bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", int64(monitorLockKey)).Scan(&locked); err != nil {
		return fmt.Errorf("nodes: lock: %w", err)
	}
	if !locked {
		return nil
	}
	if err := m.markOffline(ctx, tx, &out, now); err != nil {
		return err
	}
	if err := m.evaluateHealth(ctx, tx, &out, failing, failingKnown, now); err != nil {
		return err
	}
	massEnd, err := m.checkMassOfflineEnd(ctx, tx, now)
	if err != nil {
		return err
	}
	mass, err := m.checkMassOffline(ctx, tx, now)
	if err != nil {
		return err
	}
	counts, err := statusCounts(ctx, tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("nodes: commit: %w", err)
	}

	m.mu.Lock()
	m.lastCounts = counts
	m.mu.Unlock()
	m.nodesGauge.Reset()
	for status, n := range counts {
		m.nodesGauge.WithLabelValues(status).Set(float64(n))
	}
	if mass != nil {
		m.d.Logger.Error("mass offline: many nodes stopped reporting at once, treating it as a platform problem",
			"lost", mass.Lost, "previously_online", mass.PreviouslyOnline, "share", mass.Share)
		out.Add(bus.NodeSubject(bus.NodeEventMassOffline), mass)
	}
	if massEnd != nil {
		m.d.Logger.Info("mass offline ended", "recovered", massEnd.Recovered, "lost", massEnd.Lost, "remaining", massEnd.Remaining)
		out.Add(bus.NodeSubject(bus.NodeEventMassOfflineResolved), massEnd)
	}
	out.Flush(ctx, m.d.Bus, m.d.Logger)
	return nil
}

func (m *Monitor) markOffline(ctx context.Context, tx pgx.Tx, out *Outbox, now time.Time) error {
	if now.Sub(m.started) < m.OfflineAfter() {
		return nil
	}
	cutoff := now.Add(-m.OfflineAfter())
	rows, err := tx.Query(ctx, `
		WITH c AS (
			SELECT id, status FROM nodes
			WHERE status IN ('online', 'degraded', 'updating')
			  AND (last_heartbeat_at IS NULL OR last_heartbeat_at < $1)
			FOR UPDATE
		)
		UPDATE nodes n
		SET status = 'offline', status_reason = $3, status_changed_at = $2, online_since = NULL,
		    health = CASE WHEN n.health = 'suspicious' THEN n.health ELSE 'unknown' END, updated_at = $2
		FROM c WHERE n.id = c.id
		RETURNING n.id, n.name, c.status, n.health`, cutoff, now, ReasonNoHeartbeat)
	if err != nil {
		return fmt.Errorf("nodes: mark offline: %w", err)
	}
	type lost struct {
		id           uuid.UUID
		name         string
		from, health string
	}
	var all []lost
	for rows.Next() {
		var l lost
		if err := rows.Scan(&l.id, &l.name, &l.from, &l.health); err != nil {
			rows.Close()
			return fmt.Errorf("nodes: mark offline: %w", err)
		}
		all = append(all, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("nodes: mark offline: %w", err)
	}
	for _, l := range all {
		if err := RecordStatusChange(ctx, tx, out, l.id, l.name, StatusDetails{From: l.from, To: "offline", Health: l.health, Reason: ReasonNoHeartbeat}, now); err != nil {
			return err
		}
		m.transitions.WithLabelValues("offline").Inc()
	}
	return nil
}

func (m *Monitor) evaluateHealth(ctx context.Context, tx pgx.Tx, out *Outbox, failing map[uuid.UUID]bool, failingKnown bool, now time.Time) error {
	rows, err := tx.Query(ctx, `
		SELECT id, name, status, health, agent_state, plan_stale_since,
		       COALESCE((last_metrics->>'queue_results')::bigint, 0),
		       COALESCE((local_limits->>'max_queue_results')::bigint, 0)
		FROM nodes WHERE status IN ('online', 'degraded')`)
	if err != nil {
		return fmt.Errorf("nodes: load for health: %w", err)
	}
	type change struct {
		id               uuid.UUID
		name             string
		from, to, health string
		reason           string
	}
	var changes []change
	for rows.Next() {
		var (
			id                 uuid.UUID
			name, status, cur  string
			agentState         string
			staleSince         *time.Time
			queue, queueLimit  int64
			wantHealth, reason = HealthOK, ""
		)
		if err := rows.Scan(&id, &name, &status, &cur, &agentState, &staleSince, &queue, &queueLimit); err != nil {
			rows.Close()
			return fmt.Errorf("nodes: load for health: %w", err)
		}
		if cur == HealthSuspicious {
			continue
		}
		switch {
		case failing[id]:
			wantHealth, reason = HealthMeasurementsFailing, "most measurements fail while other nodes reach the same targets"
		case !failingKnown && cur == HealthMeasurementsFailing:
			wantHealth, reason = cur, "measurement data unavailable, keeping the last assessment"
		case agentState == "limited":
			wantHealth, reason = HealthOverloaded, "the agent reports an exhausted local budget"
		case queueLimit > 0 && float64(queue) >= m.cfg.QueueNearFull*float64(queueLimit):
			wantHealth, reason = HealthOverloaded, "the agent's result queue is nearly full"
		case staleSince != nil && now.Sub(*staleSince) > m.cfg.StaleConfigAfter:
			wantHealth, reason = HealthStaleConfig, "the agent has not picked up its current plan"
		}
		wantStatus := "online"
		if wantHealth != HealthOK {
			wantStatus = "degraded"
		}
		if wantStatus != status || wantHealth != cur {
			changes = append(changes, change{id, name, status, wantStatus, wantHealth, reason})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("nodes: load for health: %w", err)
	}
	for _, c := range changes {
		// The status condition keeps a concurrent change (maintenance,
		// quarantine, offline) from being overwritten.
		tag, err := tx.Exec(ctx, `
			UPDATE nodes SET status = $3, health = $4,
			       status_reason = CASE WHEN status <> $3 THEN $5 ELSE status_reason END,
			       status_changed_at = CASE WHEN status <> $3 THEN $6 ELSE status_changed_at END,
			       updated_at = $6
			WHERE id = $1 AND status = $2`, c.id, c.from, c.to, c.health, c.reason, now)
		if err != nil {
			return fmt.Errorf("nodes: update health: %w", err)
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if c.from == c.to && c.to == "online" {
			continue // unknown -> ok on an online node is not a transition
		}
		if err := RecordStatusChange(ctx, tx, out, c.id, c.name, StatusDetails{From: c.from, To: c.to, Health: c.health, Reason: c.reason}, now); err != nil {
			return err
		}
		if c.from != c.to {
			m.transitions.WithLabelValues(c.to).Inc()
		}
	}
	return nil
}

// checkMassOffline raises the alarm when a large share of the nodes that were
// online a minute ago stopped reporting. The cause is then most likely the
// platform itself (controller, proxy, DNS of the agent URL), not the Internet.
func (m *Monitor) checkMassOffline(ctx context.Context, tx pgx.Tx, now time.Time) (*MassOfflineEvent, error) {
	const window = time.Minute
	var lost, online int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'offline' AND status_reason = $2 AND status_changed_at > $1),
		       count(*) FILTER (WHERE status IN ('online', 'degraded'))
		FROM nodes`, now.Add(-window), ReasonNoHeartbeat).Scan(&lost, &online); err != nil {
		return nil, fmt.Errorf("nodes: mass offline: %w", err)
	}
	before := lost + online
	if before == 0 || lost < m.cfg.MassOfflineMinimum {
		return nil, nil
	}
	share := float64(lost) / float64(before)
	if share <= m.cfg.MassOfflineShare {
		return nil, nil
	}
	// One mass offline at a time: a second wave while one is open belongs to
	// it, checkMassOfflineEnd counts its nodes.
	if _, open, err := problems.Current(ctx, tx, problems.KindMassOffline, ""); err != nil || open {
		return nil, err
	}
	var recent bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM audit_logs WHERE action = $1 AND at > $2)",
		AuditMassOffline, now.Add(-m.cfg.MassOfflineCooldown)).Scan(&recent); err != nil {
		return nil, fmt.Errorf("nodes: mass offline: %w", err)
	}
	if recent {
		return nil, nil
	}
	ev := &MassOfflineEvent{At: now, Lost: lost, PreviouslyOnline: before, Share: share, WindowSec: int(window.Seconds())}
	p, opened, err := problems.Open(ctx, tx, problems.KindMassOffline, "", now, map[string]any{
		"lost": lost, "previously_online": before, "window_from": now.Add(-window).UTC().Format(time.RFC3339Nano)})
	if err != nil || !opened {
		return nil, err
	}
	ev.ProblemID = p.ID
	if err := m.auditMassOffline(ctx, tx, now, AuditMassOffline, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

func (m *Monitor) auditMassOffline(ctx context.Context, tx pgx.Tx, now time.Time, action string, ev any) error {
	details, _ := json.Marshal(ev)
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (id, at, actor_type, actor_label, action, entity_type, entity_id, details)
		VALUES ($1, $2, 'system', 'node-monitor', $3, 'platform', 'nodes', $4)`,
		platform.NewID(), now, action, details); err != nil {
		return fmt.Errorf("nodes: mass offline audit: %w", err)
	}
	return nil
}

// checkMassOfflineEnd ends the open mass offline when at least
// MassOfflineRecoveredShare of its nodes report again, or after
// MassOfflineMaxDuration. Its nodes are those that went offline for lack of
// heartbeats since the window of the alarm began; a node that came back has
// another status or a newer status change, so it is no longer counted. A
// later wave while the alarm is open raises the count of lost nodes.
func (m *Monitor) checkMassOfflineEnd(ctx context.Context, tx pgx.Tx, now time.Time) (*MassOfflineResolvedEvent, error) {
	p, open, err := problems.Current(ctx, tx, problems.KindMassOffline, "")
	if err != nil || !open {
		return nil, err
	}
	from := p.OpenedAt.Add(-time.Minute)
	if s, ok := p.Details["window_from"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			from = t
		}
	}
	var remaining int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE status = 'offline' AND status_reason = $2 AND status_changed_at > $1`,
		from, ReasonNoHeartbeat).Scan(&remaining); err != nil {
		return nil, fmt.Errorf("nodes: mass offline end: %w", err)
	}
	lost := int(p.Number("lost"))
	if remaining > lost {
		lost = remaining
		if err := problems.Update(ctx, tx, p.ID, now, map[string]any{"lost": lost}); err != nil {
			return nil, err
		}
	}
	recovered := float64(lost-remaining) >= m.cfg.MassOfflineRecoveredShare*float64(lost)
	if !recovered && now.Sub(p.OpenedAt) < m.cfg.MassOfflineMaxDuration {
		return nil, nil
	}
	resolution := problems.Recovered
	if !recovered {
		resolution = problems.Expired
	}
	r, resolved, err := problems.Resolve(ctx, tx, p.ID, now, resolution, map[string]any{"lost": lost, "remaining": remaining})
	if err != nil || !resolved {
		return nil, err
	}
	ev := &MassOfflineResolvedEvent{ProblemID: r.ID, Since: r.OpenedAt.UTC(), At: now, Recovered: recovered, Lost: lost, Remaining: remaining}
	if err := m.auditMassOffline(ctx, tx, now, AuditMassOfflineResolved, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

func statusCounts(ctx context.Context, q platform.Querier) (map[string]int, error) {
	rows, err := q.Query(ctx, "SELECT status, count(*) FROM nodes GROUP BY status")
	if err != nil {
		return nil, fmt.Errorf("nodes: status counts: %w", err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, fmt.Errorf("nodes: status counts: %w", err)
		}
		counts[s] = n
	}
	return counts, rows.Err()
}

// failingNodes asks ClickHouse which nodes mostly fail where others succeed.
// The answer is cached for FailingEvery. known is false when there is no
// usable answer, in which case existing assessments are kept.
func (m *Monitor) failingNodes(ctx context.Context, now time.Time) (failing map[uuid.UUID]bool, known bool) {
	if m.d.ClickHouse == nil {
		return nil, true
	}
	m.mu.Lock()
	if !m.failingAt.IsZero() && now.Sub(m.failingAt) < m.cfg.FailingEvery && now.After(m.failingAt.Add(-time.Second)) {
		f, ok := m.failing, m.failingOK
		m.mu.Unlock()
		return f, ok
	}
	m.mu.Unlock()

	qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := m.d.ClickHouse.Query(qctx, `
		WITH per AS (
			SELECT node_id, target_id, sum(total) AS t, sum(ok) AS o
			FROM agg_node_target_1m WHERE bucket >= ? GROUP BY node_id, target_id
		), tgt AS (
			SELECT target_id, sum(t) AS tt, sum(o) AS oo FROM per GROUP BY target_id
		)
		SELECT per.node_id, sum(per.t), sum(per.o), sum(tgt.tt), sum(tgt.oo)
		FROM per INNER JOIN tgt ON per.target_id = tgt.target_id
		GROUP BY per.node_id`, now.Add(-m.cfg.FailingWindow))
	result := map[uuid.UUID]bool{}
	if err == nil {
		for rows.Next() {
			var id uuid.UUID
			var total, ok, allTotal, allOK uint64
			if err = rows.Scan(&id, &total, &ok, &allTotal, &allOK); err != nil {
				break
			}
			if ok > total || total > allTotal || ok > allOK {
				continue
			}
			othersTotal, othersOK := allTotal-total, allOK-ok
			if total < uint64(m.cfg.FailingMinSamples) || othersTotal < uint64(m.cfg.FailingMinSamples) {
				continue
			}
			failShare := float64(total-ok) / float64(total)
			othersShare := float64(othersOK) / float64(othersTotal)
			if failShare >= m.cfg.FailingShare && othersShare >= m.cfg.OthersOKShare {
				result[id] = true
			}
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failingAt = now
	if err != nil {
		m.d.Logger.Warn("node failure analysis unavailable", "error", err)
		m.failing, m.failingOK = nil, false
		return nil, false
	}
	m.failing, m.failingOK = result, true
	return result, true
}

func (m *Monitor) healthCheck(context.Context) health.Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := health.Status{State: health.StateOK, Metrics: map[string]float64{}}
	for status, n := range m.lastCounts {
		s.Metrics["nodes_"+status] = float64(n)
	}
	switch {
	case m.lastTick.IsZero():
		s.State, s.Detail = health.StateUnknown, "no evaluation yet"
	case m.lastTickErr != nil:
		s.State, s.Detail = health.StateFailing, "last evaluation failed"
	case m.d.Clock.Now().Sub(m.lastTick) > 6*m.cfg.Interval:
		s.State, s.Detail = health.StateDegraded, "evaluation is behind"
	case !m.failingOK && m.d.ClickHouse != nil:
		s.State, s.Detail = health.StateDegraded, "measurement data for failure analysis unavailable"
	}
	return s
}
