package routing

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

// A restarted process adopts its own open anomalies, not the ones of the
// intelligence engine that share a kind but carry details.family.
func TestLoadOpenFindingsSkipsIntelligenceRows(t *testing.T) {
	pg := testdb.Postgres(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	insert := func(fp, details string) {
		t.Helper()
		if _, err := pg.Exec(ctx, `
			INSERT INTO anomalies (id, detected_at, window_start, window_end, kind, scope_type, scope_id, fingerprint, details)
			VALUES ($1, $2, $2, $2, 'bgp_origin_change', 'prefix', '192.0.2.0/24', $3, $4::jsonb)`,
			uuid.Must(uuid.NewV7()), at, fp, details); err != nil {
			t.Fatal(err)
		}
	}
	insert("bgp_origin_change|192.0.2.0/24|64500", `{"summary":"origin change"}`)
	insert("routing|prefix|192.0.2.0/24|ref=origin_change", `{"family":"routing"}`)

	got, err := loadOpenFindings(ctx, pg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Fingerprint != "bgp_origin_change|192.0.2.0/24|64500" {
		t.Fatalf("adopted = %+v, want only the routing row", got)
	}
}
