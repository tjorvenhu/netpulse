/**
 * NetPulse HTTP API contract (public API and admin API).
 *
 * This file is the source of truth for JSON shapes. The Go backend conforms to
 * it, the frontends import it. Rules:
 *  - JSON keys are snake_case. Timestamps are RFC 3339 UTC strings.
 *  - Every success body is an Envelope<T>. Every error body is a Problem
 *    (application/problem+json, RFC 9457).
 *  - null means "not known / not measured". It never means zero. A missing
 *    measurement must never be rendered as a successful one.
 *  - Additive changes only within v1.
 *
 * Endpoint list: docs/api/contract.md
 */

// ---------------------------------------------------------------------------
// Envelope
// ---------------------------------------------------------------------------

export interface Envelope<T> {
  data: T;
  meta: Meta;
  page?: Page;
}

export interface Meta {
  generated_at: string;
  /** How fresh the underlying data is. */
  freshness?: Freshness;
  /** How much of the world the data represents. Shown next to every aggregate. */
  coverage?: CoverageSummary;
  /** External data used for this response, for attribution. */
  sources?: SourceRef[];
  /** True only when the server runs with NETPULSE_DEMO_MODE. The UI must label all data. */
  demo?: boolean;
  /** Set when the response withholds groups that are too small to publish. */
  privacy?: PrivacyNote;
}

/**
 * Groups below `min_group` nodes or `min_group` operators are left out of a breakdown or merged
 * into a coarser one (docs/api/privacy-aggregation.md). `suppressed` counts them for one response.
 */
export interface PrivacyNote {
  min_group: number;
  suppressed: number;
}

export interface Freshness {
  /** Timestamp of the newest measurement included, null if there is none. */
  newest_data_at: string | null;
  /** Seconds between newest_data_at and generated_at. */
  lag_sec: number | null;
  state: "live" | "delayed" | "stale" | "no_data";
}

export interface CoverageSummary {
  nodes_reporting: number;
  asns: number;
  countries: number;
  /** enough | limited | insufficient. Aggregates with "insufficient" must be shown as such. */
  level: "enough" | "limited" | "insufficient";
}

export interface SourceRef {
  id: string;
  name: string;
  license: string;
  url: string;
}

export interface Page {
  next_cursor: string | null;
  /** Total matching rows when cheap to compute, otherwise null. */
  total: number | null;
  limit: number;
}

export interface Problem {
  type: string;
  title: string;
  status: number;
  detail?: string;
  /** Stable machine code, e.g. "not_found", "validation", "rate_limited", "unauthenticated", "forbidden", "mfa_required". */
  code: string;
  /** `code` is set where clients translate the message, e.g. "reserved_name", "name_not_allowed". */
  errors?: { field: string; message: string; code?: string }[];
  retry_after_sec?: number;
}

// ---------------------------------------------------------------------------
// Shared vocabulary
// ---------------------------------------------------------------------------

export type MeasurementType = "ping" | "dns" | "http" | "tcp" | "tls" | "traceroute" | "ntp" | "quic" | "throughput";
export type NetworkType = "DC" | "RES" | "MOB" | "ENT" | "EDU" | "UNK";
export type NodeStatus =
  | "pending" | "online" | "degraded" | "offline" | "maintenance"
  | "updating" | "quarantined" | "revoked" | "retired";
export type NodeHealth = "ok" | "measurements_failing" | "overloaded" | "stale_config" | "suspicious" | "unknown";
export type TrustLevel = "pending" | "trusted" | "reduced" | "quarantined" | "revoked";
export type Ownership = "platform" | "community" | "enterprise";

/** Observed state of anything we measure. "unknown" and "insufficient_data" are first-class. */
export type ObservedState = "operational" | "degraded" | "outage" | "unknown" | "insufficient_data";

export type IncidentStatus = "suspected" | "investigating" | "confirmed" | "monitoring" | "resolved" | "false_positive";
export type Severity = "informational" | "minor" | "moderate" | "major" | "critical";
export type IncidentCategory =
  | "global_internet_outage" | "regional_internet_outage" | "isp_outage" | "cloud_region_outage"
  | "datacenter_connectivity" | "dns_resolver_outage" | "authoritative_dns_issue" | "cdn_degradation"
  | "routing_anomaly" | "ipv6_connectivity" | "ipv4_connectivity" | "tls_infrastructure" | "service_outage"
  | "elevated_latency" | "packet_loss" | "potential_bgp_hijack" | "measurement_infrastructure";

export type TargetCategory =
  | "dns_resolver" | "dns_root" | "dns_tld" | "dns_authoritative" | "cloud" | "cdn" | "ixp" | "isp"
  | "service" | "anchor" | "ntp" | "reference" | "test" | "throughput";
export type TargetStatus = "pending_review" | "approved" | "rejected" | "disabled" | "opted_out";
export type SchedulerBucket = "regional" | "global_reference" | "supra_regional" | "diagnostic" | "node_to_node";

