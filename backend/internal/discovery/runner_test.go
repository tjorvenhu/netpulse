package discovery

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type fakeConnector struct {
	id    string
	info  SourceInfo
	sync  func(ctx context.Context, sc *SyncContext) (SyncStats, error)
	calls atomic.Int32
}

func (f *fakeConnector) ID() string           { return f.id }
func (f *fakeConnector) Describe() SourceInfo { return f.info }
func (f *fakeConnector) Sync(ctx context.Context, sc *SyncContext) (SyncStats, error) {
	f.calls.Add(1)
	if f.sync == nil {
		return SyncStats{}, nil
	}
	return f.sync(ctx, sc)
}

func fake(id string, enabled bool) *fakeConnector {
	return &fakeConnector{id: id, info: SourceInfo{Name: "Fake " + id, Kind: "registry", URL: "https://example.org/" + id,
		License: "CC0-1.0", LicenseURL: "https://example.org/license", Attribution: "Example", CommercialUse: CommercialAllowed,
		DefaultInterval: time.Hour, DefaultEnabled: enabled, Implemented: true}}
}

func testRunner(t *testing.T, pool *pgxpool.Pool, clock *fakeClock, env map[string]string, cs ...Connector) *Runner {
	t.Helper()
	rec := &sleepRecorder{}
	r, err := NewRunner(Deps{Pool: pool, Logger: quietLogger(), Clock: clock},
		Options{BrandName: "NetPulse", SiteURL: "https://netpulse.example", CacheDir: t.TempDir(), Policy: localPolicy,
			Sleep: rec.Sleep, Getenv: func(k string) string { return env[k] }}, cs...)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.EnsureSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func health(t *testing.T, pool *pgxpool.Pool, id string) string {
	return queryOne[string](t, pool, `SELECT health FROM external_sources WHERE id=$1`, id)
}

func TestEnsureSourcesDefaults(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	open := fake("open", true)
	closed := fake("closed", false)
	needsKey := fake("needs_key", true)
	needsKey.info.SecretEnv, needsKey.info.RequiresSecret = []string{"NETPULSE_X_TOKEN"}, true
	stub := NewStub("stub", SourceInfo{Name: "Stub", CommercialUse: CommercialForbidden, License: "CC BY-NC 4.0", DefaultEnabled: true})
	r := testRunner(t, pool, clock, nil, open, closed, needsKey, stub)

	got := queryOne[string](t, pool, `SELECT string_agg(id||':'||enabled||':'||health||':'||commercial_use||':'||sync_interval_sec, ' ' ORDER BY id) FROM external_sources`)
	want := "closed:false:disabled:allowed:3600 needs_key:false:disabled:allowed:3600 open:true:unknown:allowed:3600 stub:false:disabled:forbidden:86400"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := queryOne[string](t, pool, `SELECT name||'|'||url||'|'||license||'|'||license_url||'|'||attribution FROM external_sources WHERE id='open'`); got != "Fake open|https://example.org/open|CC0-1.0|https://example.org/license|Example" {
		t.Errorf("metadata = %s", got)
	}

	// The administrator's switches survive a restart. Metadata follows the code. A stub is switched off again.
	mustExec(t, pool, `UPDATE external_sources SET enabled = NOT enabled, sync_interval_sec = 120, config = '{"k":1}' WHERE id IN ('open','closed')`)
	mustExec(t, pool, `UPDATE external_sources SET enabled = true, health = 'ok' WHERE id = 'stub'`)
	open.info.License = "CC BY 4.0"
	if err := r.EnsureSources(context.Background()); err != nil {
		t.Fatal(err)
	}
	got = queryOne[string](t, pool, `SELECT string_agg(id||':'||enabled||':'||health||':'||license||':'||sync_interval_sec||':'||config::text, ' ' ORDER BY id) FROM external_sources WHERE id <> 'needs_key'`)
	want = `closed:true:unknown:CC0-1.0:120:{"k": 1} open:false:disabled:CC BY 4.0:120:{"k": 1} stub:false:disabled:CC BY-NC 4.0:86400:{}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	if _, err := r.SyncNow(context.Background(), "stub"); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("stub: %v", err)
	}
	if _, err := r.SyncNow(context.Background(), "open"); !errors.Is(err, ErrSourceDisabled) {
		t.Errorf("disabled: %v", err)
	}
	if _, err := r.SyncNow(context.Background(), "nope"); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("unknown: %v", err)
	}
	if started, err := r.RunDue(context.Background()); err != nil || len(started) != 1 || started[0] != "closed" {
		t.Errorf("RunDue started %v, %v", started, err)
	}
	if stub.Describe().Implemented {
		t.Error("stub claims to be implemented")
	}
	if _, err := NewRunner(Deps{Pool: pool}, Options{}, fake("a", true), fake("a", true)); err == nil {
		t.Error("duplicate id accepted")
	}
}

func TestHealthTransitionsAndRunRows(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	var mode atomic.Value
	mode.Store("ok")
	c := fake("src", true)
	c.sync = func(ctx context.Context, sc *SyncContext) (SyncStats, error) {
		st := SyncStats{Seen: 10, Created: 3, Updated: 2}
		st.Detail("cursor", 42)
		switch mode.Load() {
		case "partial":
			st.Warn("page %d failed", 3)
			return st, nil
		case "fail":
			return SyncStats{Seen: 1}, errors.New("upstream said no")
		case "panic":
			panic("boom")
		}
		return st, nil
	}
	r := testRunner(t, pool, clock, nil, c)
	ctx := context.Background()

	steps := []struct{ mode, status, health string }{
		{"ok", "success", "ok"},
		{"partial", "partial", "degraded"},
		{"ok", "success", "ok"},
		{"fail", "failed", "degraded"},
		{"fail", "failed", "degraded"},
		{"fail", "failed", "failing"},
		{"panic", "failed", "failing"},
		{"partial", "partial", "degraded"},
		{"fail", "failed", "degraded"},
		{"ok", "success", "ok"},
	}
	for i, s := range steps {
		mode.Store(s.mode)
		clock.Advance(time.Minute)
		res, err := r.SyncNow(ctx, "src")
		if (err != nil) != (s.status == "failed") {
			t.Fatalf("step %d: err = %v", i, err)
		}
		if res.Status != s.status || res.Health != s.health || health(t, pool, "src") != s.health {
			t.Fatalf("step %d (%s): status=%s health=%s db=%s, want %s/%s", i, s.mode, res.Status, res.Health, health(t, pool, "src"), s.status, s.health)
		}
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM source_sync_runs WHERE source_id='src' AND finished_at IS NOT NULL AND finished_at >= started_at`); n != len(steps) {
		t.Errorf("%d finished run rows, want %d", n, len(steps))
	}
	if got := queryOne[string](t, pool, `SELECT status||'|'||items_seen||'|'||items_created||'|'||items_updated||'|'||error||'|'||(details->>'cursor')
		FROM source_sync_runs WHERE source_id='src' ORDER BY started_at LIMIT 1`); got != "success|10|3|2||42" {
		t.Errorf("first run row = %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT error||'|'||(details->'warnings'->>0) FROM source_sync_runs WHERE status='partial' ORDER BY started_at LIMIT 1`); got != "page 3 failed|page 3 failed" {
		t.Errorf("partial run row = %s", got)
	}
	if got := queryOne[string](t, pool, `SELECT error FROM source_sync_runs WHERE status='failed' ORDER BY started_at LIMIT 1`); got != "upstream said no" {
		t.Errorf("failed run error = %q", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM source_sync_runs WHERE error LIKE '%panicked: boom%'`); n != 1 {
		t.Error("panic not recorded")
	}
	if got := queryOne[string](t, pool, `SELECT last_error||'|'||(last_success_at = last_sync_at)::text FROM external_sources WHERE id='src'`); got != "|true" {
		t.Errorf("source row after recovery = %s", got)
	}
}

func TestScheduleByIntervalWithJitter(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	c := fake("src", true)
	off := fake("off", false)
	r := testRunner(t, pool, clock, nil, c, off)
	ctx := context.Background()

	run := func() int {
		t.Helper()
		_, err := r.RunDue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return int(c.calls.Load())
	}
	if n := run(); n != 1 {
		t.Fatalf("a source that never ran is due at once, calls = %d", n)
	}
	clock.Advance(59 * time.Minute)
	if n := run(); n != 1 {
		t.Fatalf("ran before the interval, calls = %d", n)
	}
	// Interval 1 h, jitter at most 10 percent: due between 60 and 66 minutes after the last sync.
	clock.Advance(7*time.Minute + time.Second)
	if n := run(); n != 2 {
		t.Fatalf("not run after interval plus jitter, calls = %d", n)
	}
	if off.calls.Load() != 0 {
		t.Error("disabled source ran")
	}
	st, err := r.Status(ctx)
	if err != nil || len(st) != 2 {
		t.Fatalf("status: %v %v", st, err)
	}
	for _, s := range st {
		switch s.ID {
		case "src":
			gap := s.NextDueAt.Sub(*s.LastSyncAt)
			if !s.Enabled || s.Health != "ok" || s.LastRun == nil || s.LastRun.Status != "success" || gap < time.Hour || gap > 66*time.Minute {
				t.Errorf("status src = %+v (gap %v)", s, gap)
			}
		case "off":
			if s.Enabled || s.Health != "disabled" || s.NextDueAt != nil || s.LastRun != nil {
				t.Errorf("status off = %+v", s)
			}
		}
	}
	// Switching a source off shows up as disabled on the next pass, switching it on again as unknown.
	mustExec(t, pool, `UPDATE external_sources SET enabled=false WHERE id='src'`)
	run()
	if h := health(t, pool, "src"); h != "disabled" {
		t.Errorf("health after disabling = %s", h)
	}
	mustExec(t, pool, `UPDATE external_sources SET enabled=true WHERE id='off'`)
	mustExec(t, pool, `UPDATE external_sources SET last_sync_at = $1 WHERE id='off'`, clock.Now())
	run()
	if h := health(t, pool, "off"); h != "unknown" {
		t.Errorf("health after enabling = %s", h)
	}
}

func TestSingleFlightPerSource(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	entered := make(chan struct{})
	release := make(chan struct{})
	c := fake("src", true)
	c.sync = func(ctx context.Context, sc *SyncContext) (SyncStats, error) {
		entered <- struct{}{}
		<-release
		return SyncStats{Seen: 1}, nil
	}
	r1 := testRunner(t, pool, clock, nil, c)
	// A second server process: its own runner on the same database.
	c2 := fake("src", true)
	r2 := testRunner(t, pool, clock, nil, c2)
	ctx := context.Background()

	done := make(chan error, 1)
	go func() { _, err := r1.SyncNow(ctx, "src"); done <- err }()
	<-entered

	if _, err := r1.SyncNow(ctx, "src"); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("same process: %v", err)
	}
	if _, err := r2.SyncNow(ctx, "src"); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("other process (advisory lock): %v", err)
	}
	if started, _ := r2.RunDue(ctx); len(started) != 1 || c2.calls.Load() != 0 {
		t.Errorf("scheduled run in the other process must be skipped: started=%v calls=%d", started, c2.calls.Load())
	}
	st, _ := r1.Status(ctx)
	if len(st) != 1 || !st[0].Running {
		t.Errorf("status while running = %+v", st)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM source_sync_runs WHERE status='running'`); n != 1 {
		t.Errorf("%d running rows, want 1", n)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM source_sync_runs`); n != 1 {
		t.Errorf("%d run rows, want 1", n)
	}
	// The lock is free again.
	if _, err := r2.SyncNow(ctx, "src"); err != nil {
		t.Errorf("after release: %v", err)
	}
}

func TestStaleRunningRowIsClosed(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	r := testRunner(t, pool, clock, nil, fake("src", true))
	mustExec(t, pool, `INSERT INTO source_sync_runs (id, source_id, started_at, status) VALUES ('018f0000-0000-7000-8000-000000000001','src',$1,'running')`, clock.Now().Add(-time.Hour))
	if _, err := r.SyncNow(context.Background(), "src"); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT status||'|'||error FROM source_sync_runs WHERE id='018f0000-0000-7000-8000-000000000001'`); got != "failed|interrupted" {
		t.Errorf("stale row = %s", got)
	}
}

func TestRequiredSecretAndSyncContext(t *testing.T) {
	pool := testdb.Postgres(t)
	clock := newClock()
	env := map[string]string{}
	c := fake("keyed", false)
	c.info.SecretEnv, c.info.RequiresSecret = []string{"NETPULSE_FAKE_TOKEN"}, true
	c.info.MinRequestInterval = 2 * time.Second
	var seen struct {
		secret string
		limit  int
		ua     string
	}
	c.sync = func(ctx context.Context, sc *SyncContext) (SyncStats, error) {
		cfg := struct {
			Limit int `json:"limit"`
		}{Limit: 5}
		if err := sc.DecodeConfig(&cfg); err != nil {
			return SyncStats{}, err
		}
		seen.secret, seen.limit, seen.ua = sc.Secret("NETPULSE_FAKE_TOKEN"), cfg.Limit, sc.HTTP.o.UserAgent
		if sc.Store == nil || sc.State == nil || sc.SourceID != "keyed" || sc.HTTP.o.MinInterval != 2*time.Second {
			return SyncStats{}, errors.New("incomplete sync context")
		}
		return SyncStats{}, sc.State.Set(ctx, "ran", true)
	}
	r := testRunner(t, pool, clock, env, c)
	ctx := context.Background()
	mustExec(t, pool, `UPDATE external_sources SET enabled = true, config = '{"limit": 9}' WHERE id='keyed'`)

	// Without the secret the source is not configured: no run, no failure.
	res, err := r.SyncNow(ctx, "keyed")
	if !errors.Is(err, ErrMissingSecret) || !strings.Contains(err.Error(), "NETPULSE_FAKE_TOKEN") || res.Status != "" {
		t.Fatalf("missing secret: %+v, %v", res, err)
	}
	if started, err := r.RunDue(ctx); err != nil || len(started) != 0 {
		t.Fatalf("scheduled without its secret: %v %v", started, err)
	}
	if got := queryOne[string](t, pool, `SELECT health||'|'||last_error||'|'||(SELECT count(*) FROM source_sync_runs WHERE source_id='keyed') FROM external_sources WHERE id='keyed'`); got != "unknown|not configured: NETPULSE_FAKE_TOKEN is not set|0" {
		t.Errorf("not configured row: %s", got)
	}
	st, _ := r.Status(ctx)
	if len(st[0].MissingSecrets) != 1 || st[0].MissingSecrets[0] != "NETPULSE_FAKE_TOKEN" || !st[0].NotConfigured || st[0].NextDueAt != nil {
		t.Errorf("status = %+v", st[0])
	}
	if h := judgeSources(st); h.State != "ok" || !strings.Contains(h.Detail, "not configured") || !strings.Contains(h.Detail, "keyed") {
		t.Errorf("health %+v", h)
	}
	env["NETPULSE_FAKE_TOKEN"] = "tok-123"
	if _, err := r.SyncNow(ctx, "keyed"); err != nil {
		t.Fatal(err)
	}
	if seen.secret != "tok-123" || seen.limit != 9 || seen.ua != "NetPulse-discovery/1.0 (+https://netpulse.example)" {
		t.Errorf("sync context = %+v", seen)
	}
	// The secret is nowhere in the database.
	if n := queryOne[int](t, pool, `SELECT (SELECT count(*) FROM external_sources WHERE config::text LIKE '%tok-123%' OR last_error LIKE '%tok-123%')
		+ (SELECT count(*) FROM source_sync_runs WHERE error LIKE '%tok-123%' OR details::text LIKE '%tok-123%')
		+ (SELECT count(*) FROM system_settings WHERE value::text LIKE '%tok-123%')`); n != 0 {
		t.Error("secret found in the database")
	}
	st, _ = r.Status(ctx)
	if len(st[0].MissingSecrets) != 0 || st[0].NotConfigured || st[0].LastError != "" {
		t.Errorf("status = %+v", st[0])
	}
}
