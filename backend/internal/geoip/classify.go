package geoip

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// peeringDBTypes maps every value of PeeringDB's net.info_types enum (API
// schema 2.85.0, read 2026-12-03) and the two legacy info_type values to a
// network type. A type that says how a network interconnects but not what
// kind of access it offers maps to UNK: it is no evidence.
//
// PeeringDB has no type for mobile networks. Mobile operators register as
// "Cable/DSL/ISP" or "NSP", so MOB never comes from PeeringDB.
var peeringDBTypes = map[string]protocol.NetworkType{
	"Content":              protocol.NetDatacenter,  // content, CDN and most hosting companies
	"Cable/DSL/ISP":        protocol.NetResidential, // eyeball access networks
	"Enterprise":           protocol.NetEnterprise,
	"Educational/Research": protocol.NetEducation,
	"Government":           protocol.NetEnterprise, // an organisation's own network, not public access
	"NSP":                  protocol.NetUnknown,    // transit carrier: customers of every kind
	"Network Services":     protocol.NetUnknown,    // too broad: managed services, DDoS protection, hosting
	"Non-Profit":           protocol.NetUnknown,    // says who runs it, not what it is
	"Route Server":         protocol.NetUnknown,    // exchange infrastructure
	"Route Collector":      protocol.NetUnknown,    // measurement infrastructure
	"Not Disclosed":        protocol.NetUnknown,    // legacy info_type value
	"":                     protocol.NetUnknown,    // legacy info_type value
}

// PeeringDBNetworkType maps the info_types of one network. Types without
// evidence are ignored. If the remaining ones point to different network
// types (for example "Content" together with "Cable/DSL/ISP") the answer is
// UNK: the AS is mixed and the address alone does not tell which part it is.
func PeeringDBNetworkType(infoTypes []string) protocol.NetworkType {
	result := protocol.NetUnknown
	for _, t := range infoTypes {
		mapped, ok := peeringDBTypes[strings.TrimSpace(t)]
		if !ok || mapped == protocol.NetUnknown {
			continue
		}
		if result != protocol.NetUnknown && result != mapped {
			return protocol.NetUnknown
		}
		result = mapped
	}
	return result
}

// knownHostingASNs are large hosting and cloud networks whose address space
// is not used for access lines. The list is short on purpose; PeeringDB
// covers the long tail.
var knownHostingASNs = map[uint32]string{
	16509:  "Amazon",
	14618:  "Amazon",
	15169:  "Google",
	396982: "Google Cloud",
	8075:   "Microsoft",
	24940:  "Hetzner",
	16276:  "OVH",
	14061:  "DigitalOcean",
	63949:  "Akamai Connected Cloud (Linode)",
	20473:  "Vultr",
	31898:  "Oracle Cloud",
	45102:  "Alibaba Cloud",
	37963:  "Alibaba Cloud",
	132203: "Tencent Cloud",
	136907: "Huawei Cloud",
	12876:  "Scaleway",
	51167:  "Contabo",
	60781:  "LeaseWeb",
	8560:   "IONOS",
	197540: "netcup",
	36351:  "IBM Cloud",
	13335:  "Cloudflare",
	20940:  "Akamai",
	54113:  "Fastly",
}

// IsKnownHostingASN reports whether asn is in the built-in list of large
// hosting and cloud networks.
func IsKnownHostingASN(asn uint32) bool {
	_, ok := knownHostingASNs[asn]
	return ok
}

// Confidence of a classification by source. These are fixed ranks, not
// measured probabilities.
const (
	confidenceManual    = 1.0
	confidencePeeringDB = 0.8
	confidenceProvider  = 0.7
	confidenceKnownASN  = 0.6
	confidenceName      = 0.3
)

// Classification is a network type together with where it comes from.
type Classification struct {
	Type protocol.NetworkType
	// Source is manual, peeringdb, provider or heuristic. Empty when no
	// source had clear evidence.
	Source     string
	Confidence float64
	// Reason names the evidence, for logs and the operations center.
	Reason string
}

