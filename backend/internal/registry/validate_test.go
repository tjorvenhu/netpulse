package registry

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/catalog"
)

func validInput() TargetInput {
	return TargetInput{
		Slug: "quad9-v4", Name: "Quad9 (IPv4)", Category: "dns_resolver", Host: "9.9.9.9", IPVersion: 4,
		Scope: "global", Anycast: true, Protocols: []string{"dns", "ping"}, Ports: []int{53, 853},
		MeasurementConfig: map[string]TypeConfig{"dns": {IntervalSec: 120, Params: json.RawMessage(`{"tls_server_name":"dns.quad9.net"}`)}},
		Priority:          50, MaxRequestsPerMin: 30, MaxNodes: 20, MinNodes: 3,
		ApprovalBasis: "public_service", ApprovalNote: "Operated as a public resolver.", SourceURL: "https://www.quad9.net/service/service-addresses-and-features",
		Tags: []string{"resolver"},
	}
}

func codes(errs []FieldError) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.Field+":"+e.Code)
	}
	return out
}

func TestCheckTarget(t *testing.T) {
	str := func(s string) *string { return &s }
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		edit func(in *TargetInput)
		want []string // every entry must be reported; nil means no error at all
	}{
		{"valid", func(in *TargetInput) {}, nil},
		{"valid hostname, both families", func(in *TargetInput) { in.Host, in.IPVersion = "dns.quad9.net", 0 }, nil},
		{"valid IPv6 literal", func(in *TargetInput) { in.Host, in.IPVersion = "2620:fe::fe", 6 }, nil},
		{"upper case and spaces are normalized", func(in *TargetInput) { in.Host, in.Slug, in.IPVersion = " DNS.Quad9.NET. ", "Quad9-V4", 0 }, nil},
		{"private address", func(in *TargetInput) { in.Host = "10.0.0.1" }, []string{"host:address_not_public"}},
		{"loopback", func(in *TargetInput) { in.Host = "127.0.0.1" }, []string{"host:address_not_public"}},
		{"cloud metadata", func(in *TargetInput) { in.Host = "169.254.169.254" }, []string{"host:address_not_public"}},
		{"carrier grade NAT", func(in *TargetInput) { in.Host = "100.64.0.1" }, []string{"host:address_not_public"}},
		{"unique local IPv6", func(in *TargetInput) { in.Host, in.IPVersion = "fd00::1", 6 }, []string{"host:address_not_public"}},
		{"IPv4-mapped loopback", func(in *TargetInput) { in.Host, in.IPVersion = "::ffff:127.0.0.1", 4 }, []string{"host:address_not_public"}},
		{"family mismatch", func(in *TargetInput) { in.IPVersion = 6 }, []string{"ip_version:family_mismatch"}},
		{"literal without family", func(in *TargetInput) { in.IPVersion = 0 }, []string{"ip_version:family_mismatch"}},
		{"single label", func(in *TargetInput) { in.Host, in.IPVersion = "router", 0 }, []string{"host:host_not_public"}},
		{"localhost", func(in *TargetInput) { in.Host, in.IPVersion = "db.localhost", 0 }, []string{"host:host_not_public"}},
		{"internal suffix", func(in *TargetInput) { in.Host, in.IPVersion = "vault.internal", 0 }, []string{"host:host_not_public"}},
		{"host with a port", func(in *TargetInput) { in.Host, in.IPVersion = "dns.quad9.net:53", 0 }, []string{"host:invalid_host"}},
		{"host with a path", func(in *TargetInput) { in.Host, in.IPVersion = "dns.quad9.net/x", 0 }, []string{"host:invalid_host"}},
		{"numeric top-level label", func(in *TargetInput) { in.Host, in.IPVersion = "1.2.3.4.5", 0 }, []string{"host:invalid_host"}},
		{"empty host", func(in *TargetInput) { in.Host = "" }, []string{"host:required"}},
		{"port not allowed for the protocols", func(in *TargetInput) { in.Ports = []int{53, 22} }, []string{"ports:port_not_allowed"}},
		{"port out of range", func(in *TargetInput) { in.Ports = []int{70000} }, []string{"ports:out_of_range"}},
		{"anchor may use any port", func(in *TargetInput) {
			in.Category, in.IsAnchor, in.Ports, in.Protocols, in.MeasurementConfig = "anchor", true, []int{5201}, []string{"tcp"}, nil
		}, nil},
		{"throughput on another category", func(in *TargetInput) { in.Protocols = []string{"dns", "throughput"} }, []string{"protocols:throughput_needs_category"}},
		{"throughput on an anchor of category anchor", func(in *TargetInput) {
			in.Category, in.IsAnchor, in.Ports, in.Protocols, in.MeasurementConfig = "anchor", true, []int{443}, []string{"throughput"}, nil
		}, []string{"protocols:throughput_needs_category"}},
		{"throughput endpoint", func(in *TargetInput) {
			in.Category, in.IsAnchor, in.Host, in.IPVersion = "throughput", true, "speed-fra.netpulse.net", 0
			in.Ports, in.Protocols, in.MeasurementConfig = []int{443}, []string{"throughput", "ping", "tls"}, nil
		}, nil},
		{"throughput endpoint not an anchor", func(in *TargetInput) {
			in.Category, in.Host, in.IPVersion = "throughput", "speed-fra.netpulse.net", 0
			in.Ports, in.Protocols, in.MeasurementConfig = []int{443}, []string{"throughput"}, nil
		}, []string{"is_anchor:throughput_needs_anchor"}},
		{"throughput endpoint by address", func(in *TargetInput) {
			in.Category, in.IsAnchor = "throughput", true
			in.Ports, in.Protocols, in.MeasurementConfig = []int{443}, []string{"throughput"}, nil
		}, []string{"host:throughput_needs_hostname"}},
		{"throughput endpoint without port 443", func(in *TargetInput) {
			in.Category, in.IsAnchor, in.Host, in.IPVersion = "throughput", true, "speed-fra.netpulse.net", 0
			in.Ports, in.Protocols, in.MeasurementConfig = []int{8443}, []string{"ping"}, nil
		}, []string{"ports:throughput_needs_port", "protocols:throughput_needs_protocol"}},
		{"anchor flag without category", func(in *TargetInput) { in.IsAnchor = true }, []string{"is_anchor:anchor_mismatch"}},
		{"unknown protocol", func(in *TargetInput) { in.Protocols = []string{"dns", "gopher"} }, []string{"protocols:unknown"}},
		{"no protocols", func(in *TargetInput) { in.Protocols, in.MeasurementConfig = nil, nil }, []string{"protocols:required"}},
		{"config for a type that is not listed", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"http": {IntervalSec: 300}}
		}, []string{"measurement_config.http:not_in_protocols"}},
		{"interval below the protocol minimum", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"dns": {IntervalSec: 5}}
		}, []string{"measurement_config.dns:interval_out_of_range"}},
		{"config port not in ports", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"dns": {Port: 443}}
		}, []string{"measurement_config.dns:port_not_listed"}},
		{"unknown param", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"dns": {Params: json.RawMessage(`{"shell":"id"}`)}}
		}, []string{"measurement_config.dns:invalid_params"}},
		{"params that are not an object", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"dns": {Params: json.RawMessage(`[1]`)}}
		}, []string{"measurement_config.dns:invalid_params"}},
		{"cache busting prefix without anchor", func(in *TargetInput) {
			in.MeasurementConfig = map[string]TypeConfig{"dns": {Params: json.RawMessage(`{"random_prefix":true}`)}}
		}, []string{"measurement_config.dns:invalid_params"}},
		{"budget too large", func(in *TargetInput) { in.MaxRequestsPerMin = 100000 }, []string{"max_requests_per_min:out_of_range"}},
		{"budget zero", func(in *TargetInput) { in.MaxRequestsPerMin = 0 }, []string{"max_requests_per_min:out_of_range"}},
		{"too many nodes", func(in *TargetInput) { in.MaxNodes = 5000 }, []string{"max_nodes:out_of_range"}},
		{"min above max", func(in *TargetInput) { in.MinNodes = 21 }, []string{"min_nodes:out_of_range"}},
		{"priority", func(in *TargetInput) { in.Priority = 101 }, []string{"priority:out_of_range"}},
		{"unknown category", func(in *TargetInput) { in.Category = "bank" }, []string{"category:unknown"}},
		{"unknown basis", func(in *TargetInput) { in.ApprovalBasis = "because" }, []string{"approval_basis:unknown"}},
		{"bad country", func(in *TargetInput) { in.Country = str("Germany") }, []string{"country:invalid"}},
		{"latitude alone", func(in *TargetInput) { in.Latitude = f(50) }, []string{"latitude:incomplete"}},
		{"coordinates out of range", func(in *TargetInput) { in.Latitude, in.Longitude = f(95), f(8) }, []string{"latitude:out_of_range"}},
		{"anycast with regional scope", func(in *TargetInput) { in.Scope = "regional" }, []string{"scope:anycast_scope"}},
		{"regional target without a place", func(in *TargetInput) { in.Scope, in.Anycast = "regional", false }, []string{"scope:location_required"}},
		{"regional target with a country", func(in *TargetInput) { in.Scope, in.Anycast, in.Country = "regional", false, str("de") }, nil},
		{"source URL with another scheme", func(in *TargetInput) { in.SourceURL = "javascript:alert(1)" }, []string{"source_url:invalid"}},
		{"bad slug", func(in *TargetInput) { in.Slug = "has space" }, []string{"slug:invalid_slug"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput()
			tc.edit(&in)
			NormalizeTarget(&in)
			got := codes(CheckTarget(&in))
			if tc.want == nil {
				if len(got) != 0 {
					t.Fatalf("want no error, got %v", got)
				}
				return
			}
			for _, want := range tc.want {
				found := false
				if found = slices.Contains(got, want); !found {
					t.Errorf("want %s, got %v", want, got)
				}
			}
		})
	}
}

