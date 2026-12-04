package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Closed vocabularies of the schema (CHECK constraints of 0001_init.sql).
var (
	targetCategories = []string{"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "cloud", "cdn", "ixp", "isp",
		"service", "anchor", "ntp", "reference", "test", "throughput"}
	targetScopes   = []string{"global", "continental", "regional", "local"}
	targetStatuses = []string{"pending_review", "approved", "rejected", "disabled", "opted_out"}
	approvalBases  = []string{"", "public_service", "operator_documented", "own_infrastructure", "explicit_permission", "community_submitted"}
	buckets        = []string{"regional", "global_reference", "supra_regional", "diagnostic", "node_to_node"}
	networkTypes   = []string{"DC", "RES", "MOB", "ENT", "EDU", "UNK"}
	// A plan cannot ask for quarantined or revoked nodes: they never measure.
	selectableTrust = []string{"pending", "reduced", "trusted"}
	providerKinds   = []string{"isp", "cloud", "cdn", "dns", "hosting", "transit", "ixp_operator", "content", "research", "other"}
	entityKinds     = []string{"dns_resolver", "dns_root", "dns_tld", "dns_authoritative", "isp", "cloud_provider", "cloud_region",
		"cloud_zone", "datacenter", "ixp", "transit", "cdn", "service", "anchor", "submarine_cable", "status_page"}
)

// Ranges this API accepts. The schema has no bounds for them; these keep a
// typing mistake from becoming load on a target or on the nodes.
const (
	maxTargetRequestsPerMin = 6000
	maxTargetNodes          = 1000
	maxTargetPorts          = 16
	maxTags                 = 20
	maxTaskIntervalSec      = 86400
	minTaskTimeoutMs        = 100
	maxASN                  = 4294967295
)

func typeNames() []string {
	out := make([]string, len(protocol.AllTypes))
	for i, t := range protocol.AllTypes {
		out[i] = string(t)
	}
	return out
}

func isType(s string) bool { return contains(typeNames(), s) }

var (
	slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	tagRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
)

// slugify derives a slug from a name.
func slugify(name string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return s
}

// Names that never leave a host or a local network.
var localTLDs = map[string]bool{"localhost": true, "local": true, "internal": true, "invalid": true, "onion": true, "lan": true}

// hostnameProblem checks a lower-case host name without trailing dot.
// minLabels is 2 for a target (a fully qualified name), 1 for a query name.
func hostnameProblem(h string, minLabels int) string {
	if len(h) == 0 || len(h) > 253 {
		return "must be a host name of at most 253 characters"
	}
	labels := strings.Split(h, ".")
	if len(labels) < minLabels {
		return "must be a fully qualified host name"
	}
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "must be a host name: labels have 1 to 63 characters and do not start or end with a hyphen"
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' && minLabels == 1) {
				return "must be a host name of letters, digits and hyphens"
			}
		}
	}
	last := labels[len(labels)-1]
	if _, err := strconv.Atoi(last); err == nil {
		return "must not end in a numeric label"
	}
	if minLabels > 1 && localTLDs[last] {
		return "must be a name of the public Internet"
	}
	return ""
}

// normalizeHost returns the canonical form of a target host: an IP literal
// or a lower-case fully qualified name. addr is valid for a literal.
// Addresses that are not public are refused unless the target is an anchor
// (own infrastructure may live in private space). The agent checks every
// address again at connection time.
func normalizeHost(host string, anchor bool) (out string, addr netip.Addr, problem string) {
	host = strings.ToLower(strings.TrimSpace(host))
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		if a.Zone() != "" {
			return "", netip.Addr{}, "must not carry a zone"
		}
		if !a.IsGlobalUnicast() || a.IsLoopback() || a.IsLinkLocalUnicast() || (a.IsPrivate() && !anchor) {
			return "", netip.Addr{}, "must be a public unicast address"
		}
		return a.String(), a, ""
	}
	host = strings.TrimSuffix(host, ".")
	if strings.ContainsAny(host, "/:@ ") {
		return "", netip.Addr{}, "must be a host name or an IP address, without scheme, port or path"
	}
	if p := hostnameProblem(host, 2); p != "" {
		return "", netip.Addr{}, p
	}
	return host, netip.Addr{}, ""
}

