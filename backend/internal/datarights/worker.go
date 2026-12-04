package datarights

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
)

// LockKey is the advisory lock of the worker ("NP_DRT").
const LockKey int64 = 0x4e505f445254

// LoopName is the name of the worker in intelligence_loop_state and health.
const LoopName = "datarights"

// Config tunes the worker. Zero values select the defaults.
type Config struct {
	Interval time.Duration // between passes, default 1 min
	// Accounts is the number of due account deletions per pass, default 50.
	Accounts int
	// Erasures is the number of erasures worked on per pass, default 4.
	Erasures int
	// MaxAttempts failed passes mark an erasure failed, default 12.
	MaxAttempts int
	// TableTimeout bounds the mutations of one table, default 30 min.
	TableTimeout time.Duration
}

// Deps are the dependencies of the worker. Without ClickHouse the worker
// still deletes accounts; erasures wait.
type Deps struct {
	Pool     *pgxpool.Pool
	CH       driver.Conn
	Logger   *slog.Logger
	Now      func() time.Time
	Metrics  prometheus.Registerer // optional
	Instance string
}

// Worker deletes accounts whose grace period has passed and carries out
// measurement erasures.
type Worker struct {
	d      Deps
	cfg    Config
	runner *loop.Runner

	accounts prometheus.Counter
	rows     *prometheus.CounterVec
	erasures *prometheus.CounterVec
}

// New builds the worker. Run starts it.
func New(d Deps, cfg Config) *Worker {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Minute
	}
	if cfg.Accounts <= 0 {
		cfg.Accounts = 50
	}
	if cfg.Erasures <= 0 {
		cfg.Erasures = 4
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 12
	}
	if cfg.TableTimeout <= 0 {
		cfg.TableTimeout = 30 * time.Minute
	}
	w := &Worker{d: d, cfg: cfg}
	w.accounts = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "netpulse_datarights_accounts_deleted_total", Help: "Accounts deleted by the data rights worker after their grace period.",
	})
	w.rows = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "netpulse_datarights_rows_erased_total", Help: "ClickHouse rows removed by measurement erasures, by table.",
	}, []string{"table"})
	w.erasures = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "netpulse_datarights_erasures_total", Help: "Measurement erasures finished, by outcome (done, failed).",
	}, []string{"outcome"})
	if d.Metrics != nil {
		d.Metrics.MustRegister(w.accounts, w.rows, w.erasures)
	}
	w.runner = &loop.Runner{
		Name: LoopName, LockKey: LockKey, Pool: d.Pool, Logger: d.Logger, Now: d.Now, Instance: d.Instance,
		Interval: func() time.Duration { return cfg.Interval }, Pass: w.pass,
	}
	return w
}

// Run runs the worker every Interval until ctx ends.
func (w *Worker) Run(ctx context.Context) error { return w.runner.Run(ctx) }

// RunOnce runs one pass if no other process is in one.
func (w *Worker) RunOnce(ctx context.Context) (ran bool, err error) { return w.runner.RunOnce(ctx) }

// Status is the state of the worker in this process.
func (w *Worker) Status() loop.Status { return w.runner.Status() }

// Interval is the time between passes.
func (w *Worker) Interval() time.Duration { return w.cfg.Interval }

func (w *Worker) pass(ctx context.Context) (loop.Result, error) {
	deleted, errA := w.deleteDue(ctx)
	finished, failed, errE := w.runErasures(ctx)
	details := map[string]any{"accounts_deleted": deleted, "erasures_done": finished, "erasures_failed": failed}
	return loop.Result{Items: deleted + finished + failed, Details: details}, errors.Join(errA, errE)
}

// errCancelled ends the transaction of an account whose deletion was
// cancelled after the list was read.
var errCancelled = errors.New("datarights: deletion cancelled meanwhile")

