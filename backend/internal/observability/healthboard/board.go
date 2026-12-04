// Package healthboard shares the health checks of every server process.
// The health registry of a process only knows the roles that process runs.
// Each process writes the results of its checks to component_health; the
// operations center merges the reports of all processes, so it shows the
// routing role of one container next to the ingest role of another.
//
// A check of this process that fails in consecutive reports is published on
// the bus (SubjectComponent), so that operators get a notification. A process
// that stops reporting altogether is found by the others (CheckInstances) and
// published on SubjectInstance.
package healthboard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
)

// Config tunes the board. Zero values select the defaults.
type Config struct {
	Interval   time.Duration // between two reports of a process, default 30 s
	StaleAfter time.Duration // a report older than this is stale, default 3 intervals
	Forget     time.Duration // stale reports are deleted after this, default 24 h
	// ProblemAfter is the number of consecutive failing reports after which
	// a component is published as failing, default 2: one failed check is
	// not yet a problem.
	ProblemAfter int
	// SilentAfter is how long a process may go without a report before it
	// is announced as a platform problem, default 5 min. At least StaleAfter.
	SilentAfter time.Duration
}

// Deps are the dependencies of the board.
type Deps struct {
	Pool     *pgxpool.Pool
	Registry *health.Registry
	Logger   *slog.Logger
	Now      func() time.Time
	// Instance names this process, unique among the running processes.
	Instance string
	// Events receives ComponentEvent on SubjectComponent. Optional.
	Events bus.Publisher
}

// Board publishes the checks of this process and reads those of the others.
type Board struct {
	d   Deps
	cfg Config
	w   watch
	// started is when this board was built: until SilentAfter has passed
	// since then, silence of others proves nothing.
	started  time.Time
	prunedAt time.Time
}

// New builds a board. Run starts the reports.
func New(d Deps, cfg Config) *Board {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = 3 * cfg.Interval
	}
	if cfg.Forget <= 0 {
		cfg.Forget = 24 * time.Hour
	}
	if cfg.ProblemAfter <= 0 {
		cfg.ProblemAfter = 2
	}
	if cfg.SilentAfter <= 0 {
		cfg.SilentAfter = 5 * time.Minute
	}
	if cfg.SilentAfter < cfg.StaleAfter {
		cfg.SilentAfter = cfg.StaleAfter
	}
	return &Board{d: d, cfg: cfg, started: d.Now()}
}

