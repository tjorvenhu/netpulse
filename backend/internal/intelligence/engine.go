package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/loop"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/settings"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// SubjectAnomaly is the event subject for anomaly changes.
const SubjectAnomaly = "np.events.anomaly"

// EventPublisher publishes engine events, for example to NATS.
type EventPublisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

// AnomalyEvent is the payload on SubjectAnomaly.
type AnomalyEvent struct {
	Action         string            `json:"action"` // opened, updated, closed
	ID             uuid.UUID         `json:"id"`
	Kind           string            `json:"kind"`
	ScopeType      string            `json:"scope_type"`
	ScopeID        string            `json:"scope_id"`
	Dimension      anomaly.Dimension `json:"dimension"`
	Severity       string            `json:"severity"`
	Status         string            `json:"status"`
	DetectedAt     time.Time         `json:"detected_at"`
	ClosedAt       *time.Time        `json:"closed_at"`
	NodesAffected  int               `json:"nodes_affected"`
	NodesObserving int               `json:"nodes_observing"`
	ASNsAffected   int               `json:"asns_affected"`
	Fingerprint    string            `json:"fingerprint"`
	CloseReason    string            `json:"close_reason,omitempty"`
}

// Deps are the dependencies of the engine.
type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn
	Logger     *slog.Logger     // nil: slog.Default()
	Now        func() time.Time // nil: time.Now
	Events     EventPublisher   // optional
	Platform   PlatformHealth   // optional, derived from data when nil
	Instance   string
}

// PassResult summarizes one detector pass.
type PassResult struct {
	Ran             bool
	At              time.Time
	WindowStart     time.Time
	WindowEnd       time.Time
	SeriesEvaluated int
	Truncated       []string       // scope kinds cut at max_series_per_scope
	Candidates      int            // firing series whose perspectives were read
	Suppressed      map[string]int // firing signals not raised, by reason
	Opened          int
	Updated         int
	Closed          int
	OpenAnomalies   int
	Paused          bool
	PausedReasons   []string
	Queries         int // ClickHouse queries issued
}

// BaselineResult summarizes one baseline build.
type BaselineResult struct {
	Ran      bool
	Series   int
	Skipped  int
	Excluded int // history buckets left out because of confirmed incidents
	Queries  int
}

// Engine is the detector pipeline.
type Engine struct {
	pool     *pgxpool.Pool
	ch       driver.Conn
	log      *slog.Logger
	now      func() time.Time
	events   EventPublisher
	platform PlatformHealth

	detector *loop.Runner
	builder  *loop.Runner
	queries  atomic.Int64

	baselines atomic.Pointer[Baselines]

	mu           sync.Mutex
	cfg          Config
	pending      map[string]stats.Hysteresis
	lastPath     time.Time
	pathBursts   []PathBurst
	lastPass     PassResult
	lastBaseline BaselineResult
}

// New builds the engine. Nothing runs until Run or RunOnce is called.
func New(deps Deps) *Engine {
	e := &Engine{pool: deps.Pool, ch: deps.ClickHouse, log: deps.Logger, now: deps.Now, events: deps.Events,
		platform: deps.Platform, cfg: DefaultConfig(), pending: map[string]stats.Hysteresis{}}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	e.detector = &loop.Runner{Name: "intelligence.detector", LockKey: loop.LockDetector, Pool: deps.Pool, Logger: e.log,
		Now: e.now, Instance: deps.Instance, Interval: func() time.Duration { return e.Config().Interval }, Pass: e.pass}
	e.builder = &loop.Runner{Name: "intelligence.baselines", LockKey: loop.LockBaselines, Pool: deps.Pool, Logger: e.log,
		Now: e.now, Instance: deps.Instance, Interval: func() time.Duration { return e.Config().BaselineRebuild }, Pass: e.rebuildPass}
	return e
}

// Run starts the detector loop and the baseline loop and blocks until ctx is
// done.
func (e *Engine) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// The detector builds the first baselines itself, so the rebuild loop
		// waits one interval before its first run.
		t := time.NewTimer(e.Config().BaselineRebuild)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_ = e.builder.Run(ctx)
	}()
	err := e.detector.Run(ctx)
	wg.Wait()
	return err
}

