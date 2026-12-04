package adminapi

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

func TestNodeHistory(t *testing.T) {
	e := newEnv(t, withWorld())
	id := e.world.Nodes[0].ID
	e.exec(`DELETE FROM node_networks WHERE node_id = $1`, id)
	e.exec(`DELETE FROM node_locations WHERE node_id = $1`, id)
	var netIDs, locIDs []string
	for i := range 5 {
		at := e.now.Add(-time.Duration(i) * time.Hour)
		nid, lid := platform.NewID(), platform.NewID()
		netIDs, locIDs = append(netIDs, nid.String()), append(locIDs, lid.String())
		e.exec(`INSERT INTO node_networks (id, node_id, observed_at, ip_version, ip, prefix, asn, as_name, network_type, source)
			VALUES ($1, $2, $3, 4, '185.1.2.3', '185.1.2.0/24', 3320, 'DTAG', 'RES', 'geoip')`, nid, id, at)
		e.exec(`INSERT INTO node_locations (id, node_id, observed_at, country, continent, city, latitude, longitude, accuracy_km, confidence, source)
			VALUES ($1, $2, $3, 'DE', 'EU', 'Frankfurt', 50.11, 8.68, 20, 0.8, 'dbip')`, lid, id, at)
	}
	// Another node's rows stay out.
	e.exec(`INSERT INTO node_networks (id, node_id, ip_version, ip) VALUES ($1, $2, 6, '2001:db8::1')`, platform.NewID(), e.world.Nodes[1].ID)

	var nets []NodeNetworkObservation
	e.get("/nodes/"+id.String()+"/networks").data(t, &nets)
	if len(nets) != 5 || nets[0].ID != netIDs[0] || nets[0].IP != "185.1.2.3" || nets[0].Prefix == nil || *nets[0].Prefix != "185.1.2.0/24" ||
		nets[0].ASN == nil || *nets[0].ASN != 3320 || nets[0].NetworkType != "RES" || nets[0].IPVersion != 4 {
		t.Fatalf("networks: %+v", nets)
	}
	var locs []NodeLocationObservation
	e.get("/nodes/"+id.String()+"/locations").data(t, &locs)
	if len(locs) != 5 || locs[0].ID != locIDs[0] || locs[0].City != "Frankfurt" || locs[0].Country == nil || *locs[0].Country != "DE" ||
		locs[0].Latitude == nil || locs[0].AccuracyKm == nil || *locs[0].AccuracyKm != 20 || locs[0].Confidence < 0.79 {
		t.Fatalf("locations: %+v", locs)
	}

	for _, kind := range []struct {
		path string
		want []string
	}{{"networks", netIDs}, {"locations", locIDs}} {
		var walked []string
		for cursor, pages := "", 0; ; pages++ {
			var page []struct {
				ID string `json:"id"`
			}
			res := e.get("/nodes/" + id.String() + "/" + kind.path + "?limit=2&cursor=" + cursor)
			res.data(t, &page)
			for _, p := range page {
				walked = append(walked, p.ID)
			}
			if cursor, _ = res.page(t); cursor == "" {
				break
			}
			if pages > 10 {
				t.Fatal("the cursor does not end")
			}
		}
		if !slices.Equal(walked, kind.want) {
			t.Errorf("%s cursor walk: %v, want %v", kind.path, walked, kind.want)
		}
	}

	for path, status := range map[string]int{
		"/nodes/" + uuid.NewString() + "/networks": 404, "/nodes/nope/locations": 404, "/nodes/" + id.String() + "/networks?cursor=nope": 400,
	} {
		if res := e.do("GET", path, auth.RoleAnalyst, nil); res.status != status {
			t.Errorf("GET %s: %d, want %d", path, res.status, status)
		}
	}
}
