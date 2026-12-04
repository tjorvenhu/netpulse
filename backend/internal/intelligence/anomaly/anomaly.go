// Package anomaly is the contract between the detectors (package
// intelligence), which write rows into the anomalies table, and the
// correlator (package incidents), which reads them. It holds only types and
// constants: the kinds, the scope types, the fingerprint and the JSON layout
// of anomalies.details.
package anomaly

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/loctext"
)

// Kinds of anomalies. The first block is the vocabulary of the schema
// comment in 0001_init.sql, the second block was added by the intelligence
// engine.
const (
	KindLatencyShift      = "latency_shift"
	KindLoss              = "loss"
	KindDNSFailure        = "dns_failure"
	KindHTTPFailure       = "http_failure"
	KindTLSFailure        = "tls_failure"
	KindUnreachable       = "unreachable"
	KindPathChange        = "path_change"
	KindBGPOriginChange   = "bgp_origin_change"
	KindBGPMassWithdrawal = "bgp_mass_withdrawal"
	KindBGPLeakSuspected  = "bgp_leak_suspected"
	KindRPKIInvalid       = "rpki_invalid"
	KindNodeDropout       = "node_dropout"
	KindIPv6Divergence    = "ipv6_divergence"
	KindExternalStatus    = "external_status"

	// KindSuccessRateDrop is a drop of the success rate for measurement
	// types without a more specific kind (tcp, quic, ntp) and for pooled
	// scopes (country, ASN, provider, category).
	KindSuccessRateDrop = "success_rate_drop"
	// KindIPv4Divergence mirrors ipv6_divergence: IPv4 fails, IPv6 works.
	KindIPv4Divergence = "ipv4_divergence"
	// KindNodeFailure is a single node failing most of its targets.
	KindNodeFailure = "node_failure"
	// KindCoverageDrop is a series whose measurement volume collapsed.
	KindCoverageDrop = "coverage_drop"
	// KindBGPEvent is a notable routing event without a more specific kind
	// (visibility loss, instability, path change, new prefix).
	KindBGPEvent = "bgp_event"
	// KindMeasurementInfrastructure is a problem of the platform itself
	// (ingest lag, mass offline, global volume collapse).
	KindMeasurementInfrastructure = "measurement_infrastructure"
	// KindExternalSignal is an outage signal of an external observatory
	// (IODA, Cloudflare Radar) for a country or a network: family external,
	// scope country or asn, details.external_signal.
	KindExternalSignal = "external_signal"
)

// Scope types. target, provider, asn, country, prefix and global come from
// the schema comment, node and category were added.
const (
	ScopeTarget   = "target"
	ScopeProvider = "provider" // scope_id is the provider slug
	ScopeASN      = "asn"      // scope_id is the decimal AS number of the observing nodes
	ScopeCountry  = "country"  // scope_id is the ISO 3166-1 alpha-2 code of the observing nodes
	ScopePrefix   = "prefix"
	ScopeGlobal   = "global" // scope_id is "platform" or "all"
	ScopeNode     = "node"   // scope_id is the node UUID
	ScopeCategory = "category"
)

// Families group kinds that describe the same signal. The fingerprint uses
// the family, not the kind, so an anomaly that escalates from dns_failure to
// unreachable stays one row.
const (
	FamilyAvailability = "availability"
	FamilyLatency      = "latency"
	FamilyLoss         = "loss"
	FamilyDivergence   = "divergence"
	FamilyPath         = "path"
	FamilyDropout      = "dropout"
	FamilyNode         = "node"
	FamilyCoverage     = "coverage"
	FamilyRouting      = "routing"
	FamilyExternal     = "external"
	FamilyPlatform     = "platform"
)

// Severities, ordered.
const (
	SeverityInformational = "informational"
	SeverityMinor         = "minor"
	SeverityModerate      = "moderate"
	SeverityMajor         = "major"
	SeverityCritical      = "critical"
)