/** One point of a time series. v is null where there is no data. */
export interface Point {
  t: string;
  v: number | null;
}

export interface Series {
  key: string;
  label: string;
  unit: "ms" | "percent" | "count" | "per_sec" | "per_minute" | "bytes" | "megabytes" | "ratio";
  points: Point[];
}

export type Resolution = "1m" | "5m" | "1h" | "1d";
export type Range = "1h" | "6h" | "24h" | "7d" | "30d" | "90d";

// ---------------------------------------------------------------------------
// Public: site metadata (GET /api/v1/meta)
// ---------------------------------------------------------------------------

export interface SiteMeta {
  brand: { name: string; tagline: string; };
  urls: { public: string; admin: string; api: string; agent: string; repository: string; docs: string };
  agent: {
    latest_version: string | null;
    image: string;                 // e.g. ghcr.io/org/netpulse-agent
    install_script_url: string;
    /** Windows install script (PowerShell). Empty without an agent URL. */
    install_ps1_url: string;
    channels: string[];
  };
  features: {
    public_registration: boolean;
    accounts: boolean;
    demo_mode: boolean;
  };
  /** Attributions that must be shown in the footer. */
  attributions: SourceRef[];
}

// ---------------------------------------------------------------------------
// Generated texts in the reader's language
// ---------------------------------------------------------------------------

/**
 * A parameter of a LocalizedText: a number, a value that is not a word (a name, a prefix, a code,
 * a UTC time in RFC 3339), a flag, a nested text, or a list of nested texts that is joined with a
 * comma.
 */
export type LocalizedTextParam = string | number | boolean | LocalizedText | LocalizedText[];

/**
 * A sentence the server generates, as a stable key with structured params. It stands next to the
 * English field it phrases (for example `title_text` next to `title`). A client renders it from
 * its dictionary (@netpulse/i18n, namespace "texts") and shows the English field when the text is
 * absent or null, or when it does not know the key or a nested key.
 */
export interface LocalizedText {
  key: string;
  params: Record<string, LocalizedTextParam>;
}

// ---------------------------------------------------------------------------
// Public: overview (GET /api/v1/overview)
// ---------------------------------------------------------------------------

export type ObservedBasisCode =
  | 'platform_not_operational'
  | 'no_measurements'
  | 'insufficient_coverage'
  | 'no_incidents'
  | 'open_incidents';

export interface Overview {
  /**
   * State of the platform itself. When this is not "operational" the UI shows
   * a platform notice instead of drawing conclusions about the Internet.
   */
  platform: { state: ObservedState; message: string | null };
  /** State of the observed Internet, derived from open incidents and coverage. Not a score. */
  observed: {
    state: ObservedState;
    /** Plain statement of what the state is based on, in English. */
    basis: string;
    active_incidents: number;
    highest_severity: Severity | null;
    /** Which statement `basis` is. With `reporting` a client phrases it in its own language. */
    basis_code: ObservedBasisCode;
    /** How much reported in the window behind the state. */
    reporting: { nodes: number; networks: number; countries: number; window_min: number };
  };
  stats: {
    nodes_online: number;
    nodes_total: number;
    countries_covered: number;
    networks_observed: number;      // distinct ASNs with at least one online node
    targets_monitored: number;
    measurements_per_sec: number | null;   // mean over the last 5 minutes
    measurements_today: number | null;     // since 00:00 UTC
    /** Share of successful measurements over the last hour, 0..1. null without data. */
    observed_availability: number | null;
    ipv6_node_share: number | null;        // share of online nodes with working IPv6
    /** 24 h change of the above where meaningful, as a ratio (0.023 = +2.3 %). */
    change_24h: { nodes_online: number | null; measurements_per_sec: number | null };
  };
  incidents: IncidentSummary[];      // open incidents, most severe first, max 10
  routing_events: RoutingEventSummary[]; // most recent notable events, max 10
}

/** GET /api/v1/timeseries/availability?range=24h and friends. */
export interface TimeseriesResponse {
  range: Range;
  resolution: Resolution;
  series: Series[];
  /** Incidents overlapping the range, for chart annotations. */
  annotations: { incident_id: string; public_id: string; title: string; title_text?: LocalizedText | null; severity: Severity; from: string; to: string | null }[];
}

// ---------------------------------------------------------------------------
// Public: globe (GET /api/v1/globe?layers=nodes,incidents,...)
// ---------------------------------------------------------------------------

/**
 * Nodes are never exposed individually. Community nodes are aggregated into
 * grid cells of at least 1 degree, and a cell is only published with its real
 * position if that does not single out a node (see docs/privacy.md). Platform
 * anchors in public data centers are shown at city precision.
 */
