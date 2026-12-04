package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// JSON-RPC 2.0 error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Protocol versions this server speaks, newest first. initialize answers
// with the version the client asked for when it is one of them, otherwise
// with the newest.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

func supportedVersion(v string) bool {
	for _, x := range protocolVersions {
		if x == v {
			return true
		}
	}
	return false
}

// rpcMessage is any incoming JSON-RPC message: request, notification or a
// response of the client. ID is raw so that absent ("") and null differ.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

func rpcResult(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func rpcFailure(id json.RawMessage, code int, message string) *rpcResponse {
	if len(id) == 0 {
		id = nullID
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

func writeRPC(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(rpcFailure(nil, codeInternalError, "The answer could not be encoded."))
		status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpx.MaxBodyBytes))
	if err != nil {
		return nil, httpx.AsError(err)
	}
	return b, nil
}

// validID reports whether a request ID is a string or a number. Null is not
// allowed by MCP.
func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return false
	}
	switch c := id[0]; {
	case c == '"':
		var s string
		return json.Unmarshal(id, &s) == nil
	case c == '-' || (c >= '0' && c <= '9'):
		var n json.Number
		return json.Unmarshal(id, &n) == nil
	}
	return false
}

// handle processes a POST body and returns the HTTP status and the body to
// send, nil for none (202: only notifications and responses).
func (s *Server) handle(ctx context.Context, c *caller, body []byte) (int, any) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return http.StatusBadRequest, rpcFailure(nil, codeParseError, "Parse error: the body is not valid JSON.")
	}
	if trimmed[0] != '[' {
		resp := s.handleOne(ctx, c, trimmed)
		switch {
		case resp == nil:
			return http.StatusAccepted, nil
		case resp.Error != nil && (resp.Error.Code == codeInvalidRequest || resp.Error.Code == codeParseError) && bytes.Equal(resp.ID, nullID):
			return http.StatusBadRequest, resp
		}
		return http.StatusOK, resp
	}
	var batch []json.RawMessage
	if err := json.Unmarshal(trimmed, &batch); err != nil {
		return http.StatusBadRequest, rpcFailure(nil, codeParseError, "Parse error: the batch is not a JSON array.")
	}
	if len(batch) == 0 {
		return http.StatusBadRequest, rpcFailure(nil, codeInvalidRequest, "Invalid request: the batch is empty.")
	}
	out := []*rpcResponse{}
	for _, raw := range batch {
		if resp := s.handleOne(ctx, c, raw); resp != nil {
			out = append(out, resp)
		}
	}
	if len(out) == 0 {
		return http.StatusAccepted, nil
	}
	return http.StatusOK, out
}

// handleOne processes one message. nil means no answer (notification, or a
// response of the client).
func (s *Server) handleOne(ctx context.Context, c *caller, raw json.RawMessage) *rpcResponse {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return rpcFailure(nil, codeInvalidRequest, "Invalid request: a message must be a JSON object.")
	}
	var m rpcMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return rpcFailure(nil, codeInvalidRequest, "Invalid request: "+err.Error())
	}
	hasID := len(m.ID) > 0
	if hasID && !validID(m.ID) {
		return rpcFailure(nil, codeInvalidRequest, "Invalid request: id must be a string or a number.")
	}
	if m.JSONRPC != "2.0" {
		return rpcFailure(m.ID, codeInvalidRequest, `Invalid request: jsonrpc must be "2.0".`)
	}
	if m.Method == "" {
		if hasID && (len(m.Result) > 0 || len(m.Error) > 0) {
			return nil // a response of the client: this server never asks anything
		}
		return rpcFailure(m.ID, codeInvalidRequest, "Invalid request: method is missing.")
	}
	if !hasID {
		// Notifications (notifications/initialized, notifications/cancelled,
		// ...) change nothing on a server without sessions.
		return nil
	}
	if len(m.Params) > 0 && !bytes.Equal(m.Params, nullID) && bytes.TrimSpace(m.Params)[0] != '{' {
		return rpcFailure(m.ID, codeInvalidParams, "Invalid params: params must be an object.")
	}
	switch m.Method {
	case "initialize":
		return rpcResult(m.ID, s.initialize(c, m.Params))
	case "ping":
		return rpcResult(m.ID, struct{}{})
	case "tools/list":
		return rpcResult(m.ID, map[string]any{"tools": s.listTools(c)})
	case "tools/call":
		res, rerr := s.callTool(ctx, c, m.Params)
		if rerr != nil {
			rerr.ID = m.ID
			return rerr
		}
		return rpcResult(m.ID, res)
	}
	return rpcFailure(m.ID, codeMethodNotFound, "Method not found: "+m.Method)
}

const serverInstructions = `Read-only view of a NetPulse installation, the same data an operator sees in the Operations Center. ` +
	`Nothing can be changed through these tools. Start with get_overview, then drill down. ` +
	`null means "no data", never zero. Nodes are identified by their ID only: names, owners, addresses and exact locations are withheld on purpose. ` +
	`Strings may contain markers such as [redacted:ip], [redacted:email], [redacted:url] or [redacted:host]: the server removed that part before answering.`

const writeInstructions = `View of a NetPulse installation, the same data an operator sees in the Operations Center. ` +
	`This token may also change a few things: switch a discovery source on or off, sync a source now, approve or reject targets in the review queue, ` +
	`approve pending nodes, and change an editable runtime setting. Every change runs with the permissions of the token's account, is checked ` +
	`like a click in the Operations Center and is written to the audit log with the name of the token. Read the current state first and change only ` +
	`what the user asked for. Start with get_overview, then drill down. ` +
	`null means "no data", never zero. Nodes are identified by their ID only: names, owners, addresses and exact locations are withheld on purpose. ` +
	`Strings may contain markers such as [redacted:ip], [redacted:email], [redacted:url], [redacted:host] or [redacted:name]: the server removed that part before answering.`

func (s *Server) initialize(c *caller, params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := protocolVersions[0]
	if supportedVersion(p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	serverVersion := strings.TrimSpace(s.d.Options.Version)
	if serverVersion == "" {
		serverVersion = "dev"
	}
	title, instructions := "NetPulse Operations Center (read-only)", serverInstructions
	if c.canWrite() {
		title, instructions = "NetPulse Operations Center (read and change)", writeInstructions
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": "netpulse", "title": title, "version": serverVersion},
		"instructions":    instructions,
	}
}
