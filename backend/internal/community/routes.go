package community

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
)

// Mount registers the routes of docs/api/contract-community.md.
func (s *Service) Mount(mux *http.ServeMux) {
	// Public.
	mux.HandleFunc("GET /api/v1/community", s.handleOverview)
	mux.HandleFunc("GET /api/v1/community/leaderboard", s.handleLeaderboard)
	mux.HandleFunc("GET /api/v1/community/contributors/{handle}", s.handlePublicContributor)
	mux.HandleFunc("GET /api/v1/community/achievements", s.handleAchievementCatalog)
	mux.HandleFunc("GET /api/v1/community/coverage-map", s.handleCoverageMap)
	mux.HandleFunc("GET /api/v1/community/needs", s.handleNeeds)
	mux.HandleFunc("GET /api/v1/community/needs/{id}", s.handleNeed)

	// Signed in.
	mux.Handle("GET /api/v1/me/contributor", s.me(s.handleDashboard))
	profileWrite := func(h func(http.ResponseWriter, *http.Request, User)) http.Handler {
		return requireCSRF(s.rateLimited("community.profile", s.opts.ProfileWritesPerMinute, s.me(h)))
	}
	mux.Handle("PUT /api/v1/me/contributor/profile", profileWrite(s.handlePutProfile))
	mux.Handle("DELETE /api/v1/me/contributor/profile", profileWrite(s.handleDeleteProfile))
	mux.Handle("GET /api/v1/me/contributor/nodes", s.me(s.handleMyNodes))
	mux.Handle("POST /api/v1/me/contributor/nodes/claim",
		requireCSRF(s.rateLimited("community.claim", s.opts.ClaimsPerMinute, s.me(s.handleClaim))))
	mux.Handle("GET /api/v1/me/contributor/nodes/{id}", s.me(s.handleMyNode))
	mux.Handle("PATCH /api/v1/me/contributor/nodes/{id}", requireCSRF(s.me(s.handlePatchNode)))
	mux.Handle("DELETE /api/v1/me/contributor/nodes/{id}", requireCSRF(s.me(s.handleDeleteNode)))
	mux.Handle("POST /api/v1/me/contributor/pledges", profileWrite(s.handleCreatePledge))
	mux.Handle("DELETE /api/v1/me/contributor/pledges/{need_id}", profileWrite(s.handleDeletePledge))
	mux.Handle("GET /api/v1/me/contributor/export", s.me(s.handleExport))

	// Admin.
	const a = "/api/admin/v1/community"
	mux.Handle("GET "+a+"/contributors", s.admin(PermRead, s.handleAdminContributors))
	mux.Handle("GET "+a+"/contributors/{user_id}", s.admin(PermRead, s.handleAdminContributor))
	mux.Handle("POST "+a+"/contributors/{user_id}/achievements", requireCSRF(s.admin(PermWrite, s.handleAdminAchievementAction)))
	mux.Handle("POST "+a+"/contributors/{user_id}/moderation", requireCSRF(s.admin(PermWrite, s.handleAdminModeration)))
	mux.Handle("GET "+a+"/achievements", s.admin(PermRead, s.handleAdminAchievements))
	mux.Handle("GET "+a+"/settings", s.admin(PermRead, s.handleAdminGetSettings))
	mux.Handle("PATCH "+a+"/settings", requireCSRF(s.admin(PermSettings, s.handleAdminPatchSettings)))
	mux.Handle("GET "+a+"/needs", s.admin(PermRead, s.handleAdminNeeds))
	mux.Handle("POST "+a+"/recompute", requireCSRF(s.admin(PermWrite, s.handleAdminRecompute)))
	mux.Handle("GET "+a+"/stats", s.admin(PermRead, s.handleAdminStats))
	s.mountReservedHandles(mux, a)
	mux.Handle("GET "+a+"/runs", s.admin(PermRead, s.handleAdminRuns))
	mux.Handle("GET "+a+"/runs/{id}", s.admin(PermRead, s.handleAdminRun))
}

// me wraps a handler that needs a signed-in user.
func (s *Service) me(fn func(http.ResponseWriter, *http.Request, User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			writeProblem(w, http.StatusUnauthorized, "unauthenticated", "Sign in to use this route.")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		fn(w, r, u)
	})
}

// currentUser returns the signed-in user if the injected function knows one
// and its id is a UUID.
func (s *Service) currentUser(r *http.Request) (User, bool) {
	if s.deps.CurrentUser == nil {
		return User{}, false
	}
	u, ok := s.deps.CurrentUser(r)
	if !ok {
		return User{}, false
	}
	id, err := uuid.Parse(u.ID)
	if err != nil {
		return User{}, false
	}
	u.ID = id.String()
	return u, true
}

// admin wraps a handler with the injected permission check. Without the
// check nothing is allowed.
func (s *Service) admin(permission string, fn http.HandlerFunc) http.Handler {
	if s.deps.RequirePermission == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeProblem(w, http.StatusForbidden, "forbidden", "Administration is not available.")
		})
	}
	return s.deps.RequirePermission(permission, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		fn(w, r)
	}))
}

// audit records an action through the injected function, or directly in
// audit_logs when none was injected.
func (s *Service) audit(ctx context.Context, r *http.Request, action, entityType, entityID string, details map[string]any) {
	if s.deps.Audit != nil {
		s.deps.Audit(ctx, r, action, entityType, entityID, details)
		return
	}
	actorType, actorID, label := "system", any(nil), "community"
	if u, ok := s.currentUser(r); ok {
		actorType, actorID, label = "user", u.ID, u.Email
	}
	raw, _ := json.Marshal(details)
	if details == nil {
		raw = []byte("{}")
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO audit_logs (id, at, actor_type, actor_id, actor_label, action, entity_type, entity_id, details)
		VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6, $7, $8, $9::jsonb)`,
		newID(), s.now(), actorType, actorID, label, action, entityType, entityID, string(raw)); err != nil {
		s.log.Error("audit entry not written", "action", action, "error", err)
	}
}

func validUUID(v string) (string, bool) {
	id, err := uuid.Parse(v)
	if err != nil {
		return "", false
	}
	return id.String(), true
}