func TestNormalizeTarget(t *testing.T) {
	in := validInput()
	in.Host, in.Slug, in.Tags = "DNS.Quad9.NET.", " Quad9 ", []string{"B", "a", "b", ""}
	in.Protocols, in.Ports = []string{"ping", "DNS", "dns"}, []int{853, 53, 53}
	in.MeasurementConfig["ping"] = TypeConfig{Params: json.RawMessage(" {} ")}
	NormalizeTarget(&in)
	if in.Host != "dns.quad9.net" || in.Slug != "quad9" {
		t.Errorf("host %q slug %q", in.Host, in.Slug)
	}
	if !slices.Equal(in.Tags, []string{"a", "b"}) || !slices.Equal(in.Protocols, []string{"dns", "ping"}) || !slices.Equal(in.Ports, []int{53, 853}) {
		t.Errorf("lists not normalized: %v %v %v", in.Tags, in.Protocols, in.Ports)
	}
	if _, ok := in.MeasurementConfig["ping"]; ok {
		t.Error("an empty type config should be dropped")
	}
}

func TestThroughputApproval(t *testing.T) {
	in := validInput()
	in.Category, in.IsAnchor, in.Host, in.IPVersion = "throughput", true, "speed-fra.netpulse.net", 0
	in.Ports, in.Protocols, in.MeasurementConfig = []int{443}, []string{"throughput"}, nil
	in.ApprovalNote = "runs on the platform host in Frankfurt"
	for basis, want := range map[string]bool{"own_infrastructure": true, "public_service": false, "explicit_permission": false} {
		in.ApprovalBasis = basis
		got := codes(checkApprovable(&in))
		if ok := len(got) == 0; ok != want || (!want && !slices.Contains(got, "approval_basis:throughput_needs_own_infrastructure")) {
			t.Errorf("basis %s: %v", basis, got)
		}
	}
}

