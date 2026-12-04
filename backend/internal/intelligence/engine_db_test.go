package intelligence_test

import (
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

var allKinds = []intelligence.ScopeKind{intelligence.KindTarget, intelligence.KindTargetIPV, intelligence.KindTargetCountry,
	intelligence.KindTargetASN, intelligence.KindCountry, intelligence.KindASN, intelligence.KindProvider, intelligence.KindCategory,
	intelligence.KindGlobal}

func (h *harness) persisted() (rows int, builtAt time.Time) {
	h.t.Helper()
	var built *time.Time
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*), max(built_at) FROM intelligence_baselines`).Scan(&rows, &built); err != nil {
		h.t.Fatalf("persisted baselines: %v", err)
	}
	if built != nil {
		builtAt = *built
	}
	return rows, builtAt
}

// A second process on the same databases must work with the baselines the
// first one learned, without learning them again.
func TestBaselinesSurviveARestart(t *testing.T) {
	from, to := t0.Add(5*time.Minute), t0.Add(15*time.Minute)
	w := scenario.NewWorld(1)
	failing := w.PickNodes(0.7, 8)
	quad9 := w.Target("quad9-dns")
	h := newHarness(t, 2*time.Hour, t0.Add(20*time.Minute), nil, scenario.Effect{
		Selector:        scenario.Selector{Nodes: w.NodeIDs(failing), Targets: []uuid.UUID{quad9.ID}, From: from, To: to},
		FailProbability: 1, ErrorClass: "dns_timeout"})

	built := h.rebuild()
	rows, builtAt := h.persisted()
	if rows != built.Series || rows < 100 || !builtAt.Equal(t0) {
		t.Fatalf("persisted %d rows built at %v, the build reported %d series at %v", rows, builtAt, built.Series, t0)
	}
	first := h.eng.Baselines()

	newEngine := func() *intelligence.Engine {
		return intelligence.New(intelligence.Deps{Pool: h.pool, ClickHouse: h.ch, Now: h.clock.Now, Events: h.events,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}
	second := newEngine()
	if second.Baselines() != nil {
		t.Fatal("a new engine has baselines before its first pass")
	}
	h.eng = second
	h.step(t0.Add(time.Minute))

	loaded := second.Baselines()
	if loaded.Len() != built.Series || !loaded.BuiltAt.Equal(builtAt) {
		t.Fatalf("loaded %d series built at %v, want %d at %v", loaded.Len(), loaded.BuiltAt, built.Series, builtAt)
	}
	if st := second.BaselineStatus(); st.Runs != 0 {
		t.Fatalf("the second engine rebuilt the baselines (%d runs) instead of loading them", st.Runs)
	}
	cfg := second.Config()
	keys := first.Keys(allKinds...)
	if len(keys) != built.Series {
		t.Fatalf("keys of the built set: %d, want %d", len(keys), built.Series)
	}
	levels := map[string]int{}
	for _, key := range keys {
		for _, at := range []time.Time{t0, t0.Add(7 * time.Hour), t0.AddDate(0, 0, 3)} {
			a, b := first.View(key, at, t0, cfg), loaded.View(key, at, t0, cfg)
			if a.Known != b.Known || a.Success != b.Success || a.P50 != b.P50 || a.P95 != b.P95 || a.Loss != b.Loss ||
				a.VolumePerMin != b.VolumePerMin || a.WarmUp != b.WarmUp || !a.FirstSeen.Equal(b.FirstSeen) {
				t.Fatalf("%s at %s: built %+v, loaded %+v", key, at.Format("Mon 15:04"), a, b)
			}
		}
		levels[string(key.Kind)+" "+loaded.View(key, t0, t0, cfg).Success.Level.String()]++
	}
	t.Logf("%d series loaded, success level at Wednesday noon by kind: %v", loaded.Len(), levels)

	// The loaded model is what the rules compare with: the failure is judged
	// against the hour of the week, not by the rule for series without baseline.
	h.run(t0.Add(time.Minute), t0.Add(12*time.Minute))
	open := h.anomalies("status = 'open'")
	if len(open) != 1 || open[0].ScopeID != quad9.ID.String() {
		t.Fatalf("open anomalies = %v, want the resolver", describe(open))
	}
	d := open[0].Details
	if d.Rule != "success_rate_below_baseline" || d.Baseline == nil || d.Baseline.Level != "hour_of_week" || d.Baseline.Samples != 3 {
		t.Errorf("rule %q baseline %+v, want a comparison with the learned hour of the week", d.Rule, d.Baseline)
	}
	if st := second.BaselineStatus(); st.Runs != 0 {
		t.Errorf("baseline runs of the second engine = %d", st.Runs)
	}
	if n, at := h.persisted(); n != rows || !at.Equal(builtAt) {
		t.Errorf("persisted baselines changed: %d rows built at %v", n, at)
	}

	// A row that cannot be decoded costs that one series, not the start.
	broken := intelligence.SeriesKey{Kind: intelligence.KindTarget, TargetID: quad9.ID, Type: "dns"}
	if _, err := h.pool.Exec(h.ctx, `UPDATE intelligence_baselines SET model = '\x7f00'::bytea WHERE series_key = $1`, broken.String()); err != nil {
		t.Fatal(err)
	}
	third := newEngine()
	h.eng = third
	h.step(t0.Add(13 * time.Minute))
	got := third.Baselines()
	if got.Len() != built.Series-1 {
		t.Fatalf("with one broken row: %d series, want %d", got.Len(), built.Series-1)
	}
	if v := got.View(broken, t0, t0, cfg); v.Known || !v.WarmUp {
		t.Errorf("the broken series must be unknown and in warm-up: %+v", v)
	}
}

// An anomaly of the routing observatory has no family in its details. The
// engine must leave it open and untouched: it has no signal for it.
func TestForeignAnomaliesAreLeftAlone(t *testing.T) {
	h := newHarness(t, 2*time.Hour, t0.Add(20*time.Minute), nil)
	h.rebuild()
	id := uuid.Must(uuid.NewV7())
	details := `{"summary":"AS64500 announces 192.0.2.0/24","peers_seen":12,"rpki_status":"invalid"}`
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id, severity, fingerprint, details)
		VALUES ($1, $2, $2, $2, 'bgp_origin_change', 'peers_seeing_new_origin', 'prefix', '192.0.2.0/24', 'moderate',
		        'bgp_origin_change|192.0.2.0/24|64500', $3::jsonb)`, id, t0, details); err != nil {
		t.Fatal(err)
	}
	h.run(t0.Add(time.Minute), t0.Add(12*time.Minute))
	var status string
	var got map[string]any
	if err := h.pool.QueryRow(h.ctx, `SELECT status, details FROM anomalies WHERE id = $1`, id).Scan(&status, &got); err != nil {
		t.Fatal(err)
	}
	if status != "open" || got["summary"] != "AS64500 announces 192.0.2.0/24" || got["rpki_status"] != "invalid" {
		t.Fatalf("routing anomaly after the passes: status %q, details %v", status, got)
	}
}

