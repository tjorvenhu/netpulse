package community

// Test harness for the integration tests: a throwaway database, a service
// with fake seams, and helpers to build operators and nodes.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type auditCall struct {
	Action, EntityType, EntityID, Actor string
	Details                             map[string]any
}

type publishedEvent struct {
	Subject string
	Event   any
}

type world struct {
	t     testing.TB
	pool  *pgxpool.Pool
	svc   *Service
	mux   *http.ServeMux
	clock *fakeClock

	mu        sync.Mutex
	audits    []auditCall
	published []publishedEvent
	emails    map[string]string
	seq       int
}

const (
	hdrUser  = "X-Test-User"
	hdrPerms = "X-Test-Perms"
)

func (w *world) Publish(_ context.Context, subject string, v any) error {
	w.mu.Lock()
	w.published = append(w.published, publishedEvent{subject, v})
	w.mu.Unlock()
	return nil
}

// newWorld builds a service on a fresh database. The clock starts at the
// current hour, so that rows written to ClickHouse are inside its retention.
func newWorld(t testing.TB, mods ...func(*Deps)) *world {
	t.Helper()
	w := &world{t: t, pool: testdb.Postgres(t), emails: map[string]string{},
		clock: &fakeClock{t: time.Now().UTC().Truncate(time.Hour)}}
	deps := Deps{
		Pool: w.pool, Now: w.clock.Now,
		Options: Options{BrandName: "Example Net", PublicURL: "https://example.test", PublicCacheTTL: -1},
		CurrentUser: func(r *http.Request) (User, bool) {
			id := r.Header.Get(hdrUser)
			if id == "" {
				return User{}, false
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			return User{ID: id, Email: w.emails[id], Role: "contributor", Locale: "en"}, true
		},
		// The real check lives in another package. This one reads the
		// permissions of the caller from a header.
		RequirePermission: func(permission string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if r.Header.Get(hdrUser) == "" {
					writeProblem(rw, http.StatusUnauthorized, "unauthenticated", "Sign in to use this route.")
					return
				}
				for _, p := range strings.Split(r.Header.Get(hdrPerms), ",") {
					if p == permission {
						next.ServeHTTP(rw, r)
						return
					}
				}
				writeProblem(rw, http.StatusForbidden, "forbidden", "The permission "+permission+" is missing.")
			})
		},
		Audit: func(_ context.Context, r *http.Request, action, entityType, entityID string, details map[string]any) {
			w.mu.Lock()
			w.audits = append(w.audits, auditCall{action, entityType, entityID, r.Header.Get(hdrUser), details})
			w.mu.Unlock()
		},
		Events: w,
	}
	for _, m := range mods {
		m(&deps)
	}
	w.svc = New(deps)
	w.mux = http.NewServeMux()
	w.svc.Mount(w.mux)
	return w
}

func (w *world) now() time.Time { return w.clock.Now() }

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatalf("exec %s: %v", strings.Join(strings.Fields(sql), " "), err)
	}
}

// one reads a single value.
func one[T any](w *world, sql string, args ...any) T {
	w.t.Helper()
	var v T
	if err := w.pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		w.t.Fatalf("query %s: %v", strings.Join(strings.Fields(sql), " "), err)
	}
	return v
}

func (w *world) recompute() {
	w.t.Helper()
	if err := w.svc.Recompute(context.Background()); err != nil {
		w.t.Fatalf("recompute: %v", err)
	}
}

func (w *world) auditsFor(action string) []auditCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []auditCall
	for _, a := range w.audits {
		if a.Action == action {
			out = append(out, a)
		}
	}
	return out
}

// user creates an account that is `age` old and returns its id.
func (w *world) user(name string, age time.Duration) string {
	w.t.Helper()
	id := newID()
	email := name + "@operators.example"
	w.exec(`INSERT INTO users (id, email, display_name, created_at) VALUES ($1::uuid, $2, $3, $4)`, id, email, "Real Name "+name, w.now().Add(-age))
	w.mu.Lock()
	w.emails[id] = email
	w.mu.Unlock()
	return id
}

type profileSpec struct {
	Handle, DisplayName, Bio, Website                                string
	Public, Leaderboard, ShowCountries, ShowNetworks, ShowSince, Hid bool
}

// profile writes a profile row directly, without the rules of the API.
func (w *world) profile(userID string, p profileSpec) {
	w.t.Helper()
	w.exec(`INSERT INTO contributor_profiles (user_id, handle, display_name, bio, website, is_public, on_leaderboard, show_countries,
			show_networks, show_since, hidden_by_admin, hidden_reason, created_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, CASE WHEN $11 THEN 'test' ELSE '' END, $12)`,
		userID, p.Handle, p.DisplayName, p.Bio, p.Website, p.Public, p.Leaderboard, p.ShowCountries, p.ShowNetworks, p.ShowSince, p.Hid,
		w.now().Add(-300*24*time.Hour))
	if p.Hid {
		w.exec(`INSERT INTO contributor_accounts (user_id, hidden_by_admin, hidden_reason) VALUES ($1::uuid, true, 'test')
			ON CONFLICT (user_id) DO UPDATE SET hidden_by_admin = true, hidden_reason = 'test'`, userID)
	}
}

