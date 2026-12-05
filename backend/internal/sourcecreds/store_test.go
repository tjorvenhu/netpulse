package sourcecreds_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/discovery"
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *sourcecreds.Store
	env   map[string]string
	mu    sync.Mutex
}

func newFixture(t *testing.T, key []byte) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: testdb.Postgres(t), env: map[string]string{}}
	box, err := sourcecreds.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	f.store = sourcecreds.New(sourcecreds.Deps{Pool: f.pool, Box: box, Getenv: f.getenv, Logger: quiet})
	return f
}

func (f *fixture) getenv(k string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.env[k]
}

func (f *fixture) setEnv(k, v string) {
	f.mu.Lock()
	f.env[k] = v
	f.mu.Unlock()
}

func (f *fixture) set(slot sourcecreds.Slot, v string) {
	f.t.Helper()
	v, err := slot.Normalize(v)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) error {
		_, err := f.store.Set(context.Background(), tx, slot, v, nil)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) clear(slot sourcecreds.Slot) bool {
	f.t.Helper()
	var removed bool
	if err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) (err error) {
		removed, err = f.store.Clear(context.Background(), tx, slot)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return removed
}

func (f *fixture) lookup(slot sourcecreds.Slot) (string, sourcecreds.Origin) {
	f.t.Helper()
	v, origin, err := f.store.Lookup(context.Background(), slot)
	if err != nil {
		f.t.Fatal(err)
	}
	return v, origin
}

func mustSlot(t *testing.T, source, key string) sourcecreds.Slot {
	t.Helper()
	s, ok := sourcecreds.Find(source, key)
	if !ok {
		t.Fatalf("no slot %s/%s", source, key)
	}
	return s
}

const token = "cf-radar-token-0123456789-ABCDEF"

