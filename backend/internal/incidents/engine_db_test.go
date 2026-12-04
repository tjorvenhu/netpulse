package incidents

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// broad is a target outage seen from 9 networks in 5 countries, enough for
// confirmation after the minimum duration.
func broad(f *fix, slug, typ string, mods ...mod) anomaly.Anomaly {
	base := []mod{outage(), seen(28, 40, 9, 12, 5, 8), inASNs(3320, 3209, 24940, 3215, 16276, 1136, 2856, 7922, 14061),
		inCountries("DE", "FR", "GB", "NL", "US"), counts(300, 420, at(1), at(5))}
	return f.targetDown(slug, typ, anomaly.SeverityMajor, append(base, mods...)...)
}

func TestEngineDiagnosticsRequestedAndFolded(t *testing.T) {
	diag := &fakeDiagnostics{}
	e, f := newEngineEnv(t, engineOptions{clickhouse: true, diag: diag})
	quad9 := f.id("quad9-dns")
	e.put(broad(f, "quad9-dns", "dns"))

	e.pass(at(5))
	inc := e.only(targetKey(quad9))
	if inc.Status != StatusInvestigating {
		t.Fatalf("status %s, want investigating after the diagnostics request", inc.Status)
	}
	if _, n := diag.count(); n != 1 {
		t.Fatalf("diagnostics requests: %d", n)
	}
	req := diag.reqs[0]
	if req.IncidentID != inc.ID || !slices.Equal(req.TargetIDs, []uuid.UUID{quad9}) || req.MaxJobs != 24 || !slices.Contains(req.Types, "dns") {
		t.Fatalf("request %+v", req)
	}
	for _, slug := range []string{"cloudflare-dns", "google-dns"} {
		if !slices.Contains(req.ComparisonTargetIDs, f.id(slug)) {
			t.Fatalf("comparison targets %s lack %s", f.names(req.ComparisonTargetIDs), slug)
		}
	}

	// The scheduler runs the jobs: Quad9 fails everywhere, the other
	// resolvers answer from the affected networks.
	job, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	only := scenario.Selector{Targets: append(append([]uuid.UUID(nil), req.TargetIDs...), req.ComparisonTargetIDs...)}
	if _, err := e.world.Write(e.ctx, e.ch, at(5), at(7), scenario.Options{Interval: time.Minute, JobID: job, NoiseFailRate: -1,
		Only: &only, Effects: []scenario.Effect{{Selector: scenario.Selector{Targets: req.TargetIDs}, FailProbability: 1}}}); err != nil {
		t.Fatal(err)
	}

	e.pass(at(7))
	inc = e.incident(inc.ID)
	d := inc.Analysis.Diagnostics
	if d == nil || d.Requests != 1 || len(d.Findings) == 0 {
		t.Fatalf("diagnostics state %+v", d)
	}
	var alt *FoldedFinding
	for i := range d.Findings {
		if d.Findings[i].Rule == "alternatives_ok" {
			alt = &d.Findings[i]
		}
	}
	if alt == nil {
		t.Fatalf("findings %+v, want alternatives_ok", d.Findings)
	}
	if !slices.Contains(inc.Analysis.Hypotheses, alt.Hypothesis) {
		t.Fatalf("hypotheses %q lack the finding %q", inc.Analysis.Hypotheses, alt.Hypothesis)
	}
	if inc.Analysis.ConfirmedCause != nil {
		t.Fatalf("a diagnosis is not a confirmed cause: %q", *inc.Analysis.ConfirmedCause)
	}
	results := len(e.evidenceOf(inc.ID, "diagnostic_result"))
	if results != len(d.Findings) || len(e.eventsOf(inc.ID, EventDiagnosis)) != len(d.Findings) {
		t.Fatalf("%d findings, %d evidence rows, %d diagnosis events", len(d.Findings), results, len(e.eventsOf(inc.ID, EventDiagnosis)))
	}
	if err := checkProse(alt.Summary, alt.Hypothesis); err != nil {
		t.Fatal(err)
	}

	// Later passes neither fold the same finding again nor ask again.
	e.pass(at(8))
	inc = e.incident(inc.ID)
	if inc.Status != StatusConfirmed {
		t.Fatalf("status %s at 12:08, want confirmed", inc.Status)
	}
	if n := len(e.evidenceOf(inc.ID, "diagnostic_result")); n != results || len(inc.Analysis.Diagnostics.Findings) != results {
		t.Fatalf("findings folded twice: %d evidence rows", n)
	}
	if calls, _ := diag.count(); calls != 1 {
		t.Fatalf("diagnostics requested %d times", calls)
	}
}

