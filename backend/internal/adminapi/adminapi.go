// Package adminapi serves the admin API (/api/admin/v1) of the operations
// center. Every route needs a session of scope admin; administrators and
// super administrators need a verified second factor; every mutation writes
// an audit log row in the transaction of the change.
//
// The package itself serves session, overview, nodes, groups, policies and
// coverage. The other areas live in sub-packages mounted here: ops
// (measurements and targets), intel (intelligence and operations) and manage
// (administration and community), mcp (the read-only MCP endpoint for AI
// assistants and the access tokens for it).
package adminapi

import (
	"net/http"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/intel"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/manage"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/mcp"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/ops"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

// Prefix is the path prefix of the admin API.
const Prefix = core.Prefix

// The dependency types are defined in core so the sub-packages can share
// them. Callers use these names.
type (
	Deps             = core.Deps
	Options          = core.Options
	Simulator        = core.Simulator
	SchedulerRunner  = core.SchedulerRunner
	CoverageScorer   = core.CoverageScorer
	DiscoverySyncer  = core.DiscoverySyncer
	TargetValidator  = core.TargetValidator
	TargetValidation = core.TargetValidation
	Explainer        = core.Explainer
	NodeExplanation  = core.NodeExplanation
	HealthSource     = core.HealthSource
	InstanceSource   = core.InstanceSource
	QueueSource      = core.QueueSource
	QueueInfo        = core.QueueInfo
	UpdateSource     = core.UpdateSource
)

// API is the admin API. Create it with New, then call Mount once.
type API struct {
	d  Deps
	ch *chq.Client
	rt *httpx.Router
}

// New returns the admin API. See Deps for what may be nil.
func New(d Deps) *API {
	d.Fill()
	if d.Broker == nil {
		d.Broker = sse.NewBroker(sse.Options{Logger: d.Logger, Clock: d.Clock})
	}
	a := &API{d: d, ch: chq.New(d.CH, chq.AdminLimits)}
	if d.Pool != nil {
		a.addStreamPollers()
	}
	return a
}

// Mount registers all routes of the admin API on mux.
func (a *API) Mount(mux *http.ServeMux) {
	rt := a.d.Auth.Router(mux, Prefix, auth.ScopeAdmin, auth.RouterOptions{
		Logger: a.d.Logger, Clock: a.d.Clock, TrustedProxies: a.d.Options.TrustedProxies})
	a.rt = rt
	a.d.Auth.Handlers(auth.ScopeAdmin).Mount(rt)
	a.mount(rt)
	ops.New(a.d).Mount(rt)
	intel.New(a.d).Mount(rt)
	manage.New(a.d).Mount(rt)
	mcp.New(a.d).Mount(rt, mux)
	rt.Fallback()
}

// Routes lists the mounted routes with their documentation. Call it after
// Mount.
func (a *API) Routes() []httpx.Route {
	if a.rt == nil {
		return nil
	}
	return a.rt.Routes()
}
