package trust_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
	"github.com/tjorvenhu/netpulse/backend/internal/trust"
)

// recorder is a bus.Publisher that keeps what it got.
type recorder struct {
	mu       sync.Mutex
	subjects []string
}

func (r *recorder) Publish(_ context.Context, subject string, _ any) error {
	r.mu.Lock()
	r.subjects = append(r.subjects, subject)
	r.mu.Unlock()
	return nil
}

func (r *recorder) count(subject string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, s := range r.subjects {
		if s == subject {
			n++
		}
	}
	return n
}

type node struct {
	id     uuid.UUID
	name   string
	asn    int64
	level  string
	status string
	reg    time.Duration // age at the start of the test
	fails  bool          // fails every reference measurement
	liar   bool          // reports 1 ms to a target across the Atlantic
}

// world is a network of eleven trusted nodes in three ASNs around Frankfurt,
// a reference target in Amsterdam and a CDN target in New York.
type world struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	ch     driver.Conn
	now    time.Time
	events *recorder
	eng    *trust.Engine
	nodes  map[string]*node
	ref    uuid.UUID
	far    uuid.UUID
}

func newWorld(t *testing.T) *world {
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	// ClickHouse drops raw rows after seven days by TTL, so the world lives
	// at the real time.
	w := &world{t: t, ctx: context.Background(), pool: pool, ch: ch, now: time.Now().UTC().Truncate(5 * time.Minute),
		events: &recorder{}, nodes: map[string]*node{}, ref: uuid.Must(uuid.NewV7()), far: uuid.Must(uuid.NewV7())}
	w.eng = trust.New(trust.Deps{Pool: pool, ClickHouse: ch, Now: func() time.Time { return w.now }, Events: w.events,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Instance: "test"})

	add := func(n *node) {
		n.id = uuid.Must(uuid.NewV7())
		if n.status == "" {
			n.status = "online"
		}
		if n.reg == 0 {
			n.reg = 30 * 24 * time.Hour
		}
		w.nodes[n.name] = n
	}
	for i := 1; i <= 9; i++ {
		add(&node{name: fmt.Sprintf("T%d", i), asn: int64(64500 + i%3), level: "trusted"})
	}
	add(&node{name: "LIAR", asn: 64510, level: "trusted", liar: true})
	add(&node{name: "DISAGREE", asn: 64511, level: "trusted", fails: true})
	add(&node{name: "NEW", asn: 64512, level: "pending", reg: 4*24*time.Hour + time.Hour})
	add(&node{name: "HELD", asn: 64513, level: "quarantined", status: "quarantined"})
	add(&node{name: "GONE", asn: 64514, level: "revoked", status: "revoked"})

	for _, n := range w.nodes {
		reg := w.now.Add(-n.reg)
		w.exec(`INSERT INTO nodes (id, name, public_id, status, trust_level, ownership, asn, country, latitude, longitude,
				ipv4, has_ipv4, registered_at, first_result_at)
			VALUES ($1, $2, $3, $4, $5, 'community', $6, 'DE', 50.11, 8.68, $7::inet, true, $8, $8)`,
			n.id, n.name, "p-"+n.name, n.status, n.level, n.asn, fmt.Sprintf("10.%d.%d.1", n.asn%250, len(n.name)), reg)
	}
	w.exec(`INSERT INTO targets (id, slug, name, category, host, status, enabled, latitude, longitude)
		VALUES ($1, 'ref-ams', 'Reference Amsterdam', 'reference', 'ref.example', 'approved', true, 52.37, 4.90),
		       ($2, 'cdn-nyc', 'CDN New York', 'cdn', 'cdn.example', 'approved', true, 40.71, -74.01)`, w.ref, w.far)

	// A heartbeat every five minutes over the last seven days. Over the last
	// four days, every five minutes one ping to the reference target per
	// node and every hour a ping to New York.
	mb, err := ch.PrepareBatch(w.ctx, `INSERT INTO measurements (result_id, node_id, target_id, type, scheduled_at, started_at,
		received_at, success, error_class, ip_version, node_country, node_asn, node_trust, target_category, bucket, quality, latency_ms)`)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := ch.PrepareBatch(w.ctx, `INSERT INTO node_metrics (node_id, at, status, clock_offset_ms, heartbeat_gap_ms)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range w.nodes {
		if n.status == "revoked" {
			continue
		}
		reg := w.now.Add(-n.reg)
		for i := 1; i <= 7*24*12; i++ {
			at := w.now.Add(-time.Duration(i) * 5 * time.Minute).Add(time.Minute)
			if at.Before(reg) {
				break
			}
			offset := int32(20)
			if err := hb.Append(n.id, at, n.status, &offset, uint32(300000)); err != nil {
				t.Fatal(err)
			}
			if i > 4*24*12 {
				continue
			}
			ok, class := uint8(1), ""
			lat := float32(9 + i%5)
			latency := &lat
			if n.fails {
				ok, class, latency = 0, "timeout", nil
			}
			if err := mb.Append(uuid.Must(uuid.NewV7()), n.id, w.ref, "ping", at, at, at, ok, class, uint8(4), "DE",
				uint32(n.asn), n.level, "reference", "global_reference", uint8(100), latency); err != nil {
				t.Fatal(err)
			}
			if i%12 == 0 {
				far := float32(85 + i%7)
				if n.liar {
					far = 1
				}
				if err := mb.Append(uuid.Must(uuid.NewV7()), n.id, w.far, "ping", at, at, at, uint8(1), "", uint8(4), "DE",
					uint32(n.asn), n.level, "cdn", "regional", uint8(100), &far); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := mb.Send(); err != nil {
		t.Fatal(err)
	}
	if err := hb.Send(); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.ctx, sql, args...); err != nil {
		w.t.Fatalf("%v\n%s", err, sql)
	}
}

func (w *world) run() trust.PassResult {
	w.t.Helper()
	res, err := w.eng.RunOnce(w.ctx)
	if err != nil {
		w.t.Fatalf("run: %v", err)
	}
	if !res.Ran {
		w.t.Fatal("the run did not take the lock")
	}
	return res
}

type nodeState struct {
	Level, Status, Health string
	Score                 float64
}

func (w *world) state(name string) nodeState {
	w.t.Helper()
	var s nodeState
	var score float32
	if err := w.pool.QueryRow(w.ctx, `SELECT trust_level, status, health, trust_score FROM nodes WHERE id = $1`, w.nodes[name].id).
		Scan(&s.Level, &s.Status, &s.Health, &score); err != nil {
		w.t.Fatal(err)
	}
	s.Score = float64(score)
	return s
}

func (w *world) count(sql string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(w.ctx, sql, args...).Scan(&n); err != nil {
		w.t.Fatalf("%v\n%s", err, sql)
	}
	return n
}

func TestEngineLevels(t *testing.T) {
	w := newWorld(t)
	res := w.run()
	t.Logf("first run: %+v", res)
	if !res.Vouching || res.Nodes != 13 || res.MassStop {
		t.Fatalf("run: %+v", res)
	}

	for _, name := range []string{"T1", "NEW", "LIAR", "DISAGREE", "HELD"} {
		s := w.state(name)
		t.Logf("%-8s %-11s %-11s score %.1f", name, s.Level, s.Status, s.Score)
	}
	want := map[string]string{"T1": "trusted", "T5": "trusted", "NEW": "trusted", "LIAR": "quarantined",
		"DISAGREE": "quarantined", "HELD": "quarantined", "GONE": "revoked"}
	for name, level := range want {
		if s := w.state(name); s.Level != level {
			t.Errorf("%s: level %s (status %s, score %.1f), want %s", name, s.Level, s.Status, s.Score, level)
		}
	}
	if s := w.state("T1"); s.Score < 90 {
		t.Errorf("an honest trusted node scores %.1f", s.Score)
	}
	if s := w.state("LIAR"); s.Status != "quarantined" {
		t.Errorf("an automatic quarantine sets the status too, so that an operator can release it: %+v", s)
	}
	if s := w.state("HELD"); s.Score < 80 {
		t.Errorf("a quarantined node is still scored: %+v", s)
	}

	// The rule that fired is in the history, the audit log and the event.
	var rule, prev string
	var comps []byte
	if err := w.pool.QueryRow(w.ctx, `SELECT rule, previous_level, components FROM node_trust_scores WHERE node_id = $1 AND rule <> ''`,
		w.nodes["LIAR"].id).Scan(&rule, &prev, &comps); err != nil {
		t.Fatal(err)
	}
	var c map[string]float64
	_ = json.Unmarshal(comps, &c)
	if rule != trust.RuleImpossibleLatency || prev != "trusted" || c[trust.CompDistribution] != 0 {
		t.Errorf("history of LIAR: rule %q previous %q components %v", rule, prev, c)
	}
	if n := w.count(`SELECT count(*) FROM node_trust_scores WHERE node_id = $1 AND rule = $2`, w.nodes["DISAGREE"].id, trust.RuleAgreementQuarantine); n != 1 {
		t.Errorf("DISAGREE: %d level change rows with rule %s", n, trust.RuleAgreementQuarantine)
	}
	if n := w.count(`SELECT count(*) FROM audit_logs WHERE action = $1 AND actor_type = 'system'`, trust.AuditLevelChange); n != 3 {
		t.Errorf("%d audit rows for level changes, want 3", n)
	}
	if n := w.count(`SELECT count(*) FROM node_events WHERE kind = 'status_change' AND details->>'to' = 'quarantined'`); n != 2 {
		t.Errorf("%d quarantine events, want 2 (the notification engine reads them)", n)
	}
	if n := w.events.count(bus.NodeSubject(bus.NodeEventStatus)); n != 3 {
		t.Errorf("%d events on %s, want 3", n, bus.NodeSubject(bus.NodeEventStatus))
	}
	if n := w.count(`SELECT count(*) FROM node_trust_scores WHERE node_id = $1`, w.nodes["GONE"].id); n != 0 {
		t.Error("a revoked node was scored")
	}
	if n := w.count(`SELECT count(*) FROM node_trust_state`); n != 13 {
		t.Errorf("%d state rows, want 13", n)
	}
	var inputs []byte
	if err := w.pool.QueryRow(w.ctx, `SELECT inputs FROM node_trust_state WHERE node_id = $1`, w.nodes["NEW"].id).Scan(&inputs); err != nil {
		t.Fatal(err)
	}
	var st struct {
		Inputs    trust.Inputs `json:"inputs"`
		Agreement float64      `json:"agreement"`
	}
	_ = json.Unmarshal(inputs, &st)
	if st.Inputs.UsableWindows < 1000 || st.Agreement != 1 || st.Inputs.ClockSamples24h < 200 || st.Inputs.PerspectiveNodes != 1 {
		t.Errorf("inputs of NEW: %s", inputs)
	}

	// The next run within the hour changes nothing and writes no second
	// hourly row. now is on a five minute mark, so one minute later is
	// still the same hour.
	rows := w.count(`SELECT count(*) FROM node_trust_scores`)
	w.now = w.now.Add(time.Minute)
	res = w.run()
	if len(res.Changes) != 0 {
		t.Errorf("second run changed levels: %v", res.Changes)
	}
	if after := w.count(`SELECT count(*) FROM node_trust_scores`); after != rows {
		t.Errorf("history rows %d -> %d within one hour", rows, after)
	}

	// An operator releases LIAR. Evidence from before the release does not
	// count against it, so the engine does not quarantine it again.
	w.exec(`UPDATE nodes SET status = 'online', trust_level = 'reduced' WHERE id = $1`, w.nodes["LIAR"].id)
	w.exec(`INSERT INTO audit_logs (id, at, actor_type, action, entity_type, entity_id) VALUES ($1, $2, 'user', 'node.release_quarantine', 'node', $3)`,
		uuid.Must(uuid.NewV7()), w.now, w.nodes["LIAR"].id.String())
	w.now = w.now.Add(15 * time.Minute)
	w.run()
	if s := w.state("LIAR"); s.Level != "reduced" || s.Status != "online" {
		t.Errorf("after the release: %+v", s)
	}

	// Retention: hourly rows go after history_days, level changes stay.
	w.exec(`UPDATE node_trust_scores SET computed_at = computed_at - interval '100 days'`)
	w.now = w.now.Add(time.Hour)
	w.run()
	if n := w.count(`SELECT count(*) FROM node_trust_scores WHERE computed_at < $1`, w.now.Add(-90*24*time.Hour)); n != 3 {
		t.Errorf("%d old rows kept, want the 3 level changes", n)
	}
}

func TestEngineSafeguards(t *testing.T) {
	w := newWorld(t)

	// An open platform incident stops the engine.
	w.exec(`INSERT INTO incidents (id, public_id, title, category, status, started_at) VALUES ($1, 'NP-2026-000001', 'Ingest lag',
		'measurement_infrastructure', 'investigating', $2)`, uuid.Must(uuid.NewV7()), w.now)
	if res := w.run(); !res.Paused || w.count(`SELECT count(*) FROM node_trust_scores`) != 0 {
		t.Fatalf("with an open platform incident: %+v", res)
	}
	w.exec(`UPDATE incidents SET status = 'resolved', resolved_at = $1`, w.now)

	// Two automatic quarantines exceed a limit of one: none happens, the
	// nodes leave the reliable set, an operator is alerted.
	w.exec(`INSERT INTO system_settings (key, value) VALUES ('trust.max_auto_quarantine_nodes', '1')`)
	res := w.run()
	if !res.MassStop || len(res.HeldBack) != 2 {
		t.Fatalf("mass stop: %+v", res)
	}
	for _, name := range []string{"LIAR", "DISAGREE"} {
		if s := w.state(name); s.Level != "reduced" || s.Status != "online" {
			t.Errorf("%s: %+v, want reduced and online", name, s)
		}
	}
	if n := w.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, trust.AuditMassStop); n != 1 {
		t.Errorf("%d mass stop alerts", n)
	}
	if n := w.events.count(trust.SubjectMassStop); n != 1 {
		t.Errorf("%d mass stop events on the bus, want 1", n)
	}
	// Within the hour the stop holds again without a second alert.
	w.now = w.now.Add(15 * time.Minute)
	w.run()
	if n := w.events.count(trust.SubjectMassStop); n != 1 {
		t.Errorf("%d mass stop events after a second run within the hour, want 1", n)
	}
	if st := w.eng.Status(); st.Details["mass_quarantine_stop"] != true {
		t.Errorf("loop status: %v", st.Details)
	}
	// Still held back two hours later: the stop stays one problem.
	w.now = w.now.Add(2 * time.Hour)
	w.run()
	if n := w.events.count(trust.SubjectMassStop); n != 1 {
		t.Errorf("%d mass stop events while the stop is open, want 1", n)
	}
	if n := w.events.count(trust.SubjectMassStopResolved); n != 0 {
		t.Errorf("stop resolved while it holds")
	}

	// The operator raises the limit: the next run quarantines and holds
	// nothing back, so the stop is over. It ends once.
	w.exec(`UPDATE system_settings SET value = '10' WHERE key = 'trust.max_auto_quarantine_nodes'`)
	w.now = w.now.Add(15 * time.Minute)
	if res := w.run(); res.MassStop {
		t.Fatalf("still stopped: %+v", res)
	}
	w.now = w.now.Add(15 * time.Minute)
	w.run()
	if n := w.events.count(trust.SubjectMassStopResolved); n != 1 {
		t.Fatalf("%d resolved events, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_logs WHERE action = $1`, trust.AuditMassStopResolved); n != 1 {
		t.Errorf("%d audit rows for the end", n)
	}
	if n := w.count(`SELECT count(*) FROM platform_problems WHERE kind = 'trust_mass_stop' AND resolution = 'recovered'`); n != 1 {
		t.Errorf("problem not resolved")
	}
}

