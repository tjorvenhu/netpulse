package httpx

import (
	"net/http"
	"sort"
)

// Auth levels of a route, for documentation and for the access tests.
const (
	AuthNone       = ""           // anonymous
	AuthSession    = "session"    // any valid session of the API's scope, before MFA and password change
	AuthUser       = "user"       // session that passed MFA (if enabled) and has no pending password change
	AuthPermission = "permission" // AuthUser plus the permission in Doc.Permission
)

// Doc describes a route. The OpenAPI document is generated from it, and the
// access tests walk it, so it must be truthful.
type Doc struct {
	Summary string
	Tag     string
	// Auth is one of the Auth* constants. Permission is set for AuthPermission.
	Auth       string
	Permission string
	// Query lists the query parameters the route reads.
	Query []string
	// Sort lists the accepted values of ?sort= (Sorts.Values) and
	// SortDefault the order without it. The document renders them as the
	// enum of the sort parameter.
	Sort        []string
	SortDefault string
	// Body and Response are zero values of the request body and of the
	// response data type (the T of Envelope<T>). Use a slice value for lists.
	// nil means no body.
	Body     any
	Response any
	// Status is the success status, 200 when zero.
	Status int
	// Produces is set for responses that are not a JSON envelope
	// (text/csv, text/event-stream, application/rss+xml, application/json).
	Produces string
	// Needs names the optional dependency without which the route answers
	// 503 unavailable.
	Needs string
}

// Route is a registered route.
type Route struct {
	Method string
	Path   string // full path including the prefix, with {param} segments
	Doc
}

// Router registers handlers on a ServeMux under a prefix, applies middleware
// and records every route.
type Router struct {
	mux    *http.ServeMux
	prefix string
	mw     []Middleware
	routes *[]Route
}

// NewRouter returns a router for prefix (for example "/api/v1").
func NewRouter(mux *http.ServeMux, prefix string, mw ...Middleware) *Router {
	return &Router{mux: mux, prefix: prefix, mw: mw, routes: &[]Route{}}
}

// With returns a router that applies additional middleware inside the
// existing one. Routes are recorded in the same list.
func (r *Router) With(mw ...Middleware) *Router {
	all := make([]Middleware, 0, len(r.mw)+len(mw))
	all = append(append(all, r.mw...), mw...)
	return &Router{mux: r.mux, prefix: r.prefix, mw: all, routes: r.routes}
}

// Handle registers one route.
func (r *Router) Handle(method, path string, h HandlerFunc, doc Doc) {
	full := r.prefix + path
	*r.routes = append(*r.routes, Route{Method: method, Path: full, Doc: doc})
	r.mux.Handle(method+" "+full, Chain(h, r.mw...))
}

// Get registers a GET route.
func (r *Router) Get(path string, h HandlerFunc, doc Doc) { r.Handle(http.MethodGet, path, h, doc) }

// Post registers a POST route.
func (r *Router) Post(path string, h HandlerFunc, doc Doc) { r.Handle(http.MethodPost, path, h, doc) }

// Patch registers a PATCH route.
func (r *Router) Patch(path string, h HandlerFunc, doc Doc) { r.Handle(http.MethodPatch, path, h, doc) }

// Put registers a PUT route.
func (r *Router) Put(path string, h HandlerFunc, doc Doc) { r.Handle(http.MethodPut, path, h, doc) }

// Delete registers a DELETE route.
func (r *Router) Delete(path string, h HandlerFunc, doc Doc) {
	r.Handle(http.MethodDelete, path, h, doc)
}

// Fallback registers the handlers for everything under the prefix that no
// route matches: CORS preflight (answered by the CORS middleware in mw) and a
// problem+json 404 instead of the plain text of the standard library.
func (r *Router) Fallback() {
	r.mux.Handle(r.prefix+"/", Chain(HandlerFunc(func(w http.ResponseWriter, req *http.Request) error {
		return NotFound("Route")
	}), r.mw...))
}

// Routes returns the recorded routes sorted by path and method.
func (r *Router) Routes() []Route {
	out := append([]Route(nil), *r.routes...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out
}