// SeverityRank orders severities. Unknown values rank lowest.
func SeverityRank(s string) int {
	switch s {
	case SeverityInformational:
		return 0
	case SeverityMinor:
		return 1
	case SeverityModerate:
		return 2
	case SeverityMajor:
		return 3
	case SeverityCritical:
		return 4
	}
	return -1
}

// Impact values in Details.Impact.
const (
	ImpactOutage   = "outage"
	ImpactDegraded = "degraded"
	ImpactUnknown  = "unknown"
)

// Patterns in Independence.Pattern.
const (
	PatternDistributed = "distributed" // affected nodes in two or more independent ASNs
	PatternSingleASN   = "single_asn"  // two or more affected nodes, all in one ASN
	PatternSingleNode  = "single_node" // exactly one affected node (or several behind one /24)
	PatternWeakOnly    = "weak_only"   // only nodes with low trust or low data quality are affected
	PatternNone        = "none"        // no node qualifies as affected
)

// Dimension is the JSON object in anomalies.dimension. Empty fields are left
// out. The scope itself (target, ASN, country) is in scope_type and scope_id.
type Dimension struct {
	Type      string `json:"type,omitempty"`       // measurement type, empty for pooled scopes
	IPVersion int    `json:"ip_version,omitempty"` // 4 or 6
	TargetID  string `json:"target_id,omitempty"`  // set when an observer-side scope is limited to one target
	Ref       string `json:"ref,omitempty"`        // routing kind or status page event id for event anomalies
}

