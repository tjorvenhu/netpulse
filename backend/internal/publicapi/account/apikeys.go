package account

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// CreateKeyRequest is the body of POST /me/api-keys. The rate limit of a key
// is not part of it: an account cannot raise its own limit.
type CreateKeyRequest struct {
	Name string `json:"name"`
	// Scopes is a subset of auth.KeyScopes. Empty: read.
	Scopes    []string       `json:"scopes"`
	ExpiresAt *contract.Time `json:"expires_at"`
}

func (a *API) mountKeys(me *httpx.Router) {
	me.Get("/me/api-keys", a.listKeys, httpx.Doc{Summary: "List own API keys, revoked ones included", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: []auth.APIKey{}})
	me.Post("/me/api-keys", a.createKey, httpx.Doc{Summary: "Create an API key, the full key is shown once", Tag: tagAccount,
		Auth: httpx.AuthUser, Body: CreateKeyRequest{}, Response: auth.CreatedAPIKey{}, Status: http.StatusCreated})
	me.Delete("/me/api-keys/{id}", a.revokeKey, httpx.Doc{Summary: "Revoke an own API key", Tag: tagAccount,
		Auth: httpx.AuthUser, Status: http.StatusNoContent})
	me.Post("/me/api-keys/{id}/rotate", a.rotateKey, httpx.Doc{Summary: "Replace an own API key: the old one is revoked, the new one is shown once", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: auth.CreatedAPIKey{}, Status: http.StatusCreated})
}

func (a *API) keysReady() error {
	if a.d.Auth == nil {
		return httpx.Unavailable("The auth service is not connected.")
	}
	return a.ready()
}

func (a *API) listKeys(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	keys, err := a.d.Auth.ListAPIKeys(r.Context(), &id.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, keys, a.meta())
}

func keyAudit(k auth.APIKey) map[string]any {
	return map[string]any{"name": k.Name, "prefix": k.Prefix, "scopes": k.Scopes, "expires_at": k.ExpiresAt}
}

func (a *API) createKey(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	var in struct {
		CreateKeyRequest
		RateLimitPerMin json.RawMessage `json:"rate_limit_per_min"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if len(in.RateLimitPerMin) > 0 && string(in.RateLimitPerMin) != "null" {
		return httpx.Validation("The rate limit of a key cannot be chosen here.",
			httpx.Field("rate_limit_per_min", "cannot be set; ask the operators for a higher limit"))
	}
	id := auth.MustIdentity(r)
	create := auth.CreateAPIKeyInput{UserID: &id.UserID, Name: in.Name, Scopes: dedupe(in.Scopes)}
	if in.ExpiresAt != nil {
		create.ExpiresAt = &in.ExpiresAt.Time
	}
	var created *auth.CreatedAPIKey
	err := a.inTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockUser(r.Context(), tx, id.UserID); err != nil {
			return err
		}
		var err error
		if created, err = a.d.Auth.CreateAPIKey(r.Context(), tx, create); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "api_key.create", "api_key", created.ID, keyAudit(created.APIKey))
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, created, a.meta())
}

func (a *API) revokeKey(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	keyID, err := pathID(r, "API key")
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		k, err := a.d.Auth.RevokeAPIKey(r.Context(), tx, keyID, &id.UserID)
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "api_key.revoke", "api_key", k.ID, keyAudit(k))
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// rotateKey does what auth.Service.RotateAPIKey does, with the same two
// calls, but in a transaction of its own: RotateAPIKey opens one internally,
// which the audit row could not join.
func (a *API) rotateKey(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	keyID, err := pathID(r, "API key")
	if err != nil {
		return err
	}
	id := auth.MustIdentity(r)
	var created *auth.CreatedAPIKey
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		if err := lockUser(r.Context(), tx, id.UserID); err != nil {
			return err
		}
		old, err := a.d.Auth.RevokeAPIKey(r.Context(), tx, keyID, &id.UserID)
		if err != nil {
			return err
		}
		in := auth.CreateAPIKeyInput{UserID: &id.UserID, Name: old.Name, Scopes: old.Scopes, RateLimitPerMin: old.RateLimitPerMin}
		if old.ExpiresAt != nil {
			// An expired key cannot be revoked into a new one that never expires.
			if !old.ExpiresAt.After(a.d.Clock()) {
				return httpx.Conflict("The key has expired. Create a new one instead.")
			}
			in.ExpiresAt = &old.ExpiresAt.Time
		}
		if created, err = a.d.Auth.CreateAPIKey(r.Context(), tx, in); err != nil {
			return err
		}
		details := keyAudit(created.APIKey)
		details["replaces"] = map[string]any{"id": old.ID, "prefix": old.Prefix}
		return auth.AuditRequest(r.Context(), tx, r, "api_key.rotate", "api_key", created.ID, details)
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, created, a.meta())
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
