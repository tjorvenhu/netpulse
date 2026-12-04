// Package protocol defines the wire contract between NetPulse agents and the
// controller. It is the single source of truth for both sides.
//
// Transport: HTTPS, JSON bodies, always initiated by the agent. Request bodies
// may be gzip-compressed (Content-Encoding: gzip). All timestamps are UTC,
// RFC 3339 with millisecond precision.
//
// Compatibility: fields are only ever added. Unknown fields must be ignored by
// both sides. A breaking change requires a new path prefix (/agent/v2) and a
// bump of Version.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Version is the protocol version spoken by this build.
const Version = 1

// MinSupportedVersion is the oldest protocol version the controller accepts.
const MinSupportedVersion = 1

// HTTP paths, relative to the agent base URL.
const (
	PathEnroll        = "/agent/v1/enroll"
	PathHeartbeat     = "/agent/v1/heartbeat"
	PathPlan          = "/agent/v1/plan"
	PathResults       = "/agent/v1/results"
	PathControllerKey = "/agent/v1/controller-keys"
	PathRelease       = "/agent/v1/release"
	PathDeregister    = "/agent/v1/deregister"
	// PathRotateKey replaces the node key (RotateKeyRequest). Added 2026-12.
	PathRotateKey = "/agent/v1/rotate-key"
)

// Headers of a signed agent request. See signing.go for the canonical string.
// The controller answers with the headers of a signed response (response.go).
// An agent also sends HeaderNonce with its enrollment, so that the answer is
// bound to it.
const (
	HeaderNode      = "X-NP-Node"
	HeaderTimestamp = "X-NP-Timestamp"
	HeaderNonce     = "X-NP-Nonce"
	HeaderSignature = "X-NP-Signature"
	HeaderProtocol  = "X-NP-Protocol"
)

// Limits enforced on both sides.
const (
	// MaxClockSkew is the largest accepted difference between the request
	// timestamp and controller time. Requests outside are rejected (replay
	// protection); the response carries server time so the agent can adjust.
	MaxClockSkew = 90 * time.Second
	// MaxRequestBytes bounds any decompressed request body.
	MaxRequestBytes = 4 << 20
	// MaxResultsPerBatch bounds one result upload.
	MaxResultsPerBatch = 2000
	// MaxPlanTasks bounds the recurring tasks in one plan.
	MaxPlanTasks = 500
	// MaxPlanJobs bounds the one-off jobs in one plan.
	MaxPlanJobs = 200
	// MaxJobRepeat bounds Job.Repeat, MaxJobRetries Job.MaxRetries. The
	// runs of a job after the first are at least MinTaskIntervalSec apart
	// (MinTracerouteInterval for traceroute), whatever Job.RepeatGapSec
	// says: a job is not a way around the task interval.
	MaxJobRepeat  = 5
	MaxJobRetries = 2
	// MaxPlanValidity is the longest a plan may stay valid without a
	// successful refresh. After ExpiresAt the agent stops measuring.
	MaxPlanValidity = 6 * time.Hour
)

// MeasurementType identifies a measurement module.
type MeasurementType string

const (
	TypePing       MeasurementType = "ping"
	TypeDNS        MeasurementType = "dns"
	TypeHTTP       MeasurementType = "http"
	TypeTCP        MeasurementType = "tcp"
	TypeTLS        MeasurementType = "tls"
	TypeTraceroute MeasurementType = "traceroute"
	TypeNTP        MeasurementType = "ntp"
	TypeQUIC       MeasurementType = "quic"
	TypeThroughput MeasurementType = "throughput"
)

// AllTypes lists every measurement type known to this protocol version.
var AllTypes = []MeasurementType{
	TypePing, TypeDNS, TypeHTTP, TypeTCP, TypeTLS, TypeTraceroute, TypeNTP, TypeQUIC, TypeThroughput,
}

// NetworkType classifies the access network of a node.
type NetworkType string

const (
	NetDatacenter  NetworkType = "DC"
	NetResidential NetworkType = "RES"
	NetMobile      NetworkType = "MOB"
	NetEnterprise  NetworkType = "ENT"
	NetEducation   NetworkType = "EDU"
	NetUnknown     NetworkType = "UNK"
)

// Profile is an agent operating profile.
type Profile string

const (
	ProfileMinimal         Profile = "minimal"
	ProfileBalanced        Profile = "balanced"
	ProfileHighPerformance Profile = "high_performance"
	ProfileAnchor          Profile = "anchor"
	ProfileCustom          Profile = "custom"
)

// NodeStatus is the lifecycle state the controller assigns to a node.
type NodeStatus string

const (
	NodePending     NodeStatus = "pending"
	NodeOnline      NodeStatus = "online"
	NodeDegraded    NodeStatus = "degraded"
	NodeOffline     NodeStatus = "offline"
	NodeMaintenance NodeStatus = "maintenance"
	NodeUpdating    NodeStatus = "updating"
	NodeQuarantined NodeStatus = "quarantined"
	NodeRevoked     NodeStatus = "revoked"
	NodeRetired     NodeStatus = "retired"
)

