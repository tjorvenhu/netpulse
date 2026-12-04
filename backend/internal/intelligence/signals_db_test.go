package intelligence_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// Signals of external observatories become informational anomalies of the
// network or the country they name, when nodes or targets are there. They
// open at once and close as events that are over.
func TestExternalSignals(t *testing.T) {
	h := newHarness(t, 30*time.Minute, t0.Add(45*time.Minute), nil)
	source := func(id string, enabled bool, success time.Time) {
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO external_sources (id, name, kind, license, attribution, enabled, last_success_at)
			VALUES ($1, $2, 'outage', 'test license', 'Signals from '||$2, $3, $4)`, id, "Source "+id, enabled, success); err != nil {
			t.Fatal(err)
		}
	}
	source("ioda", true, t0.Add(-30*time.Minute))
	source("off", false, t0.Add(-30*time.Minute))
	source("stale", true, t0.AddDate(0, 0, -10))

	started := t0.Add(-15 * time.Minute)
	signal := func(src, ext, scope, country string, asn int64, start time.Time, end *time.Time) uuid.UUID {
		id := uuid.Must(uuid.NewV7())
		var cc *string
		if country != "" {
			cc = &country
		}
		var as *int64
		if asn != 0 {
			as = &asn
		}
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO external_signals (id, source_id, external_id, signal_type, scope_type, scope_code,
				country, asn, title, status, datasource, score, started_at, ended_at, url, license, attribution)
			VALUES ($1, $2, $3, 'outage', $4, '', $5, $6, 'Outage', 'VERIFIED', 'bgp', 42.5, $7, $8, 'https://example.test/'||$3,
				'test license', 'Signals from '||$2)`, id, src, ext, scope, cc, as, start, end); err != nil {
			t.Fatal(err)
		}
		return id
	}
	bt := signal("ioda", "as2856", "asn", "", 2856, started, nil)     // nodes in AS2856
	gb := signal("ioda", "gb", "country", "GB", 0, started, nil)      // nodes in GB
	signal("ioda", "nobody", "asn", "", 64511, started, nil)          // no node, no target
	signal("ioda", "nowhere", "country", "IS", 0, started, nil)       // no node in Iceland
	signal("ioda", "future", "asn", "", 3320, t0.Add(time.Hour), nil) // not started
	old := t0.Add(-2 * time.Hour)
	signal("ioda", "ended", "asn", "", 3320, t0.Add(-3*time.Hour), &old) // ended before the grace
	signal("off", "disabled", "asn", "", 3320, started, nil)             // source switched off
	signal("stale", "stale", "asn", "", 3320, started, nil)              // source has not synced for days
	signal("ioda", "global", "global", "", 0, started, nil)              // nothing to compare with

	h.rebuild()
	h.step(t0.Add(time.Minute))
	open := h.anomalies("status = 'open' AND kind = 'external_signal'")
	if len(open) != 2 {
		t.Fatalf("open signal anomalies = %v, want AS2856 and GB", describe(open))
	}
	for _, a := range open {
		d := a.Details
		s := d.ExternalSignal
		if s == nil || d.Family != anomaly.FamilyExternal || a.Severity != anomaly.SeverityInformational || d.Rule != "external_observatory_signal" ||
			s.License != "test license" || s.Attribution != "Signals from ioda" || s.SourceName != "Source ioda" ||
			d.OnsetAt == nil || !d.OnsetAt.Equal(started) || d.Explanation == "" || a.Observed == nil || *a.Observed != 42.5 {
			t.Errorf("signal anomaly %s: %+v %+v", a.Fingerprint, d, s)
			continue
		}
		switch {
		case a.ScopeType == anomaly.ScopeASN && a.ScopeID == "2856":
			if a.Dimension.Ref != bt.String() || s.ASN != 2856 {
				t.Errorf("AS2856: ref %s asn %d", a.Dimension.Ref, s.ASN)
			}
		case a.ScopeType == anomaly.ScopeCountry && a.ScopeID == "GB":
			if a.Dimension.Ref != gb.String() || s.Country != "GB" {
				t.Errorf("GB: ref %s country %s", a.Dimension.Ref, s.Country)
			}
		default:
			t.Errorf("unexpected scope %s %s", a.ScopeType, a.ScopeID)
		}
		if a.IsCorroborating() != true {
			t.Errorf("%s is not corroborating", a.Fingerprint)
		}
	}

	// The source ends the AS2856 signal. It stays for the grace period, so it
	// can still support an incident it overlapped, then closes as an event
	// that is over.
	end := t0.Add(2 * time.Minute)
	if _, err := h.pool.Exec(h.ctx, `UPDATE external_signals SET ended_at = $2 WHERE id = $1`, bt, end); err != nil {
		t.Fatal(err)
	}
	h.run(t0.Add(time.Minute), t0.Add(20*time.Minute))
	if n := len(h.anomalies("status = 'open' AND kind = 'external_signal'")); n != 2 {
		t.Fatalf("within the grace period %d signal anomalies are open, want 2", n)
	}
	h.run(t0.Add(20*time.Minute), t0.Add(40*time.Minute))
	closed := h.anomalies("status = 'closed' AND kind = 'external_signal'")
	if len(closed) != 1 || closed[0].ScopeID != "2856" || closed[0].Details.CloseReason != anomaly.CloseEventOver {
		t.Fatalf("closed = %v, want AS2856 as event_over", describe(closed))
	}
	if still := h.anomalies("status = 'open' AND kind = 'external_signal'"); len(still) != 1 || still[0].ScopeID != "GB" {
		t.Errorf("still open = %v, want GB", describe(still))
	}
}
