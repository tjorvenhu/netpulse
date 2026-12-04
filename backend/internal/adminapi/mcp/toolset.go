package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// The tools pick their fields at the source: every type below decodes only
// the fields it names from the answer of an admin route, so a field that is
// not listed here (addresses, host names, coordinates, owner, names of nodes,
// emails, free-form details) never reaches the assistant. docs/api/mcp.md
// lists what each tool returns and what it leaves out.

func (s *Server) toolset() []*tool {
	return []*tool{
		{Name: "get_overview", Title: "Platform overview",
			Description: "Start here. The Operations Center overview: alerts (with stable codes), node counts by status, agent versions, " +
				"measurement throughput, scheduler and pipeline summary, storage, open incidents by severity, external feeds and coverage.",
			Input: object(map[string]any{}), run: toolOverview},
		{Name: "get_health", Title: "Component health",
			Description: "Health of the server components (api, postgres, clickhouse, scheduler, ingest, intelligence, routing, discovery, nats, ...) " +
				"with state, detail text and metrics, plus the server processes and whether they still report. Process names are replaced by labels.",
			Input: object(map[string]any{}), run: toolHealth},
		{Name: "list_sources", Title: "Discovery sources and feeds",
			Description: "External data sources (PeeringDB, RIPEstat, GeoIP databases, status feeds, ...) with health, last sync, last success, " +
				"last error text and their latest sync run. Set runs to also get recent sync runs.",
			Input: object(map[string]any{
				"runs":       intArg("Also return this many recent sync runs, newest first (0 for none).", 0, 50, 0),
				"run_status": enumList("Only runs with these statuses.", "running", "success", "partial", "failed"),
				"source":     strArg("Only runs of this source ID, e.g. peeringdb."),
			}), run: toolSources},
		{Name: "list_nodes", Title: "Measurement nodes",
			Description: "Measurement nodes with status, health, ownership, country and region, network (ASN), agent version and live metrics, " +
				"plus counts by status, country, ownership and agent version over the returned page. Nodes are identified by ID only: " +
				"names, owners, addresses, cities and coordinates are withheld.",
			Input: object(map[string]any{
				"status":    enumList("Only nodes with these statuses.", "pending", "online", "degraded", "offline", "maintenance", "updating", "quarantined", "revoked", "retired"),
				"health":    enumList("Only nodes with these health values.", "ok", "measurements_failing", "overloaded", "stale_config", "suspicious", "unknown"),
				"ownership": enumList("Only nodes of these ownerships.", "platform", "community", "enterprise"),
				"country":   strList("Only nodes in these countries (ISO 3166-1 alpha-2, e.g. DE)."),
				"asn":       strList("Only nodes in these autonomous systems (numbers)."),
				"version":   strList("Only nodes running these agent versions."),
				"limit":     intArg("Page size.", 1, 200, 50),
				"cursor":    strArg("next_cursor of the previous page."),
			}), run: toolNodes},
		{Name: "get_node", Title: "One node",
			Description: "One node by ID: status, health, region-level location, network, agent and update state, capabilities and what is missing, " +
				"effective limits, plan sync, trust score, groups and the policies that set its limits.",
			Input: withRequired(object(map[string]any{"id": strArg("Node ID (UUID) from list_nodes.")}), "id"), run: toolNode},
		{Name: "list_incidents", Title: "Incidents",
			Description: "Incidents including internal ones, newest first: category, status, severity, impact, confidence, affected countries, ASNs and providers, " +
				"node counts. By default only open incidents (not resolved, not false positive).",
			Input: object(map[string]any{
				"open":     boolArg("Only open incidents. Default true when status is not given."),
				"status":   enumList("Only incidents with these statuses.", "suspected", "investigating", "confirmed", "monitoring", "resolved", "false_positive"),
				"severity": enumList("Only incidents with these severities.", "informational", "minor", "moderate", "major", "critical"),
				"q":        strArg("Search in title and public ID."),
				"limit":    intArg("Page size.", 1, 100, 25),
				"cursor":   strArg("next_cursor of the previous page."),
			}), run: toolIncidents},
		{Name: "get_incident", Title: "One incident",
			Description: "One incident by ID or public ID with summary, analysis (observations, hypotheses, confirmed cause kept apart), timeline, " +
				"evidence, entities, attached anomalies, external status pages and external signals.",
			Input: withRequired(object(map[string]any{"id": strArg("Incident ID (UUID) or public ID.")}), "id"), run: toolIncident},
		{Name: "get_scheduler", Title: "Scheduler",
			Description: "Scheduler state: enabled, emergency stop, bucket shares, the last runs with status and error text, " +
				"active assignments by bucket and type, and the most loaded nodes (by ID).",
			Input: object(map[string]any{}), run: toolScheduler},
		{Name: "get_pipeline", Title: "Ingest pipeline and queues",
			Description: "Ingest pipeline: freshness and lag of the newest stored results, rows per minute over the last hour, queue depth, " +
				"and every queue of the message bus (depth, consumers, oldest message age, rate, redeliveries). " +
				"A part that cannot be read is reported in pipeline_error or queues_error.",
			Input: object(map[string]any{}), run: toolPipeline},
		{Name: "list_audit", Title: "Audit log",
			Description: "Recent audit log entries, newest first: when, actor type and ID, action, entity. Actor names, emails, IP addresses and " +
				"the details are withheld, only the names of the detail fields are listed.",
			Input: object(map[string]any{
				"action":      strArg("Only this action, e.g. node.quarantine or settings.update."),
				"entity_type": strArg("Only entries about this entity type, e.g. node, target, user, settings."),
				"from":        strArg("Only entries at or after this time (RFC 3339)."),
				"limit":       intArg("Page size.", 1, 100, 25),
				"cursor":      strArg("next_cursor of the previous page."),
			}), run: toolAudit},
		{Name: "get_settings", Title: "Runtime settings",
			Description: "Runtime settings of the installation (scheduler, enrollment, heartbeat, privacy threshold, retention) with value, default, " +
				"type, description and where a read-only one is changed. Secrets are not settings and never appear.",
			Input: object(map[string]any{}), run: toolSettings},
		{Name: "list_targets", Title: "Measurement targets",
			Description: "Measurement targets with category, provider, status and review state, validation result and live figures " +
				"(nodes assigned, success rate, median latency). Set pending to get the review queue instead.",
			Input: object(map[string]any{
				"pending":  boolArg("Return the review queue (targets waiting for a decision), oldest first."),
				"status":   strList("Only targets with these statuses (not with pending)."),
				"category": strList("Only targets of these categories."),
				"q":        strArg("Search in name and slug."),
				"limit":    intArg("Page size.", 1, 200, 50),
				"cursor":   strArg("next_cursor of the previous page."),
			}), run: toolTargets},
	}
}