// ---------------------------------------------------------------------------
// Enrollment
// ---------------------------------------------------------------------------

// EnrollRequest registers a node identity. It is unauthenticated but must carry
// a proof of possession of the private key (see EnrollProofMessage). Enrolling
// the same public key again is idempotent and returns the existing node.
type EnrollRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	PublicKey       string `json:"public_key"` // Ed25519, base64 (std, padded)
	Timestamp       int64  `json:"timestamp"`  // unix milliseconds
	Nonce           string `json:"nonce"`      // 16 random bytes, base64url
	Proof           string `json:"proof"`      // Ed25519 signature, base64

	// EnrollmentToken binds the node to private infrastructure or an
	// organization. Empty for public community enrollment.
	EnrollmentToken string `json:"enrollment_token,omitempty"`

	Agent        AgentInfo    `json:"agent"`
	Capabilities Capabilities `json:"capabilities"`
	LocalLimits  LocalLimits  `json:"local_limits"`
}

// EnrollResponse is returned on successful enrollment.
type EnrollResponse struct {
	NodeID   string     `json:"node_id"`   // immutable UUID
	Name     string     `json:"name"`      // e.g. DE-FRA-DC-001
	PublicID string     `json:"public_id"` // anonymized public identifier
	Status   NodeStatus `json:"status"`

	// ClaimCode lets an operator attach the node to a user account. Only
	// returned while the node is unclaimed.
	ClaimCode string `json:"claim_code,omitempty"`
	ClaimURL  string `json:"claim_url,omitempty"`

	// ControllerKeys are the Ed25519 keys the controller signs plans with.
	// The agent pins them on first enrollment (trust on first use) unless a
	// key was provided out of band in its configuration.
	ControllerKeys []ControllerKey `json:"controller_keys"`

	HeartbeatIntervalSec int       `json:"heartbeat_interval_sec"`
	ServerTime           time.Time `json:"server_time"`
}

// ControllerKey is a plan signing key.
type ControllerKey struct {
	KeyID     string     `json:"key_id"`
	PublicKey string     `json:"public_key"` // Ed25519, base64
	NotAfter  *time.Time `json:"not_after,omitempty"`
}

// ControllerKeysResponse is the response of PathControllerKey.
type ControllerKeysResponse struct {
	// ControllerKeys is the unsigned list. It is informational: an agent pins
	// keys only from Signed.
	ControllerKeys []ControllerKey `json:"controller_keys"`
	ServerTime     time.Time       `json:"server_time"`
	// Signed carries the same list for this node, signed by every valid
	// controller key, so an agent that pinned any one of them can verify it
	// across a rotation.
	Signed *SignedKeyList `json:"signed,omitempty"`
}

// SignedKeyList is a key list signed by the controller. KeyList is the exact
// byte sequence that was signed (JSON of KeyList).
type SignedKeyList struct {
	KeyList    []byte         `json:"key_list"` // base64 in transit
	Signatures []KeySignature `json:"signatures"`
}

// KeySignature is one Ed25519 signature over KeyListSigningMessage(KeyList).
type KeySignature struct {
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"`
}

// KeyList is the signed content of SignedKeyList. NodeID binds the list to
// one node, so a list fetched by another node cannot be replayed.
//
// ControllerKeys names the valid keys and may also name retired or
// deactivated keys with a NotAfter in the past (added 2026-12, additive). An
// agent takes an earlier NotAfter for a key it pinned, never a later one, and
// drops pinned keys whose NotAfter has passed as long as another pinned key
// stays valid. A key missing from the list is not dropped.
type KeyList struct {
	NodeID         string          `json:"node_id"`
	IssuedAt       time.Time       `json:"issued_at"`
	ControllerKeys []ControllerKey `json:"controller_keys"`
}

// VerifyKeyList checks s against the trusted keys and returns the list. At
// least one signature must come from a trusted key that is not expired at now,
// and the list must be issued for nodeID.
func VerifyKeyList(s SignedKeyList, trusted []ControllerKey, nodeID string, now time.Time) (KeyList, error) {
	msg := KeyListSigningMessage(s.KeyList)
	verified := false
	for _, sig := range s.Signatures {
		for _, k := range trusted {
			if k.KeyID != sig.KeyID || (k.NotAfter != nil && !k.NotAfter.After(now)) {
				continue
			}
			pub, err := DecodePublicKey(k.PublicKey)
			if err == nil && Verify(pub, msg, sig.Signature) == nil {
				verified = true
			}
		}
	}
	if !verified {
		return KeyList{}, ErrBadSignature
	}
	var out KeyList
	if err := json.Unmarshal(s.KeyList, &out); err != nil {
		return KeyList{}, fmt.Errorf("protocol: key list: %w", err)
	}
	if out.NodeID != nodeID {
		return KeyList{}, errors.New("protocol: key list issued for another node")
	}
	return out, nil
}

