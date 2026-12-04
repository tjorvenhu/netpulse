package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi/core"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// maxReadBytes bounds the answer of one internal read.
const maxReadBytes = 16 << 20

// apiError is a problem answer of an admin route. Tools report it as a tool
// error (isError), so the assistant can correct its arguments.
type apiError struct {
	Status int
	Code   string
	Detail string
	Fields []contract.ProblemField
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("%s (HTTP %d)", e.Detail, e.Status)
	for _, f := range e.Fields {
		msg += fmt.Sprintf("; %s: %s", f.Field, f.Message)
	}
	return msg
}

// page is the paging block of a list answer.
type page struct {
	NextCursor *string `json:"next_cursor"`
	Total      *int64  `json:"total"`
}

// read runs GET path (below the admin API prefix) in process with the
// identity of the caller and decodes the data of the envelope into dst. It
// returns the paging block of a list.
//
// The reading tools only ever send GET. The identity of a read token is
// read-only, so even a route that wrongly served a mutation under GET would
// refuse it for lack of a write permission.
func (s *Server) read(ctx context.Context, c *caller, path string, q url.Values, dst any) (*page, error) {
	return s.do(ctx, c, http.MethodGet, path, q, nil, dst)
}

// write runs a mutating request (POST, PATCH) on path in process with the
// identity of the caller, a JSON body and the CSRF header and origin of the
// operations center, so it passes the same middleware, permission check,
// validation and audit as a click in the operations center. Only the tools
// of writeToolset call it, and only for a token of scope write.
func (s *Server) write(ctx context.Context, c *caller, method, path string, body, dst any) error {
	if method == http.MethodGet || !c.id.CanWriteThroughToken() {
		return errors.New("mcp: write without a write token")
	}
	_, err := s.do(ctx, c, method, path, nil, body, dst)
	return err
}

func (s *Server) do(ctx context.Context, c *caller, method, path string, q url.Values, body, dst any) (*page, error) {
	if s.admin == nil {
		return nil, errors.New("mcp: not mounted")
	}
	target := core.Prefix + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("mcp: encode body of %s: %w", path, err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(auth.WithIdentity(ctx, c.id), method, target, rd)
	if err != nil {
		return nil, fmt.Errorf("mcp: build %s %s: %w", method, path, err)
	}
	req.RemoteAddr = c.req.RemoteAddr
	req.Header.Set("Accept", "application/json")
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpx.HeaderCSRF, "1")
		req.Header.Set("Origin", httpx.Origin(s.d.Options.AdminURL))
	}
	if rid := httpx.RequestIDFrom(ctx); rid != "" {
		req.Header.Set("X-Request-Id", rid)
	}
	rec := &recorder{header: http.Header{}}
	s.admin.ServeHTTP(rec, req)
	if rec.overflow {
		return nil, fmt.Errorf("mcp: answer of %s exceeds %d bytes", path, maxReadBytes)
	}
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 400 {
		var p contract.Problem
		if err := json.Unmarshal(rec.body.Bytes(), &p); err != nil || p.Code == "" {
			return nil, &apiError{Status: status, Code: "error", Detail: http.StatusText(status)}
		}
		return nil, &apiError{Status: status, Code: p.Code, Detail: p.Detail, Fields: p.Errors}
	}
	if dst == nil {
		return nil, nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
		Page *page           `json:"page"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &env); err != nil {
		return nil, fmt.Errorf("mcp: decode %s: %w", path, err)
	}
	if err := json.Unmarshal(env.Data, dst); err != nil {
		return nil, fmt.Errorf("mcp: decode data of %s: %w", path, err)
	}
	return env.Page, nil
}

// recorder is the response writer of an internal read.
type recorder struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.body.Len()+len(b) > maxReadBytes {
		r.overflow = true
		return 0, errors.New("mcp: answer too large")
	}
	return r.body.Write(b)
}
