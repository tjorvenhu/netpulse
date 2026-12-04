package adminapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The OpenAPI test builds the API without any dependency to list its routes.
func TestMountWithoutDependencies(t *testing.T) {
	api := New(Deps{})
	mux := http.NewServeMux()
	api.Mount(mux)
	routes := api.Routes()
	if len(routes) == 0 {
		t.Fatal("no routes")
	}
	for _, r := range routes {
		if !strings.HasPrefix(r.Path, Prefix+"/") {
			t.Errorf("route outside the prefix: %s %s", r.Method, r.Path)
		}
		if r.Summary == "" || r.Tag == "" {
			t.Errorf("route without documentation: %s %s", r.Method, r.Path)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", Prefix+"/no-such-route", nil))
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("unknown route: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}
