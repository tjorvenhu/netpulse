package trust

import (
	"math"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Indicator I5 (docs/trust.md): correlated behaviour. Two nodes that go
// offline in the same minutes again and again, or whose agents start within
// seconds of each other again and again, are run by the same hands or sit
// on the same power and line. Pairs are joined into groups by EvaluateSybil.

// Span is a time range [From, To).
type Span struct {
	From, To time.Time
}

// AgentStart is one observed start of a node's agent.
type AgentStart struct {
	At time.Time
	// AfterUpdate marks a start with a new agent version. A release
	// restarts the agents of many operators within seconds; such starts
	// say nothing about who runs a node.
	AfterUpdate bool
}

// CorrelationInput is what I5 knows about the nodes in service over the
// correlation period [From, To).
type CorrelationInput struct {
	From, To time.Time
	// Registered is the registration time of every node in service. It is
	// the denominator of the platform share.
	Registered map[uuid.UUID]time.Time
	// Offline holds the periods without heartbeat per node.
	Offline map[uuid.UUID][]Span
	// Starts holds the agent starts per node.
	Starts map[uuid.UUID][]AgentStart
}

// CorrelatedPair is a pair of nodes I5 fired for, with the evidence.
type CorrelatedPair struct {
	A uuid.UUID `json:"a"`
	B uuid.UUID `json:"b"`
	// OfflineJaccard is the Jaccard similarity of the offline minutes, 0
	// when the pair fired on start times only.
	OfflineJaccard float64 `json:"offline_jaccard"`
	// OfflinePeriods counts the separate periods in which both were offline.
	OfflinePeriods int `json:"offline_periods"`
	// StartOccasions counts the starts of A within the sync tolerance of a
	// start of B.
	StartOccasions int `json:"start_occasions"`
}

// minuteRun is a run of minutes [from, to) counted from the start of the
// correlation period.
type minuteRun struct{ from, to int }

func runsLen(rs []minuteRun) int {
	n := 0
	for _, r := range rs {
		n += r.to - r.from
	}
	return n
}

// toRuns turns periods into sorted, merged minute runs inside [0, total).
// A minute counts when the period covers it completely.
func toRuns(spans []Span, from time.Time, total int) []minuteRun {
	var rs []minuteRun
	for _, s := range spans {
		a := int(math.Ceil(s.From.Sub(from).Minutes()))
		b := int(math.Floor(s.To.Sub(from).Minutes()))
		a, b = max(a, 0), min(b, total)
		if b > a {
			rs = append(rs, minuteRun{a, b})
		}
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].from < rs[j].from })
	var out []minuteRun
	for _, r := range rs {
		if n := len(out); n > 0 && r.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, r.to)
			continue
		}
		out = append(out, r)
	}
	return out
}

// without removes the minutes marked in drop from the runs. A run that
// drop cuts in two becomes two periods.
func without(rs []minuteRun, drop []bool) []minuteRun {
	var out []minuteRun
	for _, r := range rs {
		start := -1
		for m := r.from; m < r.to; m++ {
			if drop[m] {
				if start >= 0 {
					out = append(out, minuteRun{start, m})
					start = -1
				}
				continue
			}
			if start < 0 {
				start = m
			}
		}
		if start >= 0 {
			out = append(out, minuteRun{start, r.to})
		}
	}
	return out
}

// overlap returns the minutes two run lists share and in how many
// separate runs.
func overlap(a, b []minuteRun) (minutes, runs int) {
	i, j, last := 0, 0, -2
	for i < len(a) && j < len(b) {
		from, to := max(a[i].from, b[j].from), min(a[i].to, b[j].to)
		if to > from {
			minutes += to - from
			if from != last {
				runs++
			}
			last = to
		}
		if a[i].to < b[j].to {
			i++
		} else {
			j++
		}
	}
	return minutes, runs
}

// Correlate evaluates I5 and returns the pairs it fires for, ordered by
// their node IDs.
//
// Offline minutes: minutes in which more than correlated_platform_share of
// the nodes registered at that time had no heartbeat are a platform gap (the
// controller or its database was unreachable) and are left out. Of the
// rest, a pair fires when the Jaccard similarity of the two nodes' offline
// minutes is at least offline_jaccard and the minutes both were offline
// form at least offline_min_periods separate periods.
//
// Start times: a pair fires when at least start_sync_min_occasions starts
// of one node fall within start_sync_sec of a start of the other. Starts
// after a version change are left out.
func Correlate(in CorrelationInput, cfg Config) []CorrelatedPair {
	pairs := map[[2]uuid.UUID]*CorrelatedPair{}
	get := func(a, b uuid.UUID) *CorrelatedPair {
		if b.String() < a.String() {
			a, b = b, a
		}
		k := [2]uuid.UUID{a, b}
		p := pairs[k]
		if p == nil {
			p = &CorrelatedPair{A: a, B: b}
			pairs[k] = p
		}
		return p
	}

	correlateOffline(in, cfg, get)
	correlateStarts(in, cfg, get)

	out := make([]CorrelatedPair, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].A != out[j].A {
			return out[i].A.String() < out[j].A.String()
		}
		return out[i].B.String() < out[j].B.String()
	})
	return out
}

