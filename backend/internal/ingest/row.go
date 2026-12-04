package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// measurementColumns lists the columns written to the measurements table, in
// the order row.values returns them. processed_at is left to its default.
const measurementColumns = `result_id, node_id, target_id, task_id, job_id, type,
	scheduled_at, started_at, received_at, duration_ms, success, error_class, error_detail, ip_version, resolved_ip,
	node_country, node_continent, node_region, node_asn, node_network_type, node_ownership, node_trust,
	target_category, target_provider, target_country, bucket, quality, latency_ms, loss_pct,
	ping_sent, ping_received, ping_min_ms, ping_median_ms, ping_max_ms, ping_stddev_ms, ping_jitter_ms,
	dns_transport, dns_qname, dns_qtype, dns_rcode, dns_answers, dns_min_ttl, dns_response_size, dns_ad, dns_nsid, dns_expected_match,
	http_status, http_version, http_dns_ms, http_connect_ms, http_tls_ms, http_ttfb_ms, http_redirects, http_body_bytes, failed_phase,
	tls_version, tls_cipher, tls_alpn, tls_chain_valid, tls_hostname_valid, tls_days_remaining, tls_not_after, tls_issuer, tls_fingerprint,
	ntp_stratum, ntp_offset_ms, quic_version, h3_status, bytes_sent, bytes_received`

const tracerouteColumns = "result_id, node_id, target_id, task_id, job_id, started_at, received_at, ip_version, method, reached, " +
	"hop_count, path_hash, as_path, as_path_hash, `hops.ttl`, `hops.addr`, `hops.asn`, `hops.rtt_ms`, `hops.replies`, `hops.country`, " +
	"node_country, node_asn, target_category"

const throughputColumns = "result_id, node_id, target_id, task_id, job_id, started_at, received_at, ip_version, success, error_class, " +
	"direction, http_version, streams, bytes, transfer_ms, mbps, ttfb_ms, connect_ms, tls_ms, tcp_retransmits, limited_by, failed_phase, " +
	"node_country, node_continent, node_asn, node_network_type, node_trust, quality"

// row is one line of the measurements table.
type row struct {
	resultID, nodeID, targetID, taskID, jobID uuid.UUID
	mtype                                     string
	scheduledAt, startedAt, receivedAt        time.Time
	durationMs                                float32
	success                                   uint8
	errorClass, errorDetail                   string
	ipVersion                                 uint8
	resolvedIP                                string

	node    nodeDims
	target  targetDims
	bucket  string
	quality uint8

	latencyMs, lossPct *float32

	pingSent, pingReceived                               uint8
	pingMin, pingMedian, pingMax, pingStddev, pingJitter *float32
	dnsTransport, dnsQName, dnsQType, dnsRCode           string
	dnsAnswers                                           []string
	dnsMinTTL                                            uint32
	dnsResponseSize                                      uint16
	dnsAD                                                uint8
	dnsNSID                                              string
	dnsExpectedMatch                                     *uint8
	httpStatus                                           uint16
	httpVersion                                          string
	httpDNSMs, httpConnectMs, httpTLSMs, httpTTFBMs      *float32
	httpRedirects                                        uint8
	httpBodyBytes                                        uint32
	failedPhase                                          string
	tlsVersion, tlsCipher, tlsALPN                       string
	tlsChainValid, tlsHostnameValid                      uint8
	tlsDaysRemaining                                     int32
	tlsNotAfter                                          time.Time
	tlsIssuer, tlsFingerprint                            string
	ntpStratum                                           uint8
	ntpOffsetMs                                          *float32
	quicVersion                                          string
	h3Status                                             uint16
	bytesSent, bytesReceived                             uint32
	trace                                                *traceRow
	throughput                                           *protocol.ThroughputResult
}

// traceRow is one line of the traceroutes table.
type traceRow struct {
	method            string
	reached, hopCount uint8
	pathHash          string
	asPath            []uint32
	asPathHash        string
	ttl, replies      []uint8
	addr, country     []string
	asn               []uint32
	rtt               []float32
}

func (r *row) values() []any {
	return []any{
		r.resultID, r.nodeID, r.targetID, r.taskID, r.jobID, r.mtype,
		r.scheduledAt, r.startedAt, r.receivedAt, r.durationMs, r.success, r.errorClass, r.errorDetail, r.ipVersion, r.resolvedIP,
		r.node.country, r.node.continent, r.node.region, r.node.asn, r.node.networkType, r.node.ownership, r.node.trust,
		r.target.category, r.target.provider, r.target.country, r.bucket, r.quality, r.latencyMs, r.lossPct,
		r.pingSent, r.pingReceived, r.pingMin, r.pingMedian, r.pingMax, r.pingStddev, r.pingJitter,
		r.dnsTransport, r.dnsQName, r.dnsQType, r.dnsRCode, r.dnsAnswers, r.dnsMinTTL, r.dnsResponseSize, r.dnsAD, r.dnsNSID, r.dnsExpectedMatch,
		r.httpStatus, r.httpVersion, r.httpDNSMs, r.httpConnectMs, r.httpTLSMs, r.httpTTFBMs, r.httpRedirects, r.httpBodyBytes, r.failedPhase,
		r.tlsVersion, r.tlsCipher, r.tlsALPN, r.tlsChainValid, r.tlsHostnameValid, r.tlsDaysRemaining, r.tlsNotAfter, r.tlsIssuer, r.tlsFingerprint,
		r.ntpStratum, r.ntpOffsetMs, r.quicVersion, r.h3Status, r.bytesSent, r.bytesReceived,
	}
}