// deleteDue deletes the accounts whose scheduled time has passed. One
// account that cannot be deleted (it came to own an organization with other
// members) is logged and does not hold up the others.
func (w *Worker) deleteDue(ctx context.Context) (int, error) {
	now := w.d.Now()
	rows, err := w.d.Pool.Query(ctx, `SELECT id FROM users WHERE deletion_scheduled_at <= $1 ORDER BY deletion_scheduled_at, id LIMIT $2`, now, w.cfg.Accounts)
	if err != nil {
		return 0, fmt.Errorf("datarights: due deletions: %w", err)
	}
	due, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("datarights: due deletions: %w", err)
	}
	n := 0
	var errs []error
	for _, id := range due {
		var res Deleted
		err := pgx.BeginFunc(ctx, w.d.Pool, func(tx pgx.Tx) error {
			// Checked again under the lock: a sign-in may have cancelled it.
			var still bool
			if err := tx.QueryRow(ctx, `SELECT coalesce(deletion_scheduled_at <= $2, false) FROM users WHERE id = $1 FOR UPDATE`, id, now).Scan(&still); err != nil {
				return err
			}
			if !still {
				return errCancelled
			}
			var err error
			res, err = DeleteAccount(ctx, tx, id, now, false, "schedule", System)
			return err
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, errCancelled):
		case err != nil:
			w.d.Logger.Error("account deletion failed, it is tried again at the next pass", "user_id", id, "error", err)
			errs = append(errs, err)
		default:
			n++
			w.accounts.Inc()
			w.d.Logger.Info("account deleted after the grace period", "user_id", id, "nodes", res.NodesDetached, "erasures", res.Erasures)
		}
	}
	return n, errors.Join(errs...)
}

