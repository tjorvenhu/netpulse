package registry

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
)

var blocklistOrigins = []string{"admin", "opt_out", "abuse_report", "system"}

const blocklistCols = `id::text, kind, value, reason, requested_by, origin, coalesce(created_by::text, ''), created_at, expires_at`

func scanBlocklistEntry(row pgx.Row) (BlocklistEntry, error) {
	var e BlocklistEntry
	err := row.Scan(&e.ID, &e.Kind, &e.Value, &e.Reason, &e.RequestedBy, &e.Origin, &e.CreatedBy, &e.CreatedAt, &e.ExpiresAt)
	return e, err
}

// AddBlocklistEntry puts an address range, a hostname, a domain suffix or an
// AS number on the blocklist and enforces it before returning:
//
//   - every target the entry covers is disabled (an approved target becomes
//     disabled, with a review row that names the entry),
//   - its assignments are deactivated and its open jobs cancelled,
//   - every node gets a new plan version, because every plan carries the
//     blocklist and the agents enforce it at connect time as well.
//
// Adding an entry that exists updates its reason and expiry and enforces it
// again.
func (s *Service) AddBlocklistEntry(ctx context.Context, in BlocklistInput, actor Actor) (BlockResult, error) {
	var out BlockResult
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.addBlocklistEntry(ctx, tx, in, actor, "")
		return err
	})
	if err != nil {
		return BlockResult{}, err
	}
	s.changed(ChangeTarget)
	return out, nil
}