func TestEngineDiagnosticsRetryAndCaps(t *testing.T) {
	t.Run("retry after a failed request", func(t *testing.T) {
		diag := &fakeDiagnostics{}
		diag.fail(errors.New("scheduler unavailable"))
		e, f := newEngineEnv(t, engineOptions{diag: diag})
		e.put(broad(f, "quad9-dns", "dns"))
		e.pass(at(5))
		e.pass(at(6))
		inc := e.only(targetKey(f.id("quad9-dns")))
		d := inc.Analysis.Diagnostics
		if inc.Status != StatusSuspected || d == nil || d.Attempts != 2 || d.Requests != 0 || d.LastError == "" {
			t.Fatalf("after two failures: status %s, diagnostics %+v", inc.Status, d)
		}
		diag.fail(nil)
		e.pass(at(7))
		inc = e.incident(inc.ID)
		if calls, accepted := diag.count(); calls != 3 || accepted != 1 || inc.Status != StatusInvestigating {
			t.Fatalf("calls %d, accepted %d, status %s", calls, accepted, inc.Status)
		}
		// Retries are capped at three attempts.
		diag2 := &fakeDiagnostics{}
		diag2.fail(errors.New("scheduler unavailable"))
		e2, f2 := newEngineEnv(t, engineOptions{diag: diag2})
		e2.put(broad(f2, "quad9-dns", "dns"))
		for m := 5; m <= 9; m++ {
			e2.pass(at(m))
		}
		if calls, _ := diag2.count(); calls != maxDiagnosticsAttempts {
			t.Fatalf("attempts %d, want %d", calls, maxDiagnosticsAttempts)
		}
	})

	t.Run("hourly cap across incidents", func(t *testing.T) {
		diag := &fakeDiagnostics{}
		e, f := newEngineEnv(t, engineOptions{diag: diag, settings: map[string]any{"diagnostics_max_requests_per_hour": 1}})
		e.put(broad(f, "quad9-dns", "dns"))
		e.put(broad(f, "example-games", "ping"))
		e.pass(at(5))
		if len(e.incidents()) != 2 {
			t.Fatalf("incidents %v", describeIncidents(e.incidents()))
		}
		e.pass(at(6))
		if calls, _ := diag.count(); calls != 1 {
			t.Fatalf("requests %d, want 1 under the hourly cap", calls)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		diag := &fakeDiagnostics{}
		e, f := newEngineEnv(t, engineOptions{diag: diag, settings: map[string]any{"diagnostics_enabled": false}})
		e.put(broad(f, "quad9-dns", "dns"))
		e.pass(at(5))
		if calls, _ := diag.count(); calls != 0 || e.only(targetKey(f.id("quad9-dns"))).Status != StatusSuspected {
			t.Fatalf("calls %d with diagnostics disabled", calls)
		}
	})
}

func TestEngineMergesConvergingIncidents(t *testing.T) {
	e, f := newEngineEnv(t, engineOptions{settings: map[string]any{"provider_min_targets": 99}})
	eu := e.put(broad(f, "examplecloud-eu", "http"))
	e.pass(at(5))
	us := e.put(broad(f, "examplecloud-us", "http", detected(at(6))))
	e.pass(at(6))
	older := e.only(targetKey(f.id("examplecloud-eu")))
	newer := e.only(targetKey(f.id("examplecloud-us")))

	// With the default threshold both targets form one provider incident.
	e.setting("provider_min_targets", 2)
	res := e.pass(at(7))
	if res.Merged != 1 || res.Created != 0 {
		t.Fatalf("pass %+v, want one merge and no new incident", res)
	}
	survivor := e.only(providerKey("examplecloud"))
	if survivor.ID != older.ID || survivor.PublicID != older.PublicID {
		t.Fatalf("survivor %s, want the older incident %s", survivor.PublicID, older.PublicID)
	}
	if !slices.Contains(survivor.AffectedTargets, f.id("examplecloud-eu")) || !slices.Contains(survivor.AffectedTargets, f.id("examplecloud-us")) {
		t.Fatalf("survivor targets %s", f.names(survivor.AffectedTargets))
	}
	merged := e.incident(newer.ID)
	if merged.Status != StatusResolved || merged.Analysis.MergedInto != survivor.PublicID || merged.Visibility != "internal" {
		t.Fatalf("merged incident: status %s, merged into %q, visibility %s", merged.Status, merged.Analysis.MergedInto, merged.Visibility)
	}
	if e.linkedTo(eu) != survivor.ID || e.linkedTo(us) != survivor.ID {
		t.Fatal("anomalies were not moved to the surviving incident")
	}
	if len(e.eventsOf(survivor.ID, EventMerged)) != 1 || len(e.eventsOf(merged.ID, EventMerged)) != 1 {
		t.Fatalf("merged events: survivor %v, merged %v", e.eventsOf(survivor.ID, EventMerged), e.eventsOf(merged.ID, EventMerged))
	}
	if subj := e.events.subjects(merged.PublicID); len(subj) == 0 || subj[len(subj)-1] != "resolved" {
		t.Fatalf("events of the merged incident: %v", subj)
	}

	// The merged incident does not come back as a flap of its old key.
	e.pass(at(8))
	if n := len(e.incidents()); n != 2 {
		t.Fatalf("incidents after the merge: %v", describeIncidents(e.incidents()))
	}
}

func TestEngineOperatorActions(t *testing.T) {
	e, f := newEngineEnv(t, engineOptions{})
	op := e.user("operator@example.test")
	key := targetKey(f.id("quad9-dns"))
	first := e.put(broad(f, "quad9-dns", "dns"))
	e.pass(at(5))
	inc := e.only(key)

	// Confirmation by hand, before the minimum duration.
	e.clock.Set(at(6))
	if err := e.eng.Confirm(e.ctx, inc.ID, &op, "Confirmed by the provider"); err != nil {
		t.Fatal(err)
	}
	inc = e.incident(inc.ID)
	if inc.Status != StatusConfirmed || inc.ConfirmedAt == nil || !inc.ConfirmedAt.Equal(at(6)) || inc.Visibility != "public" {
		t.Fatalf("after confirm: %s confirmed %v visibility %s", inc.Status, inc.ConfirmedAt, inc.Visibility)
	}
	if err := e.eng.Confirm(e.ctx, inc.ID, &op, ""); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("second confirm: %v", err)
	}
	if err := e.eng.Confirm(e.ctx, uuid.New(), &op, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown incident: %v", err)
	}
	var actor *uuid.UUID
	if err := e.pool.QueryRow(e.ctx, `SELECT actor_user_id FROM incident_events WHERE incident_id = $1 AND kind = 'status_change'
		AND to_value = 'confirmed'`, inc.ID).Scan(&actor); err != nil || actor == nil || *actor != op {
		t.Fatalf("actor of the confirmation: %v %v", actor, err)
	}

	// A confirmed cause from the operator survives the next passes.
	if err := e.eng.SetConfirmedCause(e.ctx, inc.ID, &op, "Maintenance in the Frankfurt site", "Quad9 status page"); err != nil {
		t.Fatal(err)
	}
	e.pass(at(7))
	inc = e.incident(inc.ID)
	want := "Maintenance in the Frankfurt site (source: Quad9 status page)"
	if inc.Analysis.ConfirmedCause == nil || *inc.Analysis.ConfirmedCause != want || inc.Analysis.ConfirmedCauseSource != "operator" {
		t.Fatalf("confirmed cause %v (%s)", inc.Analysis.ConfirmedCause, inc.Analysis.ConfirmedCauseSource)
	}
	var manual []evidenceItem
	for _, it := range e.evidenceOf(inc.ID, "manual") {
		if it.Classification == "confirmed" {
			manual = append(manual, it)
		}
	}
	if len(manual) != 1 {
		t.Fatalf("manual evidence %v", e.evidence(inc.ID))
	}

	// A false positive stays closed while its anomaly is still open.
	e.clock.Set(at(8))
	if err := e.eng.MarkFalsePositive(e.ctx, inc.ID, &op, "Test traffic"); err != nil {
		t.Fatal(err)
	}
	if res := e.pass(at(9)); res.Created != 0 || res.Reopened != 0 {
		t.Fatalf("pass after false positive %+v", res)
	}
	if list := e.byKey(key); len(list) != 1 || list[0].Status != StatusFalsePositive || list[0].Analysis.ClosedBy != "operator" {
		t.Fatalf("after false positive: %v", describeIncidents(list))
	}
	if subj := e.events.subjects(inc.PublicID); subj[len(subj)-1] != "resolved" {
		t.Fatalf("events %v", subj)
	}

	// A new episode after the old anomaly closed is a new incident.
	e.end(first, at(10), anomaly.CloseRecovered)
	e.put(broad(f, "quad9-dns", "dns", detected(at(30))))
	if res := e.pass(at(30)); res.Created != 1 {
		t.Fatalf("new episode: %+v", res)
	}
	list := e.byKey(key)
	if len(list) != 2 {
		t.Fatalf("incidents %v", describeIncidents(list))
	}
	second := list[1]
	e.clock.Set(at(31))
	if err := e.eng.Resolve(e.ctx, second.ID, &op, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.eng.Resolve(e.ctx, second.ID, &op, ""); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("second resolve: %v", err)
	}
	if got := e.incident(second.ID); got.Status != StatusResolved || got.Analysis.ClosedBy != "operator" {
		t.Fatalf("after resolve: %s", got.Status)
	}
}