// AgentInfo describes the agent build and its host. Nothing here identifies
// the operator: no hostname, no usernames, no MAC addresses.
type AgentInfo struct {
	Version    string    `json:"version"`
	Commit     string    `json:"commit,omitempty"`
	OS         string    `json:"os"`                   // linux, windows, darwin
	OSFamily   string    `json:"os_family,omitempty"`  // debian, ubuntu, alpine, ...
	OSVersion  string    `json:"os_version,omitempty"` // e.g. "12"
	Arch       string    `json:"arch"`                 // amd64, arm64
	Runtime    string    `json:"runtime"`              // native, docker, podman, kubernetes
	Profile    Profile   `json:"profile"`
	Channel    string    `json:"channel"` // stable, beta, canary
	AutoUpdate bool      `json:"auto_update"`
	StartedAt  time.Time `json:"started_at"`
}

// Capabilities is what the agent found out about itself. The controller only
// assigns measurements the node can actually run.
type Capabilities struct {
	Types []MeasurementType `json:"types"`

	IPv4 bool `json:"ipv4"`
	IPv6 bool `json:"ipv6"`

	ICMP          bool `json:"icmp"`          // any working ICMP echo method
	ICMPRaw       bool `json:"icmp_raw"`      // raw sockets (CAP_NET_RAW)
	ICMPDatagram  bool `json:"icmp_datagram"` // unprivileged ping sockets
	TCP           bool `json:"tcp"`
	UDP           bool `json:"udp"`
	QUIC          bool `json:"quic"`
	DNS           bool `json:"dns"`
	Traceroute    bool `json:"traceroute"`
	TracerouteTCP bool `json:"traceroute_tcp"`
	// TracerouteMethods lists the traceroute methods that work ("icmp",
	// "udp", "tcp"). Absent from agents before December 2026; the controller
	// then assumes icmp and udp need raw ICMP.
	TracerouteMethods []string `json:"traceroute_methods,omitempty"`

	CPUCores      int    `json:"cpu_cores"`
	MemoryMB      int    `json:"memory_mb"`
	DiskFreeMB    int    `json:"disk_free_mb"`
	TimeSource    string `json:"time_source,omitempty"` // ntp, chrony, systemd-timesyncd, w32time (Windows), unknown
	ClockOffsetMs *int64 `json:"clock_offset_ms,omitempty"`

	// Missing lists capabilities that could be enabled, with the reason they
	// are not, e.g. {"icmp_raw": "CAP_NET_RAW not granted"}.
	Missing map[string]string `json:"missing,omitempty"`
}

// LocalLimits are set by the operator on the host. The controller can never
// raise them; a plan that exceeds them is trimmed by the agent.
type LocalLimits struct {
	MaxConcurrent     int               `json:"max_concurrent,omitempty"`
	MaxRequestsPerSec float64           `json:"max_requests_per_sec,omitempty"`
	MaxTrafficMBHour  int               `json:"max_traffic_mb_hour,omitempty"`
	MaxTrafficMBDay   int               `json:"max_traffic_mb_day,omitempty"`
	MaxTrafficMBMonth int               `json:"max_traffic_mb_month,omitempty"`
	MaxQueueResults   int               `json:"max_queue_results,omitempty"`
	AllowedTypes      []MeasurementType `json:"allowed_types,omitempty"`
	AllowedCategories []string          `json:"allowed_categories,omitempty"`
	DeniedCategories  []string          `json:"denied_categories,omitempty"`
	AllowNodeToNode   bool              `json:"allow_node_to_node"`
	AllowThroughput   bool              `json:"allow_throughput"`
	PublicVisibility  string            `json:"public_visibility,omitempty"` // aggregate (default), hidden
	// PolicyOverrides lists the CIDRs the operator exempted from the agent's
	// address policy (private measurement networks, tests). Empty on a
	// regular node. A node that reports any must be kept out of public data.
	PolicyOverrides []string `json:"policy_overrides,omitempty"`
	// ThroughputMBDay is the daily budget of throughput tests the operator
	// allows, in MiB. Set only with AllowThroughput. The scheduler plans no
	// throughput task whose daily volume exceeds it. Added 2026-12.
	ThroughputMBDay int `json:"throughput_mb_day,omitempty"`
}

// ---------------------------------------------------------------------------
// Heartbeat
// ---------------------------------------------------------------------------

// HeartbeatRequest is sent every HeartbeatIntervalSec (signed).
type HeartbeatRequest struct {
	Agent       AgentInfo   `json:"agent"`
	PlanVersion string      `json:"plan_version"` // version currently executed, "" if none
	Metrics     NodeMetrics `json:"metrics"`

	// Capabilities and LocalLimits are sent on the first heartbeat after start
	// and whenever CapabilitiesHash changed.
	CapabilitiesHash string        `json:"capabilities_hash"`
	Capabilities     *Capabilities `json:"capabilities,omitempty"`
	LocalLimits      *LocalLimits  `json:"local_limits,omitempty"`

	// State the agent is in: running, paused_local, paused_remote,
	// limited (a local budget is exhausted), stopped (emergency stop).
	State string `json:"state"`
	// AckedCommands lists command IDs the agent has applied.
	AckedCommands []string `json:"acked_commands,omitempty"`

	// Update is the outcome of the agent's latest self-update attempt. It is
	// sent until a newer attempt replaces it. Absent on agents that never
	// tried one.
	Update *UpdateReport `json:"update,omitempty"`
}

