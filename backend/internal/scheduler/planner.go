package scheduler

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Weights of the selection score. They sum to 1 so that a score reads as
// "share of the ideal observer". The penalties are subtracted on top.
const (
	weightGeo         = 0.30 // proximity (regional targets) or spread (global targets)
	weightDiversity   = 0.25 // new ASN, new country, new network type
	weightReliability = 0.15
	weightHeadroom    = 0.10
	weightStability   = 0.10
	weightIPv6        = 0.05
	weightPriority    = 0.05

	divShareASN     = 0.5
	divShareCountry = 0.3
	divShareType    = 0.2

	// A second observer in the same ASN or subnet is not an independent
	// perspective. It is only taken when nothing else is left.
	penaltySameASN    = 0.40
	penaltySameSubnet = 0.20
	penaltyStretch    = 0.02 // per doubling of the interval on a tight node

	// Soft distance limits per target scope, used when the plan sets none.
	softKmLocal       = 500.0
	softKmRegional    = 2500.0
	softKmContinental = 6000.0

	latencyFullMs = 150.0 // latency at which the topological signal reaches 0
	latencyShare  = 0.3   // share of the proximity term taken by measured latency

	refreshScoreDelta = 0.05 // score change that rewrites an otherwise unchanged row
	spatialCellDeg    = 5.0

	// A target that wants a global spread could be observed by every eligible
	// node. Above sampleMinEligible nodes the planner examines a fixed sample
	// per continent instead of all of them. The sample of a (plan, target)
	// pair is drawn by hash, so it is the same on every run and a node joins
	// or leaves it only when the size of its continent changes a lot.
	sampleMinEligible  = 4096
	samplePerContinent = 384
	sampleSalt         = 0x51ed270b0f3a9d17
)

const (
	nBuckets  = 5
	dimAssign = 0
	dimRPM    = 1
	dimBytes  = 2
	budgetEps = 1e-9
)

var bucketIndex = map[string]int{
	BucketRegional: 0, BucketGlobalReference: 1, BucketSupraRegional: 2, BucketDiagnostic: 3, BucketNodeToNode: 4,
}

var dimNames = [3]string{"assignments", "requests", "bytes"}

type nodeInfo struct {
	n      *Node
	avail  availability
	availV verdict

	asn, country, cont, ntype, subnet int32 // dense ids, 0 = unknown
	rel                               float64
	hash                              uint64
	latR, lonR, cosLat                float64
	catDenied                         uint64 // bit per category id
	fam4, fam6, famAny, hasV6         bool
	minInterval                       int

	limit     [nBuckets][3]float64
	total     [3]float64
	used      [nBuckets][3]float64
	usedTotal [3]float64
	exhausted [3]bool
	byBucket  [nBuckets]int
	// throughput counts the throughput assignments of the node.
	throughput int
}

type targetInfo struct {
	t                  *Target
	hash               uint64
	cat                int32
	latR, lonR, cosLat float64
	wantsV6            bool
	incident           bool

	rpmLimit  float64
	rpmUsed   float64
	requested float64
	nodes     []int32 // distinct observers over all plans
}

type planInfo struct {
	p       *MeasurementPlan
	bucket  int
	baseRaw json.RawMessage // canonical plan params
	baseErr error
	planOK  []bool // per node: selector, trust, operator type rules
	refOK   []bool // the same for a reference target, which pending and quarantined nodes measure too
	// elig holds per capability variant the active nodes that may run the
	// plan; the key of reference targets has refKey appended.
	elig     map[string][]int32
	sample   map[string][]uint64
	ipv4     bool
	ipv6     bool
	shortASN int
}

type chosen struct {
	node int32
	out  int32 // index into planner.assignments
}

type pairInfo struct {
	plan, target int32
	params       json.RawMessage
	variant      string
	port         int
	baseInterval int
	interval     int // after the target-level stretch decision
	cost         Cost
	spread       bool
	softKm       float64
	hardKm       float64 // 0: no hard limit
	timeout      int
	priority     int
	hash         uint64

	existing []int32 // active nodes that hold this pair today
	chosen   []chosen
	// shortBy is how many observers are still missing after pass 1 for lack
	// of candidates (not for lack of target budget).
	shortBy int
}

type cand struct {
	node      int32
	base      float64 // static part of the score, including proximity
	prox      float64
	distKm    float64 // -1 unknown
	latencyMs float64 // -1 unknown
	headroom  float64
	stretch   int
	interval  int // interval that fits the node budget
	tie       uint64
	existing  bool
	observing bool
	taken     bool
}

type planner struct {
	in  *Input
	set Settings

	nodes   []nodeInfo
	targets []targetInfo
	plans   []planInfo
	pairs   []pairInfo

	nodeIdx   map[string]int32
	targetIdx map[string]int32
	planIdx   map[string]int32
	pairIdx   map[[2]int32]int32

	catIDs    map[string]int32
	capOK     map[string][]bool // capability variant -> per node
	active    []int32           // nodes that may get new assignments
	nodeHash  []uint64          // compact copies for the sampling scan
	nodeCont  []int32
	cells     map[[2]int16][]int32
	unlocated []int32

	// Scratch, reset by epoch.
	epoch        int32
	nodeStamp    []int32 // node is an observer of the current target
	existStamp   []int32 // node holds the current pair today
	chosenStamp  []int32 // node is already chosen for the current pair
	asnStamp     []int32
	asnCnt       []int32
	asnBest      []int32
	asnSecond    []int32
	redStamp     []int32 // ASN table of reduce, with its own epoch
	redEpoch     int32
	subnetStamp  []int32
	countryStamp []int32
	countryCnt   []int32
	contStamp    []int32
	contCnt      []int32
	typeStamp    []int32
	typeCnt      []int32
	cands        []cand
	pool         []cand
	groups       [][]cand

	assignments []Assignment
	rateLimited []RateLimitEvent
	warnings    []string
	stats       Stats

	trace *trace
}

// Plan computes the desired assignment set. It is pure and deterministic: the
// same Input gives the same Output on every call and on every machine. Ties
// are broken by a hash of the IDs involved.
func Plan(in Input) Output {
	p := newPlanner(&in, nil)
	return p.run()
}

