package adminapi

import "github.com/tjorvenhu/netpulse/backend/internal/httpx"

const tagOverview = "Overview"

// mount registers the routes this package serves itself.
func (a *API) mount(rt *httpx.Router) {
	a.mountOverview(rt)
	a.mountUpdate(rt)
	a.mountNodes(rt)
	a.mountNodeActions(rt)
	a.mountGeo(rt)
	a.mountNodeResources(rt)
	a.mountExplain(rt)
	a.mountNodeHistory(rt)
	a.mountNodeCommands(rt)
	a.mountEnrollment(rt)
	a.mountGroups(rt)
	a.mountPolicies(rt)
	a.mountCoverage(rt)
	a.mountStream(rt)
}
