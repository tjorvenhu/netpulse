package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Sybil indicator IDs and weights (docs/trust.md, "Indicators").
const (
	IndicatorSharedPrefix = "I1"
	IndicatorASNBurst     = "I2"
	IndicatorSyncEnroll   = "I3"
	IndicatorFingerprint  = "I4"
	IndicatorCorrelated   = "I5"
)

var indicatorWeight = map[string]float64{
	IndicatorSharedPrefix: 1, IndicatorASNBurst: 1, IndicatorSyncEnroll: 1, IndicatorFingerprint: 0.5,
	IndicatorCorrelated: 1.5,
}

// maxEvidencePairs bounds the I5 pairs kept as evidence of one group.
const maxEvidencePairs = 50

// SybilNode is what the indicators know about one node.
type SybilNode struct {
	ID           uuid.UUID
	ASN          int64
	Prefix24     string // IPv4 /24 of the last address, "" when none
	Prefix48     string // IPv6 /48 of the last address, "" when none
	RegisteredAt time.Time
	Fingerprint  string
	Level        string
}

// SybilResult is the verdict for one node.
type SybilResult struct {
	Flag           string          `json:"flag"`
	Score          float64         `json:"score"`
	Indicators     []string        `json:"indicators"`
	Members        []uuid.UUID     `json:"members"`
	TrustedMembers int             `json:"trusted_members"`
	Evidence       []SybilEvidence `json:"evidence,omitempty"`
}

// SybilEvidence is why one indicator fired in a group: which members it
// covers and what they share. Only the operations center reads it.
type SybilEvidence struct {
	Indicator string      `json:"indicator"`
	Members   []uuid.UUID `json:"members"`
	// Prefix is the shared /24 or /48 (I1).
	Prefix string `json:"prefix,omitempty"`
	// ASN is the network of a burst or of synchronized enrollments (I2, I3).
	ASN int64 `json:"asn,omitempty"`
	// Fingerprint is the shared capability fingerprint (I3 across networks, I4).
	Fingerprint string `json:"fingerprint,omitempty"`
	// From and To bound the registrations of the members (I2, I3).
	From *time.Time `json:"from,omitempty"`
	To   *time.Time `json:"to,omitempty"`
	// Pairs are the correlated pairs (I5), at most 50.
	Pairs []CorrelatedPair `json:"pairs,omitempty"`
}

