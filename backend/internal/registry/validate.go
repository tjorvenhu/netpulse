package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var continents = []string{"AF", "AN", "AS", "EU", "NA", "OC", "SA"}

// statusAPIKinds are the formats of internal/discovery (discovery.StatusAPIKinds).
var statusAPIKinds = []string{"", "statuspage_io", "incident_io", "instatus", "betterstack", "status_io", "google_cloud", "aws_health_rss", "azure_rss", "rss", "atom", "cachet", "cachet_v3", "custom"}

const (
	maxNameLen = 200
	maxNoteLen = 2000
	maxTags    = 32
	// maxConfigIntervalSec is the slowest interval a target can ask for.
	maxConfigIntervalSec = 86400
)

func isCountry(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

func isHTTPURL(s string) bool {
	return (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) && !strings.ContainsAny(s, " \t\r\n") && len(s) <= 2048
}

func upperPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.ToUpper(strings.TrimSpace(*p))
	if v == "" {
		return nil
	}
	return &v
}

func cleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// NormalizeTarget brings an input into its canonical form: trimmed strings,
// lower-case slug, host and tags, upper-case country codes, sorted lists
// without duplicates. CheckTarget expects a normalized input.
func NormalizeTarget(in *TargetInput) {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Name = strings.TrimSpace(in.Name)
	in.Category = strings.TrimSpace(in.Category)
	in.Host = netpolicy.CanonicalHost(in.Host)
	in.Country = upperPtr(in.Country)
	in.Continent = upperPtr(in.Continent)
	in.RegionName = strings.TrimSpace(in.RegionName)
	in.City = strings.TrimSpace(in.City)
	in.Scope = strings.TrimSpace(in.Scope)
	if in.Scope == "" {
		in.Scope = "regional"
	}
	if in.ASN != nil && *in.ASN == 0 {
		in.ASN = nil
	}

	protocols := make([]string, 0, len(in.Protocols))
	for _, p := range in.Protocols {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !slices.Contains(protocols, p) {
			protocols = append(protocols, p)
		}
	}
	sort.Strings(protocols)
	in.Protocols = protocols

	ports := make([]int, 0, len(in.Ports))
	for _, p := range in.Ports {
		if !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	sort.Ints(ports)
	in.Ports = ports

	config := make(map[string]TypeConfig, len(in.MeasurementConfig))
	for typ, cfg := range in.MeasurementConfig {
		trimmed := bytes.TrimSpace(cfg.Params)
		if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "{}" {
			cfg.Params = nil
		} else {
			cfg.Params = json.RawMessage(trimmed)
		}
		if cfg.Params == nil && cfg.IntervalSec == 0 && cfg.Port == 0 {
			continue
		}
		config[strings.ToLower(strings.TrimSpace(typ))] = cfg
	}
	in.MeasurementConfig = config

	in.ApprovalBasis = strings.TrimSpace(in.ApprovalBasis)
	in.ApprovalNote = strings.TrimSpace(in.ApprovalNote)
	in.SourceRef = strings.TrimSpace(in.SourceRef)
	in.SourceURL = strings.TrimSpace(in.SourceURL)
	in.License = strings.TrimSpace(in.License)
	in.Tags = cleanTags(in.Tags)
}

// paramBase is the smallest valid params object of a type. A target's own
// params are checked laid over it, because they are only complete together
// with a plan (a plan brings the query name, the target brings the TLS name).
func paramBase(t protocol.MeasurementType) json.RawMessage {
	if t == protocol.TypeDNS {
		return json.RawMessage(`{"qname":"example.com","qtype":"A"}`)
	}
	return json.RawMessage(`{}`)
}

// CheckHost checks the host of a target: an IP literal must be a public
// address of the stated family, a hostname must be fully qualified and must
// not be a special-use name. What a hostname resolves to is checked by
// Revalidate and, at connect time, by every agent.
func CheckHost(host string, ipVersion int) []FieldError {
	var errs []FieldError
	bad := func(code, format string, args ...any) {
		errs = append(errs, FieldError{Field: "host", Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if host == "" {
		bad("required", "host is required")
		return errs
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			bad("address_not_public", "an address with a zone is not a public address")
			return errs
		}
		if reason := netpolicy.CheckAddr(addr); reason != netpolicy.Allowed {
			bad("address_not_public", "%s is not a public address (%s)", host, reason)
		}
		want := 6
		if addr.Unmap().Is4() {
			want = 4
		}
		if ipVersion != want {
			errs = append(errs, FieldError{Field: "ip_version", Code: "family_mismatch",
				Message: fmt.Sprintf("host is an IPv%d address, ip_version must be %d", want, want)})
		}
		return errs
	}
	if !params.ValidHostname(host, false) {
		bad("invalid_host", "%q is neither an IP address nor a valid hostname", host)
		return errs
	}
	if netpolicy.CheckHostname(host) != netpolicy.Allowed {
		bad("host_not_public", "%q is not a public hostname (single label or special-use name)", host)
	}
	// A name whose last label is numeric is read as an address by some
	// resolvers ("1.2.3.4.5", "0x7f.1").
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last != "" && last[0] >= '0' && last[0] <= '9' {
		bad("invalid_host", "the top-level label of %q starts with a digit", host)
	}
	return errs
}

// CheckTarget returns every problem of a normalized target input that can be
// found without the database and without the network. An empty result means
// the input may be stored.
func CheckTarget(in *TargetInput) []FieldError {
	var errs []FieldError
	bad := func(field, code, format string, args ...any) {
		errs = append(errs, FieldError{Field: field, Code: code, Message: fmt.Sprintf(format, args...)})
	}

	if !slugRe.MatchString(in.Slug) || len(in.Slug) > 100 {
		bad("slug", "invalid_slug", "slug must be lower-case letters, digits and single hyphens (at most 100 characters)")
	}
	if in.Name == "" || len(in.Name) > maxNameLen {
		bad("name", "required", "name is required (at most %d characters)", maxNameLen)
	}
	if !slices.Contains(TargetCategories, in.Category) {
		bad("category", "unknown", "category %q unknown", in.Category)
	}
	if !slices.Contains(TargetScopes, in.Scope) {
		bad("scope", "unknown", "scope %q unknown", in.Scope)
	}
	if in.IPVersion != 0 && in.IPVersion != 4 && in.IPVersion != 6 {
		bad("ip_version", "unknown", "ip_version must be 0, 4 or 6")
	}
	errs = append(errs, CheckHost(in.Host, in.IPVersion)...)

	// Anchors are NetPulse nodes that offer an endpoint, or throughput
	// endpoints the platform runs. Only they may use ports outside the allow
	// list and be the target of throughput tests.
	if in.Category == CategoryThroughput {
		errs = append(errs, checkThroughputTarget(in)...)
	} else if in.IsAnchor != (in.Category == "anchor") {
		bad("is_anchor", "anchor_mismatch", "is_anchor and the category anchor go together")
	}
	if in.AnchorNodeID != "" && !in.IsAnchor {
		bad("anchor_node_id", "anchor_mismatch", "anchor_node_id needs is_anchor")
	}

	// Location.
	if in.ASN != nil && (*in.ASN < 0 || *in.ASN > 4294967295) {
		bad("asn", "out_of_range", "asn %d is not an AS number", *in.ASN)
	}
	if in.Country != nil && !isCountry(*in.Country) {
		bad("country", "invalid", "country %q is not an ISO 3166-1 alpha-2 code", *in.Country)
	}
	if in.Continent != nil && !slices.Contains(continents, *in.Continent) {
		bad("continent", "unknown", "continent %q unknown", *in.Continent)
	}
	if (in.Latitude == nil) != (in.Longitude == nil) {
		bad("latitude", "incomplete", "latitude and longitude must be set together")
	} else if in.Latitude != nil && (*in.Latitude < -90 || *in.Latitude > 90 || *in.Longitude < -180 || *in.Longitude > 180) {
		bad("latitude", "out_of_range", "coordinates out of range")
	}
	if in.GeoAccuracyKm != nil && (*in.GeoAccuracyKm < 0 || *in.GeoAccuracyKm > 20000) {
		bad("geo_accuracy_km", "out_of_range", "geo_accuracy_km outside 0..20000")
	}
	if in.Anycast && in.Scope != "global" && in.Scope != "continental" {
		bad("scope", "anycast_scope", "an anycast target has scope global or continental")
	}
	if !in.Anycast && (in.Scope == "regional" || in.Scope == "local") && in.Latitude == nil && in.Country == nil {
		bad("scope", "location_required", "a target with scope %s needs coordinates or a country, otherwise no node counts as near", in.Scope)
	}

	// Protocols and ports.
	if len(in.Protocols) == 0 {
		bad("protocols", "required", "protocols is empty")
	}
	allowed := map[int]bool{}
	for _, proto := range in.Protocols {
		typ := protocol.MeasurementType(proto)
		if !params.KnownType(typ) {
			bad("protocols", "unknown", "protocol %q unknown", proto)
			continue
		}
		if typ == protocol.TypeThroughput && in.Category != CategoryThroughput {
			bad("protocols", "throughput_needs_category", "throughput is only measured against targets of category throughput")
		}
		for _, port := range protocol.AllowedPorts[typ] {
			allowed[port] = true
		}
	}
	if len(in.Ports) > 16 {
		bad("ports", "too_many", "at most 16 ports")
	}
	for _, port := range in.Ports {
		switch {
		case port < 1 || port > 65535:
			bad("ports", "out_of_range", "port %d outside 1..65535", port)
		case !in.IsAnchor && !allowed[port]:
			bad("ports", "port_not_allowed", "port %d is not on the allow list of the listed protocols", port)
		}
	}
	types := make([]string, 0, len(in.MeasurementConfig))
	for typ := range in.MeasurementConfig {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		cfg := in.MeasurementConfig[typ]
		field := "measurement_config." + typ
		mt := protocol.MeasurementType(typ)
		if !slices.Contains(in.Protocols, typ) {
			bad(field, "not_in_protocols", "measurement_config has %q, which is not in protocols", typ)
			continue
		}
		if !params.KnownType(mt) {
			continue
		}
		if cfg.IntervalSec != 0 && (cfg.IntervalSec < params.MinIntervalSec(mt) || cfg.IntervalSec > maxConfigIntervalSec) {
			bad(field, "interval_out_of_range", "%s interval_sec %d outside %d..%d", typ, cfg.IntervalSec, params.MinIntervalSec(mt), maxConfigIntervalSec)
		}
		if cfg.Port != 0 {
			if !slices.Contains(in.Ports, cfg.Port) {
				bad(field, "port_not_listed", "%s port %d is not in ports", typ, cfg.Port)
			} else if !in.IsAnchor && !slices.Contains(protocol.AllowedPorts[mt], cfg.Port) {
				bad(field, "port_not_allowed", "%s port %d is not on the allow list of the type", typ, cfg.Port)
			}
		}
		if len(cfg.Params) > 4096 {
			bad(field, "params_too_large", "%s params are larger than 4096 bytes", typ)
			continue
		}
		merged, err := params.Merge(paramBase(mt), cfg.Params)
		if err == nil {
			err = params.Validate(mt, merged, in.IsAnchor)
		}
		if err != nil {
			bad(field, "invalid_params", "%v", err)
		}
	}

	// Budget.
	if in.Priority < 1 || in.Priority > 100 {
		bad("priority", "out_of_range", "priority %d outside 1..100", in.Priority)
	}
	if in.MaxRequestsPerMin < 1 || in.MaxRequestsPerMin > MaxTargetRequestsPerMin {
		bad("max_requests_per_min", "out_of_range", "max_requests_per_min %d outside 1..%d", in.MaxRequestsPerMin, MaxTargetRequestsPerMin)
	}
	if in.MaxNodes < 1 || in.MaxNodes > MaxTargetNodes {
		bad("max_nodes", "out_of_range", "max_nodes %d outside 1..%d", in.MaxNodes, MaxTargetNodes)
	}
	if in.MinNodes < 1 || in.MinNodes > in.MaxNodes {
		bad("min_nodes", "out_of_range", "min_nodes %d outside 1..max_nodes", in.MinNodes)
	}

	// Provenance.
	if in.ApprovalBasis != "" && !slices.Contains(ApprovalBases, in.ApprovalBasis) {
		bad("approval_basis", "unknown", "approval_basis %q unknown", in.ApprovalBasis)
	}
	if len(in.ApprovalNote) > maxNoteLen {
		bad("approval_note", "too_long", "approval_note is longer than %d characters", maxNoteLen)
	}
	if in.SourceURL != "" && !isHTTPURL(in.SourceURL) {
		bad("source_url", "invalid", "source_url must be an http or https URL")
	}
	if len(in.Tags) > maxTags {
		bad("tags", "too_many", "at most %d tags", maxTags)
	}
	for _, tag := range in.Tags {
		if len(tag) > 64 || strings.ContainsAny(tag, " ,\t\n") {
			bad("tags", "invalid", "tag %q is longer than 64 characters or contains a space or comma", tag)
		}
	}
	return errs
}

func checkProvider(in *ProviderInput) []FieldError {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Name = strings.TrimSpace(in.Name)
	in.Country = upperPtr(in.Country)
	if in.Kind == "" {
		in.Kind = "other"
	}
	var errs []FieldError
	bad := func(field, code, format string, args ...any) {
		errs = append(errs, FieldError{Field: field, Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if !slugRe.MatchString(in.Slug) || len(in.Slug) > 100 {
		bad("slug", "invalid_slug", "slug must be lower-case letters, digits and single hyphens (at most 100 characters)")
	}
	if in.Name == "" || len(in.Name) > maxNameLen {
		bad("name", "required", "name is required (at most %d characters)", maxNameLen)
	}
	if !slices.Contains(ProviderKinds, in.Kind) {
		bad("kind", "unknown", "kind %q unknown", in.Kind)
	}
	for field, v := range map[string]string{"website": in.Website, "status_page_url": in.StatusPageURL, "status_api_url": in.StatusAPIURL} {
		if v != "" && !isHTTPURL(v) {
			bad(field, "invalid", "%s must be an http or https URL", field)
		}
	}
	if !slices.Contains(statusAPIKinds, in.StatusAPIKind) {
		bad("status_api_kind", "unknown", "status_api_kind %q unknown", in.StatusAPIKind)
	}
	if (in.StatusAPIKind == "") != (in.StatusAPIURL == "") {
		bad("status_api_url", "incomplete", "status_api_url and status_api_kind must be set together")
	}
	if in.Country != nil && !isCountry(*in.Country) {
		bad("country", "invalid", "country %q is not an ISO 3166-1 alpha-2 code", *in.Country)
	}
	sort.Slice(errs, func(a, b int) bool { return errs[a].Field < errs[b].Field })
	return errs
}

func jsonObject(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return json.RawMessage("{}"), true
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(trimmed, &m) != nil {
		return nil, false
	}
	return json.RawMessage(trimmed), true
}

func checkEntity(in *EntityInput) []FieldError {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Name = strings.TrimSpace(in.Name)
	in.Country = upperPtr(in.Country)
	in.Continent = upperPtr(in.Continent)
	in.Tags = cleanTags(in.Tags)
	if in.ASN != nil && *in.ASN == 0 {
		in.ASN = nil
	}
	var errs []FieldError
	bad := func(field, code, format string, args ...any) {
		errs = append(errs, FieldError{Field: field, Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if !slices.Contains(EntityKinds, in.Kind) {
		bad("kind", "unknown", "kind %q unknown", in.Kind)
	}
	if !slugRe.MatchString(in.Slug) || len(in.Slug) > 100 {
		bad("slug", "invalid_slug", "slug must be lower-case letters, digits and single hyphens (at most 100 characters)")
	}
	if in.Name == "" || len(in.Name) > maxNameLen {
		bad("name", "required", "name is required (at most %d characters)", maxNameLen)
	}
	if in.ASN != nil && (*in.ASN < 0 || *in.ASN > 4294967295) {
		bad("asn", "out_of_range", "asn %d is not an AS number", *in.ASN)
	}
	if in.Country != nil && !isCountry(*in.Country) {
		bad("country", "invalid", "country %q is not an ISO 3166-1 alpha-2 code", *in.Country)
	}
	if in.Continent != nil && !slices.Contains(continents, *in.Continent) {
		bad("continent", "unknown", "continent %q unknown", *in.Continent)
	}
	if (in.Latitude == nil) != (in.Longitude == nil) {
		bad("latitude", "incomplete", "latitude and longitude must be set together")
	} else if in.Latitude != nil && (*in.Latitude < -90 || *in.Latitude > 90 || *in.Longitude < -180 || *in.Longitude > 180) {
		bad("latitude", "out_of_range", "coordinates out of range")
	}
	if in.Website != "" && !isHTTPURL(in.Website) {
		bad("website", "invalid", "website must be an http or https URL")
	}
	var ok bool
	if in.ExternalIDs, ok = jsonObject(in.ExternalIDs); !ok {
		bad("external_ids", "invalid", "external_ids must be a JSON object")
	}
	if in.Attributes, ok = jsonObject(in.Attributes); !ok {
		bad("attributes", "invalid", "attributes must be a JSON object")
	}
	return errs
}
