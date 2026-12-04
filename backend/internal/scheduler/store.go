package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/tjorvenhu/netpulse/backend/internal/registry/netpolicy"
	"github.com/tjorvenhu/netpulse/protocol"
)

// querier is what both a pool and a transaction offer.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Keys of system_settings the scheduler reads.
const (
	SettingEnabled                 = "scheduler.enabled"
	SettingEmergencyStop           = "scheduler.emergency_stop"
	SettingBucketShares            = "scheduler.bucket_shares"
	SettingIntervalSec             = "scheduler.interval_sec"
	SettingProfileBudgets          = "scheduler.profile_budgets"
	SettingOfflineGraceSec         = "scheduler.offline_grace_sec"
	SettingAllowThroughput         = "scheduler.allow_throughput"
	SettingTargetDiagnosticReserve = "scheduler.target_diagnostic_reserve"
	SettingMaxStretchFactor        = "scheduler.max_stretch_factor"
	SettingThroughputPerNode       = "scheduler.throughput_per_node"
)

// loadSettings reads the scheduler keys of system_settings. A missing key
// selects the default. A value that does not parse is reported and ignored,
// so a typo in one setting cannot stop planning.
func loadSettings(ctx context.Context, q querier) (Settings, []string, error) {
	s := DefaultSettings()
	var problems []string
	rows, err := q.Query(ctx, `SELECT key, value FROM system_settings WHERE key LIKE 'scheduler.%'`)
	if err != nil {
		return s, nil, fmt.Errorf("scheduler: load settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return s, nil, fmt.Errorf("scheduler: load settings: %w", err)
		}
		var dst any
		switch key {
		case SettingEnabled:
			dst = &s.Enabled
		case SettingEmergencyStop:
			dst = &s.EmergencyStop
		case SettingIntervalSec:
			dst = &s.IntervalSec
		case SettingOfflineGraceSec:
			dst = &s.OfflineGraceSec
		case SettingAllowThroughput:
			dst = &s.AllowThroughput
		case SettingTargetDiagnosticReserve:
			dst = &s.TargetDiagnosticReserve
		case SettingMaxStretchFactor:
			dst = &s.MaxStretchFactor
		case SettingThroughputPerNode:
			dst = &s.ThroughputPerNode
		case SettingBucketShares:
			shares := map[string]float64{}
			if err := json.Unmarshal(raw, &shares); err != nil {
				problems = append(problems, fmt.Sprintf("Setting %s is not valid and was ignored (%v).", key, err))
			} else {
				s.BucketShares = shares
			}
			continue
		case SettingProfileBudgets:
			budgets := map[string]Budget{}
			if err := json.Unmarshal(raw, &budgets); err != nil {
				problems = append(problems, fmt.Sprintf("Setting %s is not valid and was ignored (%v).", key, err))
			} else {
				s.ProfileBudgets = budgets
			}
			continue
		default:
			continue
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			problems = append(problems, fmt.Sprintf("Setting %s is not valid and was ignored (%v).", key, err))
		}
	}
	if err := rows.Err(); err != nil {
		return s, nil, fmt.Errorf("scheduler: load settings: %w", err)
	}
	return s.normalized(), problems, nil
}

// NodePolicy is a row of node_policies as far as the scheduler reads it.
type NodePolicy struct {
	ID       string
	GroupID  string // "": applies to all nodes
	Priority int
	Settings NodePolicySettings
}

// NodePolicySettings is the scheduler's part of node_policies.settings. Other
// keys of the JSON document (update channel, rollout) belong to other parts of
// the controller and are ignored here.
type NodePolicySettings struct {
	Limits *struct {
		MaxAssignments    int     `json:"max_assignments"`
		MaxRequestsPerMin float64 `json:"max_requests_per_min"`
		MaxBytesPerDay    int64   `json:"max_bytes_per_day"`
	} `json:"limits,omitempty"`
	AllowedTypes     []protocol.MeasurementType `json:"allowed_types,omitempty"`
	DeniedCategories []string                   `json:"denied_categories,omitempty"`
	BucketShares     map[string]float64         `json:"bucket_shares,omitempty"`
	MinIntervalSec   int                        `json:"min_interval_sec,omitempty"`
}

