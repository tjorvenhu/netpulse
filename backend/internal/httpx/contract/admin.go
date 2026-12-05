package contract

// IDLabel is the {id, label} reference used for owners.
type IDLabel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// IDName is the {id, name} reference used in admin rows.
type IDName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AdminNode is one row of GET /api/admin/v1/nodes.
type AdminNode struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	DisplayName     string        `json:"display_name"`
	PublicID        string        `json:"public_id"`
	Status          string        `json:"status"`
	StatusReason    string        `json:"status_reason"`
	Health          string        `json:"health"`
	Ownership       string        `json:"ownership"`
	Owner           *IDLabel      `json:"owner"`
	Role            string        `json:"role"`
	TrustLevel      string        `json:"trust_level"`
	TrustScore      float64       `json:"trust_score"`
	Tags            []string      `json:"tags"`
	Country         *string       `json:"country"`
	Continent       *string       `json:"continent"`
	RegionCode      string        `json:"region_code"`
	RegionName      string        `json:"region_name"`
	City            string        `json:"city"`
	Latitude        *float64      `json:"latitude"`
	Longitude       *float64      `json:"longitude"`
	GeoConfidence   float64       `json:"geo_confidence"`
	GeoSource       string        `json:"geo_source"`
	NetworkType     string        `json:"network_type"`
	ASN             *int64        `json:"asn"`
	ASName          string        `json:"as_name"`
	ISP             string        `json:"isp"`
	IPv4            *string       `json:"ipv4"`
	IPv6            *string       `json:"ipv6"`
	HasIPv4         bool          `json:"has_ipv4"`
	HasIPv6         bool          `json:"has_ipv6"`
	AgentVersion    string        `json:"agent_version"`
	AgentOS         string        `json:"agent_os"`
	AgentOSFamily   string        `json:"agent_os_family"`
	AgentArch       string        `json:"agent_arch"`
	AgentRuntime    string        `json:"agent_runtime"`
	AgentChannel    string        `json:"agent_channel"`
	Profile         string        `json:"profile"`
	Paused          bool          `json:"paused"`
	PlanInSync      bool          `json:"plan_in_sync"`
	RegisteredAt    Time          `json:"registered_at"`
	LastHeartbeatAt *Time         `json:"last_heartbeat_at"`
	LastResultAt    *Time         `json:"last_result_at"`
	OnlineSince     *Time         `json:"online_since"`
	Live            AdminNodeLive `json:"live"`
}

type AdminNodeLive struct {
	UptimeSec          *int64   `json:"uptime_sec"`
	MeasurementsPerMin *float64 `json:"measurements_per_min"`
	ErrorRate          *float64 `json:"error_rate"`
	CPUPercent         *float64 `json:"cpu_percent"`
	MemoryRSSMB        *float64 `json:"memory_rss_mb"`
	TrafficBytesDay    *int64   `json:"traffic_bytes_day"`
	QueueResults       *int64   `json:"queue_results"`
	ClockOffsetMs      *int64   `json:"clock_offset_ms"`
	Assignments        int      `json:"assignments"`
}

// AdminNodeDetail is GET /api/admin/v1/nodes/{id}.
type AdminNodeDetail struct {
	AdminNode
	Capabilities        Object            `json:"capabilities"`
	LocalLimits         Object            `json:"local_limits"`
	EffectiveLimits     map[string]any    `json:"effective_limits"`
	MissingCapabilities map[string]string `json:"missing_capabilities"`
	PrefixV4            *string           `json:"prefix_v4"`
	PrefixV6            *string           `json:"prefix_v6"`
	Timezone            string            `json:"timezone"`
	GeoAccuracyKm       *int64            `json:"geo_accuracy_km"`
	LocationOverride    bool              `json:"location_override"`
	PlanVersion         string            `json:"plan_version"`
	PlanVersionReported string            `json:"plan_version_reported"`
	PlanGeneratedAt     *Time             `json:"plan_generated_at"`
	Identities          []NodeIdentity    `json:"identities"`
	NameHistory         []NodeNameEntry   `json:"name_history"`
	Groups              []NodeGroupRef    `json:"groups"`
	PolicyTrace         []PolicyTraceItem `json:"policy_trace"`
	Trust               NodeTrust         `json:"trust"`
	Update              NodeUpdate        `json:"update"`
}

type NodeIdentity struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	CreatedAt   Time   `json:"created_at"`
	LastUsedAt  *Time  `json:"last_used_at"`
	RevokedAt   *Time  `json:"revoked_at"`
}

