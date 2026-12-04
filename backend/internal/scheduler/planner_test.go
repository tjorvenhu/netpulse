package scheduler

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/geo"
	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

var standardWorld = worldSpec{Nodes: 300, Countries: 40, ASNs: 60, Targets: 150, Seed: 1}

type index struct {
	nodes   map[string]*Node
	targets map[string]*Target
	plans   map[string]*MeasurementPlan
}

func indexOf(in *Input) index {
	ix := index{map[string]*Node{}, map[string]*Target{}, map[string]*MeasurementPlan{}}
	for i := range in.Nodes {
		ix.nodes[in.Nodes[i].ID] = &in.Nodes[i]
	}
	for i := range in.Targets {
		ix.targets[in.Targets[i].ID] = &in.Targets[i]
	}
	for i := range in.Plans {
		ix.plans[in.Plans[i].ID] = &in.Plans[i]
	}
	return ix
}

// checkInvariants asserts what must hold for every output of the planner,
// whatever the world looks like.
func checkInvariants(t *testing.T, in *Input, out *Output) {
	t.Helper()
	ix := indexOf(in)
	set := in.Settings.normalized()
	grace := time.Duration(set.OfflineGraceSec) * time.Second

	type nodeUse struct {
		n     int
		rpm   float64
		bytes float64
	}
	nodeUsage := map[string]*nodeUse{}
	targetRPM := map[string]float64{}
	targetNodes := map[string]map[string]bool{}
	seen := map[Key]bool{}

	for i := range out.Assignments {
		a := &out.Assignments[i]
		n, tg, pl := ix.nodes[a.NodeID], ix.targets[a.TargetID], ix.plans[a.PlanID]
		if n == nil || tg == nil || pl == nil {
			t.Fatalf("assignment refers to unknown rows: %+v", a)
		}
		if seen[a.Key()] {
			t.Fatalf("duplicate assignment %+v", a.Key())
		}
		seen[a.Key()] = true

		if !tg.Measurable() {
			t.Errorf("target %s (status %s, enabled %v, validation %s) must not be measured", tg.ID, tg.Status, tg.Enabled, tg.ValidationStatus)
		}
		if pl.Status != "active" {
			t.Errorf("plan %s is %s but has assignments", pl.Name, pl.Status)
		}
		avail, _ := nodeAvailability(n, in.Now, grace)
		if avail == availGone {
			t.Errorf("node %s (%s, trust %s) must not have assignments", n.ID, n.Status, n.TrustLevel)
		}
		if avail == availKeep && !a.Carried {
			t.Errorf("unavailable node %s got a new assignment", n.ID)
		}
		if !a.Carried {
			if v := supportsType(&n.Capabilities, a.MeasurementType, a.Params); !v.ok() {
				t.Errorf("node %s got an unsupported measurement: %s", n.ID, v.text)
			}
			if v := operatorAllowsType(n, a.MeasurementType, a.Bucket); !v.ok() {
				t.Errorf("node %s: %s", n.ID, v.text)
			}
			if v := matchesNodeSelector(n, &pl.NodeSelector); !v.ok() {
				t.Errorf("node %s: %s", n.ID, v.text)
			}
		}
		if v := operatorAllowsCategory(n, tg.Category); !v.ok() {
			t.Errorf("node %s: %s", n.ID, v.text)
		}
		if tg.IPVersion == 6 && !n.HasIPv6 {
			t.Errorf("node %s without IPv6 measures the IPv6 target %s", n.ID, tg.ID)
		}
		if tg.IPVersion == 4 && !n.HasIPv4 {
			t.Errorf("node %s without IPv4 measures the IPv4 target %s", n.ID, tg.ID)
		}
		if a.MeasurementType != pl.MeasurementType || !slices.Contains(tg.Protocols, string(a.MeasurementType)) {
			t.Errorf("type %s not offered by plan and target", a.MeasurementType)
		}
		if a.MeasurementType == protocol.TypeThroughput && (!set.AllowThroughput || !n.LocalLimits.AllowThroughput || !tg.IsAnchor) {
			t.Errorf("throughput needs the global switch, the operator's permission and an anchor")
		}
		if err := params.Validate(a.MeasurementType, a.Params, tg.IsAnchor); err != nil {
			t.Errorf("params of %s on %s invalid: %v", a.MeasurementType, tg.ID, err)
		}
		if a.Port != 0 {
			if !tg.IsAnchor && !slices.Contains(protocol.AllowedPorts[a.MeasurementType], a.Port) {
				t.Errorf("port %d not allowed for %s", a.Port, a.MeasurementType)
			}
			if !slices.Contains(tg.Ports, a.Port) && a.Port != 33434 {
				t.Errorf("port %d is not on the target's list %v", a.Port, tg.Ports)
			}
		}
		if a.IntervalSec < pl.IntervalSec || a.IntervalSec < params.MinIntervalSec(a.MeasurementType) {
			t.Errorf("interval %d s below plan (%d s) or protocol minimum", a.IntervalSec, pl.IntervalSec)
		}
		if a.IntervalSec > max(pl.IntervalSec, tg.Config[string(a.MeasurementType)].IntervalSec, params.MinIntervalSec(a.MeasurementType))*set.MaxStretchFactor && n.MinIntervalSec == 0 {
			t.Errorf("interval %d s stretched beyond factor %d", a.IntervalSec, set.MaxStretchFactor)
		}
		if a.TimeoutMs <= 0 || a.TimeoutMs > protocol.MaxTaskTimeoutMs {
			t.Errorf("timeout %d ms out of range", a.TimeoutMs)
		}
		if a.Bucket != pl.Bucket || a.Bucket == BucketDiagnostic {
			t.Errorf("bucket %q wrong for plan %q", a.Bucket, pl.Bucket)
		}
		if pl.MaxDistanceKm != nil && !a.Carried && tg.HasLocation && n.HasLocation && !tg.Anycast && tg.Scope != "global" && pl.Bucket != BucketSupraRegional {
			if d := geo.DistanceKm(n.Lat, n.Lon, tg.Lat, tg.Lon); d > float64(*pl.MaxDistanceKm)+1 {
				t.Errorf("node %s is %.0f km from %s, plan allows %d km", n.ID, d, tg.ID, *pl.MaxDistanceKm)
			}
		}
		if len(a.Reasons) == 0 {
			t.Errorf("assignment without reasons: %+v", a.Key())
		}
		for _, r := range a.Reasons {
			if r.Code == "" || strings.TrimSpace(r.Text) == "" {
				t.Errorf("empty reason in %+v", a.Key())
			}
		}

		cost := EstimateCost(a.MeasurementType, a.Params)
		u := nodeUsage[a.NodeID]
		if u == nil {
			u = &nodeUse{}
			nodeUsage[a.NodeID] = u
		}
		u.n++
		u.rpm += cost.PerMinute(a.IntervalSec)
		u.bytes += float64(cost.PerDay(a.IntervalSec))
		targetRPM[a.TargetID] += cost.PerMinute(a.IntervalSec)
		if targetNodes[a.TargetID] == nil {
			targetNodes[a.TargetID] = map[string]bool{}
		}
		targetNodes[a.TargetID][a.NodeID] = true
	}

	usable := 1 - set.BucketShares[BucketDiagnostic]
	for id, u := range nodeUsage {
		n := ix.nodes[id]
		if avail, _ := nodeAvailability(n, in.Now, grace); avail != availActive {
			continue // carried assignments are not re-budgeted
		}
		if float64(u.n) > float64(n.Budget.MaxAssignments)*usable+1e-6 {
			t.Errorf("node %s: %d assignments exceed %.1f (budget %d minus diagnostic reserve)", id, u.n, float64(n.Budget.MaxAssignments)*usable, n.Budget.MaxAssignments)
		}
		if u.rpm > n.Budget.MaxRequestsPerMin*usable+1e-6 {
			t.Errorf("node %s: %.2f requests/min exceed %.2f", id, u.rpm, n.Budget.MaxRequestsPerMin*usable)
		}
		if u.bytes > float64(n.Budget.MaxBytesPerDay)*usable+1 {
			t.Errorf("node %s: %.0f bytes/day exceed %.0f", id, u.bytes, float64(n.Budget.MaxBytesPerDay)*usable)
		}
		if u.n > protocol.MaxPlanTasks {
			t.Errorf("node %s: more than MaxPlanTasks", id)
		}
	}
	for id, rpm := range targetRPM {
		tg := ix.targets[id]
		if rpm > float64(tg.MaxRequestsPerMin)*(1-set.TargetDiagnosticReserve)+1e-6 {
			t.Errorf("target %s: %.2f requests/min exceed the budget %d (minus reserve)", id, rpm, tg.MaxRequestsPerMin)
		}
		if len(targetNodes[id]) > tg.MaxNodes {
			t.Errorf("target %s: %d nodes exceed max_nodes %d", id, len(targetNodes[id]), tg.MaxNodes)
		}
	}
}