export interface GlobeData {
  cells: ProbeCell[];
  anchors: GlobePoint[];
  incidents: GlobeIncident[];
  /**
   * Measured relationships only (node cell to target location). Never invented. `from` sits
   * exactly on a published marker of the measuring country (its anchor or probe cell with the
   * most online nodes), the country centre only when the country has no marker.
   */
  links: GlobeLink[];
  facilities: GlobePoint[];        // data centers, IXPs (registry entities)
  countries: CountryState[];
  bgp: GlobeBgpEvent[];
}

export interface ProbeCell {
  id: string;                      // stable cell id
  lat: number;                     // cell center
  lon: number;
  country: string | null;
  nodes: number;
  online: number;
  ipv6: number;
  network_types: Partial<Record<NetworkType, number>>;
  /** Seconds since the newest result from this cell, null if none. Used for the "data arrived" pulse. */
  last_result_age_sec: number | null;
  median_latency_ms: number | null;
  loss_pct: number | null;
}

export interface GlobePoint {
  id: string;
  kind: "anchor" | "datacenter" | "ixp" | "cloud_region" | "dns_site" | "target";
  name: string;
  lat: number;
  lon: number;
  country: string | null;
  state: ObservedState;
  href: string | null;             // path of the detail page
}

export interface GlobeIncident {
  id: string;
  public_id: string;
  title: string;
  /** `title` as a key with params. Absent or null: show `title`. */
  title_text?: LocalizedText | null;
  severity: Severity;
  status: IncidentStatus;
  countries: string[];
  /** Representative position for a marker. */
  lat: number | null;
  lon: number | null;
  radius_km: number | null;
}

export interface GlobeLink {
  from: { lat: number; lon: number; label: string };
  to: { lat: number; lon: number; label: string };
  /** measurement: real probe-to-target relation. as_path_estimate: geographically simplified, must be labeled as estimate. */
  kind: "measurement" | "as_path_estimate";
  median_latency_ms: number | null;
  loss_pct: number | null;
  state: ObservedState;
  samples: number;
}

export interface CountryState {
  code: string;                    // ISO 3166-1 alpha-2
  state: ObservedState;
  nodes_online: number;
  asns: number;
  median_latency_ms: number | null;
  loss_pct: number | null;
  ipv6_node_share: number | null;
  incidents: number;
  /** True when the country is too small to describe: counts are 0 and mean withheld. */
  suppressed?: boolean;
}

export interface GlobeBgpEvent {
  at: string;
  kind: string;
  prefix: string;
  origin_asn: number;
  lat: number | null;              // estimated from the origin AS registration country
  lon: number | null;
  estimated: true;
}

// ---------------------------------------------------------------------------
// Public: incidents
// ---------------------------------------------------------------------------

export interface IncidentSummary {
  id: string;
  public_id: string;               // NP-2026-000123
  title: string;
  category: IncidentCategory;
  status: IncidentStatus;
  severity: Severity;
  impact: "degraded" | "outage" | "unknown";
  confidence: number;              // 0..1
  started_at: string;
  updated_at: string;
  resolved_at: string | null;
  affected_countries: string[];
  affected_asns: number[];
  affected_providers: string[];
  nodes_affected: number;
  nodes_observing: number;
  asns_affected: number;
  /** `title` as a key with params. Absent or null: show `title`. */
  title_text?: LocalizedText | null;
}

export interface IncidentDetail extends IncidentSummary {
  summary: string;
  /** `summary` as a key with params. Absent or null: show `summary`. */
  summary_text?: LocalizedText | null;
  detected_at: string;
  confirmed_at: string | null;
  analysis: {
    /** What was measured. */
    observations: string[];
    /** What might explain it. Always labeled as hypothesis in the UI. */
    hypotheses: string[];
    /** Only set when confirmed by an operator or an official source. */
    confirmed_cause: string | null;
    /** Why the engine opened the incident, rule by rule. */
    explanation: string[];
    /**
     * `observations` and `hypotheses` as keys with params, entry by entry: the same length, null
     * where an entry has none. Absent: show the English lists. `explanation` has no key form.
     */
    observations_text?: (LocalizedText | null)[];
    hypotheses_text?: (LocalizedText | null)[];
  };
  timeline: IncidentEvent[];
  evidence: IncidentEvidence[];
  entities: { type: "country" | "region" | "asn" | "provider" | "target" | "entity" | "prefix"; id: string; label: string; role: "affected" | "suspected_origin" | "related" }[];
  charts: Series[];
  external_status: { provider: string; title: string; status: string; url: string; updated_at: string }[];
  /**
   * Outage signals of external observatories (IODA, Cloudflare Radar) linked as supporting
   * evidence. Show each one only together with `attribution` and `license`. Absent on servers
   * before the field existed: treat as empty.
   */
  external_signals?: IncidentExternalSignal[];
}

