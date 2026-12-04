// Package scheduler decides which node measures which target, how often, and
// why. The core is the pure function Plan: the same Input always gives the
// same Output, so plans can be tested, simulated and explained. Around it sit
// a store (loads the Input from PostgreSQL, applies the difference in one
// transaction) and a run loop. See docs/architecture/scheduler.md.
package scheduler

import (
	"encoding/json"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Buckets of a node's budget.
const (
	BucketRegional        = "regional"
	BucketGlobalReference = "global_reference"
	BucketSupraRegional   = "supra_regional"
	BucketDiagnostic      = "diagnostic"
	BucketNodeToNode      = "node_to_node"
)

// Buckets lists all buckets in the order they are reported.
var Buckets = []string{BucketRegional, BucketGlobalReference, BucketSupraRegional, BucketDiagnostic, BucketNodeToNode}

// Budget bounds what the recurring plan of one node may consume.
type Budget struct {
	MaxAssignments    int     `json:"max_assignments"`
	MaxRequestsPerMin float64 `json:"max_requests_per_min"`
	MaxBytesPerDay    int64   `json:"max_bytes_per_day"`
}

// Settings are the scheduler's knobs. They live in system_settings under the
// keys named in the comments; a missing key selects the default.
type Settings struct {
	Enabled       bool `json:"enabled"`        // scheduler.enabled
	EmergencyStop bool `json:"emergency_stop"` // scheduler.emergency_stop
	IntervalSec   int  `json:"interval_sec"`   // scheduler.interval_sec
	// BucketShares splits every node budget. The diagnostic share is never
	// assigned: it is headroom for one-off jobs. scheduler.bucket_shares
	BucketShares map[string]float64 `json:"bucket_shares"`
	// ProfileBudgets is the budget per agent profile. scheduler.profile_budgets
	ProfileBudgets map[string]Budget `json:"profile_budgets"`
	// OfflineGraceSec is how long the assignments of an offline node are kept
	// before its targets are given to other nodes. scheduler.offline_grace_sec
	OfflineGraceSec int `json:"offline_grace_sec"`
	// AllowThroughput enables throughput measurements at all. Even then they
	// only run against anchors and on nodes whose operator allows them.
	// scheduler.allow_throughput
	AllowThroughput bool `json:"allow_throughput"`
	// ThroughputPerNode is the most throughput assignments one node gets
	// over all plans. scheduler.throughput_per_node
	ThroughputPerNode int `json:"throughput_per_node"`
	// TargetDiagnosticReserve is the share of every target's request budget
	// that recurring plans leave free for diagnostics.
	// scheduler.target_diagnostic_reserve
	TargetDiagnosticReserve float64 `json:"target_diagnostic_reserve"`
	// MaxStretchFactor bounds how far an interval may be stretched when a
	// budget is tight. scheduler.max_stretch_factor
	MaxStretchFactor int `json:"max_stretch_factor"`
}

// DefaultSettings returns the documented defaults.
func DefaultSettings() Settings {
	return Settings{
		Enabled:       true,
		EmergencyStop: false,
		IntervalSec:   300,
		BucketShares: map[string]float64{
			BucketRegional:        0.40,
			BucketGlobalReference: 0.25,
			BucketSupraRegional:   0.20,
			BucketDiagnostic:      0.10,
			BucketNodeToNode:      0.05,
		},
		ProfileBudgets: map[string]Budget{
			string(protocol.ProfileMinimal):         {MaxAssignments: 40, MaxRequestsPerMin: 20, MaxBytesPerDay: 50 << 20},
			string(protocol.ProfileBalanced):        {MaxAssignments: 120, MaxRequestsPerMin: 60, MaxBytesPerDay: 250 << 20},
			string(protocol.ProfileHighPerformance): {MaxAssignments: 300, MaxRequestsPerMin: 180, MaxBytesPerDay: 1 << 30},
			string(protocol.ProfileAnchor):          {MaxAssignments: protocol.MaxPlanTasks, MaxRequestsPerMin: 300, MaxBytesPerDay: 4 << 30},
			string(protocol.ProfileCustom):          {MaxAssignments: 120, MaxRequestsPerMin: 60, MaxBytesPerDay: 250 << 20},
		},
		OfflineGraceSec:         1800,
		AllowThroughput:         false,
		ThroughputPerNode:       1,
		TargetDiagnosticReserve: 0.10,
		MaxStretchFactor:        4,
	}
}

// normalized returns settings with every missing or invalid value replaced by
// its default, and the bucket shares scaled to sum to 1.
func (s Settings) normalized() Settings {
	d := DefaultSettings()
	if s.IntervalSec < 30 {
		s.IntervalSec = d.IntervalSec
	}
	shares := map[string]float64{}
	sum := 0.0
	for _, b := range Buckets {
		v, ok := s.BucketShares[b]
		if !ok || v < 0 {
			v = 0
			if len(s.BucketShares) == 0 {
				v = d.BucketShares[b]
			}
		}
		shares[b] = v
		sum += v
	}
	if sum <= 0 {
		shares, sum = d.BucketShares, 1
	}
	for b, v := range shares {
		shares[b] = v / sum
	}
	s.BucketShares = shares
	budgets := map[string]Budget{}
	for name, def := range d.ProfileBudgets {
		b, ok := s.ProfileBudgets[name]
		if !ok || b.MaxAssignments <= 0 || b.MaxRequestsPerMin <= 0 || b.MaxBytesPerDay <= 0 {
			b = def
		}
		if b.MaxAssignments > protocol.MaxPlanTasks {
			b.MaxAssignments = protocol.MaxPlanTasks
		}
		budgets[name] = b
	}
	s.ProfileBudgets = budgets
	if s.OfflineGraceSec <= 0 {
		s.OfflineGraceSec = d.OfflineGraceSec
	}
	if s.TargetDiagnosticReserve < 0 || s.TargetDiagnosticReserve >= 1 {
		s.TargetDiagnosticReserve = d.TargetDiagnosticReserve
	}
	if s.MaxStretchFactor < 1 {
		s.MaxStretchFactor = d.MaxStretchFactor
	}
	if s.ThroughputPerNode < 0 {
		s.ThroughputPerNode = d.ThroughputPerNode
	}
	return s
}

// Node is one measurement node as the planner sees it.
type Node struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	Status string `json:"status"` // protocol.NodeStatus
	Health string `json:"health"`
	Paused bool   `json:"paused"`
	// InactiveSince is when the node stopped being available (offline,
	// maintenance). Zero when unknown or when the node is available.
	InactiveSince time.Time `json:"inactive_since"`
	// LastHeartbeat decides whether a pending or quarantined node is alive:
	// the node monitor does not switch those statuses to offline.
	LastHeartbeat time.Time `json:"last_heartbeat,omitempty"`

	TrustLevel string  `json:"trust_level"`
	TrustScore float64 `json:"trust_score"` // 0..100
	Role       string  `json:"role"`

	Country     string  `json:"country"`
	Continent   string  `json:"continent"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	HasLocation bool    `json:"has_location"`

	ASN         int64  `json:"asn"`
	NetworkType string `json:"network_type"`
	// Subnet is the node's /24 (IPv4) or /48 (IPv6) in CIDR form. Nodes in
	// the same subnet count as one perspective.
	Subnet  string `json:"subnet"`
	HasIPv4 bool   `json:"has_ipv4"`
	HasIPv6 bool   `json:"has_ipv6"`

	Capabilities protocol.Capabilities `json:"capabilities"`
	LocalLimits  protocol.LocalLimits  `json:"local_limits"`
	Profile      string                `json:"profile"`

	// Budget is the effective budget: the minimum of profile budget, policy
	// limits and the operator's local limits (see EffectiveBudget).
	Budget Budget `json:"budget"`
	// BucketShares overrides the global shares for this node (from a node
	// policy). nil selects the settings.
	BucketShares map[string]float64 `json:"bucket_shares,omitempty"`
	// PolicyAllowedTypes and PolicyDeniedCategories come from node policies
	// and apply in addition to the operator's local limits.
	PolicyAllowedTypes     []protocol.MeasurementType `json:"policy_allowed_types,omitempty"`
	PolicyDeniedCategories []string                   `json:"policy_denied_categories,omitempty"`
	// MinIntervalSec is a policy floor for every interval on this node.
	MinIntervalSec int      `json:"min_interval_sec,omitempty"`
	GroupIDs       []string `json:"group_ids,omitempty"`

	// ErrorRate is the recent share of failed measurements, 0..1, or -1 when
	// unknown. Uptime is the recent availability, 0..1, or -1 when unknown.
	ErrorRate float64 `json:"error_rate"`
	Uptime    float64 `json:"uptime"`
}

// TypeConfig is the per-type part of targets.measurement_config.
type TypeConfig struct {
	Params      json.RawMessage `json:"params,omitempty"`
	IntervalSec int             `json:"interval_sec,omitempty"`
	Port        int             `json:"port,omitempty"`
}

// Target is one registry target as the planner sees it.
type Target struct {
	ID       string `json:"id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Host     string `json:"host"`
	// IPVersion pins the address family: 4, 6, or 0 for either.
	IPVersion int `json:"ip_version"`
	ASN       int64

	Country     string  `json:"country"`
	Continent   string  `json:"continent"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	HasLocation bool    `json:"has_location"`
	Scope       string  `json:"scope"`
	Anycast     bool    `json:"anycast"`
	IsAnchor    bool    `json:"is_anchor"`
	// AnchorNodeID is the node behind an anchor target. A node never
	// measures itself.
	AnchorNodeID string `json:"anchor_node_id,omitempty"`

	Protocols []string              `json:"protocols"`
	Ports     []int                 `json:"ports"`
	Config    map[string]TypeConfig `json:"measurement_config"`
	Priority  int                   `json:"priority"`

	MaxRequestsPerMin int `json:"max_requests_per_min"`
	MaxNodes          int `json:"max_nodes"`
	MinNodes          int `json:"min_nodes"`

	Status           string   `json:"status"`
	Enabled          bool     `json:"enabled"`
	ValidationStatus string   `json:"validation_status"`
	Tags             []string `json:"tags"`
	// Blocked is set by the store when an entry of target_blocklist covers the
	// target. The registry disables such targets itself; this is the second
	// line of defence.
	Blocked bool `json:"blocked,omitempty"`
}

// Measurable reports whether a target may appear in any plan: approved,
// enabled, not failing validation and not on the blocklist.
func (t *Target) Measurable() bool {
	return t.Status == "approved" && t.Enabled && t.ValidationStatus != "failing" && !t.Blocked
}

// TargetSelector is measurement_plans.target_selector. Fields are combined
// with AND, values inside a field with OR. An empty selector selects every
// target that lists the plan's measurement type.
type TargetSelector struct {
	Categories []string `json:"categories,omitempty"`
	TargetIDs  []string `json:"target_ids,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Countries  []string `json:"countries,omitempty"`
}

