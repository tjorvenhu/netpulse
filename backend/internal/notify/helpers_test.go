package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 3, 12, 10, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func (c *fakeClock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

func testSealer(t testing.TB) Sealer {
	t.Helper()
	s, err := NewAESGCMSealer(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newEngine builds an engine that may reach the local test servers. Tests of
// the address guard switch that off again.
func newEngine(t testing.TB, pool *pgxpool.Pool, clock Clock, mod func(*Options)) *Engine {
	t.Helper()
	o := Options{
		BrandName: "NetPulse", SiteURL: "https://netpulse.example", ManageURL: "https://netpulse.example/portal/notifications",
		AllowHTTP: true, AllowPrivateAddresses: true,
		DiscordHosts: []string{"127.0.0.1"}, SlackHosts: []string{"127.0.0.1"}, MatrixHomeservers: []string{"127.0.0.1"},
		SendTimeout: 5 * time.Second,
	}
	if mod != nil {
		mod(&o)
	}
	e, err := New(Deps{Pool: pool, Logger: quietLogger(), Clock: clock, Sealer: testSealer(t)}, o)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func round(t testing.TB, e *Engine) RoundStats {
	t.Helper()
	st, err := e.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("round: %v", err)
	}
	return st
}

// receiver is a webhook endpoint that records what it gets.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []recorded
	status int
	header http.Header
	got    chan struct{}
}

type recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

func newReceiver(t testing.TB) *receiver {
	r := &receiver{status: http.StatusNoContent, got: make(chan struct{}, 100)}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, recorded{Method: req.Method, Path: req.URL.Path, Header: req.Header.Clone(), Body: body})
		status, hdr := r.status, r.header
		r.mu.Unlock()
		for k, v := range hdr {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		select {
		case r.got <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int, header http.Header) {
	r.mu.Lock()
	r.status, r.header = status, header
	r.mu.Unlock()
}

func (r *receiver) requests() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recorded(nil), r.reqs...)
}

func (r *receiver) count() int { return len(r.requests()) }

// last decodes the body of the most recent request.
func (r *receiver) last(t testing.TB) map[string]any {
	t.Helper()
	reqs := r.requests()
	if len(reqs) == 0 {
		t.Fatal("no request received")
	}
	var m map[string]any
	if err := json.Unmarshal(reqs[len(reqs)-1].Body, &m); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	return m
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

func newID(t testing.TB) uuid.UUID {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addUser(t testing.TB, pool *pgxpool.Pool, email, locale string) uuid.UUID {
	t.Helper()
	id := newID(t)
	mustExec(t, pool, `INSERT INTO users (id, email, locale, role) VALUES ($1, $2, $3, 'contributor')`, id, email, locale)
	return id
}

// addNode inserts a node with everything that must stay internal filled in.
func addNode(t testing.TB, pool *pgxpool.Pool, name, displayName string, owner *uuid.UUID, ownership string) uuid.UUID {
	t.Helper()
	id := newID(t)
	mustExec(t, pool, `INSERT INTO nodes (id, name, display_name, public_id, ownership, owner_user_id, country, city, asn, as_name, ipv4, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'DE', 'Frankfurt', 3320, 'DTAG', '203.0.113.7', 'online')`,
		id, name, displayName, "n-"+strings.ToLower(strings.ReplaceAll(name, "-", "")), ownership, owner)
	return id
}

func nodeStatus(t testing.TB, pool *pgxpool.Pool, clock Clock, node uuid.UUID, from, to, reason string) uuid.UUID {
	t.Helper()
	id := newID(t)
	details, _ := json.Marshal(map[string]string{"from": from, "to": to, "reason": reason})
	mustExec(t, pool, `INSERT INTO node_events (id, node_id, at, kind, severity, message, details) VALUES ($1, $2, $3, 'status_change', 'warning', '', $4::jsonb)`,
		id, node, clock.Now(), string(details))
	return id
}

type incidentRow struct {
	Title, Category, Status, Severity, Visibility string
	Countries, Providers                          []string
	ASNs                                          []int64
}

var incidentSeq int

func addIncident(t testing.TB, pool *pgxpool.Pool, clock Clock, in incidentRow) uuid.UUID {
	t.Helper()
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	def(&in.Title, "Packet loss towards example CDN")
	def(&in.Category, "cdn_degradation")
	def(&in.Status, "investigating")
	def(&in.Severity, "moderate")
	def(&in.Visibility, "public")
	if in.Countries == nil {
		in.Countries = []string{"DE", "NL"}
	}
	if in.ASNs == nil {
		in.ASNs = []int64{3320}
	}
	if in.Providers == nil {
		in.Providers = []string{"example-cdn"}
	}
	incidentSeq++
	id := newID(t)
	now := clock.Now()
	mustExec(t, pool, `INSERT INTO incidents (id, public_id, title, summary, category, status, severity, impact, visibility,
			started_at, detected_at, updated_at, affected_countries, affected_asns, affected_providers, nodes_affected, nodes_observing, asns_affected)
		VALUES ($1, $2, $3, 'Loss above baseline from several networks.', $4, $5, $6, 'degraded', $7, $8, $8, $8, $9, $10, $11, 12, 40, 5)`,
		id, fmt.Sprintf("NP-2026-%06d", incidentSeq), in.Title, in.Category, in.Status, in.Severity, in.Visibility,
		now, in.Countries, in.ASNs, in.Providers)
	return id
}

// setIncident changes one column the way the incident engine would: the
// column, updated_at and a timeline row.
func setIncident(t testing.TB, pool *pgxpool.Pool, clock Clock, id uuid.UUID, column, value string) {
	t.Helper()
	if column != "status" && column != "severity" {
		t.Fatalf("setIncident: column %s", column)
	}
	now := clock.Now()
	old := queryOne[string](t, pool, `SELECT `+column+` FROM incidents WHERE id = $1`, id)
	mustExec(t, pool, `UPDATE incidents SET `+column+` = $2, updated_at = $3,
		resolved_at = CASE WHEN $2 = 'resolved' THEN $3 ELSE resolved_at END WHERE id = $1`, id, value, now)
	mustExec(t, pool, `INSERT INTO incident_events (id, incident_id, at, kind, from_value, to_value) VALUES ($1, $2, $3, $4, $5, $6)`,
		newID(t), id, now, column+"_change", old, value)
}

// addChannel creates a channel through the engine and marks it verified, so
// tests of the pipeline do not have to walk through the verification first.
func addChannel(t testing.TB, e *Engine, owner *uuid.UUID, kind string, cfg ChannelConfig) uuid.UUID {
	t.Helper()
	if kind == KindWebhook && cfg.Secret == "" {
		cfg.Secret = "0123456789abcdef0123456789abcdef"
	}
	info, err := e.CreateChannel(context.Background(), ChannelInput{OwnerUserID: owner, Name: kind + " test", Kind: kind, Config: cfg})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	mustExec(t, e.pool, `UPDATE notification_channels SET verified_at = $2 WHERE id = $1`, info.ID, e.now())
	return info.ID
}

func addRule(t testing.TB, e *Engine, owner *uuid.UUID, channel uuid.UUID, filter string, cooldownSec int, digest string) uuid.UUID {
	t.Helper()
	id := newID(t)
	if filter == "" {
		filter = "{}"
	}
	if digest == "" {
		digest = DigestImmediate
	}
	mustExec(t, e.pool, `INSERT INTO notification_rules (id, owner_user_id, channel_id, name, filter, cooldown_sec, digest, created_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8)`, id, owner, channel, "Rule "+id.String()[24:], filter, cooldownSec, digest, e.now())
	return id
}

// deliveries lists "event_type:status" of a channel in the order of creation.
func deliveries(t testing.TB, pool *pgxpool.Pool, channel uuid.UUID) string {
	t.Helper()
	return queryOne[string](t, pool, `SELECT coalesce(string_agg(event_type || ':' || status, ' ' ORDER BY created_at, id), '')
		FROM notification_deliveries WHERE channel_id = $1`, channel)
}
