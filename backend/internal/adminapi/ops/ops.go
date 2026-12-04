// Package ops serves the measurement (plans, scheduler, jobs, campaigns,
// live results) and target (registry, review, blocklist, discovery)
// areas of the admin API. adminapi mounts it on its router.
package ops

import (
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// API holds the handlers of this part of the admin API.
type API struct {
	d core.Deps
}

// New returns the handlers. All dependencies may be nil (see core.Deps).
func New(d core.Deps) *API {
	d.Fill()
	return &API{d: d}
}

// Mount registers the routes on rt, the admin router that already applies
// the session of scope admin and CSRF. Every route adds its own
// auth.Require(permission).
func (a *API) Mount(rt *httpx.Router) {
}
