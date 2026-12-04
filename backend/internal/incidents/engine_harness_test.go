package incidents

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// fakeDiagnostics records requests. While err is set every request fails.
type fakeDiagnostics struct {
	mu    sync.Mutex
	calls int
	reqs  []DiagnosticsRequest
	err   error
}

func (d *fakeDiagnostics) RequestDiagnostics(_ context.Context, req DiagnosticsRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.err != nil {
		return d.err
	}
	d.reqs = append(d.reqs, req)
	return nil
}

func (d *fakeDiagnostics) fail(err error) {
	d.mu.Lock()
	d.err = err
	d.mu.Unlock()
}

func (d *fakeDiagnostics) count() (calls, accepted int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls, len(d.reqs)
}

type engineOptions struct {
	clickhouse bool
	diag       Diagnostics
	settings   map[string]any // key without the incidents. prefix
}

// newEngineEnv is the incident engine alone on a throwaway PostgreSQL with
// the scenario world seeded. There is no detector: the tests insert the
// anomaly rows a detector would write and move the clock themselves.
func newEngineEnv(t *testing.T, o engineOptions) (*env, *fix) {
	t.Helper()
	e := &env{t: t, pool: testdb.Postgres(t), world: scenario.NewWorld(1), clock: &testClock{t: t0}, events: &eventLog{}}
	if o.clickhouse {
		e.ch = testdb.ClickHouse(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	e.ctx = ctx
	if e.ch != nil {
		if err := scenario.FreezeTTL(ctx, e.ch); err != nil {
			t.Fatalf("freeze ttl: %v", err)
		}
	}
	if err := e.world.Seed(ctx, e.pool, t0); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for k, v := range o.settings {
		e.setting(k, v)
	}
	deps := Deps{Pool: e.pool, Now: e.clock.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Events: e.events}
	if e.ch != nil {
		deps.ClickHouse = e.ch
	}
	if o.diag != nil {
		deps.Diagnostics = o.diag
	}
	e.eng = New(deps)
	return e, &fix{w: e.world, wc: worldContextOf(e.world)}
}

func (e *env) setting(key string, value any) {
	e.t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO system_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, "incidents."+key, raw); err != nil {
		e.t.Fatalf("setting %s: %v", key, err)
	}
}

// pass moves the clock and runs one incident pass.
func (e *env) pass(now time.Time) PassResult {
	e.t.Helper()
	e.clock.Set(now)
	res, err := e.eng.RunOnce(e.ctx)
	if err != nil || !res.Ran {
		e.t.Fatalf("incident pass at %s: ran=%v err=%v", now.Format("15:04"), res.Ran, err)
	}
	return res
}

// put inserts the anomaly row a detector would write.
func (e *env) put(a anomaly.Anomaly) anomaly.Anomaly {
	e.t.Helper()
	dim, err := json.Marshal(a.Dimension)
	if err != nil {
		e.t.Fatal(err)
	}
	details, err := json.Marshal(a.Details)
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = e.pool.Exec(e.ctx, `INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id,
			dimension, severity, nodes_affected, nodes_observing, asns_affected, countries_affected, status, closed_at, fingerprint, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
		a.ID, a.DetectedAt, a.WindowStart, a.WindowEnd, a.Kind, a.Metric, a.ScopeType, a.ScopeID, dim, a.Severity,
		a.NodesAffected, a.NodesObserving, a.ASNsAffected, a.CountriesAffected, a.Status, a.ClosedAt, a.Fingerprint, details)
	if err != nil {
		e.t.Fatalf("insert anomaly %s: %v", a.Fingerprint, err)
	}
	return a
}

// rewrite replaces the mutable columns of an anomaly, as the detector does
// on every pass while the anomaly is open.
func (e *env) rewrite(a anomaly.Anomaly) {
	e.t.Helper()
	details, err := json.Marshal(a.Details)
	if err != nil {
		e.t.Fatal(err)
	}
	tag, err := e.pool.Exec(e.ctx, `UPDATE anomalies SET window_start = $2, window_end = $3, kind = $4, severity = $5, nodes_affected = $6,
			nodes_observing = $7, asns_affected = $8, countries_affected = $9, details = $10 WHERE id = $1`,
		a.ID, a.WindowStart, a.WindowEnd, a.Kind, a.Severity, a.NodesAffected, a.NodesObserving, a.ASNsAffected, a.CountriesAffected, details)
	if err != nil || tag.RowsAffected() != 1 {
		e.t.Fatalf("rewrite anomaly %s: %v", a.Fingerprint, err)
	}
}

// end closes an anomaly the way the detector does.
func (e *env) end(a anomaly.Anomaly, at time.Time, reason string) {
	e.t.Helper()
	a.Details.CloseReason = reason
	details, err := json.Marshal(a.Details)
	if err != nil {
		e.t.Fatal(err)
	}
	tag, err := e.pool.Exec(e.ctx, `UPDATE anomalies SET status = 'closed', closed_at = $2, details = $3 WHERE id = $1 AND status = 'open'`,
		a.ID, at, details)
	if err != nil || tag.RowsAffected() != 1 {
		e.t.Fatalf("close anomaly %s: %v", a.Fingerprint, err)
	}
}

func (e *env) incident(id uuid.UUID) *Incident {
	e.t.Helper()
	list, err := queryIncidents(e.ctx, e.pool, "WHERE id = $1", id)
	if err != nil || len(list) != 1 {
		e.t.Fatalf("incident %s: %d rows, %v", id, len(list), err)
	}
	return list[0]
}

// byKey returns the incidents with a correlation key, oldest first.
func (e *env) byKey(key string) []*Incident {
	e.t.Helper()
	list, err := queryIncidents(e.ctx, e.pool, "WHERE correlation_key = $1 ORDER BY detected_at, id", key)
	if err != nil {
		e.t.Fatalf("incidents with key %s: %v", key, err)
	}
	return list
}

// only expects exactly one incident with the key.
func (e *env) only(key string) *Incident {
	e.t.Helper()
	list := e.byKey(key)
	if len(list) != 1 {
		e.t.Fatalf("want one incident with key %s, got %v (all: %v)", key, describeIncidents(list), describeIncidents(e.incidents()))
	}
	return list[0]
}

// linkedTo returns the incident an anomaly is linked to.
func (e *env) linkedTo(a anomaly.Anomaly) uuid.UUID {
	e.t.Helper()
	var id *uuid.UUID
	if err := e.pool.QueryRow(e.ctx, `SELECT incident_id FROM anomalies WHERE id = $1`, a.ID).Scan(&id); err != nil {
		e.t.Fatalf("anomaly %s: %v", a.Fingerprint, err)
	}
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func (e *env) eventsOf(id uuid.UUID, kind string) []timelineEvent {
	e.t.Helper()
	var out []timelineEvent
	for _, ev := range e.timeline(id) {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func (e *env) evidenceOf(id uuid.UUID, kind string) []evidenceItem {
	e.t.Helper()
	var out []evidenceItem
	for _, it := range e.evidence(id) {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

func (e *env) user(email string) uuid.UUID {
	e.t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO users (id, email, display_name, role) VALUES ($1, $2, 'Operator', 'operator')`, id, email); err != nil {
		e.t.Fatalf("user: %v", err)
	}
	return id
}

func (e *env) store(inc *Incident) *Incident {
	e.t.Helper()
	inc.Analysis.normalize()
	if err := e.eng.inTx(e.ctx, func(tx pgx.Tx) error { return insertIncident(e.ctx, tx, inc) }); err != nil {
		e.t.Fatalf("insert incident %s: %v", inc.PublicID, err)
	}
	return inc
}
