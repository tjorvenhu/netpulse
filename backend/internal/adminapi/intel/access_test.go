package intel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/openapi"
)

// ownRoutes are the routes of this package: 5 incidents, 3 intelligence,
// 6 routing, 10 releases and rollouts, 4 pipeline and storage.
const ownRoutes = 28

func TestRouteList(t *testing.T) {
	rt := httpx.NewRouter(http.NewServeMux(), core.Prefix)
	New(core.Deps{}).Mount(rt)
	if n := len(rt.Routes()); n != ownRoutes {
		t.Fatalf("%d routes, want %d", n, ownRoutes)
	}
	want := map[string]string{
		"GET /incidents": auth.PermIncidentsRead, "POST /incidents": auth.PermIncidentsWrite, "GET /incidents/{id}": auth.PermIncidentsRead,
		"PATCH /incidents/{id}": auth.PermIncidentsWrite, "POST /incidents/{id}/events": auth.PermIncidentsWrite,
		"GET /anomalies": auth.PermIncidentsRead, "GET /correlation": auth.PermIncidentsRead, "GET /external-status": auth.PermIncidentsRead,
		"GET /routing/events": auth.PermRoutingRead, "GET /routing/watchlist": auth.PermRoutingRead, "POST /routing/watchlist": auth.PermRoutingWrite,
		"GET /routing/watchlist/{id}": auth.PermRoutingRead, "PATCH /routing/watchlist/{id}": auth.PermRoutingWrite, "DELETE /routing/watchlist/{id}": auth.PermRoutingWrite,
		"GET /releases": auth.PermReleasesRead, "POST /releases": auth.PermReleasesWrite, "GET /releases/{id}": auth.PermReleasesRead,
		"PATCH /releases/{id}": auth.PermReleasesWrite, "DELETE /releases/{id}": auth.PermReleasesWrite,
		"GET /rollouts": auth.PermReleasesRead, "POST /rollouts": auth.PermReleasesWrite, "GET /rollouts/{id}": auth.PermReleasesRead,
		"PATCH /rollouts/{id}": auth.PermReleasesWrite, "DELETE /rollouts/{id}": auth.PermReleasesWrite,
		"GET /pipeline": auth.PermSystemRead, "GET /queues": auth.PermSystemRead, "GET /storage": auth.PermSystemRead,
		"PATCH /storage/retention": auth.PermStorageWrite,
	}
	for _, r := range rt.Routes() {
		key := r.Method + " " + strings.TrimPrefix(r.Path, core.Prefix)
		if want[key] != r.Permission {
			t.Errorf("%s: permission %q, want %q", key, r.Permission, want[key])
		}
		delete(want, key)
		if (r.Method == http.MethodDelete) == (r.Response != nil) {
			t.Errorf("%s: a DELETE documents no response, every other method does", key)
		}
		if (key == "GET /queues") != (r.Needs != "") {
			t.Errorf("%s: Needs is %q", key, r.Needs)
		}
	}
	for key := range want {
		t.Errorf("%s is not registered", key)
	}

	// The OpenAPI document can be generated from the route documentation.
	doc := openapi.Generate(openapi.Info{Title: "test", Version: "0"}, rt.Routes())
	if d := openapi.DanglingRefs(doc); len(d) != 0 {
		t.Fatalf("dangling references: %v", d)
	}
	if n := len(openapi.Operations(doc)); n != ownRoutes {
		t.Fatalf("%d operations in the OpenAPI document", n)
	}
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for name, s := range schemas {
		seen := map[any]bool{}
		required, _ := s.(map[string]any)["required"].([]any)
		for _, f := range required {
			if seen[f] {
				t.Errorf("schema %s lists %v twice as required: a key is declared twice", name, f)
			}
			seen[f] = true
		}
	}
}