// runErasures works on the open erasures that are due, oldest first.
func (w *Worker) runErasures(ctx context.Context) (done, failed int, err error) {
	if w.d.CH == nil {
		return 0, 0, nil
	}
	now := w.d.Now()
	rows, err := w.d.Pool.Query(ctx, `SELECT id, kind, coalesce(node_id, '00000000-0000-0000-0000-000000000000'::uuid), target_ids, cidrs, cutoff, tables, tables_done
		FROM measurement_erasures WHERE status IN ('pending', 'running') AND next_attempt_at <= $1
		ORDER BY created_at, id LIMIT $2`, now, w.cfg.Erasures)
	if err != nil {
		return 0, 0, fmt.Errorf("datarights: due erasures: %w", err)
	}
	var jobs []job
	for rows.Next() {
		var j job
		var cidrs []string
		if err := rows.Scan(&j.id, &j.kind, &j.nodeID, &j.targets, &cidrs, &j.cutoff, &j.tables, &j.tablesDone); err != nil {
			rows.Close()
			return 0, 0, fmt.Errorf("datarights: scan erasure: %w", err)
		}
		for _, c := range cidrs {
			if p, err := netip.ParsePrefix(c); err == nil {
				j.cidrs = append(j.cidrs, p.Masked())
			}
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("datarights: due erasures: %w", err)
	}
	var errs []error
	for _, j := range jobs {
		outcome, err := w.runOne(ctx, j)
		switch outcome {
		case StatusDone:
			done++
		case StatusFailed:
			failed++
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return done, failed, errors.Join(errs...)
}

// runOne clears the tables of one erasure that are not done yet and
// records each finished table at once. It returns the final status when
// the erasure ended in this pass.
func (w *Worker) runOne(ctx context.Context, j job) (string, error) {
	if _, err := w.d.Pool.Exec(ctx, `UPDATE measurement_erasures SET status = 'running', started_at = coalesce(started_at, $2)
		WHERE id = $1 AND status = 'pending'`, j.id, w.d.Now()); err != nil {
		return "", fmt.Errorf("datarights: start erasure: %w", err)
	}
	for _, name := range j.tables {
		if slices.Contains(j.tablesDone, name) {
			continue
		}
		var found uint64
		if t, ok := tableByName(name); ok {
			if cond, ok := j.condition(t); ok {
				tctx, cancel := context.WithTimeout(ctx, w.cfg.TableTimeout)
				var err error
				found, err = clearTable(tctx, w.d.CH, t, cond)
				cancel()
				if err != nil {
					return w.retry(ctx, j, err)
				}
				w.rows.WithLabelValues(name).Add(float64(found))
			}
		}
		// The condition on tables_done keeps a table from being counted
		// twice when two passes overlap after a lost lock.
		if _, err := w.d.Pool.Exec(ctx, `UPDATE measurement_erasures SET tables_done = array_append(tables_done, $2::text), rows_deleted = rows_deleted + $3
			WHERE id = $1 AND NOT ($2::text = ANY(tables_done))`, j.id, name, int64(found)); err != nil {
			return "", fmt.Errorf("datarights: record table: %w", err)
		}
	}
	var e MeasurementErasure
	err := pgx.BeginFunc(ctx, w.d.Pool, func(tx pgx.Tx) error {
		// Only when no request widened it meanwhile (that empties tables_done).
		tag, err := tx.Exec(ctx, `UPDATE measurement_erasures SET status = 'done', finished_at = $2, last_error = ''
			WHERE id = $1 AND status = 'running' AND tables <@ tables_done`, j.id, w.d.Now())
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if e, err = GetErasure(ctx, tx, j.id); err != nil {
			return err
		}
		return auth.WriteAudit(ctx, tx, System.entry("measurements.erased", entityOf(e), entityID(e),
			map[string]any{"erasure_id": e.ID, "tables": e.Tables, "rows": e.RowsDeleted, "origin": e.Origin}))
	})
	if err != nil {
		return "", fmt.Errorf("datarights: finish erasure: %w", err)
	}
	if e.ID == "" {
		return "", nil
	}
	w.erasures.WithLabelValues(StatusDone).Inc()
	w.d.Logger.Info("measurements erased", "erasure_id", e.ID, "kind", e.Kind, "rows", e.RowsDeleted)
	return StatusDone, nil
}

// retry records a failed attempt and schedules the next one, doubling the
// wait from one minute up to an hour. After MaxAttempts the erasure fails
// and an operator decides (a new request starts over).
func (w *Worker) retry(ctx context.Context, j job, cause error) (string, error) {
	now := w.d.Now()
	msg := cause.Error()
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	var attempts int
	if err := w.d.Pool.QueryRow(ctx, `UPDATE measurement_erasures SET attempts = attempts + 1, last_error = $2 WHERE id = $1 RETURNING attempts`,
		j.id, msg).Scan(&attempts); err != nil {
		return "", errors.Join(cause, fmt.Errorf("datarights: record attempt: %w", err))
	}
	if attempts >= w.cfg.MaxAttempts {
		var e MeasurementErasure
		err := pgx.BeginFunc(ctx, w.d.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE measurement_erasures SET status = 'failed', finished_at = $2 WHERE id = $1`, j.id, now); err != nil {
				return err
			}
			var err error
			if e, err = GetErasure(ctx, tx, j.id); err != nil {
				return err
			}
			return auth.WriteAudit(ctx, tx, System.entry("measurements.erase_failed", entityOf(e), entityID(e),
				map[string]any{"erasure_id": e.ID, "attempts": attempts, "error": msg, "tables_done": e.TablesDone}))
		})
		if err != nil {
			return "", errors.Join(cause, fmt.Errorf("datarights: fail erasure: %w", err))
		}
		w.erasures.WithLabelValues(StatusFailed).Inc()
		w.d.Logger.Error("measurement erasure failed for good", "erasure_id", j.id, "attempts", attempts, "error", cause)
		return StatusFailed, cause
	}
	wait := time.Minute << min(attempts-1, 6)
	wait = min(wait, time.Hour)
	if _, err := w.d.Pool.Exec(ctx, `UPDATE measurement_erasures SET next_attempt_at = $2 WHERE id = $1`, j.id, now.Add(wait)); err != nil {
		return "", errors.Join(cause, fmt.Errorf("datarights: schedule retry: %w", err))
	}
	w.d.Logger.Warn("measurement erasure interrupted, it continues later", "erasure_id", j.id, "attempt", attempts, "retry_in", wait, "error", cause)
	return "", nil
}

func entityOf(e MeasurementErasure) string {
	if e.Kind == KindNode {
		return "node"
	}
	return "blocklist"
}

func entityID(e MeasurementErasure) string {
	switch {
	case e.Kind == KindNode && e.NodeID != nil:
		return *e.NodeID
	case e.BlocklistID != nil:
		return *e.BlocklistID
	}
	return e.ID
}