// RunOnce runs one detector pass if no other process is in one.
func (e *Engine) RunOnce(ctx context.Context) (PassResult, error) {
	ran, err := e.detector.RunOnce(ctx)
	if !ran {
		return PassResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastPass, err
}

// RebuildBaselines learns all baselines from the rollups now.
func (e *Engine) RebuildBaselines(ctx context.Context) (BaselineResult, error) {
	ran, err := e.builder.RunOnce(ctx)
	if !ran {
		return BaselineResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastBaseline, err
}

// Status returns the state of the detector loop.
func (e *Engine) Status() loop.Status { return e.detector.Status() }

// BaselineStatus returns the state of the baseline loop.
func (e *Engine) BaselineStatus() loop.Status { return e.builder.Status() }

// Config returns the settings of the last pass.
func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// Baselines returns the current baseline set, nil before the first build.
func (e *Engine) Baselines() *Baselines { return e.baselines.Load() }

func (e *Engine) loadConfig(ctx context.Context) Config {
	var c Config
	set := c.set()
	errs, err := settings.LoadInto(ctx, e.pool, set)
	if err != nil {
		e.log.Warn("settings not loaded, using defaults", "error", err)
	}
	for _, se := range errs {
		e.log.Warn("invalid setting", "error", se)
	}
	e.mu.Lock()
	e.cfg = c
	e.mu.Unlock()
	return c
}

func (e *Engine) pass(ctx context.Context) (loop.Result, error) {
	now := e.now().UTC()
	cfg := e.loadConfig(ctx)
	q0 := e.queries.Load()
	res := PassResult{Ran: true, At: now, Suppressed: map[string]int{}}
	end := now.Add(-cfg.Watermark).Truncate(time.Minute)
	ps := &passState{cfg: cfg, now: now, start: end.Add(-cfg.Window), end: end, cands: map[string]*Candidate{},
		states: map[string]State{}, res: &res}
	res.WindowStart, res.WindowEnd = ps.start, ps.end

	finish := func(err error) (loop.Result, error) {
		res.Queries = int(e.queries.Load() - q0)
		e.mu.Lock()
		e.lastPass = res
		e.mu.Unlock()
		return loop.Result{Items: res.SeriesEvaluated, Details: map[string]any{
			"window_end": res.WindowEnd, "series": res.SeriesEvaluated, "truncated": res.Truncated, "candidates": res.Candidates,
			"suppressed": res.Suppressed, "opened": res.Opened, "updated": res.Updated, "closed": res.Closed,
			"open_anomalies": res.OpenAnomalies, "paused": res.Paused, "paused_reasons": res.PausedReasons,
			"clickhouse_queries": res.Queries, "baseline_series": e.baselines.Load().Len()}}, err
	}

	var err error
	if ps.world, err = e.loadWorld(ctx); err != nil {
		return finish(err)
	}
	if err := e.ensureBaselines(ctx); err != nil {
		e.log.Warn("baselines not available, only hard failures can alarm", "error", err)
	}
	ps.base = e.baselines.Load()
	if ps.open, err = e.loadOpenAnomalies(ctx); err != nil {
		return finish(err)
	}

	samples, truncated, err := e.querySeries(ctx, ps.start, end.Add(-cfg.Recent), ps.end, cfg)
	if err != nil {
		return finish(err)
	}
	for kind := range truncated {
		res.Truncated = append(res.Truncated, string(kind))
	}
	sort.Strings(res.Truncated)
	if len(res.Truncated) > 0 {
		e.log.Warn("series beyond max_series_per_scope were skipped", "kinds", res.Truncated, "max_series_per_scope", cfg.MaxSeriesPerScope)
	}

	platform, err := e.assessPlatform(ctx, ps, samples, truncated[KindTarget])
	if err != nil {
		return finish(err)
	}
	if platform != nil {
		ps.paused = true
		res.Paused, res.PausedReasons = true, platform.Reasons
		ratio := math.NaN()
		if platform.VolumeRatio != nil {
			ratio = *platform.VolumeRatio
		}
		ps.add(&Candidate{Kind: anomaly.KindMeasurementInfrastructure, Metric: "platform", ScopeType: anomaly.ScopeGlobal, ScopeID: "platform",
			Severity: anomaly.SeverityMinor, Immediate: true, Observed: platform.IngestLagSec, Baseline: cfg.PlatformIngestLag.Seconds(), Deviation: math.NaN(),
			Details: anomaly.Details{Family: anomaly.FamilyPlatform, Rule: "platform_health", Impact: anomaly.ImpactUnknown, Platform: platform,
				ScopeLabel: "Measurement platform",
				Thresholds: map[string]float64{"platform_ingest_lag_sec": cfg.PlatformIngestLag.Seconds(), "platform_mass_offline_share": cfg.PlatformMassOfflineShare,
					"platform_mass_offline_min_nodes": float64(cfg.PlatformMassOfflineMinNodes), "platform_min_volume_ratio": cfg.PlatformMinVolumeRatio},
				Explanation: fmt.Sprintf("The measurement platform itself is impaired (%v): ingest lag %.0f s (limit %.0f s), %d of %d nodes went offline together (limit %.0f %%), global volume ratio %.2f (limit %.2f). No new Internet anomalies are opened and none are closed while this lasts.",
					platform.Reasons, platform.IngestLagSec, cfg.PlatformIngestLag.Seconds(), platform.NodesOffline, platform.NodesTotal,
					cfg.PlatformMassOfflineShare*100, ratio, cfg.PlatformMinVolumeRatio)}})
		e.log.Warn("detectors paused: platform problem", "reasons", platform.Reasons, "ingest_lag_sec", platform.IngestLagSec,
			"nodes_offline", platform.NodesOffline, "nodes_total", platform.NodesTotal)
	} else {
		if err := e.evaluate(ctx, ps, samples); err != nil {
			return finish(err)
		}
		if err := e.corroborate(ctx, ps); err != nil {
			return finish(err)
		}
	}
	return finish(e.reconcile(ctx, ps))
}

// assessPlatform gathers the platform inputs, from PlatformHealth when it is
// wired and from data otherwise.
func (e *Engine) assessPlatform(ctx context.Context, ps *passState, samples []SeriesSample, truncated bool) (*anomaly.Platform, error) {
	cfg := ps.cfg
	in := PlatformInput{Source: "derived"}
	in.MassOffline, in.NodesOffline, in.NodesTotal = MassOffline(ps.world.Nodes, ps.now, cfg)
	if e.platform != nil {
		in.Source = "platform_health"
		in.LagKnown, in.LagSec = true, e.platform.IngestLagSec()
		in.MassOffline = e.platform.MassOfflineActive()
	} else {
		lag, known, err := e.queryIngestLag(ctx, ps.now)
		if err != nil {
			return nil, err
		}
		in.LagKnown, in.LagSec = known, lag
		if !known {
			for _, n := range ps.world.Nodes {
				if n.Status == "online" && !n.FirstResultAt.IsZero() {
					in.Stalled = true
					break
				}
			}
		}
	}
	gb := ps.base.View(SeriesKey{Kind: KindGlobal}, ps.start, ps.now, cfg)
	expected := gb.VolumePerMin * cfg.Window.Minutes()
	if gb.Known && !truncated && expected >= float64(cfg.CoverageMinExpected) {
		var total uint64
		for _, s := range samples {
			if s.Key.Kind == KindTarget {
				total += s.Window.Total
			}
		}
		in.VolumeRatio = ptr(float64(total) / expected)
	}
	return AssessPlatform(in, cfg), nil
}

func eventFamily(family string) bool {
	switch family {
	case anomaly.FamilyDropout, anomaly.FamilyRouting, anomaly.FamilyExternal, anomaly.FamilyPath, anomaly.FamilyPlatform:
		return true
	}
	return false
}

func nullable(v float64) *float64 {
	if !finite(v) {
		return nil
	}
	return &v
}

// reconcile turns the candidates and states of the pass into rows: open,
// update, close, each with hysteresis.
func (e *Engine) reconcile(ctx context.Context, ps *passState) error {
	cfg, now := ps.cfg, ps.now
	hcfg := stats.HysteresisConfig{MinDuration: cfg.OpenMinDuration, RecoveryWindow: cfg.Recovery}
	batch := &pgx.Batch{}
	var events []AnomalyEvent

	fps := make([]string, 0, len(ps.cands))
	for fp := range ps.cands {
		fps = append(fps, fp)
	}
	sort.Strings(fps)
	for _, fp := range fps {
		c := ps.cands[fp]
		row := ps.open[fp]
		var prev *anomaly.Details
		if row != nil {
			prev = &row.Details
		}
		if row == nil && !c.Immediate {
			h := e.pending[fp]
			if h.Observe(now, stats.ConditionBad, hcfg) != stats.TransitionEntered {
				e.pending[fp] = h
				continue
			}
		}
		delete(e.pending, fp)

		d := c.Details
		ind := anomaly.Independence{}
		if d.Independence != nil {
			ind = *d.Independence
		}
		if c.sig != nil {
			onset, lastBad, cum, peak := Progress(prev, *c.sig, c.persp, ind, ps.start, ps.end, c.onsetHint, cfg)
			d.OnsetAt, d.LastBadAt, d.Cumulative, d.Peak = &onset, &lastBad, &cum, &peak
		} else if prev != nil {
			if prev.OnsetAt != nil {
				d.OnsetAt = prev.OnsetAt
			}
			d.LastBadAt = &now
		} else {
			if d.OnsetAt == nil {
				d.OnsetAt = &now
			}
			d.LastBadAt = &now
		}
		d.Hysteresis = anomaly.Hysteresis{LastState: StateFiring.String(), LastFiringAt: now, Passes: 1}
		if prev != nil {
			d.Hysteresis.Passes = prev.Hysteresis.Passes + 1
		}
		detailsJSON, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("intelligence: encode details: %w", err)
		}
		dimJSON, _ := json.Marshal(c.Dimension)

		if row != nil {
			kind := c.Kind
			if row.Kind == anomaly.KindUnreachable {
				kind = row.Kind // an anomaly never steps back from unreachable while it is open
			}
			batch.Queue(`UPDATE anomalies SET window_end = $2, kind = $3, metric = $4, observed = $5, baseline = $6, deviation = $7,
					severity = $8, nodes_affected = $9, nodes_observing = $10, asns_affected = $11, countries_affected = $12, details = $13
				WHERE id = $1 AND status = 'open'`,
				row.ID, ps.end, kind, c.Metric, nullable(c.Observed), nullable(c.Baseline), nullable(c.Deviation), c.Severity,
				ind.NodesAffected, ind.NodesObserving, ind.ASNsAffected, ind.CountriesAffected, detailsJSON)
			ps.res.Updated++
			if row.Severity != c.Severity || row.Kind != kind {
				events = append(events, AnomalyEvent{Action: "updated", ID: row.ID, Kind: kind, ScopeType: c.ScopeType, ScopeID: c.ScopeID,
					Dimension: c.Dimension, Severity: c.Severity, Status: "open", DetectedAt: row.DetectedAt, NodesAffected: ind.NodesAffected,
					NodesObserving: ind.NodesObserving, ASNsAffected: ind.ASNsAffected, Fingerprint: fp})
			}
			continue
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("intelligence: new id: %w", err)
		}
		batch.Queue(`INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id, dimension,
				observed, baseline, deviation, severity, nodes_affected, nodes_observing, asns_affected, countries_affected,
				status, fingerprint, details)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, 'open', $18, $19)
			ON CONFLICT (fingerprint) WHERE status = 'open' DO NOTHING`,
			id, now, ps.start, ps.end, c.Kind, c.Metric, c.ScopeType, c.ScopeID, dimJSON, nullable(c.Observed), nullable(c.Baseline),
			nullable(c.Deviation), c.Severity, ind.NodesAffected, ind.NodesObserving, ind.ASNsAffected, ind.CountriesAffected, fp, detailsJSON)
		ps.res.Opened++
		events = append(events, AnomalyEvent{Action: "opened", ID: id, Kind: c.Kind, ScopeType: c.ScopeType, ScopeID: c.ScopeID,
			Dimension: c.Dimension, Severity: c.Severity, Status: "open", DetectedAt: now, NodesAffected: ind.NodesAffected,
			NodesObserving: ind.NodesObserving, ASNsAffected: ind.ASNsAffected, Fingerprint: fp})
	}
	for fp := range e.pending {
		if ps.cands[fp] == nil {
			delete(e.pending, fp)
		}
	}

	open := make([]string, 0, len(ps.open))
	for fp := range ps.open {
		if ps.cands[fp] == nil {
			open = append(open, fp)
		}
	}
	sort.Strings(open)
	for _, fp := range open {
		row := ps.open[fp]
		family := row.Details.Family
		state, known := ps.states[fp]
		label := state.String()
		switch {
		case ps.paused && family != anomaly.FamilyPlatform:
			// A platform problem says nothing about the Internet: hold everything.
			state, label = StateInsufficient, "paused"
		case !known && eventFamily(family):
			state, label = StateOK, StateOK.String()
		case !known:
			state, label = StateInsufficient, StateInsufficient.String()
		}

		h := stats.Hysteresis{Active: true, ActiveSince: row.DetectedAt}
		if row.Details.Hysteresis.ClearSince != nil {
			h.ClearSince = *row.Details.Hysteresis.ClearSince
		}
		cond := stats.ConditionHold
		if state == StateOK {
			cond = stats.ConditionGood
		}
		tr := h.Observe(now, cond, hcfg)
		d := row.Details
		reason := ""
		switch {
		case tr == stats.TransitionExited:
			reason = anomaly.CloseRecovered
			if eventFamily(family) {
				reason = anomaly.CloseEventOver
			}
		case state == StateInsufficient && label != "paused" && now.Sub(d.Hysteresis.LastFiringAt) >= cfg.StaleClose:
			reason = anomaly.CloseNoData
		}
		before := d.Hysteresis
		d.Hysteresis.LastState = label
		d.Hysteresis.ClearSince = nil
		if !h.ClearSince.IsZero() {
			d.Hysteresis.ClearSince = ptr(h.ClearSince)
		}
		if reason != "" {
			d.CloseReason = reason
			detailsJSON, err := json.Marshal(d)
			if err != nil {
				return fmt.Errorf("intelligence: encode details: %w", err)
			}
			batch.Queue(`UPDATE anomalies SET status = 'closed', closed_at = $2, details = $3 WHERE id = $1 AND status = 'open'`, row.ID, now, detailsJSON)
			ps.res.Closed++
			closedAt := now
			events = append(events, AnomalyEvent{Action: "closed", ID: row.ID, Kind: row.Kind, ScopeType: row.ScopeType, ScopeID: row.ScopeID,
				Dimension: row.Dimension, Severity: row.Severity, Status: "closed", DetectedAt: row.DetectedAt, ClosedAt: &closedAt,
				NodesAffected: row.NodesAffected, NodesObserving: row.NodesObserving, ASNsAffected: row.ASNsAffected, Fingerprint: fp, CloseReason: reason})
			continue
		}
		sameClear := (before.ClearSince == nil) == (d.Hysteresis.ClearSince == nil) &&
			(before.ClearSince == nil || before.ClearSince.Equal(*d.Hysteresis.ClearSince))
		if before.LastState == d.Hysteresis.LastState && sameClear {
			continue
		}
		detailsJSON, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("intelligence: encode details: %w", err)
		}
		batch.Queue(`UPDATE anomalies SET details = $2 WHERE id = $1 AND status = 'open'`, row.ID, detailsJSON)
	}

	ps.res.OpenAnomalies = len(ps.open) + ps.res.Opened - ps.res.Closed
	if batch.Len() > 0 {
		br := e.pool.SendBatch(ctx, batch)
		for i := 0; i < batch.Len(); i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("intelligence: write anomalies: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("intelligence: write anomalies: %w", err)
		}
	}
	if e.events != nil {
		for _, ev := range events {
			if err := e.events.Publish(ctx, SubjectAnomaly, ev); err != nil {
				e.log.Warn("anomaly event not published", "error", err, "anomaly", ev.ID)
			}
		}
	}
	return nil
}