type nodeSpec struct {
	Owner                    string // "" for a platform node
	Name, DisplayName        string
	Status, Trust            string // default online, trusted
	TrustScore               float64
	Hidden                   bool
	Role                     string
	Country, Region, City    string
	RegionName               string
	Lat, Lon                 *float64
	NetworkType              string
	ASN                      int64
	ASName                   string
	IPv4, IPv6               string
	HasIPv6                  bool
	CapHash                  string
	Age                      time.Duration // since registration, default 400 days
	NoHeartbeat              bool
	HeartbeatAgo             time.Duration // default one minute
	Since                    time.Duration // seeds validated, contributing and trusted since; 0: left to the recomputation
	UptimeDays               int           // seeds node_uptime_daily for this many days
	UptimeRatio              float64       // default 1
	LateShare, Interruptions int
}

// node inserts a node and returns its id.
func (w *world) node(s nodeSpec) string {
	w.t.Helper()
	w.mu.Lock()
	w.seq++
	seq := w.seq
	w.mu.Unlock()
	id := newID()
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	def(&s.Status, "online")
	def(&s.Trust, "trusted")
	def(&s.Role, "probe")
	def(&s.NetworkType, "DC")
	def(&s.Name, fmt.Sprintf("XX-TST-%s-%04d", s.NetworkType, seq))
	if s.TrustScore == 0 {
		s.TrustScore = 90
	}
	if s.Age == 0 {
		s.Age = 400 * 24 * time.Hour
	}
	if s.HeartbeatAgo == 0 {
		s.HeartbeatAgo = time.Minute
	}
	now := w.now()
	var hb *time.Time
	if !s.NoHeartbeat {
		t := now.Add(-s.HeartbeatAgo)
		hb = &t
	}
	vis, ownership := "aggregate", "community"
	if s.Hidden {
		vis = "hidden"
	}
	if s.Owner == "" {
		ownership = "platform"
	}
	continent := ""
	if c, ok := countryByCode(s.Country); ok {
		continent = c.Continent
	}
	w.exec(`INSERT INTO nodes (id, name, display_name, public_id, status, ownership, owner_user_id, role, trust_level, trust_score,
			public_visibility, country, continent, region_code, region_name, city, latitude, longitude, network_type, asn, as_name,
			ipv4, ipv6, prefix_v4, prefix_v6, has_ipv4, has_ipv6, capabilities_hash, clock_offset_ms, registered_at, approved_at,
			last_heartbeat_at, agent_version)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, NULLIF($7,'')::uuid, $8, $9, $10,
			$11, NULLIF($12,''), NULLIF($13,''), $14, $15, $16, $17, $18, $19, NULLIF($20::bigint,0), $21,
			NULLIF($22,'')::inet, NULLIF($23,'')::inet, network(set_masklen(NULLIF($22,'')::inet, 24)), network(set_masklen(NULLIF($23,'')::inet, 48)),
			$22 <> '', $24, $25, 0, $26, $26, $27, '1.0.0')`,
		id, s.Name, s.DisplayName, "pub-"+strings.ReplaceAll(id, "-", "")[:20], s.Status, ownership, s.Owner, s.Role, s.Trust, s.TrustScore,
		vis, s.Country, continent, s.Region, s.RegionName, s.City, s.Lat, s.Lon, s.NetworkType, s.ASN, s.ASName,
		s.IPv4, s.IPv6, s.HasIPv6, s.CapHash, now.Add(-s.Age), hb)
	if s.Since > 0 {
		since := now.Add(-s.Since)
		w.exec(`INSERT INTO node_contributions (node_id, owner_user_id, validated_at, contributing_since, last_counted_at, trusted_since)
			VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $3, $4, $3)`, id, s.Owner, since, now)
	}
	if s.UptimeDays > 0 {
		ratio := s.UptimeRatio
		if ratio == 0 {
			ratio = 1
		}
		w.exec(`INSERT INTO node_uptime_daily (node_id, day, slots_expected, slots_up, heartbeats, heartbeats_late, interruptions)
			SELECT $1::uuid, d::date, 288, $3, 1440, $5, 0
			FROM generate_series($2::date - ($4::int - 1), $2::date, interval '1 day') d`,
			id, dayOf(now), int(ratio*288+0.5), s.UptimeDays, s.LateShare)
		if s.Interruptions > 0 {
			w.exec(`UPDATE node_uptime_daily SET interruptions = $2 WHERE node_id = $1::uuid AND day = $3::date`, id, s.Interruptions, dayOf(now))
		}
	}
	return id
}

// claimCode creates a claim code for a node and returns the code.
func (w *world) claimCode(nodeID, code string, expiresIn time.Duration) {
	w.t.Helper()
	w.exec(`INSERT INTO node_claims (id, node_id, code_hash, expires_at, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5)`,
		newID(), nodeID, nodes.HashClaimCode(code), w.now().Add(expiresIn), w.now().Add(-time.Minute))
}

