package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
)

func TestTokenRoutes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	analyst := e.sessions[auth.RoleAnalyst]

	cases := []struct {
		name   string
		body   map[string]any
		status int
		field  string
		days   int
	}{
		{"default expiry", map[string]any{"name": "Claude Code laptop"}, 201, "", 30},
		{"one day", map[string]any{"name": "short", "expires_in_days": 1}, 201, "", 1},
		{"ninety days", map[string]any{"name": "long", "expires_in_days": 90}, 201, "", 90},
		{"too long", map[string]any{"name": "x", "expires_in_days": 91}, 400, "expires_in_days", 0},
		{"negative", map[string]any{"name": "x", "expires_in_days": -1}, 400, "expires_in_days", 0},
		{"no name", map[string]any{"name": "  "}, 400, "name", 0},
		{"name too long", map[string]any{"name": strings.Repeat("n", 81)}, 400, "name", 0},
	}
	var first struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Prefix     string `json:"prefix"`
		Token      string `json:"token"`
		ExpiresAt  string `json:"expires_at"`
		LastUsedAt *string
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := e.admin("POST", "/operator-tokens", analyst, c.body)
			if r.status != c.status {
				t.Fatalf("%d %s, want %d", r.status, r.raw, c.status)
			}
			if c.status != 201 {
				if c.field != "" && !strings.Contains(string(r.raw), `"field":"`+c.field+`"`) {
					t.Errorf("no error for %s in %s", c.field, r.raw)
				}
				return
			}
			var env struct {
				Data struct {
					ID        string `json:"id"`
					Name      string `json:"name"`
					Prefix    string `json:"prefix"`
					Token     string `json:"token"`
					ExpiresAt string `json:"expires_at"`
				} `json:"data"`
			}
			if err := json.Unmarshal(r.raw, &env); err != nil {
				t.Fatal(err)
			}
			d := env.Data
			if !strings.HasPrefix(d.Token, "npo_"+d.Prefix+"_") || len(d.Prefix) != 8 {
				t.Errorf("token %q prefix %q", d.Token, d.Prefix)
			}
			exp, err := time.Parse(time.RFC3339, d.ExpiresAt)
			if err != nil || !exp.Equal(e.clock().Add(time.Duration(c.days)*24*time.Hour)) {
				t.Errorf("expires_at %s, want %d days from now", d.ExpiresAt, c.days)
			}
			if first.ID == "" {
				first.ID, first.Prefix, first.Token = d.ID, d.Prefix, d.Token
			}
		})
	}

	// The list carries no secret and only own tokens.
	list := e.admin("GET", "/operator-tokens", analyst, nil)
	if list.status != 200 || strings.Contains(string(list.raw), first.Token) || strings.Contains(string(list.raw), "token_hash") {
		t.Fatalf("list: %d %s", list.status, list.raw)
	}
	var tokens []map[string]any
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(list.raw, &env)
	_ = json.Unmarshal(env.Data, &tokens)
	// One token from newEnv plus three created here.
	if len(tokens) != 4 {
		t.Errorf("%d tokens listed, want 4", len(tokens))
	}
	if other := e.admin("GET", "/operator-tokens", e.sessions[auth.RoleOperator], nil); strings.Contains(string(other.raw), first.ID) {
		t.Error("another account sees the token")
	}

	// Revoking: not someone else's, then the own one once.
	if r := e.admin("DELETE", "/operator-tokens/"+first.ID, e.sessions[auth.RoleOperator], nil); r.status != 404 {
		t.Errorf("revoke a foreign token: %d %s", r.status, r.raw)
	}
	if r := e.admin("DELETE", "/operator-tokens/"+first.ID, analyst, nil); r.status != 204 {
		t.Fatalf("revoke: %d %s", r.status, r.raw)
	}
	if r := e.admin("DELETE", "/operator-tokens/"+first.ID, analyst, nil); r.status != 404 {
		t.Errorf("revoke twice: %d %s", r.status, r.raw)
	}
	if r := e.admin("DELETE", "/operator-tokens/"+uuid.NewString(), analyst, nil); r.status != 404 {
		t.Errorf("revoke unknown: %d %s", r.status, r.raw)
	}
	if r := e.post(first.Token, ping); r.status != 401 {
		t.Errorf("revoked token still works: %d %s", r.status, r.raw)
	}

	// Both changes are in the audit log, without the secret.
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE entity_id = $1 AND actor_id = $2
		AND action IN ('operator_token.create', 'operator_token.revoke')`, first.ID, e.users[auth.RoleAnalyst]).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d audit rows, want 2 (%v)", n, err)
	}
	var leaked int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%'`, first.Token).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("the token is in the audit log (%d, %v)", leaked, err)
	}

	// At most ten active tokens per account.
	op := e.sessions[auth.RoleOperator]
	for i := 0; i < 9; i++ { // newEnv created one already
		if r := e.admin("POST", "/operator-tokens", op, map[string]any{"name": "t"}); r.status != 201 {
			t.Fatalf("token %d: %d %s", i+2, r.status, r.raw)
		}
	}
	if r := e.admin("POST", "/operator-tokens", op, map[string]any{"name": "t"}); r.status != 409 {
		t.Errorf("eleventh token: %d %s", r.status, r.raw)
	}

	// Without a session the routes are closed.
	if r := e.admin("GET", "/operator-tokens", "", nil); r.status != 401 {
		t.Errorf("list without a session: %d", r.status)
	}
}
