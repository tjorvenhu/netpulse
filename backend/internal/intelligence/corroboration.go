package intelligence

import (
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
)

// PlatformHealth is the optional view of the platform's own state. When it is
// not wired, the engine derives both values from data.
type PlatformHealth interface {
	IngestLagSec() float64
	MassOfflineActive() bool
}

// PlatformInput is everything the platform rule looks at.
type PlatformInput struct {
	Source       string // "platform_health" or "derived"
	LagKnown     bool
	LagSec       float64
	Stalled      bool // no measurement at all in the last day although nodes are online
	MassOffline  bool
	NodesOffline int
	NodesTotal   int
	VolumeRatio  *float64 // observed / expected global volume, nil when unknown
}

// AssessPlatform decides whether the detectors must pause. The returned
// details are nil when the platform is healthy.
func AssessPlatform(in PlatformInput, cfg Config) *anomaly.Platform {
	p := &anomaly.Platform{Source: in.Source, IngestLagSec: in.LagSec, NodesOffline: in.NodesOffline,
		NodesTotal: in.NodesTotal, VolumeRatio: in.VolumeRatio}
	if in.NodesTotal > 0 {
		p.OfflineShare = float64(in.NodesOffline) / float64(in.NodesTotal)
	}
	if in.Stalled {
		p.Reasons = append(p.Reasons, "ingest_stalled")
	} else if in.LagKnown && in.LagSec > cfg.PlatformIngestLag.Seconds() {
		p.Reasons = append(p.Reasons, "ingest_lag")
	}
	if in.MassOffline {
		p.Reasons = append(p.Reasons, "mass_offline")
	}
	if in.VolumeRatio != nil && *in.VolumeRatio < cfg.PlatformMinVolumeRatio {
		p.Reasons = append(p.Reasons, "volume_collapse")
	}
	if len(p.Reasons) == 0 {
		return nil
	}
	return p
}

// activeNode reports whether the node is part of the measuring fleet.
func activeNode(n NodeInfo) bool {
	switch n.Status {
	case "online", "degraded", "offline", "updating":
		return true
	}
	return false
}

// MassOffline counts the nodes that went offline within the window against
// the fleet that was measuring before.
func MassOffline(nodes map[uuid.UUID]NodeInfo, now time.Time, cfg Config) (active bool, offline, total int) {
	for _, n := range nodes {
		if !activeNode(n) {
			continue
		}
		recent := n.Status == "offline" && now.Sub(n.StatusChangedAt) <= cfg.PlatformMassOfflineWindow && !n.StatusChangedAt.After(now)
		if n.Status == "offline" && !recent {
			continue // offline for long: not part of the fleet that just dropped
		}
		total++
		if recent {
			offline++
		}
	}
	active = offline >= cfg.PlatformMassOfflineMinNodes && total > 0 &&
		float64(offline)/float64(total) >= cfg.PlatformMassOfflineShare
	return active, offline, total
}

// DropoutGroup is a country or ASN whose nodes went offline together.
type DropoutGroup struct {
	ScopeType string // anomaly.ScopeASN or anomaly.ScopeCountry
	ScopeID   string
	Offline   int
	Total     int
	Since     time.Time // earliest status change of the offline nodes
}

