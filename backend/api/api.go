// Package api embeds the OpenAPI document of the public and the admin API.
//
// openapi.yaml is generated from the routes the two APIs register and from
// their Go types. Regenerate it after changing a route:
//
//	go test ./api -run TestOpenAPI -update
package api

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed openapi.yaml
var openAPIYAML []byte

// OpenAPIYAML returns the document as checked in.
func OpenAPIYAML() []byte { return openAPIYAML }

var (
	jsonOnce sync.Once
	jsonDoc  []byte
	jsonErr  error
)

// OpenAPIJSON returns the document as JSON, as served at
// /api/v1/openapi.json.
func OpenAPIJSON() ([]byte, error) {
	jsonOnce.Do(func() {
		var doc map[string]any
		if err := yaml.Unmarshal(openAPIYAML, &doc); err != nil {
			jsonErr = fmt.Errorf("api: parse openapi.yaml: %w", err)
			return
		}
		jsonDoc, jsonErr = json.Marshal(doc)
	})
	return jsonDoc, jsonErr
}