/** An outage signal of an external observatory for a network or a country. Never an incident on its own. */
export interface IncidentExternalSignal {
  /** Name of the source. */
  source: string;
  source_id: string;
  signal_type: "outage" | "traffic_anomaly" | (string & {});
  /** Scope at the source: country, region, asn, asn_region. */
  scope_type: string;
  scope_name: string;
  country: string | null;
  asn: number | null;
  title: string;
  status: string;
  started_at: string;
  /** null while the source reports it as ongoing. */
  ended_at: string | null;
  url: string;
  license: string;
  license_url: string;
  /** Required by the terms of the source wherever the signal is shown. */
  attribution: string;
}

export interface IncidentEvent {
  id: string;
  at: string;
  kind: string;
  from_value: string;
  to_value: string;
  message: string;
}

export interface IncidentEvidence {
  id: string;
  at: string;
  kind: string;
  classification: "observation" | "hypothesis" | "confirmed";
  summary: string;
  data: Record<string, unknown>;
}

export interface RoutingEventSummary {
  at: string;
  kind: "origin_change" | "mass_withdrawal" | "leak_suspected" | "rpki_invalid" | "visibility_loss" | "new_prefix" | "instability" | "path_change";
  prefix: string | null;
  origin_asn: number | null;
  origin_name: string | null;
  previous_origin_asn: number | null;
  summary: string;
  /** `summary` as a key with params. Absent or null: show `summary`. */
  summary_text?: LocalizedText | null;
  severity: Severity;
  /** Routing anomalies are suspicions until confirmed. */
  suspected: boolean;
  rpki: "valid" | "invalid" | "not_found" | "unknown";
  country: string | null;
  peers_seen: number;
}

// ---------------------------------------------------------------------------
// Public: DNS, countries, networks, cloud, targets
// ---------------------------------------------------------------------------

export interface TargetStats {
  target_id: string;
  slug: string;
  name: string;
  category: TargetCategory;
  provider: string | null;
  host_display: string;            // e.g. "1.1.1.1"
  state: ObservedState;
  median_latency_ms: number | null;
  p95_latency_ms: number | null;
  success_rate: number | null;     // 0..1
  success_rate_change_24h: number | null; // percentage points
  loss_pct: number | null;
  nodes_reporting: number;
  asns_reporting: number;
  measurements: number;
  protocols: MeasurementType[];
  ip_versions: (4 | 6)[];
}

export interface TargetDetail extends TargetStats {
  description: string;
  operator: string | null;
  asn: number | null;
  anycast: boolean;
  country: string | null;
  source: SourceRef | null;
  approval_basis: string;
  by_region: { continent: string; country: string | null; median_latency_ms: number | null; success_rate: number | null; nodes: number }[];
  by_ip_version: { ip_version: 4 | 6; median_latency_ms: number | null; success_rate: number | null; nodes: number }[];
  by_protocol: { key: string; median_latency_ms: number | null; success_rate: number | null; measurements: number }[];
  errors: { error_class: string; count: number }[];
  incidents: IncidentSummary[];
}

export interface CountrySummary extends CountryState {
  name: string;
  continent: string;
  networks: number;
  coverage_level: "enough" | "limited" | "insufficient";
}

export interface CountryDetail extends CountrySummary {
  regions: { code: string; name: string; nodes_online: number }[];
  providers: { asn: number; name: string; nodes_online: number; network_type: NetworkType; median_latency_ms: number | null; loss_pct: number | null }[];
  dns: TargetStats[];
  incidents_open: IncidentSummary[];
  incidents_recent: IncidentSummary[];
}

export interface NetworkSummary {
  asn: number;
  name: string;
  org_name: string;
  country: string | null;
  network_type: NetworkType;
  nodes_online: number;
  state: ObservedState;
  median_latency_ms: number | null;
  loss_pct: number | null;
  prefixes_v4: number | null;
  prefixes_v6: number | null;
  /** True when the network is too small to describe: nodes_online is 0 and means withheld. */
  suppressed?: boolean;
}

export interface NetworkDetail extends NetworkSummary {
  website: string;
  rir: string;
  peeringdb_url: string | null;
  by_ip_version: { ip_version: 4 | 6; median_latency_ms: number | null; success_rate: number | null; nodes: number }[];
  routing_events: RoutingEventSummary[];
  incidents: IncidentSummary[];
  related_entities: { kind: string; name: string; href: string | null }[];
}

export interface CoverageReport {
  /** 0..100. Formula and limits: docs/coverage-score.md. */
  score: number;
  components: { key: string; label: string; value: number; weight: number; explanation: string }[];
  totals: { nodes_online: number; countries: number; asns: number; ipv6_nodes: number; residential_nodes: number; mobile_nodes: number };
  gaps: {
    countries_without_nodes: string[];
    underrepresented_countries: { code: string; nodes: number; wanted: number }[];
    overrepresented_asns: { asn: number; name: string; share: number }[];
    missing_network_types: { country: string; network_type: NetworkType }[];
    targets_under_observed: { target_id: string; name: string; nodes: number; wanted: number }[];
  };
}