func (r *row) traceValues() []any {
	t := r.trace
	return []any{
		r.resultID, r.nodeID, r.targetID, r.taskID, r.jobID, r.startedAt, r.receivedAt, r.ipVersion, t.method, t.reached,
		t.hopCount, t.pathHash, t.asPath, t.asPathHash, t.ttl, t.addr, t.asn, t.rtt, t.replies, t.country,
		r.node.country, r.node.asn, r.target.category,
	}
}

// throughputValues is the line of the throughputs table. Rates and times of
// a test that moved nothing are NULL, not 0.
func (r *row) throughputValues() []any {
	t := r.throughput
	var mbps *float64
	transfer := positive(t.TransferMs)
	if r.success == 1 && t.Bytes > 0 && transfer != nil && t.Mbps > 0 {
		v := t.Mbps
		mbps = &v
	}
	var retrans *uint32
	if t.TCPRetransmits != nil {
		v := clampUint[uint32](*t.TCPRetransmits)
		retrans = &v
	}
	return []any{
		r.resultID, r.nodeID, r.targetID, r.taskID, r.jobID, r.startedAt, r.receivedAt, r.ipVersion, r.success, r.errorClass,
		t.Direction, t.HTTPVersion, clampUint[uint8](int64(t.Streams)), uint64(max(t.Bytes, 0)), transfer, mbps,
		positive(t.TTFBMs), positive(t.ConnectMs), positive(t.TLSMs), retrans, t.LimitedBy, t.FailedPhase,
		r.node.country, r.node.continent, r.node.asn, r.node.networkType, r.node.trust, r.quality,
	}
}

func f32(v float64) float32 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return float32(v)
}

// positive returns a pointer for values above zero and nil otherwise: a phase
// that did not happen has no duration, which is not the same as 0 ms.
func positive(v float64) *float32 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	f := float32(v)
	return &f
}