func hashString(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

func mix(a, b uint64) uint64 {
	x := a ^ (b + 0x9e3779b97f4a7c15 + (a << 6) + (a >> 2))
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	return x
}

type interner struct {
	ids   map[string]int32
	names []string
}

func newInterner() *interner { return &interner{ids: map[string]int32{}, names: []string{""}} }

func (i *interner) id(s string) int32 {
	if s == "" {
		return 0
	}
	if id, ok := i.ids[s]; ok {
		return id
	}
	id := int32(len(i.names))
	i.ids[s] = id
	i.names = append(i.names, s)
	return id
}

func quantize(v, step float64) float64 { return math.Round(v/step) * step }

// reliability folds trust score, recent error rate and uptime into 0..1. The
// result is quantized so that small movements of the inputs between two runs
// do not reorder candidates and cause churn.
func reliability(n *Node) float64 {
	trust := math.Max(0, math.Min(100, n.TrustScore)) / 100
	errRate := n.ErrorRate
	if errRate < 0 || errRate > 1 {
		errRate = 0.1
	}
	uptime := n.Uptime
	if uptime < 0 || uptime > 1 {
		uptime = 0.5
	}
	rel := 0.5*trust + 0.3*(1-errRate) + 0.2*uptime
	if n.Health == "measurements_failing" {
		rel *= 0.7
	}
	if n.Status == string(protocol.NodeDegraded) {
		rel *= 0.8
	}
	return quantize(rel, 0.05)
}

func newPlanner(in *Input, tr *trace) *planner {
	p := &planner{in: in, set: in.Settings.normalized(), trace: tr}
	p.stats.ByBucket = map[string]int{}
	p.stats.ByType = map[string]int{}
	return p
}

func (p *planner) warnf(format string, args ...any) {
	p.warnings = append(p.warnings, fmt.Sprintf(format, args...))
}

func (p *planner) run() Output {
	if p.set.EmergencyStop {
		// Emergency stop: plan nothing and leave what exists untouched. The
		// agent API serves empty plans while the flag is set.
		out := Output{Assignments: slices.Clone(p.in.Current), Warnings: []string{"Emergency stop is active: no assignments were made and existing ones were left untouched."}}
		sortAssignments(out.Assignments)
		out.Stats = Stats{NodesTotal: len(p.in.Nodes), Assignments: len(out.Assignments), Unchanged: len(out.Assignments), Skipped: "emergency_stop", ByBucket: map[string]int{}, ByType: map[string]int{}}
		out.RateLimited = []RateLimitEvent{}
		out.Nodes, out.Targets = []NodeUsage{}, []TargetUsage{}
		out.Diff = Diff{Added: []Assignment{}, Removed: []Assignment{}, Changed: []Assignment{}, Refreshed: []Assignment{}, AffectedNodes: []string{}}
		return out
	}
	p.prepareNodes()
	p.prepareTargets()
	p.preparePlans()
	p.preparePairs()
	p.indexCurrent()
	for i := range p.pairs {
		p.planPair(int32(i), 1)
	}
	for i := range p.pairs {
		if p.pairs[i].shortBy > 0 {
			p.planPair(int32(i), 2)
		}
	}
	return p.finish()
}

// ---------------------------------------------------------------------------
// Preparation
// ---------------------------------------------------------------------------

func (p *planner) prepareNodes() {
	in := p.in
	grace := time.Duration(p.set.OfflineGraceSec) * time.Second
	order := make([]int, len(in.Nodes))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return in.Nodes[order[a]].ID < in.Nodes[order[b]].ID })

	asns := map[int64]int32{}
	conts, countries, types, subnets := newInterner(), newInterner(), newInterner(), newInterner()
	p.nodes = make([]nodeInfo, 0, len(in.Nodes))
	p.nodeIdx = make(map[string]int32, len(in.Nodes))
	p.cells = map[[2]int16][]int32{}
	for _, oi := range order {
		n := &in.Nodes[oi]
		if _, dup := p.nodeIdx[n.ID]; dup {
			continue
		}
		idx := int32(len(p.nodes))
		p.nodeIdx[n.ID] = idx
		ni := nodeInfo{n: n, hash: hashString(n.ID), rel: reliability(n)}
		ni.avail, ni.availV = nodeAvailability(n, in.Now, grace)
		if n.ASN > 0 {
			id, ok := asns[n.ASN]
			if !ok {
				id = int32(len(asns) + 1)
				asns[n.ASN] = id
			}
			ni.asn = id
		}
		ni.cont, ni.country, ni.ntype, ni.subnet = conts.id(n.Continent), countries.id(n.Country), types.id(n.NetworkType), subnets.id(n.Subnet)
		ni.fam4, ni.fam6 = n.HasIPv4 && n.Capabilities.IPv4, n.HasIPv6 && n.Capabilities.IPv6
		ni.famAny, ni.hasV6, ni.minInterval = n.HasIPv4 || n.HasIPv6, n.HasIPv6, n.MinIntervalSec
		p.nodeHash, p.nodeCont = append(p.nodeHash, ni.hash), append(p.nodeCont, ni.cont)
		if n.HasLocation && geo.ValidCoordinates(n.Lat, n.Lon) {
			ni.latR, ni.lonR = n.Lat*math.Pi/180, n.Lon*math.Pi/180
			ni.cosLat = math.Cos(ni.latR)
		} else {
			ni.cosLat = -2 // marks "no location"
		}

		shares := p.set.BucketShares
		if len(n.BucketShares) > 0 {
			shares = Settings{BucketShares: n.BucketShares, IntervalSec: 300}.normalized().BucketShares
		}
		budget := [3]float64{float64(n.Budget.MaxAssignments), n.Budget.MaxRequestsPerMin, float64(n.Budget.MaxBytesPerDay)}
		if budget[dimAssign] > protocol.MaxPlanTasks {
			budget[dimAssign] = protocol.MaxPlanTasks
		}
		usable := 1 - shares[BucketDiagnostic]
		for b, name := range Buckets {
			if name == BucketDiagnostic {
				continue
			}
			for d := range budget {
				ni.limit[b][d] = budget[d] * shares[name]
			}
			ni.limit[b][dimAssign] = math.Floor(ni.limit[b][dimAssign] + budgetEps)
		}
		for d := range budget {
			ni.total[d] = budget[d] * usable
		}
		ni.total[dimAssign] = math.Floor(ni.total[dimAssign] + budgetEps)

		p.nodes = append(p.nodes, ni)
		if ni.avail == availActive {
			p.active = append(p.active, idx)
			if ni.cosLat > -2 {
				key := spatialKey(n.Lat, n.Lon)
				p.cells[key] = append(p.cells[key], idx)
			} else {
				p.unlocated = append(p.unlocated, idx)
			}
		}
	}
	n := len(p.nodes)
	p.nodeStamp, p.existStamp, p.chosenStamp = make([]int32, n), make([]int32, n), make([]int32, n)
	na := len(asns) + 1
	p.asnStamp, p.asnCnt, p.asnBest, p.asnSecond, p.redStamp = make([]int32, na), make([]int32, na), make([]int32, na), make([]int32, na), make([]int32, na)
	p.subnetStamp = make([]int32, len(subnets.names))
	p.countryStamp, p.countryCnt = make([]int32, len(countries.names)), make([]int32, len(countries.names))
	p.contStamp, p.contCnt = make([]int32, len(conts.names)), make([]int32, len(conts.names))
	p.typeStamp, p.typeCnt = make([]int32, len(types.names)), make([]int32, len(types.names))
	p.groups = make([][]cand, len(conts.names))
	p.stats.NodesTotal = len(p.nodes)
	p.stats.NodesConsidered = len(p.active)
	p.capOK = map[string][]bool{}
}

func spatialKey(lat, lon float64) [2]int16 {
	return [2]int16{int16(math.Floor((lat + 90) / spatialCellDeg)), int16(math.Floor((lon + 180) / spatialCellDeg))}
}

func (p *planner) prepareTargets() {
	in := p.in
	incident := map[string]bool{}
	for _, inc := range in.Incidents {
		for _, id := range inc.TargetIDs {
			incident[id] = true
		}
	}
	order := make([]int, len(in.Targets))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return in.Targets[order[a]].ID < in.Targets[order[b]].ID })
	p.catIDs = map[string]int32{}
	p.targetIdx = make(map[string]int32, len(in.Targets))
	for _, oi := range order {
		t := &in.Targets[oi]
		if _, dup := p.targetIdx[t.ID]; dup {
			continue
		}
		ti := targetInfo{t: t, hash: hashString(t.ID), incident: incident[t.ID]}
		cat, ok := p.catIDs[t.Category]
		if !ok {
			cat = int32(len(p.catIDs))
			p.catIDs[t.Category] = cat
		}
		ti.cat = cat
		if t.HasLocation && geo.ValidCoordinates(t.Lat, t.Lon) {
			ti.latR, ti.lonR = t.Lat*math.Pi/180, t.Lon*math.Pi/180
			ti.cosLat = math.Cos(ti.latR)
		} else {
			ti.cosLat = -2
		}
		ti.wantsV6 = t.IPVersion == 6 || (t.IPVersion == 0 && slices.Contains(t.Tags, "dual_stack"))
		ti.rpmLimit = float64(t.MaxRequestsPerMin) * (1 - p.set.TargetDiagnosticReserve)
		p.targetIdx[t.ID] = int32(len(p.targets))
		p.targets = append(p.targets, ti)
	}
	// Category rules of operators and policies, once per node and category.
	for i := range p.nodes {
		ni := &p.nodes[i]
		for cat, id := range p.catIDs {
			if id < 64 && !operatorAllowsCategory(ni.n, cat).ok() {
				ni.catDenied |= 1 << uint(id)
			}
		}
	}
}

// capVariant names what a measurement needs from a node beyond the module
// itself, so that capability checks are done once per variant.
func capVariant(t protocol.MeasurementType, raw json.RawMessage) string {
	switch t {
	case protocol.TypeDNS:
		var q protocol.DNSParams
		_ = json.Unmarshal(raw, &q)
		switch q.Transport {
		case "", "udp":
			return "dns:udp"
		case "doq":
			return "dns:doq"
		}
		return "dns:tcp"
	case protocol.TypeHTTP:
		var q protocol.HTTPParams
		_ = json.Unmarshal(raw, &q)
		if q.HTTPVersion == "3" {
			return "http:3"
		}
		return "http"
	case protocol.TypeTraceroute:
		var q protocol.TracerouteParams
		_ = json.Unmarshal(raw, &q)
		if q.Method == "tcp" {
			return "traceroute:tcp"
		}
		return "traceroute"
	}
	return string(t)
}

