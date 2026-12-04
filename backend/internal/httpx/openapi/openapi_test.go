package openapi

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

type inner struct {
	Name string  `json:"name"`
	Note *string `json:"note"`
}

type embedded struct {
	Shared int `json:"shared"`
}

type tree struct {
	Children []tree `json:"children"`
}

type sample struct {
	embedded
	ID       uuid.UUID          `json:"id"`
	At       contract.Time      `json:"at"`
	Until    *contract.Time     `json:"until"`
	Inner    inner              `json:"inner"`
	Maybe    *inner             `json:"maybe"`
	List     []inner            `json:"list"`
	Counts   map[string]int     `json:"counts"`
	Config   contract.Object    `json:"config"`
	Addr     netip.Addr         `json:"addr"`
	Optional string             `json:"optional,omitempty"`
	Hidden   string             `json:"-"`
	Inline   struct{ X bool }   `json:"inline"`
	Any      any                `json:"any"`
	Raw      json.RawMessage    `json:"raw"`
	Values   []*float64         `json:"values"`
	ByKind   map[string][]inner `json:"by_kind"`
	private  int
}

func TestSchemaOfGoTypes(t *testing.T) {
	routes := []httpx.Route{
		{Method: "GET", Path: "/api/v1/things/{id}", Doc: httpx.Doc{Summary: "One thing", Tag: "Things", Query: []string{"range"}, Response: sample{}}},
		{Method: "POST", Path: "/api/admin/v1/things", Doc: httpx.Doc{Summary: "Create", Tag: "Things", Auth: httpx.AuthPermission,
			Permission: "nodes.write", Body: inner{}, Response: []sample{}, Status: 201, Needs: "Simulator"}},
		{Method: "DELETE", Path: "/api/admin/v1/things/{id}", Doc: httpx.Doc{Summary: "Delete", Tag: "Things", Auth: httpx.AuthUser, Status: 204}},
		{Method: "GET", Path: "/api/v1/things.csv", Doc: httpx.Doc{Summary: "Export", Tag: "Things", Produces: "text/csv"}},
		{Method: "GET", Path: "/api/v1/tree", Doc: httpx.Doc{Summary: "Recursive", Tag: "Things", Response: tree{}}},
	}
	doc := Generate(Info{Title: "T", Version: "1"}, routes)
	if got := Operations(doc); !reflect.DeepEqual(got, []string{
		"DELETE /api/admin/v1/things/{id}", "GET /api/v1/things.csv", "GET /api/v1/things/{id}", "GET /api/v1/tree", "POST /api/admin/v1/things"}) {
		t.Fatalf("operations: %v", got)
	}
	if d := DanglingRefs(doc); len(d) != 0 {
		t.Fatalf("dangling refs: %v", d)
	}
	// The document must survive JSON encoding (it is served as JSON).
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	get := func(path ...string) any {
		var cur any = back
		for _, p := range path {
			m, ok := cur.(map[string]any)
			if !ok {
				t.Fatalf("path %v: not an object at %q", path, p)
			}
			cur = m[p]
		}
		return cur
	}
	props := get("components", "schemas", "sample", "properties").(map[string]any)
	want := map[string]string{
		"shared":   `{"type":"integer"}`,
		"id":       `{"format":"uuid","type":"string"}`,
		"at":       `{"format":"date-time","type":"string"}`,
		"until":    `{"format":"date-time","type":["string","null"]}`,
		"inner":    `{"$ref":"#/components/schemas/inner"}`,
		"maybe":    `{"anyOf":[{"$ref":"#/components/schemas/inner"},{"type":"null"}]}`,
		"list":     `{"items":{"$ref":"#/components/schemas/inner"},"type":"array"}`,
		"counts":   `{"additionalProperties":{"type":"integer"},"type":"object"}`,
		"config":   `{"additionalProperties":true,"type":"object"}`,
		"addr":     `{"type":"string"}`,
		"optional": `{"type":"string"}`,
		"inline":   `{"properties":{"X":{"type":"boolean"}},"required":["X"],"type":"object"}`,
		"any":      `{}`,
		"raw":      `{}`,
		"values":   `{"items":{"type":["number","null"]},"type":"array"}`,
		"by_kind":  `{"additionalProperties":{"items":{"$ref":"#/components/schemas/inner"},"type":"array"},"type":"object"}`,
	}
	for k, w := range want {
		got, _ := json.Marshal(props[k])
		if string(got) != w {
			t.Errorf("property %s: %s, want %s", k, got, w)
		}
	}
	if len(props) != len(want) {
		t.Errorf("properties: %d, want %d (hidden and unexported fields must not appear)", len(props), len(want))
	}
	req, _ := json.Marshal(get("components", "schemas", "sample", "required"))
	if string(req) != `["addr","any","at","by_kind","config","counts","id","inline","inner","list","maybe","raw","shared","until","values"]` {
		t.Errorf("required: %s", req)
	}

	post := get("paths", "/api/admin/v1/things", "post").(map[string]any)
	if post["x-permission"] != "nodes.write" || post["x-needs"] != "Simulator" {
		t.Errorf("extensions: %v", post)
	}
	resp := post["responses"].(map[string]any)
	for _, code := range []string{"201", "401", "403", "503", "default"} {
		if resp[code] == nil {
			t.Errorf("response %s missing", code)
		}
	}
	if post["requestBody"] == nil {
		t.Error("request body missing")
	}
	del := get("paths", "/api/admin/v1/things/{id}", "delete", "responses", "204").(map[string]any)
	if del["content"] != nil {
		t.Error("204 must have no content")
	}
	one := get("paths", "/api/v1/things/{id}", "get").(map[string]any)
	if len(one["parameters"].([]any)) != 2 {
		t.Errorf("parameters: %v", one["parameters"])
	}
	envelope := get("paths", "/api/v1/things/{id}", "get", "responses", "200", "content", "application/json", "schema", "properties").(map[string]any)
	if envelope["data"] == nil || envelope["meta"] == nil || envelope["page"] == nil {
		t.Errorf("envelope: %v", envelope)
	}
	if get("paths", "/api/v1/things.csv", "get", "responses", "200", "content", "text/csv") == nil {
		t.Error("csv content type missing")
	}
	if get("components", "schemas", "tree", "properties", "children") == nil {
		t.Error("recursive type missing")
	}
}

func TestOperationID(t *testing.T) {
	if got := operationID("GET", "/api/admin/v1/nodes/{id}/events"); got != "get_api_admin_v1_nodes_by_id_events" {
		t.Fatal(got)
	}
}