func TestPlanStandardWorld(t *testing.T) {
	in := makeWorld(t, standardWorld)
	out := Plan(in)
	checkInvariants(t, &in, &out)
	if out.Stats.Assignments < 1000 {
		t.Fatalf("expected a substantial plan, got %d assignments", out.Stats.Assignments)
	}
	if out.Stats.Added != out.Stats.Assignments || out.Stats.Removed != 0 {
		t.Fatalf("first run: everything is added, got %+v", out.Stats)
	}
	if len(out.Diff.AffectedNodes) == 0 || out.Stats.NodesAffected != len(out.Diff.AffectedNodes) {
		t.Fatalf("affected nodes not reported")
	}
	t.Logf("stats: %+v", out.Stats)
}

// TestBudgetsNeverExceededProperty runs the invariants over random worlds of
// different shapes, including starved ones (few nodes, many targets).
func TestBudgetsNeverExceededProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 40; i++ {
		spec := worldSpec{
			Nodes: 1 + rng.Intn(180), Countries: 1 + rng.Intn(45), ASNs: 1 + rng.Intn(50),
			Targets: 1 + rng.Intn(120), Seed: int64(1000 + i),
		}
		t.Run(fmt.Sprintf("seed%d_n%d_t%d", spec.Seed, spec.Nodes, spec.Targets), func(t *testing.T) {
			in := makeWorld(t, spec)
			// Targets that must never be measured.
			for j := range in.Targets {
				switch j % 11 {
				case 3:
					in.Targets[j].Status = "pending_review"
				case 5:
					in.Targets[j].Enabled = false
				case 7:
					in.Targets[j].Host, in.Targets[j].ValidationStatus = "10.0.0.1", "failing"
				case 9:
					in.Targets[j].Status = "opted_out"
				}
			}
			// Tight budgets and shifted shares in some worlds.
			if i%3 == 0 {
				for j := range in.Targets {
					in.Targets[j].MaxRequestsPerMin = 1 + rng.Intn(6)
					in.Targets[j].MaxNodes = 1 + rng.Intn(6)
				}
			}
			if i%4 == 0 {
				in.Settings.BucketShares = map[string]float64{BucketRegional: 0.1, BucketGlobalReference: 0.6, BucketSupraRegional: 0.1, BucketDiagnostic: 0.2}
			}
			out := Plan(in)
			checkInvariants(t, &in, &out)

			// A second run on its own result changes nothing.
			in2 := in
			in2.Current = withIDs(out.Assignments)
			out2 := Plan(in2)
			checkInvariants(t, &in2, &out2)
			if d := out2.Diff; len(d.Added)+len(d.Removed)+len(d.Changed) != 0 {
				t.Errorf("second run is not stable: +%d -%d ~%d", len(d.Added), len(d.Removed), len(d.Changed))
			}
		})
	}
}

