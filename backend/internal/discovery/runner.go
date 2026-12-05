package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// Options configure the runner.
type Options struct {
	// BrandName and SiteURL form the User-Agent: "<Brand>-discovery/1.0 (+<SiteURL>)".
	BrandName string
	SiteURL   string
	// CacheDir holds one subdirectory per source. Default: <tmp>/netpulse-discovery.
	CacheDir string
	// TickInterval is how often the schedule is checked. Default 30 s.
	TickInterval time.Duration
	// FailingAfter is the number of consecutive failed runs after which a
	// source is marked failing. Default 3.
	FailingAfter int
	// SyncTimeout bounds one run. Default 30 min.
	SyncTimeout time.Duration
	// Jitter is the fraction of the interval added at random per run. Default 0.1.
	Jitter float64
	// Policy guards outbound requests. The zero value is https to public hosts.
	Policy safedial.Policy
	// Getenv reads secrets by variable name, on every check and run, so a
	// changed value applies without a restart. Default os.Getenv; the server
	// passes sourcecreds.Store.Getenv (stored value first).
	Getenv func(string) string
	// Sleep is used for pacing and backoff. Tests inject a recorder.
	Sleep func(ctx context.Context, d time.Duration) error
	// MaxResponseBytes overrides the size cap of every fetcher. Default 64 MiB.
	MaxResponseBytes int64
}

// Runner schedules the registered connectors.
type Runner struct {
	d          Deps
	o          Options
	connectors map[string]Connector
	order      []string
	store      *Store

	mu      sync.Mutex
	running map[string]bool
	wg      sync.WaitGroup
}

