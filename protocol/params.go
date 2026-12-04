package protocol

// Module parameters. Each measurement type has one versioned params struct.
// The controller validates params before a task enters a plan, and the agent
// validates them again before every run (it never trusts the controller to
// have produced a safe job). Zero values select the documented default; values
// above the hard maximum are rejected with ErrInvalidParams.

// CurrentConfigVersion maps each type to the params schema version in use.
var CurrentConfigVersion = map[MeasurementType]int{
	TypePing: 1, TypeDNS: 1, TypeHTTP: 1, TypeTCP: 1, TypeTLS: 1,
	TypeTraceroute: 1, TypeNTP: 1, TypeQUIC: 1, TypeThroughput: 1,
}

// PingParams configures an ICMP echo measurement.
type PingParams struct {
	Count      int `json:"count,omitempty"`       // default 5, max 20
	IntervalMs int `json:"interval_ms,omitempty"` // default 200, min 100
	PacketSize int `json:"packet_size,omitempty"` // payload bytes, default 56, max 1400
}

// DNSParams configures a DNS query. The resolver is the task target unless
// Recursive is false and the target is an authoritative server.
type DNSParams struct {
	Transport string `json:"transport,omitempty"` // udp (default), tcp, dot, doh, doq
	QName     string `json:"qname"`
	QType     string `json:"qtype,omitempty"` // default A
	// DoHPath is the path of the DoH endpoint on the target host, default
	// /dns-query. The host is always the task target.
	DoHPath string `json:"doh_path,omitempty"`
	// TLSServerName overrides the name verified for DoT/DoH/DoQ when the
	// target is an IP literal (e.g. one.one.one.one for 1.1.1.1).
	TLSServerName string `json:"tls_server_name,omitempty"`
	DNSSEC        bool   `json:"dnssec,omitempty"`    // set DO, report AD
	Recursive     *bool  `json:"recursive,omitempty"` // RD flag, default true
	NSID          bool   `json:"nsid,omitempty"`
	// RandomPrefix prepends a random label to QName to bypass resolver
	// caches. Only allowed for NetPulse reference zones: the agent runs it
	// only when QName is in a zone its operator configured
	// (NETPULSE_DNS_REFERENCE_ZONES) and refuses it otherwise with
	// blocked_by_policy.
	RandomPrefix bool `json:"random_prefix,omitempty"`
	// Expect, if set, is compared with the answer and reported as
	// ExpectedMatch. It is not a failure by itself: GeoDNS, CDNs and anycast
	// legitimately answer differently per location.
	ExpectRCode   string   `json:"expect_rcode,omitempty"`
	ExpectAnswers []string `json:"expect_answers,omitempty"`
}

// HTTPParams configures an HTTP request. Only GET and HEAD exist. There are no
// request bodies, no custom headers except Accept and User-Agent (fixed by the
// agent), no credentials and no cookies.
type HTTPParams struct {
	Scheme string `json:"scheme,omitempty"` // https (default), http
	Path   string `json:"path,omitempty"`   // default /
	Method string `json:"method,omitempty"` // GET (default), HEAD
	// HTTPVersion forces a version: "" (negotiate), "1.1", "2", "3".
	HTTPVersion  string `json:"http_version,omitempty"`
	MaxRedirects int    `json:"max_redirects,omitempty"` // default 3, max 5; 0 means default, -1 means none
	// MaxBodyBytes caps how much of the response is read. Default 65536,
	// max 1048576. The body is never stored or uploaded.
	MaxBodyBytes int64 `json:"max_body_bytes,omitempty"`
	// ExpectStatus lists status codes counted as success. Default: 200-399.
	ExpectStatus []int `json:"expect_status,omitempty"`
	// SameHostRedirectsOnly refuses redirects that leave the target host.
	// Default true. Every redirect target passes the address policy again.
	SameHostRedirectsOnly *bool `json:"same_host_redirects_only,omitempty"`
}