func TestCapabilityAndPermissionFiltering(t *testing.T) {
	plans := catalogPlans(t)
	base := func() Node {
		rng := rand.New(rand.NewSource(7))
		return makeNode(1, places[0], 64500, rng, worldSpec{AllCapable: true})
	}
	resolver := Target{
		ID: fakeID("0b0b", 1), Name: "resolver v4", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4,
		Scope: "global", Anycast: true, Protocols: []string{"dns", "ping", "traceroute"}, Ports: []int{53, 853},
		Priority: 80, MaxRequestsPerMin: 60, MaxNodes: 40, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	resolver6 := resolver
	resolver6.ID, resolver6.Host, resolver6.IPVersion = fakeID("0b0b", 2), "2001:db8::1", 6
	cloud := Target{
		ID: fakeID("0b0b", 3), Name: "cloud", Category: "cloud", Host: "svc.example.net", Scope: "regional",
		Country: "DE", Continent: "EU", Lat: 50.1, Lon: 8.7, HasLocation: true,
		Protocols: []string{"http", "tcp", "tls"}, Ports: []int{443},
		Priority: 60, MaxRequestsPerMin: 10, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	anchor := Target{
		ID: fakeID("0b0b", 4), Name: "anchor", Category: "anchor", Host: "anchor.example.net", Scope: "global",
		IsAnchor: true, Protocols: []string{"ping", "throughput"}, Ports: []int{443},
		Priority: 50, MaxRequestsPerMin: 30, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}
	targets := []Target{resolver, resolver6, cloud, anchor}
	throughputPlan := MeasurementPlan{
		ID: fakeID("0c0c", 99), Name: "Throughput", Status: "active", MeasurementType: protocol.TypeThroughput,
		Params: json.RawMessage(`{"direction":"download"}`), IntervalSec: 3600, TimeoutMs: 30000, Priority: 10,
		Bucket: BucketNodeToNode, TargetSelector: TargetSelector{Categories: []string{"anchor"}}, NodesPerTarget: 3,
	}

	has := func(out Output, typ protocol.MeasurementType, targetID string) bool {
		for _, a := range out.Assignments {
			if a.MeasurementType == typ && (targetID == "" || a.TargetID == targetID) {
				return true
			}
		}
		return false
	}
	cases := []struct {
		name     string
		mutate   func(n *Node, in *Input)
		wantNone []protocol.MeasurementType // types the node must not get at all
		wantSome []protocol.MeasurementType
		check    func(t *testing.T, out Output)
	}{
		{name: "fully capable node gets every built-in type",
			wantSome: []protocol.MeasurementType{protocol.TypePing, protocol.TypeDNS, protocol.TypeHTTP, protocol.TypeTCP, protocol.TypeTLS, protocol.TypeTraceroute},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "no ICMP: no ping, no traceroute",
			mutate: func(n *Node, _ *Input) {
				n.Capabilities.ICMP, n.Capabilities.ICMPRaw, n.Capabilities.ICMPDatagram = false, false, false
			},
			wantNone: []protocol.MeasurementType{protocol.TypePing, protocol.TypeTraceroute},
			wantSome: []protocol.MeasurementType{protocol.TypeDNS}},
		{name: "unprivileged ping sockets: ping yes, traceroute needs raw ICMP",
			mutate:   func(n *Node, _ *Input) { n.Capabilities.ICMPRaw = false },
			wantNone: []protocol.MeasurementType{protocol.TypeTraceroute},
			wantSome: []protocol.MeasurementType{protocol.TypePing}},
		{name: "module missing from capability types",
			mutate: func(n *Node, _ *Input) {
				n.Capabilities.Types = []protocol.MeasurementType{protocol.TypePing, protocol.TypeTCP}
			},
			wantNone: []protocol.MeasurementType{protocol.TypeDNS, protocol.TypeHTTP, protocol.TypeTLS, protocol.TypeTraceroute},
			wantSome: []protocol.MeasurementType{protocol.TypePing, protocol.TypeTCP}},
		{name: "no IPv6: nothing against the IPv6 target",
			mutate: func(n *Node, _ *Input) { n.HasIPv6, n.Capabilities.IPv6 = false, false },
			check: func(t *testing.T, out Output) {
				if has(out, "", resolver6.ID) {
					t.Error("IPv6 target assigned to a node without IPv6")
				}
				if !has(out, protocol.TypeDNS, resolver.ID) {
					t.Error("IPv4 target should still be measured")
				}
			}},
		{name: "operator allows only dns",
			mutate:   func(n *Node, _ *Input) { n.LocalLimits.AllowedTypes = []protocol.MeasurementType{protocol.TypeDNS} },
			wantNone: []protocol.MeasurementType{protocol.TypePing, protocol.TypeHTTP, protocol.TypeTCP, protocol.TypeTLS, protocol.TypeTraceroute},
			wantSome: []protocol.MeasurementType{protocol.TypeDNS}},
		{name: "operator denies the cloud category",
			mutate: func(n *Node, _ *Input) { n.LocalLimits.DeniedCategories = []string{"cloud"} },
			check: func(t *testing.T, out Output) {
				if has(out, "", cloud.ID) {
					t.Error("denied category assigned")
				}
			}},
		{name: "operator allows only the resolver category",
			mutate: func(n *Node, _ *Input) { n.LocalLimits.AllowedCategories = []string{"dns_resolver"} },
			check: func(t *testing.T, out Output) {
				if has(out, "", cloud.ID) || has(out, "", anchor.ID) {
					t.Error("category outside the operator's list assigned")
				}
			}},
		{name: "node policy denies a category and limits types",
			mutate: func(n *Node, _ *Input) {
				n.PolicyDeniedCategories = []string{"dns_resolver"}
				n.PolicyAllowedTypes = []protocol.MeasurementType{protocol.TypeHTTP, protocol.TypeTCP}
			},
			wantNone: []protocol.MeasurementType{protocol.TypeDNS, protocol.TypePing, protocol.TypeTLS},
			wantSome: []protocol.MeasurementType{protocol.TypeHTTP}},
		{name: "node-to-node only with the operator's permission",
			mutate: func(n *Node, _ *Input) { n.LocalLimits.AllowNodeToNode = false },
			check: func(t *testing.T, out Output) {
				if has(out, "", anchor.ID) {
					t.Error("anchor measured without node-to-node permission")
				}
			}},
		{name: "node-to-node with permission",
			check: func(t *testing.T, out Output) {
				if !has(out, protocol.TypePing, anchor.ID) {
					t.Error("anchor ping expected")
				}
			}},
		{name: "throughput stays off without the global switch, even with operator permission",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "throughput needs the operator's permission",
			mutate: func(_ *Node, in *Input) {
				in.Settings.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "throughput against an anchor with both switches",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput, n.LocalLimits.ThroughputMBDay = true, 100
				in.Settings.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantSome: []protocol.MeasurementType{protocol.TypeThroughput},
			check: func(t *testing.T, out Output) {
				for _, a := range out.Assignments {
					if a.MeasurementType == protocol.TypeThroughput && (a.IntervalSec < 21600 || a.Port != 443) {
						t.Errorf("throughput assignment every %d s on port %d, want at least 21600 s on 443", a.IntervalSec, a.Port)
					}
				}
			}},
		{name: "throughput needs a daily budget for one run",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput, n.LocalLimits.ThroughputMBDay = true, 10
				in.Settings.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "throughput without a reported budget",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput = true
				in.Settings.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "throughput never on a mobile network",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput, n.LocalLimits.ThroughputMBDay = true, 100
				n.NetworkType = string(protocol.NetMobile)
				in.Settings.AllowThroughput = true
				in.Plans = append(in.Plans, throughputPlan)
			},
			wantNone: []protocol.MeasurementType{protocol.TypeThroughput}},
		{name: "one throughput assignment per node",
			mutate: func(n *Node, in *Input) {
				n.LocalLimits.AllowThroughput, n.LocalLimits.ThroughputMBDay = true, 1000
				in.Settings.AllowThroughput = true
				upload := throughputPlan
				upload.ID, upload.Name, upload.Params = fakeID("0c0c", 98), "Throughput up", json.RawMessage(`{"direction":"upload"}`)
				in.Plans = append(in.Plans, throughputPlan, upload)
			},
			check: func(t *testing.T, out Output) {
				n := 0
				for _, a := range out.Assignments {
					if a.MeasurementType == protocol.TypeThroughput {
						n++
					}
				}
				if n != 1 {
					t.Errorf("throughput assignments = %d, want 1 (scheduler.throughput_per_node)", n)
				}
			}},
		{name: "plan min_trust keeps a reduced node out, reference work does not",
			mutate: func(n *Node, in *Input) {
				n.TrustLevel = "reduced"
				planByName(t, in.Plans, "Cloud regions, HTTPS").NodeSelector.MinTrust = "trusted"
				planByName(t, in.Plans, "Reference ping").NodeSelector.MinTrust = "trusted"
			},
			wantSome: []protocol.MeasurementType{protocol.TypeDNS, protocol.TypePing},
			wantNone: []protocol.MeasurementType{protocol.TypeHTTP}},
		{name: "offline node gets nothing", mutate: func(n *Node, _ *Input) { n.Status = "offline" }, check: expectEmpty},
		{name: "revoked node gets nothing", mutate: func(n *Node, _ *Input) { n.Status = "revoked" }, check: expectEmpty},
		{name: "revoked trust gets nothing", mutate: func(n *Node, _ *Input) { n.TrustLevel = "revoked" }, check: expectEmpty},
		{name: "retired node gets nothing", mutate: func(n *Node, _ *Input) { n.Status = "retired" }, check: expectEmpty},
		{name: "pending node without a heartbeat gets nothing", mutate: func(n *Node, _ *Input) { n.Status = "pending" }, check: expectEmpty},
		{name: "paused node gets nothing new", mutate: func(n *Node, _ *Input) { n.Paused = true }, check: expectEmpty},
		{name: "maintenance node gets nothing new", mutate: func(n *Node, _ *Input) { n.Status = "maintenance" }, check: expectEmpty},
		{name: "suspicious node gets nothing new", mutate: func(n *Node, _ *Input) { n.Health = "suspicious" }, check: expectEmpty},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := base()
			in := Input{Now: testNow, Settings: DefaultSettings(), Targets: slices.Clone(targets), Plans: slices.Clone(plans)}
			if tc.mutate != nil {
				tc.mutate(&n, &in)
			}
			in.Nodes = []Node{n}
			out := Plan(in)
			checkInvariants(t, &in, &out)
			for _, typ := range tc.wantNone {
				if has(out, typ, "") {
					t.Errorf("node must not get %s", typ)
				}
			}
			for _, typ := range tc.wantSome {
				if !has(out, typ, "") {
					t.Errorf("node should get %s", typ)
				}
			}
			if tc.check != nil {
				tc.check(t, out)
			}
		})
	}
}

func expectEmpty(t *testing.T, out Output) {
	t.Helper()
	if len(out.Assignments) != 0 {
		t.Errorf("expected no assignments, got %d", len(out.Assignments))
	}
}

func observers(out *Output, ix index, planID, targetID string) []*Node {
	var ns []*Node
	for i := range out.Assignments {
		a := &out.Assignments[i]
		if a.PlanID == planID && a.TargetID == targetID {
			ns = append(ns, ix.nodes[a.NodeID])
		}
	}
	return ns
}

