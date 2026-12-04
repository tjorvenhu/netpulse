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
)

var indicatorWeight = map[string]float64{
	IndicatorSharedPrefix: 1, IndicatorASNBurst: 1, IndicatorSyncEnroll: 1, IndicatorFingerprint: 0.5,
}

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
	Flag           string      `json:"flag"`
	Score          float64     `json:"score"`
	Indicators     []string    `json:"indicators"`
	Members        []uuid.UUID `json:"members"`
	TrustedMembers int         `json:"trusted_members"`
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
}

// EvaluateSybil computes the indicators I1 to I4 over all nodes in service
// and returns the verdict of every node that is part of a group. Groups that
// share a node are joined; the weights of the distinct indicators that fired
// in a joined group are added.
func EvaluateSybil(nodes []SybilNode, now time.Time, cfg Config) map[uuid.UUID]SybilResult {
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
	for _, m := range byPrefix {
		if len(m) >= cfg.SharedPrefixMinNodes {
			groups = append(groups, sybilGroup{IndicatorSharedPrefix, m})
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
	for _, idx := range byASN {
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
				groups = append(groups, sybilGroup{IndicatorASNBurst, in})
			}
			// I3: synchronized enrollment within one ASN.
			if in, _ := window(idx, end, cfg.SyncWindow, true); len(in) >= cfg.SyncASNMinNodes {
				groups = append(groups, sybilGroup{IndicatorSyncEnroll, in})
			}
		}
	}
	for _, idx := range byPrint {
		sortByRegistration(idx)
		for _, i := range idx {
			end := nodes[i].RegisteredAt
			if end.Before(memory) {
				continue
			}
			if in, _ := window(idx, end, cfg.SyncWindow, true); len(in) >= cfg.SyncAnyMinNodes {
				groups = append(groups, sybilGroup{IndicatorSyncEnroll, in})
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
			groups = append(groups, sybilGroup{IndicatorFingerprint, g.members})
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
	for _, g := range groups {
		root := find(g.members[0])
		if fired[root] == nil {
			fired[root] = map[string]bool{}
		}
		fired[root][g.indicator] = true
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
		res := SybilResult{Score: score, Indicators: ind}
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
