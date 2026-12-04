package scheduler

import (
	"encoding/json"
	"math"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Cost is an upper estimate of what one run of a measurement consumes. It
// follows the same idea as the Cost of the agent's modules: estimate before
// the run, correct with real counters afterwards (the correction happens on
// the agent; the planner only needs the estimate).
type Cost struct {
	// Requests is what one run counts against a target's
	// max_requests_per_min and a node's request budget. One run of most
	// types is one request; a ping run is one request per five echo packets.
	Requests float64
	// Bytes is the traffic of one run in both directions, including IP and
	// transport overhead and, where it applies, a full TLS handshake.
	Bytes int64
}

// Byte estimates per run. The table is documented in
// docs/architecture/scheduler.md and must be kept in sync with it.
const (
	costIPHeader      = 28    // IPv4 + ICMP or UDP header; IPv6 is 20 bytes more and ignored here
	costDNSUDP        = 300   // query + answer with EDNS
	costDNSTCP        = 900   // handshake, query, answer, teardown
	costTLSHandshake  = 5500  // TCP + TLS 1.3 with a typical certificate chain
	costDoHExtra      = 1000  // HTTP/2 framing and headers on top of the handshake
	costHTTPHeaders   = 1500  // request + response headers
	costTCPConnect    = 300   // SYN, SYN/ACK, ACK, FIN exchange
	costNTPExchange   = 180   // 2 x (48 bytes NTP + headers)
	costQUICHandshake = 8000  // padded Initial packets + handshake
	costTracerouteHop = 90    // probe + ICMP answer incl. quoted packet
	costThroughputDef = 25e6  // default max_bytes of a throughput run
	costPingDefault   = 5     // default echo count
	costPingSize      = 56    // default payload
	costTraceTTL      = 30    // default max TTL
	costTraceProbes   = 2     // default probes per hop
	costHTTPBodyDef   = 65536 // protocol.HTTPDefaultBodyBytes
)

// EstimateCost returns the cost of one run of type t with the given
// (already merged and validated) params.
func EstimateCost(t protocol.MeasurementType, params json.RawMessage) Cost {
	switch t {
	case protocol.TypePing:
		var p protocol.PingParams
		_ = json.Unmarshal(params, &p)
		count, size := p.Count, p.PacketSize
		if count <= 0 {
			count = costPingDefault
		}
		if size <= 0 {
			size = costPingSize
		}
		return Cost{Requests: math.Max(1, float64(count)/costPingDefault), Bytes: int64(count) * int64(size+costIPHeader) * 2}
	case protocol.TypeDNS:
		var p protocol.DNSParams
		_ = json.Unmarshal(params, &p)
		switch p.Transport {
		case "tcp":
			return Cost{Requests: 1, Bytes: costDNSTCP}
		case "dot", "doq":
			return Cost{Requests: 1, Bytes: costTLSHandshake + costDNSUDP}
		case "doh":
			return Cost{Requests: 1, Bytes: costTLSHandshake + costDoHExtra + costDNSUDP}
		default:
			return Cost{Requests: 1, Bytes: costDNSUDP}
		}
	case protocol.TypeHTTP:
		var p protocol.HTTPParams
		_ = json.Unmarshal(params, &p)
		body := p.MaxBodyBytes
		if body <= 0 {
			body = costHTTPBodyDef
		}
		if p.Method == "HEAD" {
			body = 0
		}
		bytes := int64(costHTTPHeaders) + body
		if p.Scheme != "http" {
			bytes += costTLSHandshake
		} else {
			bytes += costTCPConnect
		}
		return Cost{Requests: 1, Bytes: bytes}
	case protocol.TypeTCP:
		return Cost{Requests: 1, Bytes: costTCPConnect}
	case protocol.TypeTLS:
		return Cost{Requests: 1, Bytes: costTLSHandshake}
	case protocol.TypeTraceroute:
		var p protocol.TracerouteParams
		_ = json.Unmarshal(params, &p)
		ttl, probes := p.MaxTTL, p.ProbesPerHop
		if ttl <= 0 {
			ttl = costTraceTTL
		}
		if probes <= 0 {
			probes = costTraceProbes
		}
		// Most probes expire on the way. The target itself sees about one
		// hop's worth of probes, which counts as one request.
		return Cost{Requests: 1, Bytes: int64(ttl) * int64(probes) * costTracerouteHop}
	case protocol.TypeNTP:
		var p protocol.NTPParams
		_ = json.Unmarshal(params, &p)
		samples := p.Samples
		if samples <= 0 {
			samples = 1
		}
		return Cost{Requests: float64(samples), Bytes: int64(samples) * costNTPExchange}
	case protocol.TypeQUIC:
		var p protocol.QUICParams
		_ = json.Unmarshal(params, &p)
		bytes := int64(costQUICHandshake)
		if p.H3Path != "" {
			bytes += costHTTPHeaders + costHTTPBodyDef
		}
		return Cost{Requests: 1, Bytes: bytes}
	case protocol.TypeThroughput:
		var p protocol.ThroughputParams
		_ = json.Unmarshal(params, &p)
		bytes := p.MaxBytes
		if bytes <= 0 {
			bytes = costThroughputDef
		}
		return Cost{Requests: 1, Bytes: bytes}
	}
	return Cost{Requests: 1, Bytes: costHTTPHeaders}
}

// PerMinute is the request rate of an assignment with this cost.
func (c Cost) PerMinute(intervalSec int) float64 {
	if intervalSec <= 0 {
		return 0
	}
	return c.Requests * 60 / float64(intervalSec)
}

// PerDay is the traffic of an assignment with this cost.
func (c Cost) PerDay(intervalSec int) int64 {
	if intervalSec <= 0 {
		return 0
	}
	return int64(float64(c.Bytes) * 86400 / float64(intervalSec))
}

// EffectiveBudget combines the budget of a node's profile with an optional
// policy limit and the operator's local limits. The result is the minimum of
// all of them per dimension: the controller can never raise what the operator
// set on the host.
func EffectiveBudget(profile Budget, policy *Budget, local protocol.LocalLimits) Budget {
	b := profile
	if policy != nil {
		if policy.MaxAssignments > 0 && policy.MaxAssignments < b.MaxAssignments {
			b.MaxAssignments = policy.MaxAssignments
		}
		if policy.MaxRequestsPerMin > 0 && policy.MaxRequestsPerMin < b.MaxRequestsPerMin {
			b.MaxRequestsPerMin = policy.MaxRequestsPerMin
		}
		if policy.MaxBytesPerDay > 0 && policy.MaxBytesPerDay < b.MaxBytesPerDay {
			b.MaxBytesPerDay = policy.MaxBytesPerDay
		}
	}
	if local.MaxRequestsPerSec > 0 {
		if rpm := local.MaxRequestsPerSec * 60; rpm < b.MaxRequestsPerMin {
			b.MaxRequestsPerMin = rpm
		}
	}
	const mb = int64(1) << 20
	for _, perDay := range []int64{
		int64(local.MaxTrafficMBDay) * mb,
		int64(local.MaxTrafficMBHour) * mb * 24,
		int64(local.MaxTrafficMBMonth) * mb / 30,
	} {
		if perDay > 0 && perDay < b.MaxBytesPerDay {
			b.MaxBytesPerDay = perDay
		}
	}
	if b.MaxAssignments > protocol.MaxPlanTasks {
		b.MaxAssignments = protocol.MaxPlanTasks
	}
	return b
}
