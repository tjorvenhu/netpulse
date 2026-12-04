// Package params is the controller-side validation of measurement
// parameters. It is pure (no database, no network) and shared by target
// validation, the catalog checks and the scheduler.
package params

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// ErrInvalidParams wraps every parameter validation failure.
var ErrInvalidParams = errors.New("invalid measurement params")

func paramErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidParams, fmt.Sprintf(format, args...))
}

// KnownType reports whether t is a measurement type of this protocol version.
func KnownType(t protocol.MeasurementType) bool {
	return slices.Contains(protocol.AllTypes, t)
}

var dnsTransports = []string{"", "udp", "tcp", "dot", "doh", "doq"}

var dnsQTypes = []string{
	"", "A", "AAAA", "NS", "SOA", "TXT", "MX", "CNAME", "DNSKEY", "DS", "PTR", "SRV", "CAA", "HTTPS", "SVCB",
}

var dnsRCodes = []string{"", "NOERROR", "NXDOMAIN", "SERVFAIL", "REFUSED", "FORMERR", "NOTIMP"}

func strictDecode(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return paramErr("%v", err)
	}
	if dec.More() {
		return paramErr("trailing data after the params object")
	}
	return nil
}

// Options are what Validate needs to know beyond the params.
type Options struct {
	// Anchor is true when the target is a NetPulse-operated endpoint: only
	// then are throughput measurements allowed.
	Anchor bool
	// ReferenceZones are the DNS zones the platform operates itself. A
	// random label in front of the query name (DNSParams.RandomPrefix)
	// defeats the resolver's cache and makes it ask the zone's name servers
	// every time, so it is allowed only for names in these zones. Empty
	// means the feature is off. Whether the target is an anchor does not
	// matter: the load lands on the zone, not on the target.
	ReferenceZones []string
}

// Validate checks the params of one measurement type against the hard
// limits of the protocol with no reference zones. See ValidateWith.
func Validate(t protocol.MeasurementType, raw json.RawMessage, anchor bool) error {
	return ValidateWith(t, raw, Options{Anchor: anchor})
}

// InZone reports whether name is one of zones or below one of them. Case and
// a trailing dot do not matter.
func InZone(name string, zones []string) bool {
	name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if name == "" {
		return false
	}
	for _, z := range zones {
		z = strings.ToLower(strings.Trim(strings.TrimSpace(z), "."))
		if z != "" && (name == z || strings.HasSuffix(name, "."+z)) {
			return true
		}
	}
	return false
}