// EvaluateDropout groups the nodes that went offline within the window by
// ASN and by country. A country whose offline nodes all sit in one ASN is
// reported for the ASN only.
func EvaluateDropout(nodes map[uuid.UUID]NodeInfo, now time.Time, cfg Config) []DropoutGroup {
	type acc struct {
		offline, total int
		since          time.Time
		asns           map[uint32]bool
	}
	groups := map[string]*acc{}
	add := func(scopeType, id string, n NodeInfo, recent bool) {
		k := scopeType + "|" + id
		g := groups[k]
		if g == nil {
			g = &acc{asns: map[uint32]bool{}}
			groups[k] = g
		}
		g.total++
		if recent {
			g.offline++
			g.asns[n.ASN] = true
			if g.since.IsZero() || n.StatusChangedAt.Before(g.since) {
				g.since = n.StatusChangedAt
			}
		}
	}
	for _, n := range nodes {
		if !activeNode(n) {
			continue
		}
		recent := n.Status == "offline" && now.Sub(n.StatusChangedAt) <= cfg.DropoutWindow && !n.StatusChangedAt.After(now)
		if n.Status == "offline" && !recent {
			continue
		}
		if n.ASN != 0 {
			add(anomaly.ScopeASN, fmt.Sprint(n.ASN), n, recent)
		}
		if n.Country != "" {
			add(anomaly.ScopeCountry, n.Country, n, recent)
		}
	}
	var out []DropoutGroup
	for k, g := range groups {
		if g.offline < cfg.DropoutMinNodes || float64(g.offline)/float64(g.total) < cfg.DropoutMinShare {
			continue
		}
		scopeType, id := anomaly.ScopeCountry, k[len(anomaly.ScopeCountry)+1:]
		if k[:len(anomaly.ScopeASN)+1] == anomaly.ScopeASN+"|" {
			scopeType, id = anomaly.ScopeASN, k[len(anomaly.ScopeASN)+1:]
		}
		if scopeType == anomaly.ScopeCountry && len(g.asns) == 1 {
			continue
		}
		out = append(out, DropoutGroup{ScopeType: scopeType, ScopeID: id, Offline: g.offline, Total: g.total, Since: g.since})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ScopeType+out[i].ScopeID < out[j].ScopeType+out[j].ScopeID })
	return out
}

// PathPair is one node, target and IP version with traceroutes in the window.
type PathPair struct {
	TargetID  uuid.UUID
	NodeID    uuid.UUID
	IPVersion uint8
	ASN       uint32
	Country   string
	Current   []string // AS path hashes seen in the window
	Known     []string // AS path hashes seen in the baseline period
}

// Changed reports whether the pair shows a path that was not seen in the
// baseline period. Flapping between known paths (ECMP) is not a change, and a
// pair without baseline cannot be judged.
func (p PathPair) Changed() bool {
	if len(p.Known) == 0 {
		return false
	}
	known := make(map[string]bool, len(p.Known))
	for _, h := range p.Known {
		known[h] = true
	}
	for _, h := range p.Current {
		if !known[h] {
			return true
		}
	}
	return false
}

// PathBurst is a target or observer ASN with many changed paths at once.
type PathBurst struct {
	ScopeType string
	ScopeID   string
	Observed  int // pairs with a baseline and a traceroute in the window
	Changed   int
	ASNs      []uint32 // node ASNs of the changed pairs
	Countries []string
	Nodes     int
}

// EvaluatePathChanges finds bursts of path changes per target and per
// observer ASN. A target burst needs changed pairs from at least two ASNs.
func EvaluatePathChanges(pairs []PathPair, cfg Config) []PathBurst {
	type acc struct {
		observed, changed int
		asns              map[uint32]bool
		countries         map[string]bool
		nodes             map[uuid.UUID]bool
		targets           map[uuid.UUID]bool
	}
	groups := map[string]*acc{}
	get := func(k string) *acc {
		g := groups[k]
		if g == nil {
			g = &acc{asns: map[uint32]bool{}, countries: map[string]bool{}, nodes: map[uuid.UUID]bool{}, targets: map[uuid.UUID]bool{}}
			groups[k] = g
		}
		return g
	}
	for _, p := range pairs {
		if len(p.Known) == 0 || len(p.Current) == 0 {
			continue
		}
		changed := p.Changed()
		for _, k := range []string{anomaly.ScopeTarget + "|" + p.TargetID.String(), anomaly.ScopeASN + "|" + fmt.Sprint(p.ASN)} {
			g := get(k)
			g.observed++
			if changed {
				g.changed++
				g.asns[p.ASN] = true
				g.countries[p.Country] = true
				g.nodes[p.NodeID] = true
				g.targets[p.TargetID] = true
			}
		}
	}
	var out []PathBurst
	for k, g := range groups {
		if g.changed < cfg.PathChangeMinPairs || float64(g.changed)/float64(g.observed) < cfg.PathChangeMinShare {
			continue
		}
		b := PathBurst{Observed: g.observed, Changed: g.changed, Nodes: len(g.nodes)}
		if k[:len(anomaly.ScopeTarget)+1] == anomaly.ScopeTarget+"|" {
			b.ScopeType, b.ScopeID = anomaly.ScopeTarget, k[len(anomaly.ScopeTarget)+1:]
			if len(g.asns) < 2 {
				continue
			}
		} else {
			b.ScopeType, b.ScopeID = anomaly.ScopeASN, k[len(anomaly.ScopeASN)+1:]
			if len(g.targets) < 2 || b.ScopeID == "0" {
				continue
			}
		}
		for a := range g.asns {
			b.ASNs = append(b.ASNs, a)
		}
		sort.Slice(b.ASNs, func(i, j int) bool { return b.ASNs[i] < b.ASNs[j] })
		for c := range g.countries {
			b.Countries = append(b.Countries, c)
		}
		sort.Strings(b.Countries)
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ScopeType+out[i].ScopeID < out[j].ScopeType+out[j].ScopeID })
	return out
}

