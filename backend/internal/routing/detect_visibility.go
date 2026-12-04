package routing

import (
	"fmt"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// tickVisibility runs the loss-of-visibility state machine of every watched
// prefix (the watchlist entries themselves, not their more specifics).
//
// The share is "peers that carry the prefix" over "peers known for the
// prefix". A peer is known once it announced or withdrew the prefix, or was
// in the RIB snapshot the state was seeded with. Peers whose session went
// down leave the known set, so a collector or session reset moves both
// numbers and not the share.
//
//	ok   --share < loss threshold for VisibilityLossAfter-->       lost
//	lost --share >= recover threshold for VisibilityRecoverAfter--> ok
//
// The two thresholds differ (hysteresis), so a prefix that hovers around one
// value does not flap between the states.
func (g *engine) tickVisibility(now time.Time, out []Notable) []Notable {
	if g.inWarmup(now) {
		// The state is incomplete: neither a loss nor a recovery can be
		// concluded from it.
		return out
	}
	for _, ps := range g.table.prefixes {
		if !ps.exact {
			continue
		}
		carrying, known, collectors := ps.visibility()
		share := 0.0
		if known > 0 {
			share = float64(carrying) / float64(known)
		}

		if !ps.visLost {
			// Without a snapshot the known peers are only those that sent an
			// update. That is a weak baseline: ask for two collectors.
			eligible := known >= g.opt.VisibilityMinPeers && (ps.seeded || collectors >= 2)
			if !eligible || share >= g.opt.VisibilityLossShare {
				ps.visLossSince = time.Time{}
				continue
			}
			if ps.visLossSince.IsZero() {
				ps.visLossSince = now
				ps.visLowestShare = share
			}
			if share < ps.visLowestShare {
				ps.visLowestShare = share
			}
			if now.Sub(ps.visLossSince) < g.opt.VisibilityLossAfter {
				continue
			}
			ps.visLost, ps.visLostAt = true, now
			ps.visRecoverSince = time.Time{}
			out = append(out, g.visibilityLoss(now, ps, carrying, known, collectors, share))
			continue
		}

		if known == 0 || share < g.opt.VisibilityRecoverShare {
			ps.visRecoverSince = time.Time{}
			continue
		}
		if ps.visRecoverSince.IsZero() {
			ps.visRecoverSince = now
		}
		if now.Sub(ps.visRecoverSince) < g.opt.VisibilityRecoverAfter {
			continue
		}
		lostFor := now.Sub(ps.visLostAt)
		ps.visLost = false
		ps.visLossSince, ps.visRecoverSince = time.Time{}, time.Time{}
		n := Notable{
			At: now, Kind: KindVisibilityLoss, AnomalyKind: AnomalyVisibilityLoss,
			Prefix: ps.prefix, PeersSeen: carrying, RPKI: RPKIUnknown, Severity: SeverityInformational,
			Summary: fmt.Sprintf("%s is visible again at %d of %s (%s) after %s",
				ps.prefix, carrying, plural(known, "known peer", "known peers"), percent(share), shortDuration(lostFor)),
			SummaryText: loctext.New("routing.visibility_recovered", loctext.P{"prefix": ps.prefix.String(), "carrying": carrying, "known": known,
				"share": percentValue(share), "lost_for": loctext.Duration(lostFor)}),
			Details: map[string]any{
				"phase": "recovered", "carrying_peers": carrying, "known_peers": known, "share": share,
				"lost_for_sec": int(lostFor.Seconds()), "recover_share": g.opt.VisibilityRecoverShare,
				"closed_reason": "visibility recovered",
			},
			Fingerprint: fingerprint(AnomalyVisibilityLoss, ps.prefix.String()),
			ScopeType:   "prefix", ScopeID: ps.prefix.String(),
			Metric: "visible_peer_share", Observed: fptr(share), Baseline: fptr(1),
			WindowStart: ps.visLostAt, WindowEnd: now,
			Resolved: true, Record: true,
		}
		if oc := ps.origins(); len(oc) > 0 {
			n.OriginASN, n.Path, n.Collectors, n.PeerASNs = oc[0].origin, oc[0].path, oc[0].collectors, oc[0].peerASNs
		}
		out = append(out, n)
	}
	return out
}

func (g *engine) visibilityLoss(now time.Time, ps *prefixState, carrying, known, collectors int, share float64) Notable {
	baseline := "rib_snapshot"
	if !ps.seeded {
		baseline = "stream"
	}
	sev := SeverityMinor
	switch {
	case carrying == 0:
		sev = SeverityMajor
	case share < 0.25:
		sev = SeverityModerate
	}
	// Without a snapshot, peers that never sent an update are unknown, so
	// the share overstates the loss.
	if baseline == "stream" && sev.rank() > SeverityModerate.rank() {
		sev = SeverityModerate
	}
	summary := fmt.Sprintf("%s is visible at %d of %s (%s), below %s for %s",
		ps.prefix, carrying, plural(known, "known peer", "known peers"), percent(share),
		percent(g.opt.VisibilityLossShare), shortDuration(now.Sub(ps.visLossSince)))
	if baseline == "stream" {
		summary += "; known peers are only those seen in the live stream"
	}
	text := loctext.New("routing.visibility_lost", loctext.P{"prefix": ps.prefix.String(), "carrying": carrying, "known": known,
		"share": percentValue(share), "threshold": percentValue(g.opt.VisibilityLossShare),
		"duration": loctext.Duration(now.Sub(ps.visLossSince)), "stream": baseline == "stream"})
	var lastOrigin uint32
	var lastPath []uint32
	var latest time.Time
	asns := map[uint32]struct{}{}
	for _, r := range ps.routes {
		asns[r.peerASN] = struct{}{}
		if r.lastAnnounce.After(latest) && r.origin != 0 {
			latest, lastOrigin, lastPath = r.lastAnnounce, r.origin, r.path
		}
	}
	cols := map[string]struct{}{}
	for k := range ps.routes {
		cols[k.collector] = struct{}{}
	}
	return Notable{
		At: now, Kind: KindVisibilityLoss, AnomalyKind: AnomalyVisibilityLoss,
		Prefix: ps.prefix, OriginASN: lastOrigin, Path: lastPath, Collectors: sortedKeys(cols),
		PeersSeen: carrying, PeerASNs: len(asns), RPKI: RPKIUnknown, Severity: sev, Summary: summary, SummaryText: text,
		Details: map[string]any{
			"suspected":      true,
			"confidence":     map[bool]string{true: "medium", false: "low"}[ps.seeded],
			"note":           suspicionNote + " Fewer peers carrying a prefix can also be a deliberate change of announcements.",
			"phase":          "lost",
			"baseline":       baseline,
			"carrying_peers": carrying,
			"known_peers":    known,
			"collectors":     collectors,
			"share":          share,
			"lowest_share":   ps.visLowestShare,
			"loss_share":     g.opt.VisibilityLossShare,
			"below_for_sec":  int(now.Sub(ps.visLossSince).Seconds()),
			"last_origin":    lastOrigin,
		},
		Fingerprint: fingerprint(AnomalyVisibilityLoss, ps.prefix.String()),
		ScopeType:   "prefix", ScopeID: ps.prefix.String(),
		Dimension: map[string]any{"ip_version": ipVersionOf(ps)},
		Metric:    "visible_peer_share", Observed: fptr(share), Baseline: fptr(1),
		WindowStart: ps.visLossSince, WindowEnd: now, Record: true,
	}
}

func ipVersionOf(ps *prefixState) int {
	if ps.prefix.Addr().Is4() {
		return 4
	}
	return 6
}
