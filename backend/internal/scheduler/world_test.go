package scheduler

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/catalog"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Synthetic worlds for planner tests. Everything is derived from a seed, so a
// failing case can be reproduced.

type place struct {
	code, continent string
	lat, lon        float64
}

// Rough country centres. Test data only, not the country dataset of the
// product (that one lives in internal/geo).
var places = []place{
	{"DE", "EU", 51, 10}, {"FR", "EU", 46, 2}, {"GB", "EU", 54, -2}, {"NL", "EU", 52, 5}, {"ES", "EU", 40, -4},
	{"IT", "EU", 42, 12}, {"PL", "EU", 52, 19}, {"SE", "EU", 62, 15}, {"CH", "EU", 47, 8}, {"AT", "EU", 47, 14},
	{"FI", "EU", 64, 26}, {"RO", "EU", 46, 25}, {"US", "NA", 39, -98}, {"CA", "NA", 56, -106}, {"MX", "NA", 23, -102},
	{"BR", "SA", -10, -55}, {"AR", "SA", -34, -64}, {"CL", "SA", -30, -71}, {"CO", "SA", 4, -72}, {"PE", "SA", -10, -76},
	{"JP", "AS", 36, 138}, {"IN", "AS", 21, 78}, {"SG", "AS", 1.3, 103.8}, {"KR", "AS", 36, 128}, {"ID", "AS", -2, 118},
	{"TH", "AS", 15, 101}, {"VN", "AS", 16, 108}, {"TR", "AS", 39, 35}, {"AE", "AS", 24, 54}, {"IL", "AS", 31, 35},
	{"HK", "AS", 22.3, 114.2}, {"TW", "AS", 23.7, 121}, {"AU", "OC", -25, 134}, {"NZ", "OC", -41, 174}, {"ZA", "AF", -29, 24},
	{"NG", "AF", 9, 8}, {"KE", "AF", 0, 38}, {"EG", "AF", 27, 30}, {"MA", "AF", 32, -6}, {"GH", "AF", 8, -1},
	{"PT", "EU", 39.5, -8}, {"IE", "EU", 53, -8}, {"NO", "EU", 62, 10}, {"DK", "EU", 56, 10}, {"CZ", "EU", 49.8, 15.5},
}

type worldSpec struct {
	Nodes, Countries, ASNs, Targets int
	Seed                            int64
	// AllCapable gives every node every capability, a trusted level and a
	// large budget. Used where a test is about selection, not filtering.
	AllCapable bool
}

var testNow = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func fakeID(kind string, i int) string {
	return fmt.Sprintf("%s0000-0000-7000-8000-%012d", kind, i)
}

func fullCapabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Types: append([]protocol.MeasurementType(nil), protocol.AllTypes...),
		IPv4:  true, IPv6: true, ICMP: true, ICMPRaw: true, ICMPDatagram: true,
		TCP: true, UDP: true, QUIC: true, DNS: true, Traceroute: true, TracerouteTCP: true,
		CPUCores: 2, MemoryMB: 1024,
	}
}

