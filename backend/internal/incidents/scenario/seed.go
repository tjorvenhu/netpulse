package scenario

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultAge = 60 * 24 * time.Hour

func trustScore(level string) float32 {
	switch level {
	case "trusted":
		return 90
	case "reduced":
		return 40
	case "pending":
		return 0
	}
	return 10
}

// Seed writes providers, autonomous systems, nodes and targets into a fresh
// database. Zero timestamps of nodes and targets are set to 60 days before
// now, in the world as well, so the world and the database agree afterwards.
func (w *World) Seed(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	now = now.UTC()
	old := now.Add(-defaultAge)
	for i := range w.Nodes {
		n := &w.Nodes[i]
		if n.RegisteredAt.IsZero() {
			n.RegisteredAt = old
		}
		if n.FirstResultAt.IsZero() {
			n.FirstResultAt = n.RegisteredAt.Add(time.Hour)
		}
		if n.Trust == "" {
			n.Trust = "trusted"
		}
		if n.Status == "" {
			n.Status = "online"
		}
		if n.NetworkType == "" {
			n.NetworkType = "UNK"
		}
	}
	for i := range w.Targets {
		if w.Targets[i].CreatedAt.IsZero() {
			w.Targets[i].CreatedAt = old
		}
	}

	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		providerIDs := map[string]uuid.UUID{}
		for _, p := range w.Providers {
			providerIDs[p.Slug] = p.ID
			if _, err := tx.Exec(ctx, `INSERT INTO providers (id, slug, name, kind, source) VALUES ($1, $2, $3, $4, 'scenario')`,
				p.ID, p.Slug, p.Name, p.Kind); err != nil {
				return fmt.Errorf("scenario: provider %s: %w", p.Slug, err)
			}
		}

		type as struct {
			name, country, netType string
			provider               *uuid.UUID
		}
		systems := map[uint32]as{}
		var order []uint32
		for _, n := range w.Nodes {
			if _, ok := systems[n.ASN]; !ok {
				systems[n.ASN] = as{name: n.ASName, country: n.Country, netType: n.NetworkType}
				order = append(order, n.ASN)
			}
		}
		for _, t := range w.Targets {
			if _, ok := systems[t.ASN]; !ok && t.ASN != 0 {
				a := as{name: t.ASName, netType: "DC"}
				if id, ok := providerIDs[t.ProviderSlug]; ok {
					a.provider = &id
				}
				systems[t.ASN] = a
				order = append(order, t.ASN)
			}
		}
		for _, asn := range TransitASNs {
			if _, ok := systems[asn]; !ok {
				systems[asn] = as{name: fmt.Sprintf("Transit AS%d", asn), netType: "UNK"}
				order = append(order, asn)
			}
		}
		for _, asn := range order {
			a := systems[asn]
			var country *string
			if a.country != "" {
				country = &a.country
			}
			if _, err := tx.Exec(ctx, `INSERT INTO autonomous_systems (asn, name, org_name, country, network_type, provider_id, source)
				VALUES ($1, $2, $2, $3, $4, $5, 'scenario')`, int64(asn), a.name, country, a.netType, a.provider); err != nil {
				return fmt.Errorf("scenario: AS%d: %w", asn, err)
			}
		}

		for _, n := range w.Nodes {
			var ipv6 *netip.Addr
			var prefix6 *netip.Prefix
			if n.HasIPv6 && n.IPv6.IsValid() {
				a := n.IPv6
				ipv6 = &a
				p := netip.PrefixFrom(a, 48).Masked()
				prefix6 = &p
			}
			var ipv4 *netip.Addr
			var prefix4 *netip.Prefix
			if n.IPv4.IsValid() {
				a := n.IPv4
				ipv4 = &a
				p := netip.PrefixFrom(a, 24).Masked()
				prefix4 = &p
			}
			var onlineSince *time.Time
			if n.Status == "online" {
				onlineSince = &n.FirstResultAt
			}
			_, err := tx.Exec(ctx, `INSERT INTO nodes (
					id, name, public_id, status, status_changed_at, health, ownership, role, trust_level, trust_score,
					country, continent, city, location_code, network_type, asn, as_name, isp,
					ipv4, ipv6, prefix_v4, prefix_v6, has_ipv4, has_ipv6,
					registered_at, approved_at, first_result_at, last_heartbeat_at, last_result_at, online_since, updated_at)
				VALUES ($1, $2, $3, $4, $5, 'ok', 'platform', 'probe', $6, $7,
					$8, $9, $10, $11, $12, $13, $14, $14,
					$15, $16, $17, $18, $19, $20,
					$21, $21, $22, $23, $23, $24, $23)`,
				n.ID, n.Name, n.PublicID, n.Status, n.RegisteredAt, n.Trust, trustScore(n.Trust),
				n.Country, n.Continent, n.City, n.Location, n.NetworkType, int64(n.ASN), n.ASName,
				ipv4, ipv6, prefix4, prefix6, ipv4 != nil, ipv6 != nil,
				n.RegisteredAt, n.FirstResultAt, now, onlineSince)
			if err != nil {
				return fmt.Errorf("scenario: node %s: %w", n.Name, err)
			}
		}

		for _, t := range w.Targets {
			var provider *uuid.UUID
			if id, ok := providerIDs[t.ProviderSlug]; ok {
				provider = &id
			}
			_, err := tx.Exec(ctx, `INSERT INTO targets (
					id, slug, name, category, provider_id, host, asn, scope, anycast, protocols, priority,
					status, approval_basis, enabled, validation_status, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, 'global', true, $8, $9,
					'approved', 'public_service', true, 'ok', $10, $10)`,
				t.ID, t.Slug, t.Name, t.Category, provider, t.Host, int64(t.ASN), t.Types, t.Priority, t.CreatedAt)
			if err != nil {
				return fmt.Errorf("scenario: target %s: %w", t.Slug, err)
			}
		}
		return nil
	})
}

// SetNodeStatus sets status and status_changed_at of the nodes, in the
// database and in the world.
func (w *World) SetNodeStatus(ctx context.Context, pool *pgxpool.Pool, ids []uuid.UUID, status string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := pool.Exec(ctx, `UPDATE nodes SET status = $1::text, status_changed_at = $2::timestamptz, updated_at = $2::timestamptz,
			online_since = CASE WHEN $1::text = 'online' THEN $2::timestamptz ELSE NULL END
		WHERE id = ANY($3)`, status, at.UTC(), ids)
	if err != nil {
		return fmt.Errorf("scenario: set node status: %w", err)
	}
	set := map[uuid.UUID]bool{}
	for _, id := range ids {
		set[id] = true
	}
	for i := range w.Nodes {
		if set[w.Nodes[i].ID] {
			w.Nodes[i].Status = status
		}
	}
	return nil
}

// SetNodeTrust sets trust_level of the nodes, in the database and in the
// world. Measurements written afterwards carry the new level in node_trust.
func (w *World) SetNodeTrust(ctx context.Context, pool *pgxpool.Pool, ids []uuid.UUID, trust string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := pool.Exec(ctx, `UPDATE nodes SET trust_level = $1, trust_score = $2, updated_at = $3 WHERE id = ANY($4)`,
		trust, trustScore(trust), at.UTC(), ids); err != nil {
		return fmt.Errorf("scenario: set node trust: %w", err)
	}
	set := map[uuid.UUID]bool{}
	for _, id := range ids {
		set[id] = true
	}
	for i := range w.Nodes {
		if set[w.Nodes[i].ID] {
			w.Nodes[i].Trust = trust
		}
	}
	return nil
}
