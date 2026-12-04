// Package cleanup expires rows in PostgreSQL. PostgreSQL has no TTL, so the
// retention of docs/architecture/data-retention.md is applied here: a job
// that deletes rows older than the retention of their table, in batches, and
// clears the personal fields of nodes retired or revoked more than 30 days
// ago. ClickHouse expires its rows by TTL and is not touched.
//
// The job runs single-flight across all server processes behind a
// PostgreSQL advisory lock, through the loop runner of the intelligence
// engines, which also writes its state to intelligence_loop_state.
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
)

// The one retention of PostgreSQL that an operator can change
// (PATCH /api/admin/v1/storage/retention).
const (
	AuditLogDaysKey     = "retention.audit_log_days"
	DefaultAuditLogDays = 400
	// MinAuditLogDays keeps an attacker with an administrator session from
	// erasing fresh traces by setting the retention to one day.
	MinAuditLogDays = 90
	MaxAuditLogDays = 3650
)

// LockKey is the advisory lock of the job ("NP_CLN").
const LockKey int64 = 0x4e505f434c4e

// LoopName is the name of the job in intelligence_loop_state and in health.
const LoopName = "cleanup"

// PersonalDataAfterRetirement is how long the personal fields of a retired or
// revoked node are kept.
const PersonalDataAfterRetirement = 30 * 24 * time.Hour

const day = 24 * time.Hour

// Rule expires the rows of one table. Where is a condition on the row alias
// t; $1 is the cutoff (now minus the retention). The rows are deleted by id.
type Rule struct {
	Table string
	// Retention is fixed unless Setting names a system_settings key.
	Retention time.Duration
	Setting   string
	Where     string
}

// Rules are the PostgreSQL rows of docs/architecture/data-retention.md that
// expire. Tables kept by design (incidents and their evidence, anomalies
// linked to an incident, node_name_history, external_status_events,
// community tables tied to an account or node) are not listed.
// node_trust_scores belongs to the trust engine and expires there.
var Rules = []Rule{
	{Table: "sessions", Retention: 30 * day, Where: `t.expires_at < $1 OR t.revoked_at < $1`},
	{Table: "user_tokens", Retention: 7 * day, Where: `t.expires_at < $1 OR t.used_at < $1`},
	{Table: "audit_logs", Retention: DefaultAuditLogDays * day, Setting: AuditLogDaysKey, Where: `t.at < $1`},
	{Table: "node_events", Retention: 400 * day, Where: `t.at < $1`},
	{Table: "node_networks", Retention: 90 * day, Where: `t.observed_at < $1`},
	// The newest row of each node stays: it explains the current name.
	{Table: "node_locations", Retention: 400 * day, Where: `t.observed_at < $1 AND EXISTS (SELECT 1 FROM node_locations n
		WHERE n.node_id = t.node_id AND (n.observed_at, n.id) > (t.observed_at, t.id))`},
	{Table: "node_claims", Retention: 30 * day, Where: `t.expires_at < $1 OR t.claimed_at < $1`},
	{Table: "scheduler_runs", Retention: 90 * day, Where: `t.started_at < $1 AND t.status <> 'running'`},
	{Table: "source_sync_runs", Retention: 90 * day, Where: `t.started_at < $1 AND t.status <> 'running'`},
	{Table: "community_runs", Retention: 90 * day, Where: `t.started_at < $1`},
	{Table: "measurement_jobs", Retention: 90 * day, Where: `t.status IN ('completed', 'failed', 'expired', 'cancelled')
		AND COALESCE(t.completed_at, t.not_after) < $1`},
	{Table: "notification_deliveries", Retention: 90 * day, Where: `t.created_at < $1 AND t.status <> 'pending'`},
	{Table: "anomalies", Retention: 400 * day, Where: `t.detected_at < $1 AND t.status <> 'open' AND t.incident_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM incident_evidence e WHERE e.anomaly_id = t.id)`},
	{Table: "abuse_reports", Retention: 730 * day, Where: `t.status IN ('resolved', 'rejected') AND t.updated_at < $1`},
	// The record that measurements were erased, with the same horizon as the
	// audit log entries about it. Open requests stay.
	{Table: "measurement_erasures", Retention: 400 * day, Where: `t.status IN ('done', 'failed') AND t.finished_at < $1`},
}

// Config tunes the job. Zero values select the defaults.
type Config struct {
	Interval   time.Duration // between runs, default 1 h
	BatchSize  int           // rows per DELETE, default 5000
	MaxBatches int           // per rule and run, default 200; the rest follows at the next run
}

// Deps are the dependencies of the job.
type Deps struct {
	Pool     *pgxpool.Pool
	Logger   *slog.Logger
	Now      func() time.Time
	Metrics  prometheus.Registerer // optional
	Instance string                // host name, shown in intelligence_loop_state
	// Rules replaces the default rules. For tests.
	Rules []Rule
}

// Job is the cleanup job.
type Job struct {
	d      Deps
	cfg    Config
	rules  []Rule
	runner *loop.Runner

	deleted  *prometheus.CounterVec
	duration prometheus.Gauge
}