func makeNode(i int, pl place, asn int64, rng *rand.Rand, spec worldSpec) Node {
	set := DefaultSettings()
	n := Node{
		ID:   fakeID("0a0a", i),
		Name: fmt.Sprintf("%s-X-%03d", pl.code, i),

		Status: "online", Health: "ok", TrustLevel: "trusted", TrustScore: 60 + float64(rng.Intn(40)),
		Role: "probe", Country: pl.code, Continent: pl.continent,
		Lat: pl.lat + rng.Float64()*6 - 3, Lon: pl.lon + rng.Float64()*6 - 3, HasLocation: true,
		ASN: asn, NetworkType: []string{"DC", "DC", "RES", "RES", "RES", "MOB", "ENT", "EDU"}[rng.Intn(8)],
		Subnet:  fmt.Sprintf("198.%d.%d.0/24", 18+i%2, i%250),
		HasIPv4: true, HasIPv6: true,
		Capabilities: fullCapabilities(),
		LocalLimits:  protocol.LocalLimits{AllowNodeToNode: true},
		Profile:      "balanced",
		ErrorRate:    float64(rng.Intn(10)) / 100, Uptime: 0.9,
	}
	if spec.AllCapable {
		n.Profile = "high_performance"
		n.Budget = set.ProfileBudgets[n.Profile]
		return n
	}
	switch rng.Intn(10) {
	case 0:
		n.Profile = "minimal"
	case 1, 2:
		n.Profile = "high_performance"
	}
	if rng.Intn(4) == 0 { // no IPv6
		n.HasIPv6, n.Capabilities.IPv6 = false, false
	}
	if rng.Intn(5) == 0 { // unprivileged: no raw ICMP, no traceroute
		n.Capabilities.ICMPRaw, n.Capabilities.Traceroute, n.Capabilities.TracerouteTCP = false, false, false
	}
	if rng.Intn(12) == 0 { // no ICMP at all
		n.Capabilities.ICMP, n.Capabilities.ICMPRaw, n.Capabilities.ICMPDatagram = false, false, false
		n.Capabilities.Traceroute = false
	}
	if rng.Intn(15) == 0 { // operator only allows a few types
		n.LocalLimits.AllowedTypes = []protocol.MeasurementType{protocol.TypeDNS, protocol.TypeHTTP, protocol.TypeTCP}
	}
	if rng.Intn(15) == 0 {
		n.LocalLimits.DeniedCategories = []string{"cloud"}
	}
	if rng.Intn(20) == 0 {
		n.LocalLimits.MaxTrafficMBDay = 20
	}
	switch rng.Intn(40) {
	case 0:
		n.Status, n.InactiveSince = "offline", testNow.Add(-5*time.Minute)
	case 1:
		n.Status, n.InactiveSince = "offline", testNow.Add(-3*time.Hour)
	case 2:
		n.Status, n.TrustLevel = "quarantined", "quarantined"
	case 3:
		n.Paused = true
	case 4:
		n.TrustLevel = "pending"
	case 5:
		n.Status = "retired"
	}
	n.Budget = EffectiveBudget(set.ProfileBudgets[n.Profile], nil, n.LocalLimits)
	return n
}

func makeTarget(i int, rng *rand.Rand, countries []place) Target {
	t := Target{
		ID: fakeID("0b0b", i), Slug: fmt.Sprintf("target-%d", i), Name: fmt.Sprintf("Target %d", i),
		Status: "approved", Enabled: true, ValidationStatus: "ok",
		Priority: 40 + rng.Intn(50), MinNodes: 3,
	}
	switch k := rng.Intn(20); {
	case k < 4: // anycast resolver, one address family per target
		t.Category, t.Scope, t.Anycast = "dns_resolver", "global", true
		t.IPVersion = 4 + 2*(i%2)
		t.Host = fmt.Sprintf("192.0.2.%d", i%250)
		t.Protocols, t.Ports = []string{"dns", "ping", "traceroute"}, []int{53, 853}
		t.Config = map[string]TypeConfig{"dns": {Params: json.RawMessage(`{"tls_server_name":"dns.example.net"}`), IntervalSec: 120}}
		t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes = 60, 40, 5
	case k < 6:
		t.Category, t.Scope, t.Anycast = "dns_root", "global", true
		t.IPVersion = 4 + 2*(i%2)
		t.Host = fmt.Sprintf("192.0.2.%d", i%250)
		t.Protocols, t.Ports = []string{"dns", "ping", "traceroute"}, []int{53}
		t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes = 30, 30, 5
	case k < 7:
		t.Category, t.Scope, t.Anycast = "ntp", "global", true
		t.Host = fmt.Sprintf("time%d.example.net", i)
		t.Protocols, t.Ports = []string{"ntp"}, []int{123}
		t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes = 4, 8, 2
	case k < 8:
		t.Category, t.Scope, t.Anycast = "cdn", "global", true
		t.Host = fmt.Sprintf("trace%d.example.net", i)
		t.Protocols, t.Ports = []string{"http", "tls", "traceroute"}, []int{443}
		t.Tags = []string{"dual_stack"}
		t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes = 20, 30, 5
	default: // cloud region
		pl := countries[rng.Intn(len(countries))]
		t.Category, t.Scope = "cloud", "regional"
		t.Host = fmt.Sprintf("svc.region%d.example.net", i)
		t.Country, t.Continent = pl.code, pl.continent
		t.Lat, t.Lon, t.HasLocation = pl.lat+rng.Float64()*2-1, pl.lon+rng.Float64()*2-1, true
		t.Protocols, t.Ports = []string{"http", "tcp", "tls"}, []int{443}
		t.Config = map[string]TypeConfig{"http": {Params: json.RawMessage(`{"path":"/","expect_status":[200,403]}`)}}
		t.MaxRequestsPerMin, t.MaxNodes, t.MinNodes = 10, 20, 3
	}
	return t
}