// TCPParams configures a TCP connect measurement. The port comes from the
// target and must be on the registry's approved port list for it.
type TCPParams struct{}

// TLSParams configures a TLS handshake measurement.
type TLSParams struct {
	ServerName string   `json:"server_name,omitempty"` // default: target host
	ALPN       []string `json:"alpn,omitempty"`        // default h2, http/1.1
	MinVersion string   `json:"min_version,omitempty"` // default TLS1.2
}

// TracerouteParams configures a path measurement.
type TracerouteParams struct {
	Method        string `json:"method,omitempty"`          // icmp (default), udp, tcp
	MaxTTL        int    `json:"max_ttl,omitempty"`         // default 30, max 40
	ProbesPerHop  int    `json:"probes_per_hop,omitempty"`  // default 2, max 3
	HopTimeoutMs  int    `json:"hop_timeout_ms,omitempty"`  // default 1000, max 3000
	MaxSilentHops int    `json:"max_silent_hops,omitempty"` // stop after N silent hops, default 6
	// ParisID keeps the flow identifier constant across probes so one ECMP
	// path is followed. Default true.
	Paris *bool `json:"paris,omitempty"`
}

// NTPParams configures an NTP exchange.
type NTPParams struct {
	Samples int `json:"samples,omitempty"` // default 1, max 4
}

// QUICParams configures a QUIC handshake, optionally with an HTTP/3 request.
type QUICParams struct {
	ServerName string `json:"server_name,omitempty"`
	H3Path     string `json:"h3_path,omitempty"` // empty: handshake only
}

// ThroughputParams configures a bandwidth measurement. It only ever runs
// against anchors whose host the plan lists in Plan.Throughput, and only when
// the operator set AllowThroughput. The agent lowers MaxBytes further to its
// own per-test cap and to what is left of its daily throughput budget.
type ThroughputParams struct {
	Direction   string `json:"direction"`              // download, upload
	DurationSec int    `json:"duration_sec,omitempty"` // default 5, max 15
	MaxBytes    int64  `json:"max_bytes,omitempty"`    // default 25 MB, max 200 MB
	Streams     int    `json:"streams,omitempty"`      // default 1, max 4
	// HTTPVersion forces a version: "" (negotiate), "1.1", "2". Added
	// 2026-12. Every stream is its own TCP connection in either case.
	HTTPVersion string `json:"http_version,omitempty"`
}

// Hard limits shared by controller-side validation and agent-side enforcement.
const (
	PingMaxCount          = 20
	PingMinIntervalMs     = 100
	PingMaxPacketSize     = 1400
	HTTPMaxRedirects      = 5
	HTTPDefaultBodyBytes  = 64 << 10
	HTTPMaxBodyBytes      = 1 << 20
	TracerouteMaxTTL      = 40
	TracerouteMaxProbes   = 3
	TracerouteMaxHopMs    = 3000
	NTPMaxSamples         = 4
	ThroughputMaxSec      = 15
	ThroughputMaxBytes    = 200 << 20
	ThroughputMaxStreams  = 4
	ThroughputDefaultSec  = 5
	ThroughputDefaultSize = 25 << 20
	MinTaskIntervalSec    = 30
	MaxTaskTimeoutMs      = 60000
	MinTracerouteInterval = 300
)

// AllowedPorts is the closed list of destination ports a measurement may use
// unless the target is an anchor. The agent enforces it independently of the
// controller: this is not a port scanner.
var AllowedPorts = map[MeasurementType][]int{
	TypeDNS:        {53, 853, 443},
	TypeHTTP:       {80, 443, 8080, 8443},
	TypeTCP:        {53, 80, 443, 853, 8080, 8443},
	TypeTLS:        {443, 853, 8443},
	TypeTraceroute: {33434, 80, 443, 53},
	TypeNTP:        {123},
	TypeQUIC:       {443, 853},
}
