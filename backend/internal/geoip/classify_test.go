package geoip

import (
	"context"
	"errors"
	"testing"

	"github.com/tjorvenhu/netpulse/protocol"
)

// peeringDBEnum is the enum of net.info_types in the PeeringDB API schema
// 2.85.0, read on 2026-12-03. The mapping must cover every value.
var peeringDBEnum = []string{
	"NSP", "Content", "Cable/DSL/ISP", "Enterprise", "Educational/Research",
	"Non-Profit", "Route Server", "Network Services", "Route Collector", "Government",
}

func TestPeeringDBTypeMappingCoversEnum(t *testing.T) {
	for _, v := range peeringDBEnum {
		if _, ok := peeringDBTypes[v]; !ok {
			t.Errorf("info_types value %q has no mapping", v)
		}
	}
	for v, nt := range peeringDBTypes {
		if !validNetworkType(nt) {
			t.Errorf("%q maps to invalid network type %q", v, nt)
		}
		if nt == protocol.NetMobile {
			t.Errorf("%q maps to MOB, but PeeringDB has no mobile type", v)
		}
	}
}

func TestPeeringDBNetworkType(t *testing.T) {
	tests := []struct {
		types []string
		want  protocol.NetworkType
	}{
		{[]string{"Content"}, protocol.NetDatacenter},
		{[]string{"Cable/DSL/ISP"}, protocol.NetResidential},
		{[]string{"Enterprise"}, protocol.NetEnterprise},
		{[]string{"Educational/Research"}, protocol.NetEducation},
		{[]string{"Government"}, protocol.NetEnterprise},
		{[]string{"NSP"}, protocol.NetUnknown},
		{[]string{"Network Services"}, protocol.NetUnknown},
		{[]string{"Non-Profit"}, protocol.NetUnknown},
		{[]string{"Route Server"}, protocol.NetUnknown},
		{[]string{"Route Collector"}, protocol.NetUnknown},
		{[]string{"Not Disclosed"}, protocol.NetUnknown},
		{[]string{""}, protocol.NetUnknown},
		{nil, protocol.NetUnknown},
		{[]string{"A type added later"}, protocol.NetUnknown},
		// Several types: neutral ones are ignored, contradicting ones cancel.
		{[]string{"NSP", "Cable/DSL/ISP"}, protocol.NetResidential},
		{[]string{"Content", "Network Services"}, protocol.NetDatacenter},
		{[]string{"Enterprise", "Government"}, protocol.NetEnterprise},
		{[]string{"Content", "Enterprise", "NSP"}, protocol.NetUnknown},
		{[]string{"Cable/DSL/ISP", "Enterprise", "NSP", "Network Services"}, protocol.NetUnknown},
		{[]string{"Content", "Cable/DSL/ISP"}, protocol.NetUnknown},
	}
	for _, tt := range tests {
		if got := PeeringDBNetworkType(tt.types); got != tt.want {
			t.Errorf("PeeringDBNetworkType(%q) = %s, want %s", tt.types, got, tt.want)
		}
	}
}

func TestClassifyOrderOfTrust(t *testing.T) {
	tests := []struct {
		name       string
		ev         Evidence
		wantType   protocol.NetworkType
		wantSource string
	}{
		{
			name: "manual override beats everything",
			ev: Evidence{ASN: 24940, ASName: "Hetzner Online GmbH", HasManual: true, Manual: protocol.NetEnterprise,
				PeeringDBTypes: []string{"Content"}, Hosting: true},
			wantType: protocol.NetEnterprise, wantSource: TypeSourceManual,
		},
		{
			name: "manual UNK is final",
			ev: Evidence{ASN: 24940, ASName: "Example Hosting", HasManual: true, Manual: protocol.NetUnknown,
				PeeringDBTypes: []string{"Content"}},
			wantType: protocol.NetUnknown, wantSource: TypeSourceManual,
		},
		{
			name:     "PeeringDB beats database flags",
			ev:       Evidence{ASN: 64500, PeeringDBTypes: []string{"Cable/DSL/ISP"}, Hosting: true},
			wantType: protocol.NetResidential, wantSource: TypeSourcePeeringDB,
		},
		{
			name:     "neutral PeeringDB type falls through to database flag",
			ev:       Evidence{ASN: 64500, PeeringDBTypes: []string{"NSP"}, Mobile: true},
			wantType: protocol.NetMobile, wantSource: TypeSourceProvider,
		},
		{
			name:     "hosting flag",
			ev:       Evidence{ASN: 64500, ASName: "Example Broadband", Hosting: true},
			wantType: protocol.NetDatacenter, wantSource: TypeSourceProvider,
		},
		{
			name:     "database type field",
			ev:       Evidence{ASN: 64500, ProviderType: protocol.NetEducation},
			wantType: protocol.NetEducation, wantSource: TypeSourceProvider,
		},
		{
			name:     "contradicting flags give nothing, name decides",
			ev:       Evidence{ASN: 64500, ASName: "Example Hosting", Hosting: true, Mobile: true},
			wantType: protocol.NetDatacenter, wantSource: TypeSourceHeuristic,
		},
		{
			name:     "built-in hosting list",
			ev:       Evidence{ASN: 24940, ASName: "Hetzner Online GmbH"},
			wantType: protocol.NetDatacenter, wantSource: TypeSourceHeuristic,
		},
		{
			name:     "name heuristic",
			ev:       Evidence{ASN: 64500, ASName: "Example University Network"},
			wantType: protocol.NetEducation, wantSource: TypeSourceHeuristic,
		},
		{
			name:     "no evidence",
			ev:       Evidence{ASN: 3320, ASName: "Deutsche Telekom AG", PeeringDBTypes: []string{"NSP"}},
			wantType: protocol.NetUnknown, wantSource: "",
		},
		{
			name:     "nothing known at all",
			ev:       Evidence{},
			wantType: protocol.NetUnknown, wantSource: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.ev)
			if got.Type != tt.wantType || got.Source != tt.wantSource {
				t.Errorf("Classify() = %s from %q (%s), want %s from %q", got.Type, got.Source, got.Reason, tt.wantType, tt.wantSource)
			}
			if got.Source != "" && (got.Confidence <= 0 || got.Confidence > 1 || got.Reason == "") {
				t.Errorf("classification without confidence or reason: %+v", got)
			}
		})
	}

	// The trust order is also the confidence order.
	if !(confidenceManual > confidencePeeringDB && confidencePeeringDB > confidenceProvider &&
		confidenceProvider > confidenceKnownASN && confidenceKnownASN > confidenceName) {
		t.Error("confidence constants are not in order of trust")
	}
	if c := Classify(Evidence{ASName: "Example Hosting"}); c.Confidence > 0.3 {
		t.Errorf("a name heuristic must have low confidence, got %v", c.Confidence)
	}
}

