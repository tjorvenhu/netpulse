package cleanup_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/tjorvenhu/netpulse/backend/internal/cleanup"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestSettingDays(t *testing.T) {
	def := 400 * 24 * time.Hour
	cases := []struct {
		raw  string
		want int
	}{
		{"500", 500}, {"90", 90}, {"30", 90}, {"1", 90}, {"-5", 90}, {"99999", 3650},
		{`"500"`, 400}, {"7.5", 400}, {"1e3", 400}, {"null", 400}, {"true", 400}, {"", 400},
	}
	for _, tc := range cases {
		if got := cleanup.SettingDays([]byte(tc.raw), def); got != time.Duration(tc.want)*24*time.Hour {
			t.Errorf("SettingDays(%q) = %v, want %d days", tc.raw, got, tc.want)
		}
	}
}

// TestCleanup puts one row that has expired and one that has not into every
// table the job knows, runs it and checks what is left.
func TestCleanup(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }

	user, node, retired, recent, target, channel := id(), id(), id(), id(), id(), id()
	exec(`INSERT INTO users (id, email) VALUES ($1, 'a@example.org')`, user)
	exec(`INSERT INTO nodes (id, name, public_id, status, country, asn, network_type, ipv4, city, latitude, longitude) VALUES
		($1, 'DE-FRA-RES-001', 'p1', 'online', 'DE', 3320, 'RES', '198.51.100.1', 'Frankfurt', 50.1, 8.6),
		($2, 'DE-FRA-RES-002', 'p2', 'retired', 'DE', 3320, 'RES', '198.51.100.2', 'Frankfurt', 50.1, 8.6),
		($3, 'DE-FRA-RES-003', 'p3', 'retired', 'DE', 3320, 'RES', '198.51.100.3', 'Frankfurt', 50.1, 8.6)`, node, retired, recent)
	exec(`UPDATE nodes SET retired_at = $2 WHERE id = $1`, retired, days(31))
	exec(`UPDATE nodes SET retired_at = $2 WHERE id = $1`, recent, days(29))
	exec(`INSERT INTO targets (id, slug, name, category, host, status) VALUES ($1, 'r', 'R', 'dns_resolver', 'r.example', 'approved')`, target)
	exec(`INSERT INTO notification_channels (id, name, kind, config_enc) VALUES ($1, 'c', 'webhook', '\x00')`, channel)
	exec(`INSERT INTO external_sources (id, name) VALUES ('test-source', 'Test') ON CONFLICT DO NOTHING`)

	type pair struct {
		table      string
		insert     string
		gone, kept []any // arguments of the expired and of the kept row
	}
	pairs := []pair{
		{"sessions", `INSERT INTO sessions (id, user_id, token_hash, expires_at, revoked_at) VALUES ($1, '` + user.String() + `', $2, $3, $4)`,
			[]any{id(), []byte("a"), days(31), nil}, []any{id(), []byte("b"), days(29), nil}},
		{"sessions", `INSERT INTO sessions (id, user_id, token_hash, expires_at, revoked_at) VALUES ($1, '` + user.String() + `', $2, $3, $4)`,
			[]any{id(), []byte("c"), now.Add(time.Hour), days(31)}, []any{id(), []byte("d"), now.Add(time.Hour), days(29)}},
		{"user_tokens", `INSERT INTO user_tokens (id, user_id, purpose, token_hash, expires_at, used_at) VALUES ($1, '` + user.String() + `', 'verify_email', $2, $3, $4)`,
			[]any{id(), []byte("e"), now, days(8)}, []any{id(), []byte("f"), days(6), nil}},
		{"audit_logs", `INSERT INTO audit_logs (id, at, actor_type, action) VALUES ($1, $2, 'system', 'x')`,
			[]any{id(), days(401)}, []any{id(), days(399)}},
		{"node_events", `INSERT INTO node_events (id, node_id, at, kind) VALUES ($1, '` + node.String() + `', $2, 'status_change')`,
			[]any{id(), days(401)}, []any{id(), days(399)}},
		{"node_networks", `INSERT INTO node_networks (id, node_id, observed_at, ip_version, ip) VALUES ($1, '` + node.String() + `', $2, 4, '198.51.100.1')`,
			[]any{id(), days(91)}, []any{id(), days(89)}},
		{"node_claims", `INSERT INTO node_claims (id, node_id, code_hash, expires_at) VALUES ($1, '` + node.String() + `', $2, $3)`,
			[]any{id(), []byte("g"), days(31)}, []any{id(), []byte("h"), days(29)}},
		{"scheduler_runs", `INSERT INTO scheduler_runs (id, started_at, status) VALUES ($1, $2, $3)`,
			[]any{id(), days(91), "success"}, []any{id(), days(91), "running"}},
		{"source_sync_runs", `INSERT INTO source_sync_runs (id, source_id, started_at, status) VALUES ($1, 'test-source', $2, 'success')`,
			[]any{id(), days(91)}, []any{id(), days(89)}},
		{"community_runs", `INSERT INTO community_runs (id, started_at, finished_at, status) VALUES ($1, $2, $2, 'success')`,
			[]any{id(), days(91)}, []any{id(), days(89)}},
		{"measurement_jobs", `INSERT INTO measurement_jobs (id, node_id, target_id, measurement_type, status, not_after, completed_at)
			VALUES ($1, '` + node.String() + `', '` + target.String() + `', 'ping', $2, $3, $3)`,
			[]any{id(), "completed", days(91)}, []any{id(), "queued", days(91)}},
		{"notification_deliveries", `INSERT INTO notification_deliveries (id, channel_id, event_type, dedup_key, status, created_at)
			VALUES ($1, '` + channel.String() + `', 'x', $2, $3, $4)`,
			[]any{id(), "k1", "sent", days(91)}, []any{id(), "k2", "pending", days(91)}},
		{"anomalies", `INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, scope_type, scope_id, status, fingerprint, incident_id)
			VALUES ($1, $2, $2, $2, 'loss', 'target', 'x', 'closed', $3, $4)`,
			[]any{id(), days(401), "f1", nil}, []any{id(), days(401), "f2", id()}},
		{"abuse_reports", `INSERT INTO abuse_reports (id, kind, status, updated_at) VALUES ($1, 'abuse', $2, $3)`,
			[]any{id(), "resolved", days(731)}, []any{id(), "open", days(731)}},
	}
	var gone, kept []struct {
		table string
		id    any
	}
	for _, p := range pairs {
		exec(p.insert, p.gone...)
		exec(p.insert, p.kept...)
		gone = append(gone, struct {
			table string
			id    any
		}{p.table, p.gone[0]})
		kept = append(kept, struct {
			table string
			id    any
		}{p.table, p.kept[0]})
	}
	// Location history: old rows go, the newest row of a node stays however
	// old it is.
	oldLoc, newestLoc, otherNodeLoc := id(), id(), id()
	exec(`INSERT INTO node_locations (id, node_id, observed_at, country) VALUES ($1, $2, $3, 'DE'), ($4, $2, $5, 'DE'), ($6, $7, $3, 'DE')`,
		oldLoc, node, days(500), newestLoc, days(450), otherNodeLoc, retired)

	reg := prometheus.NewRegistry()
	job := cleanup.New(cleanup.Deps{Pool: pool, Now: func() time.Time { return now }, Metrics: reg}, cleanup.Config{BatchSize: 1})
	ran, err := job.RunOnce(ctx)
	if err != nil || !ran {
		t.Fatalf("run: %v %v", ran, err)
	}
	exists := func(table string, id any) bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	for _, g := range gone {
		if exists(g.table, g.id) {
			t.Errorf("%s: expired row %v is still there", g.table, g.id)
		}
	}
	for _, k := range kept {
		if !exists(k.table, k.id) {
			t.Errorf("%s: row %v was deleted too early", k.table, k.id)
		}
	}
	if exists("node_locations", oldLoc) || !exists("node_locations", newestLoc) || !exists("node_locations", otherNodeLoc) {
		t.Errorf("node_locations: old %v, newest %v, only row of another node %v",
			exists("node_locations", oldLoc), exists("node_locations", newestLoc), exists("node_locations", otherNodeLoc))
	}

	// Personal fields of the node retired 31 days ago are cleared; the one
	// retired 29 days ago and the active one keep theirs.
	cleared := func(id uuid.UUID) bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE id = $1 AND ipv4 IS NULL AND city = '' AND latitude IS NULL AND country = 'DE' AND asn = 3320`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !cleared(retired) || cleared(recent) || cleared(node) {
		t.Errorf("personal fields cleared: retired %v, recently retired %v, active %v", cleared(retired), cleared(recent), cleared(node))
	}

	// The audit log retention follows the setting, with its lower bound.
	exec(`INSERT INTO system_settings (key, value) VALUES ($1, '30')`, cleanup.AuditLogDaysKey)
	at89, at91 := id(), id()
	exec(`INSERT INTO audit_logs (id, at, actor_type, action) VALUES ($1, $2, 'system', 'x'), ($3, $4, 'system', 'x')`, at89, days(89), at91, days(91))
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if !exists("audit_logs", at89) || exists("audit_logs", at91) {
		t.Errorf("audit log with a 30 day setting (raised to 90): 89 days kept %v, 91 days kept %v", exists("audit_logs", at89), exists("audit_logs", at91))
	}

	st := job.Status()
	if st.Runs != 2 || st.Errors != 0 || st.LastError != "" {
		t.Fatalf("status: %+v", st)
	}
	var state int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM intelligence_loop_state WHERE name = $1 AND last_success_at IS NOT NULL`, cleanup.LoopName).Scan(&state); err != nil || state != 1 {
		t.Fatalf("loop state row: %d %v", state, err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var counted float64
	for _, f := range families {
		if f.GetName() == "netpulse_cleanup_rows_total" {
			for _, m := range f.GetMetric() {
				counted += m.GetCounter().GetValue()
			}
		}
	}
	// 14 expired rows, one location and one node in the first run; in the
	// second the 91 day audit row and the 399 day one kept before.
	if counted != 18 {
		t.Fatalf("netpulse_cleanup_rows_total = %v, want 18", counted)
	}
}

// Only one process runs a pass at a time.
func TestCleanupSingleFlight(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, cleanup.LockKey); err != nil {
		t.Fatal(err)
	}
	job := cleanup.New(cleanup.Deps{Pool: pool}, cleanup.Config{})
	ran, err := job.RunOnce(ctx)
	if err != nil || ran {
		t.Fatalf("a pass ran while another process held the lock: %v %v", ran, err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, cleanup.LockKey); err != nil {
		t.Fatal(err)
	}
	if ran, err := job.RunOnce(ctx); err != nil || !ran {
		t.Fatalf("after the lock was released: %v %v", ran, err)
	}
}