// addBlocklistEntry does the work of AddBlocklistEntry inside tx. skipID is
// a target the caller changes itself in the same transaction (an opt-out).
func (s *Service) addBlocklistEntry(ctx context.Context, tx pgx.Tx, in BlocklistInput, actor Actor, skipID string) (BlockResult, error) {
	value, err := netpolicy.NormalizeEntry(in.Kind, in.Value)
	if err != nil {
		return BlockResult{}, invalid("value", "invalid", "%v", err)
	}
	if in.Origin == "" {
		in.Origin = "admin"
	}
	if !slices.Contains(blocklistOrigins, in.Origin) {
		return BlockResult{}, invalid("origin", "unknown", "origin %q unknown", in.Origin)
	}
	now := s.now()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return BlockResult{}, invalid("expires_at", "in_the_past", "expires_at is in the past")
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxNoteLen {
		reason = reason[:maxNoteLen]
	}
	entry, err := scanBlocklistEntry(tx.QueryRow(ctx, `
INSERT INTO target_blocklist (id, kind, value, reason, requested_by, origin, created_by, created_at, expires_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::uuid, $8, $9)
ON CONFLICT (kind, value) DO UPDATE SET reason = EXCLUDED.reason, requested_by = EXCLUDED.requested_by, origin = EXCLUDED.origin, expires_at = EXCLUDED.expires_at
RETURNING `+blocklistCols, newID(), in.Kind, value, reason, strings.TrimSpace(in.RequestedBy), in.Origin, nullable(actor.UserID), now, in.ExpiresAt))
	if err != nil {
		return BlockResult{}, pgErr(err, "add blocklist entry")
	}
	out := BlockResult{Entry: entry, DisabledTargets: []string{}, NodesWithRemovedWork: []string{}}

	list, _ := netpolicy.NewBlocklist([]netpolicy.Entry{{ID: entry.ID, Kind: entry.Kind, Value: entry.Value}})
	rows, err := tx.Query(ctx, `SELECT id::text, host, coalesce(asn, 0), status, enabled FROM targets WHERE merged_into IS NULL ORDER BY id FOR UPDATE`)
	if err != nil {
		return BlockResult{}, fmt.Errorf("registry: enforce blocklist: %w", err)
	}
	type hit struct {
		id, status string
		enabled    bool
	}
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*hit, error) {
		var h hit
		var host string
		var asn int64
		if err := row.Scan(&h.id, &host, &asn, &h.status, &h.enabled); err != nil {
			return nil, err
		}
		if _, covered := list.Match(host, asn); !covered {
			return nil, nil
		}
		return &h, nil
	})
	if err != nil {
		return BlockResult{}, fmt.Errorf("registry: enforce blocklist: %w", err)
	}
	note := fmt.Sprintf("Blocklist entry %s %s.", entry.Kind, entry.Value)
	if reason != "" {
		note += " " + reason
	}
	for _, h := range hits {
		if h == nil {
			continue
		}
		out.DisabledTargets = append(out.DisabledTargets, h.id)
		if h.id == skipID || (!h.enabled && h.status != StatusApproved) {
			continue
		}
		status := h.status
		changes := map[string]change{}
		if status == StatusApproved {
			status = StatusDisabled
			changes["status"] = change{From: h.status, To: status}
		}
		if h.enabled {
			changes["enabled"] = change{From: true, To: false}
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET status = $2, enabled = false, updated_at = $3 WHERE id = $1::uuid`, h.id, status, now); err != nil {
			return BlockResult{}, pgErr(err, "disable blocked target")
		}
		if err := addReview(ctx, tx, now, h.id, actor, ActionDisabled, note, changes); err != nil {
			return BlockResult{}, err
		}
	}
	nodes, err := stopMeasuring(ctx, tx, now, out.DisabledTargets)
	if err != nil {
		return BlockResult{}, err
	}
	if nodes != nil {
		out.NodesWithRemovedWork = nodes
	}
	out.PlanVersionsBumped, err = bumpAllNodes(ctx, tx)
	if err != nil {
		return BlockResult{}, err
	}
	return out, nil
}

// bumpAllNodes gives every node that can still receive a plan a fresh plan
// version. The blocklist is part of every plan.
func bumpAllNodes(ctx context.Context, q querier) (int, error) {
	rows, err := q.Query(ctx, `SELECT id::text FROM nodes WHERE status NOT IN ('retired','revoked') ORDER BY id FOR UPDATE`)
	if err != nil {
		return 0, fmt.Errorf("registry: bump plan versions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("registry: bump plan versions: %w", err)
	}
	return len(ids), bumpPlanVersions(ctx, q, ids)
}

// RemoveBlocklistEntry deletes an entry. Targets it had disabled stay
// disabled: a person decides whether they are measured again (Enable).
func (s *Service) RemoveBlocklistEntry(ctx context.Context, id string, actor Actor) error {
	if !validID(id) {
		return ErrNotFound
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		entry, err := scanBlocklistEntry(tx.QueryRow(ctx, `DELETE FROM target_blocklist WHERE id = $1::uuid RETURNING `+blocklistCols, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("registry: remove blocklist entry: %w", err)
		}
		s.log.Info("registry: blocklist entry removed", "kind", entry.Kind, "value", entry.Value, "by", actor.UserID)
		_, err = bumpAllNodes(ctx, tx)
		return err
	})
	if err != nil {
		return err
	}
	s.changed(ChangeTarget)
	return nil
}

// PruneBlocklist deletes entries whose expiry has passed and returns how
// many there were.
func (s *Service) PruneBlocklist(ctx context.Context) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM target_blocklist WHERE expires_at IS NOT NULL AND expires_at <= $1`, s.now())
		if err != nil {
			return fmt.Errorf("registry: prune blocklist: %w", err)
		}
		n = int(tag.RowsAffected())
		if n == 0 {
			return nil
		}
		_, err = bumpAllNodes(ctx, tx)
		return err
	})
	return n, err
}

// ListBlocklist returns all entries, newest first. Expired entries are
// included until PruneBlocklist removes them; they no longer block anything.
func (s *Service) ListBlocklist(ctx context.Context) ([]BlocklistEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+blocklistCols+` FROM target_blocklist ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("registry: list blocklist: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BlocklistEntry, error) { return scanBlocklistEntry(row) })
	if err != nil {
		return nil, fmt.Errorf("registry: list blocklist: %w", err)
	}
	if entries == nil {
		entries = []BlocklistEntry{}
	}
	return entries, nil
}

// BlocklistFor returns the entries that are in force, in the form the agent
// API puts into every plan.
func (s *Service) BlocklistFor(ctx context.Context) ([]netpolicy.Entry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, kind, value FROM target_blocklist WHERE expires_at IS NULL OR expires_at > $1 ORDER BY kind, value`, s.now())
	if err != nil {
		return nil, fmt.Errorf("registry: load blocklist: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (netpolicy.Entry, error) {
		var e netpolicy.Entry
		err := row.Scan(&e.ID, &e.Kind, &e.Value)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("registry: load blocklist: %w", err)
	}
	return entries, nil
}
