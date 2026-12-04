package api_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/tjorvenhu/netpulse/backend/api"
	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/openapi"
	"github.com/tjorvenhu/netpulse/backend/internal/publicapi"
)

var update = flag.Bool("update", false, "rewrite openapi.yaml from the mounted routes")

// mounted returns the routes both APIs register, built without any
// dependency: the route list does not depend on databases.
func mounted() []httpx.Route {
	pub := publicapi.New(publicapi.Deps{})
	pub.Mount(http.NewServeMux())
	adm := adminapi.New(adminapi.Deps{})
	adm.Mount(http.NewServeMux())
	return append(pub.Routes(), adm.Routes()...)
}

func generate(t *testing.T) []byte {
	t.Helper()
	doc := openapi.Generate(openapi.Info{
		Title:   "NetPulse API",
		Version: "1",
		Description: "Public API (/api/v1) and admin API (/api/admin/v1) of the NetPulse controller. " +
			"Generated from the routes the server mounts and from its Go types: go test ./api -run TestOpenAPI -update. " +
			"Success responses are an envelope {data, meta, page?}; errors are application/problem+json with a stable code. " +
			"Conventions: docs/api/contract.md.",
	}, mounted())
	var buf bytes.Buffer
	buf.WriteString("# Generated. Do not edit: go test ./api -run TestOpenAPI -update\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The checked-in document is exactly what the mounted routes generate.
func TestOpenAPIIsCurrent(t *testing.T) {
	want := generate(t)
	if *update {
		if err := os.WriteFile("openapi.yaml", want, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("openapi.yaml rewritten (%d bytes)", len(want))
		return
	}
	got, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Fatal("openapi.yaml is out of date: run go test ./api -run TestOpenAPI -update and commit the result")
	}
}

// Every mounted route is documented and every documented operation is
// mounted. This reads the document as it is embedded and served, not the
// generator's output.
func TestOpenAPICoversMountedRoutes(t *testing.T) {
	if *update {
		t.Skip("the embedded document is the one from before the update")
	}
	raw, err := api.OpenAPIJSON()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi version %v", doc["openapi"])
	}
	documented := map[string]bool{}
	for _, op := range openapi.Operations(doc) {
		documented[op] = true
	}
	routes := mounted()
	if len(routes) < 100 {
		t.Fatalf("only %d routes mounted: the route list is incomplete", len(routes))
	}
	seen := map[string]bool{}
	var missing []string
	for _, r := range routes {
		key := r.Method + " " + r.Path
		if seen[key] {
			t.Errorf("route mounted twice: %s", key)
		}
		seen[key] = true
		if !documented[key] {
			missing = append(missing, key)
		}
		if r.Summary == "" || r.Tag == "" {
			t.Errorf("route without summary or tag: %s", key)
		}
		if !strings.HasPrefix(r.Path, publicapi.Prefix+"/") && !strings.HasPrefix(r.Path, adminapi.Prefix+"/") {
			t.Errorf("route outside the API prefixes: %s", key)
		}
	}
	var stale []string
	for op := range documented {
		if !seen[op] {
			stale = append(stale, op)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("mounted but not documented:\n  %s", strings.Join(missing, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("documented but not mounted:\n  %s", strings.Join(stale, "\n  "))
	}
	if d := openapi.DanglingRefs(doc); len(d) > 0 {
		t.Errorf("references to schemas that do not exist: %v", d)
	}

	// Every operation says who may call it, and what it answers. Only the
	// sign-in routes of the admin API take no session.
	signIn := map[string]bool{"/auth/login": true, "/auth/passkeys/login/begin": true, "/auth/passkeys/login/finish": true}
	paths, _ := doc["paths"].(map[string]any)
	for p, item := range paths {
		for m, v := range item.(map[string]any) {
			op := v.(map[string]any)
			if _, ok := op["security"]; !ok {
				t.Errorf("%s %s: no security declaration", m, p)
			}
			if strings.HasPrefix(p, adminapi.Prefix+"/") && !signIn[strings.TrimPrefix(p, adminapi.Prefix)] {
				if sec, _ := op["security"].([]any); len(sec) == 0 {
					t.Errorf("%s %s: an admin route must require a session", m, p)
				}
			}
			resp, _ := op["responses"].(map[string]any)
			if len(resp) < 2 {
				t.Errorf("%s %s: responses incomplete", m, p)
			}
		}
	}
	// The contract types are present under their TypeScript names.
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	for _, name := range []string{"Meta", "Page", "Problem", "SiteMeta", "Overview", "GlobeData", "IncidentSummary", "IncidentDetail",
		"TargetStats", "CountrySummary", "NetworkSummary", "CoverageReport", "SessionInfo", "AdminNode", "AdminNodeDetail",
		"AdminOverview", "SystemHealth", "AdminTarget", "MeasurementPlan", "PlanSimulation", "SchedulerStatus", "MeasurementRow"} {
		if schemas[name] == nil {
			t.Errorf("schema %s missing", name)
		}
	}
}