// ApplyPolicies sets the policy-derived fields and the effective budget of a
// node. Policies must be sorted by ascending priority: for every setting the
// policy with the highest priority that sets it wins. A policy can lower a
// budget, never raise it above the profile or the operator's local limits.
func ApplyPolicies(n *Node, profile Budget, policies []NodePolicy) {
	var limit Budget
	hasLimit := false
	for i := range policies {
		pol := &policies[i]
		if pol.GroupID != "" && !contains(n.GroupIDs, pol.GroupID) {
			continue
		}
		s := &pol.Settings
		if s.Limits != nil {
			hasLimit = true
			if s.Limits.MaxAssignments > 0 {
				limit.MaxAssignments = s.Limits.MaxAssignments
			}
			if s.Limits.MaxRequestsPerMin > 0 {
				limit.MaxRequestsPerMin = s.Limits.MaxRequestsPerMin
			}
			if s.Limits.MaxBytesPerDay > 0 {
				limit.MaxBytesPerDay = s.Limits.MaxBytesPerDay
			}
		}
		if s.AllowedTypes != nil {
			n.PolicyAllowedTypes = s.AllowedTypes
		}
		if s.DeniedCategories != nil {
			n.PolicyDeniedCategories = s.DeniedCategories
		}
		if len(s.BucketShares) > 0 {
			n.BucketShares = s.BucketShares
		}
		if s.MinIntervalSec > 0 {
			n.MinIntervalSec = s.MinIntervalSec
		}
	}
	if hasLimit {
		n.Budget = EffectiveBudget(profile, &limit, n.LocalLimits)
	} else {
		n.Budget = EffectiveBudget(profile, nil, n.LocalLimits)
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// minMeasurementsForErrorRate is how many measurements a node must report
// before its error rate is used. Below that the rate is "unknown".
const minMeasurementsForErrorRate = 20

// uptimeFullAfter is how long a node must be online without interruption to
// count as fully available.
const uptimeFullAfter = 24 * time.Hour

const nodeSQL = `
SELECT n.id::text, n.name, n.status, n.health, n.paused, n.status_changed_at, n.trust_level, n.trust_score, n.role,
       coalesce(n.country::text, ''), coalesce(n.continent::text, ''), n.latitude, n.longitude, coalesce(n.asn, 0), n.network_type,
       CASE WHEN n.ipv4 IS NOT NULL THEN network(set_masklen(n.ipv4, 24))::text
            WHEN n.ipv6 IS NOT NULL THEN network(set_masklen(n.ipv6, 48))::text
            ELSE '' END,
       n.has_ipv4, n.has_ipv6, n.capabilities, n.local_limits, n.profile, n.last_metrics, n.online_since, n.last_heartbeat_at
FROM nodes n
WHERE n.status NOT IN ('retired', 'revoked')`

func loadNodes(ctx context.Context, q querier, set Settings, now time.Time) ([]Node, error) {
	groups := map[string][]string{}
	rows, err := q.Query(ctx, `SELECT node_id::text, group_id::text FROM node_group_members ORDER BY node_id, group_id`)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load node groups: %w", err)
	}
	for rows.Next() {
		var nodeID, groupID string
		if err := rows.Scan(&nodeID, &groupID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scheduler: load node groups: %w", err)
		}
		groups[nodeID] = append(groups[nodeID], groupID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load node groups: %w", err)
	}

	var policies []NodePolicy
	rows, err = q.Query(ctx, `SELECT id::text, coalesce(group_id::text, ''), priority, settings FROM node_policies WHERE enabled ORDER BY priority ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load node policies: %w", err)
	}
	for rows.Next() {
		var pol NodePolicy
		var raw []byte
		if err := rows.Scan(&pol.ID, &pol.GroupID, &pol.Priority, &raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scheduler: load node policies: %w", err)
		}
		// A policy whose settings do not parse is skipped as a whole.
		if json.Unmarshal(raw, &pol.Settings) == nil {
			policies = append(policies, pol)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load node policies: %w", err)
	}

	rows, err = q.Query(ctx, nodeSQL)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load nodes: %w", err)
	}
	defer rows.Close()
	var nodes []Node
	for rows.Next() {
		var n Node
		var statusChanged time.Time
		var lat, lon *float64
		var trust float32
		var caps, limits, metrics []byte
		var onlineSince, lastHeartbeat *time.Time
		if err := rows.Scan(&n.ID, &n.Name, &n.Status, &n.Health, &n.Paused, &statusChanged, &n.TrustLevel, &trust, &n.Role,
			&n.Country, &n.Continent, &lat, &lon, &n.ASN, &n.NetworkType, &n.Subnet,
			&n.HasIPv4, &n.HasIPv6, &caps, &limits, &n.Profile, &metrics, &onlineSince, &lastHeartbeat); err != nil {
			return nil, fmt.Errorf("scheduler: load nodes: %w", err)
		}
		n.TrustScore = float64(trust)
		if lat != nil && lon != nil {
			n.Lat, n.Lon, n.HasLocation = *lat, *lon, true
		}
		if lastHeartbeat != nil {
			n.LastHeartbeat = *lastHeartbeat
		}
		_ = json.Unmarshal(caps, &n.Capabilities)
		_ = json.Unmarshal(limits, &n.LocalLimits)
		switch protocol.NodeStatus(n.Status) {
		case protocol.NodeOffline, protocol.NodeMaintenance:
			n.InactiveSince = statusChanged
		}
		var m protocol.NodeMetrics
		_ = json.Unmarshal(metrics, &m)
		n.ErrorRate, n.Uptime = -1, -1
		if done := m.MeasurementsOK + m.MeasurementsFail; done >= minMeasurementsForErrorRate {
			n.ErrorRate = float64(m.MeasurementsFail) / float64(done)
		}
		if onlineSince != nil && !onlineSince.After(now) {
			n.Uptime = math.Min(1, now.Sub(*onlineSince).Hours()/uptimeFullAfter.Hours())
		}
		n.GroupIDs = groups[n.ID]
		ApplyPolicies(&n, set.ProfileBudgets[n.Profile], policies)
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load nodes: %w", err)
	}
	return nodes, nil
}

const targetSQL = `
SELECT t.id::text, t.slug::text, t.name, t.category, t.host, t.ip_version, coalesce(t.asn, 0),
       coalesce(t.country::text, ''), coalesce(t.continent::text, ''), t.latitude, t.longitude, t.scope, t.anycast, t.is_anchor,
       coalesce(t.anchor_node_id::text, ''), t.protocols, t.ports, t.measurement_config, t.priority,
       t.max_requests_per_min, t.max_nodes, t.min_nodes, t.status, t.enabled, t.validation_status, t.tags
FROM targets t
WHERE t.merged_into IS NULL`

func loadTargets(ctx context.Context, q querier, now time.Time) ([]Target, error) {
	var entries []netpolicy.Entry
	rows, err := q.Query(ctx, `SELECT id::text, kind, value FROM target_blocklist WHERE expires_at IS NULL OR expires_at > $1`, now)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load blocklist: %w", err)
	}
	for rows.Next() {
		var e netpolicy.Entry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Value); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scheduler: load blocklist: %w", err)
		}
		entries = append(entries, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load blocklist: %w", err)
	}
	blocklist, _ := netpolicy.NewBlocklist(entries)

	rows, err = q.Query(ctx, targetSQL)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load targets: %w", err)
	}
	defer rows.Close()
	var targets []Target
	for rows.Next() {
		var t Target
		var lat, lon *float64
		var ipVersion int16
		var ports []int32
		var config []byte
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Category, &t.Host, &ipVersion, &t.ASN,
			&t.Country, &t.Continent, &lat, &lon, &t.Scope, &t.Anycast, &t.IsAnchor,
			&t.AnchorNodeID, &t.Protocols, &ports, &config, &t.Priority,
			&t.MaxRequestsPerMin, &t.MaxNodes, &t.MinNodes, &t.Status, &t.Enabled, &t.ValidationStatus, &t.Tags); err != nil {
			return nil, fmt.Errorf("scheduler: load targets: %w", err)
		}
		t.IPVersion = int(ipVersion)
		if lat != nil && lon != nil {
			t.Lat, t.Lon, t.HasLocation = *lat, *lon, true
		}
		for _, p := range ports {
			t.Ports = append(t.Ports, int(p))
		}
		if len(config) > 0 {
			// A config that does not parse leaves the target without per-type
			// settings: it is then measured with the plan's settings.
			_ = json.Unmarshal(config, &t.Config)
		}
		if _, hit := blocklist.Match(t.Host, t.ASN); hit {
			t.Blocked = true
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load targets: %w", err)
	}
	return targets, nil
}

const planSQL = `
SELECT id::text, name, description, status, measurement_type, config_version, params, interval_sec, timeout_ms, priority, bucket,
       target_selector, node_selector, nodes_per_target, min_distinct_asns, max_distance_km, ip_versions, built_in, created_at, updated_at
FROM measurement_plans
WHERE status <> 'archived'`

func loadPlans(ctx context.Context, q querier) ([]MeasurementPlan, error) {
	rows, err := q.Query(ctx, planSQL)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load plans: %w", err)
	}
	defer rows.Close()
	var plans []MeasurementPlan
	for rows.Next() {
		var p MeasurementPlan
		var typ string
		var params, targetSel, nodeSel []byte
		var maxDistance *int32
		var versions []int16
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Status, &typ, &p.ConfigVersion, &params, &p.IntervalSec, &p.TimeoutMs, &p.Priority, &p.Bucket,
			&targetSel, &nodeSel, &p.NodesPerTarget, &p.MinDistinctASNs, &maxDistance, &versions, &p.BuiltIn, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scheduler: load plans: %w", err)
		}
		p.MeasurementType = protocol.MeasurementType(typ)
		p.Params = params
		// A selector that does not parse must not turn into "select
		// everything": the plan is taken out of planning instead.
		if json.Unmarshal(targetSel, &p.TargetSelector) != nil || json.Unmarshal(nodeSel, &p.NodeSelector) != nil {
			if p.Status == "active" {
				p.Status = "paused"
			}
		}
		if maxDistance != nil {
			d := int(*maxDistance)
			p.MaxDistanceKm = &d
		}
		for _, v := range versions {
			p.IPVersions = append(p.IPVersions, int(v))
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load plans: %w", err)
	}
	return plans, nil
}

func loadCurrent(ctx context.Context, q querier) ([]Assignment, error) {
	// The reasons are not read: the planner does not need them and they are
	// most of the table's volume.
	rows, err := q.Query(ctx, `
SELECT id::text, node_id::text, target_id::text, plan_id::text, measurement_type, ip_version, port, params,
       interval_sec, timeout_ms, priority, bucket, score, distance_km
FROM measurement_assignments
WHERE active`)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load assignments: %w", err)
	}
	defer rows.Close()
	var out []Assignment
	for rows.Next() {
		var a Assignment
		var typ string
		var ipVersion int16
		var params []byte
		var score float32
		var distance *int32
		if err := rows.Scan(&a.ID, &a.NodeID, &a.TargetID, &a.PlanID, &typ, &ipVersion, &a.Port, &params,
			&a.IntervalSec, &a.TimeoutMs, &a.Priority, &a.Bucket, &score, &distance); err != nil {
			return nil, fmt.Errorf("scheduler: load assignments: %w", err)
		}
		a.MeasurementType = protocol.MeasurementType(typ)
		a.IPVersion = int(ipVersion)
		a.Params = params
		a.Score = round3(float64(score))
		if distance != nil {
			d := int(*distance)
			a.DistanceKm = &d
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load assignments: %w", err)
	}
	return out, nil
}

func loadIncidents(ctx context.Context, q querier) ([]Incident, error) {
	rows, err := q.Query(ctx, `
SELECT i.id::text,
       ARRAY(SELECT DISTINCT x FROM unnest(i.affected_targets::text[] ||
             ARRAY(SELECT e.entity_id FROM incident_entities e WHERE e.incident_id = i.id AND e.entity_type = 'target')) AS x ORDER BY x)
FROM incidents i
WHERE i.status NOT IN ('resolved', 'false_positive')`)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load incidents: %w", err)
	}
	defer rows.Close()
	var out []Incident
	for rows.Next() {
		var inc Incident
		if err := rows.Scan(&inc.ID, &inc.TargetIDs); err != nil {
			return nil, fmt.Errorf("scheduler: load incidents: %w", err)
		}
		if len(inc.TargetIDs) > 0 {
			out = append(out, inc)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: load incidents: %w", err)
	}
	return out, nil
}

// latencyMinSamples is how many latency values an (ASN, target) pair needs in
// the window before its median is used as a signal.
const latencyMinSamples = 20

// loadLatency reads the optional topological signal: the median latency per
// node network and target over the last 24 hours. The quantile levels must be
// the ones the aggregate state was built with: ClickHouse refuses to merge a
// quantilesTDigest state with a different parameter list.
func loadLatency(ctx context.Context, ch driver.Conn) (map[LatencyKey]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := ch.Query(ctx, `
SELECT toString(target_id) AS target, node_asn, toFloat32(quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency)[1]) AS p50
FROM agg_1h
WHERE bucket >= now() - INTERVAL 24 HOUR AND type IN ('ping', 'tcp') AND node_asn != 0
GROUP BY target_id, node_asn
HAVING countMerge(latency_count) >= ?`, uint64(latencyMinSamples))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[LatencyKey]float32{}
	for rows.Next() {
		var target string
		var asn uint32
		var p50 float32
		if err := rows.Scan(&target, &asn, &p50); err != nil {
			return nil, err
		}
		if p50 > 0 && !math.IsNaN(float64(p50)) {
			out[LatencyKey{ASN: int64(asn), TargetID: target}] = p50
		}
	}
	return out, rows.Err()
}

// loadInput reads everything Plan needs.
func loadInput(ctx context.Context, q querier, set Settings, now time.Time) (Input, error) {
	in := Input{Now: now, Settings: set}
	var err error
	if in.Nodes, err = loadNodes(ctx, q, set, now); err != nil {
		return in, err
	}
	if in.Targets, err = loadTargets(ctx, q, now); err != nil {
		return in, err
	}
	if in.Plans, err = loadPlans(ctx, q); err != nil {
		return in, err
	}
	if in.Current, err = loadCurrent(ctx, q); err != nil {
		return in, err
	}
	if in.Incidents, err = loadIncidents(ctx, q); err != nil {
		return in, err
	}
	return in, nil
}

func parseUUID(s string) (pgtype.UUID, error) {
	u, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: u, Valid: true}, nil
}

func newID() string {
	return uuid.Must(uuid.NewV7()).String()
}

var applyColumns = []string{
	"id", "node_id", "target_id", "plan_id", "measurement_type", "ip_version", "port", "params",
	"interval_sec", "timeout_ms", "priority", "bucket", "score", "reasons", "distance_km",
}

// applyDiff writes the difference between the current and the planned set and
// gives every affected node a fresh plan version. It must run inside the
// transaction that holds the scheduler lock. It returns the number of rows
// written and deactivated and the nodes whose plan version was bumped.
func applyDiff(ctx context.Context, tx pgx.Tx, runID string, now time.Time, d *Diff) (written, deactivated int64, bumped []string, err error) {
	if len(d.Removed) > 0 {
		ids := make([]string, 0, len(d.Removed))
		for i := range d.Removed {
			if d.Removed[i].ID != "" {
				ids = append(ids, d.Removed[i].ID)
			}
		}
		tag, err := tx.Exec(ctx, `
UPDATE measurement_assignments SET active = false, updated_at = $2, scheduler_run_id = $3::uuid
WHERE id = ANY($1::text[]::uuid[]) AND active`, ids, now, runID)
		if err != nil {
			return 0, 0, nil, fmt.Errorf("scheduler: deactivate assignments: %w", err)
		}
		deactivated = tag.RowsAffected()
	}

	upserts := make([][]any, 0, len(d.Added)+len(d.Changed)+len(d.Refreshed))
	add := func(list []Assignment) error {
		for i := range list {
			a := &list[i]
			id := a.ID
			if id == "" {
				id = newID()
			}
			row := make([]any, 0, len(applyColumns))
			for _, s := range []string{id, a.NodeID, a.TargetID, a.PlanID} {
				u, err := parseUUID(s)
				if err != nil {
					return fmt.Errorf("scheduler: assignment has an invalid id %q: %w", s, err)
				}
				row = append(row, u)
			}
			reasons, err := json.Marshal(a.Reasons)
			if err != nil {
				return err
			}
			if a.Reasons == nil {
				reasons = []byte("[]")
			}
			var distance *int32
			if a.DistanceKm != nil {
				v := int32(*a.DistanceKm)
				distance = &v
			}
			row = append(row, string(a.MeasurementType), int16(a.IPVersion), int32(a.Port), []byte(orEmpty(a.Params)),
				int32(a.IntervalSec), int32(a.TimeoutMs), int32(a.Priority), a.Bucket, float32(a.Score), reasons, distance)
			upserts = append(upserts, row)
		}
		return nil
	}
	for _, list := range [][]Assignment{d.Added, d.Changed, d.Refreshed} {
		if err := add(list); err != nil {
			return 0, 0, nil, err
		}
	}
	if len(upserts) > 0 {
		if _, err := tx.Exec(ctx, `
CREATE TEMP TABLE scheduler_apply (
  id uuid, node_id uuid, target_id uuid, plan_id uuid, measurement_type text, ip_version smallint, port integer, params jsonb,
  interval_sec integer, timeout_ms integer, priority integer, bucket text, score real, reasons jsonb, distance_km integer
) ON COMMIT DROP`); err != nil {
			return 0, 0, nil, fmt.Errorf("scheduler: create staging table: %w", err)
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"scheduler_apply"}, applyColumns, pgx.CopyFromRows(upserts)); err != nil {
			return 0, 0, nil, fmt.Errorf("scheduler: stage assignments: %w", err)
		}
		// The joins re-check what may have changed since the input was read: a
		// target that was disabled or blocked in the meantime, a plan that was
		// paused, a node that was deleted. Such rows are dropped here and the
		// next run plans without them.
		tag, err := tx.Exec(ctx, `
INSERT INTO measurement_assignments
  (id, node_id, target_id, plan_id, measurement_type, ip_version, port, params, interval_sec, timeout_ms, priority, bucket,
   score, reasons, distance_km, active, scheduler_run_id, created_at, updated_at)
SELECT s.id, s.node_id, s.target_id, s.plan_id, s.measurement_type, s.ip_version, s.port, s.params, s.interval_sec, s.timeout_ms,
       s.priority, s.bucket, s.score, s.reasons, s.distance_km, true, $1::uuid, $2, $2
FROM scheduler_apply s
JOIN nodes n ON n.id = s.node_id
JOIN targets t ON t.id = s.target_id AND t.status = 'approved' AND t.enabled AND t.validation_status <> 'failing'
JOIN measurement_plans p ON p.id = s.plan_id AND p.status = 'active'
ON CONFLICT (node_id, target_id, plan_id, ip_version) DO UPDATE SET
  measurement_type = EXCLUDED.measurement_type, port = EXCLUDED.port, params = EXCLUDED.params,
  interval_sec = EXCLUDED.interval_sec, timeout_ms = EXCLUDED.timeout_ms, priority = EXCLUDED.priority, bucket = EXCLUDED.bucket,
  score = EXCLUDED.score, reasons = EXCLUDED.reasons, distance_km = EXCLUDED.distance_km,
  active = true, scheduler_run_id = EXCLUDED.scheduler_run_id, updated_at = EXCLUDED.updated_at`, runID, now)
		if err != nil {
			return 0, 0, nil, fmt.Errorf("scheduler: write assignments: %w", err)
		}
		written = tag.RowsAffected()
	}

	bumped, err = bumpPlanVersions(ctx, tx, d.AffectedNodes)
	if err != nil {
		return 0, 0, nil, err
	}
	return written, deactivated, bumped, nil
}

// bumpPlanVersions gives each of the nodes a fresh plan version (a UUIDv7
// string) and returns the nodes that exist. The agent API serves a new plan
// to a node whose plan_version differs from the one it reported.
func bumpPlanVersions(ctx context.Context, q querier, nodeIDs []string) ([]string, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	ids := append([]string(nil), nodeIDs...)
	sort.Strings(ids)
	versions := make([]string, len(ids))
	for i := range ids {
		versions[i] = newID()
	}
	rows, err := q.Query(ctx, `
UPDATE nodes n SET plan_version = v.version
FROM unnest($1::text[]::uuid[], $2::text[]) AS v(id, version)
WHERE n.id = v.id
RETURNING n.id::text`, ids, versions)
	if err != nil {
		return nil, fmt.Errorf("scheduler: bump plan versions: %w", err)
	}
	defer rows.Close()
	var bumped []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scheduler: bump plan versions: %w", err)
		}
		bumped = append(bumped, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scheduler: bump plan versions: %w", err)
	}
	sort.Strings(bumped)
	return bumped, nil
}
