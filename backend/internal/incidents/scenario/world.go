// Package scenario writes a small synthetic world into PostgreSQL and
// synthetic measurements into ClickHouse, so that the detectors and the
// correlator can be run against known situations with an injected clock.
//
// Nothing in here reads the wall clock: every timestamp is a parameter. All
// randomness is derived from a hash of the seed, the node, the target, the
// measurement type, the IP version and the timestamp, so two runs with the
// same seed produce the same rows no matter in which order or in how many
// calls they are written.
//
// ClickHouse applies the TTLs of the schema against its own clock. A test
// that uses timestamps far from the real present must call FreezeTTL first,
// or its rows can disappear in a background merge.
package scenario

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"net/netip"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Node is one measurement node of the world. Fields can be changed between
// NewWorld and Seed.
type Node struct {
	ID          uuid.UUID
	Name        string
	PublicID    string
	Country     string
	Continent   string
	ASN         uint32
	ASName      string
	City        string
	Location    string // location code of the name, e.g. FRA
	IPv4        netip.Addr
	IPv6        netip.Addr // valid only when HasIPv6
	HasIPv6     bool
	Trust       string // trusted, pending, reduced, quarantined
	NetworkType string // DC, RES, MOB
	Status      string
	// Zero values are replaced by Seed with "60 days before now".
	RegisteredAt  time.Time
	FirstResultAt time.Time
	// LatencyOffsetMs is the distance component added to the base latency
	// of every target.
	LatencyOffsetMs float64
	// Quality is written to measurements.quality. 0 means 100; use an
	// Effect with Quality set to write a real 0.
	Quality uint8
}

// Provider is an operator of one or more targets.
type Provider struct {
	ID   uuid.UUID
	Slug string
	Name string
	Kind string
}

// Target is one measured endpoint.
type Target struct {
	ID            uuid.UUID
	Slug          string
	Name          string
	Category      string
	Host          string
	ProviderSlug  string // empty: no provider
	ASN           uint32
	ASName        string
	Priority      int
	Types         []string
	IPv6          bool // measured over both IP versions from nodes that have IPv6
	BaseLatencyMs float64
	CreatedAt     time.Time // zero: 60 days before the now of Seed
}

// World is the set of nodes, targets and providers.
type World struct {
	// RandSeed drives IDs and all randomness. (Not "Seed": that is the method.)
	RandSeed  int64
	Nodes     []Node
	Targets   []Target
	Providers []Provider
}

// TransitASNs are the transit networks of the default traceroute paths.
var TransitASNs = []uint32{1299, 3356}

type asnSpec struct {
	asn       uint32
	name      string
	country   string
	continent string
	city      string
	loc       string
	netType   string
	nodes     int
	offsetMs  float64
}

var defaultASNs = []asnSpec{
	{3320, "Deutsche Telekom AG", "DE", "EU", "Frankfurt", "FRA", "RES", 5, 6},
	{3209, "Vodafone GmbH", "DE", "EU", "Duesseldorf", "DUS", "RES", 3, 7},
	{24940, "Hetzner Online GmbH", "DE", "EU", "Nuremberg", "NUE", "DC", 4, 4},
	{3215, "Orange S.A.", "FR", "EU", "Paris", "PAR", "RES", 3, 11},
	{16276, "OVH SAS", "FR", "EU", "Roubaix", "RBX", "DC", 3, 9},
	{1136, "KPN B.V.", "NL", "EU", "Amsterdam", "AMS", "RES", 3, 8},
	{2856, "British Telecommunications PLC", "GB", "EU", "London", "LON", "RES", 4, 13},
	{7922, "Comcast Cable Communications, LLC", "US", "NA", "Philadelphia", "PHL", "RES", 4, 92},
	{14061, "DigitalOcean, LLC", "US", "NA", "New York", "NYC", "DC", 4, 84},
	{2516, "KDDI CORPORATION", "JP", "AS", "Tokyo", "TYO", "RES", 3, 228},
	{28573, "Claro NXT Telecomunicacoes Ltda", "BR", "SA", "Sao Paulo", "SAO", "RES", 2, 196},
	{1221, "Telstra Limited", "AU", "OC", "Sydney", "SYD", "RES", 2, 281},
}

