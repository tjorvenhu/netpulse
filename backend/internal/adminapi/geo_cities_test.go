package adminapi

import (
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

func TestGeoCities(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name   string
		query  string
		role   auth.Role
		status int
		first  string
		n      int // -1: not checked
	}{
		{"by name in a country", "?q=m%C3%BCnchen&country=de", auth.RoleOperator, 200, "Munich", -1},
		{"empty query lists the largest", "?country=AT&limit=2", auth.RoleOperator, 200, "Vienna", 2},
		{"no match", "?q=qqqxqqq", auth.RoleOperator, 200, "", 0},
		{"limit out of range", "?q=a&limit=51", auth.RoleOperator, 400, "", -1},
		{"bad country", "?q=a&country=Germany", auth.RoleOperator, 400, "", -1},
		{"two countries", "?q=a&country=DE,AT", auth.RoleOperator, 400, "", -1},
		{"analysts cannot correct locations", "?q=a", auth.RoleAnalyst, 403, "", -1},
	}
	for _, c := range cases {
		res := e.do("GET", "/geo/cities"+c.query, c.role, nil)
		if res.status != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, res.status, res.raw, c.status)
			continue
		}
		if c.status != 200 {
			continue
		}
		var got []contract.GeoCity
		res.data(t, &got)
		if c.n >= 0 && len(got) != c.n {
			t.Errorf("%s: %d cities, want %d", c.name, len(got), c.n)
		}
		if c.first != "" && (len(got) == 0 || got[0].Name != c.first) {
			t.Errorf("%s: %+v, want %s first", c.name, got, c.first)
		}
	}

	var munich []contract.GeoCity
	e.do("GET", "/geo/cities?q=Munich&country=DE&limit=1", auth.RoleOperator, nil).data(t, &munich)
	if len(munich) != 1 {
		t.Fatalf("Munich: %+v", munich)
	}
	m := munich[0]
	if m.ID != 2867714 || m.Country != "DE" || m.Admin1 != "Bavaria" || m.Latitude != 48.1374 || m.Longitude != 11.5755 ||
		m.Population == nil || *m.Population < 1_000_000 {
		t.Errorf("Munich: %+v", m)
	}
}
