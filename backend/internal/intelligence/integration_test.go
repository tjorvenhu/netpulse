package intelligence_test

import (
	"context"
	"io"
	"log/slog"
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

// t0 is a Wednesday noon, so three weeks of history cover every hour of the week three times.
var t0 = time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type recorder struct {
	mu     sync.Mutex
	events []intelligence.AnomalyEvent
}

func (r *recorder) Publish(_ context.Context, _ string, v any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev, ok := v.(intelligence.AnomalyEvent); ok {
		r.events = append(r.events, ev)
	}
	return nil
}

type harness struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	ch     driver.Conn
	world  *scenario.World
	clock  *clock
	events *recorder
	eng    *intelligence.Engine
}

// newHarness seeds the default world and writes history: three weeks at one
// measurement per pair and hour, then dense data from t0-dense to denseTo
// with the given effects.
func newHarness(t *testing.T, dense time.Duration, denseTo time.Time, prepare func(w *scenario.World), effects ...scenario.Effect) *harness {
	t.Helper()
	pool := testdb.Postgres(t)
	ch := testdb.ClickHouse(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	if err := scenario.FreezeTTL(ctx, ch); err != nil {
		t.Fatalf("freeze ttl: %v", err)
	}
	w := scenario.NewWorld(1)
	if prepare != nil {
		prepare(w)
	}
	if err := w.Seed(ctx, pool, t0); err != nil {
		t.Fatalf("seed: %v", err)
	}
	denseFrom := t0.Add(-dense)
	if _, err := w.Write(ctx, ch, t0.AddDate(0, 0, -21), denseFrom, scenario.Options{Interval: time.Hour, Effects: effects}); err != nil {
		t.Fatalf("history: %v", err)
	}
	if _, err := w.Write(ctx, ch, denseFrom, denseTo, scenario.Options{Interval: time.Minute, Effects: effects}); err != nil {
		t.Fatalf("dense: %v", err)
	}
	c := &clock{t: t0}
	rec := &recorder{}
	eng := intelligence.New(intelligence.Deps{Pool: pool, ClickHouse: ch, Now: c.Now, Events: rec,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return &harness{t: t, ctx: ctx, pool: pool, ch: ch, world: w, clock: c, events: rec, eng: eng}
}

func (h *harness) rebuild() intelligence.BaselineResult {
	h.t.Helper()
	res, err := h.eng.RebuildBaselines(h.ctx)
	if err != nil || !res.Ran {
		h.t.Fatalf("rebuild baselines: ran=%v err=%v", res.Ran, err)
	}
	return res
}

// step moves the clock to at and runs one pass.
func (h *harness) step(at time.Time) intelligence.PassResult {
	h.t.Helper()
	h.clock.Set(at)
	res, err := h.eng.RunOnce(h.ctx)
	if err != nil || !res.Ran {
		h.t.Fatalf("pass at %s: ran=%v err=%v", at.Format("15:04"), res.Ran, err)
	}
	return res
}

// run steps minute by minute over (from, to].
func (h *harness) run(from, to time.Time) intelligence.PassResult {
	h.t.Helper()
	var res intelligence.PassResult
	for at := from.Add(time.Minute); !at.After(to); at = at.Add(time.Minute) {
		res = h.step(at)
	}
	return res
}

func (h *harness) anomalies(where string) []anomaly.Anomaly {
	h.t.Helper()
	if where == "" {
		where = "true"
	}
	rows, err := h.pool.Query(h.ctx, `SELECT `+anomaly.Columns+` FROM anomalies WHERE `+where+` ORDER BY detected_at, fingerprint`)
	if err != nil {
		h.t.Fatalf("anomalies: %v", err)
	}
	defer rows.Close()
	var out []anomaly.Anomaly
	for rows.Next() {
		var r anomaly.Row
		if err := rows.Scan(r.ScanArgs()...); err != nil {
			h.t.Fatalf("scan anomaly: %v", err)
		}
		a, err := r.Finish()
		if err != nil {
			h.t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func describe(as []anomaly.Anomaly) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Status+" "+a.Severity+" "+a.Kind+" "+a.Fingerprint)
	}
	return out
}

func TestNormalNoiseRaisesNothing(t *testing.T) {
	h := newHarness(t, 2*time.Hour, t0.Add(30*time.Minute), nil)
	b := h.rebuild()
	if b.Series < 100 {
		t.Fatalf("baseline series = %d, want the world's series", b.Series)
	}
	res := h.run(t0, t0.Add(25*time.Minute))
	if res.SeriesEvaluated < 100 || res.Paused {
		t.Fatalf("last pass: %+v", res)
	}
	if as := h.anomalies(""); len(as) != 0 {
		t.Fatalf("normal noise raised anomalies: %v", describe(as))
	}
	st := h.eng.Status()
	if st.Runs != 25 || st.Errors != 0 || st.Items == 0 || st.LastRunAt.IsZero() {
		t.Fatalf("status: %+v", st)
	}
}

func TestResolverFailureOpensAndClosesTargetAnomaly(t *testing.T) {
	from, to := t0.Add(5*time.Minute), t0.Add(15*time.Minute)
	w := scenario.NewWorld(1)
	failing := w.PickNodes(0.7, 8)
	quad9 := w.Target("quad9-dns")
	h := newHarness(t, 2*time.Hour, t0.Add(40*time.Minute), nil, scenario.Effect{
		Selector:        scenario.Selector{Nodes: w.NodeIDs(failing), Targets: []uuid.UUID{quad9.ID}, From: from, To: to},
		FailProbability: 1, ErrorClass: "dns_timeout"})
	h.rebuild()
	h.run(t0, t0.Add(12*time.Minute))

	open := h.anomalies("status = 'open'")
	if len(open) != 1 {
		t.Fatalf("open anomalies = %v, want exactly the target anomaly", describe(open))
	}
	a := open[0]
	if a.ScopeType != anomaly.ScopeTarget || a.ScopeID != quad9.ID.String() || a.Kind != anomaly.KindDNSFailure || a.Dimension.Type != "dns" {
		t.Fatalf("anomaly = %s %s %s %+v", a.Kind, a.ScopeType, a.ScopeID, a.Dimension)
	}
	if a.NodesAffected != len(failing) || a.NodesObserving != 40 || a.ASNsAffected != len(scenario.ASNs(failing)) {
		t.Errorf("independence: affected %d observing %d asns %d, want %d 40 %d", a.NodesAffected, a.NodesObserving, a.ASNsAffected, len(failing), len(scenario.ASNs(failing)))
	}
	if anomaly.SeverityRank(a.Severity) < anomaly.SeverityRank(anomaly.SeverityMajor) {
		t.Errorf("severity = %s", a.Severity)
	}
	d := a.Details
	if d.Rule != "success_rate_below_baseline" || d.Baseline == nil || d.Baseline.Level != "hour_of_week" || d.Observed == nil || d.Explanation == "" {
		t.Errorf("details not explainable: %+v", d)
	}
	if d.OnsetAt == nil || !d.OnsetAt.Equal(from) {
		t.Errorf("onset = %v, want %v", d.OnsetAt, from)
	}
	if d.Impact != anomaly.ImpactOutage || d.ErrorClasses["dns_timeout"] == 0 || d.Cumulative == nil || d.Cumulative.Failed == 0 || d.Peak == nil {
		t.Errorf("details: impact %s errors %v cumulative %+v peak %+v", d.Impact, d.ErrorClasses, d.Cumulative, d.Peak)
	}
	if d.ByIPVersion["4"].Failed == 0 || d.ByIPVersion["6"].Failed == 0 {
		t.Errorf("by ip version: %+v", d.ByIPVersion)
	}

	h.run(t0.Add(12*time.Minute), t0.Add(35*time.Minute))
	all := h.anomalies("")
	for _, a := range all {
		t.Logf("%s %s detected %s closed %v rule %s: %s", a.Fingerprint, a.Severity, a.DetectedAt.Format("15:04"), a.ClosedAt, a.Details.Rule, a.Details.Explanation)
	}
	if len(all) != 1 || all[0].Status != "closed" || all[0].Details.CloseReason != anomaly.CloseRecovered {
		t.Fatalf("after recovery: %v (reason %q)", describe(all), all[0].Details.CloseReason)
	}
	// Recovered data is visible at to + watermark + recent, then the recovery window runs.
	closed := *all[0].ClosedAt
	if closed.Before(to.Add(5*time.Minute)) || closed.After(to.Add(9*time.Minute)) {
		t.Errorf("closed at %v, failure ended %v", closed, to)
	}
	t.Logf("opened %v onset %v closed %v cumulative %+v peak %+v", all[0].DetectedAt, all[0].Details.OnsetAt, closed, all[0].Details.Cumulative, all[0].Details.Peak)
	var opened, closedEv int
	for _, ev := range h.events.events {
		switch ev.Action {
		case "opened":
			opened++
		case "closed":
			closedEv++
		}
	}
	if opened != 1 || closedEv != 1 {
		t.Errorf("events: opened %d closed %d", opened, closedEv)
	}
}