func (p *planner) capable(variant string, t protocol.MeasurementType, raw json.RawMessage) []bool {
	if ok, done := p.capOK[variant]; done {
		return ok
	}
	ok := make([]bool, len(p.nodes))
	for i := range p.nodes {
		ok[i] = supportsType(&p.nodes[i].n.Capabilities, t, raw).ok() && throughputBudgetAllows(p.nodes[i].n, t, raw).ok()
	}
	p.capOK[variant] = ok
	return ok
}

func (p *planner) preparePlans() {
	in := p.in
	order := make([]int, 0, len(in.Plans))
	for i := range in.Plans {
		if in.Plans[i].Status == "active" {
			order = append(order, i)
		}
	}
	sort.Slice(order, func(a, b int) bool {
		pa, pb := &in.Plans[order[a]], &in.Plans[order[b]]
		if pa.Priority != pb.Priority {
			return pa.Priority > pb.Priority
		}
		return pa.ID < pb.ID
	})
	p.planIdx = map[string]int32{}
	for _, oi := range order {
		pl := &in.Plans[oi]
		if _, dup := p.planIdx[pl.ID]; dup {
			continue
		}
		if !params.KnownType(pl.MeasurementType) {
			p.warnf("Plan %q: unknown measurement type %q, plan ignored.", pl.Name, pl.MeasurementType)
			continue
		}
		b, ok := bucketIndex[pl.Bucket]
		if !ok || pl.Bucket == BucketDiagnostic {
			p.warnf("Plan %q: bucket %q is not planned as a recurring measurement, plan ignored.", pl.Name, pl.Bucket)
			continue
		}
		if pl.MeasurementType == protocol.TypeThroughput && !p.set.AllowThroughput {
			p.warnf("Plan %q: throughput measurements are switched off (scheduler.allow_throughput), plan ignored.", pl.Name)
			continue
		}
		if pl.NodesPerTarget < 1 {
			p.warnf("Plan %q: nodes_per_target is %d, plan ignored.", pl.Name, pl.NodesPerTarget)
			continue
		}
		pi := planInfo{p: pl, bucket: b, elig: map[string][]int32{}, sample: map[string][]uint64{}}
		pi.baseRaw, pi.baseErr = params.Merge(pl.Params, nil)
		pi.ipv4 = len(pl.IPVersions) == 0 || slices.Contains(pl.IPVersions, 4)
		pi.ipv6 = len(pl.IPVersions) == 0 || slices.Contains(pl.IPVersions, 6)
		pi.planOK, pi.refOK = make([]bool, len(p.nodes)), make([]bool, len(p.nodes))
		for _, ni := range p.active {
			n := p.nodes[ni].n
			base := operatorAllowsType(n, pl.MeasurementType, pl.Bucket).ok() && matchesNodeSelector(n, &pl.NodeSelector).ok()
			pi.planOK[ni] = base && trustAllows(n, pl, false).ok()
			pi.refOK[ni] = base && trustAllows(n, pl, true).ok()
		}
		p.planIdx[pl.ID] = int32(len(p.plans))
		p.plans = append(p.plans, pi)
	}
	p.stats.PlansActive = len(p.plans)
}

// refKey marks the eligibility of a reference target in planInfo.elig and
// planInfo.sample.
const refKey = "\x00ref"

// eligKey is the key of a pair in planInfo.elig and planInfo.sample.
func (p *planner) eligKey(pr *pairInfo) string {
	if referenceTarget(p.targets[pr.target].t) {
		return pr.variant + refKey
	}
	return pr.variant
}

// allows reports whether a node may run the plan against the pair's target.
func (p *planner) allows(pi *planInfo, pr *pairInfo, nIdx int32) bool {
	if referenceTarget(p.targets[pr.target].t) {
		return pi.refOK[nIdx]
	}
	return pi.planOK[nIdx]
}

func (p *planner) eligible(pi *planInfo, pr *pairInfo) []int32 {
	key := p.eligKey(pr)
	if list, ok := pi.elig[key]; ok {
		return list
	}
	capOK := p.capable(pr.variant, pi.p.MeasurementType, pr.params)
	list := make([]int32, 0, len(p.active))
	for _, ni := range p.active {
		if p.allows(pi, pr, ni) && capOK[ni] {
			list = append(list, ni)
		}
	}
	pi.elig[key] = list
	return list
}

// sampleThresholds returns, per continent id, the hash value up to which a
// node belongs to the sample of a pair. Nil means: examine every node.
func (p *planner) sampleThresholds(pi *planInfo, pr *pairInfo, elig []int32) []uint64 {
	if !pr.spread || len(elig) <= sampleMinEligible {
		return nil
	}
	if thr, ok := pi.sample[p.eligKey(pr)]; ok {
		return thr
	}
	counts := make([]int, len(p.contStamp))
	for _, nIdx := range elig {
		counts[p.nodeCont[nIdx]]++
	}
	thr := make([]uint64, len(counts))
	for c, n := range counts {
		if n <= samplePerContinent {
			thr[c] = math.MaxUint64
			continue
		}
		thr[c] = uint64(float64(samplePerContinent) / float64(n) * float64(math.MaxUint64))
	}
	pi.sample[p.eligKey(pr)] = thr
	return thr
}

// pairFor decides whether a plan applies to a target and with which task
// settings. The verdict explains a "no".
func (p *planner) pairFor(pIdx, tIdx int32) (pairInfo, verdict) {
	pi, ti := &p.plans[pIdx], &p.targets[tIdx]
	pl, t := pi.p, ti.t
	skip := func(format string, args ...any) (pairInfo, verdict) {
		return pairInfo{}, verdict{VerdictPlanSkipsTarget, fmt.Sprintf("Plan %q does not apply: ", pl.Name) + fmt.Sprintf(format, args...)}
	}
	typ := pl.MeasurementType
	if !slices.Contains(t.Protocols, string(typ)) {
		return skip("the target does not list %s in its protocols.", typ)
	}
	if !matchesTargetSelector(t, &pl.TargetSelector) {
		return skip("its target selector does not match the target.")
	}
	if (t.IPVersion == 4 && !pi.ipv4) || (t.IPVersion == 6 && !pi.ipv6) {
		return skip("it does not cover IPv%d.", t.IPVersion)
	}
	if typ == protocol.TypeThroughput && !t.IsAnchor {
		return skip("throughput is only measured against anchors.")
	}
	if pl.Bucket == BucketNodeToNode && !t.IsAnchor {
		return skip("node-to-node measurements only go to anchors.")
	}
	cfg := t.Config[string(typ)]
	merged, err := pi.baseRaw, pi.baseErr
	if err == nil && len(cfg.Params) > 0 {
		merged, err = params.Merge(pl.Params, cfg.Params)
	}
	if err == nil {
		err = params.Validate(typ, merged, t.IsAnchor)
	}
	if err != nil {
		return pairInfo{}, verdict{verdictParamsInvalid, fmt.Sprintf("Plan %q does not apply: the merged params are not valid (%v).", pl.Name, err)}
	}
	port, err := params.PortFor(typ, merged, cfg.Port, t.Ports, t.IsAnchor)
	if err != nil {
		if errors.Is(err, params.ErrPortUnavailable) {
			return skip("%v.", err)
		}
		return skip("no port can be derived (%v).", err)
	}
	pr := pairInfo{plan: pIdx, target: tIdx, params: merged, port: port, cost: EstimateCost(typ, merged)}
	pr.variant = capVariant(typ, merged)
	pr.baseInterval = max(pl.IntervalSec, cfg.IntervalSec, params.MinIntervalSec(typ))
	pr.interval = pr.baseInterval
	pr.timeout = pl.TimeoutMs
	if pr.timeout <= 0 {
		pr.timeout = 10000
	}
	pr.timeout = min(pr.timeout, protocol.MaxTaskTimeoutMs)
	pr.priority = min(100, max(0, (pl.Priority+t.Priority+1)/2))
	pr.hash = mix(hashString(pl.ID), ti.hash)

	located := ti.cosLat > -2
	pr.spread = t.Anycast || t.Scope == "global" || pl.Bucket == BucketSupraRegional ||
		(!located && t.Country == "" && t.Continent == "")
	switch t.Scope {
	case "local":
		pr.softKm = softKmLocal
	case "continental":
		pr.softKm = softKmContinental
	default:
		pr.softKm = softKmRegional
	}
	if pl.MaxDistanceKm != nil && *pl.MaxDistanceKm > 0 && !pr.spread {
		pr.hardKm = float64(*pl.MaxDistanceKm)
		pr.softKm = pr.hardKm
	}
	return pr, verdict{}
}