// NodeMetrics is the resource report of the agent process, not of the host.
type NodeMetrics struct {
	UptimeSec         int64   `json:"uptime_sec"`
	CPUPercent        float64 `json:"cpu_percent"` // agent process, share of one core
	MemoryRSSMB       float64 `json:"memory_rss_mb"`
	Goroutines        int     `json:"goroutines"`
	QueueResults      int     `json:"queue_results"` // results buffered, not yet acknowledged
	QueueDropped      int64   `json:"queue_dropped"` // results dropped since start (buffer full)
	MeasurementsTotal int64   `json:"measurements_total"`
	MeasurementsOK    int64   `json:"measurements_ok"`
	MeasurementsFail  int64   `json:"measurements_fail"`
	MeasurementsSkip  int64   `json:"measurements_skip"` // skipped because of limits
	TrafficBytesHour  int64   `json:"traffic_bytes_hour"`
	TrafficBytesDay   int64   `json:"traffic_bytes_day"`
	TrafficBytesMonth int64   `json:"traffic_bytes_month"`
	ClockOffsetMs     *int64  `json:"clock_offset_ms,omitempty"`
	RestartCount      int     `json:"restart_count"`
	LastError         string  `json:"last_error,omitempty"`
}

// HeartbeatResponse carries everything the agent needs to stay in sync.
type HeartbeatResponse struct {
	ServerTime  time.Time  `json:"server_time"`
	NodeID      string     `json:"node_id"`
	Name        string     `json:"name"`
	Status      NodeStatus `json:"status"`
	PlanVersion string     `json:"plan_version"` // fetch PathPlan when it differs

	HeartbeatIntervalSec int `json:"heartbeat_interval_sec"`
	// ResultFlushSec is the longest the agent may hold results before upload.
	ResultFlushSec int `json:"result_flush_sec"`

	Commands []Command `json:"commands,omitempty"`

	// Update is set when a newer release is offered to this node. It carries
	// version, channel, minimum protocol and release time, not the artifacts:
	// an agent that installs updates fetches them from PathRelease.
	Update *ReleaseInfo `json:"update,omitempty"`
}

// CommandType is a fixed vocabulary. There is no command that carries code,
// a shell line, a URL to download from, or free-form arguments.
type CommandType string

const (
	CmdPause         CommandType = "pause"          // stop measuring, keep heartbeating
	CmdResume        CommandType = "resume"         // resume measuring
	CmdEmergencyStop CommandType = "emergency_stop" // stop at once, drop the plan, until resume
	CmdRefreshPlan   CommandType = "refresh_plan"   // fetch the plan now
	CmdReportCaps    CommandType = "report_capabilities"
	CmdRevoked       CommandType = "revoked" // identity revoked: stop permanently
)

// Command is a controller instruction delivered in a heartbeat response.
type Command struct {
	ID     string      `json:"id"`
	Type   CommandType `json:"type"`
	Reason string      `json:"reason,omitempty"`
}

// ---------------------------------------------------------------------------
// Plan
// ---------------------------------------------------------------------------

// SignedPlan is the response of PathPlan. Plan is the exact byte sequence that
// was signed; the agent verifies Signature over Plan before decoding it.
type SignedPlan struct {
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"` // Ed25519 over PlanSigningMessage(plan), base64
	Plan      []byte `json:"plan"`      // JSON of Plan, base64 in transit
}

// Plan is the bounded local schedule of one node. The agent executes it on its
// own, so a controller outage does not stop measurements, but never beyond
// ExpiresAt.
type Plan struct {
	Version   string    `json:"version"`
	NodeID    string    `json:"node_id"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`

	Paused bool `json:"paused"`

	Tasks []Task `json:"tasks"`
	Jobs  []Job  `json:"jobs,omitempty"`

	// Limits granted by the controller. Effective limits are the minimum of
	// these and the operator's LocalLimits.
	Limits PlanLimits `json:"limits"`

	// Throughput is set when the plan holds throughput work: the hosts the
	// agent may run throughput tests against and the token it presents
	// there. Added 2026-12. See ThroughputGrant.
	Throughput *ThroughputGrant `json:"throughput,omitempty"`
	// NetworkType is the controller's classification of the node's access
	// network. The agent uses it only to refuse: NetMobile stops throughput
	// tests. It never overrides what the agent detects itself. Added 2026-12.
	NetworkType NetworkType `json:"network_type,omitempty"`

	// Blocklist is checked by the agent before every measurement, in addition
	// to its built-in address policy. Entries are CIDRs, exact hostnames, or
	// domain suffixes with a leading dot (".example.org": the name and every
	// name below it). Opt-outs of whole AS numbers arrive as the CIDRs the
	// controller knows for them. Hostnames and suffixes also apply to the
	// query name of DNS measurements.
	Blocklist []string `json:"blocklist,omitempty"`
}

