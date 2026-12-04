package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
)

// TestJSONRPC drives the message layer without a database: everything here
// is answered before a tool reads anything.
func TestJSONRPC(t *testing.T) {
	s := New(core.Deps{Options: core.Options{Version: "1.2.3"}})
	type want struct {
		status int
		// code is the JSON-RPC error code, 0 for a result.
		code int
		// id is the expected id of a single answer.
		id string
		// batch is the number of answers of a batch, -1 for a single answer.
		batch int
	}
	cases := []struct {
		name string
		body string
		want want
		// check looks at the result of a single answer.
		check func(t *testing.T, result map[string]any)
	}{
		{"initialize with a supported version", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`,
			want{200, 0, "1", -1}, func(t *testing.T, r map[string]any) {
				if r["protocolVersion"] != "2025-03-26" {
					t.Errorf("protocolVersion %v", r["protocolVersion"])
				}
				info, _ := r["serverInfo"].(map[string]any)
				if info["name"] != "netpulse" || info["version"] != "1.2.3" {
					t.Errorf("serverInfo %v", info)
				}
				caps, _ := r["capabilities"].(map[string]any)
				if _, ok := caps["tools"]; !ok {
					t.Errorf("capabilities %v", caps)
				}
			}},
		{"initialize with 2025-06-18", `{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
			want{200, 0, `"a"`, -1}, func(t *testing.T, r map[string]any) {
				if r["protocolVersion"] != "2025-06-18" {
					t.Errorf("protocolVersion %v", r["protocolVersion"])
				}
			}},
		{"initialize with an unknown version", `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
			want{200, 0, "2", -1}, func(t *testing.T, r map[string]any) {
				if r["protocolVersion"] != protocolVersions[0] {
					t.Errorf("protocolVersion %v, want the newest", r["protocolVersion"])
				}
			}},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, want{202, 0, "", -1}, nil},
		{"cancel notification", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`, want{202, 0, "", -1}, nil},
		{"response of the client", `{"jsonrpc":"2.0","id":9,"result":{}}`, want{202, 0, "", -1}, nil},
		{"ping", `{"jsonrpc":"2.0","id":3,"method":"ping"}`, want{200, 0, "3", -1}, func(t *testing.T, r map[string]any) {
			if len(r) != 0 {
				t.Errorf("ping result %v", r)
			}
		}},
		{"tools/list", `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`, want{200, 0, "4", -1}, func(t *testing.T, r map[string]any) {
			tools, _ := r["tools"].([]any)
			if len(tools) != 12 {
				t.Fatalf("%d tools", len(tools))
			}
			for _, x := range tools {
				tl := x.(map[string]any)
				schema, _ := tl["inputSchema"].(map[string]any)
				ann, _ := tl["annotations"].(map[string]any)
				if schema["type"] != "object" || tl["description"] == "" || ann["readOnlyHint"] != true {
					t.Errorf("tool %v", tl)
				}
			}
		}},
		{"bad JSON", `{"jsonrpc":"2.0",`, want{400, codeParseError, "null", -1}, nil},
		{"empty body", ``, want{400, codeParseError, "null", -1}, nil},
		{"not an object", `"ping"`, want{400, codeInvalidRequest, "null", -1}, nil},
		{"wrong version", `{"jsonrpc":"1.0","id":5,"method":"ping"}`, want{200, codeInvalidRequest, "5", -1}, nil},
		{"null id", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, want{400, codeInvalidRequest, "null", -1}, nil},
		{"object id", `{"jsonrpc":"2.0","id":{},"method":"ping"}`, want{400, codeInvalidRequest, "null", -1}, nil},
		{"no method", `{"jsonrpc":"2.0","id":6}`, want{200, codeInvalidRequest, "6", -1}, nil},
		{"unknown method", `{"jsonrpc":"2.0","id":7,"method":"resources/list"}`, want{200, codeMethodNotFound, "7", -1}, nil},
		{"params not an object", `{"jsonrpc":"2.0","id":8,"method":"tools/list","params":[1]}`, want{200, codeInvalidParams, "8", -1}, nil},
		{"tools/call without name", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{}}`, want{200, codeInvalidParams, "10", -1}, nil},
		{"tools/call unknown tool", `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"delete_everything"}}`, want{200, codeInvalidParams, "11", -1}, nil},
		{"tools/call arguments not an object", `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"get_overview","arguments":[]}}`,
			want{200, codeInvalidParams, "12", -1}, nil},
		{"tools/call unknown argument", `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"list_nodes","arguments":{"ipv4":"x"}}}`,
			want{200, 0, "13", -1}, func(t *testing.T, r map[string]any) {
				if r["isError"] != true {
					t.Errorf("an unknown argument is not a tool error: %v", r)
				}
			}},
		{"tools/call limit out of range", `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"list_nodes","arguments":{"limit":5000}}}`,
			want{200, 0, "14", -1}, func(t *testing.T, r map[string]any) {
				if r["isError"] != true {
					t.Errorf("limit 5000 is not a tool error: %v", r)
				}
			}},
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":2,"method":"nope"}]`,
			want{200, 0, "", 2}, nil},
		{"batch of notifications", `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, want{202, 0, "", -1}, nil},
		{"empty batch", `[]`, want{400, codeInvalidRequest, "null", -1}, nil},
		{"batch with garbage", `[1,{"jsonrpc":"2.0","id":3,"method":"ping"}]`, want{200, 0, "", 2}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, out := s.handle(context.Background(), &caller{}, []byte(c.body))
			if status != c.want.status {
				t.Fatalf("status %d, want %d (%v)", status, c.want.status, out)
			}
			if status == http.StatusAccepted {
				if out != nil {
					t.Fatalf("202 with a body: %v", out)
				}
				return
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if c.want.batch >= 0 {
				var list []map[string]json.RawMessage
				if err := json.Unmarshal(raw, &list); err != nil || len(list) != c.want.batch {
					t.Fatalf("batch answer %s, want %d entries", raw, c.want.batch)
				}
				return
			}
			var resp struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  map[string]any  `json:"result"`
				Error   *rpcError       `json:"error"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				t.Fatalf("%s: %v", raw, err)
			}
			if resp.JSONRPC != "2.0" || string(resp.ID) != c.want.id {
				t.Errorf("jsonrpc %q id %s, want id %s", resp.JSONRPC, resp.ID, c.want.id)
			}
			switch {
			case c.want.code != 0 && (resp.Error == nil || resp.Error.Code != c.want.code):
				t.Fatalf("answer %s, want error %d", raw, c.want.code)
			case c.want.code == 0 && (resp.Error != nil || resp.Result == nil):
				t.Fatalf("answer %s, want a result", raw)
			}
			if c.check != nil {
				c.check(t, resp.Result)
			}
		})
	}
}
