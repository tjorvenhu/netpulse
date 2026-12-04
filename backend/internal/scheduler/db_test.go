package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// fakeClock is a clock the tests can move.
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

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func mustJSON(tb testing.TB, v any) []byte {
	tb.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

// seedWorld writes a synthetic world into a fresh test database.
func seedWorld(tb testing.TB, pool *pgxpool.Pool, in Input) {
	tb.Helper()
	ctx := context.Background()
	batch := &pgx.Batch{}
	for i := range in.Nodes {
		n := &in.Nodes[i]
		changed := in.Now.Add(-48 * time.Hour)
		if !n.InactiveSince.IsZero() {
			changed = n.InactiveSince
		}
		var a, b int
		_, _ = fmt.Sscanf(n.Subnet, "198.%d.%d.0/24", &a, &b)
		ip := fmt.Sprintf("198.%d.%d.%d", a, b, 1+i%200)
		var lat, lon any
		if n.HasLocation {
			lat, lon = n.Lat, n.Lon
		}
		batch.Queue(`
INSERT INTO nodes (id, name, public_id, status, health, paused, status_changed_at, trust_level, trust_score, role,
                   country, continent, latitude, longitude, asn, network_type, ipv4, has_ipv4, has_ipv6,
                   capabilities, local_limits, profile, last_metrics, online_since)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17::inet, $18, $19, $20, $21, $22, $23, $24)`,
			n.ID, n.Name, "pub-"+n.ID[24:], n.Status, n.Health, n.Paused, changed, n.TrustLevel, n.TrustScore, n.Role,
			nullable(n.Country), nullable(n.Continent), lat, lon, n.ASN, n.NetworkType, ip, n.HasIPv4, n.HasIPv6,
			mustJSON(tb, n.Capabilities), mustJSON(tb, n.LocalLimits), n.Profile,
			[]byte(`{"measurements_ok":980,"measurements_fail":20}`), in.Now.Add(-72*time.Hour))
	}
	for i := range in.Targets {
		t := &in.Targets[i]
		var lat, lon any
		if t.HasLocation {
			lat, lon = t.Lat, t.Lon
		}
		config := t.Config
		if config == nil {
			config = map[string]TypeConfig{}
		}
		ports := make([]int32, len(t.Ports))
		for j, p := range t.Ports {
			ports[j] = int32(p)
		}
		tags := t.Tags
		if tags == nil {
			tags = []string{}
		}
		batch.Queue(`
INSERT INTO targets (id, slug, name, category, host, ip_version, country, continent, latitude, longitude, scope, anycast, is_anchor,
                     protocols, ports, measurement_config, priority, max_requests_per_min, max_nodes, min_nodes,
                     status, approval_basis, enabled, validation_status, tags)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, 'public_service', $22, $23, $24)`,
			t.ID, fmt.Sprintf("t-%s", t.ID[24:]), t.Name, t.Category, t.Host, int16(t.IPVersion), nullable(t.Country), nullable(t.Continent), lat, lon,
			t.Scope, t.Anycast, t.IsAnchor, t.Protocols, ports, mustJSON(tb, config), t.Priority, t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes,
			t.Status, t.Enabled, t.ValidationStatus, tags)
	}
	for i := range in.Plans {
		p := &in.Plans[i]
		versions := []int16{4, 6}
		if len(p.IPVersions) > 0 {
			versions = versions[:0]
			for _, v := range p.IPVersions {
				versions = append(versions, int16(v))
			}
		}
		params := p.Params
		if len(params) == 0 {
			params = json.RawMessage(`{}`)
		}
		batch.Queue(`
INSERT INTO measurement_plans (id, name, status, measurement_type, params, interval_sec, timeout_ms, priority, bucket,
                               target_selector, node_selector, nodes_per_target, min_distinct_asns, max_distance_km, ip_versions, built_in)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
			p.ID, p.Name, p.Status, string(p.MeasurementType), []byte(params), p.IntervalSec, max(p.TimeoutMs, 1), p.Priority, p.Bucket,
			mustJSON(tb, p.TargetSelector), mustJSON(tb, p.NodeSelector), p.NodesPerTarget, p.MinDistinctASNs, p.MaxDistanceKm, versions, p.BuiltIn)
	}
	res := pool.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := res.Exec(); err != nil {
			_ = res.Close()
			tb.Fatalf("seed statement %d: %v", i, err)
		}
	}
	if err := res.Close(); err != nil {
		tb.Fatal(err)
	}
}

type dbWorld struct {
	pool  *pgxpool.Pool
	svc   *Service
	clock *fakeClock
	in    Input
}

func newDBWorld(t *testing.T, spec worldSpec) *dbWorld {
	t.Helper()
	pool := testdb.Postgres(t)
	in := makeWorld(t, spec)
	seedWorld(t, pool, in)
	clock := &fakeClock{t: testNow}
	return &dbWorld{pool: pool, clock: clock, in: in, svc: New(Deps{Pool: pool, Now: clock.Now})}
}

func (w *dbWorld) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", strings.TrimSpace(sql), err)
	}
}

func (w *dbWorld) setting(t *testing.T, key string, value any) {
	t.Helper()
	w.exec(t, `INSERT INTO system_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, mustJSON(t, value))
}

func (w *dbWorld) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", strings.TrimSpace(sql), err)
	}
	return n
}

// planVersions returns nodes.plan_version per node.
func (w *dbWorld) planVersions(t *testing.T) map[string]string {
	t.Helper()
	rows, err := w.pool.Query(context.Background(), `SELECT id::text, plan_version FROM nodes`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		out[id] = v
	}
	return out
}

// tasks returns, per node, a fingerprint of everything that would end up in
// the node's plan.
func (w *dbWorld) tasks(t *testing.T) map[string]string {
	t.Helper()
	rows, err := w.pool.Query(context.Background(), `
SELECT node_id::text,
       string_agg(id::text || '|' || measurement_type || '|' || port || '|' || interval_sec || '|' || timeout_ms || '|' || priority || '|' || bucket || '|' || params::text,
                  ';' ORDER BY id)
FROM measurement_assignments WHERE active GROUP BY node_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, fp string
		if err := rows.Scan(&id, &fp); err != nil {
			t.Fatal(err)
		}
		out[id] = fp
	}
	return out
}
