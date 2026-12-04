package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// TestAccess walks every route of the admin API, also those of the
// sub-packages, with every kind of caller. It takes the routes from the API,
// so a route added later is covered without touching this test.
func TestAccess(t *testing.T) {
	e := newEnv(t)
	routes := e.api.Routes()
	if len(routes) < 60 {
		t.Fatalf("the API lists %d routes", len(routes))
	}
	staff := []auth.Role{auth.RoleAnalyst, auth.RoleOperator, auth.RoleAdministrator, auth.RoleSuperAdmin}
	// Administrators who signed in with their password but have not
	// presented their second factor.
	noMFA := map[auth.Role]string{}
	for _, role := range staff {
		if role.RequiresMFA() {
			noMFA[role] = e.login(string(role) + "@example.org").Token
		}
	}
	if len(noMFA) != 2 {
		t.Fatalf("%d roles need a second factor, want the two administrator roles", len(noMFA))
	}
	// A contributor cannot hold a session of the admin scope. Should one
	// ever reach a handler, the role check must still stop it.
	if _, err := e.svc.Login(context.Background(), auth.LoginInput{Email: "contributor@example.org", Password: testPassword, Scope: auth.ScopeAdmin,
		IP: netip.MustParseAddr("198.51.100.20"), UserAgent: "test", RateKey: uuid.NewString()}); err == nil {
		t.Error("a contributor signed in to the admin API")
	}
	contributor := &auth.Identity{UserID: e.users[auth.RoleContributor], Email: "contributor@example.org", Role: auth.RoleContributor,
		Scope: auth.ScopeAdmin, SessionID: uuid.New(), ExpiresAt: e.now.Add(time.Hour), AbsoluteExpiresAt: e.now.Add(time.Hour)}

	known := auth.AllPermissions()
	for _, rt := range routes {
		name := rt.Method + " " + rt.Path
		// Signing in, with a password or a passkey, needs no session.
		login := rt.Method == "POST" && (rt.Path == Prefix+"/auth/login" ||
			rt.Path == Prefix+"/auth/passkeys/login/begin" || rt.Path == Prefix+"/auth/passkeys/login/finish")

		// What the documentation promises.
		switch {
		case login:
			if rt.Auth != httpx.AuthNone {
				t.Errorf("%s: the login needs no session, documented as %q", name, rt.Auth)
			}
			continue
		case rt.Auth != httpx.AuthSession && rt.Auth != httpx.AuthUser && rt.Auth != httpx.AuthPermission:
			t.Errorf("%s: Doc.Auth is %q, every admin route needs a session", name, rt.Auth)
			continue
		case rt.Auth == httpx.AuthPermission && !slices.Contains(known, rt.Permission):
			t.Errorf("%s: the permission %q does not exist", name, rt.Permission)
			continue
		case rt.Auth != httpx.AuthPermission && rt.Permission != "":
			t.Errorf("%s: names the permission %q but is documented as %q", name, rt.Permission, rt.Auth)
		}
		if rt.Auth == httpx.AuthPermission && rt.Method != "GET" && rt.Permission != auth.PermViewsWrite {
			if min, _ := auth.MinRole(rt.Permission); !min.AtLeast(auth.RoleOperator) {
				t.Errorf("%s: changes data with %s, which a role below operator (%s) holds", name, rt.Permission, min)
			}
		}

		path := pathParam.ReplaceAllStringFunc(rt.Path, func(string) string { return uuid.NewString() })
		call := func(token string, identity *auth.Identity) response {
			timeout := 30 * time.Second
			if rt.Produces == "text/event-stream" {
				// A stream that was let in never ends by itself.
				timeout = 300 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var body any
			if rt.Method != "GET" {
				body = "{}"
			}
			return e.sendCtx(ctx, rt.Method, path, token, identity, body)
		}

		if res := call("", nil); res.status != 401 {
			t.Errorf("%s without a session: %d %s, want 401", name, res.status, res.code())
		}
		if rt.Auth != httpx.AuthSession {
			for role, token := range noMFA {
				if res := call(token, nil); res.status != 401 || res.code() != "mfa_required" {
					t.Errorf("%s as %s without the second factor: %d %s, want 401 mfa_required", name, role, res.status, res.code())
				}
			}
		}
		if rt.Auth == httpx.AuthPermission {
			if res := call("", contributor); res.status != 403 || res.code() != "forbidden" {
				t.Errorf("%s as contributor: %d %s, want 403 forbidden", name, res.status, res.code())
			}
		}
		for _, role := range staff {
			token := e.tokens[role]
			if rt.Method == "POST" && rt.Path == Prefix+"/auth/logout" {
				// The logout ends the session it is called with.
				token = e.login(string(role) + "@example.org").Token
			}
			res := call(token, nil)
			if rt.Auth == httpx.AuthPermission && !role.Can(rt.Permission) {
				if res.status != 403 || res.code() != "forbidden" {
					t.Errorf("%s as %s, who lacks %s: %d %s, want 403 forbidden", name, role, rt.Permission, res.status, res.code())
				}
				continue
			}
			if res.status == 401 || res.status == 403 {
				t.Errorf("%s as %s, who may use it: %d %s %s", name, role, res.status, res.code(), res.raw)
			}
			if res.status >= 500 && res.status != 503 {
				t.Errorf("%s as %s: %d %s", name, role, res.status, res.raw)
			}
		}
	}

	// The walk must leave the sessions of the roles intact, or the checks
	// above would have passed for the wrong reason.
	for _, role := range staff {
		if res := e.request("GET", "/session", e.tokens[role], nil); res.status != 200 {
			t.Errorf("the session of %s did not survive the walk: %d %s", role, res.status, res.raw)
		}
	}
}

// ownRoutes are the routes this package serves itself, with the permission
// each of them needs.
var ownRoutes = map[string]string{
	"GET /overview":                            auth.PermSystemRead,
	"GET /system/health":                       auth.PermSystemRead,
	"POST /system/instances/{instance}/retire": auth.PermSettingsWrite,
	"GET /search":                              auth.PermNodesRead,
	"GET /stream":                              auth.PermSystemRead,
	"GET /nodes":                               auth.PermNodesRead,
	"GET /nodes/export.csv":                    auth.PermNodesRead,
	"GET /nodes/{id}":                          auth.PermNodesRead,
	"POST /nodes/{id}/actions":                 auth.PermNodesWrite,
	"POST /nodes/bulk":                         auth.PermNodesWrite,
	"GET /nodes/{id}/events":                   auth.PermNodesRead,
	"GET /nodes/{id}/assignments":              auth.PermNodesRead,
	"GET /nodes/{id}/measurements":             auth.PermNodesRead,
	"GET /nodes/{id}/metrics":                  auth.PermNodesRead,
	"GET /nodes/{id}/explain":                  auth.PermNodesRead,
	"GET /nodes/{id}/networks":                 auth.PermNodesRead,
	"GET /nodes/{id}/locations":                auth.PermNodesRead,
	"GET /enrollment-tokens":                   auth.PermEnrollmentRead,
	"POST /enrollment-tokens":                  auth.PermEnrollmentWrite,
	"DELETE /enrollment-tokens/{id}":           auth.PermEnrollmentWrite,
	"GET /node-groups":                         auth.PermNodesRead,
	"POST /node-groups":                        auth.PermGroupsWrite,
	"POST /node-groups/preview":                auth.PermGroupsWrite,
	"GET /node-groups/{id}":                    auth.PermNodesRead,
	"PATCH /node-groups/{id}":                  auth.PermGroupsWrite,
	"DELETE /node-groups/{id}":                 auth.PermGroupsWrite,
	"GET /node-groups/{id}/members":            auth.PermNodesRead,
	"GET /policies":                            auth.PermNodesRead,
	"POST /policies":                           auth.PermPoliciesWrite,
	"GET /policies/{id}":                       auth.PermNodesRead,
	"PATCH /policies/{id}":                     auth.PermPoliciesWrite,
	"DELETE /policies/{id}":                    auth.PermPoliciesWrite,
	"GET /coverage":                            auth.PermCoverageRead,
	"GET /regions":                             auth.PermCoverageRead,
	"GET /networks":                            auth.PermCoverageRead,
}

// TestOwnRoutes pins the permission of every route of this package, so that
// loosening one shows up in a review, and checks that each of them answers
// 503 instead of failing when the API was built without databases.
func TestOwnRoutes(t *testing.T) {
	api := New(Deps{})
	mux := http.NewServeMux()
	api.Mount(mux)
	got := map[string]string{}
	for _, rt := range api.Routes() {
		got[rt.Method+" "+rt.Path[len(Prefix):]] = rt.Permission
	}
	root := &auth.Identity{UserID: uuid.New(), Email: "root@example.org", Role: auth.RoleSuperAdmin, MFAEnabled: true, MFAVerified: true,
		Scope: auth.ScopeAdmin, SessionID: uuid.New()}
	for route, permission := range ownRoutes {
		if p, ok := got[route]; !ok {
			t.Errorf("%s is not mounted", route)
			continue
		} else if p != permission {
			t.Errorf("%s needs %q, want %q", route, p, permission)
		}
		method, path, _ := strings.Cut(route, " ")
		path = Prefix + pathParam.ReplaceAllStringFunc(path, func(string) string { return uuid.NewString() })
		ctx, cancel := context.WithTimeout(auth.WithIdentity(context.Background(), root), 300*time.Millisecond)
		req := httptest.NewRequest(method, path, strings.NewReader("{}")).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		cancel()
		switch route {
		case "GET /system/health", "GET /stream":
			// Both work without a database: health says what is missing,
			// the stream carries whatever the broker is given.
			if rec.Code != 200 {
				t.Errorf("%s without databases: %d %s", route, rec.Code, rec.Body.String())
			}
		default:
			if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"code":"unavailable"`) {
				t.Errorf("%s without databases: %d %s, want 503 unavailable", route, rec.Code, rec.Body.String())
			}
		}
	}
}
