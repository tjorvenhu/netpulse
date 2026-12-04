package account

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

const (
	exportPerHour      = 6
	exportMaxAuditRows = 1000
)

// Export is everything stored about an account, for its owner. It never
// contains a credential: no password or key hash, no session token, no
// channel configuration, no second-factor secret.
type Export struct {
	ExportedAt    contract.Time        `json:"exported_at"`
	Profile       ExportProfile        `json:"profile"`
	Organizations []ExportOrganization `json:"organizations"`
	Passkeys      []ExportPasskey      `json:"passkeys"`
	Sessions      []ExportSession      `json:"sessions"`
	APIKeys       []auth.APIKey        `json:"api_keys"`
	Nodes         []ExportNode         `json:"nodes"`
	Channels      []Channel            `json:"notification_channels"`
	Rules         []Rule               `json:"notification_rules"`
	SavedViews    []ExportSavedView    `json:"saved_views"`
	// WebsiteSavedViews are the views saved on the website
	// (/me/saved-views). SavedViews are those of the operations center.
	WebsiteSavedViews []contract.UserSavedView `json:"website_saved_views"`
	// AuditLog holds the newest entries of the user's own actions.
	// AuditLogTruncated tells that older ones exist.
	AuditLog          []ExportAuditEntry `json:"audit_log"`
	AuditLogTruncated bool               `json:"audit_log_truncated"`
}

type ExportProfile struct {
	ID                string         `json:"id"`
	Email             string         `json:"email"`
	DisplayName       string         `json:"display_name"`
	Role              string         `json:"role"`
	Status            string         `json:"status"`
	Locale            string         `json:"locale"`
	EmailVerifiedAt   *contract.Time `json:"email_verified_at"`
	MFAEnabled        bool           `json:"mfa_enabled"`
	PublicProfile     bool           `json:"public_profile"`
	PublicHandle      *string        `json:"public_handle"`
	LastLoginAt       *contract.Time `json:"last_login_at"`
	PasswordChangedAt *contract.Time `json:"password_changed_at"`
	CreatedAt         contract.Time  `json:"created_at"`
	UpdatedAt         contract.Time  `json:"updated_at"`
}

type ExportOrganization struct {
	ID       string        `json:"id"`
	Slug     string        `json:"slug"`
	Name     string        `json:"name"`
	Role     string        `json:"role"`
	JoinedAt contract.Time `json:"joined_at"`
}

type ExportPasskey struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Transports []string       `json:"transports"`
	Site       string         `json:"site"`
	Synced     bool           `json:"synced"`
	CreatedAt  contract.Time  `json:"created_at"`
	LastUsedAt *contract.Time `json:"last_used_at"`
}

type ExportSession struct {
	ID          string         `json:"id"`
	Scope       string         `json:"scope"`
	Current     bool           `json:"current"`
	MFAVerified bool           `json:"mfa_verified"`
	IP          *string        `json:"ip"`
	UserAgent   string         `json:"user_agent"`
	CreatedAt   contract.Time  `json:"created_at"`
	LastSeenAt  contract.Time  `json:"last_seen_at"`
	ExpiresAt   contract.Time  `json:"expires_at"`
	RevokedAt   *contract.Time `json:"revoked_at"`
}

// ExportNode is a node as its owner knows it. The addresses are the owner's
// own, which is why this private document may carry them.
type ExportNode struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	DisplayName      string         `json:"display_name"`
	PublicID         string         `json:"public_id"`
	Status           string         `json:"status"`
	StatusReason     string         `json:"status_reason"`
	Health           string         `json:"health"`
	Ownership        string         `json:"ownership"`
	Role             string         `json:"role"`
	TrustLevel       string         `json:"trust_level"`
	TrustScore       float64        `json:"trust_score"`
	PublicVisibility string         `json:"public_visibility"`
	Tags             []string       `json:"tags"`
	Country          *string        `json:"country"`
	RegionName       string         `json:"region_name"`
	City             string         `json:"city"`
	Latitude         *float64       `json:"latitude"`
	Longitude        *float64       `json:"longitude"`
	NetworkType      string         `json:"network_type"`
	ASN              *int64         `json:"asn"`
	ASName           string         `json:"as_name"`
	ISP              string         `json:"isp"`
	IPv4             *string        `json:"ipv4"`
	IPv6             *string        `json:"ipv6"`
	AgentVersion     string         `json:"agent_version"`
	AgentOS          string         `json:"agent_os"`
	AgentArch        string         `json:"agent_arch"`
	AgentChannel     string         `json:"agent_channel"`
	AgentAutoUpdate  bool           `json:"agent_auto_update"`
	Profile          string         `json:"profile"`
	Paused           bool           `json:"paused"`
	PausedReason     string         `json:"paused_reason"`
	RegisteredAt     contract.Time  `json:"registered_at"`
	ApprovedAt       *contract.Time `json:"approved_at"`
	LastHeartbeatAt  *contract.Time `json:"last_heartbeat_at"`
	LastResultAt     *contract.Time `json:"last_result_at"`
	RetiredAt        *contract.Time `json:"retired_at"`
}

