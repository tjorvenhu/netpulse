package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// The measurement poll reads the results the ingest worker sampled on the bus
// back by ID and names their node and target.
func TestMeasurementPollReadsSampledResults(t *testing.T) {
	e := newEnv(t, withWorld())
	ctx := context.Background()
	rows, err := e.ch.Query(ctx, `SELECT result_id, started_at FROM measurements ORDER BY started_at DESC LIMIT 3`)
	if err != nil {
		t.Fatal(err)
	}
	samples := &sampledResults{}
	want := map[string]bool{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		want[id.String()] = true
		msg, _ := json.Marshal(map[string]any{"at": at, "result_id": id.String(), "node_id": uuid.NewString()})
		samples.add("np.events.measurement", msg)
	}
	rows.Close()
	if len(want) != 3 {
		t.Fatalf("fixture has %d measurements", len(want))
	}
	samples.add("np.events.measurement", []byte(`{"result_id":"not a uuid","at":"2026-01-01T00:00:00Z"}`))
	samples.add("np.events.measurement", []byte(`not json`))

	events, err := e.api.pollMeasurements(samples)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("%d events for 3 sampled results", len(events))
	}
	for _, ev := range events {
		var row contract.MeasurementRow
		if err := json.Unmarshal(ev.Data, &row); err != nil {
			t.Fatal(err)
		}
		if ev.Type != "measurement" || !ev.Internal || !want[row.ResultID] || row.Node.Name == "" || row.Target.Name == "" {
			t.Errorf("event %s internal=%v: %+v", ev.Type, ev.Internal, row)
		}
	}
	if ids, _ := samples.take(); len(ids) != 0 {
		t.Fatal("the poll did not take the samples")
	}
}

func TestSampledResultsKeepsTheNewest(t *testing.T) {
	s := &sampledResults{}
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	var last uuid.UUID
	for i := range measurementSampleMax + 5 {
		last = uuid.New()
		s.add("", []byte(fmt.Sprintf(`{"at":%q,"result_id":%q}`, base.Add(time.Duration(i)*time.Second).Format(time.RFC3339), last)))
	}
	ids, from := s.take()
	if len(ids) != measurementSampleMax || ids[len(ids)-1] != last || !from.Equal(base) {
		t.Fatalf("%d ids, last %v, from %v", len(ids), ids[len(ids)-1], from)
	}
}