// NewWorld builds the default world: 40 nodes in 12 ASNs and 8 countries,
// 10 targets of 7 providers. AS3320 has exactly five nodes and shares its
// country with two other ASNs. 28 nodes have IPv6. IDs depend on the seed.
func NewWorld(seed int64) *World {
	w := &World{RandSeed: seed}
	ns := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("netpulse-scenario-%d", seed)))

	idx := 0
	for _, a := range defaultASNs {
		for i := 1; i <= a.nodes; i++ {
			name := fmt.Sprintf("%s-%s-%s-%03d", a.country, a.loc, a.netType, i)
			n := Node{
				ID:              uuid.NewSHA1(ns, []byte("node:"+name)),
				Name:            name,
				PublicID:        fmt.Sprintf("np-%s", shortHash(seed, "public:"+name)),
				Country:         a.country,
				Continent:       a.continent,
				ASN:             a.asn,
				ASName:          a.name,
				City:            a.city,
				Location:        a.loc,
				IPv4:            netip.AddrFrom4([4]byte{198, 18, byte(idx), 10}),
				HasIPv6:         idx%10 != 2 && idx%10 != 5 && idx%10 != 8,
				Trust:           "trusted",
				NetworkType:     a.netType,
				Status:          "online",
				LatencyOffsetMs: a.offsetMs + float64(i-1)*0.7,
				Quality:         100,
			}
			if n.HasIPv6 {
				n.IPv6 = netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 0, byte(idx), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x10})
			}
			w.Nodes = append(w.Nodes, n)
			idx++
		}
	}

	for _, p := range []Provider{
		{Slug: "quad9", Name: "Quad9", Kind: "dns"},
		{Slug: "cloudflare", Name: "Cloudflare", Kind: "dns"},
		{Slug: "google", Name: "Google", Kind: "dns"},
		{Slug: "examplecloud", Name: "ExampleCloud", Kind: "cloud"},
		{Slug: "examplecdn", Name: "ExampleCDN", Kind: "cdn"},
		{Slug: "exampleshop", Name: "Example Shop", Kind: "other"},
		{Slug: "examplegames", Name: "Example Games", Kind: "other"},
	} {
		p.ID = uuid.NewSHA1(ns, []byte("provider:"+p.Slug))
		w.Providers = append(w.Providers, p)
	}

	for _, t := range []Target{
		{Slug: "quad9-dns", Name: "Quad9", Category: "dns_resolver", Host: "9.9.9.9", ProviderSlug: "quad9", ASN: 19281, ASName: "Quad9", Priority: 80, Types: []string{"dns"}, IPv6: true, BaseLatencyMs: 14},
		{Slug: "cloudflare-dns", Name: "Cloudflare DNS", Category: "dns_resolver", Host: "1.1.1.1", ProviderSlug: "cloudflare", ASN: 13335, ASName: "Cloudflare, Inc.", Priority: 50, Types: []string{"dns"}, IPv6: true, BaseLatencyMs: 10},
		{Slug: "google-dns", Name: "Google Public DNS", Category: "dns_resolver", Host: "8.8.8.8", ProviderSlug: "google", ASN: 15169, ASName: "Google LLC", Priority: 50, Types: []string{"dns"}, IPv6: true, BaseLatencyMs: 12},
		{Slug: "examplecloud-eu", Name: "ExampleCloud EU", Category: "cloud", Host: "eu.examplecloud.test", ProviderSlug: "examplecloud", ASN: 64500, ASName: "ExampleCloud EU", Priority: 50, Types: []string{"http"}, BaseLatencyMs: 18},
		{Slug: "examplecloud-us", Name: "ExampleCloud US", Category: "cloud", Host: "us.examplecloud.test", ProviderSlug: "examplecloud", ASN: 64501, ASName: "ExampleCloud US", Priority: 50, Types: []string{"http"}, BaseLatencyMs: 22},
		{Slug: "examplecloud-ap", Name: "ExampleCloud AP", Category: "cloud", Host: "ap.examplecloud.test", ProviderSlug: "examplecloud", ASN: 64502, ASName: "ExampleCloud AP", Priority: 50, Types: []string{"http"}, BaseLatencyMs: 26},
		{Slug: "examplecdn-edge", Name: "ExampleCDN Edge", Category: "cdn", Host: "edge.examplecdn.test", ProviderSlug: "examplecdn", ASN: 64503, ASName: "ExampleCDN", Priority: 50, Types: []string{"http"}, IPv6: true, BaseLatencyMs: 9},
		{Slug: "example-shop", Name: "Example Shop", Category: "service", Host: "shop.example.test", ProviderSlug: "exampleshop", ASN: 64504, ASName: "Example Shop Hosting", Priority: 50, Types: []string{"http", "tcp", "tls"}, BaseLatencyMs: 25},
		{Slug: "example-games", Name: "Example Games", Category: "service", Host: "play.example.test", ProviderSlug: "examplegames", ASN: 64505, ASName: "Example Games Network", Priority: 50, Types: []string{"ping"}, BaseLatencyMs: 30},
		{Slug: "reference-anchor", Name: "Reference Anchor", Category: "reference", Host: "anchor.reference.test", ASN: 64506, ASName: "Reference Network", Priority: 50, Types: []string{"ping"}, BaseLatencyMs: 20},
	} {
		t.ID = uuid.NewSHA1(ns, []byte("target:"+t.Slug))
		w.Targets = append(w.Targets, t)
	}
	return w
}