func (p *planner) preparePairs() {
	measurable := make([]int32, 0, len(p.targets))
	for i := range p.targets {
		if p.targets[i].t.Measurable() {
			measurable = append(measurable, int32(i))
		}
	}
	// Within a plan: high-priority targets first, then a stable hash order.
	slices.SortFunc(measurable, func(a, b int32) int {
		ta, tb := &p.targets[a], &p.targets[b]
		if ta.t.Priority != tb.t.Priority {
			return cmp.Compare(tb.t.Priority, ta.t.Priority)
		}
		if ta.hash != tb.hash {
			return cmp.Compare(ta.hash, tb.hash)
		}
		return cmp.Compare(ta.t.ID, tb.t.ID)
	})
	p.stats.TargetsConsidered = len(measurable)
	p.pairIdx = map[[2]int32]int32{}
	for pIdx := range p.plans {
		invalid := 0
		for _, tIdx := range measurable {
			pr, v := p.pairFor(int32(pIdx), tIdx)
			if !v.ok() {
				if v.code == verdictParamsInvalid {
					invalid++
				}
				continue
			}
			p.pairIdx[[2]int32{int32(pIdx), tIdx}] = int32(len(p.pairs))
			p.pairs = append(p.pairs, pr)
		}
		if invalid > 0 {
			p.warnf("Plan %q: the params are not valid for %d targets, which were skipped.", p.plans[pIdx].p.Name, invalid)
		}
	}
	p.stats.Pairs = len(p.pairs)
}

// indexCurrent links the current assignments to the pairs: assignments of
// active nodes become the stability signal, assignments of temporarily
// unavailable nodes are carried over.
func (p *planner) indexCurrent() {
	type carry struct {
		pair int32
		node int32
		cur  *Assignment
	}
	var carried []carry
	for i := range p.in.Current {
		cur := &p.in.Current[i]
		ni, okN := p.nodeIdx[cur.NodeID]
		ti, okT := p.targetIdx[cur.TargetID]
		pi, okP := p.planIdx[cur.PlanID]
		if !okN || !okT || !okP {
			continue
		}
		prIdx, ok := p.pairIdx[[2]int32{pi, ti}]
		if !ok || cur.IPVersion != p.targets[ti].t.IPVersion {
			continue
		}
		switch p.nodes[ni].avail {
		case availActive:
			p.pairs[prIdx].existing = append(p.pairs[prIdx].existing, ni)
		case availKeep:
			carried = append(carried, carry{prIdx, ni, cur})
		}
	}
	// Carry-over in pair order, so that a lowered target budget drops the
	// same assignments on every run.
	sort.Slice(carried, func(a, b int) bool {
		if carried[a].pair != carried[b].pair {
			return carried[a].pair < carried[b].pair
		}
		return carried[a].node < carried[b].node
	})
	for _, c := range carried {
		pr := &p.pairs[c.pair]
		ti := &p.targets[pr.target]
		ni := &p.nodes[c.node]
		if !p.familyOK(ni, ti) || !p.categoryOK(ni, ti) || !p.throughputRoom(&p.plans[pr.plan], ni).ok() {
			continue
		}
		interval := pr.baseInterval
		if c.cur.IntervalSec > interval && c.cur.IntervalSec <= pr.baseInterval*p.set.MaxStretchFactor {
			interval = c.cur.IntervalSec
		}
		rpm := pr.cost.PerMinute(interval)
		observing := slices.Contains(ti.nodes, c.node)
		if ti.rpmUsed+rpm > ti.rpmLimit+budgetEps || (!observing && len(ti.nodes) >= ti.t.MaxNodes) {
			p.rateLimited = append(p.rateLimited, RateLimitEvent{TargetID: ti.t.ID, PlanID: p.plans[pr.plan].p.ID, Wanted: 1, Granted: 0, Limit: "max_requests_per_min"})
			p.stats.RateLimited++
			continue
		}
		a := p.newAssignment(pr, c.node, interval)
		a.ID = c.cur.ID
		a.Score = c.cur.Score
		a.DistanceKm = c.cur.DistanceKm
		a.Carried = true
		a.Reasons = []Reason{{Code: "carried", Text: fmt.Sprintf("Kept while the node is %s.", carriedState(ni.n)), Weight: 0}}
		p.commit(pr, c.node, a, interval)
		p.stats.Carried++
	}
}

func carriedState(n *Node) string {
	switch {
	case n.Status == string(protocol.NodeOffline), n.Status == string(protocol.NodeMaintenance), n.Status == string(protocol.NodeUpdating):
		return n.Status
	case n.Paused:
		return "paused"
	case n.Health == "suspicious" || n.Health == "overloaded":
		return n.Health
	}
	return "unavailable"
}

// ---------------------------------------------------------------------------
// Selection
// ---------------------------------------------------------------------------

func (p *planner) familyOK(ni *nodeInfo, ti *targetInfo) bool {
	switch ti.t.IPVersion {
	case 4:
		return ni.fam4
	case 6:
		return ni.fam6
	}
	return ni.famAny
}

func (p *planner) categoryOK(ni *nodeInfo, ti *targetInfo) bool {
	if ti.cat < 64 {
		return ni.catDenied&(1<<uint(ti.cat)) == 0
	}
	return operatorAllowsCategory(ni.n, ti.t.Category).ok()
}

// room checks the node budget for one more assignment of the given cost and
// returns the interval stretch factor that makes it fit (1, 2, 4, ... up to
// the configured maximum), the headroom left afterwards, and on failure the
// dimension that is exhausted.
func (p *planner) room(ni *nodeInfo, bucket, pass int, rpm, bytes float64) (ok bool, stretch int, headroom float64, dim int) {
	lim, used := &ni.limit[bucket], &ni.used[bucket]
	if pass == 2 {
		lim, used = &ni.total, &ni.usedTotal
	}
	if used[dimAssign]+1 > lim[dimAssign]+budgetEps {
		return false, 0, 0, dimAssign
	}
	for s := 1; s <= p.set.MaxStretchFactor; s *= 2 {
		r, b := rpm/float64(s), bytes/float64(s)
		if used[dimRPM]+r > lim[dimRPM]+budgetEps {
			dim = dimRPM
			continue
		}
		if used[dimBytes]+b > lim[dimBytes]+budgetEps {
			dim = dimBytes
			continue
		}
		ratio := (used[dimAssign] + 1) / lim[dimAssign]
		if lim[dimRPM] > 0 {
			if v := (used[dimRPM] + r) / lim[dimRPM]; v > ratio {
				ratio = v
			}
		}
		if lim[dimBytes] > 0 {
			if v := (used[dimBytes] + b) / lim[dimBytes]; v > ratio {
				ratio = v
			}
		}
		if ratio > 1 {
			ratio = 1
		}
		return true, s, 1 - ratio, 0
	}
	return false, 0, 0, dim
}

func haversineKm(lat1, lon1, cos1, lat2, lon2, cos2 float64) float64 {
	sdp := math.Sin((lat2 - lat1) / 2)
	sdl := math.Sin((lon2 - lon1) / 2)
	a := sdp*sdp + cos1*cos2*sdl*sdl
	if a > 1 {
		a = 1
	}
	return 2 * geo.EarthRadiusKm * math.Asin(math.Sqrt(a))
}

// proximity returns the geographic term of a regional target for one node,
// the distance (or -1) and whether the node is inside the plan's hard limit.
func (p *planner) proximity(pr *pairInfo, ni *nodeInfo, ti *targetInfo) (prox, distKm float64, inside bool) {
	if ni.cosLat > -2 && ti.cosLat > -2 {
		d := haversineKm(ni.latR, ni.lonR, ni.cosLat, ti.latR, ti.lonR, ti.cosLat)
		if pr.hardKm > 0 && d > pr.hardKm {
			return 0, d, false
		}
		return math.Max(0, 1-d/pr.softKm), d, true
	}
	// No coordinates on one side: fall back to country and continent.
	sameCountry := ni.n.Country != "" && ni.n.Country == ti.t.Country
	sameContinent := ni.n.Continent != "" && ni.n.Continent == ti.t.Continent
	switch {
	case sameCountry:
		return 0.6, -1, true
	case sameContinent:
		return 0.3, -1, pr.hardKm == 0 || pr.hardKm >= softKmRegional
	}
	return 0, -1, pr.hardKm == 0
}

