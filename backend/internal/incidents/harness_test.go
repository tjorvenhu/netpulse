package incidents

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// t0 is a Wednesday noon, so three weeks of history cover every hour of the
// week three times.
var t0 = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type published struct {
	Subject string
	Summary IncidentSummary
}

type eventLog struct {
	mu    sync.Mutex
	items []published
}

func (l *eventLog) Publish(_ context.Context, subject string, v any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s, ok := v.(IncidentSummary); ok {
		l.items = append(l.items, published{subject, s})
	}
	return nil
}

func (l *eventLog) subjects(publicID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, p := range l.items {
		if p.Summary.PublicID == publicID {
			out = append(out, strings.TrimPrefix(p.Subject, "np.events.incident."))
		}
	}
	return out
}

type diagLog struct {
	mu   sync.Mutex
	reqs []DiagnosticsRequest
	err  error
}

func (d *diagLog) RequestDiagnostics(_ context.Context, req DiagnosticsRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.reqs = append(d.reqs, req)
	return nil
}

type envOptions struct {
	// dense is how long before t0 minute data starts. Default two hours.
	dense time.Duration
	// denseTo is where minute data ends.
	denseTo time.Time
	// afterSeed runs before any measurement is written.
	afterSeed func(e *env)
	effects   func(w *scenario.World) []scenario.Effect
	diag      *diagLog
}

// env is one throwaway PostgreSQL and ClickHouse database with the scenario
// world, the detector engine and the incident engine on one injected clock.
type env struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	ch     driver.Conn
	world  *scenario.World
	clock  *testClock
	det    *intelligence.Engine
	eng    *Engine
	events *eventLog
	total  PassResult
	paused int // detector passes that were paused
}

