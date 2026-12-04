package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// tool is one MCP tool. run returns the value the tool answers with; it must
// encode as a JSON object.
type tool struct {
	Name        string
	Title       string
	Description string
	Input       map[string]any
	run         func(inv *invocation, args json.RawMessage) (any, error)

	// Write marks a tool that changes something. Only a token of scope
	// write sees and calls it; Destructive and Idempotent are its MCP hints.
	Write       bool
	Destructive bool
	Idempotent  bool
}

// annotations are the MCP tool annotations.
func (t *tool) annotations() map[string]any {
	if !t.Write {
		return map[string]any{"title": t.Title, "readOnlyHint": true, "destructiveHint": false,
			"idempotentHint": true, "openWorldHint": false}
	}
	return map[string]any{"title": t.Title, "readOnlyHint": false, "destructiveHint": t.Destructive,
		"idempotentHint": t.Idempotent, "openWorldHint": false}
}

// invocation is one tools/call.
type invocation struct {
	s     *Server
	ctx   context.Context
	c     *caller
	clean scrubber
}

// read is Server.read for this call.
func (inv *invocation) read(path string, q url.Values, dst any) (*page, error) {
	return inv.s.read(inv.ctx, inv.c, path, q, dst)
}

// write is Server.write for this call.
func (inv *invocation) write(method, path string, body, dst any) error {
	return inv.s.write(inv.ctx, inv.c, method, path, body, dst)
}

// hide adds literal strings the last pass removes from the whole result.
func (inv *invocation) hide(terms ...string) { inv.clean = inv.clean.withTerms(terms...) }

// hideInstance hides the name of a server process ("host:pid") and its host.
func (inv *invocation) hideInstance(name string) {
	inv.hide(name)
	if i := strings.LastIndex(name, ":"); i > 0 {
		inv.hide(name[:i])
	}
}

// argError is an argument the tool cannot use.
type argError struct{ msg string }

func (e *argError) Error() string { return e.msg }

// decodeArgs decodes the arguments strictly: an unknown argument is an error
// the assistant sees.
func decodeArgs(raw json.RawMessage, dst any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return &argError{msg: "Invalid arguments: " + err.Error()}
	}
	return nil
}

// limitArg checks an optional limit and returns it or def.
func limitArg(v *int, def, max int) (int, error) {
	if v == nil {
		return def, nil
	}
	if *v < 1 || *v > max {
		return 0, &argError{msg: fmt.Sprintf("Invalid arguments: limit must be between 1 and %d.", max)}
	}
	return *v, nil
}

// setList sets a query parameter to a comma separated list.
func setList(q url.Values, name string, values []string) {
	if len(values) > 0 {
		q.Set(name, strings.Join(values, ","))
	}
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content           []toolContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError"`
}

func toolFailure(msg string) toolResult {
	return toolResult{Content: []toolContent{{Type: "text", Text: msg}}, IsError: true}
}

// listTools is the answer of tools/list. The tools that change something
// are listed only for a token of scope write.
func (s *Server) listTools(c *caller) []map[string]any {
	out := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		if t.Write && !c.canWrite() {
			continue
		}
		out = append(out, map[string]any{
			"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": t.Input,
			"annotations": t.annotations(),
		})
	}
	return out
}

// callTool runs tools/call. A protocol error (no name, unknown tool) is a
// JSON-RPC error; everything the tool reports is a result with isError.
func (s *Server) callTool(ctx context.Context, c *caller, params json.RawMessage) (any, *rpcResponse) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Name == "" {
		return nil, rpcFailure(nil, codeInvalidParams, "Invalid params: tools/call needs a tool name.")
	}
	t := s.byName[p.Name]
	// A read token is told the same as for a tool that does not exist.
	if t == nil || (t.Write && !c.canWrite()) {
		return nil, rpcFailure(nil, codeInvalidParams, "Unknown tool: "+p.Name)
	}
	if a := bytes.TrimSpace(p.Arguments); len(a) > 0 && a[0] != '{' && !bytes.Equal(a, []byte("null")) {
		return nil, rpcFailure(nil, codeInvalidParams, "Invalid params: arguments must be an object.")
	}
	if t.Write {
		if d := s.limiter.Allow("mcp-write|"+c.id.TokenID.String(), RateWritesPerTokenPerMin, time.Minute); !d.Allowed {
			return toolFailure(fmt.Sprintf("Too many changes: a token may call the tools that change something %d times per minute. Try again in %d seconds.",
				RateWritesPerTokenPerMin, d.ResetSec())), nil
		}
	}
	inv := &invocation{s: s, ctx: ctx, c: c}
	out, err := t.run(inv, p.Arguments)
	if err != nil {
		var ae *apiError
		var arg *argError
		switch {
		case errors.As(err, &arg):
			return toolFailure(inv.clean.text(arg.msg)), nil
		case errors.As(err, &ae):
			return toolFailure(inv.clean.text(ae.Error())), nil
		}
		s.logger(ctx).ErrorContext(ctx, "mcp tool failed", "tool", t.Name, "error", err)
		return toolFailure("The tool failed on the server. Request ID: " + httpx.RequestIDFrom(ctx)), nil
	}
	return s.result(inv, out)
}

// result encodes a tool answer, runs the last pass over it and wraps it as
// text and structured content.
func (s *Server) result(inv *invocation, out any) (any, *rpcResponse) {
	b, err := json.Marshal(out)
	if err != nil {
		return nil, rpcFailure(nil, codeInternalError, "The tool answer could not be encoded.")
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, rpcFailure(nil, codeInternalError, "The tool answer could not be encoded.")
	}
	v = inv.clean.value(v)
	text, err := json.Marshal(v)
	if err != nil {
		return nil, rpcFailure(nil, codeInternalError, "The tool answer could not be encoded.")
	}
	return toolResult{Content: []toolContent{{Type: "text", Text: string(text)}}, StructuredContent: v}, nil
}

// JSON schema helpers for the input schemas.

func object(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

func strArg(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func intArg(desc string, min, max, def int) map[string]any {
	return map[string]any{"type": "integer", "description": desc, "minimum": min, "maximum": max, "default": def}
}

func boolArg(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func enumList(desc string, values ...string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "string", "enum": values}}
}

func strList(desc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "string"}}
}