type ExportSavedView struct {
	ID        string          `json:"id"`
	Scope     string          `json:"scope"`
	Name      string          `json:"name"`
	Query     contract.Object `json:"query"`
	Shared    bool            `json:"shared"`
	CreatedAt contract.Time   `json:"created_at"`
}

type ExportAuditEntry struct {
	ID         string          `json:"id"`
	At         contract.Time   `json:"at"`
	Action     string          `json:"action"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	IP         *string         `json:"ip"`
	Details    contract.Object `json:"details"`
}

func (a *API) mountExport(me *httpx.Router) {
	perUser := httpx.RateLimit(a.lim, "account-export", time.Hour, func(r *http.Request) (string, int) {
		return auth.MustIdentity(r).UserID.String(), exportPerHour
	})
	me.With(perUser).Get("/me/export", a.export, httpx.Doc{Summary: "Export everything stored about the own account (6 per hour)", Tag: tagAccount,
		Auth: httpx.AuthUser, Response: Export{}})
}

// collect runs a query and scans every row with scan.
func collect[T any](ctx context.Context, q auth.Querier, what string, scan func(pgx.Row) (T, error), sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("account: export %s: %w", what, err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("account: export %s: %w", what, err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *API) export(w http.ResponseWriter, r *http.Request) error {
	if err := a.keysReady(); err != nil {
		return err
	}
	ctx, q := r.Context(), a.d.Pool
	id := auth.MustIdentity(r)
	uid := id.UserID
	out := Export{ExportedAt: contract.T(a.d.Clock())}

	p := &out.Profile
	var pid uuid.UUID
	err := q.QueryRow(ctx, `SELECT u.id, u.email::text, u.display_name, u.role, u.status, u.locale, u.email_verified_at, `+auth.MFAEnabledSQL+`,
			u.public_profile, u.public_handle::text, u.last_login_at, u.password_changed_at, u.created_at, u.updated_at
		FROM users u WHERE u.id = $1 AND u.deleted_at IS NULL`, uid).Scan(&pid, &p.Email, &p.DisplayName, &p.Role, &p.Status, &p.Locale,
		&p.EmailVerifiedAt, &p.MFAEnabled, &p.PublicProfile, &p.PublicHandle, &p.LastLoginAt, &p.PasswordChangedAt, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("account: export profile: %w", err)
	}
	p.ID = pid.String()

	out.Organizations, err = collect(ctx, q, "organizations", func(row pgx.Row) (o ExportOrganization, err error) {
		var oid uuid.UUID
		err = row.Scan(&oid, &o.Slug, &o.Name, &o.Role, &o.JoinedAt)
		o.ID = oid.String()
		return
	}, `SELECT o.id, o.slug::text, o.name, m.role, m.created_at FROM organization_members m
		JOIN organizations o ON o.id = m.organization_id WHERE m.user_id = $1 ORDER BY m.created_at, o.id LIMIT $2`, uid, maxOwnedRows)
	if err != nil {
		return err
	}

	out.Passkeys, err = collect(ctx, q, "passkeys", func(row pgx.Row) (k ExportPasskey, err error) {
		var kid uuid.UUID
		err = row.Scan(&kid, &k.Name, &k.Transports, &k.Site, &k.Synced, &k.CreatedAt, &k.LastUsedAt)
		k.ID = kid.String()
		return
	}, `SELECT id, name, transports, rp_id, backup_state, created_at, last_used_at FROM webauthn_credentials
		WHERE user_id = $1 ORDER BY created_at, id LIMIT $2`, uid, maxOwnedRows)
	if err != nil {
		return err
	}

	out.Sessions, err = collect(ctx, q, "sessions", func(row pgx.Row) (s ExportSession, err error) {
		var sid uuid.UUID
		err = row.Scan(&sid, &s.Scope, &s.MFAVerified, &s.IP, &s.UserAgent, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt, &s.RevokedAt)
		s.ID, s.Current = sid.String(), sid == id.SessionID
		return
	}, `SELECT id, scope, mfa_verified, host(ip), user_agent, created_at, last_seen_at, expires_at, revoked_at FROM sessions
		WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, uid, maxOwnedRows)
	if err != nil {
		return err
	}

	if out.APIKeys, err = a.d.Auth.ListAPIKeys(ctx, &uid); err != nil {
		return err
	}

	out.Nodes, err = collect(ctx, q, "nodes", func(row pgx.Row) (n ExportNode, err error) {
		var nid uuid.UUID
		err = row.Scan(&nid, &n.Name, &n.DisplayName, &n.PublicID, &n.Status, &n.StatusReason, &n.Health, &n.Ownership, &n.Role,
			&n.TrustLevel, &n.TrustScore, &n.PublicVisibility, &n.Tags, &n.Country, &n.RegionName, &n.City, &n.Latitude, &n.Longitude,
			&n.NetworkType, &n.ASN, &n.ASName, &n.ISP, &n.IPv4, &n.IPv6, &n.AgentVersion, &n.AgentOS, &n.AgentArch, &n.AgentChannel,
			&n.AgentAutoUpdate, &n.Profile, &n.Paused, &n.PausedReason, &n.RegisteredAt, &n.ApprovedAt, &n.LastHeartbeatAt,
			&n.LastResultAt, &n.RetiredAt)
		n.ID = nid.String()
		return
	}, `SELECT id, name, display_name, public_id, status, status_reason, health, ownership, role, trust_level, trust_score,
			public_visibility, tags, country::text, region_name, city, latitude, longitude, network_type, asn, as_name, isp,
			host(ipv4), host(ipv6), agent_version, agent_os, agent_arch, agent_channel, agent_auto_update, profile, paused,
			paused_reason, registered_at, approved_at, last_heartbeat_at, last_result_at, retired_at
		FROM nodes WHERE owner_user_id = $1 ORDER BY registered_at, id LIMIT $2`, uid, maxOwnedRows)
	if err != nil {
		return err
	}

	if out.Channels, err = a.channelsOf(ctx, q, uid); err != nil {
		return err
	}
	if out.Rules, err = rulesOf(ctx, q, uid); err != nil {
		return err
	}

	out.SavedViews, err = collect(ctx, q, "saved views", func(row pgx.Row) (v ExportSavedView, err error) {
		var vid uuid.UUID
		err = row.Scan(&vid, &v.Scope, &v.Name, &v.Query, &v.Shared, &v.CreatedAt)
		v.ID = vid.String()
		return
	}, `SELECT id, scope, name, query, shared, created_at FROM saved_views WHERE user_id = $1 ORDER BY created_at, id LIMIT $2`, uid, maxOwnedRows)
	if err != nil {
		return err
	}

	if out.WebsiteSavedViews, err = savedViewsOf(ctx, q, uid); err != nil {
		return err
	}

	out.AuditLog, err = collect(ctx, q, "audit log", func(row pgx.Row) (e ExportAuditEntry, err error) {
		var eid uuid.UUID
		err = row.Scan(&eid, &e.At, &e.Action, &e.EntityType, &e.EntityID, &e.IP, &e.Details)
		e.ID = eid.String()
		return
	}, `SELECT id, at, action, entity_type, entity_id, host(ip), details FROM audit_logs
		WHERE actor_type = 'user' AND actor_id = $1 ORDER BY at DESC, id DESC LIMIT $2`, uid, exportMaxAuditRows+1)
	if err != nil {
		return err
	}
	if len(out.AuditLog) > exportMaxAuditRows {
		out.AuditLog, out.AuditLogTruncated = out.AuditLog[:exportMaxAuditRows], true
	}
	return httpx.OK(w, out, a.meta())
}
