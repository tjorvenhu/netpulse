package manage

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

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
		Query: []string{"user", "revoked", "sort", "limit", "cursor"}, Sort: keySorts.Values(), SortDefault: keySorts.Default, Response: []AdminAPIKey{}})
	route(rt, "POST", "/api-keys", auth.PermAPIKeysWrite, a.createKey, httpx.Doc{Summary: "Create an API key for an account (the key is shown once)",
		Tag: tagKeys, Body: APIKeyCreate{}, Response: auth.CreatedAPIKey{}, Status: 201})
	route(rt, "POST", "/api-keys/{id}/rotate", auth.PermAPIKeysWrite, a.rotateKey, httpx.Doc{Summary: "Replace an API key (the new key is shown once)",
		Tag: tagKeys, Response: auth.CreatedAPIKey{}, Status: 201})
	route(rt, "DELETE", "/api-keys/{id}", auth.PermAPIKeysWrite, a.revokeKey, httpx.Doc{Summary: "Revoke an API key", Tag: tagKeys, Status: 204})
}

func (a *API) mountAudit(rt *httpx.Router) {
	route(rt, "GET", "/audit-logs", auth.PermAuditRead, a.listAudit, httpx.Doc{Summary: "Audit log", Tag: tagAudit,
		Query: []string{"actor", "actor_type", "action", "entity_type", "entity_id", "ip", "from", "to", "q", "sort", "limit", "cursor"},
		Sort:  auditSorts.Values(), SortDefault: auditSorts.Default, Response: []AuditLog{}})
}

var keySorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":               {Expr: "k.name", Kind: httpx.KeyText},
		"prefix":             {Expr: "k.prefix", Kind: httpx.KeyText},
		"owner_email":        {Expr: "u.email::text", Kind: httpx.KeyText, Nullable: true},
		"rate_limit_per_min": {Expr: "k.rate_limit_per_min", Kind: httpx.KeyInt},
		"last_used_at":       {Expr: "k.last_used_at", Kind: httpx.KeyTime, Nullable: true},
		"expires_at":         {Expr: "k.expires_at", Kind: httpx.KeyTime, Nullable: true},
		"revoked_at":         {Expr: "k.revoked_at", Kind: httpx.KeyTime, Nullable: true},
		"created_at":         {Expr: "k.created_at", Kind: httpx.KeyTime},
	},
	Default: "-created_at",
	ID:      "k.id",
	IDKind:  httpx.KeyUUID,
}

var auditSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"at":          {Expr: "at", Kind: httpx.KeyTime},
		"actor_type":  {Expr: "actor_type", Kind: httpx.KeyText},
		"actor_label": {Expr: "actor_label", Kind: httpx.KeyText},
		"action":      {Expr: "action", Kind: httpx.KeyText},
		"entity_type": {Expr: "entity_type", Kind: httpx.KeyText},
		"entity_id":   {Expr: "entity_id", Kind: httpx.KeyText},
	},
	Default: "-at",
	ID:      "id",
	IDKind:  httpx.KeyUUID,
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
	k := q.Keyset(keySorts)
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
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT k.id, k.user_id, k.name, k.prefix, k.scopes, k.rate_limit_per_min, k.last_used_at,
		k.expires_at, k.revoked_at, k.created_at, u.email::text, `+k.Expr()+`
		FROM api_keys k LEFT JOIN users u ON u.id = k.user_id`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AdminAPIKey{}
	var keys []any
	for rows.Next() {
		var ak AdminAPIKey
		var id uuid.UUID
		var userID *uuid.UUID
		key := k.NewKey()
		if err := rows.Scan(&id, &userID, &ak.Name, &ak.Prefix, &ak.Scopes, &ak.RateLimitPerMin, &ak.LastUsedAt, &ak.ExpiresAt,
			&ak.RevokedAt, &ak.CreatedAt, &ak.OwnerEmail, key); err != nil {
			return err
		}
		ak.ID, ak.UserID = id.String(), uuidString(userID)
		out, keys = append(out, ak), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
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
		var old auth.APIKey
		var err error
		if created, old, err = svc.RotateAPIKeyIn(r.Context(), tx, id, nil); err != nil {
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
	k := q.Keyset(auditSorts)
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
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT id, at, actor_type, actor_id, actor_label, action, entity_type, entity_id, host(ip), details, `+k.Expr()+`
		FROM audit_logs`+c.where()+` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AuditLog{}
	var keys []any
	for rows.Next() {
		var l AuditLog
		var id uuid.UUID
		var actorID *uuid.UUID
		key := k.NewKey()
		if err := rows.Scan(&id, &l.At, &l.ActorType, &actorID, &l.ActorLabel, &l.Action, &l.EntityType, &l.EntityID, &l.IP, &l.Details, key); err != nil {
			return err
		}
		l.ID, l.ActorID = id.String(), uuidString(actorID)
		out, keys = append(out, l), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}