func TestASNDiversityIsAchieved(t *testing.T) {
	spec := standardWorld
	spec.AllCapable = true
	in := makeWorld(t, spec)
	out := Plan(in)
	checkInvariants(t, &in, &out)
	ix := indexOf(&in)
	checked, limited, short := 0, 0, 0
	for pi := range in.Plans {
		pl := &in.Plans[pi]
		for ti := range in.Targets {
			obs := observers(&out, ix, pl.ID, in.Targets[ti].ID)
			if len(obs) == 0 {
				continue
			}
			tg := &in.Targets[ti]
			asns := map[int64]int{}
			for _, n := range obs {
				asns[n.ASN]++
			}
			// Every node is capable, so the networks a pair can draw from
			// are all 60, or for a plan with a distance limit the ones with
			// a node inside it. A network is used twice only when every
			// reachable network is already in.
			reachable := 60
			if pl.MaxDistanceKm != nil && pl.Bucket != BucketSupraRegional && !tg.Anycast {
				inRange := map[int64]bool{}
				for ni := range in.Nodes {
					n := &in.Nodes[ni]
					if geo.DistanceKm(n.Lat, n.Lon, tg.Lat, tg.Lon) <= float64(*pl.MaxDistanceKm) {
						inRange[n.ASN] = true
					}
				}
				reachable = len(inRange)
				limited++
			}
			if want := min(len(obs), reachable); len(asns) != want {
				t.Errorf("plan %q target %s: %d observers in %d ASNs, %d were possible", pl.Name, tg.ID, len(obs), len(asns), want)
			}
			if len(asns) < pl.MinDistinctASNs {
				short++
			}
			checked++
		}
	}
	if checked < 100 || limited < 50 {
		t.Fatalf("checked %d pairs, %d of them with a distance limit", checked, limited)
	}
	if out.Stats.PairsShortOfASNs != short {
		t.Fatalf("stats report %d pairs short of ASNs, counted %d", out.Stats.PairsShortOfASNs, short)
	}
}

func TestSameASNOnlyWhenNothingElseIsLeft(t *testing.T) {
	// Two networks, five nodes each, plan wants four observers: both networks
	// must be used before any is used twice, and the second pick in a
	// network is explained as such.
	in := makeWorld(t, worldSpec{Nodes: 10, Countries: 2, ASNs: 2, Targets: 0, Seed: 3, AllCapable: true})
	in.Targets = []Target{{
		ID: fakeID("0b0b", 1), Name: "resolver", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4, Scope: "global", Anycast: true,
		Protocols: []string{"dns"}, Ports: []int{53}, Priority: 80, MaxRequestsPerMin: 60, MaxNodes: 40, MinNodes: 1,
		Status: "approved", Enabled: true, ValidationStatus: "ok",
	}}
	udp := planByName(t, in.Plans, "Public resolvers, DNS over UDP")
	udp.NodesPerTarget = 4
	out := Plan(in)
	ix := indexOf(&in)
	obs := observers(&out, ix, udp.ID, in.Targets[0].ID)
	if len(obs) != 4 {
		t.Fatalf("want 4 observers, got %d", len(obs))
	}
	per := map[int64]int{}
	for _, n := range obs {
		per[n.ASN]++
	}
	if len(per) != 2 || per[64500] != 2 || per[64501] != 2 {
		t.Fatalf("want two observers per network, got %v", per)
	}
	dups := 0
	for _, a := range out.Assignments {
		for _, r := range a.Reasons {
			if r.Code == "same_network" {
				dups++
				if r.Weight >= 0 || !strings.Contains(r.Text, "no independent network was available") {
					t.Errorf("bad same_network reason: %+v", r)
				}
			}
		}
	}
	if dups != 2 {
		t.Fatalf("want 2 assignments marked as same network, got %d", dups)
	}
	if out.Stats.PairsShortOfASNs != 1 {
		t.Fatalf("the plan wants 6 distinct ASNs, 2 exist: want 1 short pair, got %d", out.Stats.PairsShortOfASNs)
	}
}

func TestRegionalTargetsAreObservedByNearbyNodes(t *testing.T) {
	spec := standardWorld
	spec.AllCapable = true
	in := makeWorld(t, spec)
	out := Plan(in)
	ix := indexOf(&in)
	https := planByName(t, in.Plans, "Cloud regions, HTTPS")
	var sum float64
	var count, targets int
	for ti := range in.Targets {
		tg := &in.Targets[ti]
		if tg.Category != "cloud" {
			continue
		}
		obs := observers(&out, ix, https.ID, tg.ID)
		if len(obs) == 0 {
			t.Errorf("cloud target %s in %s has no regional observers", tg.ID, tg.Country)
			continue
		}
		targets++
		for _, n := range obs {
			d := geo.DistanceKm(n.Lat, n.Lon, tg.Lat, tg.Lon)
			if d > float64(*https.MaxDistanceKm) {
				t.Errorf("observer %.0f km away, limit %d", d, *https.MaxDistanceKm)
			}
			sum += d
			count++
		}
	}
	mean := sum / float64(count)
	if targets < 50 || mean > 1500 {
		t.Fatalf("regional observers are not nearby: %d targets, mean distance %.0f km", targets, mean)
	}
	for _, a := range out.Assignments {
		if a.PlanID == https.ID {
			if a.DistanceKm == nil || a.Reasons[0].Code != "regional_coverage" && !hasReason(a, "regional_coverage") {
				t.Fatalf("regional assignment without distance or regional reason: %+v", a)
			}
		}
	}
	t.Logf("mean distance of regional observers: %.0f km over %d targets", mean, targets)
}

