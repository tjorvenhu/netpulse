package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/params"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Issue is one finding of Check.
type Issue struct {
	File    string // file of the entry, "" if not known
	Kind    string // provider, entity, target, plan
	Slug    string
	Message string
}

func (i Issue) String() string {
	return fmt.Sprintf("%s %s %q: %s", i.File, i.Kind, i.Slug, i.Message)
}

var slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Closed vocabularies of the PostgreSQL schema (0001_init.sql).
var (
	ProviderKinds = []string{"isp", "cloud", "cdn", "dns", "hosting", "transit", "ixp_operator", "content", "research", "other"}
	EntityKinds   = []string{
		"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "isp", "cloud_provider", "cloud_region",
		"cloud_zone", "datacenter", "ixp", "transit", "cdn", "service", "anchor", "submarine_cable", "status_page",
	}
	TargetCategories = []string{
		"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "cloud", "cdn", "ixp", "isp",
		"service", "anchor", "ntp", "reference", "test",
	}
	Scopes         = []string{"global", "continental", "regional", "local"}
	ApprovalBases  = []string{"public_service", "operator_documented", "own_infrastructure", "explicit_permission"}
	Buckets        = []string{"regional", "global_reference", "supra_regional", "diagnostic", "node_to_node"}
	Continents     = []string{"AF", "AN", "AS", "EU", "NA", "OC", "SA"}
	StatusAPIKinds = []string{"", "statuspage_io", "incident_io", "instatus", "betterstack", "status_io", "google_cloud", "aws_health_rss", "azure_rss", "rss", "atom", "cachet", "cachet_v3", "custom"}
	TrustLevels    = []string{"", "pending", "reduced", "trusted"}
)

// Budget ceilings for built-in targets. A catalog entry is a promise to a
// third party, so the ceilings are deliberately low.
const (
	MaxCatalogRequestsPerMin = 240
	MaxCatalogNodes          = 100
	MaxTaskTimeoutMs         = protocol.MaxTaskTimeoutMs
)

