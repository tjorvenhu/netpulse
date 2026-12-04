package community

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

func TestGroupsOfOne(t *testing.T) {
	own := []listedNode{
		{country: "IS", asn: 64500, asName: "Iceland Net", operator: "u:me"},
		{country: "DE", asn: 3320, asName: "Telekom", operator: "u:me"},
		{country: "DE", asn: 64501, asName: "Small DE", operator: "o:my-org"},
		{country: "", asn: 0, operator: "u:me"},
	}
	tests := []struct {
		name      string
		fleet     []privacy.Node
		countries []string
		networks  []int64
	}{
		{"alone everywhere", nil, []string{"DE", "IS"}, []int64{3320, 64500, 64501}},
		{"someone else in DE and AS3320", []privacy.Node{{Operator: "u:other", Country: "DE", ASN: 3320}},
			[]string{"IS"}, []int64{64500, 64501}},
		{"a platform node is nobody else", []privacy.Node{{Operator: "u:platform", Platform: true, Country: "IS", ASN: 64500}},
			[]string{"DE", "IS"}, []int64{3320, 64500, 64501}},
		{"own nodes of the organization are not someone else", []privacy.Node{{Operator: "o:my-org", Country: "IS", ASN: 64500}},
			[]string{"DE", "IS"}, []int64{3320, 64500, 64501}},
		{"nobody alone", []privacy.Node{{Operator: "u:x", Country: "IS", ASN: 64500}, {Operator: "u:y", Country: "DE", ASN: 3320},
			{Operator: "u:z", Country: "FR", ASN: 64501}}, []string{}, []int64{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := groupsOfOne(own, tc.fleet)
			asns := []int64{}
			for _, n := range got.Networks {
				asns = append(asns, n.ASN)
			}
			if !reflect.DeepEqual(got.Countries, tc.countries) || !reflect.DeepEqual(asns, tc.networks) {
				t.Errorf("countries %v, networks %v; want %v, %v", got.Countries, asns, tc.countries, tc.networks)
			}
		})
	}
}

func TestDashboardExposure(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.user("alice", 400*day), w.user("bob", 400*day)
	w.node(nodeSpec{Owner: alice, Name: "IS-REK-RES-0001", Country: "IS", City: "Reykjavik", NetworkType: "RES", ASN: 64500, ASName: "Iceland Net",
		IPv4: "203.0.113.20", Since: 200 * day, UptimeDays: 90})
	w.node(nodeSpec{Owner: alice, Name: "DE-FRA-RES-0002", Country: "DE", City: "Frankfurt", NetworkType: "RES", ASN: 3320, ASName: "Telekom",
		IPv4: "198.51.100.20", Since: 200 * day, UptimeDays: 90})
	w.node(nodeSpec{Owner: bob, Name: "DE-BER-RES-0003", Country: "DE", City: "Berlin", NetworkType: "RES", ASN: 3320, ASName: "Telekom",
		IPv4: "192.0.2.20", Since: 200 * day, UptimeDays: 90})
	w.node(nodeSpec{Owner: alice, Name: "NO-OSL-RES-0004", Country: "NO", City: "Oslo", NetworkType: "RES", ASN: 64502, ASName: "Hidden Net",
		IPv4: "203.0.113.40", Hidden: true, Since: 200 * day, UptimeDays: 90})
	w.recompute()

	var env struct {
		Data struct {
			Exposure *exposureJSON `json:"exposure"`
		} `json:"data"`
	}
	r := w.call("GET", "/api/v1/me/contributor", nil, asUser(alice)).want(200)
	if err := json.Unmarshal(r.Body, &env); err != nil {
		t.Fatal(err)
	}
	d := env.Data
	// IS and AS64500 are hers alone. DE and AS3320 have bob too. The hidden
	// node in NO is on no public list, so it exposes nothing.
	if d.Exposure == nil || !reflect.DeepEqual(d.Exposure.Countries, []string{"IS"}) || len(d.Exposure.Networks) != 1 ||
		d.Exposure.Networks[0] != (asRef{64500, "Iceland Net"}) {
		t.Errorf("exposure of alice = %+v", d.Exposure)
	}
}
