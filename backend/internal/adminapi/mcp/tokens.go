package mcp

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

const tagTokens = "Access tokens"

// mountTokens registers the routes with which a signed-in operator manages
// the access tokens of the own account. Every staff role may create a read
// token; a write token needs a role with at least one of the permissions of
// the changing tools and a second factor (auth.CreateOperatorToken). A token
// itself never reaches these routes (they need a session).
func (s *Server) mountTokens(rt *httpx.Router) {
	user := rt.With(auth.RequireUser())
	user.Get("/operator-tokens", s.listTokens, httpx.Doc{Summary: "Own access tokens for the MCP endpoint, newest first (revoked and expired included)",
		Tag: tagTokens, Auth: httpx.AuthUser, Response: []auth.OperatorToken{}})
	user.Post("/operator-tokens", s.createToken, httpx.Doc{Summary: "Create an access token for the MCP endpoint, read-only or read and change (the token is shown once)",
		Tag: tagTokens, Auth: httpx.AuthUser, Body: auth.OperatorTokenCreate{}, Response: auth.CreatedOperatorToken{}, Status: http.StatusCreated})
	user.Delete("/operator-tokens/{id}", s.revokeToken, httpx.Doc{Summary: "Revoke an own access token",
		Tag: tagTokens, Auth: httpx.AuthUser, Status: http.StatusNoContent})
}

func (s *Server) authSvc() (*auth.Service, error) {
	if s.d.Auth == nil || s.d.Pool == nil {
		return nil, core.NoDatabase("PostgreSQL")
	}
	return s.d.Auth, nil
}

func tokenDetails(t auth.OperatorToken) map[string]any {
	return map[string]any{"name": t.Name, "prefix": t.Prefix, "expires_at": t.ExpiresAt, "scope": t.Scope}
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) error {
	svc, err := s.authSvc()
	if err != nil {
		return err
	}
	list, err := svc.ListOperatorTokens(r.Context(), auth.MustIdentity(r).UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, list, s.d.Meta())
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) error {
	svc, err := s.authSvc()
	if err != nil {
		return err
	}
	var in auth.OperatorTokenCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	var created *auth.CreatedOperatorToken
	err = core.InTx(r.Context(), s.d.Pool, func(tx pgx.Tx) error {
		var err error
		if created, err = svc.CreateOperatorToken(r.Context(), tx, id.UserID, in); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "operator_token.create", "operator_token", created.ID, tokenDetails(created.OperatorToken))
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, created, s.d.Meta())
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) error {
	svc, err := s.authSvc()
	if err != nil {
		return err
	}
	tid, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("Access token")
	}
	id := auth.MustIdentity(r)
	err = core.InTx(r.Context(), s.d.Pool, func(tx pgx.Tx) error {
		t, err := svc.RevokeOperatorToken(r.Context(), tx, tid, id.UserID)
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "operator_token.revoke", "operator_token", t.ID, tokenDetails(t))
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