func (p *planner) nextEpoch() int32 {
	p.epoch++
	return p.epoch
}

// candidate evaluates one node for a pair. It returns false when the node is
// not usable; why is only recorded for the traced pair.
func (p *planner) candidate(pr *pairInfo, pi *planInfo, ti *targetInfo, nIdx int32, pass int, ep int32) (cand, bool) {
	ni := &p.nodes[nIdx]
	traced := p.trace != nil && p.trace.node == nIdx && p.trace.target == pr.target
	if p.chosenStamp[nIdx] == ep {
		return cand{}, false
	}
	if !p.familyOK(ni, ti) {
		if traced {
			p.trace.reject(pr.plan, pass, verdict{VerdictNoAddressFamily, fmt.Sprintf("The target needs IPv%d and the node does not have it.", ti.t.IPVersion)})
		}
		return cand{}, false
	}
	if !p.categoryOK(ni, ti) {
		if traced {
			p.trace.reject(pr.plan, pass, operatorAllowsCategory(ni.n, ti.t.Category))
		}
		return cand{}, false
	}
	if ti.t.AnchorNodeID != "" && ti.t.AnchorNodeID == ni.n.ID {
		if traced {
			p.trace.reject(pr.plan, pass, verdict{VerdictSelfMeasurement, "The target is this node's own anchor endpoint."})
		}
		return cand{}, false
	}
	if v := p.throughputRoom(pi, ni); !v.ok() {
		if traced {
			p.trace.reject(pr.plan, pass, v)
		}
		return cand{}, false
	}
	observing := p.nodeStamp[nIdx] == ep
	if !observing && len(ti.nodes) >= ti.t.MaxNodes {
		if traced {
			p.trace.reject(pr.plan, pass, verdict{VerdictTargetBudget, fmt.Sprintf("The target already has its maximum of %d observing nodes.", ti.t.MaxNodes)})
		}
		return cand{}, false
	}
	c := cand{node: nIdx, distKm: -1, latencyMs: -1, observing: observing}
	if !pr.spread {
		var inside bool
		c.prox, c.distKm, inside = p.proximity(pr, ni, ti)
		if !inside {
			if traced {
				text := "The node's position is unknown and it is not in the target's country, so the plan's distance limit cannot be met."
				if c.distKm >= 0 {
					text = fmt.Sprintf("The node is %.0f km from the target, the plan allows %.0f km.", c.distKm, pr.hardKm)
				}
				p.trace.reject(pr.plan, pass, verdict{VerdictTooFar, text})
			}
			return cand{}, false
		}
		if p.in.LatencyMs != nil && ni.n.ASN > 0 {
			if ms, ok := p.in.LatencyMs[LatencyKey{ASN: ni.n.ASN, TargetID: ti.t.ID}]; ok && ms > 0 {
				c.latencyMs = float64(ms)
				topo := math.Max(0, 1-c.latencyMs/latencyFullMs)
				c.prox = (1-latencyShare)*c.prox + latencyShare*topo
			}
		}
	}
	interval := max(pr.interval, ni.minInterval)
	ok, stretch, headroom, dim := p.room(ni, pi.bucket, pass, pr.cost.PerMinute(interval), float64(pr.cost.PerDay(interval)))
	if !ok {
		if pass == 2 {
			ni.exhausted[dim] = true
		}
		if traced {
			scope := fmt.Sprintf("its %s share", Buckets[pi.bucket])
			if pass == 2 {
				scope = "its whole budget"
			}
			p.trace.reject(pr.plan, pass, verdict{VerdictNodeBudget, fmt.Sprintf("The node has no room left in %s (%s).", scope, dimNames[dim])})
		}
		return cand{}, false
	}
	c.stretch, c.headroom, c.interval = stretch, headroom, interval*stretch
	c.existing = p.existStamp[nIdx] == ep
	c.base = weightReliability*ni.rel + weightHeadroom*headroom + weightPriority*float64(ti.t.Priority)/100
	if ti.wantsV6 && ni.hasV6 {
		c.base += weightIPv6
	}
	if c.existing {
		c.base += weightStability
		if ti.incident {
			c.base += weightStability
		}
	}
	if stretch > 1 {
		c.base -= penaltyStretch * math.Log2(float64(stretch))
	}
	if !pr.spread {
		c.base += weightGeo * c.prox
	}
	c.tie = mix(ni.hash, pr.hash)
	return c, true
}

func better(a, b *cand) bool {
	if a.base != b.base {
		return a.base > b.base
	}
	if a.tie != b.tie {
		return a.tie < b.tie
	}
	return a.node < b.node
}

// keepTop inserts c into buf, which holds at most k candidates sorted best
// first.
func keepTop(buf []cand, k int, c cand) []cand {
	if len(buf) == k {
		if !better(&c, &buf[k-1]) {
			return buf
		}
		buf = buf[:k-1]
	}
	i := sort.Search(len(buf), func(i int) bool { return better(&c, &buf[i]) })
	buf = append(buf, cand{})
	copy(buf[i+1:], buf[i:])
	buf[i] = c
	return buf
}

// gather collects the usable candidates of a pair into p.cands.
func (p *planner) gather(pr *pairInfo, pi *planInfo, ti *targetInfo, pass int, ep int32, need int) {
	p.cands = p.cands[:0]
	elig := p.eligible(pi, pr)
	located := ti.cosLat > -2
	if !pr.spread && located {
		// Regional target: only look at the cells around it. Without a hard
		// limit the search is widened to all nodes when the area is too thin.
		p.gatherAround(pr, pi, ti, pass, ep)
		if pr.hardKm > 0 || len(p.cands) >= 2*need {
			return
		}
		p.cands = p.cands[:0]
	}
	thr := p.sampleThresholds(pi, pr, elig)
	for _, nIdx := range elig {
		// Today's observers of the pair and of the target are always
		// examined, sample or not.
		if thr != nil && p.existStamp[nIdx] != ep && p.nodeStamp[nIdx] != ep &&
			mix(p.nodeHash[nIdx], pr.hash^sampleSalt) > thr[p.nodeCont[nIdx]] {
			if p.trace != nil && p.trace.node == nIdx && p.trace.target == pr.target {
				p.trace.reject(pr.plan, pass, verdict{VerdictNotSampled, fmt.Sprintf(
					"The plan has %d eligible nodes and examines a fixed sample of about %d per continent for each target. This node is not in the sample for this target.",
					len(elig), samplePerContinent)})
			}
			continue
		}
		if c, ok := p.candidate(pr, pi, ti, nIdx, pass, ep); ok {
			p.cands = append(p.cands, c)
		}
	}
}

func (p *planner) gatherAround(pr *pairInfo, pi *planInfo, ti *targetInfo, pass int, ep int32) {
	capOK := p.capable(pr.variant, pi.p.MeasurementType, pr.params)
	visit := func(nIdx int32) {
		if !p.allows(pi, pr, nIdx) || !capOK[nIdx] {
			return
		}
		if c, ok := p.candidate(pr, pi, ti, nIdx, pass, ep); ok {
			p.cands = append(p.cands, c)
		}
	}
	lat, lon := ti.t.Lat, ti.t.Lon
	dLat := pr.softKm / 111.0
	latLo, latHi := math.Max(-90, lat-dLat), math.Min(90, lat+dLat)
	rowLo, rowHi := int(math.Floor((latLo+90)/spatialCellDeg)), int(math.Floor((latHi+90)/spatialCellDeg))
	cols := int(360 / spatialCellDeg)
	// Longitude span at the latitude of the band that is closest to a pole.
	cosMin := math.Cos(math.Max(math.Abs(latLo), math.Abs(latHi)) * math.Pi / 180)
	allCols := cosMin < 0.05 || pr.softKm/(111.0*cosMin) >= 175
	var colLo, colHi int
	if !allCols {
		dLon := pr.softKm / (111.0 * cosMin)
		colLo = int(math.Floor((lon - dLon + 180) / spatialCellDeg))
		colHi = int(math.Floor((lon + dLon + 180) / spatialCellDeg))
	} else {
		colLo, colHi = 0, cols-1
	}
	for row := rowLo; row <= rowHi; row++ {
		for col := colLo; col <= colHi; col++ {
			wrapped := ((col % cols) + cols) % cols
			for _, nIdx := range p.cells[[2]int16{int16(row), int16(wrapped)}] {
				visit(nIdx)
			}
		}
	}
	for _, nIdx := range p.unlocated {
		visit(nIdx)
	}
}

