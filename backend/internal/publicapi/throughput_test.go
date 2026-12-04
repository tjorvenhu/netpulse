package publicapi

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestExploreThroughput: the throughput metrics are the median Mbit/s of the
// successful tests of quality 50 or more, and are withheld when the tests of
// the group come from too few nodes or networks, whatever the other
// measurements of the group are.
func TestExploreThroughput(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	at := e.now.Add(-time.Hour)
	type test struct {
		country   string
		asn       uint32
		direction string
		mbps      *float64
		success   uint8
		quality   uint8
	}
	f := func(v float64) *float64 { return &v }
	nodeA, nodeB, nodeC, nodeD := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	nodes := map[int]uuid.UUID{0: nodeA, 1: nodeB, 2: nodeC, 3: nodeD, 4: nodeA, 5: nodeA, 6: nodeA, 7: nodeD}
	tests := []test{
		{"DE", 3320, "download", f(100), 1, 100},
		{"DE", 3320, "download", f(200), 1, 100},
		{"DE", 6805, "download", f(300), 1, 100},
		{"US", 7922, "download", f(50), 1, 100},
		{"DE", 3320, "upload", f(40), 1, 100},
		{"DE", 3320, "download", f(9999), 1, 10},
		{"DE", 3320, "download", nil, 0, 100},
		{"US", 7922, "upload", f(20), 1, 100},
	}
	for i, x := range tests {
		if err := e.ch.Exec(ctx, `INSERT INTO throughputs (result_id, node_id, target_id, started_at, received_at, ip_version, success, direction,
			http_version, streams, bytes, transfer_ms, mbps, node_country, node_asn, node_network_type, node_trust, quality)
			VALUES (?, ?, ?, ?, ?, 4, ?, ?, '2', 1, 26214400, 2000, ?, ?, ?, 'RES', 'trusted', ?)`,
			uuid.New(), nodes[i], uuid.New(), at, at, x.success, x.direction, x.mbps, x.country, x.asn, x.quality); err != nil {
			t.Fatalf("insert throughput: %v", err)
		}
	}
	_, h := e.api(t, nil)
	values := func(target string) map[string]map[string]*float64 {
		t.Helper()
		ex, _ := get[ExploreResult](t, h, path(target))
		out := map[string]map[string]*float64{}
		for _, r := range ex.Rows {
			key := ""
			if r.Country != nil {
				key = *r.Country
			}
			if r.Time != nil && !r.Time.IsZero() {
				key += "@" + r.Time.UTC().Format(time.RFC3339)
			}
			out[key] = r.Values
		}
		return out
	}
	num := func(v *float64) any {
		if v == nil {
			return nil
		}
		return *v
	}

	byCountry := values("/measurements?group_by=country&metric=measurements,throughput_mbps,throughput_upload_mbps")
	de, us := byCountry["DE"], byCountry["US"]
	if de == nil || us == nil {
		t.Fatalf("rows = %v", byCountry)
	}
	if v := de["throughput_mbps"]; v == nil || *v != 200 {
		t.Errorf("DE download = %v, want the median 200 of three nodes in two networks", num(v))
	}
	if v := de["throughput_upload_mbps"]; v != nil {
		t.Errorf("DE upload = %v, want null: one node", *v)
	}
	if v := us["throughput_mbps"]; v != nil {
		t.Errorf("US download = %v, want null: one node, although the country has enough other measurements", *v)
	}
	if de["measurements"] == nil {
		t.Error("the other metrics of the row are gone")
	}

	all := values("/measurements?metric=throughput_mbps,throughput_upload_mbps")[""]
	if v := all["throughput_mbps"]; v == nil || *v != 200 {
		t.Errorf("overall download = %v, want 200", num(v))
	}
	if v := all["throughput_upload_mbps"]; v != nil {
		t.Errorf("overall upload = %v, want null: two nodes", *v)
	}

	if v := values("/measurements?metric=throughput_mbps&type=dns")[""]["throughput_mbps"]; v != nil {
		t.Errorf("throughput with type=dns = %v, want null", *v)
	}

	found := false
	for key, v := range values("/measurements?group_by=time,country&metric=throughput_mbps&range=24h") {
		if v["throughput_mbps"] == nil {
			continue
		}
		if key[:2] != "DE" || *v["throughput_mbps"] != 200 {
			t.Errorf("series value %s = %v", key, *v["throughput_mbps"])
		}
		found = true
	}
	if !found {
		t.Error("no throughput value over time")
	}
}