// String renders the dimension in a canonical order for the fingerprint.
func (d Dimension) String() string {
	var parts []string
	if d.IPVersion != 0 {
		parts = append(parts, fmt.Sprintf("ip_version=%d", d.IPVersion))
	}
	if d.Ref != "" {
		parts = append(parts, "ref="+d.Ref)
	}
	if d.TargetID != "" {
		parts = append(parts, "target_id="+d.TargetID)
	}
	if d.Type != "" {
		parts = append(parts, "type="+d.Type)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// Fingerprint is the dedup key of an anomaly: one open row per fingerprint.
func Fingerprint(family, scopeType, scopeID string, d Dimension) string {
	return family + "|" + scopeType + "|" + scopeID + "|" + d.String()
}

// Counts is a pair of totals.
type Counts struct {
	Total  uint64 `json:"total"`
	Failed uint64 `json:"failed"`
}

// Observed is what the evaluation window showed.
type Observed struct {
	WindowSec   int      `json:"window_sec"`
	Total       uint64   `json:"total"`
	Failed      uint64   `json:"failed"`
	SuccessRate *float64 `json:"success_rate,omitempty"`
	// Wilson interval of the success rate at the configured confidence.
	SuccessLow  *float64 `json:"success_low,omitempty"`
	SuccessHigh *float64 `json:"success_high,omitempty"`
	P50Ms       *float64 `json:"p50_ms,omitempty"`
	P95Ms       *float64 `json:"p95_ms,omitempty"`
	LossPct     *float64 `json:"loss_pct,omitempty"`
	// Recent sub-window (the last minutes of the window).
	RecentTotal  uint64 `json:"recent_total"`
	RecentFailed uint64 `json:"recent_failed"`
}

// BaselineRef is the baseline the observation was compared with.
type BaselineRef struct {
	Metric   string  `json:"metric"`   // success_rate, latency_p50, latency_p95, loss, volume
	Location float64 `json:"location"` // robust location (median)
	Scale    float64 `json:"scale"`    // robust scale (1.4826 * MAD, floored)
	Samples  int     `json:"samples"`
	Level    string  `json:"level"` // hour_of_week, hour_of_day, trailing, none
}

// Independence says who saw the problem. Counts of affected ASNs and
// countries are over reliable nodes only, with nodes that share a /24 counted
// once.
type Independence struct {
	NodesObserving     int      `json:"nodes_observing"`
	NodesAffected      int      `json:"nodes_affected"`
	WeakNodesAffected  int      `json:"weak_nodes_affected"` // low trust, low quality or in warm-up
	ASNsObserving      int      `json:"asns_observing"`
	ASNsAffected       int      `json:"asns_affected"`
	CountriesObserving int      `json:"countries_observing"`
	CountriesAffected  int      `json:"countries_affected"`
	AffectedASNs       []uint32 `json:"affected_asns,omitempty"`
	AffectedCountries  []string `json:"affected_countries,omitempty"`
	// Weighted share of affected among observing nodes, 0..1.
	AffectedShare float64 `json:"affected_share"`
	Pattern       string  `json:"pattern"`
	// For observer-side scopes (ASN, country, node): the targets that fail
	// from there, and how many distinct target networks they belong to.
	TargetsObserved int      `json:"targets_observed,omitempty"`
	TargetsAffected int      `json:"targets_affected,omitempty"`
	TargetNetworks  int      `json:"target_networks,omitempty"`
	AffectedTargets []string `json:"affected_targets,omitempty"`
}

// Cumulative counts measurements since the onset of the anomaly.
type Cumulative struct {
	From    time.Time `json:"from"`
	Through time.Time `json:"through"` // end of the last minute included
	Total   uint64    `json:"total"`
	Failed  uint64    `json:"failed"`
}

// Peak is the worst evaluation window seen while the anomaly was open.
type Peak struct {
	At             time.Time `json:"at"`
	Total          uint64    `json:"total"`
	Failed         uint64    `json:"failed"`
	FailedShare    float64   `json:"failed_share"`
	NodesAffected  int       `json:"nodes_affected"`
	NodesObserving int       `json:"nodes_observing"`
	ASNsAffected   int       `json:"asns_affected"`
	P50Ms          *float64  `json:"p50_ms,omitempty"`
}

// Latency holds the numbers of a latency level shift.
type Latency struct {
	P50Ms         float64 `json:"p50_ms"`
	P95Ms         float64 `json:"p95_ms"`
	BaselineP50Ms float64 `json:"baseline_p50_ms"`
	BaselineP95Ms float64 `json:"baseline_p95_ms"`
	RelChange     float64 `json:"rel_change"` // (p50 - baseline) / baseline
	AbsChangeMs   float64 `json:"abs_change_ms"`
	Metric        string  `json:"metric"` // which quantile fired: latency_p50 or latency_p95
}

// Routing describes a notable routing event (family routing).
type Routing struct {
	RoutingKind       string `json:"routing_kind"`
	Prefix            string `json:"prefix"`
	OriginASN         uint32 `json:"origin_asn"`
	PreviousOriginASN uint32 `json:"previous_origin_asn"`
	RPKI              string `json:"rpki"`
	PeersSeen         int    `json:"peers_seen"`
	Summary           string `json:"summary"`
	// SummaryText is Summary as a key with params (routing_notable.details),
	// nil for events recorded before keys existed.
	SummaryText    *loctext.LocalizedText `json:"summary_text,omitempty"`
	RelatedTargets []string               `json:"related_targets,omitempty"`
	RelatedASNs    []uint32               `json:"related_asns,omitempty"` // monitored ASNs the event touches
	Events         int                    `json:"events"`
}

// External describes an event from an official status page (family external).
type External struct {
	ProviderSlug string     `json:"provider_slug"`
	ProviderName string     `json:"provider_name"`
	EventID      string     `json:"event_id"` // external_status_events.id
	ExternalID   string     `json:"external_id"`
	Title        string     `json:"title"`
	Status       string     `json:"status"`
	Impact       string     `json:"impact"`
	URL          string     `json:"url"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
}

// ExternalSignal describes an outage signal of an external observatory, a
// row of external_signals (family external, kind external_signal). License
// and attribution are copied from the row, because a signal may only be
// shown with them.
type ExternalSignal struct {
	SignalID    string     `json:"signal_id"` // external_signals.id
	SourceID    string     `json:"source_id"` // ioda, cloudflare_radar
	SourceName  string     `json:"source_name"`
	ExternalID  string     `json:"external_id"`
	SignalType  string     `json:"signal_type"` // outage, traffic_anomaly
	ScopeType   string     `json:"scope_type"`  // scope at the source: country, region, asn, asn_region, origin
	ScopeCode   string     `json:"scope_code,omitempty"`
	ScopeName   string     `json:"scope_name,omitempty"`
	Country     string     `json:"country,omitempty"`
	ASN         uint32     `json:"asn,omitempty"`
	Title       string     `json:"title,omitempty"`
	Status      string     `json:"status,omitempty"`
	Cause       string     `json:"cause,omitempty"`
	OutageType  string     `json:"outage_type,omitempty"`
	Datasource  string     `json:"datasource,omitempty"`
	Score       *float64   `json:"score,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	URL         string     `json:"url,omitempty"`
	License     string     `json:"license"`
	Attribution string     `json:"attribution"`
}

// Path describes a burst of traceroute path changes (family path).
type Path struct {
	PairsObserved int `json:"pairs_observed"` // node-target pairs with a traceroute in the window
	PairsChanged  int `json:"pairs_changed"`  // pairs whose AS path hash was not seen in the baseline period
	WindowSec     int `json:"window_sec"`
	BaselineDays  int `json:"baseline_days"`
}

// Dropout describes nodes that went offline together (family dropout).
type Dropout struct {
	NodesOffline int `json:"nodes_offline"`
	NodesTotal   int `json:"nodes_total"`
	WindowSec    int `json:"window_sec"`
}

// Platform describes a problem of the measurement platform (family platform).
type Platform struct {
	Reasons      []string `json:"reasons"` // ingest_lag, ingest_stalled, mass_offline, volume_collapse
	IngestLagSec float64  `json:"ingest_lag_sec"`
	OfflineShare float64  `json:"offline_share"`
	NodesOffline int      `json:"nodes_offline"`
	NodesTotal   int      `json:"nodes_total"`
	VolumeRatio  *float64 `json:"volume_ratio,omitempty"` // observed / expected global volume
	Source       string   `json:"source"`                 // platform_health or derived
}

// Hysteresis is the bookkeeping of the open and close rules.
type Hysteresis struct {
	LastState    string     `json:"last_state"` // firing, ok, insufficient_data, paused
	LastFiringAt time.Time  `json:"last_firing_at"`
	ClearSince   *time.Time `json:"clear_since,omitempty"`
	Passes       int        `json:"passes"`
}

// Close reasons in Details.CloseReason.
const (
	CloseRecovered = "recovered" // signal back within bounds for the recovery window
	CloseNoData    = "no_data"   // no usable data for the stale period, not a recovery
	CloseEventOver = "event_over"
)

// Details is the JSON object in anomalies.details. Everything a person needs
// to understand why the anomaly exists is in here: what was observed, what it
// was compared with, how many samples, which rule fired with which thresholds.
type Details struct {
	Family       string             `json:"family"`
	Type         string             `json:"type,omitempty"`
	Rule         string             `json:"rule"`
	Explanation  string             `json:"explanation"` // the rule in one English sentence with its numbers
	Thresholds   map[string]float64 `json:"thresholds,omitempty"`
	Observed     *Observed          `json:"observed,omitempty"`
	Baseline     *BaselineRef       `json:"baseline,omitempty"`
	Independence *Independence      `json:"independence,omitempty"`
	// Effect size on a 0..1 scale: share of failing measurements beyond the
	// baseline, or the relative latency change capped at 1.
	Effect       float64           `json:"effect"`
	Impact       string            `json:"impact"`
	WarmUp       bool              `json:"warm_up,omitempty"`
	ErrorClasses map[string]uint64 `json:"error_classes,omitempty"`
	ByIPVersion  map[string]Counts `json:"by_ip_version,omitempty"`
	OnsetAt      *time.Time        `json:"onset_at,omitempty"`
	LastBadAt    *time.Time        `json:"last_bad_at,omitempty"`
	Cumulative   *Cumulative       `json:"cumulative,omitempty"`
	Peak         *Peak             `json:"peak,omitempty"`
	Latency      *Latency          `json:"latency,omitempty"`
	Routing      *Routing          `json:"routing,omitempty"`
	External     *External         `json:"external,omitempty"`
	// ExternalSignal is set for kind external_signal, External for
	// status page events. Both have the family external.
	ExternalSignal *ExternalSignal `json:"external_signal,omitempty"`
	Path           *Path           `json:"path,omitempty"`
	Dropout        *Dropout        `json:"dropout,omitempty"`
	Platform       *Platform       `json:"platform,omitempty"`
	Hysteresis     Hysteresis      `json:"hysteresis"`
	CloseReason    string          `json:"close_reason,omitempty"`
	// Labels resolved at detection time so that texts can be generated
	// without another lookup.
	ScopeLabel string `json:"scope_label,omitempty"` // target name, "AS3320 Deutsche Telekom", "Germany (DE)"
}

// Anomaly is one row of the anomalies table.
type Anomaly struct {
	ID                uuid.UUID
	DetectedAt        time.Time
	WindowStart       time.Time
	WindowEnd         time.Time
	Kind              string
	Metric            string
	ScopeType         string
	ScopeID           string
	Dimension         Dimension
	Observed          *float64
	Baseline          *float64
	Deviation         *float64
	Severity          string
	NodesAffected     int
	NodesObserving    int
	ASNsAffected      int
	CountriesAffected int
	Status            string // open, closed, dismissed
	ClosedAt          *time.Time
	IncidentID        *uuid.UUID
	Fingerprint       string
	Details           Details
}

// Family returns the family of the anomaly.
func (a *Anomaly) Family() string { return a.Details.Family }

// IsCorroborating reports whether the anomaly can only support an incident
// and never open one on its own: routing events, status page events,
// signals of external observatories and traceroute path changes.
func (a *Anomaly) IsCorroborating() bool {
	switch a.Details.Family {
	case FamilyRouting, FamilyExternal, FamilyPath:
		return true
	}
	return false
}

// Columns is the column list that ScanArgs expects, in order.
const Columns = `id, detected_at, window_start, window_end, kind, metric, scope_type, scope_id, dimension,
	observed, baseline, deviation, severity, nodes_affected, nodes_observing, asns_affected,
	countries_affected, status, closed_at, incident_id, fingerprint, details`

// Row carries the raw JSON columns between Scan and Finish.
type Row struct {
	A         Anomaly
	dimension []byte
	details   []byte
}

// ScanArgs returns the destinations for one row selected with Columns.
func (r *Row) ScanArgs() []any {
	a := &r.A
	return []any{&a.ID, &a.DetectedAt, &a.WindowStart, &a.WindowEnd, &a.Kind, &a.Metric, &a.ScopeType, &a.ScopeID,
		&r.dimension, &a.Observed, &a.Baseline, &a.Deviation, &a.Severity, &a.NodesAffected, &a.NodesObserving,
		&a.ASNsAffected, &a.CountriesAffected, &a.Status, &a.ClosedAt, &a.IncidentID, &a.Fingerprint, &r.details}
}

// Finish decodes the JSON columns after a successful Scan.
func (r *Row) Finish() (Anomaly, error) {
	if len(r.dimension) > 0 {
		if err := json.Unmarshal(r.dimension, &r.A.Dimension); err != nil {
			return r.A, fmt.Errorf("anomaly %s: dimension: %w", r.A.ID, err)
		}
	}
	if len(r.details) > 0 {
		if err := json.Unmarshal(r.details, &r.A.Details); err != nil {
			return r.A, fmt.Errorf("anomaly %s: details: %w", r.A.ID, err)
		}
	}
	return r.A, nil
}