type NodeNameEntry struct {
	Name      string `json:"name"`
	ValidFrom Time   `json:"valid_from"`
	ValidTo   *Time  `json:"valid_to"`
	Reason    string `json:"reason"`
}

type NodeGroupRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

type PolicyTraceItem struct {
	Setting    string  `json:"setting"`
	Value      any     `json:"value"`
	PolicyID   *string `json:"policy_id"`
	PolicyName string  `json:"policy_name"`
	Priority   int     `json:"priority"`
}

type NodeTrust struct {
	Score      float64            `json:"score"`
	Level      string             `json:"level"`
	ComputedAt *Time              `json:"computed_at"`
	Components map[string]float64 `json:"components"`
}

type NodeUpdate struct {
	Installed  string  `json:"installed"`
	Available  *string `json:"available"`
	Channel    string  `json:"channel"`
	AutoUpdate bool    `json:"auto_update"`
}

// NodeEvent is one row of GET /api/admin/v1/nodes/{id}/events.
type NodeEvent struct {
	ID       string  `json:"id"`
	At       Time    `json:"at"`
	Kind     string  `json:"kind"`
	Severity string  `json:"severity"`
	Message  string  `json:"message"`
	Details  Object  `json:"details"`
	Actor    *string `json:"actor"`
}

// NodeAssignment is one scheduler assignment with its reasons.
type NodeAssignment struct {
	ID              string                `json:"id"`
	Target          AssignmentTarget      `json:"target"`
	Plan            IDName                `json:"plan"`
	MeasurementType string                `json:"measurement_type"`
	IPVersion       int                   `json:"ip_version"`
	IntervalSec     int                   `json:"interval_sec"`
	Bucket          string                `json:"bucket"`
	Priority        int                   `json:"priority"`
	DistanceKm      *int64                `json:"distance_km"`
	Score           float64               `json:"score"`
	Reasons         []AssignmentReason    `json:"reasons"`
	LastResult      *AssignmentLastResult `json:"last_result"`
	SuccessRate1h   *float64              `json:"success_rate_1h"`
}

type AssignmentTarget struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Category string `json:"category"`
}

type AssignmentReason struct {
	Code   string  `json:"code"`
	Text   string  `json:"text"`
	Weight float64 `json:"weight"`
}

type AssignmentLastResult struct {
	At         Time     `json:"at"`
	Success    bool     `json:"success"`
	LatencyMs  *float64 `json:"latency_ms"`
	ErrorClass string   `json:"error_class"`
}

// MeasurementRow is one raw result in the admin live view.
type MeasurementRow struct {
	ResultID   string   `json:"result_id"`
	StartedAt  Time     `json:"started_at"`
	ReceivedAt Time     `json:"received_at"`
	Node       IDName   `json:"node"`
	Target     IDName   `json:"target"`
	Type       string   `json:"type"`
	IPVersion  int      `json:"ip_version"`
	Success    bool     `json:"success"`
	ErrorClass string   `json:"error_class"`
	LatencyMs  *float64 `json:"latency_ms"`
	LossPct    *float64 `json:"loss_pct"`
	Detail     Object   `json:"detail"`
}

// AdminOverview is GET /api/admin/v1/overview.
type AdminOverview struct {
	// Nodes has one key per NodeStatus plus total, platform, community, anchors.
	Nodes         map[string]int        `json:"nodes"`
	AgentVersions []AgentVersionCount   `json:"agent_versions"`
	Measurements  AdminMeasurements     `json:"measurements"`
	Scheduler     AdminSchedulerSummary `json:"scheduler"`
	Pipeline      AdminPipelineSummary  `json:"pipeline"`
	Storage       AdminStorageSummary   `json:"storage"`
	Incidents     AdminIncidentsSummary `json:"incidents"`
	Feeds         []AdminFeed           `json:"feeds"`
	Traffic       AdminTraffic          `json:"traffic"`
	Coverage      AdminCoverageSummary  `json:"coverage"`
	Alerts        []AdminAlert          `json:"alerts"`
}

type AgentVersionCount struct {
	Version string `json:"version"`
	Nodes   int    `json:"nodes"`
}

type AdminMeasurements struct {
	PerSec        *float64 `json:"per_sec"`
	Today         *int64   `json:"today"`
	FailedShare1h *float64 `json:"failed_share_1h"`
}

