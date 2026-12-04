// Package httpx is the HTTP toolkit shared by the public and the admin API:
// the JSON envelope, problem responses, query parsing, cursors, middleware,
// rate limiting, the response cache and a router that records its routes for
// the OpenAPI document.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// MaxBodyBytes bounds every JSON request body.
const MaxBodyBytes = 1 << 20

// Error is an error with a problem response attached.
type Error struct {
	Status     int
	Code       string
	Title      string
	Detail     string
	Fields     []contract.ProblemField
	RetryAfter int // seconds, for rate_limited and unavailable
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Detail, e.Err)
	}
	return e.Code + ": " + e.Detail
}

func (e *Error) Unwrap() error { return e.Err }

// Field builds one entry of a validation error.
func Field(field, message string) contract.ProblemField {
	return contract.ProblemField{Field: field, Message: message}
}

// Validation is 400 validation.
func Validation(detail string, fields ...contract.ProblemField) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "validation", Title: "Invalid request", Detail: detail, Fields: fields}
}

// Unauthenticated is 401 unauthenticated.
func Unauthenticated(detail string) *Error {
	return &Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Title: "Authentication required", Detail: detail}
}

// MFARequired is 401 mfa_required.
func MFARequired(detail string) *Error {
	return &Error{Status: http.StatusUnauthorized, Code: "mfa_required", Title: "Second factor required", Detail: detail}
}

// Forbidden is 403 forbidden.
func Forbidden(detail string) *Error {
	return &Error{Status: http.StatusForbidden, Code: "forbidden", Title: "Not allowed", Detail: detail}
}

// PasswordChangeRequired is 403 password_change_required (additive code).
func PasswordChangeRequired() *Error {
	return &Error{Status: http.StatusForbidden, Code: "password_change_required", Title: "Password change required",
		Detail: "Set a new password before using this account."}
}

// NotFound is 404 not_found.
func NotFound(what string) *Error {
	return &Error{Status: http.StatusNotFound, Code: "not_found", Title: "Not found", Detail: what + " not found."}
}

// Conflict is 409 conflict.
func Conflict(detail string) *Error {
	return &Error{Status: http.StatusConflict, Code: "conflict", Title: "Conflict", Detail: detail}
}

// TooLarge is 413 too_large.
func TooLarge(detail string) *Error {
	return &Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Title: "Request too large", Detail: detail}
}

// RateLimited is 429 rate_limited.
func RateLimited(retryAfterSec int) *Error {
	if retryAfterSec < 1 {
		retryAfterSec = 1
	}
	return &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Title: "Too many requests",
		Detail: "Rate limit exceeded. Retry later.", RetryAfter: retryAfterSec}
}

// Unavailable is 503 unavailable. Use it for a dependency that is not wired
// or not reachable. Never answer with made-up data instead.
func Unavailable(detail string) *Error {
	return &Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Title: "Service unavailable", Detail: detail}
}

// Internal wraps an unexpected error as 500. The cause is logged, not sent.
func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "internal", Title: "Internal error",
		Detail: "The server could not complete the request.", Err: err}
}

// AsError maps any error to an *Error.
func AsError(err error) *Error {
	var e *Error
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, pgx.ErrNoRows):
		return NotFound("Resource")
	case errors.As(err, &tooBig):
		return TooLarge("The request body is too large.")
	case errors.Is(err, context.DeadlineExceeded):
		u := Unavailable("The request took too long.")
		u.Err = err
		return u
	}
	return Internal(err)
}

