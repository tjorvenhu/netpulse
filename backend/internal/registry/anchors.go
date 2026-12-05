package registry

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Platform anchors as targets (docs/targets.md, "Anchor targets").
//
// A node with ownership platform and role anchor is an endpoint the platform
// operates itself. SyncAnchors keeps one target of category anchor per such
// node and address family: created approved with the basis
// own_infrastructure, the host following the node's address, measured only
// while the node is active. The rows are recognised by their source_ref, so
// an anchor target an operator created by hand is never touched.

// anchorSourcePrefix starts the source_ref of every target SyncAnchors owns.
const anchorSourcePrefix = "anchor-node:"

// anchorActiveStatuses are the node statuses in which an anchor is measured.
// Offline, in maintenance or quarantined it is not: its silence would read as
// an outage of the network around it.
var anchorActiveStatuses = []string{"online", "degraded", "updating"}

// anchorActor edits anchor targets. An edit that changes the host keeps the
// approval, because the endpoint is still the same platform machine.
var anchorActor = Actor{Admin: true}

// AnchorSyncReport counts what SyncAnchors changed.
type AnchorSyncReport struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
	Resumed int `json:"resumed"`
	Paused  int `json:"paused"`
	Skipped int `json:"skipped"`
}

// Changed reports whether a target was created or changed.
func (r AnchorSyncReport) Changed() bool {
	return r.Created+r.Updated+r.Resumed+r.Paused > 0
}

type anchorNode struct {
	id, publicID, status string
	anchor               bool // ownership platform and role anchor
	ipv4, ipv6           *netip.Addr
	asn                  *int64
	country, continent   *string
	region, city         string
	lat, lon             *float64
	accuracyKm           *int
}

func (n *anchorNode) addr(family int) *netip.Addr {
	if family == 6 {
		return n.ipv6
	}
	return n.ipv4
}

func (n *anchorNode) active() bool {
	return n.anchor && slices.Contains(anchorActiveStatuses, n.status)
}

func anchorSourceRef(nodeID string, family int) string {
	return fmt.Sprintf("%s%s:v%d", anchorSourcePrefix, nodeID, family)
}

// anchorInput is the target of one anchor node and address family.
func anchorInput(n *anchorNode, family int, addr netip.Addr) TargetInput {
	return TargetInput{
		Slug:          fmt.Sprintf("anchor-%s-v%d", strings.ToLower(n.publicID), family),
		Name:          fmt.Sprintf("Anchor %s (IPv%d)", n.publicID, family),
		Category:      "anchor",
		Host:          addr.String(),
		IPVersion:     family,
		ASN:           n.asn,
		Country:       n.country,
		Continent:     n.continent,
		RegionName:    n.region,
		City:          n.city,
		Latitude:      n.lat,
		Longitude:     n.lon,
		GeoAccuracyKm: n.accuracyKm,
		Scope:         "regional",
		IsAnchor:      true,
		AnchorNodeID:  n.id,
		Protocols:     []string{"ping"},
		Priority:      50,
		// The plan anchors-ping sends 10 observers once a minute.
		MaxRequestsPerMin: 60,
		MaxNodes:          50,
		MinNodes:          3,
		ApprovalBasis:     "own_infrastructure",
		ApprovalNote:      "Platform anchor node " + n.publicID + ", a machine the platform operates.",
		SourceRef:         anchorSourceRef(n.id, family),
		Tags:              []string{"anchor"},
	}
}

// withNodeAddress returns in with the address and location of the node, the
// fields that follow the node. Everything else stays as an operator left it.
func withNodeAddress(in TargetInput, n *anchorNode, family int, addr netip.Addr) TargetInput {
	in.Host, in.IPVersion = addr.String(), family
	in.ASN, in.Country, in.Continent = n.asn, n.country, n.continent
	in.RegionName, in.City = n.region, n.city
	in.Latitude, in.Longitude, in.GeoAccuracyKm = n.lat, n.lon, n.accuracyKm
	in.AnchorNodeID = n.id
	return in
}

