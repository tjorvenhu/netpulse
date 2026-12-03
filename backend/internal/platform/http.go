package platform

import "net/http"

// Mount registers the routes of one package on the server's mux. Every HTTP
// surface (agent API, public API, admin API, SSE) exposes one and is wired in
// cmd/netpulse-server/modules.go.
type Mount func(mux *http.ServeMux)