// WriteProblem writes err as application/problem+json.
func WriteProblem(w http.ResponseWriter, r *http.Request, err error) {
	e := AsError(err)
	log := LoggerFrom(r.Context())
	switch {
	case e.Status >= 500 && !errors.Is(err, context.Canceled):
		log.LogAttrs(r.Context(), slog.LevelError, "request failed", slog.String("code", e.Code),
			slog.String("path", r.URL.Path), slog.Any("error", err))
	case e.Err != nil:
		// A client error with a cause from below (a ClickHouse cap, for
		// example): the client sees only the detail, the operator needs the
		// cause to tell a heavy query from a struggling server.
		log.LogAttrs(r.Context(), slog.LevelWarn, "request refused", slog.String("code", e.Code),
			slog.String("path", r.URL.Path), slog.Any("error", e.Err))
	}
	if sw, ok := w.(*statusWriter); ok && sw.status != 0 {
		return // the response has started (stream); nothing sensible can be written
	}
	p := contract.Problem{
		Type: "urn:netpulse:problem:" + e.Code, Title: e.Title, Status: e.Status, Detail: e.Detail,
		Code: e.Code, Errors: e.Fields, RetryAfterSec: e.RetryAfter,
	}
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	h.Set("Cache-Control", "no-store")
	if e.RetryAfter > 0 {
		h.Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// HandlerFunc is a handler that returns its error instead of writing it.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP implements http.Handler.
func (f HandlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := f(w, r); err != nil {
		WriteProblem(w, r, err)
	}
}

// Encode marshals v after replacing nil slices and maps with empty ones, so
// that arrays and records of the contract are never null.
func Encode(v any) ([]byte, error) {
	if v != nil {
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Pointer {
			p := reflect.New(rv.Type())
			p.Elem().Set(rv)
			rv = p
		}
		fixNil(rv)
		v = rv.Interface()
	}
	return json.Marshal(v)
}

var marshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()

func isContainer(k reflect.Kind) bool {
	return k == reflect.Struct || k == reflect.Slice || k == reflect.Map || k == reflect.Interface || k == reflect.Pointer
}

func fixNil(v reflect.Value) {
	t := v.Type()
	if t.Kind() != reflect.Pointer && (t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType)) {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			fixNil(v.Elem())
		}
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		e := v.Elem()
		if e.Kind() == reflect.Pointer {
			fixNil(e)
		} else if isContainer(e.Kind()) && v.CanSet() {
			c := reflect.New(e.Type()).Elem()
			c.Set(e)
			fixNil(c)
			v.Set(c)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				fixNil(f)
			}
		}
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return
		}
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeSlice(t, 0, 0))
			}
			return
		}
		if isContainer(t.Elem().Kind()) {
			for i := 0; i < v.Len(); i++ {
				fixNil(v.Index(i))
			}
		}
	case reflect.Map:
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeMap(t))
			}
			return
		}
		if !isContainer(t.Elem().Kind()) {
			return
		}
		for _, k := range v.MapKeys() {
			c := reflect.New(t.Elem()).Elem()
			c.Set(v.MapIndex(k))
			fixNil(c)
			v.SetMapIndex(k, c)
		}
	}
}

// JSON writes v with the given status.
func JSON(w http.ResponseWriter, status int, v any) error {
	b, err := Encode(v)
	if err != nil {
		return Internal(fmt.Errorf("httpx: encode response: %w", err))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b)
	return nil
}

// NewMeta returns the meta block of a response generated at now.
func NewMeta(now time.Time) contract.Meta { return contract.Meta{GeneratedAt: contract.T(now)} }

// Data writes a success envelope. Responses are private by default; public
// cacheable responses go through Cache.Serve.
func Data(w http.ResponseWriter, status int, data any, meta contract.Meta, page *contract.Page) error {
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	return JSON(w, status, contract.Envelope{Data: data, Meta: meta, Page: page})
}

// OK writes 200 with an envelope.
func OK(w http.ResponseWriter, data any, meta contract.Meta) error {
	return Data(w, http.StatusOK, data, meta, nil)
}

// List writes 200 with an envelope and a page block.
func List(w http.ResponseWriter, data any, meta contract.Meta, page contract.Page) error {
	return Data(w, http.StatusOK, data, meta, &page)
}

// Created writes 201 with an envelope.
func Created(w http.ResponseWriter, data any, meta contract.Meta) error {
	return Data(w, http.StatusCreated, data, meta, nil)
}

// NoContent writes 204.
func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Decode reads a JSON request body into dst. Unknown fields are ignored so
// that a client may send back an object it received.
func Decode(w http.ResponseWriter, r *http.Request, dst any) error {
	body := http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	dec := json.NewDecoder(body)
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return TooLarge("The request body is larger than 1 MiB.")
		}
		if errors.Is(err, io.EOF) {
			return Validation("The request body is empty. Send a JSON object.")
		}
		return Validation("The request body is not valid JSON for this endpoint: " + jsonErrText(err))
	}
	// Only white space may follow. dec.More() is not enough: it reports
	// false for a stray "]" or "}".
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Validation("The request body must contain exactly one JSON value.")
	}
	return nil
}

func jsonErrText(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return fmt.Sprintf("field %q has the wrong type.", te.Field)
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Sprintf("syntax error at offset %d.", se.Offset)
	}
	return "malformed input."
}
