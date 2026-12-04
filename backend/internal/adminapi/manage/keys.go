package manage

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	tagKeys  = "API keys"
	tagAudit = "Audit log"
)

// AdminAPIKey is a key with its owner. The hash is not part of it.
type AdminAPIKey struct {
	auth.APIKey
	OwnerEmail *string `json:"owner_email"`
}

// APIKeyCreate is the body of POST /api-keys.
type APIKeyCreate struct {
	UserID          string         `json:"user_id"`
	Name            string         `json:"name"`
	Scopes          []string       `json:"scopes"`
	RateLimitPerMin int            `json:"rate_limit_per_min"`
	ExpiresAt       *contract.Time `json:"expires_at"`
}

// AuditLog is one row of the audit log. Details were redacted when written.
type AuditLog struct {
	ID         string          `json:"id"`
	At         contract.Time   `json:"at"`
	ActorType  string          `json:"actor_type"`
	ActorID    *string         `json:"actor_id"`
	ActorLabel string          `json:"actor_label"`
	Action     string          `json:"action"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	IP         *string         `json:"ip"`
	Details    contract.Object `json:"details"`
}

func (a *API) mountKeys(rt *httpx.Router) {
	route(rt, "GET", "/api-keys", auth.PermAPIKeysRead, a.listKeys, httpx.Doc{Summary: "List API keys of all accounts", Tag: tagKeys,
		Query: []string{"user", "revoked", "limit", "cursor"}, Response: []AdminAPIKey{}})
	route(rt, "POST", "/api-keys", auth.PermAPIKeysWrite, a.createKey, httpx.Doc{Summary: "Create an API key for an account (the key is shown once)",
		Tag: tagKeys, Body: APIKeyCreate{}, Response: auth.CreatedAPIKey{}, Status: 201})
	route(rt, "POST", "/api-keys/{id}/rotate", auth.PermAPIKeysWrite, a.rotateKey, httpx.Doc{Summary: "Replace an API key (the new key is shown once)",
		Tag: tagKeys, Response: auth.CreatedAPIKey{}, Status: 201})
	route(rt, "DELETE", "/api-keys/{id}", auth.PermAPIKeysWrite, a.revokeKey, httpx.Doc{Summary: "Revoke an API key", Tag: tagKeys, Status: 204})
}

func (a *API) mountAudit(rt *httpx.Router) {
	route(rt, "GET", "/audit-logs", auth.PermAuditRead, a.listAudit, httpx.Doc{Summary: "Audit log", Tag: tagAudit,
		Query:    []string{"actor", "actor_type", "action", "entity_type", "entity_id", "ip", "from", "to", "q", "limit", "cursor"},
		Response: []AuditLog{}})
}

func (a *API) listKeys(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	user := q.UUID("user")
	revoked := q.Bool("revoked")
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if user != nil {
		c.add("k.user_id = ?", *user)
	}
	if revoked != nil {
		if *revoked {
			c.add("k.revoked_at IS NOT NULL")
		} else {
			c.add("k.revoked_at IS NULL")
		}
	}
	if cursor != "" {
		var at time.Time
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &id); err != nil {
			return err
		}
		c.add("(k.created_at, k.id) < (?, ?)", at, id)
	}
	rows, err := pool.Query(r.Context(), `SELECT k.id, k.user_id, k.name, k.prefix, k.scopes, k.rate_limit_per_min, k.last_used_at,
		k.expires_at, k.revoked_at, k.created_at, u.email::text
		FROM api_keys k LEFT JOIN users u ON u.id = k.user_id`+c.where()+
		` ORDER BY k.created_at DESC, k.id DESC LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AdminAPIKey{}
	for rows.Next() {
		var k AdminAPIKey
		var id uuid.UUID
		var userID *uuid.UUID
		if err := rows.Scan(&id, &userID, &k.Name, &k.Prefix, &k.Scopes, &k.RateLimitPerMin, &k.LastUsedAt, &k.ExpiresAt,
			&k.RevokedAt, &k.CreatedAt, &k.OwnerEmail); err != nil {
			return err
		}
		k.ID, k.UserID = id.String(), uuidString(userID)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = httpx.EncodeCursor(out[limit-1].CreatedAt.Time, out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func keyDetails(k auth.APIKey) map[string]any {
	return map[string]any{"name": k.Name, "prefix": k.Prefix, "scopes": k.Scopes, "rate_limit_per_min": k.RateLimitPerMin, "user_id": k.UserID}
}

func (a *API) createKey(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	var in APIKeyCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	userID, err := uuid.Parse(in.UserID)
	if err != nil {
		return httpx.Validation("The key needs an owner.", httpx.Field("user_id", "must be the ID of an account"))
	}
	var created *auth.CreatedAPIKey
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		var status string
		// The lock keeps the per-account cap exact under concurrent creates.
		err := tx.QueryRow(r.Context(), `SELECT status FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.Validation("The account does not exist.", httpx.Field("user_id", "must be the ID of an account"))
		}
		if err != nil {
			return err
		}
		if status != "active" {
			return httpx.Conflict("The account is not active.")
		}
		input := auth.CreateAPIKeyInput{UserID: &userID, Name: in.Name, Scopes: in.Scopes, RateLimitPerMin: in.RateLimitPerMin}
		if in.ExpiresAt != nil {
			input.ExpiresAt = &in.ExpiresAt.Time
		}
		if created, err = svc.CreateAPIKey(r.Context(), tx, input); err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "api_key.create", "api_key", created.ID, keyDetails(created.APIKey))
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, created, a.d.Meta())
}

func (a *API) rotateKey(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	id, err := pathID(r, "API key")
	if err != nil {
		return err
	}
	var created *auth.CreatedAPIKey
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		old, err := svc.RevokeAPIKey(r.Context(), tx, id, nil)
		if err != nil {
			return err
		}
		in := auth.CreateAPIKeyInput{Name: old.Name, Scopes: old.Scopes, RateLimitPerMin: old.RateLimitPerMin}
		if old.UserID != nil {
			uid, err := uuid.Parse(*old.UserID)
			if err != nil {
				return err
			}
			in.UserID = &uid
		}
		if old.ExpiresAt != nil && old.ExpiresAt.After(a.d.Clock()) {
			in.ExpiresAt = &old.ExpiresAt.Time
		}
		if created, err = svc.CreateAPIKey(r.Context(), tx, in); err != nil {
			return err
		}
		d := keyDetails(created.APIKey)
		d["replaces"] = old.Prefix
		return auth.AuditRequest(r.Context(), tx, r, "api_key.rotate", "api_key", created.ID, d)
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, created, a.d.Meta())
}

func (a *API) revokeKey(w http.ResponseWriter, r *http.Request) error {
	svc, err := a.authSvc()
	if err != nil {
		return err
	}
	id, err := pathID(r, "API key")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		k, err := svc.RevokeAPIKey(r.Context(), tx, id, nil)
		if err != nil {
			return err
		}
		return auth.AuditRequest(r.Context(), tx, r, "api_key.revoke", "api_key", k.ID, keyDetails(k))
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (a *API) listAudit(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	actor := q.UUID("actor")
	actorTypes := q.Enums("actor_type", auth.ActorUser, auth.ActorAPIKey, auth.ActorSystem, auth.ActorNode)
	action, entityType, entityID, term, ip := q.String("action"), q.String("entity_type"), q.String("entity_id"), q.String("q"), q.String("ip")
	from, to := q.Time("from"), q.Time("to")
	var addr netip.Addr
	if ip != "" {
		if addr, err = netip.ParseAddr(ip); err != nil {
			q.Fail("ip", "must be an IP address")
		}
	}
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if actor != nil {
		c.add("actor_id = ?", *actor)
	}
	if len(actorTypes) > 0 {
		c.add("actor_type = ANY(?)", actorTypes)
	}
	if action != "" {
		c.add(`action LIKE ? ESCAPE '\'`, strings.TrimPrefix(like(action), "%"))
	}
	if entityType != "" {
		c.add("entity_type = ?", entityType)
	}
	if entityID != "" {
		c.add("entity_id = ?", entityID)
	}
	if addr.IsValid() {
		c.add("ip = ?", addr)
	}
	if from != nil {
		c.add("at >= ?", *from)
	}
	if to != nil {
		c.add("at < ?", *to)
	}
	if term != "" {
		p := like(term)
		c.add(`(actor_label ILIKE ? ESCAPE '\' OR action ILIKE ? ESCAPE '\' OR entity_id ILIKE ? ESCAPE '\')`, p, p, p)
	}
	if cursor != "" {
		var at time.Time
		var id uuid.UUID
		if err := httpx.DecodeCursor(cursor, &at, &id); err != nil {
			return err
		}
		c.add("(at, id) < (?, ?)", at, id)
	}
	rows, err := pool.Query(r.Context(), `SELECT id, at, actor_type, actor_id, actor_label, action, entity_type, entity_id, host(ip), details
		FROM audit_logs`+c.where()+` ORDER BY at DESC, id DESC LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AuditLog{}
	for rows.Next() {
		var l AuditLog
		var id uuid.UUID
		var actorID *uuid.UUID
		if err := rows.Scan(&id, &l.At, &l.ActorType, &actorID, &l.ActorLabel, &l.Action, &l.EntityType, &l.EntityID, &l.IP, &l.Details); err != nil {
			return err
		}
		l.ID, l.ActorID = id.String(), uuidString(actorID)
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = httpx.EncodeCursor(out[limit-1].At.Time, out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
