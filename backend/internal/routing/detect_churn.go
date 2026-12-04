package routing

import (
	"fmt"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

func (g *engine) countChurn(ps *prefixState, e *Event) {
	ps.churnCount++
	if ps.churnPeers == nil {
		ps.churnPeers = map[peerKey]struct{}{}
	}
	if len(ps.churnPeers) < maxSightings {
		ps.churnPeers[peerKey{collector: e.Collector, peer: e.PeerIP}] = struct{}{}
	}
}

// tickChurn closes a churn window when ChurnWindow has passed and compares
// the number of updates of each prefix with that prefix's own history.
//
// A window is unstable if the count is at least ChurnMinUpdates, at least
// ChurnFactor times the median of the previous windows, at least ChurnZ
// robust standard deviations above it, and comes from at least churnMinPeers
// peers. Until a prefix has ChurnBaselineMin windows of history nothing is
// reported. Unstable windows are not added to the history, so an episode
// does not become its own baseline.
func (g *engine) tickChurn(now time.Time, out []Notable) []Notable {
	if g.churnWindowStart.IsZero() {
		g.churnWindowStart = now
		return out
	}
	if now.Sub(g.churnWindowStart) < g.opt.ChurnWindow {
		return out
	}
	windowStart := g.churnWindowStart
	g.churnWindowStart = now
	warm := g.inWarmup(now) || g.inWarmup(windowStart)
	for _, ps := range g.table.prefixes {
		count, peers := ps.churnCount, len(ps.churnPeers)
		ps.churnCount = 0
		ps.churnPeers = nil
		if warm {
			// A window that overlaps the warm-up holds the burst of a fresh
			// connection. It is neither judged nor remembered.
			continue
		}
		unstable := false
		var z, med float64
		if len(ps.churnHistory) >= g.opt.ChurnBaselineMin {
			sample := make([]float64, len(ps.churnHistory))
			for i, v := range ps.churnHistory {
				sample[i] = float64(v)
			}
			z, med = robustZ(float64(count), sample, 1)
			floor := med
			if floor < 1 {
				floor = 1
			}
			unstable = count >= g.opt.ChurnMinUpdates && float64(count) >= g.opt.ChurnFactor*floor && z >= g.opt.ChurnZ && peers >= churnMinPeers
		}
		fp := fingerprint(AnomalyInstability, ps.prefix.String())
		switch {
		case unstable && !ps.churnUnstable:
			ps.churnUnstable = true
			sev := SeverityMinor
			if float64(count) >= 10*g.opt.ChurnFactor*maxf(med, 1) {
				sev = SeverityModerate
			}
			n := Notable{
				At: now, Kind: KindInstability, AnomalyKind: AnomalyInstability,
				Prefix: ps.prefix, PeersSeen: peers, RPKI: RPKIUnknown, Severity: sev,
				Summary: fmt.Sprintf("%s had %s from %s in %s, baseline %.0f per window",
					ps.prefix, plural(count, "update", "updates"), plural(peers, "peer", "peers"), shortDuration(now.Sub(windowStart)), med),
				SummaryText: loctext.New("routing.instability", loctext.P{"prefix": ps.prefix.String(), "updates": count, "peers": peers,
					"window": loctext.Duration(now.Sub(windowStart)), "baseline": loctext.Round(med, 0)}),
				Details: map[string]any{
					"suspected":        true,
					"confidence":       "medium",
					"note":             suspicionNote + " Many updates for one prefix point to an unstable link or session somewhere on the path, not necessarily at the origin.",
					"updates":          count,
					"peers":            peers,
					"window_sec":       int(now.Sub(windowStart).Seconds()),
					"baseline_median":  med,
					"baseline_windows": len(ps.churnHistory),
					"robust_z":         z,
					"watched_prefix":   ps.watch.String(),
				},
				Fingerprint: fp, ScopeType: "prefix", ScopeID: ps.prefix.String(),
				Dimension: map[string]any{"ip_version": ipVersionOf(ps)},
				Metric:    "updates_per_window", Observed: fptr(float64(count)), Baseline: fptr(med), Deviation: fptr(z),
				WindowStart: windowStart, WindowEnd: now, Record: true,
			}
			if oc := ps.origins(); len(oc) > 0 {
				n.OriginASN, n.Path, n.Collectors, n.PeerASNs = oc[0].origin, oc[0].path, oc[0].collectors, oc[0].peerASNs
			}
			out = append(out, n)
		case !unstable && ps.churnUnstable && count < (g.opt.ChurnMinUpdates+1)/2:
			ps.churnUnstable = false
			out = append(out, g.resolveSimple(now, AnomalyInstability, KindInstability, fp, ps.prefix,
				fmt.Sprintf("%s in the last window", plural(count, "update", "updates"))))
		}
		if !unstable && !ps.churnUnstable {
			ps.churnHistory = append(ps.churnHistory, count)
			if extra := len(ps.churnHistory) - g.opt.ChurnBaselineWindows; extra > 0 {
				ps.churnHistory = append(ps.churnHistory[:0], ps.churnHistory[extra:]...)
			}
		}
	}
	return out
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