// ValidateWith checks the params of one measurement type against the hard
// limits of the protocol. Unknown fields are rejected.
func ValidateWith(t protocol.MeasurementType, raw json.RawMessage, o Options) error {
	anchor := o.Anchor
	switch t {
	case protocol.TypePing:
		var p protocol.PingParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if p.Count < 0 || p.Count > protocol.PingMaxCount {
			return paramErr("ping count %d outside 0..%d", p.Count, protocol.PingMaxCount)
		}
		if p.IntervalMs != 0 && (p.IntervalMs < protocol.PingMinIntervalMs || p.IntervalMs > 5000) {
			return paramErr("ping interval_ms %d outside %d..5000", p.IntervalMs, protocol.PingMinIntervalMs)
		}
		if p.PacketSize < 0 || p.PacketSize > protocol.PingMaxPacketSize {
			return paramErr("ping packet_size %d outside 0..%d", p.PacketSize, protocol.PingMaxPacketSize)
		}
	case protocol.TypeDNS:
		var p protocol.DNSParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if !slices.Contains(dnsTransports, p.Transport) {
			return paramErr("dns transport %q unknown", p.Transport)
		}
		if p.QName == "" {
			return paramErr("dns qname is required")
		}
		if p.QName != "." && !ValidHostname(strings.TrimSuffix(p.QName, "."), true) {
			return paramErr("dns qname %q is not a valid name", p.QName)
		}
		if !slices.Contains(dnsQTypes, p.QType) {
			return paramErr("dns qtype %q not allowed", p.QType)
		}
		if p.DoHPath != "" && !validURLPath(p.DoHPath) {
			return paramErr("dns doh_path %q is not a valid path", p.DoHPath)
		}
		if p.TLSServerName != "" && !ValidHostname(p.TLSServerName, false) {
			return paramErr("dns tls_server_name %q is not a valid hostname", p.TLSServerName)
		}
		if p.RandomPrefix && !InZone(p.QName, o.ReferenceZones) {
			return paramErr("dns random_prefix is only allowed for names in a NetPulse reference zone")
		}
		if !slices.Contains(dnsRCodes, p.ExpectRCode) {
			return paramErr("dns expect_rcode %q unknown", p.ExpectRCode)
		}
		if len(p.ExpectAnswers) > 16 {
			return paramErr("dns expect_answers has more than 16 entries")
		}
	case protocol.TypeHTTP:
		var p protocol.HTTPParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if !slices.Contains([]string{"", "https", "http"}, p.Scheme) {
			return paramErr("http scheme %q not allowed", p.Scheme)
		}
		if p.Path != "" && !validURLPath(p.Path) {
			return paramErr("http path %q is not a valid path", p.Path)
		}
		if !slices.Contains([]string{"", "GET", "HEAD"}, p.Method) {
			return paramErr("http method %q not allowed", p.Method)
		}
		if !slices.Contains([]string{"", "1.1", "2", "3"}, p.HTTPVersion) {
			return paramErr("http http_version %q unknown", p.HTTPVersion)
		}
		if p.MaxRedirects < -1 || p.MaxRedirects > protocol.HTTPMaxRedirects {
			return paramErr("http max_redirects %d outside -1..%d", p.MaxRedirects, protocol.HTTPMaxRedirects)
		}
		if p.MaxBodyBytes < 0 || p.MaxBodyBytes > protocol.HTTPMaxBodyBytes {
			return paramErr("http max_body_bytes %d outside 0..%d", p.MaxBodyBytes, protocol.HTTPMaxBodyBytes)
		}
		if len(p.ExpectStatus) > 16 {
			return paramErr("http expect_status has more than 16 entries")
		}
		for _, s := range p.ExpectStatus {
			if s < 100 || s > 599 {
				return paramErr("http expect_status %d is not a status code", s)
			}
		}
	case protocol.TypeTCP:
		var p protocol.TCPParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
	case protocol.TypeTLS:
		var p protocol.TLSParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if p.ServerName != "" && !ValidHostname(p.ServerName, false) {
			return paramErr("tls server_name %q is not a valid hostname", p.ServerName)
		}
		if len(p.ALPN) > 4 {
			return paramErr("tls alpn has more than 4 entries")
		}
		for _, a := range p.ALPN {
			if !slices.Contains([]string{"h2", "http/1.1", "dot", "h3"}, a) {
				return paramErr("tls alpn %q not allowed", a)
			}
		}
		if !slices.Contains([]string{"", "TLS1.2", "TLS1.3"}, p.MinVersion) {
			return paramErr("tls min_version %q unknown", p.MinVersion)
		}
	case protocol.TypeTraceroute:
		var p protocol.TracerouteParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if !slices.Contains([]string{"", "icmp", "udp", "tcp"}, p.Method) {
			return paramErr("traceroute method %q unknown", p.Method)
		}
		if p.MaxTTL < 0 || p.MaxTTL > protocol.TracerouteMaxTTL {
			return paramErr("traceroute max_ttl %d outside 0..%d", p.MaxTTL, protocol.TracerouteMaxTTL)
		}
		if p.ProbesPerHop < 0 || p.ProbesPerHop > protocol.TracerouteMaxProbes {
			return paramErr("traceroute probes_per_hop %d outside 0..%d", p.ProbesPerHop, protocol.TracerouteMaxProbes)
		}
		if p.HopTimeoutMs < 0 || p.HopTimeoutMs > protocol.TracerouteMaxHopMs {
			return paramErr("traceroute hop_timeout_ms %d outside 0..%d", p.HopTimeoutMs, protocol.TracerouteMaxHopMs)
		}
		if p.MaxSilentHops < 0 || p.MaxSilentHops > protocol.TracerouteMaxTTL {
			return paramErr("traceroute max_silent_hops %d outside 0..%d", p.MaxSilentHops, protocol.TracerouteMaxTTL)
		}
	case protocol.TypeNTP:
		var p protocol.NTPParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if p.Samples < 0 || p.Samples > protocol.NTPMaxSamples {
			return paramErr("ntp samples %d outside 0..%d", p.Samples, protocol.NTPMaxSamples)
		}
	case protocol.TypeQUIC:
		var p protocol.QUICParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if p.ServerName != "" && !ValidHostname(p.ServerName, false) {
			return paramErr("quic server_name %q is not a valid hostname", p.ServerName)
		}
		if p.H3Path != "" && !validURLPath(p.H3Path) {
			return paramErr("quic h3_path %q is not a valid path", p.H3Path)
		}
	case protocol.TypeThroughput:
		if !anchor {
			return paramErr("throughput is only allowed against anchors")
		}
		var p protocol.ThroughputParams
		if err := strictDecode(raw, &p); err != nil {
			return err
		}
		if p.Direction != "download" && p.Direction != "upload" {
			return paramErr("throughput direction %q must be download or upload", p.Direction)
		}
		if p.DurationSec < 0 || p.DurationSec > protocol.ThroughputMaxSec {
			return paramErr("throughput duration_sec %d outside 0..%d", p.DurationSec, protocol.ThroughputMaxSec)
		}
		if p.MaxBytes < 0 || p.MaxBytes > protocol.ThroughputMaxBytes {
			return paramErr("throughput max_bytes %d outside 0..%d", p.MaxBytes, protocol.ThroughputMaxBytes)
		}
		if p.Streams < 0 || p.Streams > protocol.ThroughputMaxStreams {
			return paramErr("throughput streams %d outside 0..%d", p.Streams, protocol.ThroughputMaxStreams)
		}
		if p.HTTPVersion != "" && p.HTTPVersion != "1.1" && p.HTTPVersion != "2" {
			return paramErr("throughput http_version %q must be 1.1 or 2", p.HTTPVersion)
		}
	default:
		return paramErr("unknown measurement type %q", t)
	}
	return nil
}