// ensureBaselines makes sure the engine has a baseline set: it loads the
// persisted one when it is newer than the cached one (another process rebuilt
// it, or this process just started) and builds one when there is none at all.
func (e *Engine) ensureBaselines(ctx context.Context) error {
	cur := e.baselines.Load()
	var persisted *time.Time
	if err := e.pool.QueryRow(ctx, `SELECT max(built_at) FROM intelligence_baselines`).Scan(&persisted); err != nil {
		return fmt.Errorf("intelligence: baseline age: %w", err)
	}
	if persisted != nil && (cur == nil || persisted.After(cur.BuiltAt)) {
		b, err := e.loadBaselines(ctx)
		if err != nil {
			return err
		}
		e.baselines.Store(b)
		return nil
	}
	if cur != nil {
		return nil
	}
	if _, err := e.builder.RunOnce(ctx); err != nil {
		return err
	}
	if e.baselines.Load() == nil {
		return errors.New("intelligence: no baselines yet, another process is building them")
	}
	return nil
}

func (e *Engine) loadBaselines(ctx context.Context) (*Baselines, error) {
	rows, err := e.pool.Query(ctx, `SELECT series_key, built_at, model FROM intelligence_baselines`)
	if err != nil {
		return nil, fmt.Errorf("intelligence: load baselines: %w", err)
	}
	defer rows.Close()
	b := &Baselines{models: map[string]*seriesModel{}}
	for rows.Next() {
		var ks string
		var built time.Time
		var model []byte
		if err := rows.Scan(&ks, &built, &model); err != nil {
			return nil, fmt.Errorf("intelligence: scan baseline: %w", err)
		}
		key, err := ParseSeriesKey(ks)
		if err == nil {
			var m *seriesModel
			if m, err = decodeModel(key, model); err == nil {
				b.models[ks] = m
			}
		}
		if err != nil {
			e.log.Warn("persisted baseline skipped", "series", ks, "error", err)
			continue
		}
		if built.After(b.BuiltAt) {
			b.BuiltAt = built
		}
	}
	return b, rows.Err()
}