// Target returns the target with the slug, or nil.
func (w *World) Target(slug string) *Target {
	for i := range w.Targets {
		if w.Targets[i].Slug == slug {
			return &w.Targets[i]
		}
	}
	return nil
}

// Node returns the node with the name, or nil.
func (w *World) Node(name string) *Node {
	for i := range w.Nodes {
		if w.Nodes[i].Name == name {
			return &w.Nodes[i]
		}
	}
	return nil
}

// Provider returns the provider with the slug, or nil.
func (w *World) Provider(slug string) *Provider {
	for i := range w.Providers {
		if w.Providers[i].Slug == slug {
			return &w.Providers[i]
		}
	}
	return nil
}

// NodesInASN returns the nodes of one ASN in world order.
func (w *World) NodesInASN(asn uint32) []*Node {
	var out []*Node
	for i := range w.Nodes {
		if w.Nodes[i].ASN == asn {
			out = append(out, &w.Nodes[i])
		}
	}
	return out
}

// NodesInCountry returns the nodes of one country in world order.
func (w *World) NodesInCountry(cc string) []*Node {
	var out []*Node
	for i := range w.Nodes {
		if w.Nodes[i].Country == cc {
			out = append(out, &w.Nodes[i])
		}
	}
	return out
}

// NodesWithIPv6 returns the nodes that have IPv6.
func (w *World) NodesWithIPv6() []*Node {
	var out []*Node
	for i := range w.Nodes {
		if w.Nodes[i].HasIPv6 {
			out = append(out, &w.Nodes[i])
		}
	}
	return out
}

// AllNodes returns pointers to all nodes in world order.
func (w *World) AllNodes() []*Node {
	out := make([]*Node, len(w.Nodes))
	for i := range w.Nodes {
		out[i] = &w.Nodes[i]
	}
	return out
}

// NodeIDs returns the IDs of the nodes.
func (w *World) NodeIDs(nodes []*Node) []uuid.UUID {
	out := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		out[i] = n.ID
	}
	return out
}