// ---------------------------------------------------------------------------
// Accounts (public site and admin)
// ---------------------------------------------------------------------------

export type Role = "contributor" | "analyst" | "operator" | "administrator" | "super_administrator";

export interface SessionInfo {
  user: { id: string; email: string; display_name: string; role: Role; locale: string; mfa_enabled: boolean };
  /** False until the second factor was presented in this session. */
  mfa_verified: boolean;
  permissions: string[];           // e.g. "nodes.read", "nodes.write", "targets.review"
  expires_at: string;
  /** True while the account must set a new password before anything else (e.g. the first administrator). */
  password_change_required?: boolean;
  /** Operations center only: the role needs a second factor and the account has none yet. */
  mfa_setup_required?: boolean;
}

/** Tools a website account can save views of. */
export type UserSavedViewScope = "explore";

/**
 * Query parameters of a saved view: for "explore" the parameters of GET /measurements and
 * GET /timeseries plus `view` (the tab). Values are strings or lists of strings.
 */
export type UserSavedViewQuery = Record<string, string | string[]>;

/**
 * A saved view of a website account (GET/POST/PATCH/DELETE /api/v1/me/saved-views). Own views
 * only, never shared. At most 50 per account, the query at most 8 KiB.
 */
export interface UserSavedView {
  id: string;
  scope: UserSavedViewScope;
  /** 1 to 80 characters, unique per account and scope without regard to case. */
  name: string;
  query: UserSavedViewQuery;
  created_at: string;
  updated_at: string;
}

export interface UserSavedViewCreate {
  scope: UserSavedViewScope;
  name: string;
  query: UserSavedViewQuery;
}

/** Absent fields keep their value. */
export interface UserSavedViewPatch {
  name?: string;
  query?: UserSavedViewQuery;
}

// ---------------------------------------------------------------------------
// Admin: nodes
// ---------------------------------------------------------------------------

export interface AdminNode {
  id: string;
  name: string;
  display_name: string;
  public_id: string;
  status: NodeStatus;
  status_reason: string;
  health: NodeHealth;
  ownership: Ownership;
  owner: { id: string; label: string } | null;
  role: "probe" | "anchor";
  trust_level: TrustLevel;
  trust_score: number;
  tags: string[];
  country: string | null;
  continent: string | null;
  region_code: string;
  region_name: string;
  city: string;
  latitude: number | null;
  longitude: number | null;
  geo_confidence: number;
  geo_source: string;
  network_type: NetworkType;
  asn: number | null;
  as_name: string;
  isp: string;
  ipv4: string | null;
  ipv6: string | null;
  has_ipv4: boolean;
  has_ipv6: boolean;
  agent_version: string;
  agent_os: string;
  agent_os_family: string;
  agent_arch: string;
  agent_runtime: string;
  agent_channel: string;
  profile: string;
  paused: boolean;
  plan_in_sync: boolean;
  registered_at: string;
  last_heartbeat_at: string | null;
  last_result_at: string | null;
  online_since: string | null;
  /** Derived from the last heartbeat and the last hour of results. */
  live: {
    uptime_sec: number | null;
    measurements_per_min: number | null;
    error_rate: number | null;       // 0..1 over the last hour
    cpu_percent: number | null;
    memory_rss_mb: number | null;
    traffic_bytes_day: number | null;
    queue_results: number | null;
    clock_offset_ms: number | null;
    assignments: number;
  };
}

export interface AdminNodeDetail extends AdminNode {
  capabilities: Record<string, unknown>;   // protocol.Capabilities
  local_limits: Record<string, unknown>;   // protocol.LocalLimits
  effective_limits: Record<string, unknown>;
  missing_capabilities: Record<string, string>;
  prefix_v4: string | null;
  prefix_v6: string | null;
  timezone: string;
  geo_accuracy_km: number | null;
  location_override: boolean;
  plan_version: string;
  plan_version_reported: string;
  plan_generated_at: string | null;
  identities: { id: string; fingerprint: string; created_at: string; last_used_at: string | null; revoked_at: string | null }[];
  name_history: { name: string; valid_from: string; valid_to: string | null; reason: string }[];
  groups: { id: string; name: string; source: "static" | "rule" }[];
  /** Which policy set which effective setting, for "why does this node have this configuration". */
  policy_trace: { setting: string; value: unknown; policy_id: string | null; policy_name: string; priority: number }[];
  trust: { score: number; level: TrustLevel; computed_at: string | null; components: Record<string, number> };
  update: { installed: string; available: string | null; channel: string; auto_update: boolean };
}

export interface NodeEvent {
  id: string;
  at: string;
  kind: string;
  severity: "info" | "warning" | "critical";
  message: string;
  details: Record<string, unknown>;
  actor: string | null;
}