// NewRunner registers the connectors. IDs must be unique.
func NewRunner(d Deps, o Options, connectors ...Connector) (*Runner, error) {
	if d.Pool == nil {
		return nil, errors.New("discovery: Deps.Pool is required")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Clock == nil {
		d.Clock = systemClock{}
	}
	if o.CacheDir == "" {
		o.CacheDir = filepath.Join(os.TempDir(), "netpulse-discovery")
	}
	if o.TickInterval <= 0 {
		o.TickInterval = 30 * time.Second
	}
	if o.FailingAfter <= 0 {
		o.FailingAfter = 3
	}
	if o.SyncTimeout <= 0 {
		o.SyncTimeout = 30 * time.Minute
	}
	if o.Jitter <= 0 {
		o.Jitter = 0.1
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	r := &Runner{d: d, o: o, connectors: map[string]Connector{}, running: map[string]bool{},
		store: NewStore(d.Pool, d.Clock.Now)}
	for _, c := range connectors {
		id := c.ID()
		if id == "" {
			return nil, errors.New("discovery: connector with empty id")
		}
		if _, dup := r.connectors[id]; dup {
			return nil, fmt.Errorf("discovery: duplicate connector %q", id)
		}
		r.connectors[id] = c
		r.order = append(r.order, id)
	}
	return r, nil
}

// Store returns the upsert helpers bound to the runner's pool.
func (r *Runner) Store() *Store { return r.store }

// EnsureSources writes one external_sources row per registered connector. The
// license metadata is refreshed from the code on every start. enabled,
// sync_interval_sec and config belong to the administrator and are only set
// when the row is created. A stub is forced to disabled.
func (r *Runner) EnsureSources(ctx context.Context) error {
	for _, id := range r.order {
		info := r.connectors[id].Describe()
		interval := int(info.DefaultInterval / time.Second)
		if interval <= 0 {
			interval = 86400
		}
		kind := info.Kind
		if kind == "" {
			kind = "registry"
		}
		cu := info.CommercialUse
		if cu == "" {
			cu = CommercialUnknown
		}
		enabled := info.DefaultEnabled && info.Implemented && !info.RequiresSecret
		health := "unknown"
		if !enabled {
			health = "disabled"
		}
		_, err := r.d.Pool.Exec(ctx, `INSERT INTO external_sources
			(id, name, kind, url, license, license_url, attribution, commercial_use, enabled, sync_interval_sec, health)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, kind = EXCLUDED.kind, url = EXCLUDED.url,
				license = EXCLUDED.license, license_url = EXCLUDED.license_url, attribution = EXCLUDED.attribution,
				commercial_use = EXCLUDED.commercial_use, updated_at = now()
			WHERE (external_sources.name, external_sources.kind, external_sources.url, external_sources.license,
			       external_sources.license_url, external_sources.attribution, external_sources.commercial_use)
			  IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.kind, EXCLUDED.url, EXCLUDED.license, EXCLUDED.license_url,
			       EXCLUDED.attribution, EXCLUDED.commercial_use)`,
			id, info.Name, kind, info.URL, info.License, info.LicenseURL, info.Attribution, cu, enabled, interval, health)
		if err != nil {
			return fmt.Errorf("discovery: ensure source %s: %w", id, err)
		}
		if !info.Implemented {
			if _, err := r.d.Pool.Exec(ctx, `UPDATE external_sources SET enabled = false, health = 'disabled',
				last_error = 'not implemented', updated_at = now()
				WHERE id = $1 AND (enabled OR health <> 'disabled' OR last_error <> 'not implemented')`, id); err != nil {
				return fmt.Errorf("discovery: disable stub %s: %w", id, err)
			}
			continue
		}
		// A connector that replaced a stub, or whose secret is set now.
		if _, err := r.d.Pool.Exec(ctx, `UPDATE external_sources SET last_error = '', updated_at = now()
			WHERE id = $1 AND (last_error = 'not implemented' OR (last_error LIKE $2 AND $3))`,
			id, notConfiguredPrefix+"%", len(r.missingSecrets(info)) == 0); err != nil {
			return fmt.Errorf("discovery: clear source %s: %w", id, err)
		}
	}
	return r.reconcileHealth(ctx)
}

const notConfiguredPrefix = "not configured: "

// missingSecrets names the required environment variables that are not set.
func (r *Runner) missingSecrets(info SourceInfo) []string {
	if !info.RequiresSecret {
		return nil
	}
	var out []string
	for _, name := range info.SecretEnv {
		if strings.TrimSpace(r.o.Getenv(name)) == "" {
			out = append(out, name)
		}
	}
	return out
}

func notConfiguredError(missing []string) string {
	verb := " is not set"
	if len(missing) > 1 {
		verb = " are not set"
	}
	return notConfiguredPrefix + strings.Join(missing, ", ") + verb
}

// markNotConfigured records that an enabled source cannot run because a
// required secret is missing. It is not a failure of the source: health stays
// unknown, and no run is recorded.
func (r *Runner) markNotConfigured(ctx context.Context, id string, missing []string) error {
	msg := notConfiguredError(missing)
	if _, err := r.d.Pool.Exec(ctx, `UPDATE external_sources SET health = 'unknown', last_error = $2, updated_at = now()
		WHERE id = $1 AND enabled AND (health <> 'unknown' OR last_error <> $2)`, id, msg); err != nil {
		return fmt.Errorf("discovery: mark %s not configured: %w", id, err)
	}
	return nil
}

// reconcileHealth keeps health in step with the enabled switch.
func (r *Runner) reconcileHealth(ctx context.Context) error {
	_, err := r.d.Pool.Exec(ctx, `UPDATE external_sources SET
			health = CASE WHEN enabled THEN 'unknown' ELSE 'disabled' END, updated_at = now()
		WHERE id = ANY($1) AND ((NOT enabled AND health <> 'disabled') OR (enabled AND health = 'disabled'))`, r.order)
	if err != nil {
		return fmt.Errorf("discovery: reconcile health: %w", err)
	}
	return nil
}

// Run ensures the source rows and then schedules until the context ends.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.EnsureSources(ctx); err != nil {
		return err
	}
	t := time.NewTicker(r.o.TickInterval)
	defer t.Stop()
	for {
		if _, err := r.startDue(ctx); err != nil && ctx.Err() == nil {
			r.d.Logger.Error("discovery: schedule pass failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return ctx.Err()
		case <-t.C:
		}
	}
}

type sourceRow struct {
	id          string
	enabled     bool
	intervalSec int
	config      []byte
	health      string
	lastSync    *time.Time
	lastSuccess *time.Time
	lastError   string
	name, kind  string
	url         string
	license     string
	licenseURL  string
	attribution string
	commercial  string
}

func (r *Runner) loadSources(ctx context.Context) ([]sourceRow, error) {
	rows, err := r.d.Pool.Query(ctx, `SELECT id, enabled, sync_interval_sec, config, health, last_sync_at, last_success_at,
		last_error, name, kind, url, license, license_url, attribution, commercial_use
		FROM external_sources WHERE id = ANY($1) ORDER BY id`, r.order)
	if err != nil {
		return nil, fmt.Errorf("discovery: load sources: %w", err)
	}
	defer rows.Close()
	var out []sourceRow
	for rows.Next() {
		var s sourceRow
		if err := rows.Scan(&s.id, &s.enabled, &s.intervalSec, &s.config, &s.health, &s.lastSync, &s.lastSuccess,
			&s.lastError, &s.name, &s.kind, &s.url, &s.license, &s.licenseURL, &s.attribution, &s.commercial); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// nextDue returns when a source is due: last sync plus the interval plus a
// jitter that is stable for one (source, last sync) pair.
func (r *Runner) nextDue(s sourceRow) time.Time {
	if s.lastSync == nil {
		return time.Time{}
	}
	interval := time.Duration(s.intervalSec) * time.Second
	if interval < time.Minute {
		interval = time.Minute
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(s.id + s.lastSync.UTC().Format(time.RFC3339Nano)))
	frac := float64(h.Sum32()%1000) / 1000
	return s.lastSync.Add(interval + time.Duration(float64(interval)*r.o.Jitter*frac))
}

func (r *Runner) startDue(ctx context.Context) ([]string, error) {
	if err := r.reconcileHealth(ctx); err != nil {
		return nil, err
	}
	sources, err := r.loadSources(ctx)
	if err != nil {
		return nil, err
	}
	now := r.d.Clock.Now()
	var started []string
	for _, s := range sources {
		c := r.connectors[s.id]
		info := c.Describe()
		if !s.enabled || !info.Implemented {
			continue
		}
		if missing := r.missingSecrets(info); len(missing) > 0 {
			if err := r.markNotConfigured(ctx, s.id, missing); err != nil {
				return started, err
			}
			continue
		}
		if now.Before(r.nextDue(s)) {
			continue
		}
		if !r.claim(s.id) {
			continue
		}
		started = append(started, s.id)
		r.wg.Add(1)
		go func(id string) {
			defer r.wg.Done()
			defer r.release(id)
			if _, err := r.runSource(ctx, id); err != nil && !errors.Is(err, ErrAlreadyRunning) {
				r.d.Logger.Warn("discovery: sync failed", "source", id, "error", err.Error())
			}
		}(s.id)
	}
	return started, nil
}

// RunDue starts every due source and waits for all running syncs. It is the
// synchronous form of one schedule pass.
func (r *Runner) RunDue(ctx context.Context) ([]string, error) {
	started, err := r.startDue(ctx)
	r.wg.Wait()
	return started, err
}

func (r *Runner) claim(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running[id] {
		return false
	}
	r.running[id] = true
	return true
}

func (r *Runner) release(id string) {
	r.mu.Lock()
	delete(r.running, id)
	r.mu.Unlock()
}

// RunResult describes one finished run.
type RunResult struct {
	RunID      uuid.UUID  `json:"run_id"`
	SourceID   string     `json:"source_id"`
	Status     string     `json:"status"` // success, partial, failed
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Seen       int        `json:"items_seen"`
	Created    int        `json:"items_created"`
	Updated    int        `json:"items_updated"`
	Error      string     `json:"error"`
	Health     string     `json:"health"`
}

// SyncNow runs one source at once, for the admin UI. It refuses stubs,
// disabled sources and a source that is already running anywhere.
func (r *Runner) SyncNow(ctx context.Context, sourceID string) (RunResult, error) {
	c, ok := r.connectors[sourceID]
	if !ok {
		return RunResult{}, ErrUnknownSource
	}
	if !c.Describe().Implemented {
		return RunResult{}, ErrNotImplemented
	}
	var enabled bool
	err := r.d.Pool.QueryRow(ctx, `SELECT enabled FROM external_sources WHERE id = $1`, sourceID).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunResult{}, ErrUnknownSource
	}
	if err != nil {
		return RunResult{}, fmt.Errorf("discovery: sync now: %w", err)
	}
	if !enabled {
		return RunResult{}, ErrSourceDisabled
	}
	if missing := r.missingSecrets(c.Describe()); len(missing) > 0 {
		if err := r.markNotConfigured(ctx, sourceID, missing); err != nil {
			return RunResult{}, err
		}
		return RunResult{}, fmt.Errorf("%w: %s", ErrMissingSecret, strings.Join(missing, ", "))
	}
	if !r.claim(sourceID) {
		return RunResult{}, ErrAlreadyRunning
	}
	defer r.release(sourceID)
	return r.runSource(ctx, sourceID)
}

func lockKey(sourceID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("netpulse.discovery." + sourceID))
	return int64(h.Sum64())
}

func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "..."
	}
	return s
}