// Every target of the built-in catalog must pass the registry's own rules,
// which are stricter than the catalog check (public addresses only).
func TestEmbeddedCatalogPassesTargetRules(t *testing.T) {
	cat, err := catalog.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	l := &loader{providerIDs: map[string]string{}, entityIDs: map[string]string{}}
	for _, entry := range cat.Targets {
		in := l.targetInput(entry, catalog.Hash(entry))
		errs := append(CheckTarget(&in), checkApprovable(&in)...)
		if len(errs) > 0 {
			t.Errorf("%s: %v", entry.Slug, codes(errs))
		}
	}
}

func TestMergeFields(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	cases := []struct {
		name                  string
		cur, applied, desired fields
		want                  fields
		wantChanged           bool
		wantKept              int
	}{
		{"nothing changed",
			fields{"a": raw(`1`)}, fields{"a": raw(`1`)}, fields{"a": raw(`1`)},
			fields{"a": raw(`1`)}, false, 0},
		{"catalog changed an untouched field",
			fields{"a": raw(`1`), "b": raw(`"x"`)}, fields{"a": raw(`1`), "b": raw(`"x"`)}, fields{"a": raw(`2`), "b": raw(`"x"`)},
			fields{"a": raw(`2`), "b": raw(`"x"`)}, true, 0},
		{"administrator changed a field, catalog did not",
			fields{"a": raw(`5`)}, fields{"a": raw(`1`)}, fields{"a": raw(`1`)},
			fields{"a": raw(`5`)}, false, 0},
		{"both changed: the administrator wins and it is counted",
			fields{"a": raw(`5`)}, fields{"a": raw(`1`)}, fields{"a": raw(`2`)},
			fields{"a": raw(`5`)}, false, 1},
		{"both changed to the same value",
			fields{"a": raw(`2`)}, fields{"a": raw(`1`)}, fields{"a": raw(`2`)},
			fields{"a": raw(`2`)}, false, 0},
		{"catalog removed a value",
			fields{"a": raw(`"x"`)}, fields{"a": raw(`"x"`)}, fields{},
			fields{}, true, 0},
		{"catalog added a value",
			fields{}, fields{}, fields{"a": raw(`["t"]`)},
			fields{"a": raw(`["t"]`)}, true, 0},
		{"key order and spacing of jsonb do not count as an edit",
			fields{"c": raw(`{"qname": "example.com", "a": 1}`)}, fields{"c": raw(`{"a":1,"qname":"example.com"}`)}, fields{"c": raw(`{"a":2,"qname":"example.com"}`)},
			fields{"c": raw(`{"a":2,"qname":"example.com"}`)}, true, 0},
		{"empty values are equal",
			fields{"a": raw(`null`), "b": raw(`[]`)}, fields{}, fields{"a": raw(`""`), "b": raw(`null`)},
			fields{"a": raw(`null`), "b": raw(`[]`)}, false, 0},
		{"a field only the row has is left alone",
			fields{"status": raw(`"paused"`), "a": raw(`1`)}, fields{"a": raw(`1`)}, fields{"a": raw(`3`)},
			fields{"status": raw(`"paused"`), "a": raw(`3`)}, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, kept := mergeFields(tc.cur, tc.applied, tc.desired)
			if changed != tc.wantChanged || kept != tc.wantKept {
				t.Errorf("changed %v kept %d, want %v %d", changed, kept, tc.wantChanged, tc.wantKept)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if string(got[k]) != string(v) {
					t.Errorf("%s: got %s, want %s", k, got[k], v)
				}
			}
		})
	}
}

func TestErrorsUnwrap(t *testing.T) {
	var err error = &ValidationError{Fields: []FieldError{{Field: "host", Code: "required", Message: "host is required"}}}
	if !errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
		t.Error("ValidationError must match ErrInvalid only")
	}
	err = &ConflictError{What: "host", ExistingID: "x"}
	if !errors.Is(err, ErrConflict) {
		t.Error("ConflictError must match ErrConflict")
	}
	if _, _, err := decodeCursor("not a cursor"); !errors.Is(err, ErrInvalid) {
		t.Error("a broken cursor must be ErrInvalid")
	}
	name, id, err := decodeCursor(encodeCursor("Quad9", "018f3f4e-7a1b-7c3d-9e2f-000000000001"))
	if err != nil || name != "Quad9" || id != "018f3f4e-7a1b-7c3d-9e2f-000000000001" {
		t.Errorf("cursor round trip: %q %q %v", name, id, err)
	}
}