// ThroughputGrant is the signed list of throughput endpoints of a plan. The
// agent runs a throughput task only against a target whose host is in Hosts
// (exact, case-insensitive), and presents Token to it in an Authorization
// header (Bearer). Token is minted by the controller for this node and is
// valid until ExpiresAt, at most as long as the plan.
type ThroughputGrant struct {
	Hosts     []string  `json:"hosts"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PlanLimits bounds what the plan may consume on the node.
type PlanLimits struct {
	MaxConcurrent     int     `json:"max_concurrent"`
	MaxRequestsPerSec float64 `json:"max_requests_per_sec"`
	MaxTrafficMBHour  int     `json:"max_traffic_mb_hour"`
	MaxTrafficMBDay   int     `json:"max_traffic_mb_day"`
}

// Task is a recurring measurement.
type Task struct {
	ID            string          `json:"id"` // assignment ID, stable across plan versions
	Type          MeasurementType `json:"type"`
	ConfigVersion int             `json:"config_version"` // version of the Params schema
	Target        Target          `json:"target"`
	Params        json.RawMessage `json:"params,omitempty"` // module-specific, see params.go
	IntervalSec   int             `json:"interval_sec"`
	JitterSec     int             `json:"jitter_sec"` // uniform random offset per run
	TimeoutMs     int             `json:"timeout_ms"`
	Priority      int             `json:"priority"` // 0..100, higher runs first under pressure
	// Bucket is the scheduler bucket that produced the task: regional,
	// global_reference, supra_regional, diagnostic, node_to_node.
	Bucket string `json:"bucket"`
}

// Job is a one-off measurement with a lease. A job that was not started
// before NotAfter is dropped and reported as expired.
type Job struct {
	ID            string          `json:"id"`
	CampaignID    string          `json:"campaign_id,omitempty"`
	Type          MeasurementType `json:"type"`
	ConfigVersion int             `json:"config_version"`
	Target        Target          `json:"target"`
	Params        json.RawMessage `json:"params,omitempty"`
	NotBefore     time.Time       `json:"not_before"`
	NotAfter      time.Time       `json:"not_after"`
	TimeoutMs     int             `json:"timeout_ms"`
	Priority      int             `json:"priority"`
	Repeat        int             `json:"repeat,omitempty"` // runs, default 1
	RepeatGapSec  int             `json:"repeat_gap_sec,omitempty"`
	MaxRetries    int             `json:"max_retries,omitempty"`
}

// Target is a measurable endpoint from the registry. Only approved registry
// endpoints ever appear in a plan; the agent still validates every address.
type Target struct {
	ID       string `json:"id"`   // registry target ID
	Host     string `json:"host"` // hostname or IP literal
	Port     int    `json:"port,omitempty"`
	Category string `json:"category"` // dns_resolver, dns_root, cloud, cdn, ixp, anchor, service, ...
	// IPVersion pins the address family: 4, 6, or 0 for "either, prefer what
	// the node has".
	IPVersion int `json:"ip_version,omitempty"`
	// Anchor is true for NetPulse-operated endpoints. Only anchors may be
	// targets of throughput or node-to-node measurements.
	Anchor bool `json:"anchor,omitempty"`
}

// ---------------------------------------------------------------------------
// Results
// ---------------------------------------------------------------------------

// ResultBatch is one upload of results (signed, gzip). Upload is idempotent:
// the controller deduplicates on Result.ID, so a batch may be resent safely.
type ResultBatch struct {
	BatchID     string    `json:"batch_id"` // UUIDv7
	NodeID      string    `json:"node_id"`
	PlanVersion string    `json:"plan_version"`
	SentAt      time.Time `json:"sent_at"`
	Results     []Result  `json:"results"`
}

// ResultAck acknowledges a batch. The agent removes acknowledged results from
// its buffer, including rejected ones (they will never be accepted).
type ResultAck struct {
	Accepted   int              `json:"accepted"`
	Duplicates int              `json:"duplicates"`
	Rejected   []RejectedResult `json:"rejected,omitempty"`
	// BackoffMs asks the agent to wait before the next upload (backpressure).
	BackoffMs  int       `json:"backoff_ms,omitempty"`
	ServerTime time.Time `json:"server_time"`
}

// RejectedResult explains why one result was not accepted.
type RejectedResult struct {
	ID     string `json:"id"`
	Reason string `json:"reason"` // unknown_task, expired, schema, timestamp, not_assigned
}

// ErrorClass is the normalized failure reason of a measurement.
type ErrorClass string

const (
	ErrNone             ErrorClass = ""
	ErrTimeout          ErrorClass = "timeout"
	ErrDNSNXDomain      ErrorClass = "dns_nxdomain"
	ErrDNSServFail      ErrorClass = "dns_servfail"
	ErrDNSRefused       ErrorClass = "dns_refused"
	ErrDNSTimeout       ErrorClass = "dns_timeout"
	ErrDNSOther         ErrorClass = "dns_error"
	ErrDNSSECBogus      ErrorClass = "dnssec_bogus"
	ErrConnRefused      ErrorClass = "connection_refused"
	ErrConnReset        ErrorClass = "connection_reset"
	ErrNetUnreachable   ErrorClass = "network_unreachable"
	ErrHostUnreachable  ErrorClass = "host_unreachable"
	ErrNoRoute          ErrorClass = "no_route"
	ErrTLSHandshake     ErrorClass = "tls_handshake"
	ErrTLSCertExpired   ErrorClass = "tls_cert_expired"
	ErrTLSCertInvalid   ErrorClass = "tls_cert_invalid"
	ErrTLSHostname      ErrorClass = "tls_hostname_mismatch"
	ErrHTTPStatus       ErrorClass = "http_status"
	ErrHTTPProtocol     ErrorClass = "http_protocol"
	ErrTooManyRedirects ErrorClass = "too_many_redirects"
	ErrResponseTooLarge ErrorClass = "response_too_large"
	ErrPacketLoss       ErrorClass = "packet_loss" // all probes lost
	ErrNoICMPReply      ErrorClass = "no_icmp_reply"
	ErrQUICHandshake    ErrorClass = "quic_handshake"
	ErrNTPKissOfDeath   ErrorClass = "ntp_kiss_of_death"
	ErrNoAddress        ErrorClass = "no_address" // no address for the requested family
	ErrBlockedByPolicy  ErrorClass = "blocked_by_policy"
	ErrUnsupported      ErrorClass = "unsupported"
	ErrLocalLimit       ErrorClass = "local_limit"
	ErrExpired          ErrorClass = "expired"
	ErrInvalidParams    ErrorClass = "invalid_params"
	ErrLocalNetwork     ErrorClass = "local_network" // the node itself has no connectivity
	ErrInternal         ErrorClass = "internal"
)

// Result is one measurement outcome. Exactly one of the typed detail fields is
// set, matching Type. A blocked, skipped or expired measurement is reported
// with Success=false and the matching ErrorClass so that missing data is never
// mistaken for a successful measurement.
type Result struct {
	ID     string          `json:"id"` // UUIDv7 generated by the agent
	TaskID string          `json:"task_id,omitempty"`
	JobID  string          `json:"job_id,omitempty"`
	Target string          `json:"target_id"`
	Type   MeasurementType `json:"type"`

	ScheduledAt time.Time `json:"scheduled_at"` // when the run was due
	StartedAt   time.Time `json:"started_at"`   // when the module started (agent clock)
	DurationMs  float64   `json:"duration_ms"`

	IPVersion  int    `json:"ip_version,omitempty"` // 4 or 6, family actually used
	ResolvedIP string `json:"resolved_ip,omitempty"`

	Success     bool       `json:"success"`
	ErrorClass  ErrorClass `json:"error_class,omitempty"`
	ErrorDetail string     `json:"error_detail,omitempty"` // short, no payload data, max 200 chars

	// BytesSent/BytesReceived are estimates used for traffic accounting.
	BytesSent     int64 `json:"bytes_sent,omitempty"`
	BytesReceived int64 `json:"bytes_received,omitempty"`

	Ping       *PingResult       `json:"ping,omitempty"`
	DNS        *DNSResult        `json:"dns,omitempty"`
	HTTP       *HTTPResult       `json:"http,omitempty"`
	TCP        *TCPResult        `json:"tcp,omitempty"`
	TLS        *TLSResult        `json:"tls,omitempty"`
	Traceroute *TracerouteResult `json:"traceroute,omitempty"`
	NTP        *NTPResult        `json:"ntp,omitempty"`
	QUIC       *QUICResult       `json:"quic,omitempty"`
	// Throughput is the detail of a throughput test. Added 2026-12.
	Throughput *ThroughputResult `json:"throughput,omitempty"`
}

// PingResult holds ICMP echo statistics. RTT values are milliseconds.
type PingResult struct {
	Method     string    `json:"method"` // icmp_raw, icmp_datagram, icmp_iphlpapi (Windows IP helper API)
	Sent       int       `json:"sent"`
	Received   int       `json:"received"`
	LossPct    float64   `json:"loss_pct"`
	MinMs      float64   `json:"min_ms"`
	AvgMs      float64   `json:"avg_ms"`
	MedianMs   float64   `json:"median_ms"`
	MaxMs      float64   `json:"max_ms"`
	StddevMs   float64   `json:"stddev_ms"`
	JitterMs   float64   `json:"jitter_ms"` // mean absolute difference of consecutive RTTs
	PacketSize int       `json:"packet_size"`
	TTL        int       `json:"ttl,omitempty"`
	RTTsMs     []float64 `json:"rtts_ms,omitempty"` // -1 for a lost probe
}

// DNSResult holds one DNS query outcome.
type DNSResult struct {
	Transport   string   `json:"transport"` // udp, tcp, dot, doh, doq
	Server      string   `json:"server"`    // resolver address or DoH URL host
	QName       string   `json:"qname"`
	QType       string   `json:"qtype"`
	RCode       string   `json:"rcode"` // NOERROR, NXDOMAIN, SERVFAIL, REFUSED, ...
	ResolveMs   float64  `json:"resolve_ms"`
	AnswerCount int      `json:"answer_count"`
	Answers     []string `json:"answers,omitempty"` // normalized rdata, max 16
	MinTTL      int      `json:"min_ttl,omitempty"`
	ResponseSz  int      `json:"response_size"`
	Truncated   bool     `json:"truncated,omitempty"`
	TCPFallback bool     `json:"tcp_fallback,omitempty"`
	AD          bool     `json:"ad"` // authenticated data flag set by the resolver
	DNSSECOK    *bool    `json:"dnssec_ok,omitempty"`
	// ExpectedMatch reports the outcome of the task's expectation, if any.
	ExpectedMatch *bool  `json:"expected_match,omitempty"`
	NSID          string `json:"nsid,omitempty"` // identifies the anycast instance, if offered
}

// HTTPResult holds the timing breakdown of one HTTP request.
type HTTPResult struct {
	URL           string  `json:"url"`
	Method        string  `json:"method"`
	StatusCode    int     `json:"status_code"`
	HTTPVersion   string  `json:"http_version"` // 1.1, 2, 3
	DNSMs         float64 `json:"dns_ms"`
	ConnectMs     float64 `json:"connect_ms"`
	TLSMs         float64 `json:"tls_ms"`
	TTFBMs        float64 `json:"ttfb_ms"`
	TotalMs       float64 `json:"total_ms"`
	Redirects     int     `json:"redirects"`
	BodyBytes     int64   `json:"body_bytes"` // bytes read, capped by the limit
	BodyTruncated bool    `json:"body_truncated,omitempty"`
	TLSVersion    string  `json:"tls_version,omitempty"`
	ALPN          string  `json:"alpn,omitempty"`
	// FailedPhase names the phase that failed: dns, connect, tls, request,
	// response.
	FailedPhase string `json:"failed_phase,omitempty"`
}

// TCPResult holds a TCP connect measurement.
type TCPResult struct {
	Port      int     `json:"port"`
	ConnectMs float64 `json:"connect_ms"`
}

// TLSResult holds a TLS handshake measurement.
type TLSResult struct {
	Port            int       `json:"port"`
	ServerName      string    `json:"server_name"`
	HandshakeMs     float64   `json:"handshake_ms"`
	ConnectMs       float64   `json:"connect_ms"`
	Version         string    `json:"version"` // TLS1.2, TLS1.3
	CipherSuite     string    `json:"cipher_suite"`
	ALPN            string    `json:"alpn,omitempty"`
	ChainValid      bool      `json:"chain_valid"`
	HostnameValid   bool      `json:"hostname_valid"`
	NotBefore       time.Time `json:"not_before"`
	NotAfter        time.Time `json:"not_after"`
	DaysRemaining   int       `json:"days_remaining"`
	Issuer          string    `json:"issuer"`
	Subject         string    `json:"subject"`
	SANCount        int       `json:"san_count"`
	ChainLength     int       `json:"chain_length"`
	LeafFingerprint string    `json:"leaf_fingerprint"` // SHA-256, hex
	OCSPStapled     bool      `json:"ocsp_stapled"`
	KeyType         string    `json:"key_type,omitempty"` // ECDSA-P256, RSA-2048, Ed25519
}

// TracerouteResult holds one path measurement. A hop without reply is normal
// (ICMP rate limiting) and is recorded with Replies=0, never as a failure.
type TracerouteResult struct {
	Method    string          `json:"method"` // icmp, udp, tcp
	Port      int             `json:"port,omitempty"`
	Reached   bool            `json:"reached"`
	HopCount  int             `json:"hop_count"`
	MaxTTL    int             `json:"max_ttl"`
	ProbesPer int             `json:"probes_per_hop"`
	Hops      []TracerouteHop `json:"hops"`
	// PathHash is a stable hash of the responding hop addresses. It is used to
	// detect path changes; ECMP makes several hashes per pair normal.
	PathHash string `json:"path_hash"`
}

// TracerouteHop is one TTL step.
type TracerouteHop struct {
	TTL     int       `json:"ttl"`
	Addrs   []string  `json:"addrs,omitempty"` // distinct responders (ECMP)
	RTTsMs  []float64 `json:"rtts_ms,omitempty"`
	Replies int       `json:"replies"`
	ICMPErr string    `json:"icmp_err,omitempty"` // e.g. host_unreachable, admin_prohibited
	// Masked names the responders whose address is not reported because it
	// is not a global address (the operator's own network, the provider's
	// CGNAT): one address class per distinct responder, such as "private",
	// "cgnat", "link_local" or "unique_local", sorted. Their replies count
	// in Replies and RTTsMs. Agents before this field reported the address.
	Masked []string `json:"masked,omitempty"`
}

// NTPResult holds one NTP exchange.
type NTPResult struct {
	Stratum      int     `json:"stratum"`
	OffsetMs     float64 `json:"offset_ms"`
	DelayMs      float64 `json:"delay_ms"`
	RootDelayMs  float64 `json:"root_delay_ms"`
	RootDispMs   float64 `json:"root_dispersion_ms"`
	ReferenceID  string  `json:"reference_id,omitempty"`
	Leap         int     `json:"leap"`
	Synchronized bool    `json:"synchronized"`
	Version      int     `json:"version"`
}

// QUICResult holds a QUIC handshake and optional HTTP/3 request.
type QUICResult struct {
	Port        int     `json:"port"`
	HandshakeMs float64 `json:"handshake_ms"`
	QUICVersion string  `json:"quic_version"`
	ALPN        string  `json:"alpn,omitempty"`
	H3Status    int     `json:"h3_status,omitempty"`
	H3TTFBMs    float64 `json:"h3_ttfb_ms,omitempty"`
	H3TotalMs   float64 `json:"h3_total_ms,omitempty"`
}

// ThroughputResult holds one bandwidth test against a throughput endpoint
// (see throughput.go). Durations are milliseconds.
type ThroughputResult struct {
	Direction   string `json:"direction"`    // download, upload
	HTTPVersion string `json:"http_version"` // 1.1, 2
	Streams     int    `json:"streams"`      // connections used
	// Bytes is the payload moved by all streams together.
	Bytes int64 `json:"bytes"`
	// TransferMs runs from the first payload byte to the last, over the
	// longest stream.
	TransferMs float64 `json:"transfer_ms"`
	// Mbps is Bytes*8 / TransferMs / 1000, megabits per second. 0 when
	// nothing moved.
	Mbps float64 `json:"mbps"`
	// TTFBMs is the time from sending the transfer request to the first
	// response byte, first stream.
	TTFBMs    float64 `json:"ttfb_ms"`
	ConnectMs float64 `json:"connect_ms"`
	TLSMs     float64 `json:"tls_ms"`
	// TCPRetransmits counts the segments the agent's side retransmitted,
	// summed over the streams. Absent where the host does not tell without
	// privileges (everywhere but Linux).
	TCPRetransmits *int64 `json:"tcp_retransmits,omitempty"`
	// LimitedBy says what ended the transfer: bytes (the byte cap), time
	// (the time cap) or complete (the transfer ended by itself).
	LimitedBy string `json:"limited_by,omitempty"`
	// FailedPhase names the phase that failed: dns, connect, tls, hello,
	// transfer.
	FailedPhase string `json:"failed_phase,omitempty"`
}

// ---------------------------------------------------------------------------
// Releases
// ---------------------------------------------------------------------------

// ReleaseInfo describes an agent release. It is the body of PathRelease, with
// the artifact for the node's platform. The agent verifies the signature of
// that artifact (ReleaseArtifact.Signature, made by the release key compiled
// into the agent, never by a controller key) before it touches a binary.
type ReleaseInfo struct {
	Version     string            `json:"version"`
	Channel     string            `json:"channel"`
	MinProtocol int               `json:"min_protocol"`
	ReleasedAt  time.Time         `json:"released_at"`
	Artifacts   []ReleaseArtifact `json:"artifacts,omitempty"`
	ManifestURL string            `json:"manifest_url,omitempty"`
	Mandatory   bool              `json:"mandatory,omitempty"`
}

// ReleaseArtifact is one downloadable binary of a release.
type ReleaseArtifact struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`

	// Manifest is the exact byte sequence of the ReleaseManifest the release
	// key signed for this build (JSON, base64 in transit). Signature is the
	// Ed25519 signature over ReleaseSigningMessage(Manifest), base64. KeyID
	// names the release key (KeyFingerprint of its public key). The URL is
	// not signed: the agent checks it against its own list of hosts.
	Manifest  []byte `json:"manifest,omitempty"`
	Signature string `json:"signature,omitempty"`
	KeyID     string `json:"key_id,omitempty"`
}

// ErrorResponse is the body of every non-2xx agent API response.
type ErrorResponse struct {
	// Code is one of bad_signature, clock_skew, replay, revoked,
	// rate_limited, too_large, unsupported_protocol, invalid, unknown_node,
	// unavailable, no_release, key_replaced, key_reused. Like every answer
	// of the controller, an error is signed (response.go): an agent acts on
	// revoked only when the signature verifies.
	Code       string    `json:"code"`
	Message    string    `json:"message"`
	ServerTime time.Time `json:"server_time"`
	RetryAfter int       `json:"retry_after_sec,omitempty"`
}