// runSource does one run under a PostgreSQL advisory lock, so two server
// processes never sync the same source at the same time.
func (r *Runner) runSource(ctx context.Context, id string) (RunResult, error) {
	c := r.connectors[id]
	info := c.Describe()
	res := RunResult{SourceID: id}

	conn, err := r.d.Pool.Acquire(ctx)
	if err != nil {
		return res, fmt.Errorf("discovery: acquire: %w", err)
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey(id)).Scan(&locked); err != nil {
		return res, fmt.Errorf("discovery: lock %s: %w", id, err)
	}
	if !locked {
		return res, ErrAlreadyRunning
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey(id)) //nolint:errcheck

	var config []byte
	if err := conn.QueryRow(ctx, `SELECT config FROM external_sources WHERE id = $1`, id).Scan(&config); err != nil {
		return res, fmt.Errorf("discovery: source %s: %w", id, err)
	}
	start := r.d.Clock.Now().UTC()
	// A run row that is still "running" while we hold the lock belongs to a process that died.
	if _, err := conn.Exec(ctx, `UPDATE source_sync_runs SET status = 'failed', finished_at = $2, error = 'interrupted'
		WHERE source_id = $1 AND status = 'running'`, id, start); err != nil {
		return res, fmt.Errorf("discovery: close stale runs: %w", err)
	}
	runID, err := uuid.NewV7()
	if err != nil {
		return res, err
	}
	res.RunID, res.StartedAt = runID, start
	if _, err := conn.Exec(ctx, `INSERT INTO source_sync_runs (id, source_id, started_at, status) VALUES ($1,$2,$3,'running')`,
		runID, id, start); err != nil {
		return res, fmt.Errorf("discovery: start run: %w", err)
	}

	sc := &SyncContext{
		SourceID: id,
		HTTP: NewFetcher(FetchOptions{
			UserAgent:   UserAgent(r.o.BrandName, r.o.SiteURL),
			CacheDir:    filepath.Join(r.o.CacheDir, id),
			MinInterval: info.MinRequestInterval,
			MaxBytes:    r.o.MaxResponseBytes,
			Policy:      r.o.Policy,
			Sleep:       r.o.Sleep,
			Now:         r.d.Clock.Now,
		}),
		Store:  r.store,
		Config: json.RawMessage(config),
		Secret: r.o.Getenv,
		State:  NewState(r.d.Pool, id),
		Log:    r.d.Logger.With("source", id),
		Now:    r.d.Clock.Now,
	}
	stats, syncErr := r.safeSync(ctx, c, sc, info)

	// Bookkeeping must survive a cancelled context (shutdown during a run).
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	end := r.d.Clock.Now().UTC()
	res.FinishedAt = &end
	res.Seen, res.Created, res.Updated = stats.Seen, stats.Created, stats.Updated
	switch {
	case syncErr != nil:
		res.Status, res.Error = "failed", clip(syncErr.Error(), 500)
	case len(stats.Warnings) > 0:
		res.Status, res.Error = "partial", clip(strings.Join(stats.Warnings, "; "), 500)
	default:
		res.Status = "success"
	}
	details := stats.Details
	if details == nil {
		details = map[string]any{}
	}
	if len(stats.Warnings) > 0 {
		details["warnings"] = stats.Warnings
	}
	details["requests"] = sc.HTTP.Requests
	dj, _ := json.Marshal(details)
	if _, err := conn.Exec(bctx, `UPDATE source_sync_runs SET finished_at=$2, status=$3, items_seen=$4, items_created=$5,
		items_updated=$6, error=$7, details=$8::jsonb WHERE id=$1`,
		runID, end, res.Status, res.Seen, res.Created, res.Updated, res.Error, string(dj)); err != nil {
		return res, fmt.Errorf("discovery: finish run: %w", err)
	}

	res.Health = "ok"
	switch res.Status {
	case "partial":
		res.Health = "degraded"
	case "failed":
		res.Health = "degraded"
		rows, err := conn.Query(bctx, `SELECT status FROM source_sync_runs WHERE source_id = $1 AND status <> 'running'
			ORDER BY started_at DESC, id DESC LIMIT $2`, id, r.o.FailingAfter)
		if err != nil {
			return res, fmt.Errorf("discovery: read run history: %w", err)
		}
		failed := 0
		for rows.Next() {
			var st string
			if err := rows.Scan(&st); err != nil {
				rows.Close()
				return res, err
			}
			if st != "failed" {
				break
			}
			failed++
		}
		rows.Close()
		if failed >= r.o.FailingAfter {
			res.Health = "failing"
		}
	}
	if _, err := conn.Exec(bctx, `UPDATE external_sources SET
			health = CASE WHEN enabled THEN $2 ELSE 'disabled' END,
			last_sync_at = $3,
			last_success_at = CASE WHEN $4 THEN $3 ELSE last_success_at END,
			last_error = $5, updated_at = now()
		WHERE id = $1`, id, res.Health, end, res.Status == "success", res.Error); err != nil {
		return res, fmt.Errorf("discovery: update source health: %w", err)
	}
	r.d.Logger.Info("discovery: sync finished", "source", id, "status", res.Status, "seen", res.Seen,
		"created", res.Created, "updated", res.Updated, "health", res.Health, "duration_ms", end.Sub(start).Milliseconds())
	return res, syncErr
}