// catalogPlans converts the built-in plans (catalog/plans.yaml) into planner
// input, so the tests plan with what the product ships.
func catalogPlans(tb testing.TB) []MeasurementPlan {
	tb.Helper()
	raw, err := os.ReadFile("../registry/catalog/plans.yaml")
	if err != nil {
		tb.Fatal(err)
	}
	cat, err := catalog.Parse(fstest.MapFS{"c/plans.yaml": {Data: raw}}, "c")
	if err != nil {
		tb.Fatal(err)
	}
	plans := make([]MeasurementPlan, 0, len(cat.Plans))
	for i, cp := range cat.Plans {
		plans = append(plans, MeasurementPlan{
			ID: fakeID("0c0c", i), Name: cp.Name, Status: cp.Status,
			MeasurementType: protocol.MeasurementType(cp.MeasurementType), Params: cp.RawParams(),
			IntervalSec: cp.IntervalSec, TimeoutMs: cp.TimeoutMs, Priority: cp.Priority, Bucket: cp.Bucket,
			TargetSelector: TargetSelector{Categories: cp.TargetSelector.Categories, Tags: cp.TargetSelector.Tags, Countries: cp.TargetSelector.Countries},
			NodeSelector: NodeSelector{
				Countries: cp.NodeSelector.Countries, NetworkTypes: cp.NodeSelector.NetworkTypes,
				MinTrust: cp.NodeSelector.MinTrust, RequireIPv6: cp.NodeSelector.RequireIPv6,
			},
			NodesPerTarget: cp.NodesPerTarget, MinDistinctASNs: cp.MinDistinctASNs, MaxDistanceKm: cp.MaxDistanceKm,
			IPVersions: cp.IPVersions, BuiltIn: true,
		})
	}
	return plans
}

func planByName(tb testing.TB, plans []MeasurementPlan, name string) *MeasurementPlan {
	tb.Helper()
	for i := range plans {
		if plans[i].Name == name {
			return &plans[i]
		}
	}
	tb.Fatalf("plan %q not found", name)
	return nil
}

func makeWorld(tb testing.TB, spec worldSpec) Input {
	tb.Helper()
	rng := rand.New(rand.NewSource(spec.Seed))
	if spec.Countries > len(places) {
		spec.Countries = len(places)
	}
	countries := places[:spec.Countries]
	// Every ASN lives in one country, like most access networks.
	type as struct {
		asn int64
		pl  place
	}
	asns := make([]as, spec.ASNs)
	for i := range asns {
		asns[i] = as{asn: int64(64500 + i), pl: countries[i%len(countries)]}
	}
	in := Input{Now: testNow, Settings: DefaultSettings(), Plans: catalogPlans(tb)}
	for i := 0; i < spec.Nodes; i++ {
		a := asns[rng.Intn(len(asns))]
		in.Nodes = append(in.Nodes, makeNode(i, a.pl, a.asn, rng, spec))
	}
	for i := 0; i < spec.Targets; i++ {
		in.Targets = append(in.Targets, makeTarget(i, rng, countries))
	}
	return in
}

// withIDs gives planned assignments the IDs the store would give them, so the
// output of one run can be the "current" input of the next.
func withIDs(as []Assignment) []Assignment {
	out := make([]Assignment, len(as))
	copy(out, as)
	for i := range out {
		if out[i].ID == "" {
			out[i].ID = fakeID("0d0d", i)
		}
	}
	return out
}