// RoutingEvent is one row of routing_notable.
type RoutingEvent struct {
	At                time.Time
	Kind              string
	Prefix            string
	OriginASN         uint32
	PreviousOriginASN uint32
	RPKI              string
	PeersSeen         int
	Severity          string
	Summary           string
}

// Monitored is what the platform watches: the networks of its targets and
// nodes and the prefixes on the routing watchlist.
type Monitored struct {
	TargetASNs map[uint32][]uuid.UUID // ASN to the targets hosted there
	NodeASNs   map[uint32]bool
	Prefixes   []netip.Prefix // routing_watchlist and node prefixes
}

// RoutingMatch is a notable routing event that touches something monitored.
type RoutingMatch struct {
	Kind    string // anomaly kind
	Prefix  string
	Latest  RoutingEvent
	Events  int
	Targets []string
	ASNs    []uint32
}

// RoutingKind maps routing_notable.kind to an anomaly kind.
func RoutingKind(kind string) string {
	switch kind {
	case "origin_change":
		return anomaly.KindBGPOriginChange
	case "mass_withdrawal":
		return anomaly.KindBGPMassWithdrawal
	case "leak_suspected":
		return anomaly.KindBGPLeakSuspected
	case "rpki_invalid":
		return anomaly.KindRPKIInvalid
	}
	return anomaly.KindBGPEvent
}

// MatchRoutingEvents keeps the events whose prefix overlaps a monitored
// prefix or whose origin (current or previous) is a monitored ASN, and folds
// them by prefix and kind.
func MatchRoutingEvents(events []RoutingEvent, m Monitored) []RoutingMatch {
	out := map[string]*RoutingMatch{}
	for _, ev := range events {
		targets := map[string]bool{}
		asns := map[uint32]bool{}
		for _, asn := range []uint32{ev.OriginASN, ev.PreviousOriginASN} {
			if asn == 0 {
				continue
			}
			for _, t := range m.TargetASNs[asn] {
				targets[t.String()] = true
				asns[asn] = true
			}
			if m.NodeASNs[asn] {
				asns[asn] = true
			}
		}
		overlap := false
		if pfx, err := netip.ParsePrefix(ev.Prefix); err == nil {
			for _, w := range m.Prefixes {
				if w.Overlaps(pfx) {
					overlap = true
					break
				}
			}
		}
		if len(asns) == 0 && !overlap {
			continue
		}
		k := ev.Kind + "|" + ev.Prefix
		rm := out[k]
		if rm == nil {
			rm = &RoutingMatch{Kind: RoutingKind(ev.Kind), Prefix: ev.Prefix, Latest: ev}
			out[k] = rm
		}
		rm.Events++
		if ev.At.After(rm.Latest.At) {
			rm.Latest = ev
		}
		for t := range targets {
			if !contains(rm.Targets, t) {
				rm.Targets = append(rm.Targets, t)
			}
		}
		for a := range asns {
			found := false
			for _, x := range rm.ASNs {
				found = found || x == a
			}
			if !found {
				rm.ASNs = append(rm.ASNs, a)
			}
		}
	}
	var list []RoutingMatch
	for _, rm := range out {
		sort.Strings(rm.Targets)
		sort.Slice(rm.ASNs, func(i, j int) bool { return rm.ASNs[i] < rm.ASNs[j] })
		list = append(list, *rm)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Kind+list[i].Prefix < list[j].Kind+list[j].Prefix })
	return list
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