// reduce shrinks the candidates to a pool the greedy selection can afford:
// the best node per ASN (a second one only when ASNs are scarce), then the
// best of those, per continent for targets that want a global spread.
func (p *planner) reduce(pr *pairInfo, need int, mayFill bool) []cand {
	cands := p.cands
	p.pool = p.pool[:0]
	poolCap := max(96, 12*need)
	if len(cands) <= poolCap {
		p.pool = append(p.pool, cands...)
		return p.pool
	}
	// Today's observers of the pair always stay in the pool. So do the nodes
	// that already observe the target through another plan when the target
	// may reach max_nodes during this pair: from then on only they can be
	// picked.
	pinned := func(c *cand) bool { return c.existing || (mayFill && c.observing) }
	p.redEpoch++
	ep := p.redEpoch
	distinct := 0
	for i := range cands {
		c := &cands[i]
		if pinned(c) {
			p.pool = append(p.pool, *c)
			continue
		}
		asn := p.nodes[c.node].asn
		if asn == 0 {
			continue
		}
		if p.redStamp[asn] != ep {
			p.redStamp[asn] = ep
			p.asnBest[asn], p.asnSecond[asn] = int32(i), -1
			distinct++
			continue
		}
		if b := p.asnBest[asn]; better(c, &cands[b]) {
			p.asnBest[asn], p.asnSecond[asn] = int32(i), b
		} else if s := p.asnSecond[asn]; s < 0 || better(c, &cands[s]) {
			p.asnSecond[asn] = int32(i)
		}
	}
	withSecond := distinct < 2*need
	keep := func(i int) bool {
		c := &cands[i]
		if pinned(c) {
			return false // already in the pool
		}
		asn := p.nodes[c.node].asn
		if asn == 0 {
			return true // unknown networks cannot be grouped
		}
		return p.asnBest[asn] == int32(i) || (withSecond && p.asnSecond[asn] == int32(i))
	}
	if !pr.spread {
		p.groups[0] = p.groups[0][:0]
		for i := range cands {
			if keep(i) {
				p.groups[0] = keepTop(p.groups[0], poolCap, cands[i])
			}
		}
		p.pool = append(p.pool, p.groups[0]...)
		return p.pool
	}
	quota := max(16, 2*need)
	for g := range p.groups {
		p.groups[g] = p.groups[g][:0]
	}
	for i := range cands {
		if keep(i) {
			g := p.nodes[cands[i].node].cont
			p.groups[g] = keepTop(p.groups[g], quota, cands[i])
		}
	}
	for g := range p.groups {
		p.pool = append(p.pool, p.groups[g]...)
	}
	return p.pool
}

func (p *planner) seen(stamp, cnt []int32, id, ep int32) int32 {
	if id == 0 || stamp[id] != ep {
		return 0
	}
	return cnt[id]
}

func (p *planner) bump(stamp, cnt []int32, id, ep int32) {
	if id == 0 {
		return
	}
	if stamp[id] != ep {
		stamp[id] = ep
		cnt[id] = 0
	}
	cnt[id]++
}

type marginal struct {
	score      float64
	geo        float64
	asnNew     bool
	asnDup     bool
	subnetDup  bool
	countryNew bool
	contNew    bool
	typeNew    bool
}

// marginalScore is the full score of a candidate given the observers chosen
// so far for the pair.
func (p *planner) marginalScore(pr *pairInfo, c *cand, ep int32) marginal {
	ni := &p.nodes[c.node]
	var m marginal
	asnCnt := p.seen(p.asnStamp, p.asnCnt, ni.asn, ep)
	countryCnt := p.seen(p.countryStamp, p.countryCnt, ni.country, ep)
	contCnt := p.seen(p.contStamp, p.contCnt, ni.cont, ep)
	typeCnt := p.seen(p.typeStamp, p.typeCnt, ni.ntype, ep)
	m.asnNew = ni.asn != 0 && asnCnt == 0
	m.asnDup = asnCnt > 0
	m.subnetDup = ni.subnet != 0 && p.subnetStamp[ni.subnet] == ep
	m.countryNew = ni.country != 0 && countryCnt == 0
	m.contNew = ni.cont != 0 && contCnt == 0
	m.typeNew = ni.ntype != 0 && typeCnt == 0

	// An unknown country, continent or network type never counts as new.
	fresh := func(id, cnt int32) float64 {
		if id == 0 {
			return 0
		}
		return 1 / float64(1+cnt)
	}
	div := divShareCountry*fresh(ni.country, countryCnt) + divShareType*fresh(ni.ntype, typeCnt)
	if m.asnNew {
		div += divShareASN
	}
	m.score = c.base + weightDiversity*div
	if pr.spread {
		m.geo = 0.6*fresh(ni.cont, contCnt) + 0.4*fresh(ni.country, countryCnt)
		m.score += weightGeo * m.geo
	} else {
		m.geo = c.prox
	}
	if m.asnDup {
		m.score -= penaltySameASN
	}
	if m.subnetDup {
		m.score -= penaltySameSubnet
	}
	return m
}

func (p *planner) markChosen(nIdx, ep int32) {
	ni := &p.nodes[nIdx]
	p.chosenStamp[nIdx] = ep
	p.bump(p.asnStamp, p.asnCnt, ni.asn, ep)
	p.bump(p.countryStamp, p.countryCnt, ni.country, ep)
	p.bump(p.contStamp, p.contCnt, ni.cont, ep)
	p.bump(p.typeStamp, p.typeCnt, ni.ntype, ep)
	if ni.subnet != 0 {
		p.subnetStamp[ni.subnet] = ep
	}
}

func niceInterval(sec float64) int {
	step := 30.0
	if sec > 600 {
		step = 60
	}
	return int(math.Ceil(sec/step-1e-9) * step)
}