// portProblems checks the ports of a target against protocol.AllowedPorts:
// every port must be allowed for one of the target's protocols, and every
// protocol that uses a port needs one of its own. Anchors are exempt from the
// list, as in the agent.
func portProblems(protocols []string, ports []int, anchor bool) []string {
	var out []string
	seen := map[int]bool{}
	for _, p := range ports {
		if p < 1 || p > 65535 {
			out = append(out, fmt.Sprintf("port %d is not a port number", p))
			continue
		}
		if seen[p] {
			out = append(out, fmt.Sprintf("port %d is listed twice", p))
		}
		seen[p] = true
	}
	if len(ports) > maxTargetPorts {
		out = append(out, fmt.Sprintf("at most %d ports", maxTargetPorts))
	}
	if anchor || len(out) > 0 {
		return out
	}
	used := map[int]bool{}
	for _, name := range protocols {
		allowed, usesPorts := protocol.AllowedPorts[protocol.MeasurementType(name)]
		if !usesPorts {
			continue
		}
		has := false
		for _, p := range allowed {
			if seen[p] {
				has, used[p] = true, true
			}
		}
		if !has {
			out = append(out, fmt.Sprintf("%s needs one of the ports %s", name, intList(allowed)))
		}
	}
	for _, p := range ports {
		if !used[p] {
			out = append(out, fmt.Sprintf("port %d is not on the list of allowed ports of the target's protocols", p))
		}
	}
	return out
}

// typeHasPort reports whether the target offers a port the measurement type
// may use. Types without a port list (ping) always pass.
func typeHasPort(typ string, ports []int, anchor bool) bool {
	allowed, usesPorts := protocol.AllowedPorts[protocol.MeasurementType(typ)]
	if !usesPorts {
		return true
	}
	if anchor {
		return len(ports) > 0
	}
	for _, p := range ports {
		for _, a := range allowed {
			if p == a {
				return true
			}
		}
	}
	return false
}