func hasReason(a Assignment, code string) bool {
	for _, r := range a.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func TestAnycastTargetsAreObservedFromSeveralContinents(t *testing.T) {
	spec := standardWorld
	spec.AllCapable = true
	in := makeWorld(t, spec)
	out := Plan(in)
	ix := indexOf(&in)
	udp := planByName(t, in.Plans, "Public resolvers, DNS over UDP")
	tcp := planByName(t, in.Plans, "Cloud regions, TCP connect")
	checked := 0
	for ti := range in.Targets {
		tg := &in.Targets[ti]
		var obs []*Node
		switch tg.Category {
		case "dns_resolver":
			obs = observers(&out, ix, udp.ID, tg.ID)
		case "cloud": // supra-regional plan: spread, not proximity
			obs = observers(&out, ix, tcp.ID, tg.ID)
		default:
			continue
		}
		conts, countries := map[string]bool{}, map[string]bool{}
		for _, n := range obs {
			conts[n.Continent] = true
			countries[n.Country] = true
		}
		// The world has six continents with nodes.
		if len(obs) >= 6 && len(conts) < 6 {
			t.Errorf("%s target %s: %d observers on only %d continents", tg.Category, tg.ID, len(obs), len(conts))
		}
		if len(countries) < len(obs)-1 {
			t.Errorf("%s target %s: %d observers in only %d countries", tg.Category, tg.ID, len(obs), len(countries))
		}
		checked++
	}
	if checked < 50 {
		t.Fatalf("only %d targets checked", checked)
	}
}

func TestStabilityAndSmallChanges(t *testing.T) {
	in := makeWorld(t, standardWorld)
	first := Plan(in)
	in.Current = withIDs(first.Assignments)

	second := Plan(in)
	if d := second.Diff; len(d.Added)+len(d.Removed)+len(d.Changed)+len(d.AffectedNodes) != 0 {
		t.Fatalf("same input, second run: +%d -%d ~%d, %d nodes affected", len(d.Added), len(d.Removed), len(d.Changed), len(d.AffectedNodes))
	}
	if second.Stats.Churn != 0 || second.Stats.Unchanged != second.Stats.Assignments {
		t.Fatalf("churn must be 0: %+v", second.Stats)
	}
	for _, a := range second.Assignments {
		if a.ID == "" {
			t.Fatal("existing assignments must keep their IDs")
		}
		if !a.Carried && !hasReason(a, "stability") {
			t.Fatalf("kept assignment without stability reason: %+v", a.Reasons)
		}
	}

	// One busy node leaves for good: only its work moves.
	perNode := map[string]int{}
	for _, a := range first.Assignments {
		perNode[a.NodeID]++
	}
	var victim string
	for id, n := range perNode {
		if victim == "" || n > perNode[victim] || (n == perNode[victim] && id < victim) {
			victim = id
		}
	}
	gone := in
	gone.Nodes = slices.Clone(in.Nodes)
	for i := range gone.Nodes {
		if gone.Nodes[i].ID == victim {
			gone.Nodes[i].Status, gone.Nodes[i].InactiveSince = "offline", testNow.Add(-24*time.Hour)
		}
	}
	third := Plan(gone)
	checkInvariants(t, &gone, &third)
	lost := perNode[victim]
	d := third.Diff
	if len(d.Removed) < lost {
		t.Fatalf("the node's %d assignments must be removed, got %d removals", lost, len(d.Removed))
	}
	if len(d.Removed) > 2*lost || len(d.Added) > 2*lost {
		t.Fatalf("losing one node with %d assignments caused +%d -%d", lost, len(d.Added), len(d.Removed))
	}
	if len(d.AffectedNodes) > 2*lost+1 || !slices.Contains(d.AffectedNodes, victim) {
		t.Fatalf("%d nodes affected by the loss of one node with %d assignments", len(d.AffectedNodes), lost)
	}
	t.Logf("node with %d assignments lost: +%d -%d ~%d, %d of %d nodes affected, churn %.4f",
		lost, len(d.Added), len(d.Removed), len(d.Changed), len(d.AffectedNodes), len(in.Nodes), third.Stats.Churn)

	// One new target: nothing existing moves.
	grown := in
	grown.Targets = append(slices.Clone(in.Targets), Target{
		ID: fakeID("0b0b", 9999), Name: "new resolver", Category: "dns_resolver", Host: "192.0.2.254", IPVersion: 4, Scope: "global", Anycast: true,
		Protocols: []string{"dns"}, Ports: []int{53}, Priority: 50, MaxRequestsPerMin: 20, MaxNodes: 20, MinNodes: 3,
		Status: "approved", Enabled: true, ValidationStatus: "ok",
	})
	fourth := Plan(grown)
	if d := fourth.Diff; len(d.Removed) != 0 || len(d.Changed) != 0 || len(d.Added) == 0 || len(d.Added) > 12 {
		t.Fatalf("a new target must only add its own observers: +%d -%d ~%d", len(d.Added), len(d.Removed), len(d.Changed))
	}
}

func TestDeterminism(t *testing.T) {
	in := makeWorld(t, standardWorld)
	a := Plan(in)
	b := Plan(in)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two runs on the same input differ")
	}
	// The order of the input rows must not matter.
	shuffled := in
	shuffled.Nodes, shuffled.Targets, shuffled.Plans = slices.Clone(in.Nodes), slices.Clone(in.Targets), slices.Clone(in.Plans)
	rng := rand.New(rand.NewSource(99))
	rng.Shuffle(len(shuffled.Nodes), func(i, j int) { shuffled.Nodes[i], shuffled.Nodes[j] = shuffled.Nodes[j], shuffled.Nodes[i] })
	rng.Shuffle(len(shuffled.Targets), func(i, j int) {
		shuffled.Targets[i], shuffled.Targets[j] = shuffled.Targets[j], shuffled.Targets[i]
	})
	rng.Shuffle(len(shuffled.Plans), func(i, j int) { shuffled.Plans[i], shuffled.Plans[j] = shuffled.Plans[j], shuffled.Plans[i] })
	c := Plan(shuffled)
	if !reflect.DeepEqual(a.Assignments, c.Assignments) {
		t.Fatal("the plan depends on the order of the input rows")
	}
	if !reflect.DeepEqual(a.Stats, c.Stats) {
		t.Fatalf("stats depend on input order:\n%+v\n%+v", a.Stats, c.Stats)
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatal("JSON of two runs differs")
	}
}

func TestExplanationTextsArePresent(t *testing.T) {
	spec := standardWorld
	in := makeWorld(t, spec)
	first := Plan(in)
	in.Current = withIDs(first.Assignments)
	out := Plan(in)
	wantPhrases := map[string]bool{
		"Target is within the regional coverage area (":        false,
		"Adds an independent network: no other observer in AS": false,
		"Node supports IPv6.":                                  false,
		"Node has sufficient remaining traffic budget.":        false,
		"Target priority is high.":                             false,
		"Kept for stability.":                                  false,
		"Adds a continent that does not observe this target":   false,
	}
	for _, a := range out.Assignments {
		if a.Carried {
			continue
		}
		if len(a.Reasons) < 2 {
			t.Fatalf("assignment with fewer than two reasons: %+v", a)
		}
		// Ordered by weight, with zero-weight notes at the end.
		for i := 1; i < len(a.Reasons); i++ {
			prev, cur := a.Reasons[i-1], a.Reasons[i]
			if cur.Weight > prev.Weight && prev.Code != "interval_stretched" && prev.Code != "budget_overflow" && cur.Code != "interval_stretched" && cur.Code != "budget_overflow" {
				t.Fatalf("reasons not ordered by weight: %+v", a.Reasons)
			}
		}
		for _, r := range a.Reasons {
			for phrase := range wantPhrases {
				if strings.Contains(r.Text, phrase) {
					wantPhrases[phrase] = true
				}
			}
			if strings.ContainsAny(r.Text, "–—") {
				t.Fatalf("reason text uses a dash as punctuation: %q", r.Text)
			}
		}
	}
	for phrase, found := range wantPhrases {
		if !found {
			t.Errorf("no assignment explains itself with %q", phrase)
		}
	}
}

func TestEmergencyStop(t *testing.T) {
	in := makeWorld(t, standardWorld)
	first := Plan(in)
	in.Current = withIDs(first.Assignments)
	in.Settings.EmergencyStop = true
	// Even a changed world must not change anything while the stop is on.
	in.Nodes = in.Nodes[:len(in.Nodes)/2]
	out := Plan(in)
	if out.Stats.Skipped != "emergency_stop" {
		t.Fatalf("want skipped=emergency_stop, got %+v", out.Stats)
	}
	if len(out.Assignments) != len(in.Current) {
		t.Fatalf("existing assignments must be left untouched: %d vs %d", len(out.Assignments), len(in.Current))
	}
	d := out.Diff
	if len(d.Added)+len(d.Removed)+len(d.Changed)+len(d.Refreshed)+len(d.AffectedNodes) != 0 {
		t.Fatalf("emergency stop must produce an empty diff: %+v", out.Stats)
	}
	// From an empty state nothing is assigned either.
	in.Current = nil
	if out := Plan(in); len(out.Assignments) != 0 || len(out.Diff.Added) != 0 {
		t.Fatal("emergency stop must not make assignments")
	}
	ex := ExplainPair(in, in.Nodes[0].ID, in.Targets[0].ID)
	if ex.Assigned || len(ex.Verdicts) != 1 || ex.Verdicts[0].Code != VerdictEmergencyStop {
		t.Fatalf("explain under emergency stop: %+v", ex)
	}
}