func TestEngineAutomaticFalsePositive(t *testing.T) {
	e, f := newEngineEnv(t, engineOptions{})
	// Two networks only: never enough for confirmation.
	a := e.put(f.targetDown("example-games", "ping", anomaly.SeverityMinor, seen(4, 40, 2, 12, 1, 8), inASNs(3320, 3209),
		inCountries("DE"), counts(30, 200, at(1), at(5))))
	e.pass(at(5))
	inc := e.only(targetKey(f.id("example-games")))
	if inc.Status != StatusSuspected || inc.Visibility != "internal" {
		t.Fatalf("status %s visibility %s (confidence %.2f), want suspected and internal", inc.Status, inc.Visibility, inc.Confidence)
	}
	e.pass(at(9))
	if inc = e.incident(inc.ID); inc.Status != StatusSuspected {
		t.Fatalf("status %s without independent networks, want suspected", inc.Status)
	}
	e.end(a, at(10), anomaly.CloseRecovered)
	res := e.pass(at(11))
	inc = e.incident(inc.ID)
	if res.FalsePositives != 1 || inc.Status != StatusFalsePositive || inc.Visibility != "internal" || inc.Analysis.ClosedBy != "" {
		t.Fatalf("pass %+v, status %s visibility %s", res, inc.Status, inc.Visibility)
	}
	for _, ev := range e.eventsOf(inc.ID, EventStatusChange) {
		if ev.To == StatusFalsePositive && ev.Public {
			t.Fatal("the automatic false positive event is public")
		}
	}
}