export interface NodeAssignment {
  id: string;
  target: { id: string; name: string; host: string; category: TargetCategory };
  plan: { id: string; name: string };
  measurement_type: MeasurementType;
  ip_version: 0 | 4 | 6;
  interval_sec: number;
  bucket: SchedulerBucket;
  priority: number;
  distance_km: number | null;
  score: number;
  reasons: { code: string; text: string; weight: number }[];
  last_result: { at: string; success: boolean; latency_ms: number | null; error_class: string } | null;
  success_rate_1h: number | null;
}

export interface MeasurementRow {
  result_id: string;
  started_at: string;
  received_at: string;
  node: { id: string; name: string };
  target: { id: string; name: string };
  type: MeasurementType;
  ip_version: number;
  success: boolean;
  error_class: string;
  latency_ms: number | null;
  loss_pct: number | null;
  detail: Record<string, unknown>;
}

export type NodeAction =
  | { action: "rename"; display_name: string }
  | { action: "set_tags"; tags: string[] }
  | { action: "pause"; reason: string }
  | { action: "resume" }
  | { action: "maintenance"; enabled: boolean }
  | { action: "quarantine"; reason: string }
  | { action: "release_quarantine" }
  | { action: "approve" }
  | { action: "revoke"; reason: string }
  | { action: "retire" }
  | { action: "refresh_plan" }
  | { action: "set_location"; country: string; city: string; latitude: number; longitude: number }
  /** A place of GET /geo/cities: the server takes country, city, region and coordinates from it. */
  | { action: "set_location"; city_id: number }
  | { action: "set_role"; role: "probe" | "anchor" }
  /** platform clears the community owner. Enterprise nodes cannot be moved with this action. */
  | { action: "set_ownership"; ownership: "platform" | "community" }
  | { action: "diagnostic"; measurement_type: MeasurementType; target_id: string };

/** One place of the gazetteer (GeoNames, CC BY 4.0), GET /api/admin/v1/geo/cities. */
export interface GeoCity {
  /** GeoNames id, the city_id of set_location. */
  id: number;
  name: string;
  /** First-level subdivision (state, province), "" where GeoNames has none. */
  admin1: string;
  country: string;
  latitude: number;
  longitude: number;
  /** null where GeoNames has no number. */
  population: number | null;
}

// ---------------------------------------------------------------------------
// Admin: overview and system health
// ---------------------------------------------------------------------------

export interface AdminOverview {
  nodes: Record<NodeStatus, number> & { total: number; platform: number; community: number; anchors: number };
  agent_versions: { version: string; nodes: number }[];
  measurements: { per_sec: number | null; today: number | null; failed_share_1h: number | null };
  scheduler: { last_run_at: string | null; last_run_status: string; assignments_active: number; jobs_queued: number; backlog: number };
  /** rejected_1h and duplicates_1h are null: no table records them. */
  pipeline: { queue_depth: number | null; ingest_lag_sec: number | null; rejected_1h: number | null; duplicates_1h: number | null };
  storage: { postgres_bytes: number | null; clickhouse_bytes: number | null; clickhouse_rows: number | null; compression_ratio: number | null };
  incidents: { open: number; by_severity: Partial<Record<Severity, number>> };
  feeds: { id: string; name: string; health: string; last_success_at: string | null }[];
  traffic: { estimated_bytes_day: number | null };
  coverage: { score: number | null; countries: number; asns: number };
  /** Ordered by priority. The first question an operator has: is it the Internet or is it us? */
  alerts: AdminAlert[];
}

export type AdminAlertCode =
  | "nodes_quarantined" | "nodes_pending" | "nodes_offline"
  | "scheduler_failed" | "scheduler_stale" | "emergency_stop" | "targets_pending_review"
  | "incident" | "feed_failing" | "feed_degraded" | "clickhouse_down"
  | "results_missing" | "results_late" | "component_down" | "component_degraded" | "instance_silent"
  /** params: version (available), installed. Only with the host updater (GET /system/update). */
  | "update_available"
  /** params: version, reason. The last server update failed in the past 24 hours. */
  | "update_failed";

/** title and detail are English. code and params let a client build the sentence in its own language. */
export interface AdminAlert {
  level: "info" | "warning" | "critical";
  scope: "platform" | "internet";
  code: AdminAlertCode;
  params: Record<string, string | number>;
  title: string;
  detail: string;
  href: string | null;
}

export interface SystemHealth {
  state: ObservedState;
  components: {
    id: string;                    // api, scheduler, ingest, intelligence, routing, discovery, postgres, clickhouse, nats
    name: string;
    state: ObservedState;
    detail: string;
    metrics: Record<string, number | string | null>;
    checked_at: string;
  }[];
  version: string;
  commit: string;
  started_at: string;
  /** The server processes that write health reports, and those announced as silent. Empty when the server cannot list them. */
  instances: ServerInstance[];
}

/**
 * One server process. reporting: its last report is fresh. late: stale, not yet announced.
 * silent: announced as a platform problem (platform.problem) since silent_since; it ends when the
 * process reports again or an operator retires it (POST /system/instances/{instance}/retire).
 */