func intList(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

// intervalProblem checks the interval of a recurring measurement.
func intervalProblem(typ string, sec int) string {
	min := protocol.MinTaskIntervalSec
	if typ == string(protocol.TypeTraceroute) {
		min = protocol.MinTracerouteInterval
	}
	if sec < min || sec > maxTaskIntervalSec {
		return fmt.Sprintf("must be between %d and %d seconds for %s", min, maxTaskIntervalSec, typ)
	}
	return ""
}

func strictDecode(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func isEmptyObject(raw []byte) bool {
	b := bytes.TrimSpace(raw)
	return len(b) == 0 || bytes.Equal(b, []byte("null")) || bytes.Equal(b, []byte("{}"))
}

var (
	dnsTransports = []string{"", "udp", "tcp", "dot", "doh", "doq"}
	// ANY is left out: resolvers answer it with large responses or refuse it.
	dnsQTypes  = []string{"", "A", "AAAA", "NS", "SOA", "TXT", "MX", "CNAME", "PTR", "SRV", "CAA", "DS", "DNSKEY", "HTTPS", "SVCB"}
	dnsRCodes  = []string{"", "NOERROR", "NXDOMAIN", "SERVFAIL", "REFUSED"}
	tlsMinimum = []string{"", "TLS1.0", "TLS1.1", "TLS1.2", "TLS1.3"}
)

func pathProblem(p string) string {
	if len(p) > 1024 || !strings.HasPrefix(p, "/") || hasControl(p) || strings.ContainsAny(p, " #") {
		return "must be an absolute path of at most 1024 characters"
	}
	return ""
}

// paramProblems validates the params of a measurement type against the
// limits of protocol/params.go. The agent validates again before every run.
// partial is set for the per-target overrides in measurement_config, where a
// required field may come from the plan.
func paramProblems(typ string, raw []byte, partial bool) []string {
	if b := bytes.TrimSpace(raw); len(b) > 0 && !bytes.Equal(b, []byte("null")) && b[0] != '{' {
		return []string{"must be an object"}
	}
	if isEmptyObject(raw) {
		raw = []byte("{}")
	}
	var out []string
	bad := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	within := func(name string, v, min, max int) {
		if v < min || v > max {
			bad("%s must be between %d and %d", name, min, max)
		}
	}
	oneOf := func(name, v string, allowed []string) {
		if !contains(allowed, v) {
			bad("%s must be one of: %s", name, strings.Join(allowed[1:], ", "))
		}
	}
	name := func(field, v string) {
		if v == "" {
			return
		}
		if p := hostnameProblem(strings.TrimSuffix(strings.ToLower(v), "."), 2); p != "" {
			bad("%s %s", field, p)
		}
	}
	unknown := func(err error) []string {
		return []string{"is not valid for " + typ + ": " + strings.TrimPrefix(err.Error(), "json: ")}
	}
	switch protocol.MeasurementType(typ) {
	case protocol.TypePing:
		var p protocol.PingParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		within("count", p.Count, 0, protocol.PingMaxCount)
		if p.IntervalMs != 0 {
			within("interval_ms", p.IntervalMs, protocol.PingMinIntervalMs, 5000)
		}
		within("packet_size", p.PacketSize, 0, protocol.PingMaxPacketSize)
	case protocol.TypeDNS:
		var p protocol.DNSParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		oneOf("transport", p.Transport, dnsTransports)
		oneOf("qtype", strings.ToUpper(p.QType), dnsQTypes)
		oneOf("expect_rcode", strings.ToUpper(p.ExpectRCode), dnsRCodes)
		switch {
		case p.QName == "" && !partial:
			bad("qname is required")
		case p.QName != "" && p.QName != ".":
			if msg := hostnameProblem(strings.TrimSuffix(strings.ToLower(p.QName), "."), 1); msg != "" {
				bad("qname %s", msg)
			}
		}
		if p.DoHPath != "" {
			if msg := pathProblem(p.DoHPath); msg != "" {
				bad("doh_path %s", msg)
			}
		}
		name("tls_server_name", p.TLSServerName)
		if len(p.ExpectAnswers) > 16 {
			bad("expect_answers accepts at most 16 values")
		}
		for _, a := range p.ExpectAnswers {
			if len(a) == 0 || len(a) > 255 || hasControl(a) {
				bad("expect_answers must contain values of 1 to 255 characters")
				break
			}
		}
	case protocol.TypeHTTP:
		var p protocol.HTTPParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		oneOf("scheme", p.Scheme, []string{"", "https", "http"})
		oneOf("method", p.Method, []string{"", "GET", "HEAD"})
		oneOf("http_version", p.HTTPVersion, []string{"", "1.1", "2", "3"})
		if p.Path != "" {
			if msg := pathProblem(p.Path); msg != "" {
				bad("path %s", msg)
			}
		}
		within("max_redirects", p.MaxRedirects, -1, protocol.HTTPMaxRedirects)
		if p.MaxBodyBytes < 0 || p.MaxBodyBytes > protocol.HTTPMaxBodyBytes {
			bad("max_body_bytes must be between 0 and %d", protocol.HTTPMaxBodyBytes)
		}
		if len(p.ExpectStatus) > 20 {
			bad("expect_status accepts at most 20 values")
		}
		for _, s := range p.ExpectStatus {
			if s < 100 || s > 599 {
				bad("expect_status must contain status codes from 100 to 599")
				break
			}
		}
	case protocol.TypeTCP:
		var p protocol.TCPParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
	case protocol.TypeTLS:
		var p protocol.TLSParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		name("server_name", p.ServerName)
		oneOf("min_version", p.MinVersion, tlsMinimum)
		if len(p.ALPN) > 4 {
			bad("alpn accepts at most 4 values")
		}
		for _, a := range p.ALPN {
			if len(a) == 0 || len(a) > 32 || hasControl(a) || strings.Contains(a, " ") {
				bad("alpn must contain protocol IDs of 1 to 32 characters")
				break
			}
		}
	case protocol.TypeTraceroute:
		var p protocol.TracerouteParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		oneOf("method", p.Method, []string{"", "icmp", "udp", "tcp"})
		within("max_ttl", p.MaxTTL, 0, protocol.TracerouteMaxTTL)
		within("probes_per_hop", p.ProbesPerHop, 0, protocol.TracerouteMaxProbes)
		within("hop_timeout_ms", p.HopTimeoutMs, 0, protocol.TracerouteMaxHopMs)
		within("max_silent_hops", p.MaxSilentHops, 0, protocol.TracerouteMaxTTL)
	case protocol.TypeNTP:
		var p protocol.NTPParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		within("samples", p.Samples, 0, protocol.NTPMaxSamples)
	case protocol.TypeQUIC:
		var p protocol.QUICParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		name("server_name", p.ServerName)
		if p.H3Path != "" {
			if msg := pathProblem(p.H3Path); msg != "" {
				bad("h3_path %s", msg)
			}
		}
	case protocol.TypeThroughput:
		var p protocol.ThroughputParams
		if err := strictDecode(raw, &p); err != nil {
			return unknown(err)
		}
		if p.Direction != "" || !partial {
			oneOf("direction", p.Direction, []string{"", "download", "upload"})
			if p.Direction == "" {
				bad("direction is required")
			}
		}
		within("duration_sec", p.DurationSec, 0, protocol.ThroughputMaxSec)
		if p.MaxBytes < 0 || p.MaxBytes > protocol.ThroughputMaxBytes {
			bad("max_bytes must be between 0 and %d", protocol.ThroughputMaxBytes)
		}
		within("streams", p.Streams, 0, protocol.ThroughputMaxStreams)
		oneOf("http_version", p.HTTPVersion, []string{"", "1.1", "2"})
	default:
		return []string{"cannot be checked: unknown measurement type"}
	}
	return out
}

// measurementConfigProblems checks targets.measurement_config:
// {"dns":{"params":{...},"interval_sec":120},"ping":{"interval_sec":60}}.
func measurementConfigProblems(raw []byte, protocols []string) []string {
	if isEmptyObject(raw) {
		return nil
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return []string{"must be an object keyed by measurement type"}
	}
	var out []string
	for typ, entry := range cfg {
		if !contains(protocols, typ) {
			out = append(out, typ+" is not one of the target's protocols")
			continue
		}
		var e struct {
			Params      json.RawMessage `json:"params"`
			IntervalSec *int            `json:"interval_sec"`
		}
		if err := strictDecode(entry, &e); err != nil {
			out = append(out, typ+" accepts only params and interval_sec")
			continue
		}
		if e.IntervalSec != nil {
			if msg := intervalProblem(typ, *e.IntervalSec); msg != "" {
				out = append(out, typ+".interval_sec "+msg)
			}
		}
		for _, msg := range paramProblems(typ, e.Params, true) {
			out = append(out, typ+".params: "+msg)
		}
	}
	return out
}

// urlProblem accepts "" or an absolute http(s) URL.
func urlProblem(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > 500 || hasControl(s) || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "must be an http or https URL of at most 500 characters"
	}
	return ""
}

func countryProblem(c string) string {
	if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
		return "must be an ISO 3166-1 alpha-2 country code"
	}
	return ""
}