// SyncAnchors brings the anchor targets in line with the platform anchor
// nodes. It does not call OnPlanChange: it runs as the Prepare step of a
// scheduler run, and that run plans with the result.
//
// A target that cannot be created or moved (blocklisted address, another
// target with the same host) is skipped and logged; a target that cannot
// follow its node is paused rather than left pointing at an old address.
func (s *Service) SyncAnchors(ctx context.Context) (AnchorSyncReport, error) {
	var rep AnchorSyncReport
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rep = AnchorSyncReport{}
		managed, err := loadAnchorTargets(ctx, tx)
		if err != nil {
			return err
		}
		nodeIDs := make([]string, 0, len(managed))
		for ref := range managed {
			if id, _, ok := parseAnchorSourceRef(ref); ok {
				nodeIDs = append(nodeIDs, id)
			}
		}
		nodes, err := loadAnchorNodes(ctx, tx, nodeIDs)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			for _, family := range []int{4, 6} {
				if err := s.syncAnchor(ctx, tx, n, family, managed[anchorSourceRef(n.id, family)], &rep); err != nil {
					return err
				}
				delete(managed, anchorSourceRef(n.id, family))
			}
		}
		// Targets whose node is gone (deleted with its history).
		for _, t := range managed {
			if err := s.pauseAnchor(ctx, tx, t, "The anchor node no longer exists.", &rep); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return AnchorSyncReport{}, err
	}
	if rep.Changed() || rep.Skipped > 0 {
		s.log.Info("registry: anchor targets synchronised", "created", rep.Created, "updated", rep.Updated,
			"resumed", rep.Resumed, "paused", rep.Paused, "skipped", rep.Skipped)
	}
	return rep, nil
}

func (s *Service) syncAnchor(ctx context.Context, tx pgx.Tx, n *anchorNode, family int, cur *Target, rep *AnchorSyncReport) error {
	addr := n.addr(family)
	if cur == nil {
		if !n.active() || addr == nil {
			return nil
		}
		return s.savepoint(ctx, tx, rep, "create anchor target", n, family, func(sp pgx.Tx) error {
			_, err := s.createTarget(ctx, sp, anchorInput(n, family, *addr), OriginAnchor, System)
			if err == nil {
				rep.Created++
			}
			return err
		})
	}
	if cur.MergedInto != "" {
		return nil
	}
	if !n.anchor || addr == nil {
		reason := "The node is no longer a platform anchor."
		if n.anchor {
			reason = fmt.Sprintf("The anchor node has no IPv%d address.", family)
		}
		return s.pauseAnchor(ctx, tx, cur, reason, rep)
	}

	before := cur.TargetInput
	NormalizeTarget(&before)
	next := withNodeAddress(before, n, family, *addr)
	NormalizeTarget(&next)
	if len(diffInputs(&before, &next)) > 0 {
		moved := false
		if err := s.savepoint(ctx, tx, rep, "update anchor target", n, family, func(sp pgx.Tx) error {
			_, _, err := s.updateTarget(ctx, sp, cur.ID, next, anchorActor, "Follows the address and location of the anchor node.", ActionEdited)
			moved = err == nil
			return err
		}); err != nil {
			return err
		}
		if !moved {
			return s.pauseAnchor(ctx, tx, cur, "The new address of the anchor node cannot be measured.", rep)
		}
		rep.Updated++
		after, err := getTarget(ctx, tx, cur.ID)
		if err != nil {
			return err
		}
		cur = &after
	}
	return s.setAnchorActive(ctx, tx, cur, n, rep)
}

// setAnchorActive resumes or pauses an approved anchor target with the
// state of its node. A target an operator disabled, rejected or sent back to
// review keeps that status.
func (s *Service) setAnchorActive(ctx context.Context, tx pgx.Tx, t *Target, n *anchorNode, rep *AnchorSyncReport) error {
	if t.Status != StatusApproved {
		return nil
	}
	switch {
	case n.active() && !t.Enabled:
		if err := checkBlocked(ctx, tx, s.now(), t.Host, t.ASN); err != nil {
			if errors.Is(err, ErrInvalid) {
				rep.Skipped++
				s.log.Warn("registry: anchor target stays paused", "target", t.Slug, "error", err)
				return nil
			}
			return err
		}
		return s.setAnchorEnabled(ctx, tx, t, true, ActionEnabled, "The anchor node is active again.", rep)
	case !n.active() && t.Enabled:
		return s.setAnchorEnabled(ctx, tx, t, false, ActionDisabled, "The anchor node is "+n.status+".", rep)
	}
	return nil
}

func (s *Service) pauseAnchor(ctx context.Context, tx pgx.Tx, t *Target, note string, rep *AnchorSyncReport) error {
	if t.Status != StatusApproved || !t.Enabled {
		return nil
	}
	return s.setAnchorEnabled(ctx, tx, t, false, ActionDisabled, note, rep)
}