func isCountry(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

func isHTTPS(s string) bool {
	return strings.HasPrefix(s, "https://") && len(s) > len("https://") && !strings.ContainsAny(s, " \t\n")
}

func toRaw(m map[string]any) json.RawMessage {
	if len(m) == 0 {
		return json.RawMessage("{}")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return raw
}

// RawParams returns the params of a type config as JSON ("{}" when empty).
func (c TypeConfig) RawParams() json.RawMessage { return toRaw(c.Params) }

// RawParams returns the plan params as JSON ("{}" when empty).
func (p Plan) RawParams() json.RawMessage { return toRaw(p.Params) }

// IsAnycast reports the anycast flag of a target (false when not set).
func (t Target) IsAnycast() bool { return t.Anycast != nil && *t.Anycast }

// PlanSelects reports whether the plan's target selector picks the target.
// Fields of the selector are combined with AND, values inside a field with
// OR. The target must list the plan's measurement type in its protocols.
// This is the same rule the scheduler applies to database rows.
func PlanSelects(p Plan, t Target) bool {
	if !slices.Contains(t.Protocols, p.MeasurementType) {
		return false
	}
	s := p.TargetSelector
	if len(s.Categories) > 0 && !slices.Contains(s.Categories, t.Category) {
		return false
	}
	if len(s.TargetSlugs) > 0 && !slices.Contains(s.TargetSlugs, t.Slug) {
		return false
	}
	if len(s.Countries) > 0 && !slices.Contains(s.Countries, t.Country) {
		return false
	}
	if len(s.Tags) > 0 {
		hit := false
		for _, tag := range s.Tags {
			if slices.Contains(t.Tags, tag) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// Check validates the whole catalog without touching the network: closed
// vocabularies, references, host syntax, ports against protocol.AllowedPorts,
// params against the protocol hard limits, intervals, budgets and provenance.
// An empty result means every entry may be loaded.
func Check(cat *Catalog) []Issue {
	var issues []Issue
	add := func(file, kind, slug, format string, args ...any) {
		issues = append(issues, Issue{File: file, Kind: kind, Slug: slug, Message: fmt.Sprintf(format, args...)})
	}

	providers := map[string]bool{}
	for _, p := range cat.Providers {
		providers[p.Slug] = true
		bad := func(format string, args ...any) { add("", "provider", p.Slug, format, args...) }
		if !slugRe.MatchString(p.Slug) {
			bad("slug must be lower-case letters, digits and single hyphens")
		}
		if strings.TrimSpace(p.Name) == "" {
			bad("name is empty")
		}
		if !slices.Contains(ProviderKinds, p.Kind) {
			bad("kind %q unknown", p.Kind)
		}
		if !isHTTPS(p.Website) {
			bad("website must be an https URL")
		}
		if p.StatusPageURL != "" && !isHTTPS(p.StatusPageURL) {
			bad("status_page_url must be an https URL")
		}
		if !slices.Contains(StatusAPIKinds, p.StatusAPIKind) {
			bad("status_api_kind %q unknown", p.StatusAPIKind)
		}
		if (p.StatusAPIKind == "") != (p.StatusAPIURL == "") {
			bad("status_api_url and status_api_kind must be set together")
		}
		if p.StatusAPIURL != "" && !isHTTPS(p.StatusAPIURL) {
			bad("status_api_url must be an https URL")
		}
		if p.Country != "" && !isCountry(p.Country) {
			bad("country %q is not an ISO 3166-1 alpha-2 code", p.Country)
		}
	}

	entities := map[string]bool{}
	for _, e := range cat.Entities {
		entities[e.Kind+"/"+e.Slug] = true
	}
	for _, e := range cat.Entities {
		key := e.Kind + "/" + e.Slug
		bad := func(format string, args ...any) { add("", "entity", key, format, args...) }
		if !slugRe.MatchString(e.Slug) {
			bad("slug must be lower-case letters, digits and single hyphens")
		}
		if !slices.Contains(EntityKinds, e.Kind) {
			bad("kind %q unknown", e.Kind)
		}
		if strings.TrimSpace(e.Name) == "" {
			bad("name is empty")
		}
		if e.Provider != "" && !providers[e.Provider] {
			bad("provider %q is not defined", e.Provider)
		}
		if e.Parent != "" && !entities[e.Parent] {
			bad("parent %q is not defined", e.Parent)
		}
		if e.Country != "" && !isCountry(e.Country) {
			bad("country %q is not an ISO 3166-1 alpha-2 code", e.Country)
		}
		if e.Continent != "" && !slices.Contains(Continents, e.Continent) {
			bad("continent %q unknown", e.Continent)
		}
		if (e.Latitude == nil) != (e.Longitude == nil) {
			bad("latitude and longitude must be set together")
		}
		if e.Latitude != nil && (*e.Latitude < -90 || *e.Latitude > 90 || *e.Longitude < -180 || *e.Longitude > 180) {
			bad("coordinates out of range")
		}
		if e.Website != "" && !isHTTPS(e.Website) {
			bad("website must be an https URL")
		}
		if e.SourceURL != "" && !isHTTPS(e.SourceURL) {
			bad("source_url must be an https URL")
		}
	}

	planSlugs := map[string]bool{}
	for _, p := range cat.Plans {
		planSlugs[p.Slug] = true
		bad := func(format string, args ...any) { add("", "plan", p.Slug, format, args...) }
		if !slugRe.MatchString(p.Slug) {
			bad("slug must be lower-case letters, digits and single hyphens")
		}
		if strings.TrimSpace(p.Name) == "" {
			bad("name is empty")
		}
		typ := protocol.MeasurementType(p.MeasurementType)
		if !params.KnownType(typ) {
			bad("measurement_type %q unknown", p.MeasurementType)
			continue
		}
		if typ == protocol.TypeThroughput {
			bad("throughput is never part of the built-in plans")
		}
		if !slices.Contains(Buckets, p.Bucket) || p.Bucket == "diagnostic" {
			bad("bucket %q is not a bucket for recurring plans", p.Bucket)
		}
		if !slices.Contains([]string{"draft", "active", "paused"}, p.Status) {
			bad("status %q not allowed for a built-in plan", p.Status)
		}
		if p.IntervalSec < params.MinIntervalSec(typ) {
			bad("interval_sec %d below the protocol minimum %d", p.IntervalSec, params.MinIntervalSec(typ))
		}
		if p.TimeoutMs <= 0 || p.TimeoutMs > MaxTaskTimeoutMs {
			bad("timeout_ms %d outside 1..%d", p.TimeoutMs, MaxTaskTimeoutMs)
		}
		if p.Priority < 1 || p.Priority > 100 {
			bad("priority %d outside 1..100", p.Priority)
		}
		if p.NodesPerTarget < 1 || p.NodesPerTarget > MaxCatalogNodes {
			bad("nodes_per_target %d outside 1..%d", p.NodesPerTarget, MaxCatalogNodes)
		}
		if p.MinDistinctASNs < 0 || p.MinDistinctASNs > p.NodesPerTarget {
			bad("min_distinct_asns %d outside 0..nodes_per_target", p.MinDistinctASNs)
		}
		if p.MaxDistanceKm != nil && *p.MaxDistanceKm <= 0 {
			bad("max_distance_km must be positive")
		}
		for _, v := range p.IPVersions {
			if v != 4 && v != 6 {
				bad("ip_versions may only contain 4 and 6")
			}
		}
		for _, c := range p.TargetSelector.Categories {
			if !slices.Contains(TargetCategories, c) {
				bad("target_selector category %q unknown", c)
			}
		}
		if !slices.Contains(TrustLevels, p.NodeSelector.MinTrust) {
			bad("node_selector min_trust %q unknown", p.NodeSelector.MinTrust)
		}
		if err := params.Validate(typ, p.RawParams(), slices.Contains(p.TargetSelector.Categories, "anchor")); err != nil {
			bad("%v", err)
		}
	}

	type hostKey struct {
		host string
		ipv  int
	}
	seenHost := map[hostKey]string{}
	for _, t := range cat.Targets {
		file := cat.TargetFile[t.Slug]
		bad := func(format string, args ...any) { add(file, "target", t.Slug, format, args...) }
		if !slugRe.MatchString(t.Slug) {
			bad("slug must be lower-case letters, digits and single hyphens")
		}
		if strings.TrimSpace(t.Name) == "" {
			bad("name is empty")
		}
		if !slices.Contains(TargetCategories, t.Category) {
			bad("category %q unknown", t.Category)
		}
		if t.Category == "anchor" || t.Category == "test" {
			bad("category %q is not allowed in the built-in catalog", t.Category)
		}
		if t.Provider != "" && !providers[t.Provider] {
			bad("provider %q is not defined", t.Provider)
		}
		if t.Entity != "" && !entities[t.Entity] {
			bad("entity %q is not defined", t.Entity)
		}

		// Host and address family.
		if t.Host != strings.ToLower(t.Host) || strings.TrimSpace(t.Host) != t.Host {
			bad("host must be lower case without spaces")
		}
		if addr, err := netip.ParseAddr(t.Host); err == nil {
			want := 6
			if addr.Is4() {
				want = 4
			}
			if t.IPVersion != want {
				bad("host is an IPv%d literal, ip_version must be %d", want, want)
			}
		} else {
			if !params.ValidHostname(t.Host, false) || !strings.Contains(t.Host, ".") {
				bad("host %q is neither an IP literal nor a fully qualified hostname", t.Host)
			}
			if t.IPVersion != 0 && t.IPVersion != 4 && t.IPVersion != 6 {
				bad("ip_version must be 0, 4 or 6")
			}
		}
		key := hostKey{t.Host, t.IPVersion}
		if prev, dup := seenHost[key]; dup {
			bad("duplicate of target %q (same host and ip_version)", prev)
		}
		seenHost[key] = t.Slug

		// Location.
		if t.Country != "" && !isCountry(t.Country) {
			bad("country %q is not an ISO 3166-1 alpha-2 code", t.Country)
		}
		if t.Continent != "" && !slices.Contains(Continents, t.Continent) {
			bad("continent %q unknown", t.Continent)
		}
		if !slices.Contains(Scopes, t.Scope) {
			bad("scope %q unknown", t.Scope)
		}
		if (t.Latitude == nil) != (t.Longitude == nil) {
			bad("latitude and longitude must be set together")
		}
		if t.Latitude != nil && (*t.Latitude < -90 || *t.Latitude > 90 || *t.Longitude < -180 || *t.Longitude > 180) {
			bad("coordinates out of range")
		}
		if t.IsAnycast() && t.Scope != "global" && t.Scope != "continental" {
			bad("an anycast target has scope global or continental")
		}
		if !t.IsAnycast() && t.Scope != "global" {
			if t.Latitude == nil {
				bad("a target with scope %q needs approximate coordinates", t.Scope)
			} else if t.GeoAccuracyKm <= 0 {
				bad("coordinates need geo_accuracy_km")
			}
			if t.Country == "" || t.Continent == "" {
				bad("a target with scope %q needs country and continent", t.Scope)
			}
		}

		// Protocols and ports.
		if len(t.Protocols) == 0 {
			bad("protocols is empty")
		}
		allowed := map[int]bool{}
		for _, proto := range t.Protocols {
			typ := protocol.MeasurementType(proto)
			if !params.KnownType(typ) {
				bad("protocol %q unknown", proto)
				continue
			}
			if typ == protocol.TypeThroughput {
				bad("throughput is only allowed against anchors")
			}
			for _, port := range protocol.AllowedPorts[typ] {
				allowed[port] = true
			}
		}
		for _, port := range t.Ports {
			if !allowed[port] {
				bad("port %d is not on protocol.AllowedPorts for the listed protocols", port)
			}
		}
		for typ, cfg := range t.MeasurementConfig {
			mt := protocol.MeasurementType(typ)
			if !slices.Contains(t.Protocols, typ) {
				bad("measurement_config has %q, which is not in protocols", typ)
				continue
			}
			if cfg.IntervalSec != 0 && cfg.IntervalSec < params.MinIntervalSec(mt) {
				bad("%s interval_sec %d below the protocol minimum %d", typ, cfg.IntervalSec, params.MinIntervalSec(mt))
			}
			if cfg.Port != 0 && (!slices.Contains(t.Ports, cfg.Port) || !slices.Contains(protocol.AllowedPorts[mt], cfg.Port)) {
				bad("%s port %d must be in ports and allowed for the type", typ, cfg.Port)
			}
		}
		if t.Category == "dns_tld" || t.Category == "dns_authoritative" {
			if q, _ := t.MeasurementConfig["dns"].Params["qname"].(string); q == "" {
				bad("an authoritative server needs measurement_config.dns.params.qname (its zone)")
			}
		}

		// Every plan that would pick this target must produce valid params and
		// a port, or cleanly not apply (the target lacks the port).
		usable := map[string]bool{}
		for _, p := range cat.Plans {
			if !PlanSelects(p, t) {
				continue
			}
			typ := protocol.MeasurementType(p.MeasurementType)
			cfg := t.MeasurementConfig[p.MeasurementType]
			merged, err := params.Merge(p.RawParams(), cfg.RawParams())
			if err != nil {
				bad("plan %s: %v", p.Slug, err)
				continue
			}
			if err := params.Validate(typ, merged, false); err != nil {
				bad("plan %s: %v", p.Slug, err)
				continue
			}
			if _, err := params.PortFor(typ, merged, cfg.Port, t.Ports, false); err != nil {
				if errors.Is(err, params.ErrPortUnavailable) {
					continue
				}
				bad("plan %s: %v", p.Slug, err)
				continue
			}
			usable[p.MeasurementType] = true
		}
		if len(cat.Plans) > 0 {
			for _, proto := range t.Protocols {
				if !usable[proto] {
					bad("protocol %q is listed but no built-in plan can measure it (check ports and category)", proto)
				}
			}
		}

		// Budget.
		if t.Priority < 1 || t.Priority > 100 {
			bad("priority %d outside 1..100", t.Priority)
		}
		if t.MaxRequestsPerMin < 1 || t.MaxRequestsPerMin > MaxCatalogRequestsPerMin {
			bad("max_requests_per_min %d outside 1..%d", t.MaxRequestsPerMin, MaxCatalogRequestsPerMin)
		}
		if t.MaxNodes < 1 || t.MaxNodes > MaxCatalogNodes {
			bad("max_nodes %d outside 1..%d", t.MaxNodes, MaxCatalogNodes)
		}
		if t.MinNodes < 1 || t.MinNodes > t.MaxNodes {
			bad("min_nodes %d outside 1..max_nodes", t.MinNodes)
		}

		// Provenance.
		if !slices.Contains(ApprovalBases, t.ApprovalBasis) {
			bad("approval_basis %q is not a documented basis", t.ApprovalBasis)
		}
		if len(strings.TrimSpace(t.ApprovalNote)) < 20 {
			bad("approval_note must say what the operator documents")
		}
		if !isHTTPS(t.SourceURL) {
			bad("source_url must be an https URL of the operator or the registry that lists the endpoint")
		}
	}
	return issues
}