// Fingerprint is the capability fingerprint of a node: SHA-256 of the fields
// that a fleet built from one image shares.
// A node that reported nothing has no fingerprint: an empty description
// would make all such nodes look alike.
func Fingerprint(os, osFamily, osVersion, arch, runtime string, cpuCores, memoryMB int, types []string, agentVersion string) string {
	if os == "" && arch == "" && runtime == "" && len(types) == 0 && agentVersion == "" {
		return ""
	}
	t := append([]string(nil), types...)
	sort.Strings(t)
	mem := int(math.Round(float64(memoryMB)/256)) * 256
	s := strings.Join([]string{os, osFamily, osVersion, arch, runtime, fmt.Sprint(cpuCores), fmt.Sprint(mem), strings.Join(t, ","), agentVersion}, "\x1f")
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type sybilGroup struct {
	indicator string
	members   []int
	// key identifies what the members share, so that the evidence of
	// overlapping windows of one indicator is merged.
	key   string
	ev    SybilEvidence
	pairs []CorrelatedPair
}

// EvaluateSybil computes the indicators I1 to I4 over all nodes in service,
// takes the I5 pairs from Correlate, and returns the verdict of every node
// that is part of a group. Groups that share a node are joined; the weights
// of the distinct indicators that fired in a joined group are added.
func EvaluateSybil(nodes []SybilNode, correlated []CorrelatedPair, now time.Time, cfg Config) map[uuid.UUID]SybilResult {
	var groups []sybilGroup

	// I1: shared /24 or /48.
	byPrefix := map[string][]int{}
	for i, n := range nodes {
		if n.Prefix24 != "" {
			byPrefix["4 "+n.Prefix24] = append(byPrefix["4 "+n.Prefix24], i)
		}
		if n.Prefix48 != "" {
			byPrefix["6 "+n.Prefix48] = append(byPrefix["6 "+n.Prefix48], i)
		}
	}
	for k, m := range byPrefix {
		if len(m) >= cfg.SharedPrefixMinNodes {
			prefix := k[2:]
			groups = append(groups, sybilGroup{indicator: IndicatorSharedPrefix, members: m, key: k, ev: SybilEvidence{Prefix: prefix}})
		}
	}

	// Enrollment indicators look back sybil_memory_days, so a flag stays
	// until no indicator has fired for that long.
	memory := now.Add(-time.Duration(cfg.SybilMemoryDays) * 24 * time.Hour)
	byASN := map[int64][]int{}
	byPrint := map[string][]int{}
	for i, n := range nodes {
		if n.ASN != 0 {
			byASN[n.ASN] = append(byASN[n.ASN], i)
		}
		if n.Fingerprint != "" {
			byPrint[n.Fingerprint] = append(byPrint[n.Fingerprint], i)
		}
	}
	sortByRegistration := func(idx []int) {
		sort.Slice(idx, func(a, b int) bool { return nodes[idx[a]].RegisteredAt.Before(nodes[idx[b]].RegisteredAt) })
	}
	// window returns the members registered in (end-span, end], and how
	// many were registered at or before end-span.
	window := func(idx []int, end time.Time, span time.Duration, closedStart bool) (in []int, before int) {
		start := end.Add(-span)
		for _, j := range idx {
			at := nodes[j].RegisteredAt
			switch {
			case at.After(end):
			case at.After(start) || closedStart && at.Equal(start):
				in = append(in, j)
			default:
				before++
			}
		}
		return in, before
	}
	span := func(in []int) (from, to *time.Time) {
		a, b := nodes[in[0]].RegisteredAt, nodes[in[0]].RegisteredAt
		for _, j := range in[1:] {
			if at := nodes[j].RegisteredAt; at.Before(a) {
				a = at
			} else if at.After(b) {
				b = at
			}
		}
		return &a, &b
	}
	for asn, idx := range byASN {
		sortByRegistration(idx)
		for _, i := range idx {
			end := nodes[i].RegisteredAt
			if end.Before(memory) {
				continue
			}
			// I2: burst within 24 hours above the larger of burst_min_nodes
			// and burst_share of the nodes already in the ASN.
			in, before := window(idx, end, 24*time.Hour, false)
			if float64(len(in)) > math.Max(float64(cfg.BurstMinNodes), cfg.BurstShare*float64(before)) {
				from, to := span(in)
				groups = append(groups, sybilGroup{indicator: IndicatorASNBurst, members: in, key: fmt.Sprint(asn),
					ev: SybilEvidence{ASN: asn, From: from, To: to}})
			}
			// I3: synchronized enrollment within one ASN.
			if in, _ := window(idx, end, cfg.SyncWindow, true); len(in) >= cfg.SyncASNMinNodes {
				from, to := span(in)
				groups = append(groups, sybilGroup{indicator: IndicatorSyncEnroll, members: in, key: fmt.Sprint("asn ", asn),
					ev: SybilEvidence{ASN: asn, From: from, To: to}})
			}
		}
	}
	for fp, idx := range byPrint {
		sortByRegistration(idx)
		for _, i := range idx {
			end := nodes[i].RegisteredAt
			if end.Before(memory) {
				continue
			}
			if in, _ := window(idx, end, cfg.SyncWindow, true); len(in) >= cfg.SyncAnyMinNodes {
				from, to := span(in)
				groups = append(groups, sybilGroup{indicator: IndicatorSyncEnroll, members: in, key: "print " + fp,
					ev: SybilEvidence{Fingerprint: fp, From: from, To: to}})
			}
		}
	}

	// I5: correlated pairs, joined into groups.
	if len(correlated) > 0 {
		index := make(map[uuid.UUID]int, len(nodes))
		for i, n := range nodes {
			index[n.ID] = i
		}
		for _, p := range correlated {
			a, okA := index[p.A]
			b, okB := index[p.B]
			if okA && okB && a != b {
				groups = append(groups, sybilGroup{indicator: IndicatorCorrelated, members: []int{a, b}, pairs: []CorrelatedPair{p}})
			}
		}
	}

	// I4: a group formed by another indicator whose members all share one
	// fingerprint. Never fires alone.
	for _, g := range append([]sybilGroup(nil), groups...) {
		fp := nodes[g.members[0]].Fingerprint
		same := fp != ""
		for _, j := range g.members[1:] {
			if nodes[j].Fingerprint != fp {
				same = false
				break
			}
		}
		if same {
			groups = append(groups, sybilGroup{indicator: IndicatorFingerprint, members: g.members, key: fp, ev: SybilEvidence{Fingerprint: fp}})
		}
	}

	// Join groups that share a node.
	parent := make([]int, len(nodes))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	inGroup := map[int]bool{}
	for _, g := range groups {
		for _, j := range g.members {
			inGroup[j] = true
			if a, b := find(g.members[0]), find(j); a != b {
				parent[b] = a
			}
		}
	}
	fired := map[int]map[string]bool{}
	evidence := map[int]map[string]*evidenceAcc{}
	for _, g := range groups {
		root := find(g.members[0])
		if fired[root] == nil {
			fired[root] = map[string]bool{}
			evidence[root] = map[string]*evidenceAcc{}
		}
		fired[root][g.indicator] = true
		k := g.indicator + "|" + g.key
		acc := evidence[root][k]
		if acc == nil {
			acc = &evidenceAcc{ev: g.ev, members: map[int]bool{}}
			acc.ev.Indicator = g.indicator
			evidence[root][k] = acc
		}
		acc.add(g)
	}
	members := map[int][]int{}
	for j := range inGroup {
		members[find(j)] = append(members[find(j)], j)
	}

	out := map[uuid.UUID]SybilResult{}
	for root, m := range members {
		var score float64
		var ind []string
		for k := range fired[root] {
			score += indicatorWeight[k]
			ind = append(ind, k)
		}
		sort.Strings(ind)
		sort.Slice(m, func(a, b int) bool { return nodes[m[a]].ID.String() < nodes[m[b]].ID.String() })
		res := SybilResult{Score: score, Indicators: ind, Evidence: collectEvidence(evidence[root], nodes)}
		switch {
		case score >= cfg.SybilHard:
			res.Flag = SybilHard
		case score >= cfg.SybilSoft:
			res.Flag = SybilSoft
		}
		for _, j := range m {
			res.Members = append(res.Members, nodes[j].ID)
			if nodes[j].Level == LevelTrusted {
				res.TrustedMembers++
			}
		}
		for _, j := range m {
			out[nodes[j].ID] = res
		}
	}
	return out
}

// evidenceAcc merges the evidence of the groups of one indicator and key:
// every window of a burst is a group of its own.
type evidenceAcc struct {
	ev      SybilEvidence
	members map[int]bool
	pairs   []CorrelatedPair
}

func (a *evidenceAcc) add(g sybilGroup) {
	for _, j := range g.members {
		a.members[j] = true
	}
	if g.ev.From != nil && (a.ev.From == nil || g.ev.From.Before(*a.ev.From)) {
		a.ev.From = g.ev.From
	}
	if g.ev.To != nil && (a.ev.To == nil || g.ev.To.After(*a.ev.To)) {
		a.ev.To = g.ev.To
	}
	a.pairs = append(a.pairs, g.pairs...)
}

func collectEvidence(accs map[string]*evidenceAcc, nodes []SybilNode) []SybilEvidence {
	out := make([]SybilEvidence, 0, len(accs))
	for _, a := range accs {
		ev := a.ev
		for j := range a.members {
			ev.Members = append(ev.Members, nodes[j].ID)
		}
		sort.Slice(ev.Members, func(x, y int) bool { return ev.Members[x].String() < ev.Members[y].String() })
		if len(a.pairs) > 0 {
			ev.Pairs = append([]CorrelatedPair(nil), a.pairs...)
			sort.Slice(ev.Pairs, func(x, y int) bool {
				if ev.Pairs[x].A != ev.Pairs[y].A {
					return ev.Pairs[x].A.String() < ev.Pairs[y].A.String()
				}
				return ev.Pairs[x].B.String() < ev.Pairs[y].B.String()
			})
			if len(ev.Pairs) > maxEvidencePairs {
				ev.Pairs = ev.Pairs[:maxEvidencePairs]
			}
		}
		out = append(out, ev)
	}
	sort.Slice(out, func(x, y int) bool {
		if out[x].Indicator != out[y].Indicator {
			return out[x].Indicator < out[y].Indicator
		}
		return evidenceKey(out[x]) < evidenceKey(out[y])
	})
	return out
}

func evidenceKey(e SybilEvidence) string {
	return fmt.Sprintf("%s|%d|%s|%v", e.Prefix, e.ASN, e.Fingerprint, e.Members)
}