// setAnchorEnabled flips the enabled flag and keeps the status approved, so
// that resuming needs no new review.
func (s *Service) setAnchorEnabled(ctx context.Context, tx pgx.Tx, t *Target, enabled bool, action, note string, rep *AnchorSyncReport) error {
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE targets SET enabled = $2, updated_at = $3 WHERE id = $1::uuid`, t.ID, enabled, now); err != nil {
		return pgErr(err, "set anchor target enabled")
	}
	if err := addReview(ctx, tx, now, t.ID, System, action, note, map[string]change{"enabled": {From: t.Enabled, To: enabled}}); err != nil {
		return err
	}
	if enabled {
		rep.Resumed++
		return nil
	}
	rep.Paused++
	_, err := stopAndBump(ctx, tx, now, []string{t.ID})
	return err
}

// savepoint runs fn in a savepoint. A validation error or a conflict rolls
// the savepoint back, is logged and counted as skipped; other errors end the
// sync.
func (s *Service) savepoint(ctx context.Context, tx pgx.Tx, rep *AnchorSyncReport, what string, n *anchorNode, family int, fn func(sp pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("registry: savepoint: %w", err)
	}
	if err := fn(sp); err != nil {
		_ = sp.Rollback(ctx)
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
			rep.Skipped++
			s.log.Warn("registry: "+what+" skipped", "node", n.publicID, "ip_version", family, "error", err)
			return nil
		}
		return err
	}
	return sp.Commit(ctx)
}

func parseAnchorSourceRef(ref string) (nodeID string, family int, ok bool) {
	rest, found := strings.CutPrefix(ref, anchorSourcePrefix)
	if !found {
		return "", 0, false
	}
	id, fam, found := strings.Cut(rest, ":v")
	if !found || !validID(id) || (fam != "4" && fam != "6") {
		return "", 0, false
	}
	return id, int(fam[0] - '0'), true
}

// loadAnchorTargets returns the targets SyncAnchors owns, by source_ref.
func loadAnchorTargets(ctx context.Context, tx pgx.Tx) (map[string]*Target, error) {
	rows, err := tx.Query(ctx, `SELECT id::text FROM targets WHERE category = 'anchor' AND source_ref LIKE $1 || '%' AND merged_into IS NULL ORDER BY created_at FOR UPDATE`, anchorSourcePrefix)
	if err != nil {
		return nil, fmt.Errorf("registry: load anchor targets: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("registry: load anchor targets: %w", err)
	}
	out := make(map[string]*Target, len(ids))
	for _, id := range ids {
		t, err := getTarget(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if _, dup := out[t.SourceRef]; !dup {
			out[t.SourceRef] = &t
		}
	}
	return out, nil
}

// loadAnchorNodes returns the platform anchors and the nodes behind existing
// anchor targets, which may have stopped being anchors.
func loadAnchorNodes(ctx context.Context, tx pgx.Tx, ids []string) ([]*anchorNode, error) {
	rows, err := tx.Query(ctx, `
SELECT id::text, public_id, status, ownership = 'platform' AND role = 'anchor', host(ipv4), host(ipv6), asn,
       country::text, continent::text, region_name, city, latitude, longitude, geo_accuracy_km
FROM nodes
WHERE (ownership = 'platform' AND role = 'anchor') OR id::text = ANY($1)
ORDER BY id`, ids)
	if err != nil {
		return nil, fmt.Errorf("registry: load anchor nodes: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*anchorNode, error) {
		var n anchorNode
		var v4, v6 *string
		if err := row.Scan(&n.id, &n.publicID, &n.status, &n.anchor, &v4, &v6, &n.asn,
			&n.country, &n.continent, &n.region, &n.city, &n.lat, &n.lon, &n.accuracyKm); err != nil {
			return nil, fmt.Errorf("registry: load anchor nodes: %w", err)
		}
		n.ipv4, n.ipv6 = parseNodeAddr(v4, true), parseNodeAddr(v6, false)
		return &n, nil
	})
}

// parseNodeAddr returns the address when it belongs to the family. Unknown
// or mixed-up values (an IPv4-mapped IPv6 address) count as no address.
func parseNodeAddr(v *string, want4 bool) *netip.Addr {
	if v == nil {
		return nil
	}
	a, err := netip.ParseAddr(*v)
	if err != nil || a.Is4() != want4 || a.Is4In6() {
		return nil
	}
	return &a
}