// The value is sealed at rest, bound to its slot, and only the right key
// opens it.
func TestEncryptionAtRest(t *testing.T) {
	key := bytes.Repeat([]byte{3}, 32)
	f := newFixture(t, key)
	radar := mustSlot(t, "cloudflare_radar", "api_token")
	hetzner := mustSlot(t, "cloud_regions", "hetzner_api_token")
	f.set(radar, token)

	var sealed []byte
	if err := f.pool.QueryRow(context.Background(), `SELECT value_enc FROM source_credentials WHERE id = $1`, radar.ID()).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(token)) || bytes.Contains(sealed, []byte("0123456789")) {
		t.Fatal("the stored value contains the plaintext")
	}
	box, _ := sourcecreds.NewBox(key)
	if p, err := box.Open(sealed, []byte(radar.ID())); err != nil || string(p) != token {
		t.Fatalf("round trip: %q %v", p, err)
	}
	if _, err := box.Open(sealed, []byte(hetzner.ID())); err == nil {
		t.Fatal("the value opens for another slot")
	}
	other, _ := sourcecreds.NewBox(bytes.Repeat([]byte{4}, 32))
	if _, err := other.Open(sealed, []byte(radar.ID())); err == nil {
		t.Fatal("another key opens the value")
	}

	// Moved to another slot by hand, it is unreadable, and the environment applies.
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO source_credentials (id, source_id, key, value_enc) VALUES ($1, $2, $3, $4)`,
		hetzner.ID(), hetzner.SourceID, hetzner.Key, sealed); err != nil {
		t.Fatal(err)
	}
	f.setEnv(hetzner.Env, "hetzner-env-token-0000")
	v, origin, err := f.store.Lookup(context.Background(), hetzner)
	if !errors.Is(err, sourcecreds.ErrUnreadable) || v != "hetzner-env-token-0000" || origin != sourcecreds.OriginEnvironment {
		t.Fatalf("moved value: %q %s %v", v, origin, err)
	}
	if got := f.store.Getenv(hetzner.Env); got != "hetzner-env-token-0000" {
		t.Fatalf("Getenv with an unreadable value = %q", got)
	}
	st, err := f.store.State(context.Background(), f.pool, hetzner)
	if err != nil || !st.Unreadable || st.Origin != sourcecreds.OriginStored || st.Hint != "" {
		t.Fatalf("state of an unreadable value: %+v %v", st, err)
	}

	// A store without a key cannot write.
	plain := sourcecreds.New(sourcecreds.Deps{Pool: f.pool, Getenv: f.getenv})
	err = pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) error {
		_, err := plain.Set(context.Background(), tx, radar, token, nil)
		return err
	})
	if !errors.Is(err, sourcecreds.ErrNoKey) {
		t.Fatalf("Set without a key: %v", err)
	}
}

// Stored wins over the environment, the environment is the fallback, and
// clearing the stored value brings the environment back.
func TestPrecedence(t *testing.T) {
	f := newFixture(t, bytes.Repeat([]byte{3}, 32))
	pdb := mustSlot(t, "peeringdb", "api_key")
	ctx := context.Background()

	if v, origin := f.lookup(pdb); v != "" || origin != sourcecreds.OriginUnset {
		t.Fatalf("nothing set: %q %s", v, origin)
	}
	f.setEnv(pdb.Env, " env-peeringdb-key-1234\n")
	if v, origin := f.lookup(pdb); v != "env-peeringdb-key-1234" || origin != sourcecreds.OriginEnvironment {
		t.Fatalf("environment only: %q %s", v, origin)
	}
	f.set(pdb, "gui-peeringdb-key-5678")
	if v, origin := f.lookup(pdb); v != "gui-peeringdb-key-5678" || origin != sourcecreds.OriginStored {
		t.Fatalf("stored and environment: %q %s", v, origin)
	}
	if got := f.store.Getenv(pdb.Env); got != "gui-peeringdb-key-5678" {
		t.Fatalf("Getenv = %q", got)
	}
	f.set(pdb, "gui-peeringdb-key-9999")
	if v, _ := f.lookup(pdb); v != "gui-peeringdb-key-9999" {
		t.Fatalf("replaced: %q", v)
	}
	if !f.clear(pdb) {
		t.Fatal("clear removed nothing")
	}
	if f.clear(pdb) {
		t.Fatal("a second clear removed something")
	}
	if v, origin := f.lookup(pdb); v != "env-peeringdb-key-1234" || origin != sourcecreds.OriginEnvironment {
		t.Fatalf("after clear: %q %s", v, origin)
	}

	// Names without a slot go to the environment untouched.
	f.setEnv("NETPULSE_OTHER", "x")
	if got := f.store.Getenv("NETPULSE_OTHER"); got != "x" {
		t.Fatalf("Getenv of another variable = %q", got)
	}

	// The state shows origin and hint, never the secret.
	f.set(pdb, "gui-peeringdb-key-ABCD")
	states, err := f.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != len(sourcecreds.Slots()) {
		t.Fatalf("%d states", len(states))
	}
	for _, st := range states {
		if st.Slot.ID() != pdb.ID() {
			continue
		}
		if st.Origin != sourcecreds.OriginStored || st.Hint != "…ABCD" || st.Value != "" || st.UpdatedAt == nil {
			t.Fatalf("state %+v", st)
		}
	}

	// The collector list: environment, then stored ("off" switches it off), then environment again.
	rv := mustSlot(t, "routeviews", "collectors")
	f.setEnv(rv.Env, "route-views2")
	if cols, err := f.store.RouteViewsCollectors(ctx); err != nil || !slices.Equal(cols, []string{"route-views2"}) {
		t.Fatalf("collectors from the environment: %v %v", cols, err)
	}
	f.set(rv, "off")
	if cols, err := f.store.RouteViewsCollectors(ctx); err != nil || len(cols) != 0 {
		t.Fatalf("collectors switched off: %v %v", cols, err)
	}
	f.set(rv, "route-views.linx route-views3")
	if cols, err := f.store.RouteViewsCollectors(ctx); err != nil || !slices.Equal(cols, []string{"route-views.linx", "route-views3"}) {
		t.Fatalf("stored collectors: %v %v", cols, err)
	}
	st, err := f.store.State(ctx, f.pool, rv)
	if err != nil || st.Value != "route-views.linx,route-views3" || st.Hint != "" {
		t.Fatalf("collector state %+v %v", st, err)
	}
	f.clear(rv)
	if cols, _ := f.store.RouteViewsCollectors(ctx); !slices.Equal(cols, []string{"route-views2"}) {
		t.Fatalf("collectors after clear: %v", cols)
	}
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type tokenConnector struct {
	mu   sync.Mutex
	seen []string
}

func (c *tokenConnector) ID() string { return "cloudflare_radar" }
func (c *tokenConnector) Describe() discovery.SourceInfo {
	return discovery.SourceInfo{Name: "Radar (test)", Kind: "outage", URL: "https://example.org", License: "CC BY-NC 4.0",
		CommercialUse: discovery.CommercialForbidden, DefaultInterval: time.Hour, Implemented: true,
		SecretEnv: []string{discovery.RadarTokenEnv}, RequiresSecret: true}
}
func (c *tokenConnector) Sync(_ context.Context, sc *discovery.SyncContext) (discovery.SyncStats, error) {
	c.mu.Lock()
	c.seen = append(c.seen, sc.Secret(discovery.RadarTokenEnv))
	c.mu.Unlock()
	return discovery.SyncStats{}, nil
}

func (c *tokenConnector) tokens() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.seen...)
}

// The discovery runner reads through the store at every run: a token set,
// replaced or removed in the operations center applies to the next run of
// the same runner, without a restart.
func TestRunnerPicksUpNewValues(t *testing.T) {
	f := newFixture(t, bytes.Repeat([]byte{3}, 32))
	ctx := context.Background()
	c := &clock{now: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	conn := &tokenConnector{}
	r, err := discovery.NewRunner(discovery.Deps{Pool: f.pool, Logger: quiet, Clock: c},
		discovery.Options{CacheDir: t.TempDir(), Getenv: f.store.Getenv, Sleep: func(context.Context, time.Duration) error { return nil }}, conn)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.EnsureSources(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE external_sources SET enabled = true WHERE id = 'cloudflare_radar'`); err != nil {
		t.Fatal(err)
	}

	if started, err := r.RunDue(ctx); err != nil || len(started) != 0 {
		t.Fatalf("without a token: started %v, %v", started, err)
	}
	var lastError string
	f.pool.QueryRow(ctx, `SELECT last_error FROM external_sources WHERE id = 'cloudflare_radar'`).Scan(&lastError)
	if !strings.HasPrefix(lastError, "not configured: ") {
		t.Fatalf("last_error %q", lastError)
	}

	radar := mustSlot(t, "cloudflare_radar", "api_token")
	f.set(radar, token)
	if started, err := r.RunDue(ctx); err != nil || len(started) != 1 {
		t.Fatalf("after setting the token: started %v, %v", started, err)
	}
	f.set(radar, token+"-new")
	if _, err := r.SyncNow(ctx, "cloudflare_radar"); err != nil {
		t.Fatal(err)
	}
	f.setEnv(radar.Env, "env-radar-token-000000")
	f.clear(radar)
	c.advance(3 * time.Hour)
	if started, err := r.RunDue(ctx); err != nil || len(started) != 1 {
		t.Fatalf("after clearing: started %v, %v", started, err)
	}
	want := []string{token, token + "-new", "env-radar-token-000000"}
	if got := conn.tokens(); !slices.Equal(got, want) {
		t.Fatalf("tokens seen by the connector: %v, want %v", got, want)
	}
	status, err := r.Status(ctx)
	if err != nil || len(status) != 1 || status[0].NotConfigured || len(status[0].MissingSecrets) != 0 {
		t.Fatalf("status %+v %v", status, err)
	}
}