export type ServerInstanceState = "reporting" | "late" | "silent";

export interface ServerInstance {
  instance: string;              // host name and process id
  self: boolean;                 // the process that answered
  state: ServerInstanceState;
  components: string[];
  last_report_at: string | null; // null when its reports were deleted after a day
  silent_since: string | null;
}

// ---------------------------------------------------------------------------
// Admin: server update through the host updater (docs/operations/deployment.md, "Updates")
// ---------------------------------------------------------------------------

/**
 * Steps of one server update. requested: the server wrote the request file and the host updater
 * has not picked it up yet. The host updater writes every other step. done and failed are final.
 */
export type ServerUpdateState =
  | "requested" | "queued" | "verifying" | "backup" | "pulling" | "restarting" | "health_check"
  | "done" | "failed";

/**
 * Stable reason of a failed update: invalid_request, not_published, prerelease, downgrade,
 * installed_unknown, no_key, signature, network, fetch, commit_mismatch, backup, configure, pull,
 * health, interrupted, busy. Other values may appear; show them as they are.
 */
export type ServerUpdateReason = string;

export interface ServerUpdateJob {
  /** ID of the request (UUIDv7). */
  id: string;
  /** Requested version, without a leading v. */
  version: string;
  /** Version the host ran before, null when unknown. */
  from_version: string | null;
  state: ServerUpdateState;
  /** null unless failed. */
  reason: ServerUpdateReason | null;
  /** Short English sentence of the host updater. */
  message: string;
  /** The update failed and the previous images run again. */
  rolled_back: boolean;
  /** Name of the backup taken before the update, null when none was taken. */
  backup: string | null;
  requested_at: string | null;
  started_at: string | null;
  updated_at: string;
  finished_at: string | null;
  /** Last lines of the log when the update failed, secrets removed. Empty otherwise. */
  log_tail: string[];
}

/** The newest published release of the repository, as the host updater last saw it. */
export interface ServerUpdateRelease {
  /** Without a leading v. */
  version: string;
  published_at: string | null;
  /** Page of the release on GitHub. */
  html_url: string;
  /** Release notes as written (Markdown source), plain text. Cut at 8000 characters. */
  notes: string;
  notes_truncated: boolean;
  /** The signature of release-manifest.json was checked with the release key of this installation. */
  verified: boolean;
}

export type ServerUpdateBlock =
  /** NETPULSE_UPDATER_DIR is not set or not mounted. */
  | "disabled"
  /** No heartbeat of the host updater in the last 13 hours. */
  | "not_installed"
  /** An update is requested or running. */
  | "running"
  /** No release is known that is newer than the running version. */
  | "no_release"
  /** The running server is a development build without a version. */
  | "not_a_release";

/** GET /api/admin/v1/system/update */
export interface ServerUpdateStatus {
  /** false: the host directory is not mounted into the server container. */
  enabled: boolean;
  /** The host updater has written a heartbeat in the last 13 hours. */
  updater_installed: boolean;
  updater_heartbeat_at: string | null;
  /** Version of the running server, without a leading v ("dev" for a build without version). */
  installed_version: string;
  /** Version of the server image in the .env file of the host, null when unknown. */
  host_version: string | null;
  available: ServerUpdateRelease | null;
  /** available.version is newer than installed_version. */
  update_available: boolean;
  /** When the host updater last asked GitHub, and what went wrong then. */
  checked_at: string | null;
  check_error: string | null;
  /** The requested, running or last update. */
  job: ServerUpdateJob | null;
  /** Earlier updates, newest first, at most 10. */
  history: ServerUpdateJob[];
  can_request: boolean;
  blocked_reason: ServerUpdateBlock | null;
}

/** Body of POST /api/admin/v1/system/update: available.version, or installed_version to repair. */
export interface ServerUpdateRequest {
  version: string;
}

// ---------------------------------------------------------------------------
// Admin: targets and registry
// ---------------------------------------------------------------------------

export interface AdminTarget {
  id: string;
  slug: string;
  name: string;
  category: TargetCategory;
  host: string;
  ip_version: 0 | 4 | 6;
  provider: { id: string; name: string } | null;
  entity: { id: string; name: string; kind: string } | null;
  asn: number | null;
  country: string | null;
  city: string;
  latitude: number | null;
  longitude: number | null;
  scope: "global" | "continental" | "regional" | "local";
  anycast: boolean;
  is_anchor: boolean;
  protocols: MeasurementType[];
  ports: number[];
  measurement_config: Record<string, { params?: Record<string, unknown>; interval_sec?: number }>;
  priority: number;
  max_requests_per_min: number;
  max_nodes: number;
  min_nodes: number;
  status: TargetStatus;
  approval_basis: string;
  approval_note: string;
  source: { id: string; name: string; url: string; license: string } | null;
  source_url: string;
  enabled: boolean;
  last_validated_at: string | null;
  validation_status: "ok" | "failing" | "unknown";
  validation_detail: string;
  tags: string[];
  created_at: string;
  updated_at: string;
  live: { nodes_assigned: number; requests_per_min: number; success_rate_1h: number | null; median_latency_ms: number | null };
}