type AdminSchedulerSummary struct {
	LastRunAt         *Time  `json:"last_run_at"`
	LastRunStatus     string `json:"last_run_status"`
	AssignmentsActive int    `json:"assignments_active"`
	JobsQueued        int    `json:"jobs_queued"`
	Backlog           int    `json:"backlog"`
}

type AdminPipelineSummary struct {
	QueueDepth   *int64 `json:"queue_depth"`
	IngestLagSec *int64 `json:"ingest_lag_sec"`
	// Rejected1h and Duplicates1h are null: no table records what the ingest
	// refused or dropped as a duplicate.
	Rejected1h   *int64 `json:"rejected_1h"`
	Duplicates1h *int64 `json:"duplicates_1h"`
}

type AdminStorageSummary struct {
	PostgresBytes    *int64   `json:"postgres_bytes"`
	ClickHouseBytes  *int64   `json:"clickhouse_bytes"`
	ClickHouseRows   *int64   `json:"clickhouse_rows"`
	CompressionRatio *float64 `json:"compression_ratio"`
}

type AdminIncidentsSummary struct {
	Open       int            `json:"open"`
	BySeverity map[string]int `json:"by_severity"`
}

type AdminFeed struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Health        string `json:"health"`
	LastSuccessAt *Time  `json:"last_success_at"`
}

type AdminTraffic struct {
	EstimatedBytesDay *int64 `json:"estimated_bytes_day"`
}

type AdminCoverageSummary struct {
	Score     *float64 `json:"score"`
	Countries int      `json:"countries"`
	ASNs      int      `json:"asns"`
}

type AdminAlert struct {
	Level  string  `json:"level"`
	Scope  string  `json:"scope"`
	Title  string  `json:"title"`
	Detail string  `json:"detail"`
	Href   *string `json:"href"`
	// Code and Params carry what Title and Detail say, so that a client can
	// phrase it in its own language. Title and Detail stay English.
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

// SystemHealth is GET /api/admin/v1/system/health.
type SystemHealth struct {
	State      string            `json:"state"`
	Components []HealthComponent `json:"components"`
	Version    string            `json:"version"`
	Commit     string            `json:"commit"`
	StartedAt  Time              `json:"started_at"`
	// Instances are the server processes that write health reports, and
	// those announced as silent. Empty when the server cannot list them.
	Instances []ServerInstance `json:"instances"`
}

// ServerInstance is one server process in SystemHealth.
type ServerInstance struct {
	Instance     string   `json:"instance"` // host name and process id
	Self         bool     `json:"self"`     // the process that answered
	State        string   `json:"state"`    // reporting, late, silent
	Components   []string `json:"components"`
	LastReportAt *Time    `json:"last_report_at"`
	SilentSince  *Time    `json:"silent_since"` // announced as a platform problem since
}

type HealthComponent struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	State     string         `json:"state"`
	Detail    string         `json:"detail"`
	Metrics   map[string]any `json:"metrics"`
	CheckedAt Time           `json:"checked_at"`
}

// AdminTarget is one measurable endpoint in the admin API.
type AdminTarget struct {
	ID                string           `json:"id"`
	Slug              string           `json:"slug"`
	Name              string           `json:"name"`
	Category          string           `json:"category"`
	Host              string           `json:"host"`
	IPVersion         int              `json:"ip_version"`
	Provider          *IDName          `json:"provider"`
	Entity            *TargetEntityRef `json:"entity"`
	ASN               *int64           `json:"asn"`
	Country           *string          `json:"country"`
	City              string           `json:"city"`
	Latitude          *float64         `json:"latitude"`
	Longitude         *float64         `json:"longitude"`
	Scope             string           `json:"scope"`
	Anycast           bool             `json:"anycast"`
	IsAnchor          bool             `json:"is_anchor"`
	Protocols         []string         `json:"protocols"`
	Ports             []int            `json:"ports"`
	MeasurementConfig Object           `json:"measurement_config"`
	Priority          int              `json:"priority"`
	MaxRequestsPerMin int              `json:"max_requests_per_min"`
	MaxNodes          int              `json:"max_nodes"`
	MinNodes          int              `json:"min_nodes"`
	Status            string           `json:"status"`
	ApprovalBasis     string           `json:"approval_basis"`
	ApprovalNote      string           `json:"approval_note"`
	Source            *TargetSourceRef `json:"source"`
	SourceURL         string           `json:"source_url"`
	Enabled           bool             `json:"enabled"`
	LastValidatedAt   *Time            `json:"last_validated_at"`
	ValidationStatus  string           `json:"validation_status"`
	ValidationDetail  string           `json:"validation_detail"`
	Tags              []string         `json:"tags"`
	CreatedAt         Time             `json:"created_at"`
	UpdatedAt         Time             `json:"updated_at"`
	Live              AdminTargetLive  `json:"live"`
}

type TargetEntityRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type TargetSourceRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	License string `json:"license"`
}

type AdminTargetLive struct {
	NodesAssigned   int      `json:"nodes_assigned"`
	RequestsPerMin  float64  `json:"requests_per_min"`
	SuccessRate1h   *float64 `json:"success_rate_1h"`
	MedianLatencyMs *float64 `json:"median_latency_ms"`
}

// MeasurementPlan is a plan template.
type MeasurementPlan struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Description     string         `json:"description"`
	Status          string         `json:"status"`
	MeasurementType string         `json:"measurement_type"`
	Params          Object         `json:"params"`
	IntervalSec     int            `json:"interval_sec"`
	TimeoutMs       int            `json:"timeout_ms"`
	Priority        int            `json:"priority"`
	Bucket          string         `json:"bucket"`
	TargetSelector  TargetSelector `json:"target_selector"`
	NodeSelector    NodeSelector   `json:"node_selector"`
	NodesPerTarget  int            `json:"nodes_per_target"`
	MinDistinctASNs int            `json:"min_distinct_asns"`
	MaxDistanceKm   *int64         `json:"max_distance_km"`
	IPVersions      []int          `json:"ip_versions"`
	BuiltIn         bool           `json:"built_in"`
	CreatedAt       Time           `json:"created_at"`
	UpdatedAt       Time           `json:"updated_at"`
	Live            PlanLive       `json:"live"`
}