func correlateOffline(in CorrelationInput, cfg Config, get func(a, b uuid.UUID) *CorrelatedPair) {
	total := int(in.To.Sub(in.From) / time.Minute)
	if total <= 0 || cfg.OfflineJaccard <= 0 || len(in.Offline) < 2 {
		return
	}

	// Platform gaps: per minute, offline nodes against registered nodes.
	offline := make([]int, total+1)
	registered := make([]int, total+1)
	runs := map[uuid.UUID][]minuteRun{}
	for id, reg := range in.Registered {
		m := 0
		if reg.After(in.From) {
			m = int(math.Ceil(reg.Sub(in.From).Minutes()))
		}
		if m < total {
			registered[m]++
		}
		rs := toRuns(in.Offline[id], in.From, total)
		for _, r := range rs {
			offline[r.from]++
			offline[r.to]--
		}
		if len(rs) > 0 {
			runs[id] = rs
		}
	}
	drop := make([]bool, total)
	off, reg := 0, 0
	for m := 0; m < total; m++ {
		off += offline[m]
		reg += registered[m]
		drop[m] = reg > 0 && float64(off) > cfg.CorrelatedPlatformShare*float64(reg)
	}

	type cand struct {
		id   uuid.UUID
		runs []minuteRun
		n    int
	}
	var cands []cand
	for id, rs := range runs {
		rs = without(rs, drop)
		if len(rs) >= cfg.OfflineMinPeriods {
			cands = append(cands, cand{id, rs, runsLen(rs)})
		}
	}
	// The Jaccard similarity of two sets is at most the ratio of their
	// sizes, so only nodes of similar offline time need a comparison.
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].n != cands[j].n {
			return cands[i].n < cands[j].n
		}
		return cands[i].id.String() < cands[j].id.String()
	})
	for i := range cands {
		for j := i + 1; j < len(cands); j++ {
			if float64(cands[i].n) < cfg.OfflineJaccard*float64(cands[j].n) {
				break
			}
			shared, periods := overlap(cands[i].runs, cands[j].runs)
			if periods < cfg.OfflineMinPeriods {
				continue
			}
			jac := float64(shared) / float64(cands[i].n+cands[j].n-shared)
			if jac >= cfg.OfflineJaccard {
				p := get(cands[i].id, cands[j].id)
				p.OfflineJaccard, p.OfflinePeriods = math.Round(jac*1000)/1000, periods
			}
		}
	}
}

func correlateStarts(in CorrelationInput, cfg Config, get func(a, b uuid.UUID) *CorrelatedPair) {
	if cfg.StartSyncMinOccasions <= 0 {
		return
	}
	type start struct {
		at time.Time
		id uuid.UUID
	}
	var all []start
	for id, list := range in.Starts {
		if _, ok := in.Registered[id]; !ok {
			continue
		}
		for _, s := range list {
			if !s.AfterUpdate && !s.At.Before(in.From) && s.At.Before(in.To) {
				all = append(all, start{s.At, id})
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })

	// Every start of a node counts once per partner, however many starts of
	// the partner are near it.
	occasions := map[[2]uuid.UUID]int{}
	for i, s := range all {
		seen := map[uuid.UUID]bool{}
		for j := i - 1; j >= 0 && s.at.Sub(all[j].at) <= cfg.StartSyncTolerance; j-- {
			seen[all[j].id] = true
		}
		for j := i + 1; j < len(all) && all[j].at.Sub(s.at) <= cfg.StartSyncTolerance; j++ {
			seen[all[j].id] = true
		}
		delete(seen, s.id)
		for other := range seen {
			occasions[[2]uuid.UUID{s.id, other}]++
		}
	}
	for k, n := range occasions {
		if k[0].String() > k[1].String() {
			continue
		}
		// Both directions must reach the count: three starts of A near one
		// start of B are one occasion, not three.
		if m := min(n, occasions[[2]uuid.UUID{k[1], k[0]}]); m >= cfg.StartSyncMinOccasions {
			get(k[0], k[1]).StartOccasions = m
		}
	}
}