// Without a database a handler answers 503, it does not panic.
func TestHandlersWithoutDatabase(t *testing.T) {
	a := New(core.Deps{})
	for name, h := range map[string]httpx.HandlerFunc{
		"incidents": a.listIncidents, "incident": a.getIncident, "create incident": a.createIncident, "patch incident": a.patchIncident,
		"incident event": a.addIncidentEvent, "anomalies": a.listAnomalies, "correlation": a.getCorrelation, "external status": a.listExternalStatus,
		"routing events": a.listRoutingEvents, "watchlist": a.listWatchlist, "watch": a.getWatch, "create watch": a.createWatch,
		"patch watch": a.patchWatch, "delete watch": a.deleteWatch, "releases": a.listReleases, "release": a.getRelease,
		"create release": a.createRelease, "patch release": a.patchRelease, "delete release": a.deleteRelease, "rollouts": a.listRollouts,
		"rollout": a.getRollout, "create rollout": a.createRollout, "patch rollout": a.patchRollout, "delete rollout": a.deleteRollout,
		"pipeline": a.getPipeline, "queues": a.listQueues, "storage": a.getStorage, "retention": a.patchRetention,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
		req.SetPathValue("id", uuid.NewString())
		h.ServeHTTP(rec, req)
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"unavailable"`) {
			t.Errorf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
	}
}

// PostgreSQL alone serves everything that does not read measurements.
func TestWithoutMeasurementStore(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/routing/events", "/pipeline", "/storage"} {
		if status, out, _ := e.analyst.do("GET", path, nil); status != 503 || out["code"] != "unavailable" {
			t.Errorf("GET %s without ClickHouse: %d %v", path, status, out)
		}
	}
	if status, out, _ := e.admin.do("PATCH", "/storage/retention", `{"retention.raw_days": 5}`); status != 503 || out["code"] != "unavailable" {
		t.Fatalf("retention without ClickHouse: %d %v", status, out)
	}
	if e.count(`SELECT count(*) FROM system_settings`) != 0 {
		t.Fatal("a retention setting was stored without the measurement store")
	}
	for _, path := range []string{"/incidents", "/anomalies", "/correlation", "/external-status", "/routing/watchlist", "/releases", "/rollouts"} {
		e.analyst.must(200, "GET", path, nil)
	}
	// An incident is handled while the measurement store is away. Its detail
	// says that the empty charts are not a measurement.
	created := data(e.operator.must(201, "POST", "/incidents", map[string]any{"title": "ClickHouse is not reachable", "category": "measurement_infrastructure",
		"severity": "major", "status": "confirmed", "affected_countries": []string{"DE"}}))
	d := data(e.analyst.must(200, "GET", "/incidents/"+created["public_id"].(string), nil))
	if d["charts_available"] != false || len(d["charts"].([]any)) != 0 || len(d["timeline"].([]any)) != 1 || len(d["anomalies"].([]any)) != 0 {
		t.Fatalf("incident detail without ClickHouse: %v", d)
	}
}

func TestAccessByRole(t *testing.T) {
	e := newEnv(t, withWorld(), withQueues(&fakeQueues{}))
	anon := &client{e: e}
	own := 0
	for _, r := range e.routes {
		if r.Auth != httpx.AuthPermission {
			continue // session endpoints of auth
		}
		own++
		path := pathParam.ReplaceAllString(strings.TrimPrefix(r.Path, core.Prefix), uuid.NewString())
		name := r.Method + " " + r.Path
		mutating := r.Method != http.MethodGet
		if status, _, _ := anon.do(r.Method, path, map[string]any{}); status != 401 {
			t.Errorf("%s without session: %d, want 401", name, status)
		}
		for _, c := range []struct {
			who  *client
			role auth.Role
		}{{e.analyst, auth.RoleAnalyst}, {e.operator, auth.RoleOperator}, {e.admin, auth.RoleAdministrator}} {
			status, _, raw := c.who.do(r.Method, path, map[string]any{})
			allowed := c.role.Can(r.Permission)
			switch {
			case !allowed && status != 403:
				t.Errorf("%s as %s: %d, want 403: %s", name, c.role, status, raw)
			case allowed && (status == 401 || status == 403 || status >= 500):
				t.Errorf("%s as %s: %d, the role holds %s: %s", name, c.role, status, r.Permission, raw)
			case allowed && !mutating && !strings.Contains(r.Path, "{") && status != 200:
				t.Errorf("%s as %s: %d, want 200: %s", name, c.role, status, raw)
			case allowed && !mutating && strings.Contains(r.Path, "{") && status != 404:
				t.Errorf("%s as %s with an unknown ID: %d, want 404: %s", name, c.role, status, raw)
			case allowed && mutating && status != 400 && status != 404:
				t.Errorf("%s as %s with an empty body: %d, want 400 or 404: %s", name, c.role, status, raw)
			}
		}
		// An analyst reads everything here and changes nothing.
		if mutating == auth.RoleAnalyst.Can(r.Permission) {
			t.Errorf("%s: analysts read every route and change none (%s)", name, r.Permission)
		}
		// Releases, rollouts and retention are changed by administrators.
		if mutating && auth.RoleOperator.Can(r.Permission) {
			for _, area := range []string{"/releases", "/rollouts", "/storage"} {
				if strings.HasPrefix(path, area) {
					t.Errorf("%s: must not be open to operators (%s)", name, r.Permission)
				}
			}
		}
		if mutating && !auth.RoleAdministrator.Can(r.Permission) {
			t.Errorf("%s: an administrator cannot use it (%s)", name, r.Permission)
		}
	}
	if own != ownRoutes {
		t.Fatalf("walked %d routes, want %d", own, ownRoutes)
	}
	// The empty bodies of the walk changed nothing.
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE entity_type IN ('incident', 'routing_watchlist', 'agent_release', 'agent_rollout', 'system_settings')`); n != 0 {
		t.Fatalf("%d audit rows after a walk with empty bodies", n)
	}
	if e.count(`SELECT count(*) FROM incidents`) != 5 || e.count(`SELECT count(*) FROM agent_releases`) != 1 || e.count(`SELECT count(*) FROM routing_watchlist`) != 1 {
		t.Fatal("the walk with empty bodies created or deleted something")
	}

	// A mutating request without the CSRF header is refused before the handler.
	req := httptest.NewRequest("POST", core.Prefix+"/incidents", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: auth.AdminCookieName, Value: e.operator.token})
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("POST without CSRF header: %d", rec.Code)
	}
}