type TargetSelector struct {
	Categories []string `json:"categories,omitempty"`
	TargetIDs  []string `json:"target_ids,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Countries  []string `json:"countries,omitempty"`
}

type NodeSelector struct {
	GroupIDs     []string `json:"group_ids,omitempty"`
	Countries    []string `json:"countries,omitempty"`
	NetworkTypes []string `json:"network_types,omitempty"`
	MinTrust     string   `json:"min_trust,omitempty"`
	RequireIPv6  bool     `json:"require_ipv6,omitempty"`
}

type PlanLive struct {
	Targets        int     `json:"targets"`
	Nodes          int     `json:"nodes"`
	Assignments    int     `json:"assignments"`
	RequestsPerMin float64 `json:"requests_per_min"`
}

// PlanSimulation is POST /api/admin/v1/plans/simulate.
type PlanSimulation struct {
	Targets                    int                `json:"targets"`
	Nodes                      int                `json:"nodes"`
	Assignments                int                `json:"assignments"`
	RequestsPerMin             float64            `json:"requests_per_min"`
	EstimatedBytesDay          int64              `json:"estimated_bytes_day"`
	PerTargetMaxRequestsPerMin float64            `json:"per_target_max_requests_per_min"`
	TargetsOverBudget          []TargetOverBudget `json:"targets_over_budget"`
	NodesOverBudget            []NodeOverBudget   `json:"nodes_over_budget"`
	Sample                     []NodeAssignment   `json:"sample"`
	Warnings                   []string           `json:"warnings"`
}

type TargetOverBudget struct {
	TargetID        string  `json:"target_id"`
	Name            string  `json:"name"`
	RequestedPerMin float64 `json:"requested_per_min"`
	BudgetPerMin    float64 `json:"budget_per_min"`
}

type NodeOverBudget struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// SchedulerStatus is GET /api/admin/v1/scheduler.
type SchedulerStatus struct {
	Enabled             bool               `json:"enabled"`
	EmergencyStop       bool               `json:"emergency_stop"`
	BucketShares        map[string]float64 `json:"bucket_shares"`
	LastRuns            []SchedulerRun     `json:"last_runs"`
	AssignmentsByBucket map[string]int     `json:"assignments_by_bucket"`
	AssignmentsByType   map[string]int     `json:"assignments_by_type"`
	NodeLoad            []NodeLoad         `json:"node_load"`
}

type SchedulerRun struct {
	ID                 string `json:"id"`
	StartedAt          Time   `json:"started_at"`
	FinishedAt         *Time  `json:"finished_at"`
	Trigger            string `json:"trigger"`
	Status             string `json:"status"`
	NodesConsidered    int    `json:"nodes_considered"`
	TargetsConsidered  int    `json:"targets_considered"`
	AssignmentsTotal   int    `json:"assignments_total"`
	AssignmentsAdded   int    `json:"assignments_added"`
	AssignmentsRemoved int    `json:"assignments_removed"`
	RateLimited        int    `json:"rate_limited"`
}

type NodeLoad struct {
	NodeID         string  `json:"node_id"`
	Name           string  `json:"name"`
	Assignments    int     `json:"assignments"`
	RequestsPerMin float64 `json:"requests_per_min"`
	BudgetUsed     float64 `json:"budget_used"`
}

// NodeStreamEvent is the data of the admin stream event "node".
type NodeStreamEvent struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	Health          string `json:"health"`
	LastHeartbeatAt *Time  `json:"last_heartbeat_at"`
}

// CellActivity is one entry of the stream event "cell_activity".
type CellActivity struct {
	CellID  string `json:"cell_id"`
	Results int64  `json:"results"`
}

// StreamHeartbeat is the data of the stream event "heartbeat".
type StreamHeartbeat struct {
	At Time `json:"at"`
}

// OperatorToken is an operator access token of the signed-in account (GET
// /api/admin/v1/operator-tokens). The secret is not part of it.
type OperatorToken struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	CreatedAt  Time   `json:"created_at"`
	LastUsedAt *Time  `json:"last_used_at"`
	ExpiresAt  Time   `json:"expires_at"`
	RevokedAt  *Time  `json:"revoked_at"`
	// Scope is "read" or "write" (OperatorTokenScope of types.ts).
	Scope string `json:"scope"`
}

// CreatedOperatorToken is the answer of POST /api/admin/v1/operator-tokens.
// Token is the only time the full token is shown.
type CreatedOperatorToken struct {
	OperatorToken
	Token string `json:"token"`
}

// OperatorTokenCreate is the body of POST /api/admin/v1/operator-tokens.
type OperatorTokenCreate struct {
	Name string `json:"name"`
	// ExpiresInDays is 1 to 90, 30 when absent or 0.
	ExpiresInDays int `json:"expires_in_days"`
	// Scope is "read" (default when absent) or "write".
	Scope string `json:"scope,omitempty"`
}

// ServerUpdateJob is one server update through the host updater. State is
// requested, queued, verifying, backup, pulling, restarting, health_check,
// done or failed; Reason is set when it failed.
type ServerUpdateJob struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	FromVersion *string  `json:"from_version"`
	State       string   `json:"state"`
	Reason      *string  `json:"reason"`
	Message     string   `json:"message"`
	RolledBack  bool     `json:"rolled_back"`
	Backup      *string  `json:"backup"`
	RequestedAt *Time    `json:"requested_at"`
	StartedAt   *Time    `json:"started_at"`
	UpdatedAt   Time     `json:"updated_at"`
	FinishedAt  *Time    `json:"finished_at"`
	LogTail     []string `json:"log_tail"`
}

// ServerUpdateRelease is the newest published release as the host updater
// last saw it.
type ServerUpdateRelease struct {
	Version        string `json:"version"`
	PublishedAt    *Time  `json:"published_at"`
	HTMLURL        string `json:"html_url"`
	Notes          string `json:"notes"`
	NotesTruncated bool   `json:"notes_truncated"`
	Verified       bool   `json:"verified"`
}

// ServerUpdateStatus is GET /api/admin/v1/system/update.
type ServerUpdateStatus struct {
	Enabled            bool                 `json:"enabled"`
	UpdaterInstalled   bool                 `json:"updater_installed"`
	UpdaterHeartbeatAt *Time                `json:"updater_heartbeat_at"`
	InstalledVersion   string               `json:"installed_version"`
	HostVersion        *string              `json:"host_version"`
	Available          *ServerUpdateRelease `json:"available"`
	UpdateAvailable    bool                 `json:"update_available"`
	CheckedAt          *Time                `json:"checked_at"`
	CheckError         *string              `json:"check_error"`
	Job                *ServerUpdateJob     `json:"job"`
	History            []ServerUpdateJob    `json:"history"`
	CanRequest         bool                 `json:"can_request"`
	// BlockedReason is disabled, not_installed, running, no_release or
	// not_a_release; nil when CanRequest.
	BlockedReason *string `json:"blocked_reason"`
}

// ServerUpdateRequest is the body of POST /api/admin/v1/system/update.
type ServerUpdateRequest struct {
	Version string `json:"version"`
}