// Run reports every Interval until ctx ends and then removes the rows of
// this process, so a stopped process does not show as stale.
func (b *Board) Run(ctx context.Context) error {
	t := time.NewTicker(b.cfg.Interval)
	defer t.Stop()
	for {
		if err := b.Publish(ctx); err != nil && ctx.Err() == nil {
			b.d.Logger.Warn("health report not written", "error", err)
		}
		if err := b.CheckInstances(ctx); err != nil && ctx.Err() == nil {
			b.d.Logger.Warn("server processes not checked", "error", err)
		}
		select {
		case <-ctx.Done():
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := b.d.Pool.Exec(dctx, `DELETE FROM component_health WHERE instance = $1`, b.d.Instance); err != nil {
				b.d.Logger.Warn("health report not removed", "error", err)
			}
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Publish writes the current checks of this process, removes its rows of
// checks it no longer has and deletes reports older than Forget. A failing
// component is announced on the bus also when the database cannot be
// written.
func (b *Board) Publish(ctx context.Context) error {
	snap := b.d.Registry.Snapshot(ctx)
	b.watchProblems(ctx, snap)
	return b.write(ctx, snap)
}

func (b *Board) write(ctx context.Context, snap []health.Status) error {
	names := make([]string, 0, len(snap))
	batch := &pgx.Batch{}
	for _, s := range snap {
		metrics, err := json.Marshal(s.Metrics)
		if err != nil || s.Metrics == nil {
			metrics = []byte("{}")
		}
		names = append(names, s.Name)
		batch.Queue(`INSERT INTO component_health (instance, component, state, detail, metrics, checked_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (instance, component) DO UPDATE SET state = EXCLUDED.state, detail = EXCLUDED.detail,
				metrics = EXCLUDED.metrics, checked_at = EXCLUDED.checked_at`,
			b.d.Instance, s.Name, string(s.State), s.Detail, metrics, s.CheckedAt)
	}
	batch.Queue(`DELETE FROM component_health WHERE instance = $1 AND NOT (component = ANY($2))`, b.d.Instance, names)
	batch.Queue(`DELETE FROM component_health WHERE checked_at < $1`, b.d.Now().Add(-b.cfg.Forget))
	if err := b.d.Pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("healthboard: publish: %w", err)
	}
	return nil
}

// Report is the result of one check in one process.
type Report struct {
	Instance string
	health.Status
}

// Components runs the checks of this process and merges them with the
// reports of the other processes (see Merge).
func (b *Board) Components(ctx context.Context) ([]health.Status, error) {
	local := b.d.Registry.Snapshot(ctx)
	rows, err := b.d.Pool.Query(ctx, `SELECT instance, component, state, detail, metrics, checked_at
		FROM component_health WHERE instance <> $1`, b.d.Instance)
	if err != nil {
		return local, fmt.Errorf("healthboard: read reports: %w", err)
	}
	defer rows.Close()
	var remote []Report
	for rows.Next() {
		var (
			r       Report
			state   string
			metrics []byte
		)
		if err := rows.Scan(&r.Instance, &r.Name, &state, &r.Detail, &metrics, &r.CheckedAt); err != nil {
			return local, fmt.Errorf("healthboard: read reports: %w", err)
		}
		r.State = health.State(state)
		_ = json.Unmarshal(metrics, &r.Metrics)
		remote = append(remote, r)
	}
	if err := rows.Err(); err != nil {
		return local, fmt.Errorf("healthboard: read reports: %w", err)
	}
	return Merge(b.d.Instance, local, remote, b.d.Now(), b.cfg.StaleAfter), nil
}

var severity = map[health.State]int{health.StateOK: 0, health.StateUnknown: 1, health.StateDegraded: 2, health.StateFailing: 3}

// Merge gives one status per component. Of the checks of this process and
// the fresh reports of other processes the worst wins; with more than one
// process its detail names the process, and the metric "instances" counts
// them. A component that only stale reports name is unknown: its process
// stopped reporting without removing its rows.
func Merge(self string, local []health.Status, remote []Report, now time.Time, staleAfter time.Duration) []health.Status {
	type group struct {
		fresh []Report
		stale *Report
	}
	groups := map[string]*group{}
	get := func(name string) *group {
		g := groups[name]
		if g == nil {
			g = &group{}
			groups[name] = g
		}
		return g
	}
	for _, s := range local {
		g := get(s.Name)
		g.fresh = append(g.fresh, Report{Instance: self, Status: s})
	}
	for _, r := range remote {
		if r.Instance == self {
			continue
		}
		g := get(r.Name)
		if now.Sub(r.CheckedAt) <= staleAfter {
			g.fresh = append(g.fresh, r)
		} else if g.stale == nil || r.CheckedAt.After(g.stale.CheckedAt) {
			r := r
			g.stale = &r
		}
	}
	out := make([]health.Status, 0, len(groups))
	for name, g := range groups {
		if len(g.fresh) == 0 {
			out = append(out, health.Status{Name: name, State: health.StateUnknown, CheckedAt: g.stale.CheckedAt, Metrics: map[string]float64{},
				Detail: fmt.Sprintf("no report from %s since %s", g.stale.Instance, g.stale.CheckedAt.UTC().Format(time.RFC3339))})
			continue
		}
		worst := g.fresh[0]
		for _, r := range g.fresh[1:] {
			if severity[r.State] > severity[worst.State] || (severity[r.State] == severity[worst.State] && r.Instance == self) {
				worst = r
			}
		}
		s := worst.Status
		s.Name = name
		metrics := make(map[string]float64, len(s.Metrics)+1)
		for k, v := range s.Metrics {
			metrics[k] = v
		}
		if len(g.fresh) > 1 {
			metrics["instances"] = float64(len(g.fresh))
			if s.Detail != "" {
				s.Detail = worst.Instance + ": " + s.Detail
			}
		}
		s.Metrics = metrics
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