// Evidence is everything known about the network of an address.
type Evidence struct {
	ASN    uint32
	ASName string
	ISP    string

	// Manual is the operator's decision from autonomous_systems
	// (network_type_source = 'manual'). It is final, UNK included.
	HasManual bool
	Manual    protocol.NetworkType

	// PeeringDBTypes are the info_types of the AS.
	PeeringDBTypes []string

	// Database flags and the type hint a database derives from its own
	// fields.
	Hosting      bool
	Mobile       bool
	ProviderType protocol.NetworkType
}

var unknownClassification = Classification{Type: protocol.NetUnknown}

// Classify decides the network type from the evidence, most trusted source
// first: operator override, PeeringDB, database flags, built-in list of
// hosting networks, AS name. A source that has nothing clear to say is
// skipped. Without clear evidence the answer is UNK.
func Classify(ev Evidence) Classification {
	if ev.HasManual {
		if !validNetworkType(ev.Manual) || ev.Manual == protocol.NetUnknown {
			return Classification{Type: protocol.NetUnknown, Source: TypeSourceManual, Confidence: confidenceManual, Reason: "operator override"}
		}
		return Classification{Type: ev.Manual, Source: TypeSourceManual, Confidence: confidenceManual, Reason: "operator override"}
	}
	if t := PeeringDBNetworkType(ev.PeeringDBTypes); t != protocol.NetUnknown {
		return Classification{Type: t, Source: TypeSourcePeeringDB, Confidence: confidencePeeringDB,
			Reason: "peeringdb info_types " + strings.Join(ev.PeeringDBTypes, ", ")}
	}
	if c, ok := classifyFlags(ev); ok {
		return c
	}
	if name, ok := knownHostingASNs[ev.ASN]; ok {
		return Classification{Type: protocol.NetDatacenter, Source: TypeSourceHeuristic, Confidence: confidenceKnownASN,
			Reason: "built-in list of hosting networks: " + name}
	}
	if t, word := classifyName(ev.ASName + " " + ev.ISP); t != protocol.NetUnknown {
		return Classification{Type: t, Source: TypeSourceHeuristic, Confidence: confidenceName,
			Reason: "AS name contains \"" + word + "\""}
	}
	return unknownClassification
}

func classifyFlags(ev Evidence) (Classification, bool) {
	t := protocol.NetUnknown
	reason := ""
	switch {
	case ev.Hosting && ev.Mobile:
		// The databases contradict each other.
		return Classification{}, false
	case ev.Mobile:
		t, reason = protocol.NetMobile, "database flags the range as mobile"
	case ev.Hosting:
		t, reason = protocol.NetDatacenter, "database flags the range as hosting"
	case validNetworkType(ev.ProviderType) && ev.ProviderType != protocol.NetUnknown:
		t, reason = ev.ProviderType, "database network type field"
	default:
		return Classification{}, false
	}
	return Classification{Type: t, Source: TypeSourceProvider, Confidence: confidenceProvider, Reason: reason}, true
}

func validNetworkType(t protocol.NetworkType) bool {
	switch t {
	case protocol.NetDatacenter, protocol.NetResidential, protocol.NetMobile,
		protocol.NetEnterprise, protocol.NetEducation, protocol.NetUnknown:
		return true
	}
	return false
}

// nameRules are words that say what a network is when they stand alone in an
// AS name. Words that fit several kinds of network ("telecom", "internet",
// "communications", "networks", "wireless", "fiber") are deliberately
// missing. There is no rule for ENT: no word marks an enterprise network.
var nameRules = []struct {
	t     protocol.NetworkType
	words []string
}{
	{protocol.NetDatacenter, []string{
		"hosting", "webhosting", "hoster", "datacenter", "datacentre", "data center", "data centre",
		"rechenzentrum", "cloud", "server", "servers", "vps", "colocation", "colo", "dedicated", "cdn",
	}},
	{protocol.NetEducation, []string{
		"university", "universitat", "universitaet", "universite", "universidad", "universidade",
		"universita", "universiteit", "universitet", "college", "school", "schools", "hochschule",
		"polytechnic", "academic", "research and education", "education network", "institute of technology",
	}},
	{protocol.NetMobile, []string{
		"mobile", "mobil", "mobilfunk", "cellular", "gsm",
	}},
	{protocol.NetResidential, []string{
		"broadband", "cable", "kabel", "dsl", "adsl", "vdsl", "ftth", "fttx", "residential",
	}},
}

