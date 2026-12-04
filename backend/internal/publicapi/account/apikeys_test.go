package account

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAPIKeyLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	aliceID := e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	expires := e.clock.Now().Add(48 * time.Hour).Format(time.RFC3339)
	created := data(a.must(201, "POST", "/me/api-keys", map[string]any{"name": " Dashboard ", "scopes": []string{"read", "explore", "read"}, "expires_at": expires}))
	plain, _ := created["key"].(string)
	keyID, _ := created["id"].(string)
	if !strings.HasPrefix(plain, "np_"+created["prefix"].(string)+"_") || created["name"] != "Dashboard" ||
		fmt.Sprint(created["scopes"]) != "[read explore]" || created["rate_limit_per_min"] != float64(120) || created["expires_at"] == nil {
		t.Fatalf("created key: %v", created)
	}
	if k, err := e.svc.AuthenticateAPIKey(ctx, plain); err != nil || k.UserID == nil || *k.UserID != aliceID {
		t.Fatalf("the new key does not authenticate: %v", err)
	}

	// The full key is shown once: not in the list, not in the database, not in
	// the audit log.
	seenBefore := a.seen.Len()
	keys := list(a.must(200, "GET", "/me/api-keys", nil))
	if len(keys) != 1 || keys[0].(map[string]any)["id"] != keyID || keys[0].(map[string]any)["key"] != nil {
		t.Fatalf("list: %v", keys)
	}
	if strings.Contains(a.seen.String()[seenBefore:], plain) || strings.Contains(a.seen.String()[seenBefore:], strings.TrimPrefix(plain, "np_"+created["prefix"].(string)+"_")) {
		t.Fatal("the list shows the key")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE details::text LIKE '%' || $1 || '%'`, strings.SplitN(plain, "_", 3)[2]); n != 0 {
		t.Fatal("the key secret is in the audit log")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'api_key.create' AND entity_id = $1 AND actor_id = $2 AND details->>'prefix' = $3`,
		keyID, aliceID, created["prefix"]); n != 1 {
		t.Fatalf("audit rows for the create: %d", n)
	}

	// An API key is not an identity for the account routes.
	byKey := e.anonymous()
	byKey.bearer = plain
	if rec, body := byKey.do("GET", "/me/api-keys", nil); rec.Code != 401 {
		t.Fatalf("API key on /me: %d %v", rec.Code, body)
	}

	// Rotation: a new key with the same properties, the old one is dead.
	rotated := data(a.must(201, "POST", "/me/api-keys/"+keyID+"/rotate", nil))
	newPlain, _ := rotated["key"].(string)
	if newPlain == "" || newPlain == plain || rotated["id"] == keyID || rotated["name"] != "Dashboard" ||
		fmt.Sprint(rotated["scopes"]) != "[read explore]" || rotated["expires_at"] != created["expires_at"] {
		t.Fatalf("rotated key: %v", rotated)
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, plain); err == nil {
		t.Fatal("the old key still authenticates after rotation")
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, newPlain); err != nil {
		t.Fatalf("the rotated key does not authenticate: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'api_key.rotate' AND entity_id = $1 AND details->'replaces'->>'id' = $2`, rotated["id"], keyID); n != 1 {
		t.Fatalf("audit rows for the rotation: %d", n)
	}
	a.must(404, "POST", "/me/api-keys/"+keyID+"/rotate", nil) // already revoked
	keys = list(a.must(200, "GET", "/me/api-keys", nil))
	if len(keys) != 2 || keys[0].(map[string]any)["revoked_at"] != nil || keys[1].(map[string]any)["revoked_at"] == nil {
		t.Fatalf("list after rotation: %v", keys)
	}

	// Revoke.
	newID := rotated["id"].(string)
	a.must(204, "DELETE", "/me/api-keys/"+newID, nil)
	if _, err := e.svc.AuthenticateAPIKey(ctx, newPlain); err == nil {
		t.Fatal("a revoked key still authenticates")
	}
	a.must(404, "DELETE", "/me/api-keys/"+newID, nil)
	a.must(404, "DELETE", "/me/api-keys/not-a-uuid", nil)
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'api_key.revoke' AND entity_id = $1`, newID); n != 1 {
		t.Fatalf("audit rows for the revoke: %d", n)
	}
}

func TestAPIKeyValidationAndCap(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")

	for name, tc := range map[string]struct {
		body  any
		field string
	}{
		"no name":         {map[string]any{"name": "  "}, "name"},
		"unknown scope":   {map[string]any{"name": "k", "scopes": []string{"admin"}}, "scopes"},
		"own rate limit":  {map[string]any{"name": "k", "rate_limit_per_min": 6000}, "rate_limit_per_min"},
		"past expiry":     {map[string]any{"name": "k", "expires_at": e.clock.Now().Add(-time.Hour).Format(time.RFC3339)}, "expires_at"},
		"expiry no time":  {`{"name":"k","expires_at":"tomorrow"}`, ""},
		"not json":        {`{"name":`, ""},
		"scopes no array": {`{"name":"k","scopes":"read"}`, ""},
	} {
		rec, body := a.do("POST", "/me/api-keys", tc.body)
		if rec.Code != 400 || problemCode(body) != "validation" || problemFields(body) != tc.field {
			t.Errorf("%s: %d %v", name, rec.Code, body)
		}
	}
	if n := e.count(`SELECT count(*) FROM api_keys`); n != 0 {
		t.Fatalf("refused requests created %d keys", n)
	}

	// At most 10 active keys. A revoked key frees a slot, a rotation needs none.
	var first string
	for i := 0; i < 10; i++ {
		k := data(a.must(201, "POST", "/me/api-keys", map[string]any{"name": fmt.Sprintf("key %d", i)}))
		if i == 0 {
			first = k["id"].(string)
		}
	}
	if rec, body := a.do("POST", "/me/api-keys", map[string]any{"name": "one too many"}); rec.Code != 409 || problemCode(body) != "conflict" {
		t.Fatalf("eleventh key: %d %v", rec.Code, body)
	}
	rotated := data(a.must(201, "POST", "/me/api-keys/"+first+"/rotate", nil))
	a.must(204, "DELETE", "/me/api-keys/"+rotated["id"].(string), nil)
	a.must(201, "POST", "/me/api-keys", map[string]any{"name": "fits again"})
	if n := e.count(`SELECT count(*) FROM api_keys WHERE revoked_at IS NULL`); n != 10 {
		t.Fatalf("active keys: %d", n)
	}
}

func TestAPIKeysOfAnotherUser(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.user("alice@example.org", "contributor")
	e.user("bob@example.org", "contributor")
	a, b := e.login("alice@example.org"), e.login("bob@example.org")

	bobKey := data(b.must(201, "POST", "/me/api-keys", map[string]any{"name": "bob private key"}))
	bobID, bobPlain := bobKey["id"].(string), bobKey["key"].(string)

	if keys := list(a.must(200, "GET", "/me/api-keys", nil)); len(keys) != 0 {
		t.Fatalf("alice sees foreign keys: %v", keys)
	}
	a.must(404, "DELETE", "/me/api-keys/"+bobID, nil)
	a.must(404, "POST", "/me/api-keys/"+bobID+"/rotate", nil)
	if strings.Contains(a.seen.String(), "bob private key") || strings.Contains(a.seen.String(), bobKey["prefix"].(string)) {
		t.Fatal("a response to alice mentions bob's key")
	}
	if _, err := e.svc.AuthenticateAPIKey(ctx, bobPlain); err != nil {
		t.Fatalf("bob's key was touched: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM api_keys WHERE id = $1 AND revoked_at IS NULL`, bobID); n != 1 {
		t.Fatal("bob's key was revoked")
	}
	if n := e.count(`SELECT count(*) FROM api_keys`); n != 1 {
		t.Fatalf("keys in the table: %d", n)
	}
}

// An expired key must not come back as one that never expires.
func TestRotateExpiredKey(t *testing.T) {
	e := newEnv(t, nil)
	e.user("alice@example.org", "contributor")
	a := e.login("alice@example.org")
	k := data(a.must(201, "POST", "/me/api-keys", map[string]any{"name": "short", "expires_at": e.clock.Now().Add(time.Hour).Format(time.RFC3339)}))
	e.clock.Add(2 * time.Hour)
	if rec, body := a.do("POST", "/me/api-keys/"+k["id"].(string)+"/rotate", nil); rec.Code != 409 {
		t.Fatalf("rotating an expired key: %d %v", rec.Code, body)
	}
	if n := e.count(`SELECT count(*) FROM api_keys WHERE revoked_at IS NULL`); n != 1 {
		t.Fatalf("the refused rotation changed the keys: %d active", n)
	}
}