func TestTargetBudgetAndRateLimiting(t *testing.T) {
	// 40 capable nodes in 40 networks, one resolver. The UDP plan wants 12
	// observers every 120 s (6 requests/min), reference ping 12 every 60 s.
	mk := func(maxRPM, maxNodes int) (Input, *MeasurementPlan) {
		in := makeWorld(t, worldSpec{Nodes: 40, Countries: 20, ASNs: 40, Targets: 0, Seed: 5, AllCapable: true})
		in.Targets = []Target{{
			ID: fakeID("0b0b", 1), Name: "resolver", Category: "dns_resolver", Host: "192.0.2.1", IPVersion: 4, Scope: "global", Anycast: true,
			Protocols: []string{"dns"}, Ports: []int{53}, Priority: 80, MaxRequestsPerMin: maxRPM, MaxNodes: maxNodes, MinNodes: 5,
			Status: "approved", Enabled: true, ValidationStatus: "ok",
		}}
		return in, planByName(t, in.Plans, "Public resolvers, DNS over UDP")
	}
	t.Run("enough budget", func(t *testing.T) {
		in, _ := mk(60, 40)
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if len(out.Assignments) != 12 || out.Stats.RateLimited != 0 || out.Assignments[0].IntervalSec != 120 {
			t.Fatalf("want 12 observers at 120 s, got %d, rate limited %d", len(out.Assignments), out.Stats.RateLimited)
		}
		if u := out.Targets[0]; u.Nodes != 12 || u.RequestsPerMin != 6 || u.UnderObserved {
			t.Fatalf("target usage wrong: %+v", u)
		}
	})
	t.Run("tight budget stretches the interval instead of dropping observers", func(t *testing.T) {
		// 4 requests/min minus 10 % reserve = 3.6: 12 observers fit at 200 s,
		// rounded up to 210 s.
		in, _ := mk(4, 40)
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if len(out.Assignments) != 12 {
			t.Fatalf("want 12 observers, got %d", len(out.Assignments))
		}
		for _, a := range out.Assignments {
			if a.IntervalSec != 210 || !hasReason(a, "interval_stretched") {
				t.Fatalf("want 210 s with a stretch reason, got %d s %+v", a.IntervalSec, a.Reasons)
			}
		}
		if out.Stats.RateLimited != 0 || out.Stats.IntervalsStretched != 1 {
			t.Fatalf("stats: %+v", out.Stats)
		}
	})
	t.Run("very tight budget: best perspectives only, rest rate limited", func(t *testing.T) {
		// 1 request/min minus reserve = 0.9. At the largest stretch (480 s)
		// one observer costs 0.125/min: 7 fit, 5 are rate limited.
		in, plan := mk(1, 40)
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if len(out.Assignments) != 7 || out.Stats.RateLimited != 5 {
			t.Fatalf("want 7 observers and 5 rate limited, got %d and %d", len(out.Assignments), out.Stats.RateLimited)
		}
		if len(out.RateLimited) != 1 || out.RateLimited[0].Wanted != 12 || out.RateLimited[0].Granted != 7 ||
			out.RateLimited[0].Limit != "max_requests_per_min" || out.RateLimited[0].PlanID != plan.ID {
			t.Fatalf("rate limit event wrong: %+v", out.RateLimited)
		}
		for _, a := range out.Assignments {
			if a.IntervalSec != 480 {
				t.Fatalf("want 480 s, got %d", a.IntervalSec)
			}
		}
	})
	t.Run("max_nodes caps observers", func(t *testing.T) {
		in, _ := mk(60, 4)
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if len(out.Assignments) != 4 || out.Stats.RateLimited != 8 || out.RateLimited[0].Limit != "max_nodes" {
			t.Fatalf("want 4 observers and 8 rate limited by max_nodes, got %d, %+v", len(out.Assignments), out.RateLimited)
		}
		if !out.Targets[0].UnderObserved || out.Stats.TargetsBelowMin != 1 {
			t.Fatalf("4 observers with min_nodes 5 must raise the coverage warning: %+v", out.Targets[0])
		}
	})
	t.Run("max_nodes counts distinct nodes across plans", func(t *testing.T) {
		in, _ := mk(60, 12)
		in.Targets[0].Protocols = []string{"dns", "ping", "traceroute"}
		out := Plan(in)
		checkInvariants(t, &in, &out)
		nodes := map[string]bool{}
		for _, a := range out.Assignments {
			nodes[a.NodeID] = true
		}
		if len(nodes) != 12 {
			t.Fatalf("want exactly 12 distinct observers reused by all plans, got %d", len(nodes))
		}
		if len(out.Assignments) <= 12 {
			t.Fatalf("the other plans should reuse the observers, got %d assignments", len(out.Assignments))
		}
	})
}

func TestNodeBudgetAndBucketShares(t *testing.T) {
	// One node, many global targets and nothing else: the global bucket
	// (25 %) fills first, then the unused regional and supra-regional shares
	// flow over, and the diagnostic reserve stays free.
	in := makeWorld(t, worldSpec{Nodes: 1, Countries: 1, ASNs: 1, Targets: 0, Seed: 1, AllCapable: true})
	in.Nodes[0].Budget = Budget{MaxAssignments: 40, MaxRequestsPerMin: 1000, MaxBytesPerDay: 1 << 40}
	for i := 0; i < 60; i++ {
		in.Targets = append(in.Targets, Target{
			ID: fakeID("0b0b", i), Name: fmt.Sprintf("resolver %d", i), Category: "dns_resolver", Host: fmt.Sprintf("192.0.2.%d", i), IPVersion: 4,
			Scope: "global", Anycast: true, Protocols: []string{"dns"}, Ports: []int{53}, Priority: 50,
			MaxRequestsPerMin: 20, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
		})
	}
	out := Plan(in)
	checkInvariants(t, &in, &out)
	// 40 assignments, minus 10 % diagnostic reserve = 36.
	if len(out.Assignments) != 36 {
		t.Fatalf("want 36 assignments (40 minus the diagnostic reserve), got %d", len(out.Assignments))
	}
	overflow := 0
	for _, a := range out.Assignments {
		if hasReason(a, "budget_overflow") {
			overflow++
		}
	}
	// The global share is 25 % of 40 = 10, the other 26 overflow.
	if overflow != 26 || out.Stats.Overflow != 26 {
		t.Fatalf("want 26 overflow assignments, got %d (stats %d)", overflow, out.Stats.Overflow)
	}
	u := out.Nodes[0]
	if u.Assignments != 36 || u.BudgetUsed != 0.9 || !slices.Contains(u.Exhausted, "assignments") {
		t.Fatalf("node usage wrong: %+v", u)
	}

	// With competing regional work the global bucket stays within its share.
	for i := 0; i < 60; i++ {
		in.Targets = append(in.Targets, Target{
			ID: fakeID("0b0c", i), Name: fmt.Sprintf("cloud %d", i), Category: "cloud", Host: fmt.Sprintf("svc%d.example.net", i),
			Scope: "regional", Country: in.Nodes[0].Country, Continent: in.Nodes[0].Continent, Lat: in.Nodes[0].Lat, Lon: in.Nodes[0].Lon, HasLocation: true,
			Protocols: []string{"http", "tcp"}, Ports: []int{443}, Priority: 50,
			MaxRequestsPerMin: 10, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
		})
	}
	out = Plan(in)
	checkInvariants(t, &in, &out)
	by := out.Nodes[0].ByBucket
	// Shares of 40 assignments: 16 regional, 10 global, 8 supra-regional,
	// 2 node-to-node, 4 diagnostic. Node-to-node has no work here, so its 2
	// flow to another bucket. The diagnostic 4 stay free.
	if by[BucketRegional] < 16 || by[BucketGlobalReference] < 10 || by[BucketSupraRegional] < 8 || by[BucketDiagnostic] != 0 {
		t.Fatalf("want at least 16 regional, 10 global and 8 supra-regional, got %v", by)
	}
	if out.Nodes[0].Assignments != 36 || out.Stats.Overflow != 2 {
		t.Fatalf("want 36 in total with 2 from overflow, got %d and %d", out.Nodes[0].Assignments, out.Stats.Overflow)
	}

	// Requests per minute and bytes per day bind as well.
	t.Run("request budget", func(t *testing.T) {
		in := in
		in.Nodes = slices.Clone(in.Nodes)
		in.Nodes[0].Budget = Budget{MaxAssignments: 500, MaxRequestsPerMin: 4, MaxBytesPerDay: 1 << 40}
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if got := out.Nodes[0].RequestsPerMin; got > 3.6+1e-9 || got < 3.0 {
			t.Fatalf("want close to 3.6 requests/min (4 minus reserve), got %.3f", got)
		}
	})
	t.Run("traffic budget", func(t *testing.T) {
		in := in
		in.Nodes = slices.Clone(in.Nodes)
		in.Nodes[0].Budget = EffectiveBudget(DefaultSettings().ProfileBudgets["balanced"], nil, protocol.LocalLimits{MaxTrafficMBDay: 5})
		out := Plan(in)
		checkInvariants(t, &in, &out)
		if got := out.Nodes[0].BytesPerDay; got > int64(0.9*5*(1<<20)) || got < 3<<20 {
			t.Fatalf("want close to 4.5 MB/day, got %d", got)
		}
		stretched := false
		for _, a := range out.Assignments {
			stretched = stretched || hasReason(a, "interval_stretched")
		}
		if !stretched {
			t.Fatal("a node with a tight traffic budget should get stretched intervals")
		}
	})
}