func TestClassifyName(t *testing.T) {
	tests := []struct {
		name string
		want protocol.NetworkType
	}{
		{"Hetzner Online GmbH", protocol.NetUnknown},
		{"Example Hosting Ltd", protocol.NetDatacenter},
		{"EXAMPLE-CLOUD", protocol.NetDatacenter},
		{"Contoso Data Center Services", protocol.NetDatacenter},
		{"Goethe Universitaet Frankfurt", protocol.NetEducation},
		{"Technische Universität München", protocol.NetEducation},
		{"Massachusetts Institute of Technology", protocol.NetEducation},
		{"Example Community College", protocol.NetEducation},
		{"T-Mobile USA, Inc.", protocol.NetMobile},
		{"Telefonica Germany Mobilfunk", protocol.NetMobile},
		{"Example Cable Communications", protocol.NetResidential},
		{"Vodafone Kabel Deutschland", protocol.NetResidential},
		{"Example Broadband", protocol.NetResidential},

		// Ambiguous or meaningless names stay unknown.
		{"Deutsche Telekom AG", protocol.NetUnknown},
		{"Example Telecom", protocol.NetUnknown},
		{"Example Wireless", protocol.NetUnknown},
		{"Example Communications Networks", protocol.NetUnknown},
		{"Example Mobile Cable", protocol.NetUnknown},   // two kinds
		{"Cloud Mobile Solutions", protocol.NetUnknown}, // two kinds
		{"Cloudburst Brewing", protocol.NetUnknown},     // substring is not a word
		{"Schooley Mitchell", protocol.NetUnknown},      // substring is not a word
		{"Mobilis", protocol.NetUnknown},                // substring is not a word
		{"", protocol.NetUnknown},
	}
	for _, tt := range tests {
		if got, word := classifyName(tt.name); got != tt.want {
			t.Errorf("classifyName(%q) = %s (word %q), want %s", tt.name, got, word, tt.want)
		}
	}
}

type failingStore struct{}

func (failingStore) AS(context.Context, uint32) (ASRecord, bool, error) {
	return ASRecord{}, false, errors.New("database is down")
}

func TestClassifierUsesStore(t *testing.T) {
	ctx := context.Background()
	store := MemoryASStore{}
	store.SetPeeringDB([]PeeringDBNetwork{
		{ID: 4224, ASN: 13335, Name: "Cloudflare", InfoType: "Content", InfoTypes: []string{"Content"}, Status: "ok"},
		{ID: 196, ASN: 3320, Name: "Deutsche Telekom", InfoType: "NSP", InfoTypes: []string{"NSP"}, Status: "ok"},
		{ID: 5, ASN: 3303, Name: "Swisscom", InfoType: "Cable/DSL/ISP", Status: "ok"}, // legacy field only
		{ID: 9, ASN: 64999, Name: "Gone", InfoTypes: []string{"Content"}, Status: "deleted"},
	})
	store[64510] = ASRecord{ASN: 64510, NetworkType: protocol.NetMobile, NetworkTypeSource: TypeSourceManual, PeeringDBInfoType: "Content"}
	c := &Classifier{Store: store}

	tests := []struct {
		asn        uint32
		wantType   protocol.NetworkType
		wantSource string
	}{
		{13335, protocol.NetDatacenter, TypeSourcePeeringDB},
		{3320, protocol.NetUnknown, ""},
		{3303, protocol.NetResidential, TypeSourcePeeringDB},
		{64510, protocol.NetMobile, TypeSourceManual},
		{64999, protocol.NetUnknown, ""},
		{64998, protocol.NetUnknown, ""},
	}
	for _, tt := range tests {
		got := c.Classify(ctx, Evidence{ASN: tt.asn})
		if got.Type != tt.wantType || got.Source != tt.wantSource {
			t.Errorf("AS%d: %s from %q, want %s from %q", tt.asn, got.Type, got.Source, tt.wantType, tt.wantSource)
		}
	}

	// A store that fails must not fail the classification.
	got := (&Classifier{Store: failingStore{}}).Classify(ctx, Evidence{ASN: 64500, Hosting: true})
	if got.Type != protocol.NetDatacenter || got.Source != TypeSourceProvider {
		t.Errorf("with failing store: %+v", got)
	}
	// A nil classifier works on flags and heuristics alone.
	var none *Classifier
	if got := none.Classify(ctx, Evidence{ASN: 24940}); got.Type != protocol.NetDatacenter {
		t.Errorf("nil classifier: %+v", got)
	}
}