func (r *Runner) safeSync(ctx context.Context, c Connector, sc *SyncContext, info SourceInfo) (stats SyncStats, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("discovery: connector %s panicked: %v", c.ID(), p)
		}
	}()
	if info.RequiresSecret {
		for _, name := range info.SecretEnv {
			if sc.Secret(name) == "" {
				return stats, fmt.Errorf("%w: %s", ErrMissingSecret, name)
			}
		}
	}
	sctx, cancel := context.WithTimeout(ctx, r.o.SyncTimeout)
	defer cancel()
	return c.Sync(sctx, sc)
}

// SourceStatus is the admin view of one source.
type SourceStatus struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	URL            string     `json:"url"`
	License        string     `json:"license"`
	LicenseURL     string     `json:"license_url"`
	Attribution    string     `json:"attribution"`
	CommercialUse  string     `json:"commercial_use"`
	Implemented    bool       `json:"implemented"`
	Enabled        bool       `json:"enabled"`
	DefaultEnabled bool       `json:"default_enabled"`
	DefaultReason  string     `json:"default_reason"`
	Running        bool       `json:"running"`
	Health         string     `json:"health"`
	IntervalSec    int        `json:"sync_interval_sec"`
	LastSyncAt     *time.Time `json:"last_sync_at"`
	LastSuccessAt  *time.Time `json:"last_success_at"`
	NextDueAt      *time.Time `json:"next_due_at"`
	LastError      string     `json:"last_error"`
	// MissingSecrets names environment variables that are not set. Values are never reported.
	MissingSecrets []string `json:"missing_secrets"`
	// NotConfigured is true when the source cannot run because a required
	// secret is missing. It is not counted as a failure.
	NotConfigured bool       `json:"not_configured"`
	LastRun       *RunResult `json:"last_run"`
}