// tags normalizes a tag list in place.
func (p *problems) tags(field string, tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if !tagRe.MatchString(t) {
			p.add(field, "must contain tags of 1 to 32 lower-case letters, digits, dots, hyphens or underscores")
			return out
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if len(out) > maxTags {
		p.add(field, "accepts at most "+strconv.Itoa(maxTags)+" tags")
	}
	return out
}

// countries normalizes a list of country codes in place.
func (p *problems) countries(field string, list []string) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		c = strings.ToUpper(strings.TrimSpace(c))
		if countryProblem(c) != "" {
			p.add(field, "must contain ISO 3166-1 alpha-2 country codes")
			return out
		}
		if !contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Blocklist matching
// ---------------------------------------------------------------------------

// blockEntry is one row of target_blocklist. The kinds match as follows:
//
//	cidr           the target host is an IP literal inside the prefix
//	hostname       the target host is exactly this name
//	domain_suffix  the target host is this name or ends in "." + name
//	asn            the target's ASN is this number
//
// A host name is not resolved here: addresses behind a name are checked by
// the agent, which gets the blocklist with its plan.
type blockEntry struct {
	Kind, Value string
}

func (b blockEntry) matches(host string, asn *int64) bool {
	host = strings.ToLower(host)
	value := strings.ToLower(strings.TrimSpace(b.Value))
	switch b.Kind {
	case "cidr":
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return false
		}
		if p, err := netip.ParsePrefix(value); err == nil {
			return p.Contains(addr.Unmap())
		}
		if a, err := netip.ParseAddr(value); err == nil {
			return a.Unmap() == addr.Unmap()
		}
	case "hostname":
		return host == strings.TrimSuffix(value, ".")
	case "domain_suffix":
		value = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(value, "*"), "."), ".")
		return value != "" && (host == value || strings.HasSuffix(host, "."+value))
	case "asn":
		n, err := strconv.ParseInt(strings.TrimPrefix(value, "as"), 10, 64)
		return err == nil && asn != nil && *asn == n
	}
	return false
}

