package e2e

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Origin of the admin API as configured in compose.yml (NETPULSE_ADMIN_URL).
// Mutating requests must name it, together with the CSRF header.
const adminOrigin = "http://admin.e2e.netpulse.example"

// webOrigin is NETPULSE_PUBLIC_URL: the origin of the website, where
// contributors sign in.
const webOrigin = "http://web.e2e.netpulse.example"

// api talks to one server. With a session cookie it is the operations
// center, without one it is an anonymous visitor of the public API.
type api struct {
	base    string
	origin  string
	http    *http.Client
	cookies map[string]*http.Cookie
}

func newAPI(base string) *api {
	return &api{base: strings.TrimRight(base, "/"), origin: adminOrigin, http: &http.Client{Timeout: 30 * time.Second}, cookies: map[string]*http.Cookie{}}
}

// apiError is a non-2xx answer.
type apiError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// do sends a request and returns the raw body of a 2xx answer.
func (a *api) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-NP-CSRF", "1")
		req.Header.Set("Origin", a.origin)
	}
	for _, c := range a.cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(a.cookies, c.Name)
		} else {
			a.cookies[c.Name] = c
		}
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, &apiError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	return raw, nil
}

// call sends a request and decodes the data member of the envelope into out
// (when out is not nil).
func (a *api) call(ctx context.Context, method, path string, body, out any) error {
	raw, err := a.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%s %s: decode envelope: %w", method, path, err)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("%s %s: decode data: %w", method, path, err)
	}
	return nil
}

func (a *api) get(ctx context.Context, path string, out any) error {
	return a.call(ctx, http.MethodGet, path, nil, out)
}

func (a *api) post(ctx context.Context, path string, body, out any) error {
	return a.call(ctx, http.MethodPost, path, body, out)
}

// envelope reads a full response, data and meta.
func (a *api) envelope(ctx context.Context, path string) (raw []byte, data, meta map[string]any, err error) {
	raw, err = a.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	var env struct {
		Data map[string]any `json:"data"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return raw, nil, nil, err
	}
	return raw, env.Data, env.Meta, nil
}

// adminSignIn takes the bootstrap administrator through what the
// operations center demands of a fresh super admin: sign in with the one-time
// password, set an own password, enrol a TOTP second factor.
func (a *api) adminSignIn(ctx context.Context, email, oneTimePassword string) error {
	const prefix = "/api/admin/v1"
	if err := a.post(ctx, prefix+"/auth/login", map[string]string{"email": email, "password": oneTimePassword}, nil); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	newPassword := "e2e-" + oneTimePassword + "-changed"
	if err := a.post(ctx, prefix+"/auth/password/change", map[string]string{
		"current_password": oneTimePassword, "new_password": newPassword}, nil); err != nil {
		return fmt.Errorf("password change: %w", err)
	}
	var setup struct {
		Secret string `json:"secret"`
	}
	if err := a.post(ctx, prefix+"/auth/mfa/setup", nil, &setup); err != nil {
		return fmt.Errorf("mfa setup: %w", err)
	}
	code, err := totp(setup.Secret, time.Now())
	if err != nil {
		return err
	}
	if err := a.post(ctx, prefix+"/auth/mfa/enable", map[string]string{"code": code}, nil); err != nil {
		return fmt.Errorf("mfa enable: %w", err)
	}
	var session map[string]any
	if err := a.get(ctx, prefix+"/session", &session); err != nil {
		return fmt.Errorf("session: %w", err)
	}
	if session["mfa_verified"] != true || session["password_change_required"] == true {
		return fmt.Errorf("session not ready: %v", session)
	}
	return nil
}

// totp computes the RFC 6238 code (SHA-1, 6 digits, 30 seconds) the server
// expects (backend/internal/auth/mfa.go).
func totp(secret string, now time.Time) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(secret, "=")))
	if err != nil {
		return "", fmt.Errorf("totp secret: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(now.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000), nil
}