func (e *Engine) saveBaselines(ctx context.Context, b *Baselines) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("intelligence: save baselines: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	batch := &pgx.Batch{}
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		br := tx.SendBatch(ctx, batch)
		n := batch.Len()
		batch = &pgx.Batch{}
		for i := 0; i < n; i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("intelligence: save baselines: %w", err)
			}
		}
		return br.Close()
	}
	for ks, m := range b.models {
		var first *time.Time
		if !m.firstSeen.IsZero() {
			first = &m.firstSeen
		}
		batch.Queue(`INSERT INTO intelligence_baselines (series_key, scope_kind, built_at, first_seen_at, samples, model)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (series_key) DO UPDATE SET scope_kind = EXCLUDED.scope_kind, built_at = EXCLUDED.built_at,
				first_seen_at = EXCLUDED.first_seen_at, samples = EXCLUDED.samples, model = EXCLUDED.model`,
			ks, string(m.key.Kind), b.BuiltAt, first, m.samples, m.encode())
		if batch.Len() >= 500 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM intelligence_baselines WHERE built_at < $1`, b.BuiltAt); err != nil {
		return fmt.Errorf("intelligence: prune baselines: %w", err)
	}
	return tx.Commit(ctx)
}

// rebuildPass learns all baselines from agg_1h and agg_5m, persists them and
// swaps them in.
func (e *Engine) rebuildPass(ctx context.Context) (loop.Result, error) {
	now := e.now().UTC()
	cfg := e.loadConfig(ctx)
	q0 := e.queries.Load()
	world, err := e.loadWorld(ctx)
	if err != nil {
		return loop.Result{}, err
	}
	historyFrom := now.AddDate(0, 0, -cfg.BaselineDays).Truncate(time.Hour)
	exclusions, err := e.loadExclusions(ctx, historyFrom, now)
	if err != nil {
		return loop.Result{}, err
	}
	bb := NewBaselineBuilder(cfg, now, exclusions)

	// Provider, category and global series are pooled from the target rows.
	type pooledBucket map[int64]*HistoryRow
	pool := func(dst map[SeriesKey]pooledBucket, r HistoryRow) {
		if r.Key.Kind != KindTarget {
			return
		}
		keys := []SeriesKey{{Kind: KindGlobal}}
		if t, ok := world.Targets[r.Key.TargetID]; ok {
			if t.ProviderSlug != "" {
				keys = append(keys, SeriesKey{Kind: KindProvider, Group: t.ProviderSlug})
			}
			if t.Category != "" {
				keys = append(keys, SeriesKey{Kind: KindCategory, Group: t.Category})
			}
		}
		for _, k := range keys {
			if dst[k] == nil {
				dst[k] = pooledBucket{}
			}
			p := dst[k][r.Bucket.Unix()]
			if p == nil {
				p = &HistoryRow{Key: k, Bucket: r.Bucket, P50: math.NaN(), P95: math.NaN(), Loss: math.NaN()}
				dst[k][r.Bucket.Unix()] = p
			}
			p.Total += r.Total
			p.OK += r.OK
		}
	}
	feed := func(src map[SeriesKey]pooledBucket, add func(HistoryRow)) {
		keys := make([]SeriesKey, 0, len(src))
		for k := range src {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, k := range keys {
			buckets := make([]int64, 0, len(src[k]))
			for b := range src[k] {
				buckets = append(buckets, b)
			}
			sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })
			for _, b := range buckets {
				add(*src[k][b])
			}
		}
	}

	recentPooled := map[SeriesKey]pooledBucket{}
	recentTo := now.Add(-cfg.Watermark).Truncate(5 * time.Minute)
	recentFrom := recentTo.Add(-time.Duration(cfg.BaselineTrailingHours) * time.Hour)
	if err := e.queryHistory(ctx, "agg_5m", false, recentFrom, recentTo, func(r HistoryRow) {
		bb.AddRecent(r)
		pool(recentPooled, r)
	}); err != nil {
		return loop.Result{}, err
	}
	feed(recentPooled, bb.AddRecent)

	hourlyPooled := map[SeriesKey]pooledBucket{}
	hourlyTo := now.Truncate(time.Hour)
	if err := e.queryHistory(ctx, "agg_1h", false, historyFrom, hourlyTo, func(r HistoryRow) {
		bb.AddHourly(r)
		pool(hourlyPooled, r)
	}); err != nil {
		return loop.Result{}, err
	}
	crossFrom := now.AddDate(0, 0, -cfg.BaselineCrossDays).Truncate(time.Hour)
	if err := e.queryHistory(ctx, "agg_1h", true, crossFrom, hourlyTo, bb.AddHourly); err != nil {
		return loop.Result{}, err
	}
	feed(hourlyPooled, bb.AddHourly)

	b := bb.Build()
	if err := e.saveBaselines(ctx, b); err != nil {
		return loop.Result{}, err
	}
	e.baselines.Store(b)
	res := BaselineResult{Ran: true, Series: b.Len(), Skipped: b.Skipped, Excluded: bb.Excluded, Queries: int(e.queries.Load() - q0)}
	e.mu.Lock()
	e.lastBaseline = res
	e.mu.Unlock()
	if b.Skipped > 0 {
		e.log.Warn("baseline series beyond max_series_per_scope were skipped", "skipped", b.Skipped)
	}
	return loop.Result{Items: b.Len(), Details: map[string]any{"series": b.Len(), "skipped": b.Skipped,
		"excluded_buckets": bb.Excluded, "clickhouse_queries": res.Queries, "exclusions": len(exclusions)}}, nil
}