func TestEffectiveBudget(t *testing.T) {
	profile := Budget{MaxAssignments: 120, MaxRequestsPerMin: 60, MaxBytesPerDay: 250 << 20}
	cases := []struct {
		name   string
		policy *Budget
		local  protocol.LocalLimits
		want   Budget
	}{
		{"profile only", nil, protocol.LocalLimits{}, profile},
		{"local requests per second", nil, protocol.LocalLimits{MaxRequestsPerSec: 0.5}, Budget{120, 30, 250 << 20}},
		{"local traffic per day", nil, protocol.LocalLimits{MaxTrafficMBDay: 100}, Budget{120, 60, 100 << 20}},
		{"local traffic per hour wins when smaller", nil, protocol.LocalLimits{MaxTrafficMBDay: 100, MaxTrafficMBHour: 2}, Budget{120, 60, 48 << 20}},
		{"local traffic per month", nil, protocol.LocalLimits{MaxTrafficMBMonth: 600}, Budget{120, 60, 20 << 20}},
		{"policy lowers", &Budget{MaxAssignments: 50, MaxRequestsPerMin: 10}, protocol.LocalLimits{}, Budget{50, 10, 250 << 20}},
		{"policy cannot raise", &Budget{MaxAssignments: 5000, MaxRequestsPerMin: 9000, MaxBytesPerDay: 1 << 40}, protocol.LocalLimits{}, profile},
		{"local limits win over a generous policy", &Budget{MaxRequestsPerMin: 50}, protocol.LocalLimits{MaxRequestsPerSec: 0.1}, Budget{120, 6, 250 << 20}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveBudget(profile, tc.policy, tc.local); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := EffectiveBudget(Budget{MaxAssignments: 9999, MaxRequestsPerMin: 1, MaxBytesPerDay: 1}, nil, protocol.LocalLimits{}); got.MaxAssignments != protocol.MaxPlanTasks {
		t.Fatalf("assignments must be capped at MaxPlanTasks, got %d", got.MaxAssignments)
	}
}

func TestIntervals(t *testing.T) {
	in := makeWorld(t, standardWorld)
	// A target asks for a slower DNS rate and (wrongly) a faster ping rate.
	var resolver *Target
	for i := range in.Targets {
		if in.Targets[i].Category == "dns_resolver" {
			resolver = &in.Targets[i]
			break
		}
	}
	resolver.Config = map[string]TypeConfig{"dns": {IntervalSec: 600}, "ping": {IntervalSec: 30}, "traceroute": {IntervalSec: 60}}
	// A node policy sets a floor.
	in.Nodes[0].MinIntervalSec = 900
	in.Nodes[0].Status, in.Nodes[0].TrustLevel, in.Nodes[0].Paused = "online", "trusted", false
	out := Plan(in)
	checkInvariants(t, &in, &out)
	ix := indexOf(&in)
	seenTypes := map[protocol.MeasurementType]bool{}
	for _, a := range out.Assignments {
		pl := ix.plans[a.PlanID]
		if a.TargetID == resolver.ID {
			seenTypes[a.MeasurementType] = true
			switch a.MeasurementType {
			case protocol.TypeDNS:
				if a.IntervalSec < 600 {
					t.Errorf("target asked for 600 s, got %d", a.IntervalSec)
				}
			case protocol.TypePing:
				if a.IntervalSec < pl.IntervalSec {
					t.Errorf("a target must not shorten the plan interval: %d < %d", a.IntervalSec, pl.IntervalSec)
				}
			case protocol.TypeTraceroute:
				if a.IntervalSec < 1800 {
					t.Errorf("traceroute plan interval is 1800 s, got %d", a.IntervalSec)
				}
			}
		}
		if a.NodeID == in.Nodes[0].ID && a.IntervalSec < 900 {
			t.Errorf("node policy floor of 900 s ignored: %d s", a.IntervalSec)
		}
		if a.MeasurementType == protocol.TypeTraceroute && a.IntervalSec < protocol.MinTracerouteInterval {
			t.Errorf("traceroute below the protocol minimum")
		}
	}
	if !seenTypes[protocol.TypeDNS] || !seenTypes[protocol.TypePing] {
		t.Fatalf("resolver not measured: %v", seenTypes)
	}

	// A plan below the protocol minimum is lifted to it.
	fast := Input{Now: testNow, Settings: DefaultSettings(), Nodes: in.Nodes[:20], Targets: []Target{*resolver}, Plans: []MeasurementPlan{{
		ID: fakeID("0c0c", 1), Name: "too fast", Status: "active", MeasurementType: protocol.TypeTraceroute, IntervalSec: 10, TimeoutMs: 999999,
		Bucket: BucketGlobalReference, NodesPerTarget: 3, Priority: 50,
	}}}
	fast.Targets[0].Config = nil
	for _, a := range Plan(fast).Assignments {
		if a.IntervalSec != protocol.MinTracerouteInterval || a.TimeoutMs != protocol.MaxTaskTimeoutMs {
			t.Fatalf("want interval %d and timeout %d, got %d and %d", protocol.MinTracerouteInterval, protocol.MaxTaskTimeoutMs, a.IntervalSec, a.TimeoutMs)
		}
	}
}

func TestOfflineGracePeriod(t *testing.T) {
	spec := worldSpec{Nodes: 30, Countries: 10, ASNs: 30, Targets: 20, Seed: 11, AllCapable: true}
	in := makeWorld(t, spec)
	first := Plan(in)
	in.Current = withIDs(first.Assignments)
	victim := first.Assignments[0].NodeID
	had := 0
	for _, a := range first.Assignments {
		if a.NodeID == victim {
			had++
		}
	}
	setOffline := func(since time.Time) Input {
		cp := in
		cp.Nodes = slices.Clone(in.Nodes)
		for i := range cp.Nodes {
			if cp.Nodes[i].ID == victim {
				cp.Nodes[i].Status, cp.Nodes[i].InactiveSince = "offline", since
			}
		}
		return cp
	}

	within := setOffline(testNow.Add(-10 * time.Minute))
	out := Plan(within)
	checkInvariants(t, &within, &out)
	if d := out.Diff; len(d.Added)+len(d.Removed)+len(d.Changed)+len(d.AffectedNodes) != 0 {
		t.Fatalf("inside the grace period nothing may change: +%d -%d ~%d", len(d.Added), len(d.Removed), len(d.Changed))
	}
	carried := 0
	for _, a := range out.Assignments {
		if a.NodeID == victim {
			if !a.Carried || a.Reasons[0].Code != "carried" {
				t.Fatalf("assignment of the offline node must be carried: %+v", a)
			}
			carried++
		}
	}
	if carried != had || out.Stats.Carried != had {
		t.Fatalf("want %d carried assignments, got %d", had, carried)
	}

	after := setOffline(testNow.Add(-31 * time.Minute))
	out = Plan(after)
	checkInvariants(t, &after, &out)
	for _, a := range out.Assignments {
		if a.NodeID == victim {
			t.Fatal("after the grace period the node must lose its assignments")
		}
	}
	if len(out.Diff.Removed) != had || len(out.Diff.Added) != had {
		t.Fatalf("want %d removed and %d reassigned, got -%d +%d", had, had, len(out.Diff.Removed), len(out.Diff.Added))
	}

	// A longer grace period keeps them.
	after.Settings.OfflineGraceSec = 3600
	if out := Plan(after); len(out.Diff.Removed) != 0 {
		t.Fatalf("grace period setting ignored: %d removed", len(out.Diff.Removed))
	}
}

func TestIPv6TargetsWantIPv6Observers(t *testing.T) {
	// Half of the nodes have IPv6. A dual-stack hostname target prefers them,
	// an IPv6 literal target requires them.
	in := makeWorld(t, worldSpec{Nodes: 60, Countries: 30, ASNs: 60, Targets: 0, Seed: 21, AllCapable: true})
	for i := range in.Nodes {
		if i%2 == 0 {
			in.Nodes[i].HasIPv6, in.Nodes[i].Capabilities.IPv6 = false, false
		}
	}
	in.Targets = []Target{
		{ID: fakeID("0b0b", 1), Name: "dual stack", Category: "cdn", Host: "trace.example.net", Scope: "global", Anycast: true, Tags: []string{"dual_stack"},
			Protocols: []string{"http"}, Ports: []int{443}, Priority: 50, MaxRequestsPerMin: 20, MaxNodes: 30, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok"},
		{ID: fakeID("0b0b", 2), Name: "v6 literal", Category: "dns_resolver", Host: "2001:db8::53", IPVersion: 6, Scope: "global", Anycast: true,
			Protocols: []string{"dns"}, Ports: []int{53}, Priority: 50, MaxRequestsPerMin: 20, MaxNodes: 30, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok"},
	}
	out := Plan(in)
	checkInvariants(t, &in, &out)
	ix := indexOf(&in)
	v6, total := 0, 0
	for _, a := range out.Assignments {
		n := ix.nodes[a.NodeID]
		if a.TargetID == in.Targets[1].ID && !n.HasIPv6 {
			t.Fatal("IPv6 literal measured by a node without IPv6")
		}
		if a.TargetID == in.Targets[0].ID {
			total++
			if n.HasIPv6 {
				v6++
				if !hasReason(a, "ipv6_capable") {
					t.Fatalf("missing IPv6 reason: %+v", a.Reasons)
				}
			}
		}
	}
	if total == 0 || v6 < total*3/4 {
		t.Fatalf("dual-stack target: %d of %d observers have IPv6, want a clear majority", v6, total)
	}
}

func TestLatencySignalIsOptional(t *testing.T) {
	// Two candidate networks at the same distance: the one with a measured
	// low latency to the target wins the single slot.
	in := Input{Now: testNow, Settings: DefaultSettings()}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 2; i++ {
		n := makeNode(i, place{"DE", "EU", 50, 8}, int64(64500+i), rng, worldSpec{AllCapable: true})
		n.Lat, n.Lon, n.TrustScore, n.ErrorRate = 50, 8+float64(i)*0.001, 90, 0
		in.Nodes = append(in.Nodes, n)
	}
	in.Targets = []Target{{
		ID: fakeID("0b0b", 1), Name: "cloud", Category: "cloud", Host: "svc.example.net", Scope: "regional", Country: "DE", Continent: "EU",
		Lat: 52, Lon: 13, HasLocation: true, Protocols: []string{"tcp"}, Ports: []int{443}, Priority: 50,
		MaxRequestsPerMin: 10, MaxNodes: 20, MinNodes: 1, Status: "approved", Enabled: true, ValidationStatus: "ok",
	}}
	in.Plans = []MeasurementPlan{{
		ID: fakeID("0c0c", 1), Name: "tcp", Status: "active", MeasurementType: protocol.TypeTCP, IntervalSec: 300, TimeoutMs: 5000,
		Bucket: BucketRegional, NodesPerTarget: 1, Priority: 50,
	}}
	without := Plan(in)
	if len(without.Assignments) != 1 {
		t.Fatalf("want one assignment, got %d", len(without.Assignments))
	}
	other := in.Nodes[0]
	if without.Assignments[0].NodeID == other.ID {
		other = in.Nodes[1]
	}
	in.LatencyMs = map[LatencyKey]float32{
		{ASN: other.ASN, TargetID: in.Targets[0].ID}:                                   4,
		{ASN: without.Assignments[0].NodeID2ASN(in.Nodes), TargetID: in.Targets[0].ID}: 140,
	}
	with := Plan(in)
	if with.Assignments[0].NodeID != other.ID {
		t.Fatal("the measured latency should move the choice to the closer network")
	}
	if !hasReason(with.Assignments[0], "low_latency") {
		t.Fatalf("missing latency reason: %+v", with.Assignments[0].Reasons)
	}
}

// NodeID2ASN is a test helper: the ASN of the assignment's node.
func (a Assignment) NodeID2ASN(nodes []Node) int64 {
	for _, n := range nodes {
		if n.ID == a.NodeID {
			return n.ASN
		}
	}
	return 0
}

func TestWarningsForBrokenPlans(t *testing.T) {
	in := makeWorld(t, worldSpec{Nodes: 20, Countries: 5, ASNs: 10, Targets: 30, Seed: 2})
	in.Plans = append(in.Plans,
		MeasurementPlan{ID: fakeID("0c0c", 90), Name: "diag", Status: "active", MeasurementType: protocol.TypePing, IntervalSec: 60, Bucket: BucketDiagnostic, NodesPerTarget: 3},
		MeasurementPlan{ID: fakeID("0c0c", 91), Name: "bad type", Status: "active", MeasurementType: "shell", IntervalSec: 60, Bucket: BucketRegional, NodesPerTarget: 3},
		MeasurementPlan{ID: fakeID("0c0c", 92), Name: "bad params", Status: "active", MeasurementType: protocol.TypeDNS, Params: json.RawMessage(`{"qname":"example.com","exec":"rm"}`), IntervalSec: 60, Bucket: BucketGlobalReference, NodesPerTarget: 3},
		MeasurementPlan{ID: fakeID("0c0c", 93), Name: "draft", Status: "draft", MeasurementType: protocol.TypePing, IntervalSec: 60, Bucket: BucketRegional, NodesPerTarget: 3},
	)
	out := Plan(in)
	checkInvariants(t, &in, &out)
	joined := strings.Join(out.Warnings, "\n")
	for _, want := range []string{`Plan "diag"`, `Plan "bad type"`, `Plan "bad params"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning for %s in:\n%s", want, joined)
		}
	}
	for _, a := range out.Assignments {
		if a.PlanID >= fakeID("0c0c", 90) {
			t.Fatalf("broken or inactive plan produced an assignment: %+v", a.Key())
		}
	}
}
