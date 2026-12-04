package adminapi

import "github.com/tjorvenhu/netpulse/backend/internal/httpx"

const tagOverview = "Overview"

// mount registers the routes this package serves itself.
func (a *API) mount(rt *httpx.Router) {
	a.mountNodes(rt)
	a.mountNodeActions(rt)
	a.mountNodeResources(rt)
	a.mountEnrollment(rt)
	a.mountGroups(rt)
	a.mountPolicies(rt)
	a.mountStream(rt)
}