// NodeSelector is measurement_plans.node_selector.
type NodeSelector struct {
	GroupIDs     []string `json:"group_ids,omitempty"`
	Countries    []string `json:"countries,omitempty"`
	NetworkTypes []string `json:"network_types,omitempty"`
	MinTrust     string   `json:"min_trust,omitempty"`
	RequireIPv6  bool     `json:"require_ipv6,omitempty"`
}

// MeasurementPlan is a row of measurement_plans. Its JSON form is the
// MeasurementPlan shape of the admin API without the "live" block, which the
// API layer adds from Service.PlansLive.
type MeasurementPlan struct {
	ID              string                   `json:"id"`
	Name            string                   `json:"name"`
	Description     string                   `json:"description"`
	Status          string                   `json:"status"`
	MeasurementType protocol.MeasurementType `json:"measurement_type"`
	ConfigVersion   int                      `json:"config_version,omitempty"`
	Params          json.RawMessage          `json:"params"`
	IntervalSec     int                      `json:"interval_sec"`
	TimeoutMs       int                      `json:"timeout_ms"`
	Priority        int                      `json:"priority"`
	Bucket          string                   `json:"bucket"`
	TargetSelector  TargetSelector           `json:"target_selector"`
	NodeSelector    NodeSelector             `json:"node_selector"`
	NodesPerTarget  int                      `json:"nodes_per_target"`
	MinDistinctASNs int                      `json:"min_distinct_asns"`
	MaxDistanceKm   *int                     `json:"max_distance_km"`
	IPVersions      []int                    `json:"ip_versions"`
	BuiltIn         bool                     `json:"built_in"`
	CreatedAt       time.Time                `json:"created_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

// Reason is one entry of an assignment's explanation.
type Reason struct {
	Code   string  `json:"code"`
	Text   string  `json:"text"`
	Weight float64 `json:"weight"`
}

// Assignment is one row of measurement_assignments: node X measures target Y
// with plan Z.
type Assignment struct {
	// ID is the task ID. Empty for an assignment that does not exist yet; the
	// store gives it a UUIDv7.
	ID              string                   `json:"id,omitempty"`
	NodeID          string                   `json:"node_id"`
	TargetID        string                   `json:"target_id"`
	PlanID          string                   `json:"plan_id"`
	MeasurementType protocol.MeasurementType `json:"measurement_type"`
	IPVersion       int                      `json:"ip_version"`
	Port            int                      `json:"port"`
	Params          json.RawMessage          `json:"params"`
	IntervalSec     int                      `json:"interval_sec"`
	TimeoutMs       int                      `json:"timeout_ms"`
	Priority        int                      `json:"priority"`
	Bucket          string                   `json:"bucket"`
	Score           float64                  `json:"score"`
	Reasons         []Reason                 `json:"reasons"`
	DistanceKm      *int                     `json:"distance_km"`
	// Carried is true when the assignment was not planned in this run but
	// carried over unchanged because its node is temporarily unavailable.
	Carried bool `json:"carried,omitempty"`
}

// Key identifies an assignment independently of its ID.
type Key struct {
	NodeID, TargetID, PlanID string
	IPVersion                int
}

// Key returns the assignment's identity.
func (a *Assignment) Key() Key {
	return Key{NodeID: a.NodeID, TargetID: a.TargetID, PlanID: a.PlanID, IPVersion: a.IPVersion}
}

// LatencyKey addresses the optional topological signal: the measured median
// latency from a network to a target.
type LatencyKey struct {
	ASN      int64
	TargetID string
}

// Incident is an open incident as far as planning cares about it.
type Incident struct {
	ID        string   `json:"id"`
	TargetIDs []string `json:"target_ids"`
}

// Input is everything Plan needs. It is plain data: no clock, no database.
type Input struct {
	// Now is the planning time. Only used for the offline grace period.
	Now      time.Time         `json:"now"`
	Settings Settings          `json:"settings"`
	Nodes    []Node            `json:"nodes"`
	Targets  []Target          `json:"targets"`
	Plans    []MeasurementPlan `json:"plans"`
	// Current is the active assignment set before this run.
	Current []Assignment `json:"current"`
	// LatencyMs is optional: median latency per (node ASN, target) from
	// ClickHouse. nil disables the signal.
	LatencyMs map[LatencyKey]float32 `json:"-"`
	// Incidents is optional. Targets of open incidents keep their observers:
	// the stability bonus is doubled for them so that a plan change does not
	// remove perspectives while they are needed most.
	Incidents []Incident `json:"incidents,omitempty"`
}

// NodeUsage is what the planned assignments consume on one node.
type NodeUsage struct {
	NodeID         string         `json:"node_id"`
	Name           string         `json:"name"`
	Assignments    int            `json:"assignments"`
	RequestsPerMin float64        `json:"requests_per_min"`
	BytesPerDay    int64          `json:"bytes_per_day"`
	Budget         Budget         `json:"budget"`
	BudgetUsed     float64        `json:"budget_used"` // largest of the three ratios, 0..1
	ByBucket       map[string]int `json:"by_bucket"`
	// Exhausted names the budget dimensions that refused at least one
	// assignment in this run: assignments, requests, bytes.
	Exhausted []string `json:"exhausted,omitempty"`
}

// TargetUsage is what the planned assignments send to one target.
type TargetUsage struct {
	TargetID          string  `json:"target_id"`
	Name              string  `json:"name"`
	Nodes             int     `json:"nodes"`
	DistinctASNs      int     `json:"distinct_asns"`
	RequestsPerMin    float64 `json:"requests_per_min"`
	MaxRequestsPerMin int     `json:"max_requests_per_min"`
	MaxNodes          int     `json:"max_nodes"`
	MinNodes          int     `json:"min_nodes"`
	// RequestedPerMin is what the plans asked for before the budget was
	// applied.
	RequestedPerMin float64 `json:"requested_per_min"`
	UnderObserved   bool    `json:"under_observed"`
}

// RateLimitEvent records observers that were wanted but not assigned because
// a target budget would have been exceeded.
type RateLimitEvent struct {
	TargetID string `json:"target_id"`
	PlanID   string `json:"plan_id"`
	Wanted   int    `json:"wanted"`
	Granted  int    `json:"granted"`
	// Limit is max_requests_per_min or max_nodes.
	Limit string `json:"limit"`
}

// Stats summarizes a run. It is stored in scheduler_runs.stats.
type Stats struct {
	NodesTotal         int            `json:"nodes_total"`
	NodesConsidered    int            `json:"nodes_considered"` // eligible for new assignments
	TargetsConsidered  int            `json:"targets_considered"`
	PlansActive        int            `json:"plans_active"`
	Pairs              int            `json:"pairs"` // (plan, target) combinations
	Assignments        int            `json:"assignments_total"`
	Added              int            `json:"assignments_added"`
	Removed            int            `json:"assignments_removed"`
	Changed            int            `json:"assignments_changed"`
	Unchanged          int            `json:"assignments_unchanged"`
	Carried            int            `json:"assignments_carried"`
	RateLimited        int            `json:"rate_limited"`
	IntervalsStretched int            `json:"intervals_stretched"`
	Overflow           int            `json:"overflow_assignments"` // placed with budget left over from other buckets
	Churn              float64        `json:"churn"`                // (added + removed) / max(1, previous total)
	NodesAffected      int            `json:"nodes_affected"`
	TargetsBelowMin    int            `json:"targets_below_min_nodes"`
	PairsShortOfASNs   int            `json:"pairs_short_of_asns"`
	ByBucket           map[string]int `json:"by_bucket"`
	ByType             map[string]int `json:"by_type"`
	RequestsPerMin     float64        `json:"requests_per_min"`
	BytesPerDay        int64          `json:"bytes_per_day"`
	Skipped            string         `json:"skipped,omitempty"` // emergency_stop
}

// Diff is the difference between the current and the planned assignment set.
type Diff struct {
	Added   []Assignment `json:"added"`
	Removed []Assignment `json:"removed"`
	// Changed holds planned assignments whose task-relevant fields differ from
	// the current row (type, params, port, interval, timeout, priority, bucket).
	Changed []Assignment `json:"changed"`
	// Refreshed holds assignments whose task is unchanged but whose score moved
	// noticeably. They are rewritten without a plan version bump.
	Refreshed []Assignment `json:"refreshed"`
	// AffectedNodes are the nodes whose plan changes, sorted.
	AffectedNodes []string `json:"affected_nodes"`
}

// Output is the result of Plan.
type Output struct {
	// Assignments is the complete desired set, sorted by node, target, plan.
	Assignments []Assignment     `json:"assignments"`
	Nodes       []NodeUsage      `json:"nodes"`
	Targets     []TargetUsage    `json:"targets"`
	RateLimited []RateLimitEvent `json:"rate_limited"`
	Warnings    []string         `json:"warnings"`
	Diff        Diff             `json:"diff"`
	Stats       Stats            `json:"stats"`
}