// MinIntervalSec is the shortest interval the protocol allows for a type.
func MinIntervalSec(t protocol.MeasurementType) int {
	switch t {
	case protocol.TypeTraceroute:
		return protocol.MinTracerouteInterval
	case protocol.TypeThroughput:
		return ThroughputMinIntervalSec
	}
	return protocol.MinTaskIntervalSec
}

// ThroughputMinIntervalSec is the shortest interval of a throughput task,
// four runs a day: the tests move volume over contributors' connections
// (docs/architecture/throughput.md).
const ThroughputMinIntervalSec = 21600

// Merge overlays the target-specific params on the plan params, key by
// key. The target wins: it carries what only the target knows (TLS server
// name, DoH path, the zone to ask an authoritative server for). An empty input
// counts as an empty object. The output has sorted keys, so equal inputs give
// byte-identical output.
func Merge(planParams, targetParams json.RawMessage) (json.RawMessage, error) {
	merged := map[string]json.RawMessage{}
	for _, raw := range []json.RawMessage{planParams, targetParams} {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			continue
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil, paramErr("params are not a JSON object: %v", err)
		}
		for k, v := range m {
			merged[k] = v
		}
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return nil, paramErr("%v", err)
	}
	return out, nil
}

// ErrPortUnavailable means the target does not offer the port a measurement
// would need (for example DNS over TLS against a resolver without port 853).
var ErrPortUnavailable = errors.New("target does not offer the required port")