// touch moves the last heartbeat of every node that has one to the present.
func (w *world) touch() {
	w.t.Helper()
	w.exec(`UPDATE nodes SET last_heartbeat_at = $1 WHERE last_heartbeat_at IS NOT NULL AND status NOT IN ('retired','revoked','offline')`, w.now().Add(-time.Minute))
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

type response struct {
	t      testing.TB
	Status int
	Body   []byte
	Header http.Header
	what   string
}

type reqOpt func(*http.Request)

func asUser(id string) reqOpt { return func(r *http.Request) { r.Header.Set(hdrUser, id) } }
func withPerms(p ...string) reqOpt {
	return func(r *http.Request) { r.Header.Set(hdrPerms, strings.Join(p, ",")) }
}
func noCSRF() reqOpt { return func(r *http.Request) { r.Header.Del("X-NP-CSRF") } }
func header(k, v string) reqOpt {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

// call sends a request to the mounted routes. Mutations carry the CSRF header
// unless noCSRF is given.
func (w *world) call(method, path string, body any, opts ...reqOpt) response {
	w.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				w.t.Fatalf("marshal body: %v", err)
			}
			rd = bytes.NewReader(raw)
		}
	}
	r := httptest.NewRequest(method, path, rd)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("X-NP-CSRF", "1")
	}
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, r)
	return response{t: w.t, Status: rec.Code, Body: rec.Body.Bytes(), Header: rec.Header(), what: method + " " + path}
}

// want fails the test unless the status matches, and returns the response.
func (r response) want(status int) response {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("%s: status %d, want %d\n%s", r.what, r.Status, status, r.Body)
	}
	return r
}

// problem checks an RFC 9457 answer with the given status and code.
func (r response) problem(status int, code string) response {
	r.t.Helper()
	r.want(status)
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		r.t.Fatalf("%s: content type %q, want application/problem+json", r.what, ct)
	}
	var p struct {
		Type, Title, Detail, Code string
		Status                    int
	}
	if err := json.Unmarshal(r.Body, &p); err != nil {
		r.t.Fatalf("%s: problem body: %v\n%s", r.what, err, r.Body)
	}
	if p.Code != code || p.Status != status || p.Type == "" || p.Title == "" {
		r.t.Fatalf("%s: problem %+v, want code %s and status %d", r.what, p, code, status)
	}
	return r
}

// data returns the "data" member of the envelope and checks the envelope.
func (r response) data() any {
	r.t.Helper()
	var env struct {
		Data any `json:"data"`
		Meta struct {
			GeneratedAt *time.Time `json:"generated_at"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil {
		r.t.Fatalf("%s: body is not JSON: %v\n%s", r.what, err, r.Body)
	}
	if env.Meta.GeneratedAt == nil {
		r.t.Fatalf("%s: envelope without meta.generated_at\n%s", r.what, r.Body)
	}
	return env.Data
}

func (r response) obj() map[string]any {
	r.t.Helper()
	m, ok := r.data().(map[string]any)
	if !ok {
		r.t.Fatalf("%s: data is not an object\n%s", r.what, r.Body)
	}
	return m
}

func (r response) list() []any {
	r.t.Helper()
	l, ok := r.data().([]any)
	if !ok {
		r.t.Fatalf("%s: data is not a list\n%s", r.what, r.Body)
	}
	return l
}

// into decodes the "data" member into v.
func (r response) into(v any) {
	r.t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil {
		r.t.Fatalf("%s: body is not JSON: %v", r.what, err)
	}
	if err := json.Unmarshal(env.Data, v); err != nil {
		r.t.Fatalf("%s: data does not fit: %v\n%s", r.what, err, env.Data)
	}
}

// at walks a decoded JSON value along a dotted path ("totals.nodes_total",
// "nodes.0.id"). A missing member fails the test: a field that should be null
// must still be present.
func at(t testing.TB, v any, path string) any {
	t.Helper()
	cur := v
	for _, p := range strings.Split(path, ".") {
		switch c := cur.(type) {
		case map[string]any:
			next, ok := c[p]
			if !ok {
				t.Fatalf("path %s: member %q is missing in %v", path, p, keysOf(c))
			}
			cur = next
		case []any:
			var i int
			if _, err := fmt.Sscanf(p, "%d", &i); err != nil || i < 0 || i >= len(c) {
				t.Fatalf("path %s: index %q out of range (%d elements)", path, p, len(c))
			}
			cur = c[i]
		default:
			t.Fatalf("path %s: cannot descend into %T at %q", path, cur, p)
		}
	}
	return cur
}

func num(t testing.TB, v any, path string) float64 {
	t.Helper()
	f, ok := at(t, v, path).(float64)
	if !ok {
		t.Fatalf("path %s: %v is not a number", path, at(t, v, path))
	}
	return f
}

func str(t testing.TB, v any, path string) string {
	t.Helper()
	s, ok := at(t, v, path).(string)
	if !ok {
		t.Fatalf("path %s: %v is not a string", path, at(t, v, path))
	}
	return s
}