// TargetIDs returns the IDs of the targets with the given slugs. An unknown
// slug panics: it is a mistake in the test.
func (w *World) TargetIDs(slugs ...string) []uuid.UUID {
	out := make([]uuid.UUID, len(slugs))
	for i, s := range slugs {
		t := w.Target(s)
		if t == nil {
			panic("scenario: unknown target " + s)
		}
		out[i] = t.ID
	}
	return out
}

// ASNs returns the distinct ASNs of the nodes, ascending.
func ASNs(nodes []*Node) []uint32 {
	seen := map[uint32]bool{}
	var out []uint32
	for _, n := range nodes {
		if !seen[n.ASN] {
			seen[n.ASN] = true
			out = append(out, n.ASN)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Countries returns the distinct countries of the nodes, ascending.
func Countries(nodes []*Node) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range nodes {
		if !seen[n.Country] {
			seen[n.Country] = true
			out = append(out, n.Country)
		}
	}
	sort.Strings(out)
	return out
}

// PickNodes returns round(share * number of nodes) nodes, the same ones on
// every call. Every ASN contributes in proportion to its size (largest
// remainder), so the selection is spread over the networks. If that leaves
// fewer than minASNs networks, picks move from the largest contributors to
// networks without one.
func (w *World) PickNodes(share float64, minASNs int) []*Node {
	if share <= 0 || len(w.Nodes) == 0 {
		return nil
	}
	if share > 1 {
		share = 1
	}
	type group struct {
		nodes []*Node
		take  int
		frac  float64
	}
	var groups []*group
	byASN := map[uint32]*group{}
	for i := range w.Nodes {
		g := byASN[w.Nodes[i].ASN]
		if g == nil {
			g = &group{}
			byASN[w.Nodes[i].ASN] = g
			groups = append(groups, g)
		}
		g.nodes = append(g.nodes, &w.Nodes[i])
	}
	want := int(math.Round(share * float64(len(w.Nodes))))
	if want < 1 {
		want = 1
	}
	got := 0
	for _, g := range groups {
		exact := share * float64(len(g.nodes))
		g.take = int(math.Floor(exact))
		g.frac = exact - float64(g.take)
		got += g.take
	}
	order := make([]*group, len(groups))
	copy(order, groups)
	sort.SliceStable(order, func(i, j int) bool { return order[i].frac > order[j].frac })
	for i := 0; got < want; i = (i + 1) % len(order) {
		if order[i].take < len(order[i].nodes) {
			order[i].take++
			got++
		}
	}
	if minASNs > len(groups) {
		minASNs = len(groups)
	}
	for {
		used := 0
		var empty, largest *group
		for _, g := range groups {
			if g.take > 0 {
				used++
			} else if empty == nil {
				empty = g
			}
			if g.take > 1 && (largest == nil || g.take > largest.take) {
				largest = g
			}
		}
		if used >= minASNs || empty == nil || largest == nil {
			break
		}
		largest.take--
		empty.take++
	}
	var out []*Node
	for _, g := range groups {
		out = append(out, g.nodes[:g.take]...)
	}
	return out
}

func mix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// unit maps a hash to [0, 1).
func unit(x uint64) float64 { return float64(x>>11) / (1 << 53) }

func gauss(a, b uint64) float64 {
	u1 := 1 - unit(a)
	u2 := unit(b)
	return math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*u2)
}

func hashParts(seed int64, parts ...[]byte) uint64 {
	h := fnv.New64a()
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(seed))
	h.Write(b[:])
	for _, p := range parts {
		h.Write(p)
		h.Write([]byte{0})
	}
	return mix(h.Sum64())
}

func shortHash(seed int64, s string) string {
	return fmt.Sprintf("%012x", hashParts(seed, []byte(s))&0xffffffffffff)
}

func uuidFrom(a, b uint64) uuid.UUID {
	var u uuid.UUID
	binary.BigEndian.PutUint64(u[:8], a)
	binary.BigEndian.PutUint64(u[8:], b)
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return u
}