export interface MeasurementPlan {
  id: string;
  name: string;
  description: string;
  status: "draft" | "active" | "paused" | "archived";
  measurement_type: MeasurementType;
  params: Record<string, unknown>;
  interval_sec: number;
  timeout_ms: number;
  priority: number;
  bucket: SchedulerBucket;
  target_selector: { categories?: TargetCategory[]; target_ids?: string[]; tags?: string[]; countries?: string[] };
  node_selector: { group_ids?: string[]; countries?: string[]; network_types?: NetworkType[]; min_trust?: TrustLevel; require_ipv6?: boolean };
  nodes_per_target: number;
  min_distinct_asns: number;
  max_distance_km: number | null;
  ip_versions: (4 | 6)[];
  built_in: boolean;
  created_at: string;
  updated_at: string;
  live: { targets: number; nodes: number; assignments: number; requests_per_min: number };
}

/** POST /api/admin/v1/plans/simulate: what a plan would cause before it is activated. */
export interface PlanSimulation {
  targets: number;
  nodes: number;
  assignments: number;
  requests_per_min: number;
  estimated_bytes_day: number;
  per_target_max_requests_per_min: number;
  targets_over_budget: { target_id: string; name: string; requested_per_min: number; budget_per_min: number }[];
  nodes_over_budget: { node_id: string; name: string; reason: string }[];
  sample: NodeAssignment[];
  warnings: string[];
}

export interface SchedulerStatus {
  enabled: boolean;
  emergency_stop: boolean;
  bucket_shares: Record<SchedulerBucket, number>;
  last_runs: {
    id: string; started_at: string; finished_at: string | null; trigger: string; status: string;
    nodes_considered: number; targets_considered: number; assignments_total: number;
    assignments_added: number; assignments_removed: number; rate_limited: number;
  }[];
  assignments_by_bucket: Record<SchedulerBucket, number>;
  assignments_by_type: Partial<Record<MeasurementType, number>>;
  node_load: { node_id: string; name: string; assignments: number; requests_per_min: number; budget_used: number }[];
}

// ---------------------------------------------------------------------------
// Admin: operator access tokens (MCP endpoint, docs/api/mcp.md)
// ---------------------------------------------------------------------------

/**
 * What an operator access token may do through the MCP endpoint. `read`: only the reading
 * tools. `write`: also the few tools that change something (enable or sync a source, review
 * targets, approve nodes, change an editable setting), each only where the role of the owner
 * holds the permission.
 */
export type OperatorTokenScope = "read" | "write";

/**
 * An operator access token of the signed-in account (GET /api/admin/v1/operator-tokens).
 * The token is accepted only by POST /api/admin/v1/mcp. The secret is not part of this shape;
 * the full token is `npo_<prefix>_<secret>`.
 */
export interface OperatorToken {
  id: string;
  /** 1 to 80 characters. */
  name: string;
  /** The public part of the token, shown as npo_<prefix>_. */
  prefix: string;
  created_at: string;
  last_used_at: string | null;
  /** Every token expires, 1 to 90 days after it was created. */
  expires_at: string;
  revoked_at: string | null;
  /** Tokens created before scopes existed are `read`. */
  scope: OperatorTokenScope;
}

/** Answer of POST /api/admin/v1/operator-tokens. `token` is shown this one time only. */
export interface CreatedOperatorToken extends OperatorToken {
  token: string;
}

/** Body of POST /api/admin/v1/operator-tokens. */
export interface OperatorTokenCreate {
  name: string;
  /** 1 to 90, default 30. */
  expires_in_days?: number;
  /**
   * Default `read`. `write` needs a role that holds at least one of the permissions of the
   * changing tools, and a second factor on the account.
   */
  scope?: OperatorTokenScope;
}

// ---------------------------------------------------------------------------
// Live stream (GET /api/v1/stream, text/event-stream)
// ---------------------------------------------------------------------------

export type StreamEvent =
  | { event: "stats"; data: Overview["stats"] }
  | { event: "cell_activity"; data: { cell_id: string; results: number }[] }
  | { event: "incident"; data: IncidentSummary }
  | { event: "routing"; data: RoutingEventSummary }
  | { event: "heartbeat"; data: { at: string } };

/** Admin stream (GET /api/admin/v1/stream) adds node and pipeline events. */
export type AdminStreamEvent =
  | StreamEvent
  | { event: "node"; data: Pick<AdminNode, "id" | "name" | "status" | "health" | "last_heartbeat_at"> }
  | { event: "measurement"; data: MeasurementRow };