// Smallest prefixes a cidr entry may have. A shorter one would switch off a
// large part of the registry with one request.
const (
	minBlockPrefixV4 = 8
	minBlockPrefixV6 = 16
)

// normalizeBlockValue returns the stored form of a blocklist value.
func normalizeBlockValue(kind, value string) (string, string) {
	value = strings.ToLower(strings.TrimSpace(value))
	switch kind {
	case "cidr":
		p, err := netip.ParsePrefix(value)
		if err != nil {
			a, aerr := netip.ParseAddr(value)
			if aerr != nil || a.Zone() != "" {
				return "", "must be a CIDR prefix or an IP address"
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
		if min := map[bool]int{true: minBlockPrefixV4, false: minBlockPrefixV6}[p.Addr().Is4()]; p.Bits() < min {
			return "", fmt.Sprintf("must be a prefix of at least /%d (IPv4) or /%d (IPv6)", minBlockPrefixV4, minBlockPrefixV6)
		}
		return p.String(), ""
	case "hostname":
		value = strings.TrimSuffix(value, ".")
		if _, err := netip.ParseAddr(value); err == nil {
			return "", "is an IP address: use the kind cidr"
		}
		if msg := hostnameProblem(value, 2); msg != "" {
			return "", msg
		}
		return value, ""
	case "domain_suffix":
		value = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(value, "*"), "."), ".")
		// A single label ("com") would match every name below a top-level domain.
		if msg := hostnameProblem(value, 2); msg != "" {
			return "", msg
		}
		return value, ""
	case "asn":
		n, err := strconv.ParseInt(strings.TrimPrefix(value, "as"), 10, 64)
		if err != nil || n < 1 || n > maxASN {
			return "", "must be an AS number"
		}
		return strconv.FormatInt(n, 10), ""
	}
	return "", "cannot be checked without a valid kind"
}