func flag(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

func clampUint[T uint8 | uint16 | uint32](v int64) T {
	var maxValue T = ^T(0)
	if v < 0 {
		return 0
	}
	if v > int64(maxValue) {
		return maxValue
	}
	return T(v)
}

var (
	minDateTime = time.Unix(0, 0).UTC()
	maxDateTime = time.Date(2105, 12, 31, 0, 0, 0, 0, time.UTC)
)

// clampDateTime keeps a time inside what a ClickHouse DateTime can hold.
func clampDateTime(t time.Time) time.Time {
	switch {
	case t.Before(minDateTime):
		return minDateTime
	case t.After(maxDateTime):
		return maxDateTime
	}
	return t.UTC()
}

// fill maps the typed result onto the wide row and computes latency_ms and
// loss_pct as the ClickHouse schema documents them:
//
//	ping        latency = average RTT (when at least one reply came back), loss = share of lost probes
//	dns         latency = resolve time
//	http        latency = total time
//	tcp         latency = connect time
//	tls         latency = handshake time
//	quic        latency = handshake time
//	ntp         latency = round-trip delay
//	traceroute, throughput: no latency (throughput details go to the
//	            throughputs table)
//
// Except for ping, latency is only set for successful measurements: the time
// until a failure says nothing about the target's speed. loss_pct exists for
// ping only.
func (r *row) fill(res *protocol.Result, asnLookup func(netip.Addr) uint32) {
	ok := res.Success
	if p := res.Ping; p != nil {
		r.pingSent, r.pingReceived = clampUint[uint8](int64(p.Sent)), clampUint[uint8](int64(p.Received))
		if p.Sent > 0 {
			loss := float32(p.Sent-p.Received) / float32(p.Sent) * 100
			r.lossPct = &loss
		}
		if p.Received > 0 {
			r.latencyMs = positive(p.AvgMs)
			r.pingMin, r.pingMedian, r.pingMax = positive(p.MinMs), positive(p.MedianMs), positive(p.MaxMs)
			stddev, jitter := f32(p.StddevMs), f32(p.JitterMs)
			r.pingStddev, r.pingJitter = &stddev, &jitter
		}
	}
	if d := res.DNS; d != nil {
		r.dnsTransport, r.dnsQName, r.dnsQType, r.dnsRCode = d.Transport, d.QName, d.QType, d.RCode
		r.dnsAnswers = d.Answers
		r.dnsMinTTL = clampUint[uint32](int64(d.MinTTL))
		r.dnsResponseSize = clampUint[uint16](int64(d.ResponseSz))
		r.dnsAD, r.dnsNSID = flag(d.AD), d.NSID
		if d.ExpectedMatch != nil {
			m := flag(*d.ExpectedMatch)
			r.dnsExpectedMatch = &m
		}
		if ok {
			r.latencyMs = positive(d.ResolveMs)
		}
	}
	if h := res.HTTP; h != nil {
		r.httpStatus = clampUint[uint16](int64(h.StatusCode))
		r.httpVersion = h.HTTPVersion
		r.httpDNSMs, r.httpConnectMs, r.httpTLSMs, r.httpTTFBMs = positive(h.DNSMs), positive(h.ConnectMs), positive(h.TLSMs), positive(h.TTFBMs)
		r.httpRedirects = clampUint[uint8](int64(h.Redirects))
		r.httpBodyBytes = clampUint[uint32](h.BodyBytes)
		r.failedPhase = h.FailedPhase
		r.tlsVersion, r.tlsALPN = h.TLSVersion, h.ALPN
		if ok {
			r.latencyMs = positive(h.TotalMs)
		}
	}
	if t := res.TCP; t != nil && ok {
		r.latencyMs = positive(t.ConnectMs)
	}
	if t := res.TLS; t != nil {
		r.tlsVersion, r.tlsCipher, r.tlsALPN = t.Version, t.CipherSuite, t.ALPN
		r.tlsChainValid, r.tlsHostnameValid = flag(t.ChainValid), flag(t.HostnameValid)
		r.tlsDaysRemaining = int32(max(math.MinInt32, min(t.DaysRemaining, math.MaxInt32)))
		r.tlsNotAfter = clampDateTime(t.NotAfter)
		r.tlsIssuer, r.tlsFingerprint = t.Issuer, t.LeafFingerprint
		if ok {
			r.latencyMs = positive(t.HandshakeMs)
		}
	}
	if n := res.NTP; n != nil {
		r.ntpStratum = clampUint[uint8](int64(n.Stratum))
		offset := f32(n.OffsetMs)
		r.ntpOffsetMs = &offset
		if ok {
			r.latencyMs = positive(n.DelayMs)
		}
	}
	if q := res.QUIC; q != nil {
		r.quicVersion, r.tlsALPN = q.QUICVersion, q.ALPN
		r.h3Status = clampUint[uint16](int64(q.H3Status))
		if ok {
			r.latencyMs = positive(q.HandshakeMs)
		}
	}
	if t := res.Traceroute; t != nil {
		r.trace = buildTrace(t, asnLookup)
	}
	if t := res.Throughput; t != nil {
		r.throughput = t
		r.httpVersion, r.failedPhase = t.HTTPVersion, t.FailedPhase
	}
	if r.dnsAnswers == nil {
		r.dnsAnswers = []string{}
	}
	r.tlsNotAfter = clampDateTime(r.tlsNotAfter)
}

// buildTrace flattens a traceroute into the nested columns: one entry per
// TTL with the first responder and the mean RTT. The AS path is derived only
// when an ASN lookup is available, otherwise hop ASNs stay 0 and the path is
// empty. Hops without a known AS (private addresses of the home network,
// addresses no database knows) keep ASN 0 in the hop list but are left out of
// the path, so that they cannot make two traceroutes of the same route look
// different.
func buildTrace(t *protocol.TracerouteResult, asnLookup func(netip.Addr) uint32) *traceRow {
	tr := &traceRow{
		method: t.Method, reached: flag(t.Reached), hopCount: clampUint[uint8](int64(t.HopCount)), pathHash: t.PathHash,
		asPath: []uint32{}, ttl: []uint8{}, replies: []uint8{}, addr: []string{}, country: []string{}, asn: []uint32{}, rtt: []float32{},
	}
	for i := range t.Hops {
		h := &t.Hops[i]
		addr := ""
		if len(h.Addrs) > 0 {
			addr = h.Addrs[0]
		}
		var sum float64
		var n int
		for _, v := range h.RTTsMs {
			if v >= 0 {
				sum += v
				n++
			}
		}
		var rtt float32
		if n > 0 {
			rtt = f32(sum / float64(n))
		}
		var asn uint32
		if asnLookup != nil && addr != "" {
			if a, err := netip.ParseAddr(addr); err == nil {
				asn = asnLookup(a)
			}
		}
		tr.ttl = append(tr.ttl, clampUint[uint8](int64(h.TTL)))
		tr.addr = append(tr.addr, addr)
		tr.asn = append(tr.asn, asn)
		tr.rtt = append(tr.rtt, rtt)
		tr.replies = append(tr.replies, clampUint[uint8](int64(h.Replies)))
		tr.country = append(tr.country, "")
		// A hop without a known AS (no lookup, no address, or a masked
		// non-global responder) stays out of the AS path.
		if asn != 0 && (len(tr.asPath) == 0 || tr.asPath[len(tr.asPath)-1] != asn) {
			tr.asPath = append(tr.asPath, asn)
		}
	}
	if len(tr.asPath) > 0 {
		parts := make([]string, len(tr.asPath))
		for i, a := range tr.asPath {
			parts[i] = strconv.FormatUint(uint64(a), 10)
		}
		sum := sha256.Sum256([]byte(strings.Join(parts, " ")))
		tr.asPathHash = hex.EncodeToString(sum[:8])
	}
	return tr
}