func newEnv(t *testing.T, o envOptions) *env {
	t.Helper()
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	t.Cleanup(cancel)
	if err := scenario.FreezeTTL(ctx, ch); err != nil {
		t.Fatalf("freeze ttl: %v", err)
	}
	e := &env{t: t, ctx: ctx, pool: pool, ch: ch, world: scenario.NewWorld(1), clock: &testClock{t: t0}, events: &eventLog{}}
	if err := e.world.Seed(ctx, pool, t0); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if o.afterSeed != nil {
		o.afterSeed(e)
	}
	var effects []scenario.Effect
	if o.effects != nil {
		effects = o.effects(e.world)
	}
	if o.dense == 0 {
		o.dense = 2 * time.Hour
	}
	denseFrom := t0.Add(-o.dense)
	if _, err := e.world.Write(ctx, ch, t0.AddDate(0, 0, -21), denseFrom, scenario.Options{Interval: time.Hour, Effects: effects}); err != nil {
		t.Fatalf("history: %v", err)
	}
	if _, err := e.world.Write(ctx, ch, denseFrom, o.denseTo, scenario.Options{Interval: time.Minute, Effects: effects}); err != nil {
		t.Fatalf("dense: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.det = intelligence.New(intelligence.Deps{Pool: pool, ClickHouse: ch, Now: e.clock.Now, Logger: logger})
	deps := Deps{Pool: pool, ClickHouse: ch, Now: e.clock.Now, Logger: logger, Events: e.events}
	if o.diag != nil {
		deps.Diagnostics = o.diag
	}
	e.eng = New(deps)
	return e
}

func (e *env) rebuild() intelligence.BaselineResult {
	e.t.Helper()
	res, err := e.det.RebuildBaselines(e.ctx)
	if err != nil || !res.Ran {
		e.t.Fatalf("rebuild baselines: ran=%v err=%v", res.Ran, err)
	}
	return res
}

// step moves the clock and runs one detector pass and one incident pass.
func (e *env) step(now time.Time) PassResult {
	e.t.Helper()
	e.clock.Set(now)
	d, err := e.det.RunOnce(e.ctx)
	if err != nil || !d.Ran {
		e.t.Fatalf("detector pass at %s: ran=%v err=%v", now.Format("15:04"), d.Ran, err)
	}
	if d.Paused {
		e.paused++
	}
	res, err := e.eng.RunOnce(e.ctx)
	if err != nil || !res.Ran {
		e.t.Fatalf("incident pass at %s: ran=%v err=%v", now.Format("15:04"), res.Ran, err)
	}
	e.total.Created += res.Created
	e.total.Resolved += res.Resolved
	e.total.Reopened += res.Reopened
	e.total.Merged += res.Merged
	e.total.FalsePositives += res.FalsePositives
	if res.PlatformActive {
		e.total.PlatformActive = true
	}
	return res
}

// run steps minute by minute over (from, to]. each is called after every step.
func (e *env) run(from, to time.Time, each func(now time.Time)) {
	e.t.Helper()
	for now := from.Add(time.Minute); !now.After(to); now = now.Add(time.Minute) {
		e.step(now)
		if each != nil {
			each(now)
		}
	}
}

func (e *env) incidents() []*Incident {
	e.t.Helper()
	list, err := queryIncidents(e.ctx, e.pool, "ORDER BY detected_at, id")
	if err != nil {
		e.t.Fatalf("incidents: %v", err)
	}
	return list
}

func (e *env) anomalies(where string) []anomaly.Anomaly {
	e.t.Helper()
	if where == "" {
		where = "true"
	}
	list, err := queryAnomalies(e.ctx, e.pool, "WHERE "+where+" ORDER BY detected_at, fingerprint")
	if err != nil {
		e.t.Fatalf("anomalies: %v", err)
	}
	return list
}

type timelineEvent struct {
	At      time.Time
	Kind    string
	From    string
	To      string
	Message string
	Public  bool
}

func (e *env) timeline(id uuid.UUID) []timelineEvent {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT at, kind, from_value, to_value, message, public FROM incident_events
		WHERE incident_id = $1 ORDER BY at, id`, id)
	if err != nil {
		e.t.Fatalf("timeline: %v", err)
	}
	defer rows.Close()
	var out []timelineEvent
	for rows.Next() {
		var ev timelineEvent
		if err := rows.Scan(&ev.At, &ev.Kind, &ev.From, &ev.To, &ev.Message, &ev.Public); err != nil {
			e.t.Fatalf("timeline: %v", err)
		}
		out = append(out, ev)
	}
	return out
}

// steps renders the status changes of a timeline: "detected>suspected,
// status_change>confirmed, ...". Evidence and note events are left out.
func steps(tl []timelineEvent) string {
	var parts []string
	for _, ev := range tl {
		switch ev.Kind {
		case EventEvidenceAdded, EventNote, EventSeverityChange, EventDiagnosis, EventExternalStatus, EventMerged:
			continue
		}
		parts = append(parts, ev.Kind+">"+ev.To)
	}
	return strings.Join(parts, ", ")
}

type evidenceItem struct {
	Kind           string
	Classification string
	Summary        string
	HasAnomaly     bool
}

func (e *env) evidence(id uuid.UUID) []evidenceItem {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT kind, classification, summary, anomaly_id IS NOT NULL FROM incident_evidence
		WHERE incident_id = $1 ORDER BY at, id`, id)
	if err != nil {
		e.t.Fatalf("evidence: %v", err)
	}
	defer rows.Close()
	var out []evidenceItem
	for rows.Next() {
		var it evidenceItem
		if err := rows.Scan(&it.Kind, &it.Classification, &it.Summary, &it.HasAnomaly); err != nil {
			e.t.Fatalf("evidence: %v", err)
		}
		out = append(out, it)
	}
	return out
}

// entities returns "type:id" -> role.
func (e *env) entities(id uuid.UUID) map[string]string {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT entity_type, entity_id, role FROM incident_entities WHERE incident_id = $1`, id)
	if err != nil {
		e.t.Fatalf("entities: %v", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var typ, eid, role string
		if err := rows.Scan(&typ, &eid, &role); err != nil {
			e.t.Fatalf("entities: %v", err)
		}
		out[typ+":"+eid] = role
	}
	return out
}

func (e *env) snapshots(id uuid.UUID) []string {
	e.t.Helper()
	rows, err := e.ch.Query(e.ctx, `SELECT status FROM incident_snapshots WHERE incident_id = ? ORDER BY at`, id)
	if err != nil {
		e.t.Fatalf("snapshots: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatalf("snapshots: %v", err)
		}
		out = append(out, s)
	}
	return out
}

func describeAnomalies(list []anomaly.Anomaly) []string {
	var out []string
	for _, a := range list {
		out = append(out, fmt.Sprintf("%s %s %s %s (%s)", a.Status, a.Severity, a.Kind, a.Fingerprint, a.Details.Rule))
	}
	return out
}

func describeIncidents(list []*Incident) []string {
	var out []string
	for _, i := range list {
		out = append(out, fmt.Sprintf("%s %s %s %s %s %s key=%s conf=%.2f %q", i.PublicID, i.Status, i.Category, i.Severity,
			i.Impact, i.Visibility, i.CorrelationKey, i.Confidence, i.Title))
	}
	return out
}

// checkTexts fails on dashes used as punctuation and on empty texts in
// everything the engine generated for an incident.
func (e *env) checkTexts(i *Incident) {
	e.t.Helper()
	texts := []string{i.Title, i.Summary}
	texts = append(texts, i.Analysis.Observations...)
	texts = append(texts, i.Analysis.Hypotheses...)
	texts = append(texts, i.Analysis.Explanation...)
	for _, ev := range e.timeline(i.ID) {
		texts = append(texts, ev.Message)
	}
	for _, ev := range e.evidence(i.ID) {
		texts = append(texts, ev.Summary)
	}
	for _, s := range texts {
		if strings.TrimSpace(s) == "" {
			e.t.Errorf("%s: empty text", i.PublicID)
		}
		if strings.ContainsAny(s, "–—") {
			e.t.Errorf("%s: dash used as punctuation in %q", i.PublicID, s)
		}
	}
}

func (e *env) logState(label string) {
	e.t.Helper()
	for _, s := range describeAnomalies(e.anomalies("")) {
		e.t.Logf("%s anomaly: %s", label, s)
	}
	for _, i := range e.incidents() {
		e.t.Logf("%s incident: %s", label, describeIncidents([]*Incident{i})[0])
		e.t.Logf("%s   steps: %s", label, steps(e.timeline(i.ID)))
		for _, o := range i.Analysis.Observations {
			e.t.Logf("%s   observation: %s", label, o)
		}
		for _, h := range i.Analysis.Hypotheses {
			e.t.Logf("%s   hypothesis: %s", label, h)
		}
	}
}