// The signals that do not come from the rollups, end to end: nodes of one
// network going offline together, a burst of new AS paths to one target, a
// notable routing event for the network of a target and an unresolved status
// page event.
func TestCorroboratingSignals(t *testing.T) {
	h := newHarness(t, 2*time.Hour, t0.Add(20*time.Minute), nil)
	w := h.world
	quad9 := w.Target("quad9-dns")
	quad9Provider := w.Provider("quad9")

	// Traceroutes: three days of the usual paths, then every node reaches
	// Quad9 over a transit network that was never seen before.
	shift := t0.Add(-5 * time.Minute)
	only := scenario.Selector{Targets: []uuid.UUID{quad9.ID}}
	if _, err := w.WriteTraceroutes(h.ctx, h.ch, t0.AddDate(0, 0, -3), shift, time.Hour, uuid.Nil, nil, only); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteTraceroutes(h.ctx, h.ch, shift, t0.Add(10*time.Minute), time.Minute, uuid.Nil,
		func(n *scenario.Node, tg *scenario.Target, _ uint8, _ time.Time) []uint32 {
			return []uint32{n.ASN, 6939, tg.ASN}
		}, only); err != nil {
		t.Fatal(err)
	}

	// Routing: the prefix of the resolver is announced by another network.
	if err := h.ch.Exec(h.ctx, fmt.Sprintf(`INSERT INTO routing_notable
			(at, kind, prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen, rpki, severity, summary, details)
		VALUES (toDateTime64(%d, 3, 'UTC'), 'origin_change', '9.9.9.0/24', 4, 65550, %d, [1299, 65550], ['rrc00'], 42, 'invalid', 'major',
			'Origin of 9.9.9.0/24 changed', '{}')`, t0.Add(-2*time.Minute).Unix(), quad9.ASN)); err != nil {
		t.Fatal(err)
	}
	// An event of a network nobody here measures from or to must not show up.
	if err := h.ch.Exec(h.ctx, fmt.Sprintf(`INSERT INTO routing_notable
			(at, kind, prefix, ip_version, origin_asn, previous_origin_asn, as_path, collectors, peers_seen, rpki, severity, summary, details)
		VALUES (toDateTime64(%d, 3, 'UTC'), 'origin_change', '192.0.2.0/24', 4, 65551, 65552, [1299, 65551], ['rrc00'], 42, 'unknown', 'minor',
			'Origin of 192.0.2.0/24 changed', '{}')`, t0.Add(-2*time.Minute).Unix())); err != nil {
		t.Fatal(err)
	}

	// Status page: Quad9 reports an unresolved event, Cloudflare a resolved one.
	eventID := uuid.Must(uuid.NewV7())
	started := t0.Add(-10 * time.Minute)
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO external_status_events (id, provider_id, external_id, title, status, impact, url, started_at, updated_at)
		VALUES ($1, $2, 'q9-4711', 'Elevated resolution errors', 'investigating', 'major', 'https://status.quad9.test/4711', $3, $4)`,
		eventID, quad9Provider.ID, started, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO external_status_events (id, provider_id, external_id, title, status, started_at, resolved_at, updated_at)
		VALUES ($1, $2, 'cf-1', 'Old event', 'resolved', $3, $4, $4)`,
		uuid.Must(uuid.NewV7()), w.Provider("cloudflare").ID, started, t0.Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Dropout: three of the four nodes of AS2856 go offline together.
	bt := w.NodesInASN(2856)
	if len(bt) != 4 {
		t.Fatalf("AS2856 has %d nodes in the default world", len(bt))
	}
	if err := w.SetNodeStatus(h.ctx, h.pool, w.NodeIDs(bt[:3]), "offline", t0.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	h.rebuild()
	first := h.step(t0.Add(time.Minute))
	if first.Paused {
		t.Fatalf("three offline nodes paused the detectors: %v", first.PausedReasons)
	}
	// The routing event and the status page event are facts, they open at once.
	// The dropout and the path burst need a second pass.
	if as := h.anomalies("status = 'open'"); len(as) != 2 {
		t.Fatalf("after the first pass: %v, want the routing and the status page anomaly", describe(as))
	}
	h.run(t0.Add(time.Minute), t0.Add(3*time.Minute))

	open := h.anomalies("status = 'open'")
	byKind := map[string]anomaly.Anomaly{}
	for _, a := range open {
		byKind[a.Kind] = a
	}
	if len(open) != 4 || len(byKind) != 4 {
		t.Fatalf("open anomalies = %v, want one each of dropout, path change, routing and status page", describe(open))
	}

	if a, ok := byKind[anomaly.KindNodeDropout]; !ok {
		t.Errorf("no dropout anomaly")
	} else {
		d := a.Details
		if a.ScopeType != anomaly.ScopeASN || a.ScopeID != "2856" || a.Severity != anomaly.SeverityMinor || d.Family != anomaly.FamilyDropout ||
			d.Dropout == nil || d.Dropout.NodesOffline != 3 || d.Dropout.NodesTotal != 4 || d.OnsetAt == nil || !d.OnsetAt.Equal(t0.Add(-time.Minute)) || d.Explanation == "" {
			t.Errorf("dropout: %s %s %s %+v onset %v", a.ScopeType, a.ScopeID, a.Severity, d.Dropout, d.OnsetAt)
		}
	}
	if a, ok := byKind[anomaly.KindPathChange]; !ok {
		t.Errorf("no path change anomaly")
	} else {
		d := a.Details
		if a.ScopeType != anomaly.ScopeTarget || a.ScopeID != quad9.ID.String() || a.Severity != anomaly.SeverityInformational || d.Family != anomaly.FamilyPath ||
			d.Path == nil || d.Path.PairsChanged < 40 || d.Path.PairsChanged != d.Path.PairsObserved || a.ASNsAffected != 12 || d.Explanation == "" {
			t.Errorf("path change: %s %s %s %+v networks %d", a.ScopeType, a.ScopeID, a.Severity, d.Path, a.ASNsAffected)
		}
	}
	if a, ok := byKind[anomaly.KindBGPOriginChange]; !ok {
		t.Errorf("no routing anomaly")
	} else {
		d := a.Details
		if a.ScopeType != anomaly.ScopePrefix || a.ScopeID != "9.9.9.0/24" || a.Severity != anomaly.SeverityInformational || d.Family != anomaly.FamilyRouting ||
			d.Routing == nil || d.Routing.OriginASN != 65550 || d.Routing.PreviousOriginASN != quad9.ASN || d.Routing.RPKI != "invalid" || d.Routing.PeersSeen != 42 ||
			len(d.Routing.RelatedTargets) != 1 || d.Routing.RelatedTargets[0] != quad9.ID.String() || d.Routing.Events != 1 {
			t.Errorf("routing: %s %s %s %+v", a.ScopeType, a.ScopeID, a.Severity, d.Routing)
		}
		if !a.DetectedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("routing anomaly detected at %v, want the first pass", a.DetectedAt)
		}
	}
	if a, ok := byKind[anomaly.KindExternalStatus]; !ok {
		t.Errorf("no status page anomaly")
	} else {
		d := a.Details
		if a.ScopeType != anomaly.ScopeProvider || a.ScopeID != "quad9" || a.Dimension.Ref != "q9-4711" || a.Severity != anomaly.SeverityInformational ||
			d.Family != anomaly.FamilyExternal || d.External == nil || d.External.EventID != eventID.String() || d.External.Title != "Elevated resolution errors" ||
			d.External.Status != "investigating" || d.OnsetAt == nil || !d.OnsetAt.Equal(started) {
			t.Errorf("status page: %s %s %+v %s %+v", a.ScopeType, a.ScopeID, a.Dimension, a.Severity, d.External)
		}
	}

	// The provider resolves its event and the nodes come back. Both anomalies
	// close after the recovery window, as events that are over, not as recoveries.
	if _, err := h.pool.Exec(h.ctx, `UPDATE external_status_events SET resolved_at = $2, status = 'resolved', updated_at = $2 WHERE id = $1`,
		eventID, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := w.SetNodeStatus(h.ctx, h.pool, w.NodeIDs(bt[:3]), "online", t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.run(t0.Add(3*time.Minute), t0.Add(8*time.Minute))
	closed := h.anomalies("status = 'closed'")
	if len(closed) != 2 {
		t.Fatalf("closed anomalies = %v, want the dropout and the status page event", describe(closed))
	}
	for _, a := range closed {
		if a.Kind != anomaly.KindNodeDropout && a.Kind != anomaly.KindExternalStatus {
			t.Errorf("closed: %s", a.Kind)
		}
		if a.Details.CloseReason != anomaly.CloseEventOver || a.ClosedAt == nil || !a.ClosedAt.Equal(t0.Add(7*time.Minute)) {
			t.Errorf("%s closed at %v with reason %q, want 12:07 and %q", a.Kind, a.ClosedAt, a.Details.CloseReason, anomaly.CloseEventOver)
		}
	}
	if still := h.anomalies("status = 'open'"); len(still) != 2 {
		t.Errorf("still open = %v, want the routing event and the path change", describe(still))
	}
}
