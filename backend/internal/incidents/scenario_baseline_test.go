package incidents

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/incidents/scenario"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/stats"
)

// Scenario 11: a confirmed outage in the past is left out of the baseline.
// The resolver failed on the last two Wednesdays around noon. Without the
// exclusion that failure would be the normal state of Wednesday noon, and the
// same failure today would go unnoticed.
func TestScenarioPastOutageExcludedFromBaseline(t *testing.T) {
	past := [][2]time.Time{
		{t0.AddDate(0, 0, -7).Add(-time.Hour), t0.AddDate(0, 0, -7).Add(2 * time.Hour)},
		{t0.AddDate(0, 0, -14).Add(-time.Hour), t0.AddDate(0, 0, -14).Add(2 * time.Hour)},
	}
	var quad9 *scenario.Target
	e := newEnv(t, envOptions{denseTo: at(25), effects: func(w *scenario.World) []scenario.Effect {
		quad9 = w.Target("quad9-dns")
		sel := func(from, to time.Time) scenario.Selector {
			return scenario.Selector{Targets: []uuid.UUID{quad9.ID}, From: from, To: to}
		}
		out := []scenario.Effect{{Selector: sel(at(5), at(20)), FailProbability: 0.6, ErrorClass: "dns_timeout"}}
		for _, p := range past {
			out = append(out, scenario.Effect{Selector: sel(p[0], p[1]), FailProbability: 0.6, ErrorClass: "dns_timeout"})
		}
		return out
	}})
	key := intelligence.SeriesKey{Kind: intelligence.KindTarget, TargetID: quad9.ID, Type: "dns"}
	view := func() intelligence.SeriesBaseline {
		return e.det.Baselines().View(key, t0, t0, e.det.Config())
	}

	// Control: nobody recorded the past outages, so they poison the baseline.
	if res := e.rebuild(); res.Excluded != 0 {
		t.Fatalf("excluded buckets without incidents: %d", res.Excluded)
	}
	poisoned := view()
	if !poisoned.Success.OK() || poisoned.Success.Location > 0.6 || poisoned.Success.Level != stats.LevelHourOfWeek {
		t.Fatalf("control: baseline %+v, want the outage level of about 0.4 at hour of week", poisoned.Success)
	}

	// The same history with the two outages recorded as confirmed incidents.
	for i, p := range past {
		confirmed := p[0].Add(10 * time.Minute)
		id, err := uuid.NewV7()
		if err != nil {
			t.Fatal(err)
		}
		inc := &Incident{ID: id, PublicID: fmt.Sprintf("NP-2026-9%05d", i), Title: "DNS resolver Quad9: queries failing",
			Category: CategoryDNSResolverOutage, Status: StatusResolved, Severity: anomaly.SeverityMajor, Impact: anomaly.ImpactOutage,
			Confidence: 0.8, Visibility: "public", Origin: "automatic", StartedAt: p[0], DetectedAt: p[0].Add(4 * time.Minute),
			ConfirmedAt: &confirmed, ResolvedAt: &p[1], UpdatedAt: p[1], AffectedTargets: []uuid.UUID{quad9.ID},
			AffectedProviders: []string{"quad9"}, CorrelationKey: targetKey(quad9.ID)}
		inc.Analysis.normalize()
		if err := e.eng.inTx(e.ctx, func(tx pgx.Tx) error { return insertIncident(e.ctx, tx, inc) }); err != nil {
			t.Fatal(err)
		}
	}
	res := e.rebuild()
	if res.Excluded == 0 {
		t.Fatalf("no history bucket was excluded: %+v", res)
	}
	clean := view()
	if !clean.Success.OK() || clean.Success.Location < 0.95 {
		t.Fatalf("baseline with exclusions %+v, want the normal level", clean.Success)
	}
	t.Logf("baseline success rate at Wednesday noon: %.3f (%s, %d samples) without exclusions, %.3f (%s, %d samples) with %d buckets excluded",
		poisoned.Success.Location, poisoned.Success.Level, poisoned.Success.N, clean.Success.Location, clean.Success.Level, clean.Success.N, res.Excluded)

	// The failure comes back today and is detected.
	e.run(t0, at(18), nil)
	var today []*Incident
	for _, i := range e.incidents() {
		if i.DetectedAt.After(t0) {
			today = append(today, i)
		}
	}
	if len(today) != 1 || today[0].CorrelationKey != targetKey(quad9.ID) || today[0].Category != CategoryDNSResolverOutage {
		e.logState("12:18")
		t.Fatalf("incidents today: %v", describeIncidents(today))
	}
}