func TestEnginePlatformProblemFreezesInternetIncidents(t *testing.T) {
	e, f := newEngineEnv(t, engineOptions{clickhouse: true})
	key := targetKey(f.id("quad9-dns"))
	p := e.put(platformAnom("data", "ingest lag 420 s above 300 s"))
	e.put(broad(f, "quad9-dns", "dns"))
	res := e.pass(at(5))
	if !res.PlatformActive || res.Created != 1 {
		t.Fatalf("pass %+v", res)
	}
	plat := e.only(KeyPlatform)
	if plat.Category != CategoryMeasurementInfrastructure || plat.Visibility != "internal" {
		t.Fatalf("platform incident: %s %s", plat.Category, plat.Visibility)
	}
	if len(e.byKey(key)) != 0 {
		t.Fatal("an Internet incident was opened while the platform is impaired")
	}
	for _, s := range e.events.subjects(plat.PublicID) {
		if !strings.HasPrefix(s, "created") && !strings.HasPrefix(s, "updated") {
			t.Fatalf("unexpected subject %s", s)
		}
	}

	e.end(p, at(6), anomaly.CloseRecovered)
	res = e.pass(at(7))
	if res.PlatformActive || res.Created != 1 || len(e.byKey(key)) != 1 {
		t.Fatalf("after the platform recovered: %+v, incidents %v", res, describeIncidents(e.incidents()))
	}
	if s := e.snapshots(plat.ID); len(s) == 0 {
		t.Fatal("no snapshot of the platform incident")
	}
}