// planPair selects the observers of one (plan, target) combination. Pass 1
// works inside the node's bucket share. Pass 2 runs for pairs that are still
// short and may use whatever the other buckets left over.
func (p *planner) planPair(prIdx int32, pass int) {
	pr := &p.pairs[prIdx]
	pi, ti := &p.plans[pr.plan], &p.targets[pr.target]
	traced := p.trace != nil && p.trace.target == pr.target
	if traced {
		p.trace.begin(pr.plan, pass)
	}

	want := pi.p.NodesPerTarget
	need := want - len(pr.chosen)
	if pass == 2 {
		need = pr.shortBy
	}
	pr.shortBy = 0
	if need <= 0 {
		return
	}

	// Stamp the state of this pair.
	ep := p.nextEpoch()
	for _, n := range ti.nodes {
		p.nodeStamp[n] = ep
	}
	for _, n := range pr.existing {
		p.existStamp[n] = ep
	}
	for _, ch := range pr.chosen {
		p.markChosen(ch.node, ep)
	}

	p.gather(pr, pi, ti, pass, ep, need)
	available := len(p.cands)
	k := min(need, available)

	// Target budget: stretch the interval first, then cut observers.
	remaining := ti.rpmLimit - ti.rpmUsed
	if pass == 1 {
		ti.requested += float64(need) * pr.cost.PerMinute(pr.baseInterval)
	}
	budgetCut := 0
	if k > 0 {
		perNode := pr.cost.PerMinute(pr.interval)
		if float64(k)*perNode > remaining+budgetEps {
			maxInterval := pr.baseInterval * p.set.MaxStretchFactor
			switch {
			case remaining <= budgetEps:
				budgetCut, k = k, 0
			default:
				wanted := niceInterval(float64(k) * pr.cost.Requests * 60 / remaining)
				if wanted <= maxInterval && pass == 1 && len(pr.chosen) == 0 {
					pr.interval = max(wanted, pr.interval)
					p.stats.IntervalsStretched++
				} else {
					if pass == 1 && len(pr.chosen) == 0 {
						pr.interval = maxInterval
						p.stats.IntervalsStretched++
					}
					fit := int(math.Floor((remaining + budgetEps) / pr.cost.PerMinute(pr.interval)))
					budgetCut, k = k-max(0, min(k, fit)), max(0, min(k, fit))
				}
			}
		}
	}
	if budgetCut > 0 {
		p.rateLimited = append(p.rateLimited, RateLimitEvent{
			TargetID: ti.t.ID, PlanID: pi.p.ID, Wanted: len(pr.chosen) + k + budgetCut, Granted: len(pr.chosen) + k, Limit: "max_requests_per_min",
		})
		p.stats.RateLimited += budgetCut
	}

	pool := p.reduce(pr, need, len(ti.nodes)+need > ti.t.MaxNodes)
	if traced {
		p.trace.pool(pr.plan, pass, p.cands, pool, k, budgetCut)
	}

	picked, nodesCut := 0, 0
	for picked < k {
		best := -1
		var bestM marginal
		full := len(ti.nodes) >= ti.t.MaxNodes
		for i := range pool {
			c := &pool[i]
			if c.taken || (full && !c.observing) {
				continue
			}
			m := p.marginalScore(pr, c, ep)
			if best < 0 || m.score > bestM.score || (m.score == bestM.score && (c.tie < pool[best].tie || (c.tie == pool[best].tie && c.node < pool[best].node))) {
				best, bestM = i, m
			}
		}
		if best < 0 {
			if full {
				nodesCut = k - picked
			}
			break
		}
		c := &pool[best]
		c.taken = true
		ni := &p.nodes[c.node]
		interval := max(pr.interval, c.interval)
		a := p.newAssignment(pr, c.node, interval)
		a.Score = math.Round(bestM.score*1000) / 1000
		if c.distKm >= 0 {
			d := int(math.Round(c.distKm))
			a.DistanceKm = &d
		}
		a.Reasons = p.reasons(pr, pi, ti, ni, c, &bestM, interval, pass)
		p.commit(pr, c.node, a, interval)
		p.markChosen(c.node, ep)
		p.nodeStamp[c.node] = ep
		if traced && p.trace.node == c.node {
			p.trace.picked(pr.plan, pass, a)
		}
		picked++
		if pass == 2 {
			p.stats.Overflow++
		}
	}
	if traced {
		p.trace.done(pr.plan, pass, pool, picked, func(c *cand) marginal { return p.marginalScore(pr, c, ep) })
	}
	if nodesCut > 0 {
		p.rateLimited = append(p.rateLimited, RateLimitEvent{
			TargetID: ti.t.ID, PlanID: pi.p.ID, Wanted: len(pr.chosen) + nodesCut, Granted: len(pr.chosen), Limit: "max_nodes",
		})
		p.stats.RateLimited += nodesCut
	}
	// Short for lack of candidates (not for lack of target budget): try again
	// in pass 2 with the budget other buckets left over.
	if pass == 1 && budgetCut == 0 && nodesCut == 0 && picked < need {
		pr.shortBy = need - picked
	}
}

func (p *planner) newAssignment(pr *pairInfo, nIdx int32, interval int) Assignment {
	pi, ti := &p.plans[pr.plan], &p.targets[pr.target]
	return Assignment{
		NodeID:          p.nodes[nIdx].n.ID,
		TargetID:        ti.t.ID,
		PlanID:          pi.p.ID,
		MeasurementType: pi.p.MeasurementType,
		IPVersion:       ti.t.IPVersion,
		Port:            pr.port,
		Params:          pr.params,
		IntervalSec:     interval,
		TimeoutMs:       pr.timeout,
		Priority:        pr.priority,
		Bucket:          pi.p.Bucket,
	}
}

// throughputRoom limits the throughput assignments of a node
// (scheduler.throughput_per_node).
func (p *planner) throughputRoom(pi *planInfo, ni *nodeInfo) verdict {
	if pi.p.MeasurementType != protocol.TypeThroughput || ni.throughput < p.set.ThroughputPerNode {
		return verdict{}
	}
	return verdict{VerdictNodeBudget, fmt.Sprintf("The node already has %d throughput assignment(s), the most scheduler.throughput_per_node allows.", ni.throughput)}
}

// commit books an assignment on the node and target budgets.
func (p *planner) commit(pr *pairInfo, nIdx int32, a Assignment, interval int) {
	pi, ti, ni := &p.plans[pr.plan], &p.targets[pr.target], &p.nodes[nIdx]
	rpm, bytes := pr.cost.PerMinute(interval), float64(pr.cost.PerDay(interval))
	b := pi.bucket
	ni.used[b][dimAssign]++
	ni.used[b][dimRPM] += rpm
	ni.used[b][dimBytes] += bytes
	ni.usedTotal[dimAssign]++
	ni.usedTotal[dimRPM] += rpm
	ni.usedTotal[dimBytes] += bytes
	ni.byBucket[b]++
	if pi.p.MeasurementType == protocol.TypeThroughput {
		ni.throughput++
	}
	ti.rpmUsed += rpm
	if !slices.Contains(ti.nodes, nIdx) {
		ti.nodes = append(ti.nodes, nIdx)
	}
	pr.chosen = append(pr.chosen, chosen{node: nIdx, out: int32(len(p.assignments))})
	p.assignments = append(p.assignments, a)
}

func (p *planner) reasons(pr *pairInfo, pi *planInfo, ti *targetInfo, ni *nodeInfo, c *cand, m *marginal, interval, pass int) []Reason {
	rs := make([]Reason, 0, 8)
	add := func(code string, weight float64, format string, args ...any) {
		rs = append(rs, Reason{Code: code, Text: fmt.Sprintf(format, args...), Weight: math.Round(weight*1000) / 1000})
	}
	n := ni.n
	if pr.spread {
		switch {
		case m.contNew:
			add("global_spread", weightGeo*m.geo, "Adds a continent that does not observe this target yet (%s).", n.Continent)
		case m.countryNew:
			add("global_spread", weightGeo*m.geo, "Adds a country that does not observe this target yet (%s).", n.Country)
		default:
			add("global_spread", weightGeo*m.geo, "Strengthens the global spread of observers (%s).", n.Country)
		}
	} else {
		switch {
		case c.distKm >= 0 && c.prox > 0:
			add("regional_coverage", weightGeo*c.prox, "Target is within the regional coverage area (%.0f km).", c.distKm)
		case c.distKm >= 0:
			add("regional_coverage", 0, "Target is outside the regional coverage area (%.0f km), no closer node was available.", c.distKm)
		case c.prox > 0:
			add("regional_coverage", weightGeo*c.prox, "Node is in the target's country or continent (%s).", n.Country)
		}
		if c.latencyMs >= 0 {
			add("low_latency", 0, "Measured latency from this network to the target is %.0f ms.", c.latencyMs)
		}
	}
	switch {
	case m.asnNew:
		add("independent_network", weightDiversity*divShareASN, "Adds an independent network: no other observer in AS%d.", n.ASN)
	case m.asnDup:
		add("same_network", -penaltySameASN, "Second observer in AS%d: no independent network was available.", n.ASN)
	}
	if m.subnetDup {
		add("same_subnet", -penaltySameSubnet, "Shares a subnet with another observer and counts as the same perspective.")
	}
	if m.typeNew && n.NetworkType != "" && n.NetworkType != string(protocol.NetUnknown) {
		add("network_type_mix", weightDiversity*divShareType, "Adds a network type that does not observe this target yet (%s).", n.NetworkType)
	}
	if !pr.spread && m.countryNew {
		add("country_mix", weightDiversity*divShareCountry, "Adds a country that does not observe this target yet (%s).", n.Country)
	}
	if ti.wantsV6 && n.HasIPv6 {
		add("ipv6_capable", weightIPv6, "Node supports IPv6.")
	}
	if ni.rel >= 0.5 {
		add("reliable_node", weightReliability*ni.rel, "Node is reliable (trust score %.0f).", n.TrustScore)
	}
	if c.headroom >= 0.25 {
		add("budget_headroom", weightHeadroom*c.headroom, "Node has sufficient remaining traffic budget.")
	} else {
		add("budget_headroom", weightHeadroom*c.headroom, "Node has little remaining traffic budget.")
	}
	if ti.t.Priority >= 70 {
		add("target_priority", weightPriority*float64(ti.t.Priority)/100, "Target priority is high.")
	}
	if c.existing {
		w := weightStability
		if ti.incident {
			w *= 2
			add("stability", w, "Kept for stability: the target is part of an open incident.")
		} else {
			add("stability", w, "Kept for stability.")
		}
	}
	sort.SliceStable(rs, func(a, b int) bool { return rs[a].Weight > rs[b].Weight })
	if interval > pr.baseInterval {
		why := "the target's request budget is tight"
		if c.stretch > 1 {
			why = "the node's budget is tight"
		} else if n.MinIntervalSec > pr.interval {
			why = "a node policy sets a minimum interval"
		}
		add("interval_stretched", 0, "Interval stretched from %d s to %d s: %s.", pr.baseInterval, interval, why)
	}
	if pass == 2 {
		add("budget_overflow", 0, "Uses budget that other buckets of the node left over.")
	}
	return rs
}

