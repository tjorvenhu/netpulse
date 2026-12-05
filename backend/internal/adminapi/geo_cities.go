package adminapi

import (
	"net/http"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// The gazetteer serves the location form of a node, so it is guarded like
// the action that stores the result. It is not part of the public API.
func (a *API) mountGeo(rt *httpx.Router) {
	route(rt, "GET", "/geo/cities", auth.PermNodesWrite, a.geoCities, httpx.Doc{
		Summary: "Search the GeoNames gazetteer (cities5000: more than 5000 inhabitants or seat of a region) by name, optionally in one country. " +
			"Exact names first, then names that start with q, then the rest; larger places first.",
		Tag: tagNodes, Query: []string{"q", "country", "limit"}, Response: []contract.GeoCity{}})
}

func (a *API) geoCities(w http.ResponseWriter, r *http.Request) error {
	q := httpx.Q(r)
	text := q.String("q")
	var country string
	if codes := q.Countries("country"); len(codes) > 1 {
		q.Fail("country", "takes one country")
	} else if len(codes) == 1 {
		country = codes[0]
	}
	limit := q.Int("limit", geo.CityLimitDefault, 1, geo.CityLimitMax)
	if err := q.Err(); err != nil {
		return err
	}
	found := geo.SearchCities(country, text, limit)
	out := make([]contract.GeoCity, len(found))
	for i, c := range found {
		out[i] = geoCity(c)
	}
	return httpx.OK(w, out, a.d.Meta())
}

func geoCity(c geo.City) contract.GeoCity {
	g := contract.GeoCity{ID: c.ID, Name: c.Name, Admin1: c.Admin1, Country: c.Country, Latitude: c.Latitude, Longitude: c.Longitude}
	if c.Population > 0 {
		p := c.Population
		g.Population = &p
	}
	return g
}