// Status reports every registered source with its last run.
func (r *Runner) Status(ctx context.Context) ([]SourceStatus, error) {
	sources, err := r.loadSources(ctx)
	if err != nil {
		return nil, err
	}
	last := map[string]*RunResult{}
	rows, err := r.d.Pool.Query(ctx, `SELECT DISTINCT ON (source_id) id, source_id, status, started_at, finished_at,
		items_seen, items_created, items_updated, error FROM source_sync_runs WHERE source_id = ANY($1)
		ORDER BY source_id, started_at DESC, id DESC`, r.order)
	if err != nil {
		return nil, fmt.Errorf("discovery: load runs: %w", err)
	}
	for rows.Next() {
		var rr RunResult
		if err := rows.Scan(&rr.RunID, &rr.SourceID, &rr.Status, &rr.StartedAt, &rr.FinishedAt, &rr.Seen, &rr.Created,
			&rr.Updated, &rr.Error); err != nil {
			rows.Close()
			return nil, err
		}
		last[rr.SourceID] = &rr
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	running := map[string]bool{}
	for k, v := range r.running {
		running[k] = v
	}
	r.mu.Unlock()
	out := make([]SourceStatus, 0, len(sources))
	for _, s := range sources {
		info := r.connectors[s.id].Describe()
		st := SourceStatus{ID: s.id, Name: s.name, Kind: s.kind, URL: s.url, License: s.license, LicenseURL: s.licenseURL,
			Attribution: s.attribution, CommercialUse: s.commercial, Implemented: info.Implemented, Enabled: s.enabled,
			DefaultEnabled: info.DefaultEnabled, DefaultReason: info.DefaultReason,
			Running: running[s.id] || (last[s.id] != nil && last[s.id].Status == "running"), Health: s.health,
			IntervalSec: s.intervalSec, LastSyncAt: s.lastSync, LastSuccessAt: s.lastSuccess, LastError: s.lastError,
			MissingSecrets: []string{}, LastRun: last[s.id]}
		for _, name := range info.SecretEnv {
			if r.o.Getenv(name) == "" {
				st.MissingSecrets = append(st.MissingSecrets, name)
			}
		}
		st.NotConfigured = info.Implemented && len(r.missingSecrets(info)) > 0
		if s.enabled && info.Implemented && !st.NotConfigured {
			due := r.nextDue(s)
			if due.IsZero() {
				due = r.d.Clock.Now()
			}
			st.NextDueAt = &due
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
