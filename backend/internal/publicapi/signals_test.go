package publicapi

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/chq/testworld"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// External signals linked to an incident are served with source, license
// and attribution. A signal of a source that is switched off, or one without
// attribution, is left out, and so is the evidence that names it.
func testIncidentSignals(t *testing.T, e *env) {
	ctx := context.Background()
	var main testworld.Incident
	for _, inc := range e.world.Incidents {
		if inc.Visibility != "internal" && inc.Status == "confirmed" {
			main = inc
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO external_sources (id, name, kind, license, license_url, attribution, enabled) VALUES
		('ioda', 'IODA', 'outage', 'test terms', 'https://ioda.example/terms', 'Outage signals from IODA', true),
		('cloudflare_radar', 'Cloudflare Radar', 'outage', 'CC BY-NC 4.0', '', 'Source: Cloudflare Radar (CC BY-NC 4.0)', false)`)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM incident_evidence WHERE data ? 'signal_id'`)
		_, _ = e.pool.Exec(ctx, `DELETE FROM external_sources WHERE id IN ('ioda', 'cloudflare_radar')`)
	})
	signal := func(source, asn, attribution string) {
		id := uuid.Must(uuid.NewV7())
		exec(`INSERT INTO external_signals (id, source_id, external_id, signal_type, scope_type, scope_name, asn, title, status,
				started_at, url, license, attribution)
			VALUES ($1, $2, $3, 'outage', 'asn', 'Example network', $4, '', 'VERIFIED', $5, $6, 'test terms', $7)`,
			id, source, asn, asnNumber(asn), e.now.Add(-2*time.Hour), "https://ioda.example/asn/"+asn, attribution)
		exec(`INSERT INTO incident_evidence (id, incident_id, kind, classification, summary, data)
			VALUES ($1, $2, 'external_status', 'observation', $3, jsonb_build_object('anomaly_kind', 'external_signal', 'signal_id', $4::text,
				'license', 'test terms', 'attribution', $5::text))`,
			uuid.Must(uuid.NewV7()), main.ID, "A source reports an outage for AS"+asn+".", id.String(), attribution)
	}
	signal("ioda", "64500", "Outage signals from IODA")
	signal("ioda", "64501", "")                                                    // no attribution
	signal("cloudflare_radar", "64502", "Source: Cloudflare Radar (CC BY-NC 4.0)") // source switched off

	_, h := e.api(t, nil)
	d, _ := get[contract.IncidentDetail](t, h, path("/incidents/"+main.PublicID))
	if len(d.ExternalSignals) != 1 {
		t.Fatalf("external signals = %+v, want the one of IODA with attribution", d.ExternalSignals)
	}
	x := d.ExternalSignals[0]
	if x.Source != "IODA" || x.SourceID != "ioda" || x.ASN == nil || *x.ASN != 64500 || x.Attribution != "Outage signals from IODA" ||
		x.License != "test terms" || x.LicenseURL != "https://ioda.example/terms" || x.EndedAt != nil || x.URL != "https://ioda.example/asn/64500" {
		t.Errorf("signal = %+v", x)
	}
	var shown []string
	for _, ev := range d.Evidence {
		if strings.HasPrefix(ev.Summary, "A source reports") {
			shown = append(shown, ev.Summary)
		}
		if strings.Contains(string(ev.Data), "attribution") || strings.Contains(string(ev.Data), "signal_id") {
			t.Errorf("evidence data passes strings on: %s", ev.Data)
		}
	}
	if len(shown) != 1 || shown[0] != "A source reports an outage for AS64500." {
		t.Errorf("signal evidence = %v, want only the one that may be shown", shown)
	}
}

func asnNumber(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		panic(err)
	}
	return n
}