// PortFor decides the destination port of a measurement.
//
// configured is the "port" value of the target's measurement_config for the
// type (0 if absent). targetPorts is the approved port list of the target.
// The result is 0 for measurements without a port (ICMP ping and ICMP
// traceroute). For every other case the port must be on the target's list,
// and on protocol.AllowedPorts for the type unless the target is an anchor.
// UDP traceroute uses the classic base port 33434, which is not a service
// port and therefore does not have to be on the target's list.
func PortFor(t protocol.MeasurementType, params json.RawMessage, configured int, targetPorts []int, anchor bool) (int, error) {
	port := configured
	onTargetList := true
	switch t {
	case protocol.TypePing:
		return 0, nil
	case protocol.TypeDNS:
		var p protocol.DNSParams
		_ = json.Unmarshal(params, &p)
		if port == 0 {
			switch p.Transport {
			case "dot", "doq":
				port = 853
			case "doh":
				port = 443
			default:
				port = 53
			}
		}
	case protocol.TypeHTTP:
		var p protocol.HTTPParams
		_ = json.Unmarshal(params, &p)
		if port == 0 {
			if p.Scheme == "http" {
				port = 80
			} else {
				port = 443
			}
		}
	case protocol.TypeTLS, protocol.TypeQUIC:
		if port == 0 {
			port = 443
		}
	case protocol.TypeNTP:
		if port == 0 {
			port = 123
		}
	case protocol.TypeTCP:
		if port == 0 {
			for _, candidate := range []int{443, 80, 53, 853, 8443, 8080} {
				if slices.Contains(targetPorts, candidate) {
					port = candidate
					break
				}
			}
			if port == 0 && anchor && len(targetPorts) > 0 {
				port = targetPorts[0]
			}
		}
	case protocol.TypeTraceroute:
		var p protocol.TracerouteParams
		_ = json.Unmarshal(params, &p)
		switch p.Method {
		case "", "icmp":
			return 0, nil
		case "udp":
			if port == 0 {
				port = 33434
			}
			onTargetList = false
		default:
			if port == 0 {
				for _, candidate := range []int{443, 80, 53} {
					if slices.Contains(targetPorts, candidate) {
						port = candidate
						break
					}
				}
			}
		}
	case protocol.TypeThroughput:
		// The agent opens no other port for throughput (netguard.AnchorPorts).
		if port == 0 {
			port = protocol.ThroughputPort
		}
		if port != protocol.ThroughputPort {
			return 0, fmt.Errorf("%w: throughput runs on port %d only", ErrPortUnavailable, protocol.ThroughputPort)
		}
	default:
		return 0, paramErr("unknown measurement type %q", t)
	}
	if port <= 0 || port > 65535 {
		return 0, fmt.Errorf("%w: no usable port for %s", ErrPortUnavailable, t)
	}
	if onTargetList && !slices.Contains(targetPorts, port) {
		return 0, fmt.Errorf("%w: %s needs port %d", ErrPortUnavailable, t, port)
	}
	if !anchor && !slices.Contains(protocol.AllowedPorts[t], port) {
		return 0, fmt.Errorf("%w: port %d is not on the allowed list for %s", ErrPortUnavailable, port, t)
	}
	return port, nil
}

func validURLPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 {
		return false
	}
	for _, r := range p {
		if r <= 0x20 || r == 0x7f || r == '\\' || r == '#' {
			return false
		}
	}
	return !strings.Contains(p, "..")
}

// ValidHostname reports whether s is a syntactically valid DNS hostname
// (RFC 1123 letters, digits and hyphens, at most 253 characters, labels of at
// most 63). allowUnderscore additionally accepts labels that start with an
// underscore, which are valid query names (for example _dns.resolver.arpa)
// but not hostnames. A trailing dot is not accepted here.
func ValidHostname(s string, allowUnderscore bool) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			case c == '-':
				if i == 0 || i == len(label)-1 {
					return false
				}
			case c == '_' && allowUnderscore && i == 0:
			default:
				return false
			}
		}
	}
	return true
}