func TestEngineCorrelated(t *testing.T) {
	w := newWorld(t)

	// T1 and T2 were offline together three times in the last week; nobody
	// else was.
	hb, err := w.ch.PrepareBatch(w.ctx, `INSERT INTO node_metrics (node_id, at, status, heartbeat_gap_ms)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []int{1, 3, 5} {
		back := w.now.Add(-time.Duration(day)*24*time.Hour + 17*time.Second)
		for _, name := range []string{"T1", "T2"} {
			if err := hb.Append(w.nodes[name].id, back, "online", uint32(40*time.Minute/time.Millisecond)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := hb.Send(); err != nil {
		t.Fatal(err)
	}

	res := w.run()
	if res.CorrelatedPairs != 1 || res.SybilGroups != 1 {
		t.Fatalf("run: %+v", res)
	}
	for _, name := range []string{"T1", "T2"} {
		if s := w.state(name); s.Health != "suspicious" || s.Level != "trusted" {
			t.Errorf("%s: %+v, want suspicious and still trusted (two trusted members are no reason to reduce)", name, s)
		}
	}
	var raw []byte
	if err := w.pool.QueryRow(w.ctx, `SELECT inputs->'sybil' FROM node_trust_state WHERE node_id = $1`, w.nodes["T1"].id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var sy trust.SybilResult
	if err := json.Unmarshal(raw, &sy); err != nil {
		t.Fatal(err)
	}
	if sy.Flag != trust.SybilSoft || len(sy.Members) != 2 || len(sy.Evidence) != 1 || len(sy.Evidence[0].Pairs) != 1 ||
		sy.Evidence[0].Pairs[0].OfflinePeriods != 3 || sy.Evidence[0].Pairs[0].OfflineJaccard != 1 {
		t.Fatalf("stored group: %s", raw)
	}
	if n := w.count(`SELECT count(*) FROM node_events WHERE kind = 'security' AND node_id = $1`, w.nodes["T1"].id); n != 1 {
		t.Errorf("%d security events for T1, want 1", n)
	}

	// Agent starts: derived from the last heartbeat, stored once, a new
	// version marks the next start as an update.
	t3 := w.nodes["T3"].id
	w.exec(`UPDATE nodes SET last_heartbeat_at = $2, last_metrics = '{"uptime_sec": 3600}', agent_version = '1.0.0' WHERE id = $1`, t3, w.now)
	w.now = w.now.Add(time.Minute)
	w.run()
	w.exec(`UPDATE nodes SET last_heartbeat_at = $2, last_metrics = '{"uptime_sec": 3661}' WHERE id = $1`, t3, w.now.Add(time.Second))
	w.now = w.now.Add(time.Minute)
	w.run()
	if n := w.count(`SELECT count(*) FROM node_agent_starts WHERE node_id = $1`, t3); n != 1 {
		t.Fatalf("%d starts after two heartbeats of one start, want 1", n)
	}
	w.exec(`UPDATE nodes SET last_heartbeat_at = $2, last_metrics = '{"uptime_sec": 20}', agent_version = '1.1.0' WHERE id = $1`, t3, w.now)
	w.now = w.now.Add(time.Minute)
	w.run()
	if n := w.count(`SELECT count(*) FROM node_agent_starts WHERE node_id = $1 AND after_update`, t3); n != 1 {
		t.Fatalf("%d starts after an update, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM node_agent_starts WHERE node_id = $1`, t3); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}