// ---------------------------------------------------------------------------
// Output
// ---------------------------------------------------------------------------

func sortAssignments(as []Assignment) {
	sort.Slice(as, func(i, j int) bool {
		a, b := &as[i], &as[j]
		if a.NodeID != b.NodeID {
			return a.NodeID < b.NodeID
		}
		if a.TargetID != b.TargetID {
			return a.TargetID < b.TargetID
		}
		if a.PlanID != b.PlanID {
			return a.PlanID < b.PlanID
		}
		return a.IPVersion < b.IPVersion
	})
}

func (p *planner) finish() Output {
	out := Output{Assignments: p.assignments, RateLimited: p.rateLimited, Warnings: p.warnings}
	if out.RateLimited == nil {
		out.RateLimited = []RateLimitEvent{}
	}

	// Diversity per pair, before the assignments are re-sorted.
	for i := range p.pairs {
		pr := &p.pairs[i]
		if len(pr.chosen) == 0 {
			continue
		}
		pi := &p.plans[pr.plan]
		asns := map[int32]struct{}{}
		for _, ch := range pr.chosen {
			if a := p.nodes[ch.node].asn; a != 0 {
				asns[a] = struct{}{}
			}
		}
		if len(asns) < pi.p.MinDistinctASNs {
			pi.shortASN++
			p.stats.PairsShortOfASNs++
		}
	}
	for i := range p.plans {
		if n := p.plans[i].shortASN; n > 0 {
			out.Warnings = append(out.Warnings, fmt.Sprintf("Plan %q: %d targets are observed from fewer than %d distinct networks.", p.plans[i].p.Name, n, p.plans[i].p.MinDistinctASNs))
		}
	}

	out.Nodes = make([]NodeUsage, 0, len(p.nodes))
	for i := range p.nodes {
		ni := &p.nodes[i]
		u := NodeUsage{
			NodeID: ni.n.ID, Name: ni.n.Name, Budget: ni.n.Budget,
			Assignments: int(ni.usedTotal[dimAssign]), RequestsPerMin: round3(ni.usedTotal[dimRPM]), BytesPerDay: int64(ni.usedTotal[dimBytes]),
			ByBucket: map[string]int{},
		}
		for b, name := range Buckets {
			if ni.byBucket[b] > 0 {
				u.ByBucket[name] = ni.byBucket[b]
			}
		}
		budget := [3]float64{float64(ni.n.Budget.MaxAssignments), ni.n.Budget.MaxRequestsPerMin, float64(ni.n.Budget.MaxBytesPerDay)}
		for d := range budget {
			if budget[d] > 0 {
				u.BudgetUsed = math.Max(u.BudgetUsed, ni.usedTotal[d]/budget[d])
			}
			if ni.exhausted[d] {
				u.Exhausted = append(u.Exhausted, dimNames[d])
			}
		}
		u.BudgetUsed = round3(u.BudgetUsed)
		out.Nodes = append(out.Nodes, u)
		p.stats.RequestsPerMin += ni.usedTotal[dimRPM]
		p.stats.BytesPerDay += int64(ni.usedTotal[dimBytes])
	}
	p.stats.RequestsPerMin = round3(p.stats.RequestsPerMin)

	out.Targets = make([]TargetUsage, 0, len(p.targets))
	for i := range p.targets {
		ti := &p.targets[i]
		if !ti.t.Measurable() {
			continue
		}
		asns := map[int32]struct{}{}
		observers := 0
		for _, n := range ti.nodes {
			if p.nodes[n].avail != availActive {
				continue // a carried assignment is not an observation right now
			}
			observers++
			if a := p.nodes[n].asn; a != 0 {
				asns[a] = struct{}{}
			}
		}
		u := TargetUsage{
			TargetID: ti.t.ID, Name: ti.t.Name, Nodes: observers, DistinctASNs: len(asns),
			RequestsPerMin: round3(ti.rpmUsed), RequestedPerMin: round3(ti.requested),
			MaxRequestsPerMin: ti.t.MaxRequestsPerMin, MaxNodes: ti.t.MaxNodes, MinNodes: ti.t.MinNodes,
			UnderObserved: observers < ti.t.MinNodes,
		}
		if u.UnderObserved {
			p.stats.TargetsBelowMin++
		}
		out.Targets = append(out.Targets, u)
	}
	if p.stats.TargetsBelowMin > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d targets have fewer observers than their min_nodes.", p.stats.TargetsBelowMin))
	}

	sortAssignments(out.Assignments)
	if out.Assignments == nil {
		out.Assignments = []Assignment{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	for i := range out.Assignments {
		a := &out.Assignments[i]
		p.stats.ByBucket[a.Bucket]++
		p.stats.ByType[string(a.MeasurementType)]++
	}
	p.stats.Assignments = len(out.Assignments)
	out.Diff = ComputeDiff(p.in.Current, out.Assignments)
	p.stats.Added, p.stats.Removed, p.stats.Changed = len(out.Diff.Added), len(out.Diff.Removed), len(out.Diff.Changed)
	p.stats.Unchanged = p.stats.Assignments - p.stats.Added - p.stats.Changed
	p.stats.NodesAffected = len(out.Diff.AffectedNodes)
	p.stats.Churn = round3(float64(p.stats.Added+p.stats.Removed) / math.Max(1, float64(len(p.in.Current))))
	out.Stats = p.stats
	return out
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// ComputeDiff compares the current assignment set with the planned one. IDs
// of existing rows are copied into the planned assignments (in place) so that
// a task keeps its ID across plan versions.
func ComputeDiff(current []Assignment, planned []Assignment) Diff {
	d := Diff{Added: []Assignment{}, Removed: []Assignment{}, Changed: []Assignment{}, Refreshed: []Assignment{}, AffectedNodes: []string{}}
	cur := make(map[Key]*Assignment, len(current))
	for i := range current {
		cur[current[i].Key()] = &current[i]
	}
	affected := map[string]struct{}{}
	seen := make(map[Key]struct{}, len(planned))
	for i := range planned {
		a := &planned[i]
		key := a.Key()
		seen[key] = struct{}{}
		old, ok := cur[key]
		if !ok {
			d.Added = append(d.Added, *a)
			affected[a.NodeID] = struct{}{}
			continue
		}
		a.ID = old.ID
		if a.Carried {
			if taskDiffers(old, a) {
				d.Changed = append(d.Changed, *a)
				affected[a.NodeID] = struct{}{}
			}
			continue
		}
		switch {
		case taskDiffers(old, a):
			d.Changed = append(d.Changed, *a)
			affected[a.NodeID] = struct{}{}
		case math.Abs(old.Score-a.Score) >= refreshScoreDelta:
			d.Refreshed = append(d.Refreshed, *a)
		}
	}
	for i := range current {
		if _, ok := seen[current[i].Key()]; !ok {
			d.Removed = append(d.Removed, current[i])
			affected[current[i].NodeID] = struct{}{}
		}
	}
	for id := range affected {
		d.AffectedNodes = append(d.AffectedNodes, id)
	}
	sort.Strings(d.AffectedNodes)
	sortAssignments(d.Removed)
	return d
}

// taskDiffers reports whether two versions of an assignment would produce a
// different task in the agent's plan.
func taskDiffers(a, b *Assignment) bool {
	return a.MeasurementType != b.MeasurementType || a.Port != b.Port || a.IntervalSec != b.IntervalSec ||
		a.TimeoutMs != b.TimeoutMs || a.Priority != b.Priority || a.Bucket != b.Bucket || !sameJSON(a.Params, b.Params)
}

func sameJSON(a, b json.RawMessage) bool {
	if string(a) == string(b) {
		return true
	}
	var va, vb any
	if json.Unmarshal(orEmpty(a), &va) != nil || json.Unmarshal(orEmpty(b), &vb) != nil {
		return false
	}
	ra, _ := json.Marshal(va)
	rb, _ := json.Marshal(vb)
	return string(ra) == string(rb)
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	return raw
}