func withRequired(schema map[string]any, names ...string) map[string]any {
	schema["required"] = names
	return schema
}

func noArgs(args json.RawMessage) error {
	var none struct{}
	return decodeArgs(args, &none)
}

// ---------------------------------------------------------------------------
// get_overview
// ---------------------------------------------------------------------------

type overviewOut struct {
	Alerts        []alertOut                     `json:"alerts"`
	Nodes         map[string]int                 `json:"nodes"`
	AgentVersions []contract.AgentVersionCount   `json:"agent_versions"`
	Measurements  contract.AdminMeasurements     `json:"measurements"`
	Scheduler     contract.AdminSchedulerSummary `json:"scheduler"`
	Pipeline      contract.AdminPipelineSummary  `json:"pipeline"`
	Storage       contract.AdminStorageSummary   `json:"storage"`
	Incidents     contract.AdminIncidentsSummary `json:"incidents"`
	Feeds         []contract.AdminFeed           `json:"feeds"`
	Traffic       contract.AdminTraffic          `json:"traffic"`
	Coverage      contract.AdminCoverageSummary  `json:"coverage"`
}

type alertOut struct {
	Level  string         `json:"level"`
	Scope  string         `json:"scope"`
	Code   string         `json:"code"`
	Title  string         `json:"title"`
	Detail string         `json:"detail"`
	Params map[string]any `json:"params"`
	// Href is the page of the operations center the alert points to.
	Href *string `json:"href"`
}

