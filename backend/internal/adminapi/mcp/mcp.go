// Package mcp serves a Model Context Protocol endpoint for AI assistants
// (POST /api/admin/v1/mcp) and the routes with which a signed-in operator
// manages the access tokens for it (/operator-tokens).
//
// Transport: MCP "Streamable HTTP" without sessions. Every POST carries one
// JSON-RPC 2.0 message or a batch and gets application/json back; there is no
// server-initiated stream, so GET answers 405.
//
// Authentication: "Authorization: Bearer npo_..." (auth.AuthenticateOperatorToken).
// A token of scope read acts with the read permissions of its account only;
// one of scope write also with the few write permissions its tools need,
// where the account holds them. It is accepted here and nowhere else: the
// admin router resolves sessions from the cookie and ignores the header.
//
// Data: every reading tool reads through the GET routes of the admin API,
// dispatched in process with the identity of the token, so permissions,
// filters and queries are exactly those of the operations center. Each tool
// then keeps only the fields listed in docs/api/mcp.md, and a last pass masks
// whatever still looks like an IP address, an email address, a URL or a
// host:port in any string (redact.go).
//
// Changes: the tools of writeToolset, listed and callable only with a token
// of scope write, send the request of the matching button of the operations
// center to the same admin route (writetools.go). The route checks the
// permission, validates and writes the audit row, which names the token.
// Their answers pass the same last pass.
package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// Path is the path of the MCP endpoint.
const Path = core.Prefix + "/mcp"

// Rate limits of the endpoint. Before the token is checked a request counts
// for its client address, afterwards for its token.
// RateWritesPerTokenPerMin counts the calls of tools that change something,
// on top of the requests.
const (
	RatePerTokenPerMin       = 120
	RatePerAddrPerMin        = 300
	RateWritesPerTokenPerMin = 30
)

// Server is the MCP endpoint and the token routes. Create it with New, then
// call Mount once.
type Server struct {
	d       core.Deps
	admin   http.Handler // the mux the admin API is mounted on
	tools   []*tool
	byName  map[string]*tool
	limiter *httpx.Limiter
}

// New returns the server. d is the dependency struct of the admin API.
func New(d core.Deps) *Server {
	d.Fill()
	s := &Server{d: d, byName: map[string]*tool{}}
	if d.Auth != nil {
		s.limiter = d.Auth.Limiter()
	}
	s.tools = append(s.toolset(), s.writeToolset()...)
	for _, t := range s.tools {
		s.byName[t.Name] = t
	}
	return s
}

// Mount registers the token routes on rt (the admin router, with sessions
// and CSRF) and the MCP endpoint on mux with a chain of its own: request ID,
// client address, panic recovery, access log and security headers, but no
// session, CORS or CSRF. A bearer token is not sent by a browser on its own,
// so cross-site requests cannot use it; the Origin check stops DNS rebinding.
//
// mux must be the mux the admin API is mounted on: the tools read through it.
func (s *Server) Mount(rt *httpx.Router, mux *http.ServeMux) {
	s.mountTokens(rt)
	s.admin = mux
	chain := []httpx.Middleware{httpx.RequestID(), httpx.RealIP(s.d.Options.TrustedProxies), httpx.Recover(s.d.Logger),
		httpx.AccessLog(s.d.Logger, s.d.Clock), httpx.SecurityHeaders()}
	mux.Handle("POST "+Path, httpx.Chain(http.HandlerFunc(s.serveMCP), chain...))
	mux.Handle(Path, httpx.Chain(http.HandlerFunc(methodNotAllowed), chain...))
}

// methodNotAllowed answers GET (no server-initiated stream) and DELETE (no
// sessions to end) as the transport asks for.
func methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", http.MethodPost)
	httpx.WriteProblem(w, r, &httpx.Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed",
		Title: "Method not allowed", Detail: "The MCP endpoint takes POST with a JSON-RPC message. It offers no event stream and no sessions."})
}

// serveMCP is POST /api/admin/v1/mcp.
func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	if s.d.Auth == nil || s.d.Pool == nil {
		httpx.WriteProblem(w, r, core.NoDatabase("PostgreSQL"))
		return
	}
	if !s.originAllowed(r.Header.Get("Origin")) {
		httpx.WriteProblem(w, r, httpx.Forbidden("The request origin is not the operations center."))
		return
	}
	if d := s.limiter.Allow("mcp-addr|"+httpx.RateKey(r), RatePerAddrPerMin, time.Minute); !d.Allowed {
		d.SetHeaders(w.Header())
		httpx.WriteProblem(w, r, httpx.RateLimited(d.ResetSec()))
		return
	}
	id, err := s.authenticate(r)
	if err != nil {
		var he *httpx.Error
		if errors.As(err, &he) && he.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="netpulse", error="invalid_token"`)
		}
		httpx.WriteProblem(w, r, err)
		return
	}
	d := s.limiter.Allow("mcp-token|"+id.TokenID.String(), RatePerTokenPerMin, time.Minute)
	d.SetHeaders(w.Header())
	if !d.Allowed {
		httpx.WriteProblem(w, r, httpx.RateLimited(d.ResetSec()))
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersion(v) {
		writeRPC(w, http.StatusBadRequest, rpcFailure(nil, codeInvalidRequest, "Unsupported MCP-Protocol-Version: "+v))
		return
	}
	body, err := readBody(w, r)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	status, out := s.handle(r.Context(), &caller{id: id, req: r}, body)
	if out == nil {
		w.WriteHeader(status)
		return
	}
	writeRPC(w, status, out)
}

func (s *Server) authenticate(r *http.Request) (*auth.Identity, error) {
	h := r.Header.Get("Authorization")
	if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
		return nil, httpx.Unauthenticated("Send an operator access token: Authorization: Bearer npo_...")
	}
	return s.d.Auth.AuthenticateOperatorToken(r.Context(), strings.TrimSpace(h[7:]))
}

// originAllowed implements the DNS rebinding protection of the transport:
// a request that names an origin must come from the operations center.
// Clients outside a browser send none.
func (s *Server) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	want := httpx.Origin(s.d.Options.AdminURL)
	return want != "" && httpx.Origin(origin) == want
}

// caller is the authenticated request a tool runs for.
type caller struct {
	id  *auth.Identity
	req *http.Request
}

// canWrite reports whether the caller holds a token of scope write.
func (c *caller) canWrite() bool {
	return c != nil && c.id != nil && c.id.CanWriteThroughToken()
}

func (s *Server) logger(ctx context.Context) *slog.Logger { return httpx.LoggerFrom(ctx) }