// classifyName applies nameRules to an AS name. A name that matches rules of
// two different types gives no answer.
func classifyName(name string) (protocol.NetworkType, string) {
	norm := " " + NormalizePlace(name) + " "
	if strings.TrimSpace(norm) == "" {
		return protocol.NetUnknown, ""
	}
	result, hit := protocol.NetUnknown, ""
	for _, rule := range nameRules {
		for _, w := range rule.words {
			if !strings.Contains(norm, " "+w+" ") {
				continue
			}
			if result != protocol.NetUnknown && result != rule.t {
				return protocol.NetUnknown, ""
			}
			if result == protocol.NetUnknown {
				result, hit = rule.t, w
			}
			break
		}
	}
	return result, hit
}

// ASRecord is the part of an autonomous_systems row the classifier reads.
type ASRecord struct {
	ASN               uint32
	Name              string
	NetworkType       protocol.NetworkType
	NetworkTypeSource string
	// PeeringDBInfoType holds the info_types joined with commas, as stored in
	// autonomous_systems.peeringdb_info_type.
	PeeringDBInfoType string
}

// InfoTypes splits PeeringDBInfoType.
func (r ASRecord) InfoTypes() []string {
	if r.PeeringDBInfoType == "" {
		return nil
	}
	return strings.Split(r.PeeringDBInfoType, ",")
}

// ASStore looks up what is recorded about an AS: the operator's override and
// the PeeringDB types.
type ASStore interface {
	AS(ctx context.Context, asn uint32) (ASRecord, bool, error)
}

// MemoryASStore is an ASStore held in memory, for installations without the
// table and for tests. It is not safe for concurrent writes.
type MemoryASStore map[uint32]ASRecord

// AS implements ASStore.
func (m MemoryASStore) AS(_ context.Context, asn uint32) (ASRecord, bool, error) {
	r, ok := m[asn]
	return r, ok, nil
}

// SetPeeringDB records networks fetched from PeeringDB.
func (m MemoryASStore) SetPeeringDB(nets []PeeringDBNetwork) {
	for _, n := range nets {
		if n.Status != "" && n.Status != "ok" {
			delete(m, n.ASN)
			continue
		}
		types := n.Types()
		r := m[n.ASN]
		if r.NetworkTypeSource == TypeSourceManual {
			r.PeeringDBInfoType = strings.Join(types, ",")
			m[n.ASN] = r
			continue
		}
		t := PeeringDBNetworkType(types)
		r = ASRecord{ASN: n.ASN, Name: n.Name, NetworkType: t, PeeringDBInfoType: strings.Join(types, ",")}
		if t != protocol.NetUnknown {
			r.NetworkTypeSource = TypeSourcePeeringDB
		}
		m[n.ASN] = r
	}
}

// Classifier classifies networks with the help of an ASStore.
type Classifier struct {
	// Store may be nil. Then only database flags and heuristics are used.
	Store  ASStore
	Logger *slog.Logger
}

// Classify fills the override and the PeeringDB types of ev from the store
// and decides. A failing store is logged and treated as "nothing recorded":
// the lookup of an address must not fail because the classification cannot
// be read.
func (c *Classifier) Classify(ctx context.Context, ev Evidence) Classification {
	if c != nil && c.Store != nil && ev.ASN != 0 {
		rec, ok, err := c.Store.AS(ctx, ev.ASN)
		switch {
		case err != nil:
			if c.Logger != nil {
				c.Logger.Warn("geoip: reading autonomous system failed", "asn", ev.ASN, "error", err)
			}
		case ok:
			if rec.NetworkTypeSource == TypeSourceManual {
				ev.HasManual, ev.Manual = true, rec.NetworkType
			}
			if types := rec.InfoTypes(); len(types) > 0 && !slices.Equal(types, []string{""}) {
				ev.PeeringDBTypes = types
			}
			if ev.ASName == "" {
				ev.ASName = rec.Name
			}
		}
	}
	return Classify(ev)
}