// New builds the job. Run starts it.
func New(d Deps, cfg Config) *Job {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Hour
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 5000
	}
	if cfg.MaxBatches <= 0 {
		cfg.MaxBatches = 200
	}
	j := &Job{d: d, cfg: cfg, rules: d.Rules}
	if j.rules == nil {
		j.rules = Rules
	}
	j.deleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "netpulse_cleanup_rows_total", Help: "Rows deleted or cleared by the PostgreSQL cleanup job, by table.",
	}, []string{"table"})
	j.duration = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "netpulse_cleanup_last_duration_seconds", Help: "Duration of the last run of the PostgreSQL cleanup job.",
	})
	if d.Metrics != nil {
		d.Metrics.MustRegister(j.deleted, j.duration)
	}
	j.runner = &loop.Runner{
		Name: LoopName, LockKey: LockKey, Pool: d.Pool, Logger: d.Logger, Now: d.Now, Instance: d.Instance,
		Interval: func() time.Duration { return cfg.Interval }, Pass: j.pass,
	}
	return j
}

// Run runs the job every Interval until ctx ends.
func (j *Job) Run(ctx context.Context) error { return j.runner.Run(ctx) }

// RunOnce runs one pass if no other process is in one. ran is false when the
// lock was held elsewhere.
func (j *Job) RunOnce(ctx context.Context) (ran bool, err error) { return j.runner.RunOnce(ctx) }

// Status is the state of the job in this process.
func (j *Job) Status() loop.Status { return j.runner.Status() }

// Interval is the time between runs.
func (j *Job) Interval() time.Duration { return j.cfg.Interval }

// Report is what one pass removed, by table. "nodes" counts rows whose
// personal fields were cleared.
type Report map[string]int64

func (j *Job) pass(ctx context.Context) (loop.Result, error) {
	start := time.Now()
	now := j.d.Now()
	report := Report{}
	var errs []error
	for _, r := range j.rules {
		retention, err := j.retention(ctx, r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n, err := j.expire(ctx, r, now.Add(-retention))
		report[r.Table] += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	n, err := j.batches(ctx, "nodes", func(ctx context.Context) (int64, error) {
		return nodes.ClearPersonalRetiredBefore(ctx, j.d.Pool, now.Add(-PersonalDataAfterRetirement), now, j.cfg.BatchSize)
	})
	report["nodes"] += n
	if err != nil {
		errs = append(errs, err)
	}

	var total int64
	details := map[string]any{}
	for table, n := range report {
		if n > 0 {
			j.deleted.WithLabelValues(table).Add(float64(n))
			details[table] = n
		}
		total += n
	}
	j.duration.Set(time.Since(start).Seconds())
	attrs := []any{"rows", total, "duration_ms", time.Since(start).Milliseconds()}
	for table, n := range details {
		attrs = append(attrs, table, n)
	}
	err = errors.Join(errs...)
	if err != nil {
		j.d.Logger.Error("cleanup finished with errors", append(attrs, "error", err)...)
	} else {
		j.d.Logger.Info("cleanup finished", attrs...)
	}
	return loop.Result{Items: int(total), Details: details}, err
}

// retention reads the setting of a rule, or returns its fixed retention. A
// stored value below the minimum is raised to it.
func (j *Job) retention(ctx context.Context, r Rule) (time.Duration, error) {
	if r.Setting == "" {
		return r.Retention, nil
	}
	var raw []byte
	err := j.d.Pool.QueryRow(ctx, `SELECT value FROM system_settings WHERE key = $1`, r.Setting).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return r.Retention, nil
	}
	if err != nil {
		return 0, fmt.Errorf("cleanup: read %s: %w", r.Setting, err)
	}
	return SettingDays(raw, r.Retention), nil
}

// SettingDays reads a stored number of days. Anything that is not a whole
// number of days gives def; a value outside the bounds of the audit log is
// clamped to them.
func SettingDays(raw []byte, def time.Duration) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return def
	}
	n = min(max(n, MinAuditLogDays), MaxAuditLogDays)
	return time.Duration(n) * day
}

// expire deletes the rows of one rule older than cutoff.
func (j *Job) expire(ctx context.Context, r Rule, cutoff time.Time) (int64, error) {
	// Table and condition are constants of Rules.
	sql := `DELETE FROM ` + r.Table + ` WHERE id IN (SELECT t.id FROM ` + r.Table + ` t WHERE (` + r.Where + `) LIMIT $2)`
	return j.batches(ctx, r.Table, func(ctx context.Context) (int64, error) {
		tag, err := j.d.Pool.Exec(ctx, sql, cutoff, j.cfg.BatchSize)
		if err != nil {
			return 0, fmt.Errorf("cleanup: %s: %w", r.Table, err)
		}
		return tag.RowsAffected(), nil
	})
}

// batches calls one until it handles less than a full batch, at most
// MaxBatches times.
func (j *Job) batches(ctx context.Context, what string, one func(context.Context) (int64, error)) (int64, error) {
	var total int64
	for range j.cfg.MaxBatches {
		n, err := one(ctx)
		total += n
		if err != nil {
			return total, err
		}
		if n < int64(j.cfg.BatchSize) {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
	j.d.Logger.Warn("cleanup: batch limit reached, the rest follows at the next run", "table", what, "rows", total)
	return total, nil
}