func toolOverview(inv *invocation, args json.RawMessage) (any, error) {
	if err := noArgs(args); err != nil {
		return nil, err
	}
	var out overviewOut
	if _, err := inv.read("/overview", nil, &out); err != nil {
		return nil, err
	}
	for _, a := range out.Alerts {
		if a.Code == "instance_silent" {
			if name, ok := a.Params["instance"].(string); ok {
				inv.hideInstance(name)
			}
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// get_health
// ---------------------------------------------------------------------------

type healthIn struct {
	State      string                     `json:"state"`
	Version    string                     `json:"version"`
	Commit     string                     `json:"commit"`
	StartedAt  contract.Time              `json:"started_at"`
	Components []contract.HealthComponent `json:"components"`
	Instances  []contract.ServerInstance  `json:"instances"`
}

type healthOut struct {
	State      string                     `json:"state"`
	Version    string                     `json:"version"`
	Commit     string                     `json:"commit"`
	StartedAt  contract.Time              `json:"started_at"`
	Components []contract.HealthComponent `json:"components"`
	Instances  []instanceOut              `json:"instances"`
}

// instanceOut is a server process. Its name (host name and process ID) is
// replaced by a label.
type instanceOut struct {
	Label        string         `json:"label"`
	Self         bool           `json:"self"`
	State        string         `json:"state"`
	Components   []string       `json:"components"`
	LastReportAt *contract.Time `json:"last_report_at"`
	SilentSince  *contract.Time `json:"silent_since"`
}

func toolHealth(inv *invocation, args json.RawMessage) (any, error) {
	if err := noArgs(args); err != nil {
		return nil, err
	}
	var in healthIn
	if _, err := inv.read("/system/health", nil, &in); err != nil {
		return nil, err
	}
	out := healthOut{State: in.State, Version: in.Version, Commit: in.Commit, StartedAt: in.StartedAt, Components: in.Components,
		Instances: make([]instanceOut, 0, len(in.Instances))}
	for i, p := range in.Instances {
		inv.hideInstance(p.Instance)
		out.Instances = append(out.Instances, instanceOut{Label: "process-" + strconv.Itoa(i+1), Self: p.Self, State: p.State,
			Components: p.Components, LastReportAt: p.LastReportAt, SilentSince: p.SilentSince})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// list_sources
// ---------------------------------------------------------------------------

type sourceOut struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Kind            string         `json:"kind"`
	License         string         `json:"license"`
	Enabled         bool           `json:"enabled"`
	SyncIntervalSec int            `json:"sync_interval_sec"`
	Health          string         `json:"health"`
	LastSyncAt      *contract.Time `json:"last_sync_at"`
	LastSuccessAt   *contract.Time `json:"last_success_at"`
	LastError       string         `json:"last_error"`
	LastRun         *runOut        `json:"last_run"`
}

type runOut struct {
	ID           string         `json:"id"`
	SourceID     string         `json:"source_id"`
	StartedAt    contract.Time  `json:"started_at"`
	FinishedAt   *contract.Time `json:"finished_at"`
	Status       string         `json:"status"`
	ItemsSeen    int            `json:"items_seen"`
	ItemsCreated int            `json:"items_created"`
	ItemsUpdated int            `json:"items_updated"`
	Error        string         `json:"error"`
}

func toolSources(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Runs      int      `json:"runs"`
		RunStatus []string `json:"run_status"`
		Source    string   `json:"source"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.Runs < 0 || a.Runs > 50 {
		return nil, &argError{msg: "Invalid arguments: runs must be between 0 and 50."}
	}
	out := struct {
		Sources []sourceOut `json:"sources"`
		Runs    []runOut    `json:"runs,omitempty"`
	}{}
	if _, err := inv.read("/discovery/sources", nil, &out.Sources); err != nil {
		return nil, err
	}
	if a.Runs > 0 {
		q := url.Values{"limit": {strconv.Itoa(a.Runs)}}
		setList(q, "status", a.RunStatus)
		if a.Source != "" {
			q.Set("source", a.Source)
		}
		if _, err := inv.read("/discovery/runs", q, &out.Runs); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// list_nodes, get_node
// ---------------------------------------------------------------------------

// nodeOut is a node without name, display name, owner, tags, addresses,
// prefixes, city and coordinates.
type nodeOut struct {
	ID              string                 `json:"id"`
	PublicID        string                 `json:"public_id"`
	Status          string                 `json:"status"`
	StatusReason    string                 `json:"status_reason"`
	Health          string                 `json:"health"`
	Ownership       string                 `json:"ownership"`
	Role            string                 `json:"role"`
	TrustLevel      string                 `json:"trust_level"`
	TrustScore      float64                `json:"trust_score"`
	Country         *string                `json:"country"`
	Continent       *string                `json:"continent"`
	RegionCode      string                 `json:"region_code"`
	RegionName      string                 `json:"region_name"`
	NetworkType     string                 `json:"network_type"`
	ASN             *int64                 `json:"asn"`
	ASName          string                 `json:"as_name"`
	HasIPv4         bool                   `json:"has_ipv4"`
	HasIPv6         bool                   `json:"has_ipv6"`
	AgentVersion    string                 `json:"agent_version"`
	AgentOSFamily   string                 `json:"agent_os_family"`
	AgentArch       string                 `json:"agent_arch"`
	AgentRuntime    string                 `json:"agent_runtime"`
	AgentChannel    string                 `json:"agent_channel"`
	Profile         string                 `json:"profile"`
	Paused          bool                   `json:"paused"`
	PlanInSync      bool                   `json:"plan_in_sync"`
	RegisteredAt    contract.Time          `json:"registered_at"`
	LastHeartbeatAt *contract.Time         `json:"last_heartbeat_at"`
	LastResultAt    *contract.Time         `json:"last_result_at"`
	OnlineSince     *contract.Time         `json:"online_since"`
	Live            contract.AdminNodeLive `json:"live"`
}

type nodeCounts struct {
	ByStatus       map[string]int `json:"by_status"`
	ByCountry      map[string]int `json:"by_country"`
	ByOwnership    map[string]int `json:"by_ownership"`
	ByAgentVersion map[string]int `json:"by_agent_version"`
}

func toolNodes(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Status    []string `json:"status"`
		Health    []string `json:"health"`
		Ownership []string `json:"ownership"`
		Country   []string `json:"country"`
		ASN       []string `json:"asn"`
		Version   []string `json:"version"`
		Limit     *int     `json:"limit"`
		Cursor    string   `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	limit, err := limitArg(a.Limit, 50, 200)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	setList(q, "status", a.Status)
	setList(q, "health", a.Health)
	setList(q, "ownership", a.Ownership)
	setList(q, "country", a.Country)
	setList(q, "asn", a.ASN)
	setList(q, "version", a.Version)
	if a.Cursor != "" {
		q.Set("cursor", a.Cursor)
	}
	var nodes []nodeOut
	pg, err := inv.read("/nodes", q, &nodes)
	if err != nil {
		return nil, err
	}
	counts := nodeCounts{ByStatus: map[string]int{}, ByCountry: map[string]int{}, ByOwnership: map[string]int{}, ByAgentVersion: map[string]int{}}
	for _, n := range nodes {
		counts.ByStatus[n.Status]++
		country := "unknown"
		if n.Country != nil && *n.Country != "" {
			country = *n.Country
		}
		counts.ByCountry[country]++
		counts.ByOwnership[n.Ownership]++
		if n.AgentVersion != "" {
			counts.ByAgentVersion[n.AgentVersion]++
		}
	}
	out := struct {
		Nodes      []nodeOut  `json:"nodes"`
		Returned   int        `json:"returned"`
		Total      *int64     `json:"total"`
		NextCursor *string    `json:"next_cursor"`
		Counts     nodeCounts `json:"counts_in_page"`
	}{Nodes: nodes, Returned: len(nodes), Counts: counts}
	if out.Nodes == nil {
		out.Nodes = []nodeOut{}
	}
	if pg != nil {
		out.Total, out.NextCursor = pg.Total, pg.NextCursor
	}
	return out, nil
}

// nodeCapabilities are the measurement abilities an agent reports, without
// its local limits (which list exempted address ranges).
type nodeCapabilities struct {
	Types             []string `json:"types"`
	IPv4              bool     `json:"ipv4"`
	IPv6              bool     `json:"ipv6"`
	ICMP              bool     `json:"icmp"`
	ICMPRaw           bool     `json:"icmp_raw"`
	ICMPDatagram      bool     `json:"icmp_datagram"`
	TCP               bool     `json:"tcp"`
	UDP               bool     `json:"udp"`
	QUIC              bool     `json:"quic"`
	DNS               bool     `json:"dns"`
	Traceroute        bool     `json:"traceroute"`
	TracerouteTCP     bool     `json:"traceroute_tcp"`
	TracerouteMethods []string `json:"traceroute_methods"`
	CPUCores          int      `json:"cpu_cores"`
	MemoryMB          int      `json:"memory_mb"`
	TimeSource        string   `json:"time_source"`
	ClockOffsetMs     *int64   `json:"clock_offset_ms"`
}

type nodeDetailIn struct {
	nodeOut
	Capabilities        nodeCapabilities           `json:"capabilities"`
	EffectiveLimits     map[string]any             `json:"effective_limits"`
	MissingCapabilities map[string]string          `json:"missing_capabilities"`
	Timezone            string                     `json:"timezone"`
	GeoAccuracyKm       *int64                     `json:"geo_accuracy_km"`
	LocationOverride    bool                       `json:"location_override"`
	PlanVersion         string                     `json:"plan_version"`
	PlanVersionReported string                     `json:"plan_version_reported"`
	PlanGeneratedAt     *contract.Time             `json:"plan_generated_at"`
	Groups              []contract.NodeGroupRef    `json:"groups"`
	PolicyTrace         []contract.PolicyTraceItem `json:"policy_trace"`
	Trust               contract.NodeTrust         `json:"trust"`
	Update              contract.NodeUpdate        `json:"update"`
	Identities          []struct {
		RevokedAt *contract.Time `json:"revoked_at"`
	} `json:"identities"`
}

type nodeDetailOut struct {
	nodeOut
	Capabilities        nodeCapabilities           `json:"capabilities"`
	MissingCapabilities map[string]string          `json:"missing_capabilities"`
	EffectiveLimits     map[string]any             `json:"effective_limits"`
	Timezone            string                     `json:"timezone"`
	GeoAccuracyKm       *int64                     `json:"geo_accuracy_km"`
	LocationOverride    bool                       `json:"location_override"`
	PlanVersion         string                     `json:"plan_version"`
	PlanVersionReported string                     `json:"plan_version_reported"`
	PlanGeneratedAt     *contract.Time             `json:"plan_generated_at"`
	Groups              []contract.NodeGroupRef    `json:"groups"`
	PolicyTrace         []contract.PolicyTraceItem `json:"policy_trace"`
	Trust               contract.NodeTrust         `json:"trust"`
	Update              contract.NodeUpdate        `json:"update"`
	ActiveIdentities    int                        `json:"active_identities"`
}

func toolNode(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.ID == "" {
		return nil, &argError{msg: "Invalid arguments: id is required."}
	}
	var in nodeDetailIn
	if _, err := inv.read("/nodes/"+url.PathEscape(a.ID), nil, &in); err != nil {
		return nil, err
	}
	out := nodeDetailOut{nodeOut: in.nodeOut, Capabilities: in.Capabilities, MissingCapabilities: in.MissingCapabilities,
		EffectiveLimits: in.EffectiveLimits, Timezone: in.Timezone, GeoAccuracyKm: in.GeoAccuracyKm, LocationOverride: in.LocationOverride,
		PlanVersion: in.PlanVersion, PlanVersionReported: in.PlanVersionReported, PlanGeneratedAt: in.PlanGeneratedAt,
		Groups: in.Groups, PolicyTrace: in.PolicyTrace, Trust: in.Trust, Update: in.Update}
	for _, id := range in.Identities {
		if id.RevokedAt == nil {
			out.ActiveIdentities++
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// list_incidents, get_incident
// ---------------------------------------------------------------------------

type incidentOut struct {
	ID                string         `json:"id"`
	PublicID          string         `json:"public_id"`
	Title             string         `json:"title"`
	Category          string         `json:"category"`
	Status            string         `json:"status"`
	Severity          string         `json:"severity"`
	Impact            string         `json:"impact"`
	Confidence        float64        `json:"confidence"`
	Visibility        string         `json:"visibility"`
	Origin            string         `json:"origin"`
	StartedAt         contract.Time  `json:"started_at"`
	DetectedAt        contract.Time  `json:"detected_at"`
	ConfirmedAt       *contract.Time `json:"confirmed_at"`
	RecoveringSince   *contract.Time `json:"recovering_since"`
	UpdatedAt         contract.Time  `json:"updated_at"`
	ResolvedAt        *contract.Time `json:"resolved_at"`
	AffectedCountries []string       `json:"affected_countries"`
	AffectedASNs      []int64        `json:"affected_asns"`
	AffectedProviders []string       `json:"affected_providers"`
	AffectedTargets   []string       `json:"affected_targets"`
	NodesAffected     int            `json:"nodes_affected"`
	NodesObserving    int            `json:"nodes_observing"`
	ASNsAffected      int            `json:"asns_affected"`
}

var openIncidentStatuses = []string{"suspected", "investigating", "confirmed", "monitoring"}

func toolIncidents(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Open     *bool    `json:"open"`
		Status   []string `json:"status"`
		Severity []string `json:"severity"`
		Q        string   `json:"q"`
		Limit    *int     `json:"limit"`
		Cursor   string   `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	limit, err := limitArg(a.Limit, 25, 100)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	switch {
	case len(a.Status) > 0:
		setList(q, "status", a.Status)
	case a.Open == nil || *a.Open:
		setList(q, "status", openIncidentStatuses)
	}
	setList(q, "severity", a.Severity)
	if a.Q != "" {
		q.Set("q", a.Q)
	}
	if a.Cursor != "" {
		q.Set("cursor", a.Cursor)
	}
	var list []incidentOut
	pg, err := inv.read("/incidents", q, &list)
	if err != nil {
		return nil, err
	}
	out := struct {
		Incidents  []incidentOut `json:"incidents"`
		Total      *int64        `json:"total"`
		NextCursor *string       `json:"next_cursor"`
	}{Incidents: list}
	if out.Incidents == nil {
		out.Incidents = []incidentOut{}
	}
	if pg != nil {
		out.Total, out.NextCursor = pg.Total, pg.NextCursor
	}
	return out, nil
}

type incidentDetailOut struct {
	incidentOut
	Summary  string `json:"summary"`
	Analysis struct {
		Observations   []string `json:"observations"`
		Hypotheses     []string `json:"hypotheses"`
		ConfirmedCause *string  `json:"confirmed_cause"`
		Explanation    []string `json:"explanation"`
	} `json:"analysis"`
	Timeline []struct {
		At        contract.Time `json:"at"`
		Kind      string        `json:"kind"`
		FromValue string        `json:"from_value"`
		ToValue   string        `json:"to_value"`
		Message   string        `json:"message"`
		Public    bool          `json:"public"`
	} `json:"timeline"`
	Evidence []struct {
		At             contract.Time `json:"at"`
		Kind           string        `json:"kind"`
		Classification string        `json:"classification"`
		Summary        string        `json:"summary"`
		Weight         float64       `json:"weight"`
	} `json:"evidence"`
	Entities       []contract.IncidentEntity `json:"entities"`
	ExternalStatus []struct {
		Provider  string        `json:"provider"`
		Title     string        `json:"title"`
		Status    string        `json:"status"`
		UpdatedAt contract.Time `json:"updated_at"`
	} `json:"external_status"`
	ExternalSignals []struct {
		Source     string         `json:"source"`
		SignalType string         `json:"signal_type"`
		ScopeType  string         `json:"scope_type"`
		ScopeName  string         `json:"scope_name"`
		Country    *string        `json:"country"`
		ASN        *int64         `json:"asn"`
		Title      string         `json:"title"`
		Status     string         `json:"status"`
		StartedAt  contract.Time  `json:"started_at"`
		EndedAt    *contract.Time `json:"ended_at"`
	} `json:"external_signals"`
	Anomalies []struct {
		ID                string         `json:"id"`
		Kind              string         `json:"kind"`
		Metric            string         `json:"metric"`
		ScopeType         string         `json:"scope_type"`
		ScopeID           string         `json:"scope_id"`
		ScopeLabel        *string        `json:"scope_label"`
		Observed          *float64       `json:"observed"`
		Baseline          *float64       `json:"baseline"`
		Deviation         *float64       `json:"deviation"`
		Severity          string         `json:"severity"`
		Status            string         `json:"status"`
		NodesAffected     int            `json:"nodes_affected"`
		NodesObserving    int            `json:"nodes_observing"`
		ASNsAffected      int            `json:"asns_affected"`
		CountriesAffected int            `json:"countries_affected"`
		DetectedAt        contract.Time  `json:"detected_at"`
		WindowStart       contract.Time  `json:"window_start"`
		WindowEnd         contract.Time  `json:"window_end"`
		ClosedAt          *contract.Time `json:"closed_at"`
	} `json:"anomalies"`
	ChartsAvailable bool `json:"charts_available"`
}

func toolIncident(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.ID == "" {
		return nil, &argError{msg: "Invalid arguments: id is required."}
	}
	var out incidentDetailOut
	if _, err := inv.read("/incidents/"+url.PathEscape(a.ID), nil, &out); err != nil {
		return nil, err
	}
	// The label of a node entity is the node name, which carries its city.
	for i := range out.Entities {
		if out.Entities[i].Type == "node" {
			out.Entities[i].Label = ""
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// get_scheduler
// ---------------------------------------------------------------------------

type schedulerRunOut struct {
	ID                 string         `json:"id"`
	StartedAt          contract.Time  `json:"started_at"`
	FinishedAt         *contract.Time `json:"finished_at"`
	Trigger            string         `json:"trigger"`
	Status             string         `json:"status"`
	Error              string         `json:"error"`
	NodesConsidered    int            `json:"nodes_considered"`
	TargetsConsidered  int            `json:"targets_considered"`
	AssignmentsTotal   int            `json:"assignments_total"`
	AssignmentsAdded   int            `json:"assignments_added"`
	AssignmentsRemoved int            `json:"assignments_removed"`
	RateLimited        int            `json:"rate_limited"`
}

type schedulerOut struct {
	Enabled             bool               `json:"enabled"`
	EmergencyStop       bool               `json:"emergency_stop"`
	BucketShares        map[string]float64 `json:"bucket_shares"`
	LastRuns            []schedulerRunOut  `json:"last_runs"`
	AssignmentsByBucket map[string]int     `json:"assignments_by_bucket"`
	AssignmentsByType   map[string]int     `json:"assignments_by_type"`
	NodeLoad            []struct {
		NodeID         string  `json:"node_id"`
		Assignments    int     `json:"assignments"`
		RequestsPerMin float64 `json:"requests_per_min"`
		BudgetUsed     float64 `json:"budget_used"`
	} `json:"node_load"`
}

func toolScheduler(inv *invocation, args json.RawMessage) (any, error) {
	if err := noArgs(args); err != nil {
		return nil, err
	}
	var out schedulerOut
	if _, err := inv.read("/scheduler", nil, &out); err != nil {
		return nil, err
	}
	// GET /scheduler leaves out the error text of a run.
	if len(out.LastRuns) > 0 {
		ids := make([]string, len(out.LastRuns))
		for i, r := range out.LastRuns {
			ids[i] = r.ID
		}
		rows, err := inv.s.d.Pool.Query(inv.ctx, `SELECT id::text, error FROM scheduler_runs WHERE id = ANY($1::uuid[]) AND error <> ''`, ids)
		if err != nil {
			return nil, fmt.Errorf("mcp: scheduler run errors: %w", err)
		}
		defer rows.Close()
		errs := map[string]string{}
		for rows.Next() {
			var id, text string
			if err := rows.Scan(&id, &text); err != nil {
				return nil, fmt.Errorf("mcp: scheduler run errors: %w", err)
			}
			errs[id] = text
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("mcp: scheduler run errors: %w", err)
		}
		for i := range out.LastRuns {
			out.LastRuns[i].Error = errs[out.LastRuns[i].ID]
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// get_pipeline
// ---------------------------------------------------------------------------

type pipelineOut struct {
	Freshness    contract.Freshness `json:"freshness"`
	IngestLagSec *int64             `json:"ingest_lag_sec"`
	Rows1h       int64              `json:"rows_1h"`
	Rejected1h   *int64             `json:"rejected_1h"`
	Duplicates1h *int64             `json:"duplicates_1h"`
	QueueDepth   *int64             `json:"queue_depth"`
	Notes        []string           `json:"notes"`
	// RowsPerMinute is decoded from the series and sent as plain numbers
	// from SeriesStart, one per minute.
	RowsPerMinute []contract.Point `json:"rows_per_minute"`
}

type queueOut struct {
	Name         string   `json:"name"`
	Depth        int64    `json:"depth"`
	Consumers    int      `json:"consumers"`
	OldestAgeSec *float64 `json:"oldest_age_sec"`
	RatePerSec   *float64 `json:"rate_per_sec"`
	Redelivered  int64    `json:"redelivered"`
	Detail       string   `json:"detail"`
}

func toolPipeline(inv *invocation, args json.RawMessage) (any, error) {
	if err := noArgs(args); err != nil {
		return nil, err
	}
	type pipelineView struct {
		Freshness     contract.Freshness `json:"freshness"`
		IngestLagSec  *int64             `json:"ingest_lag_sec"`
		Rows1h        int64              `json:"rows_1h"`
		Rejected1h    *int64             `json:"rejected_1h"`
		Duplicates1h  *int64             `json:"duplicates_1h"`
		QueueDepth    *int64             `json:"queue_depth"`
		Notes         []string           `json:"notes"`
		SeriesStart   *contract.Time     `json:"series_start"`
		RowsPerMinute []*float64         `json:"rows_per_minute"`
	}
	out := struct {
		Pipeline      *pipelineView `json:"pipeline"`
		PipelineError string        `json:"pipeline_error,omitempty"`
		Queues        []queueOut    `json:"queues"`
		QueuesError   string        `json:"queues_error,omitempty"`
	}{}
	var p pipelineOut
	_, perr := inv.read("/pipeline", nil, &p)
	if perr == nil {
		v := &pipelineView{Freshness: p.Freshness, IngestLagSec: p.IngestLagSec, Rows1h: p.Rows1h, Rejected1h: p.Rejected1h,
			Duplicates1h: p.Duplicates1h, QueueDepth: p.QueueDepth, Notes: p.Notes, RowsPerMinute: make([]*float64, 0, len(p.RowsPerMinute))}
		if len(p.RowsPerMinute) > 0 {
			v.SeriesStart = &p.RowsPerMinute[0].T
		}
		for _, pt := range p.RowsPerMinute {
			v.RowsPerMinute = append(v.RowsPerMinute, pt.V)
		}
		out.Pipeline = v
	} else if !isAPIError(perr) {
		return nil, perr
	} else {
		out.PipelineError = perr.Error()
	}
	_, qerr := inv.read("/queues", nil, &out.Queues)
	switch {
	case qerr == nil:
	case !isAPIError(qerr):
		return nil, qerr
	default:
		out.QueuesError = qerr.Error()
		out.Queues = nil
	}
	if perr != nil && qerr != nil {
		return nil, perr
	}
	return out, nil
}

func isAPIError(err error) bool {
	var ae *apiError
	return errors.As(err, &ae)
}

// ---------------------------------------------------------------------------
// list_audit
// ---------------------------------------------------------------------------

type auditIn struct {
	ID         string          `json:"id"`
	At         contract.Time   `json:"at"`
	ActorType  string          `json:"actor_type"`
	ActorID    *string         `json:"actor_id"`
	Action     string          `json:"action"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	Details    json.RawMessage `json:"details"`
}

type auditOut struct {
	ID         string        `json:"id"`
	At         contract.Time `json:"at"`
	ActorType  string        `json:"actor_type"`
	ActorID    *string       `json:"actor_id"`
	Action     string        `json:"action"`
	EntityType string        `json:"entity_type"`
	EntityID   string        `json:"entity_id"`
	// DetailKeys names the fields of the details, not their values.
	DetailKeys []string `json:"detail_keys"`
}

func toolAudit(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Action     string `json:"action"`
		EntityType string `json:"entity_type"`
		From       string `json:"from"`
		Limit      *int   `json:"limit"`
		Cursor     string `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	limit, err := limitArg(a.Limit, 25, 100)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	for k, v := range map[string]string{"action": a.Action, "entity_type": a.EntityType, "from": a.From, "cursor": a.Cursor} {
		if v != "" {
			q.Set(k, v)
		}
	}
	var rows []auditIn
	pg, err := inv.read("/audit-logs", q, &rows)
	if err != nil {
		return nil, err
	}
	out := struct {
		Entries    []auditOut `json:"entries"`
		NextCursor *string    `json:"next_cursor"`
	}{Entries: make([]auditOut, 0, len(rows))}
	for _, r := range rows {
		e := auditOut{ID: r.ID, At: r.At, ActorType: r.ActorType, ActorID: r.ActorID, Action: r.Action,
			EntityType: r.EntityType, EntityID: r.EntityID, DetailKeys: []string{}}
		var details map[string]json.RawMessage
		if json.Unmarshal(r.Details, &details) == nil {
			for k := range details {
				e.DetailKeys = append(e.DetailKeys, k)
			}
			sort.Strings(e.DetailKeys)
		}
		out.Entries = append(out.Entries, e)
	}
	if pg != nil {
		out.NextCursor = pg.NextCursor
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// get_settings
// ---------------------------------------------------------------------------

type settingOut struct {
	Key            string          `json:"key"`
	Value          json.RawMessage `json:"value"`
	Default        json.RawMessage `json:"default"`
	Type           string          `json:"type"`
	Description    string          `json:"description"`
	Editable       bool            `json:"editable"`
	ReadOnlyReason string          `json:"read_only_reason"`
	AffectsPlans   bool            `json:"affects_plans"`
	UpdatedAt      *contract.Time  `json:"updated_at"`
}

func toolSettings(inv *invocation, args json.RawMessage) (any, error) {
	if err := noArgs(args); err != nil {
		return nil, err
	}
	out := struct {
		Settings []settingOut `json:"settings"`
	}{}
	if _, err := inv.read("/settings", nil, &out.Settings); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// list_targets
// ---------------------------------------------------------------------------

// targetOut is a target without host, city, coordinates, measurement
// configuration, approval note, source URL and tags.
type targetOut struct {
	ID                string                   `json:"id"`
	Slug              string                   `json:"slug"`
	Name              string                   `json:"name"`
	Category          string                   `json:"category"`
	Provider          *contract.IDName         `json:"provider"`
	ASN               *int64                   `json:"asn"`
	Country           *string                  `json:"country"`
	Scope             string                   `json:"scope"`
	IPVersion         int                      `json:"ip_version"`
	Anycast           bool                     `json:"anycast"`
	IsAnchor          bool                     `json:"is_anchor"`
	Protocols         []string                 `json:"protocols"`
	Ports             []int                    `json:"ports"`
	Priority          int                      `json:"priority"`
	MaxRequestsPerMin int                      `json:"max_requests_per_min"`
	MinNodes          int                      `json:"min_nodes"`
	MaxNodes          int                      `json:"max_nodes"`
	Status            string                   `json:"status"`
	ApprovalBasis     string                   `json:"approval_basis"`
	Enabled           bool                     `json:"enabled"`
	ValidationStatus  string                   `json:"validation_status"`
	ValidationDetail  string                   `json:"validation_detail"`
	LastValidatedAt   *contract.Time           `json:"last_validated_at"`
	CreatedAt         contract.Time            `json:"created_at"`
	UpdatedAt         contract.Time            `json:"updated_at"`
	Live              contract.AdminTargetLive `json:"live"`
}

func toolTargets(inv *invocation, args json.RawMessage) (any, error) {
	var a struct {
		Pending  bool     `json:"pending"`
		Status   []string `json:"status"`
		Category []string `json:"category"`
		Q        string   `json:"q"`
		Limit    *int     `json:"limit"`
		Cursor   string   `json:"cursor"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	limit, err := limitArg(a.Limit, 50, 200)
	if err != nil {
		return nil, err
	}
	if a.Pending && len(a.Status) > 0 {
		return nil, &argError{msg: "Invalid arguments: status cannot be combined with pending."}
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	setList(q, "status", a.Status)
	setList(q, "category", a.Category)
	if a.Q != "" {
		q.Set("q", a.Q)
	}
	if a.Cursor != "" {
		q.Set("cursor", a.Cursor)
	}
	path := "/targets"
	if a.Pending {
		path = "/targets/pending"
	}
	var list []targetOut
	pg, err := inv.read(path, q, &list)
	if err != nil {
		return nil, err
	}
	out := struct {
		Targets    []targetOut `json:"targets"`
		Total      *int64      `json:"total"`
		NextCursor *string     `json:"next_cursor"`
	}{Targets: list}
	if out.Targets == nil {
		out.Targets = []targetOut{}
	}
	if pg != nil {
		out.Total, out.NextCursor = pg.Total, pg.NextCursor
	}
	return out, nil
}
