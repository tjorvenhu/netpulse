package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"reflect"
	"strings"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// Actor types of audit_logs.
const (
	ActorUser   = "user"
	ActorAPIKey = "api_key"
	ActorSystem = "system"
	ActorNode   = "node"
)

// AuditEntry is one row of audit_logs.
type AuditEntry struct {
	ActorType  string
	ActorID    *uuid.UUID
	ActorLabel string
	// Action is "<entity>.<verb>", e.g. node.quarantine, auth.login_failed.
	Action     string
	EntityType string
	EntityID   string
	IP         netip.Addr
	// Details is free-form context: a diff, a reason. Keys that look like
	// secrets are redacted before the row is written.
	Details map[string]any
}

// Detail keys whose values are never written to the log: any key containing
// one of secretKeyParts, and the exact keys in secretKeys.
var (
	secretKeyParts = []string{"password", "secret", "token", "key_hash", "private_key", "recovery", "totp", "otp", "authorization", "cookie", "credential", "config_enc"}
	secretKeys     = map[string]bool{"config": true, "code": true, "key": true}
)

func isSecretKey(k string) bool {
	k = strings.ToLower(k)
	if secretKeys[k] {
		return true
	}
	for _, p := range secretKeyParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
}

// Redact returns a copy of details in which every value under a key that
// looks like a secret is replaced, at any depth.
func Redact(details map[string]any) map[string]any {
	out := make(map[string]any, len(details))
	for k, v := range details {
		if isSecretKey(k) {
			out[k] = "[redacted]"
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return Redact(x)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = redactValue(x[i])
		}
		return out
	}
	return v
}

// Diff returns {"field": {"from": a, "to": b}} for every key whose value
// differs between before and after. Use it as the details of an update.
func Diff(before, after map[string]any) map[string]any {
	out := map[string]any{}
	for k, b := range before {
		if a, ok := after[k]; !ok || !reflect.DeepEqual(normalizeJSON(a), normalizeJSON(b)) {
			out[k] = map[string]any{"from": b, "to": after[k]}
		}
	}
	for k, a := range after {
		if _, ok := before[k]; !ok {
			out[k] = map[string]any{"from": nil, "to": a}
		}
	}
	return out
}

func normalizeJSON(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

// Audit writes one audit log row through q, so it can be part of the
// caller's transaction: a mutation and its audit row commit together.
func (s *Service) Audit(ctx context.Context, q Querier, e AuditEntry) error {
	return WriteAudit(ctx, q, e)
}

// WriteAudit is Audit without a Service, for packages that only hold a pool.
func WriteAudit(ctx context.Context, q Querier, e AuditEntry) error {
	if e.ActorType == "" {
		e.ActorType = ActorSystem
	}
	details, err := json.Marshal(Redact(e.Details))
	if err != nil {
		return fmt.Errorf("auth: audit details: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("auth: audit id: %w", err)
	}
	_, err = q.Exec(ctx, `INSERT INTO audit_logs (id, actor_type, actor_id, actor_label, action, entity_type, entity_id, ip, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		id, e.ActorType, e.ActorID, e.ActorLabel, e.Action, e.EntityType, e.EntityID, ipArg(e.IP), details)
	if err != nil {
		return fmt.Errorf("auth: write audit log: %w", err)
	}
	return nil
}

// AuditDetailAccessToken is the key of the details under which AuditRequest
// names the operator access token a change was made with. (A key containing
// "token" would be redacted.)
const AuditDetailAccessToken = "via_mcp_access"

// AuditRequest writes an audit row whose actor and IP come from the request:
// the signed-in user, or the API key, or "system" for anonymous requests. A
// change made with an operator access token (MCP) keeps the user as actor,
// names the token in the label and adds its ID, name and prefix to the
// details (AuditDetailAccessToken).
func AuditRequest(ctx context.Context, q Querier, r *http.Request, action, entityType, entityID string, details map[string]any) error {
	e := AuditEntry{Action: action, EntityType: entityType, EntityID: entityID, IP: httpx.ClientIP(r), Details: details}
	if id, ok := IdentityFrom(r.Context()); ok {
		e.ActorType, e.ActorID, e.ActorLabel = ActorUser, &id.UserID, id.Email
		if id.IsToken() {
			e.ActorLabel = fmt.Sprintf("%s via access token %s (npo_%s)", id.Email, id.TokenName, id.TokenPrefix)
			e.Details = make(map[string]any, len(details)+1)
			for k, v := range details {
				e.Details[k] = v
			}
			e.Details[AuditDetailAccessToken] = map[string]any{"id": id.TokenID.String(), "name": id.TokenName, "prefix": id.TokenPrefix}
		}
	} else if k, ok := APIKeyFrom(r.Context()); ok {
		e.ActorType, e.ActorID, e.ActorLabel = ActorAPIKey, &k.ID, k.Prefix
	}
	return WriteAudit(ctx, q, e)
}

// auditBestEffort writes an audit row outside a transaction and logs a
// failure instead of returning it (used where the event already happened,
// such as a failed login).
func (s *Service) auditBestEffort(ctx context.Context, e AuditEntry) {
	if err := WriteAudit(context.WithoutCancel(ctx), s.pool, e); err != nil {
		s.log.Error("audit log write failed", "action", e.Action, "error", err)
	}
}
