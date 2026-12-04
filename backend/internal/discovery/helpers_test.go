package discovery

// Fixtures under testdata/ are single real responses, captured once on
// 2026-12-03 with an identifying User-Agent and then trimmed (fewer records,
// PeeringDB contact fields removed). Exceptions are named in the test that
// uses them: cloud/hetzner-locations.json is built from the example values of
// the official OpenAPI description, because the API needs a token.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return b
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// sleepRecorder replaces real waiting. It advances the clock, if there is one.
type sleepRecorder struct {
	mu    sync.Mutex
	calls []time.Duration
	clock *fakeClock
}

func (s *sleepRecorder) Sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.calls = append(s.calls, d)
	s.mu.Unlock()
	if s.clock != nil {
		s.clock.Advance(d)
	}
	return ctx.Err()
}

func (s *sleepRecorder) Calls() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.calls...)
}

var localPolicy = safedial.Policy{AllowHTTP: true, AllowPrivate: true}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testFetcher(t testing.TB, o FetchOptions) (*Fetcher, *sleepRecorder) {
	t.Helper()
	rec := &sleepRecorder{}
	if o.CacheDir == "" {
		o.CacheDir = t.TempDir()
	}
	o.Policy = localPolicy
	o.Sleep = rec.Sleep
	if o.UserAgent == "" {
		o.UserAgent = UserAgent("NetPulse", "https://netpulse.example")
	}
	return NewFetcher(o), rec
}

// syncContext builds what the runner would hand to a connector.
func syncContext(t testing.TB, pool *pgxpool.Pool, c Connector, config any, env map[string]string) (*SyncContext, *sleepRecorder) {
	t.Helper()
	clock := newClock()
	f, rec := testFetcher(t, FetchOptions{MinInterval: c.Describe().MinRequestInterval, Now: clock.Now})
	rec.clock = clock
	var raw json.RawMessage
	if config != nil {
		b, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	sc := &SyncContext{SourceID: c.ID(), HTTP: f, Config: raw, Log: quietLogger(), Now: clock.Now,
		Secret: func(name string) string { return env[name] }}
	if pool != nil {
		info := c.Describe()
		if _, err := pool.Exec(context.Background(), `INSERT INTO external_sources (id, name, license, commercial_use)
			VALUES ($1,$2,$3,$4) ON CONFLICT (id) DO NOTHING`, c.ID(), info.Name, info.License, info.CommercialUse); err != nil {
			t.Fatalf("source row: %v", err)
		}
		sc.Store = NewStore(pool, clock.Now)
		sc.State = NewState(pool, c.ID())
	}
	return sc, rec
}

func mustExec(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %s: %v", sql, err)
	}
}

func queryOne[T any](t testing.TB, pool *pgxpool.Pool, sql string, args ...any) T {
	t.Helper()
	var v T
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("query %s: %v", sql, err)
	}
	return v
}
