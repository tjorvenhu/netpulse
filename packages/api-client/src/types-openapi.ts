/**
 * Every schema of backend/api/openapi.yaml and the operations of both APIs,
 * as the server sends them today, including the shapes types.ts writes by hand.
 * For type tests only (contract.test-d.ts): the client keeps using types.ts.
 *
 * Generated from the Go types of the handlers. Do not edit:
 *   cd backend && go test ./api -run TestTypeScript -update
 * Strings with a fixed vocabulary are typed as string.
 */

export interface APIKey {
  created_at: string;
  expires_at: string | null;
  id: string;
  last_used_at: string | null;
  name: string;
  prefix: string;
  rate_limit_per_min: number;
  revoked_at: string | null;
  scopes: string[];
  user_id: string | null;
}

export interface APIKeyCreate {
  expires_at: string | null;
  name: string;
  rate_limit_per_min: number;
  scopes: string[];
  user_id: string;
}

export interface AccountDeletionExecuted {
  enrollments_revoked: number;
  measurement_erasures: number;
  nodes_detached: number;
  nodes_retired: number;
  organizations_deleted: number;
}

export interface AccountDeletionOptions {
  active_nodes: number;
  allowed: boolean;
  grace_days: number;
  has_password: boolean;
  owned_nodes: number;
}

export interface AccountDeletionResult {
  measurement_erasures: number;
  nodes_paused: number;
  scheduled_at: string | null;
  status: string;
}

export interface AdminAPIKey {
  created_at: string;
  expires_at: string | null;
  id: string;
  last_used_at: string | null;
  name: string;
  owner_email: string | null;
  prefix: string;
  rate_limit_per_min: number;
  revoked_at: string | null;
  scopes: string[];
  user_id: string | null;
}

export interface AdminAlert {
  code: string;
  detail: string;
  href: string | null;
  level: string;
  params: Record<string, unknown>;
  scope: string;
  title: string;
}

export interface AdminCoverageSummary {
  asns: number;
  countries: number;
  score: number | null;
}

export interface AdminFeed {
  health: string;
  id: string;
  last_success_at: string | null;
  name: string;
}

export interface AdminIncident {
  affected_asns: number[];
  affected_countries: string[];
  affected_providers: string[];
  affected_targets: string[];
  asns_affected: number;
  category: string;
  confidence: number;
  confirmed_at: string | null;
  correlation_key: string;
  created_by: string | null;
  detected_at: string;
  id: string;
  impact: string;
  nodes_affected: number;
  nodes_observing: number;
  origin: string;
  public: boolean;
  public_id: string;
  recovering_since: string | null;
  resolved_at: string | null;
  severity: string;
  started_at: string;
  status: string;
  title: string;
  title_text?: LocalizedText | null;
  updated_at: string;
  visibility: string;
}

export interface AdminIncidentDetail {
  affected_asns: number[];
  affected_countries: string[];
  affected_providers: string[];
  affected_targets: string[];
  analysis: IncidentAnalysis;
  anomalies: Anomaly[];
  asns_affected: number;
  category: string;
  charts: Series[];
  charts_available: boolean;
  confidence: number;
  confirmed_at: string | null;
  correlation_key: string;
  created_by: string | null;
  detected_at: string;
  entities: IncidentEntity[];
  evidence: AdminIncidentEvidence[];
  external_signals: AdminIncidentSignal[];
  external_status: IncidentExternalStatus[];
  id: string;
  impact: string;
  nodes_affected: number;
  nodes_observing: number;
  origin: string;
  public: boolean;
  public_id: string;
  recovering_since: string | null;
  resolved_at: string | null;
  severity: string;
  started_at: string;
  status: string;
  summary: string;
  summary_text?: LocalizedText | null;
  timeline: AdminIncidentEvent[];
  title: string;
  title_text?: LocalizedText | null;
  updated_at: string;
  visibility: string;
}

export interface AdminIncidentEvent {
  actor_email: string | null;
  actor_user_id: string | null;
  at: string;
  details: Record<string, unknown>;
  from_value: string;
  id: string;
  kind: string;
  message: string;
  public: boolean;
  to_value: string;
}

export interface AdminIncidentEvidence {
  anomaly_id: string | null;
  at: string;
  classification: string;
  data: Record<string, unknown>;
  id: string;
  kind: string;
  summary: string;
  weight: number;
}

export interface AdminIncidentSignal {
  asn: number | null;
  attribution: string;
  country: string | null;
  ended_at: string | null;
  license: string;
  license_url: string;
  public: boolean;
  scope_name: string;
  scope_type: string;
  signal_type: string;
  source: string;
  source_id: string;
  started_at: string;
  status: string;
  title: string;
  url: string;
}

export interface AdminIncidentsSummary {
  by_severity: Record<string, number>;
  open: number;
}

export interface AdminMeasurements {
  failed_share_1h: number | null;
  per_sec: number | null;
  today: number | null;
}

export interface AdminNode {
  agent_arch: string;
  agent_channel: string;
  agent_os: string;
  agent_os_family: string;
  agent_runtime: string;
  agent_version: string;
  as_name: string;
  asn: number | null;
  city: string;
  continent: string | null;
  country: string | null;
  display_name: string;
  geo_confidence: number;
  geo_source: string;
  has_ipv4: boolean;
  has_ipv6: boolean;
  health: string;
  id: string;
  ipv4: string | null;
  ipv6: string | null;
  isp: string;
  last_heartbeat_at: string | null;
  last_result_at: string | null;
  latitude: number | null;
  live: AdminNodeLive;
  longitude: number | null;
  name: string;
  network_type: string;
  online_since: string | null;
  owner: IDLabel | null;
  ownership: string;
  paused: boolean;
  plan_in_sync: boolean;
  profile: string;
  public_id: string;
  region_code: string;
  region_name: string;
  registered_at: string;
  role: string;
  status: string;
  status_reason: string;
  tags: string[];
  trust_level: string;
  trust_score: number;
}

export interface AdminNodeDetail {
  agent_arch: string;
  agent_channel: string;
  agent_os: string;
  agent_os_family: string;
  agent_runtime: string;
  agent_version: string;
  as_name: string;
  asn: number | null;
  capabilities: Record<string, unknown>;
  city: string;
  continent: string | null;
  country: string | null;
  display_name: string;
  effective_limits: Record<string, unknown>;
  geo_accuracy_km: number | null;
  geo_confidence: number;
  geo_source: string;
  groups: NodeGroupRef[];
  has_ipv4: boolean;
  has_ipv6: boolean;
  health: string;
  id: string;
  identities: NodeIdentity[];
  ipv4: string | null;
  ipv6: string | null;
  isp: string;
  last_heartbeat_at: string | null;
  last_result_at: string | null;
  latitude: number | null;
  live: AdminNodeLive;
  local_limits: Record<string, unknown>;
  location_override: boolean;
  longitude: number | null;
  missing_capabilities: Record<string, string>;
  name: string;
  name_history: NodeNameEntry[];
  network_type: string;
  online_since: string | null;
  owner: IDLabel | null;
  ownership: string;
  paused: boolean;
  plan_generated_at: string | null;
  plan_in_sync: boolean;
  plan_version: string;
  plan_version_reported: string;
  policy_trace: PolicyTraceItem[];
  prefix_v4: string | null;
  prefix_v6: string | null;
  profile: string;
  public_id: string;
  region_code: string;
  region_name: string;
  registered_at: string;
  role: string;
  status: string;
  status_reason: string;
  tags: string[];
  timezone: string;
  trust: NodeTrust;
  trust_level: string;
  trust_score: number;
  update: NodeUpdate;
}

export interface AdminNodeLive {
  assignments: number;
  clock_offset_ms: number | null;
  cpu_percent: number | null;
  error_rate: number | null;
  measurements_per_min: number | null;
  memory_rss_mb: number | null;
  queue_results: number | null;
  traffic_bytes_day: number | null;
  uptime_sec: number | null;
}

export interface AdminOrganization {
  active_nodes: number;
  active_tokens: number;
  created_at: string;
  id: string;
  is_public: boolean;
  kind: string;
  members: number;
  name: string;
  open_invitations: number;
  owner: IDName | null;
  slug: string;
  status: string;
  suspended_reason: string;
  updated_at: string;
}

export interface AdminOrganizationDelete {
  reason: string;
}

export interface AdminOrganizationDetail {
  active_nodes: number;
  active_tokens: number;
  created_at: string;
  id: string;
  is_public: boolean;
  kind: string;
  members: number;
  members_list: AdminOrganizationMember[];
  name: string;
  nodes: AdminOrganizationNode[];
  open_invitations: number;
  owner: IDName | null;
  slug: string;
  status: string;
  suspended_reason: string;
  updated_at: string;
}

export interface AdminOrganizationMember {
  display_name: string;
  email: string;
  joined_at: string;
  role: string;
  user_id: string;
}

export interface AdminOrganizationNode {
  country: string | null;
  id: string;
  name: string;
  status: string;
  trust_level: string;
}

export interface AdminOrganizationPatch {
  is_public: boolean | null;
  kind: string | null;
  name: string | null;
  status: string | null;
  suspended_reason: string | null;
}

export interface AdminOverview {
  agent_versions: AgentVersionCount[];
  alerts: AdminAlert[];
  coverage: AdminCoverageSummary;
  feeds: AdminFeed[];
  incidents: AdminIncidentsSummary;
  measurements: AdminMeasurements;
  nodes: Record<string, number>;
  pipeline: AdminPipelineSummary;
  scheduler: AdminSchedulerSummary;
  storage: AdminStorageSummary;
  traffic: AdminTraffic;
}

export interface AdminPipelineSummary {
  duplicates_1h: number | null;
  ingest_lag_sec: number | null;
  queue_depth: number | null;
  rejected_1h: number | null;
}

export interface AdminRoutingEvent {
  as_path: number[];
  at: string;
  collectors: string[];
  country: string | null;
  details: Record<string, unknown>;
  ip_version: number;
  kind: string;
  origin_asn: number | null;
  origin_name: string | null;
  peers_seen: number;
  prefix: string | null;
  previous_origin_asn: number | null;
  rpki: string;
  severity: string;
  summary: string;
  summary_text?: LocalizedText | null;
  suspected: boolean;
}

export interface AdminSchedulerSummary {
  assignments_active: number;
  backlog: number;
  jobs_queued: number;
  last_run_at: string | null;
  last_run_status: string;
}

export interface AdminStorageSummary {
  clickhouse_bytes: number | null;
  clickhouse_rows: number | null;
  compression_ratio: number | null;
  postgres_bytes: number | null;
}

export interface AdminTarget {
  anycast: boolean;
  approval_basis: string;
  approval_note: string;
  asn: number | null;
  category: string;
  city: string;
  country: string | null;
  created_at: string;
  enabled: boolean;
  entity: TargetEntityRef | null;
  host: string;
  id: string;
  ip_version: number;
  is_anchor: boolean;
  last_validated_at: string | null;
  latitude: number | null;
  live: AdminTargetLive;
  longitude: number | null;
  max_nodes: number;
  max_requests_per_min: number;
  measurement_config: Record<string, unknown>;
  min_nodes: number;
  name: string;
  ports: number[];
  priority: number;
  protocols: string[];
  provider: IDName | null;
  scope: string;
  slug: string;
  source: TargetSourceRef | null;
  source_url: string;
  status: string;
  tags: string[];
  updated_at: string;
  validation_detail: string;
  validation_status: string;
}

export interface AdminTargetLive {
  median_latency_ms: number | null;
  nodes_assigned: number;
  requests_per_min: number;
  success_rate_1h: number | null;
}

export interface AdminTraffic {
  estimated_bytes_day: number | null;
}

export interface AdminapiNetworkSummary {
  asn: number;
  countries: number;
  ipv6_nodes: number;
  name: string;
  node_names: string[];
  nodes: number;
  status: Record<string, number>;
}

export interface AgentVersionCount {
  nodes: number;
  version: string;
}

export interface Annotation {
  from: string;
  incident_id: string;
  public_id: string;
  severity: string;
  title: string;
  title_text?: LocalizedText | null;
  to: string | null;
}

export interface Anomaly {
  asns_affected: number;
  baseline: number | null;
  closed_at: string | null;
  countries_affected: number;
  details: Record<string, unknown>;
  detected_at: string;
  deviation: number | null;
  dimension: Record<string, unknown>;
  fingerprint: string;
  id: string;
  incident_id: string | null;
  incident_public_id: string | null;
  kind: string;
  metric: string;
  nodes_affected: number;
  nodes_observing: number;
  observed: number | null;
  scope_id: string;
  scope_label: string | null;
  scope_type: string;
  severity: string;
  status: string;
  window_end: string;
  window_start: string;
}

export interface AnomalyGroup {
  count: number;
  kind: string;
  oldest_detected_at: string;
  scope_type: string;
  unattached: number;
}

export interface Assignment {
  active: boolean;
  bucket: string;
  distance_km: number | null;
  id: string;
  interval_sec: number;
  ip_version: number;
  last_result: AssignmentLastResult | null;
  measurement_type: string;
  node: IDName;
  plan: IDName;
  priority: number;
  reasons: AssignmentReason[];
  score: number;
  success_rate_1h: number | null;
  target: AssignmentTarget;
}

export interface AssignmentLastResult {
  at: string;
  error_class: string;
  latency_ms: number | null;
  success: boolean;
}

export interface AssignmentReason {
  code: string;
  text: string;
  weight: number;
}

export interface AssignmentTarget {
  category: string;
  host: string;
  id: string;
  name: string;
}

export interface AuditLog {
  action: string;
  actor_id: string | null;
  actor_label: string;
  actor_type: string;
  at: string;
  details: Record<string, unknown>;
  entity_id: string;
  entity_type: string;
  id: string;
  ip: string | null;
}

export interface BlocklistEffect {
  assignments_deactivated: number;
  jobs_cancelled: number;
  nodes_bumped: number;
  targets_disabled: number;
}

export interface BlocklistEntry {
  created_at: string;
  created_by: string | null;
  expires_at: string | null;
  id: string;
  in_force: boolean;
  kind: string;
  origin: string;
  reason: string;
  requested_by: string;
  value: string;
}

export interface BlocklistInput {
  expires_at?: string | null;
  kind: string;
  origin?: string;
  reason: string;
  requested_by?: string;
  value: string;
}

export interface BlocklistResult {
  created_at: string;
  created_by: string | null;
  effect: BlocklistEffect;
  expires_at: string | null;
  id: string;
  in_force: boolean;
  kind: string;
  origin: string;
  reason: string;
  requested_by: string;
  value: string;
}

export interface Campaign {
  created_at: string;
  created_by: string | null;
  ends_at: string;
  id: string;
  incident_id: string | null;
  kind: string;
  live: CampaignLive;
  max_jobs: number;
  measurement_type: string;
  name: string;
  node_selector: NodeSelector;
  params: Record<string, unknown>;
  starts_at: string;
  status: string;
  targets: IDName[];
  updated_at: string;
}

export interface CampaignInput {
  ends_at: string | null;
  incident_id?: string | null;
  kind?: string;
  max_jobs?: number;
  measurement_type: string;
  name: string;
  node_selector?: NodeSelector;
  params?: Record<string, unknown>;
  starts_at?: string | null;
  status?: string;
  target_ids: string[];
}

export interface CampaignLive {
  by_status: Record<string, number>;
  jobs: number;
}

export interface CancelDeletionRequest {
  token: string;
}

export interface Channel {
  config_summary: string | null;
  created_at: string;
  enabled: boolean;
  id: string;
  kind: string;
  last_error: string;
  last_success_at: string | null;
  name: string;
  updated_at: string;
  verified_at: string | null;
}

export interface ChannelConfig {
  access_token?: string;
  address?: string;
  homeserver?: string;
  room_id?: string;
  secret?: string;
  url?: string;
}

export interface ChannelCreate {
  config: ChannelConfig;
  enabled: boolean | null;
  kind: string;
  name: string;
}

export interface ChannelPatch {
  config: ChannelConfig | null;
  enabled: boolean | null;
  name: string | null;
}

export interface ChannelTestResult {
  channel: ManageChannel;
  error: string;
  sent: boolean;
}

export interface ClickHouseStorage {
  bytes_on_disk: number;
  compression_ratio: number | null;
  database: string;
  growth: StorageDay[];
  rows: number;
  tables: ClickHouseTable[];
  uncompressed_bytes: number;
}

export interface ClickHouseTable {
  bytes_on_disk: number;
  compression_ratio: number | null;
  name: string;
  parts: number;
  rows: number;
  ttl_days: number | null;
  uncompressed_bytes: number;
}

export interface CloudProvider {
  name: string;
  provider: string;
  regions: TargetStats[];
}

export interface CodeRequest {
  code: string;
}

export interface Concentration {
  key: string;
  label: string;
  nodes: number;
  share: number;
}

export interface ConfirmChannelRequest {
  code: string;
}

export interface Correlation {
  activity: CorrelationActivity;
  incidents_by_status: Record<string, number>;
  notes: string[];
  open_anomalies: AnomalyGroup[];
  open_anomalies_total: number;
  open_incidents: number;
  settings: CorrelationSetting[];
  unattached_anomalies: number;
}

export interface CorrelationActivity {
  last_anomaly_closed_at: string | null;
  last_anomaly_detected_at: string | null;
  last_automatic_event_at: string | null;
  last_evidence_at: string | null;
  last_incident_detected_at: string | null;
}

export interface CorrelationSetting {
  key: string;
  updated_at: string;
  updated_by: string | null;
  value: unknown;
}

export interface CountryDetail {
  asns: number;
  code: string;
  continent: string;
  coverage_level: string;
  dns: TargetStats[];
  incidents: number;
  incidents_open: IncidentSummary[];
  incidents_recent: IncidentSummary[];
  ipv6_node_share: number | null;
  loss_pct: number | null;
  median_latency_ms: number | null;
  name: string;
  networks: number;
  nodes_online: number;
  providers: CountryProvider[];
  regions: CountryRegion[];
  state: string;
  suppressed?: boolean;
}

export interface CountryProvider {
  asn: number;
  loss_pct: number | null;
  median_latency_ms: number | null;
  name: string;
  network_type: string;
  nodes_online: number;
}

export interface CountryRegion {
  code: string;
  name: string;
  nodes_online: number;
}

export interface CountryState {
  asns: number;
  code: string;
  incidents: number;
  ipv6_node_share: number | null;
  loss_pct: number | null;
  median_latency_ms: number | null;
  nodes_online: number;
  state: string;
  suppressed?: boolean;
}

export interface CountrySummary {
  asns: number;
  code: string;
  continent: string;
  coverage_level: string;
  incidents: number;
  ipv6_node_share: number | null;
  loss_pct: number | null;
  median_latency_ms: number | null;
  name: string;
  networks: number;
  nodes_online: number;
  state: string;
  suppressed?: boolean;
}

export interface CoverageComponent {
  explanation: string;
  key: string;
  label: string;
  value: number;
  weight: number;
}

export interface CoverageGaps {
  countries_without_nodes: string[];
  missing_network_types: MissingNetworkType[];
  overrepresented_asns: OverrepresentedASN[];
  targets_under_observed: TargetUnderObserved[];
  underrepresented_countries: UnderrepresentedCountry[];
}

export interface CoverageReport {
  components: CoverageComponent[];
  gaps: CoverageGaps;
  score: number;
  totals: CoverageTotals;
}

export interface CoverageSummary {
  asns: number;
  countries: number;
  level: string;
  nodes_reporting: number;
}

export interface CoverageTotals {
  asns: number;
  countries: number;
  ipv6_nodes: number;
  mobile_nodes: number;
  nodes_online: number;
  residential_nodes: number;
}

export interface CreateChannelRequest {
  config: ChannelConfig;
  enabled: boolean | null;
  kind: string;
  name: string;
}

export interface CreateKeyRequest {
  expires_at: string | null;
  name: string;
  scopes: string[];
}

export interface CreateRuleRequest {
  channel_id: string;
  cooldown_sec: number | null;
  digest: string | null;
  enabled: boolean | null;
  filter: RuleFilter | null;
  name: string;
}

export interface CreatedAPIKey {
  created_at: string;
  expires_at: string | null;
  id: string;
  key: string;
  last_used_at: string | null;
  name: string;
  prefix: string;
  rate_limit_per_min: number;
  revoked_at: string | null;
  scopes: string[];
  user_id: string | null;
}

export interface CreatedOperatorToken {
  created_at: string;
  expires_at: string;
  id: string;
  last_used_at: string | null;
  name: string;
  prefix: string;
  revoked_at: string | null;
  scope: string;
  token: string;
}

export interface DeleteAccountRequest {
  challenge_id?: string;
  code?: string;
  credential?: unknown;
  erase_measurements?: boolean;
  immediately?: boolean;
  password: string;
}

export interface DeletionStatus {
  status: string;
}

export interface Delivery {
  attempts: number;
  channel_id: string;
  created_at: string;
  error: string;
  event_type: string;
  id: string;
  next_attempt_at: string | null;
  rule_id: string | null;
  sent_at: string | null;
  status: string;
  subject: string;
}

export interface DiscoveryRun {
  details: Record<string, unknown>;
  error: string;
  finished_at: string | null;
  id: string;
  items_created: number;
  items_seen: number;
  items_updated: number;
  source_id: string;
  started_at: string;
  status: string;
}

export interface DiscoverySource {
  attribution: string;
  commercial_use: string;
  config: Record<string, unknown>;
  enabled: boolean;
  health: string;
  id: string;
  kind: string;
  last_error: string;
  last_run: DiscoveryRun | null;
  last_success_at: string | null;
  last_sync_at: string | null;
  license: string;
  license_url: string;
  name: string;
  sync_interval_sec: number;
  updated_at: string;
  url: string;
}

export interface DiscoverySourceUpdate {
  enabled: boolean | null;
}

export interface DiscoverySyncStarted {
  run_id: string;
  source_id: string;
}

export interface EmailRequest {
  email: string;
}

export interface EmergencyResume {
  reason?: string;
}

export interface EmergencyStop {
  reason: string;
}

export interface EnrollmentToken {
  auto_approve: boolean;
  created_at: string;
  created_by: string | null;
  default_tags: string[];
  expires_at: string | null;
  id: string;
  is_anchor: boolean;
  label: string;
  max_uses: number | null;
  owner: IDName | null;
  ownership: string;
  revoked_at: string | null;
  state: string;
  uses: number;
}

export interface EnrollmentTokenCreated {
  auto_approve: boolean;
  created_at: string;
  created_by: string | null;
  default_tags: string[];
  expires_at: string | null;
  id: string;
  is_anchor: boolean;
  label: string;
  max_uses: number | null;
  owner: IDName | null;
  ownership: string;
  revoked_at: string | null;
  state: string;
  token: string;
  uses: number;
}

export interface EnrollmentTokenInput {
  auto_approve: boolean | null;
  default_tags: string[];
  expires_at: string | null;
  is_anchor: boolean;
  label: string;
  max_uses: number | null;
  owner_user_id: string | null;
  ownership: string;
}

export interface Entity {
  active: boolean;
  asn: number | null;
  attributes: Record<string, unknown>;
  city: string;
  continent: string | null;
  country: string | null;
  created_at: string;
  external_ids: Record<string, unknown>;
  id: string;
  kind: string;
  latitude: number | null;
  license: string;
  longitude: number | null;
  name: string;
  parent_id: string | null;
  provider: IDName | null;
  region_name: string;
  slug: string;
  source_id: string | null;
  source_ref: string;
  tags: string[];
  targets: number;
  updated_at: string;
  website: string;
}

export interface ErrorClassCount {
  count: number;
  error_class: string;
}

export interface ExplainedAssignment {
  bucket: string;
  distance_km: number | null;
  interval_sec: number;
  ip_version: number;
  measurement_type: string;
  plan: IDName;
  port: number;
  priority: number;
  reasons: AssignmentReason[];
  score: number;
}

export interface ExploreResult {
  group_by: string[];
  metrics: string[];
  range: string;
  resolution: string;
  rows: ExploreRow[];
  truncated: boolean;
}

export interface ExploreRow {
  asn: number | null;
  country: string | null;
  coverage_level: string;
  ip_version: number | null;
  nodes: number;
  target: string | null;
  target_id: string | null;
  time: string | null;
  type: string | null;
  values: Record<string, number | null>;
}

export interface Export {
  api_keys: APIKey[];
  audit_log: ExportAuditEntry[];
  audit_log_truncated: boolean;
  exported_at: string;
  nodes: ExportNode[];
  notification_channels: Channel[];
  notification_rules: Rule[];
  organizations: ExportOrganization[];
  passkeys: ExportPasskey[];
  profile: ExportProfile;
  saved_views: ExportSavedView[];
  sessions: ExportSession[];
  website_saved_views: UserSavedView[];
}

export interface ExportAuditEntry {
  action: string;
  at: string;
  details: Record<string, unknown>;
  entity_id: string;
  entity_type: string;
  id: string;
  ip: string | null;
}

export interface ExportNode {
  agent_arch: string;
  agent_auto_update: boolean;
  agent_channel: string;
  agent_os: string;
  agent_version: string;
  approved_at: string | null;
  as_name: string;
  asn: number | null;
  city: string;
  country: string | null;
  display_name: string;
  health: string;
  id: string;
  ipv4: string | null;
  ipv6: string | null;
  isp: string;
  last_heartbeat_at: string | null;
  last_result_at: string | null;
  latitude: number | null;
  longitude: number | null;
  name: string;
  network_type: string;
  ownership: string;
  paused: boolean;
  paused_reason: string;
  profile: string;
  public_id: string;
  public_visibility: string;
  region_name: string;
  registered_at: string;
  retired_at: string | null;
  role: string;
  status: string;
  status_reason: string;
  tags: string[];
  trust_level: string;
  trust_score: number;
}

export interface ExportOrganization {
  id: string;
  joined_at: string;
  name: string;
  role: string;
  slug: string;
}

export interface ExportPasskey {
  created_at: string;
  id: string;
  last_used_at: string | null;
  name: string;
  site: string;
  synced: boolean;
  transports: string[];
}

export interface ExportProfile {
  created_at: string;
  display_name: string;
  email: string;
  email_verified_at: string | null;
  id: string;
  last_login_at: string | null;
  locale: string;
  mfa_enabled: boolean;
  password_changed_at: string | null;
  public_handle: string | null;
  public_profile: boolean;
  role: string;
  status: string;
  updated_at: string;
}

export interface ExportSavedView {
  created_at: string;
  id: string;
  name: string;
  query: Record<string, unknown>;
  scope: string;
  shared: boolean;
}

export interface ExportSession {
  created_at: string;
  current: boolean;
  expires_at: string;
  id: string;
  ip: string | null;
  last_seen_at: string;
  mfa_verified: boolean;
  revoked_at: string | null;
  scope: string;
  user_agent: string;
}

export interface ExternalStatusEvent {
  external_id: string;
  id: string;
  impact: string;
  provider: string;
  provider_id: string;
  provider_name: string;
  resolved_at: string | null;
  started_at: string | null;
  status: string;
  title: string;
  updated_at: string;
  url: string;
}

export interface Freshness {
  lag_sec: number | null;
  newest_data_at: string | null;
  state: string;
}

export interface GeoCity {
  admin1: string;
  country: string;
  id: number;
  latitude: number;
  longitude: number;
  name: string;
  population: number | null;
}

export interface GlobeBgpEvent {
  at: string;
  estimated: boolean;
  kind: string;
  lat: number | null;
  lon: number | null;
  origin_asn: number;
  prefix: string;
}

export interface GlobeData {
  anchors: GlobePoint[];
  bgp: GlobeBgpEvent[];
  cells: ProbeCell[];
  countries: CountryState[];
  facilities: GlobePoint[];
  incidents: GlobeIncident[];
  links: GlobeLink[];
}

export interface GlobeIncident {
  countries: string[];
  id: string;
  lat: number | null;
  lon: number | null;
  public_id: string;
  radius_km: number | null;
  severity: string;
  status: string;
  title: string;
  title_text?: LocalizedText | null;
}

export interface GlobeLink {
  from: GlobeLinkEnd;
  kind: string;
  loss_pct: number | null;
  median_latency_ms: number | null;
  samples: number;
  state: string;
  to: GlobeLinkEnd;
}

export interface GlobeLinkEnd {
  label: string;
  lat: number;
  lon: number;
}

export interface GlobePoint {
  country: string | null;
  href: string | null;
  id: string;
  kind: string;
  lat: number;
  lon: number;
  name: string;
  state: string;
}

export interface HealthComponent {
  checked_at: string;
  detail: string;
  id: string;
  metrics: Record<string, unknown>;
  name: string;
  state: string;
}

export interface IDLabel {
  id: string;
  label: string;
}

export interface IDName {
  id: string;
  name: string;
}

export interface IPVersionStat {
  ip_version: number;
  median_latency_ms: number | null;
  nodes: number;
  success_rate: number | null;
}

export interface IncidentAnalysis {
  confirmed_cause: string | null;
  explanation: string[];
  hypotheses: string[];
  hypotheses_text?: (LocalizedText | null)[];
  observations: string[];
  observations_text?: (LocalizedText | null)[];
}

export interface IncidentCreate {
  affected_asns: number[];
  affected_countries: string[];
  affected_providers: string[];
  affected_targets: string[];
  category: string;
  confidence: number | null;
  impact: string;
  message: string;
  public: boolean;
  severity: string;
  started_at: string | null;
  status: string;
  summary: string;
  title: string;
}

export interface IncidentDetail {
  affected_asns: number[];
  affected_countries: string[];
  affected_providers: string[];
  analysis: IncidentAnalysis;
  asns_affected: number;
  category: string;
  charts: Series[];
  confidence: number;
  confirmed_at: string | null;
  detected_at: string;
  entities: IncidentEntity[];
  evidence: IncidentEvidence[];
  external_signals: IncidentExternalSignal[];
  external_status: IncidentExternalStatus[];
  id: string;
  impact: string;
  nodes_affected: number;
  nodes_observing: number;
  public_id: string;
  resolved_at: string | null;
  severity: string;
  started_at: string;
  status: string;
  summary: string;
  summary_text?: LocalizedText | null;
  timeline: IncidentEvent[];
  title: string;
  title_text?: LocalizedText | null;
  updated_at: string;
}

export interface IncidentEntity {
  id: string;
  label: string;
  role: string;
  type: string;
}

export interface IncidentEvent {
  at: string;
  from_value: string;
  id: string;
  kind: string;
  message: string;
  to_value: string;
}

export interface IncidentEventCreate {
  kind: string;
  message: string;
  public: boolean | null;
  status: string;
}

export interface IncidentEvidence {
  at: string;
  classification: string;
  data: Record<string, unknown>;
  id: string;
  kind: string;
  summary: string;
}

export interface IncidentExternalSignal {
  asn: number | null;
  attribution: string;
  country: string | null;
  ended_at: string | null;
  license: string;
  license_url: string;
  scope_name: string;
  scope_type: string;
  signal_type: string;
  source: string;
  source_id: string;
  started_at: string;
  status: string;
  title: string;
  url: string;
}

export interface IncidentExternalStatus {
  provider: string;
  status: string;
  title: string;
  updated_at: string;
  url: string;
}

export interface IncidentPatch {
  affected_asns: number[] | null;
  affected_countries: string[] | null;
  affected_providers: string[] | null;
  affected_targets: string[] | null;
  analysis: IncidentAnalysis | null;
  category: string | null;
  confidence: number | null;
  event_public: boolean | null;
  impact: string | null;
  message: string;
  public: boolean | null;
  severity: string | null;
  started_at: string | null;
  status: string | null;
  summary: string | null;
  title: string | null;
}

export interface IncidentSummary {
  affected_asns: number[];
  affected_countries: string[];
  affected_providers: string[];
  asns_affected: number;
  category: string;
  confidence: number;
  id: string;
  impact: string;
  nodes_affected: number;
  nodes_observing: number;
  public_id: string;
  resolved_at: string | null;
  severity: string;
  started_at: string;
  status: string;
  title: string;
  title_text?: LocalizedText | null;
  updated_at: string;
}

export interface InvitationCreate {
  email: string;
  role: string;
}

export interface Job {
  campaign: IDName | null;
  completed_at: string | null;
  created_at: string;
  created_by: string | null;
  id: string;
  ip_version: number;
  leased_at: string | null;
  max_retries: number;
  measurement_type: string;
  node: IDName;
  not_after: string;
  not_before: string;
  params: Record<string, unknown>;
  priority: number;
  repeat: number;
  results_received: number;
  status: string;
  target: IDName;
  timeout_ms: number;
}

export interface JobCreate {
  idempotency_key?: string;
  ip_version?: number;
  max_retries?: number;
  measurement_type: string;
  node_ids: string[];
  not_after?: string | null;
  not_before?: string | null;
  params?: Record<string, unknown>;
  priority?: number;
  repeat?: number;
  target_id: string;
  timeout_ms?: number;
}

export interface LatencyMatrix {
  cells: MatrixCell[];
  range: string;
  regions: MatrixRegion[];
  resolution: string;
}

export interface LocalizedText {
  key: string;
  params: Record<string, unknown>;
}

export interface LogEntry {
  actor: string;
  at: string;
  details: Record<string, unknown>;
  id: string;
  kind: string;
  message: string;
  node_id: string | null;
  node_name: string | null;
  severity: string;
  source: string;
}

export interface LoginRequest {
  email: string;
  password: string;
}

export interface Logs {
  entries: LogEntry[];
  notes: string[];
}

export interface MFADisableRequest {
  code: string;
  password: string;
}

export interface MFAEnabledResponse {
  recovery_codes: string[];
  session: SessionInfo;
}

export interface MFAStatus {
  passkey_site: string;
  passkeys: number;
  passkeys_here: number;
  recovery_codes: number;
  required: boolean;
  totp: boolean;
}

export interface ManageChannel {
  config_readable: boolean;
  config_summary: string;
  created_at: string;
  enabled: boolean;
  id: string;
  kind: string;
  last_error: string;
  last_success_at: string | null;
  name: string;
  updated_at: string;
  verified_at: string | null;
}

export interface ManageRule {
  channel_id: string;
  cooldown_sec: number;
  created_at: string;
  digest: string;
  enabled: boolean;
  filter: ManageRuleFilter;
  id: string;
  name: string;
  updated_at: string;
}

export interface ManageRuleFilter {
  asns: number[];
  categories: string[];
  countries: string[];
  events: string[];
  min_severity?: string;
  providers: string[];
}

export interface MatrixCell {
  asns: number;
  from: string;
  measurements: number;
  median_latency_ms: number | null;
  nodes: number;
  p95_latency_ms: number | null;
  state: string;
  success_rate: number | null;
  to: string;
}

export interface MatrixRegion {
  code: string;
  name: string;
}

export interface MeasurementErasure {
  attempts: number;
  blocklist_id: string | null;
  created_at: string;
  cutoff: string | null;
  finished_at: string | null;
  id: string;
  kind: string;
  last_error: string;
  node_id: string | null;
  origin: string;
  requested_by: string | null;
  rows_deleted: number;
  scope_kind: string;
  scope_value: string;
  started_at: string | null;
  status: string;
  tables: string[];
  tables_done: string[];
  targets: number;
}

export interface MeasurementPlan {
  bucket: string;
  built_in: boolean;
  created_at: string;
  description: string;
  id: string;
  interval_sec: number;
  ip_versions: number[];
  live: PlanLive;
  max_distance_km: number | null;
  measurement_type: string;
  min_distinct_asns: number;
  name: string;
  node_selector: NodeSelector;
  nodes_per_target: number;
  params: Record<string, unknown>;
  priority: number;
  status: string;
  target_selector: TargetSelector;
  timeout_ms: number;
  updated_at: string;
}

export interface MeasurementRow {
  detail: Record<string, unknown>;
  error_class: string;
  ip_version: number;
  latency_ms: number | null;
  loss_pct: number | null;
  node: IDName;
  received_at: string;
  result_id: string;
  started_at: string;
  success: boolean;
  target: IDName;
  type: string;
}

export interface MemberRole {
  role: string;
}

export interface Meta {
  coverage?: CoverageSummary | null;
  demo?: boolean;
  freshness?: Freshness | null;
  generated_at: string;
  privacy?: PrivacyNote | null;
  sources?: SourceRef[];
}

export interface MissingNetworkType {
  country: string;
  network_type: string;
}

export interface MyInvitation {
  created_at: string;
  expires_at: string;
  id: string;
  invited_by: string | null;
  organization: IDName;
  role: string;
}

export interface NetworkDetail {
  asn: number;
  by_ip_version: IPVersionStat[];
  country: string | null;
  incidents: IncidentSummary[];
  loss_pct: number | null;
  median_latency_ms: number | null;
  name: string;
  network_type: string;
  nodes_online: number;
  org_name: string;
  peeringdb_url: string | null;
  prefixes_v4: number | null;
  prefixes_v6: number | null;
  related_entities: RelatedEntity[];
  rir: string;
  routing_events: RoutingEventSummary[];
  state: string;
  suppressed?: boolean;
  website: string;
}

export interface NetworkSummary {
  asn: number;
  country: string | null;
  loss_pct: number | null;
  median_latency_ms: number | null;
  name: string;
  network_type: string;
  nodes_online: number;
  org_name: string;
  prefixes_v4: number | null;
  prefixes_v6: number | null;
  state: string;
  suppressed?: boolean;
}

export interface NodeActionRequest {
  action: string;
  city?: string;
  city_id?: number | null;
  country?: string;
  display_name?: string | null;
  enabled?: boolean | null;
  latitude?: number | null;
  longitude?: number | null;
  measurement_type?: string;
  ownership?: string;
  reason?: string;
  role?: string;
  tags?: string[];
  target_id?: string;
}

export interface NodeActionResult {
  job_id: string | null;
  node: AdminNode;
}

export interface NodeAssignment {
  bucket: string;
  distance_km: number | null;
  id: string;
  interval_sec: number;
  ip_version: number;
  last_result: AssignmentLastResult | null;
  measurement_type: string;
  plan: IDName;
  priority: number;
  reasons: AssignmentReason[];
  score: number;
  success_rate_1h: number | null;
  target: AssignmentTarget;
}

export interface NodeBulkRequest {
  action: NodeActionRequest;
  ids: string[];
}

export interface NodeBulkResult {
  action: string;
  applied: number;
  node_ids: string[];
}

export interface NodeCommand {
  id: string;
  reason: string;
  type: string;
}

export interface NodeEvent {
  actor: string | null;
  at: string;
  details: Record<string, unknown>;
  id: string;
  kind: string;
  message: string;
  severity: string;
}

export interface NodeExplanation {
  assigned: boolean;
  assignments: ExplainedAssignment[];
  node_id: string;
  summary: string;
  target_id: string;
  verdicts: PlanVerdict[];
}

export interface NodeGroup {
  created_at: string;
  description: string;
  id: string;
  kind: string;
  members: number;
  name: string;
  policies: number;
  rules: unknown;
  slug: string;
  updated_at: string;
}

export interface NodeGroupInput {
  description: string;
  kind: string;
  name: string;
  node_ids?: string[];
  rules?: unknown;
  slug: string;
}

export interface NodeGroupPatch {
  description?: string | null;
  name?: string | null;
  node_ids?: string[] | null;
  rules?: unknown;
}

export interface NodeGroupPreview {
  count: number;
  sample: NodeGroupPreviewNode[];
}

export interface NodeGroupPreviewNode {
  asn: number | null;
  country: string | null;
  id: string;
  name: string;
  network_type: string;
  status: string;
}

export interface NodeGroupPreviewRequest {
  rules: unknown;
}

export interface NodeGroupRef {
  id: string;
  name: string;
  source: string;
}

export interface NodeIdentity {
  created_at: string;
  fingerprint: string;
  id: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

export interface NodeLoad {
  assignments: number;
  budget_used: number;
  name: string;
  node_id: string;
  requests_per_min: number;
}

export interface NodeLocationObservation {
  accuracy_km: number | null;
  city: string;
  confidence: number;
  continent: string | null;
  country: string | null;
  id: string;
  latitude: number | null;
  longitude: number | null;
  observed_at: string;
  region_code: string;
  region_name: string;
  source: string;
  timezone: string;
}

export interface NodeNameEntry {
  name: string;
  reason: string;
  valid_from: string;
  valid_to: string | null;
}

export interface NodeNetworkObservation {
  as_name: string;
  asn: number | null;
  id: string;
  ip: string;
  ip_version: number;
  isp: string;
  network_type: string;
  observed_at: string;
  prefix: string | null;
  source: string;
}

export interface NodeOverBudget {
  name: string;
  node_id: string;
  reason: string;
}

export interface NodePolicy {
  created_at: string;
  description: string;
  enabled: boolean;
  group: IDName | null;
  id: string;
  name: string;
  nodes: number;
  priority: number;
  settings: Record<string, unknown>;
  updated_at: string;
}

export interface NodePolicyInput {
  description: string;
  enabled: boolean | null;
  group_id: string | null;
  name: string;
  priority: number | null;
  settings: unknown;
}

export interface NodePolicyPatch {
  description?: string | null;
  enabled?: boolean | null;
  group_id?: unknown;
  name?: string | null;
  priority?: number | null;
  settings?: unknown;
}

export interface NodeSelector {
  countries?: string[];
  group_ids?: string[];
  min_trust?: string;
  network_types?: string[];
  require_ipv6?: boolean;
}

export interface NodeTrust {
  components: Record<string, number>;
  computed_at: string | null;
  level: string;
  score: number;
}

export interface NodeUpdate {
  auto_update: boolean;
  available: string | null;
  channel: string;
  installed: string;
}

export interface ObservedReporting {
  countries: number;
  networks: number;
  nodes: number;
  window_min: number;
}

export interface OperatorToken {
  created_at: string;
  expires_at: string;
  id: string;
  last_used_at: string | null;
  name: string;
  prefix: string;
  revoked_at: string | null;
  scope: string;
}

export interface OperatorTokenCreate {
  expires_in_days: number;
  name: string;
  scope?: string;
}

export interface Organization {
  active_nodes: number;
  created_at: string;
  id: string;
  is_public: boolean;
  kind: string;
  members: number;
  name: string;
  role: string;
  slug: string;
  status: string;
  suspended_reason: string;
}

export interface OrganizationCreate {
  is_public: boolean;
  name: string;
  slug: string;
}

export interface OrganizationDetail {
  active_nodes: number;
  created_at: string;
  id: string;
  invitations: OrganizationInvitation[];
  is_public: boolean;
  kind: string;
  members: number;
  members_list: OrganizationMember[];
  name: string;
  role: string;
  slug: string;
  status: string;
  suspended_reason: string;
}

export interface OrganizationInvitation {
  created_at: string;
  email: string;
  expires_at: string;
  id: string;
  invited_by: string | null;
  role: string;
}

export interface OrganizationMember {
  display_name: string;
  email: string;
  joined_at: string;
  role: string;
  user_id: string;
  you: boolean;
}

export interface OrganizationNode {
  agent_version: string;
  as_name: string;
  asn: number | null;
  city: string;
  country: string | null;
  display_name: string;
  id: string;
  last_heartbeat_at: string | null;
  name: string;
  network_type: string;
  registered_at: string;
  status: string;
  trust_level: string;
}

export interface OrganizationPatch {
  is_public: boolean | null;
  name: string | null;
}

export interface OrganizationToken {
  created_at: string;
  created_by: string | null;
  expires_at: string | null;
  id: string;
  label: string;
  max_uses: number | null;
  revoked_at: string | null;
  state: string;
  uses: number;
}

export interface OrganizationTokenCreate {
  expires_at: string | null;
  label: string;
  max_uses: number | null;
}

export interface OrganizationTokenCreated {
  created_at: string;
  created_by: string | null;
  expires_at: string | null;
  id: string;
  label: string;
  max_uses: number | null;
  revoked_at: string | null;
  state: string;
  token: string;
  uses: number;
}

export interface OverrepresentedASN {
  asn: number;
  name: string;
  share: number;
}

export interface Overview {
  incidents: IncidentSummary[];
  observed: OverviewObserved;
  platform: OverviewPlatform;
  routing_events: RoutingEventSummary[];
  stats: OverviewStats;
}

export interface OverviewChange {
  measurements_per_sec: number | null;
  nodes_online: number | null;
}

export interface OverviewObserved {
  active_incidents: number;
  basis: string;
  basis_code: string;
  highest_severity: string | null;
  reporting: ObservedReporting;
  state: string;
}

export interface OverviewPlatform {
  message: string | null;
  state: string;
}

export interface OverviewStats {
  change_24h: OverviewChange;
  countries_covered: number;
  ipv6_node_share: number | null;
  measurements_per_sec: number | null;
  measurements_today: number | null;
  networks_observed: number;
  nodes_online: number;
  nodes_total: number;
  observed_availability: number | null;
  targets_monitored: number;
}

export interface OwnershipTransfer {
  password: string;
  user_id: string;
}

export interface Page {
  limit: number;
  next_cursor: string | null;
  total: number | null;
}

export interface Passkey {
  clone_warning_at: string | null;
  created_at: string;
  id: string;
  last_used_at: string | null;
  name: string;
  site: string;
  synced: boolean;
  transports: string[];
  usable_here: boolean;
}

export interface PasskeyAssertion {
  challenge_id: string;
  credential: unknown;
}

export interface PasskeyDelete {
  password: string;
}

export interface PasskeyOptions {
  challenge_id: string;
  expires_at: string;
  public_key: unknown;
}

export interface PasskeyRegisterBegin {
  password: string;
}

export interface PasskeyRegisterFinish {
  challenge_id: string;
  credential: unknown;
  name: string;
}

export interface PasskeyRegistered {
  passkey: Passkey;
  recovery_codes: string[];
  session: SessionInfo;
}

export interface PasskeyRename {
  name: string;
}

export interface PasswordChangeRequest {
  current_password: string;
  new_password: string;
}

export interface PasswordConfirm {
  password: string;
}

export interface PasswordResetRequest {
  new_password: string;
  token: string;
}

export interface PendingAccount {
  created_at: string;
  display_name: string;
  email: string;
  id: string;
}

export interface PendingDeletion {
  display_name: string;
  email: string;
  erase_measurements: boolean;
  nodes_paused: number;
  owned_nodes: number;
  requested_at: string;
  scheduled_at: string;
  user_id: string;
}

export interface PendingNode {
  agent_version: string;
  as_name: string;
  asn: number | null;
  city: string;
  claim_state: string;
  country: string | null;
  display_name: string;
  enrollment_token_label: string | null;
  id: string;
  name: string;
  network_type: string;
  owner_email: string | null;
  ownership: string;
  registered_at: string;
}

export interface Pipeline {
  duplicates_1h: number | null;
  freshness: Freshness;
  ingest_lag_sec: number | null;
  notes: string[];
  queue_depth: number | null;
  rejected_1h: number | null;
  rows_1h: number;
  rows_per_minute: Point[];
}

export interface PlanInput {
  bucket?: string;
  description?: string;
  interval_sec?: number;
  ip_versions?: number[];
  max_distance_km?: number | null;
  measurement_type: string;
  min_distinct_asns?: number;
  name: string;
  node_selector?: NodeSelector;
  nodes_per_target?: number;
  params?: Record<string, unknown>;
  priority?: number;
  status?: string;
  target_selector: TargetSelector;
  timeout_ms?: number;
}

export interface PlanLive {
  assignments: number;
  nodes: number;
  requests_per_min: number;
  targets: number;
}

export interface PlanSimulation {
  assignments: number;
  estimated_bytes_day: number;
  nodes: number;
  nodes_over_budget: NodeOverBudget[];
  per_target_max_requests_per_min: number;
  requests_per_min: number;
  sample: NodeAssignment[];
  targets: number;
  targets_over_budget: TargetOverBudget[];
  warnings: string[];
}

export interface PlanVerdict {
  assigned: boolean;
  code: string;
  plan: IDName | null;
  text: string;
}

export interface Point {
  t: string;
  v: number | null;
}

export interface PolicyTraceItem {
  policy_id: string | null;
  policy_name: string;
  priority: number;
  setting: string;
  value: unknown;
}

export interface PostgresStorage {
  database: string;
  database_bytes: number;
  tables: PostgresTable[];
}

export interface PostgresTable {
  index_bytes: number;
  name: string;
  rows_estimate: number | null;
  table_bytes: number;
  total_bytes: number;
}

export interface PrefixCluster {
  names: string[];
  nodes: number;
  owners: number;
  prefix: string;
}

export interface PrivacyNote {
  min_group: number;
  suppressed: number;
}

export interface ProbeCell {
  country: string | null;
  id: string;
  ipv6: number;
  last_result_age_sec: number | null;
  lat: number;
  lon: number;
  loss_pct: number | null;
  median_latency_ms: number | null;
  network_types: Record<string, number>;
  nodes: number;
  online: number;
}

export interface Problem {
  code: string;
  detail?: string;
  errors?: ProblemField[];
  retry_after_sec?: number;
  status: number;
  title: string;
  type: string;
}

export interface ProblemField {
  code?: string;
  field: string;
  message: string;
}

export interface ProtocolStat {
  key: string;
  measurements: number;
  median_latency_ms: number | null;
  success_rate: number | null;
}

export interface Provider {
  country: string | null;
  created_at: string;
  id: string;
  kind: string;
  name: string;
  slug: string;
  source: string;
  status_api_kind: string;
  status_api_url: string;
  status_page_url: string;
  targets: number;
  updated_at: string;
  website: string;
}

export interface ProviderInput {
  country?: string | null;
  kind?: string;
  name: string;
  slug?: string;
  status_api_kind?: string;
  status_api_url?: string;
  status_page_url?: string;
  website?: string;
}

export interface PublicOrganization {
  active_nodes: number;
  kind: string;
  name: string;
  since: string;
  slug: string;
}

export interface QueueInfo {
  consumers: number;
  depth: number;
  detail: string;
  name: string;
  oldest_age_sec: number | null;
  rate_per_sec: number | null;
  redelivered: number;
}

export interface RecoveryCodesRequest {
  challenge_id?: string;
  code: string;
  credential?: unknown;
}

export interface RecoveryCodesResponse {
  recovery_codes: string[];
}

export interface RegionSummary {
  asns: number;
  city: string;
  continent: string | null;
  country: string | null;
  ipv6_nodes: number;
  level: string;
  node_names: string[];
  nodes: number;
  region_code: string;
  region_name: string;
  status: Record<string, number>;
}

export interface RegisterRequest {
  display_name: string;
  email: string;
  locale: string;
  password: string;
}

export interface Registrations {
  accounts: PendingAccount[];
  nodes: PendingNode[];
}

export interface RegistryEntity {
  asn: number | null;
  city: string;
  continent: string | null;
  country: string | null;
  id: string;
  kind: string;
  lat: number | null;
  lon: number | null;
  name: string;
  observations: TargetStats[];
  provider: string | null;
  slug: string;
  source: SourceRef | null;
  state: string;
  website: string;
}

export interface RelatedEntity {
  href: string | null;
  kind: string;
  name: string;
}

export interface Release {
  channel: string;
  created_at: string;
  id: string;
  manifest: Record<string, unknown>;
  manifest_signature: string;
  min_protocol: number;
  nodes: number;
  notes: string;
  released_at: string;
  rollouts: number;
  signature_status: string;
  status: string;
  version: string;
}

export interface ReleaseArtifact {
  arch: string;
  key_id?: string;
  manifest?: string;
  os: string;
  sha256: string;
  signature?: string;
  size: number;
  url: string;
}

export interface ReleaseCreate {
  channel: string;
  manifest: ReleaseManifest | null;
  manifest_signature: string;
  min_protocol: number | null;
  notes: string;
  released_at: string | null;
  version: string;
}

export interface ReleaseManifest {
  artifacts: ReleaseArtifact[];
}

export interface ReleasePatch {
  channel: string | null;
  manifest: ReleaseManifest | null;
  manifest_signature: string | null;
  min_protocol: number | null;
  notes: string | null;
  released_at: string | null;
  status: string | null;
}

export interface Replay {
  at: string;
  globe: GlobeData;
  snapshot_at: string | null;
  stats: OverviewStats;
}

export interface Report {
  contact: string;
  created_at: string;
  handled_by: string | null;
  handler_name: string | null;
  id: string;
  kind: string;
  message: string;
  resolution: string;
  status: string;
  subject: string;
  updated_at: string;
}

export interface ReportPatch {
  resolution: string | null;
  status: string | null;
}

export interface ReportReceipt {
  id: string;
  status: string;
}

export interface ReportRequest {
  contact: string;
  kind: string;
  message: string;
  subject: string;
}

export interface RetentionChange {
  from_days: number;
  key: string;
  table: string;
  to_days: number;
}

export interface RetentionPatch {
  "retention.agg_1d_days": number | null;
  "retention.agg_1h_days": number | null;
  "retention.agg_1m_days": number | null;
  "retention.agg_5m_days": number | null;
  "retention.agg_node_1h_days": number | null;
  "retention.audit_log_days": number | null;
  "retention.node_metrics_days": number | null;
  "retention.raw_days": number | null;
  "retention.routing_raw_days": number | null;
  "retention.traceroute_days": number | null;
}

export interface RetentionResult {
  changed: RetentionChange[];
  notes: string[];
  retention: RetentionSetting[];
}

export interface RetentionSetting {
  applied_days: number | null;
  days: number;
  default_days: number;
  key: string;
  max_days: number;
  min_days: number;
  stored: boolean;
  table: string;
  updated_at: string | null;
  updated_by: string | null;
}

export interface RoleInfo {
  permissions: string[];
  rank: number;
  requires_mfa: boolean;
  role: string;
}

export interface Rollout {
  created_at: string;
  created_by: string | null;
  finished_at: string | null;
  group_id: string | null;
  group_missing: boolean;
  group_name: string | null;
  id: string;
  max_failure_pct: number;
  percent: number;
  release_channel: string;
  release_id: string;
  release_version: string;
  started_at: string | null;
  stats: Record<string, unknown>;
  status: string;
}

export interface RolloutCreate {
  group_id: string | null;
  max_failure_pct: number | null;
  percent: number | null;
  release_id: string;
  status: string;
}

export interface RolloutPatch {
  max_failure_pct: number | null;
  percent: number | null;
  status: string | null;
}

export interface RoutingEventSummary {
  at: string;
  country: string | null;
  kind: string;
  origin_asn: number | null;
  origin_name: string | null;
  peers_seen: number;
  prefix: string | null;
  previous_origin_asn: number | null;
  rpki: string;
  severity: string;
  summary: string;
  summary_text?: LocalizedText | null;
  suspected: boolean;
}

export interface Rule {
  channel_id: string;
  cooldown_sec: number;
  created_at: string;
  digest: string;
  enabled: boolean;
  filter: RuleFilter;
  id: string;
  name: string;
  updated_at: string;
}

export interface RuleCreate {
  channel_id: string;
  cooldown_sec: number | null;
  digest: string;
  enabled: boolean | null;
  filter: unknown;
  name: string;
}

export interface RuleFilter {
  asns: number[];
  categories: string[];
  countries: string[];
  events: string[];
  min_severity: string | null;
  providers: string[];
}

export interface RulePatch {
  channel_id: string | null;
  cooldown_sec: number | null;
  digest: string | null;
  enabled: boolean | null;
  filter: unknown;
  name: string | null;
}

export interface SavedView {
  created_at: string;
  id: string;
  name: string;
  own: boolean;
  owner_name: string;
  query: Record<string, unknown>;
  scope: string;
  shared: boolean;
}

export interface SavedViewCreate {
  name: string;
  query: unknown;
  scope: string;
  shared: boolean;
}

export interface SavedViewPatch {
  name: string | null;
  query: unknown;
  shared: boolean | null;
}

export interface SchedulerRun {
  assignments_added: number;
  assignments_removed: number;
  assignments_total: number;
  finished_at: string | null;
  id: string;
  nodes_considered: number;
  rate_limited: number;
  started_at: string;
  status: string;
  targets_considered: number;
  trigger: string;
}

export interface SchedulerRunStarted {
  run_id: string;
}

export interface SchedulerStatus {
  assignments_by_bucket: Record<string, number>;
  assignments_by_type: Record<string, number>;
  bucket_shares: Record<string, number>;
  emergency_stop: boolean;
  enabled: boolean;
  last_runs: SchedulerRun[];
  node_load: NodeLoad[];
}

export interface ScoreBucket {
  from: number;
  nodes: number;
  to: number;
}

export interface SearchResponse {
  query: string;
  results: SearchResult[];
}

export interface SearchResult {
  href: string;
  id: string;
  kind: string;
  subtitle: string;
  title: string;
}

export interface Series {
  key: string;
  label: string;
  points: Point[];
  unit: string;
}

export interface ServerInstance {
  components: string[];
  instance: string;
  last_report_at: string | null;
  self: boolean;
  silent_since: string | null;
  state: string;
}

export interface ServerUpdateJob {
  backup: string | null;
  finished_at: string | null;
  from_version: string | null;
  id: string;
  log_tail: string[];
  message: string;
  reason: string | null;
  requested_at: string | null;
  rolled_back: boolean;
  started_at: string | null;
  state: string;
  updated_at: string;
  version: string;
}

export interface ServerUpdateRelease {
  html_url: string;
  notes: string;
  notes_truncated: boolean;
  published_at: string | null;
  verified: boolean;
  version: string;
}

export interface ServerUpdateRequest {
  version: string;
}

export interface ServerUpdateStatus {
  available: ServerUpdateRelease | null;
  blocked_reason: string | null;
  can_request: boolean;
  check_error: string | null;
  checked_at: string | null;
  enabled: boolean;
  history: ServerUpdateJob[];
  host_version: string | null;
  installed_version: string;
  job: ServerUpdateJob | null;
  update_available: boolean;
  updater_heartbeat_at: string | null;
  updater_installed: boolean;
}

export interface SessionInfo {
  expires_at: string;
  mfa_setup_required?: boolean;
  mfa_verified: boolean;
  password_change_required?: boolean;
  permissions: string[];
  user: SessionUser;
}

export interface SessionUser {
  display_name: string;
  email: string;
  id: string;
  locale: string;
  mfa_enabled: boolean;
  role: string;
}

export interface SessionView {
  created_at: string;
  current: boolean;
  expires_at: string;
  id: string;
  ip: string | null;
  last_seen_at: string;
  mfa_verified: boolean;
  scope: string;
  user_agent: string;
}

export interface Setting {
  affects_plans: boolean;
  default: unknown;
  description: string;
  editable: boolean;
  key: string;
  read_only_reason: string;
  type: string;
  updated_at: string | null;
  updated_by: string | null;
  value: unknown;
}

export interface SiteAgent {
  channels: string[];
  image: string;
  install_ps1_url: string;
  install_script_url: string;
  latest_version: string | null;
}

export interface SiteBrand {
  name: string;
  tagline: string;
}

export interface SiteFeatures {
  accounts: boolean;
  demo_mode: boolean;
  public_registration: boolean;
}

export interface SiteMeta {
  agent: SiteAgent;
  attributions: SourceRef[];
  brand: SiteBrand;
  features: SiteFeatures;
  urls: SiteURLs;
}

export interface SiteURLs {
  admin: string;
  agent: string;
  api: string;
  docs: string;
  public: string;
  repository: string;
}

export interface SourceCredential {
  applies: string;
  env: string;
  env_set: boolean;
  help_url: string;
  hint: string | null;
  key: string;
  label: string;
  origin: string;
  required: boolean;
  secret: boolean;
  set: boolean;
  source_id: string;
  unreadable: boolean;
  updated_at: string | null;
  updated_by: IDName | null;
  value: string | null;
}

export interface SourceCredentialChange {
  credential: SourceCredential;
  sync_started: boolean;
}

export interface SourceCredentialInput {
  value: string;
}

export interface SourceRef {
  id: string;
  license: string;
  name: string;
  url: string;
}

export interface Status {
  observed: OverviewObserved;
  platform: OverviewPlatform;
}

export interface StatusResponse {
  status: string;
}

export interface Storage {
  clickhouse: ClickHouseStorage;
  notes: string[];
  postgres: PostgresStorage;
  retention: RetentionSetting[];
}

export interface StorageDay {
  bytes_on_disk: number;
  day: string;
  rows: number;
}

export interface SybilEvidence {
  asn: number | null;
  fingerprint: string | null;
  from: string | null;
  indicator: string;
  members: string[];
  pairs: SybilPair[];
  prefix: string | null;
  to: string | null;
}

export interface SybilGroup {
  evaluated_at: string;
  evidence: SybilEvidence[];
  flag: string;
  id: string;
  indicators: string[];
  members: SybilMember[];
  score: number;
  trusted_members: number;
}

export interface SybilMember {
  asn: number | null;
  country: string | null;
  display_name: string;
  health: string;
  id: string;
  name: string;
  ownership: string;
  status: string;
  trust_level: string;
  trust_score: number;
}

export interface SybilPair {
  a: string;
  b: string;
  offline_jaccard: number | null;
  offline_periods: number;
  start_occasions: number;
}

export interface SystemHealth {
  commit: string;
  components: HealthComponent[];
  instances: ServerInstance[];
  started_at: string;
  state: string;
  version: string;
}

export interface TOTPSetup {
  provisioning_uri: string;
  secret: string;
}

export interface TargetDetail {
  anycast: boolean;
  approval_basis: string;
  asn: number | null;
  asns_reporting: number;
  by_ip_version: IPVersionStat[];
  by_protocol: ProtocolStat[];
  by_region: TargetRegionStat[];
  category: string;
  country: string | null;
  description: string;
  errors: ErrorClassCount[];
  host_display: string;
  incidents: IncidentSummary[];
  ip_versions: number[];
  loss_pct: number | null;
  measurements: number;
  median_latency_ms: number | null;
  name: string;
  nodes_reporting: number;
  operator: string | null;
  p95_latency_ms: number | null;
  protocols: string[];
  provider: string | null;
  slug: string;
  source: SourceRef | null;
  state: string;
  success_rate: number | null;
  success_rate_change_24h: number | null;
  target_id: string;
}

export interface TargetEntityRef {
  id: string;
  kind: string;
  name: string;
}

export interface TargetHistoryEntry {
  action: string;
  actor: IDLabel | null;
  at: string;
  details: Record<string, unknown>;
  id: string;
  note: string;
  source: string;
}

export interface TargetInput {
  anycast?: boolean;
  approval_basis?: string;
  approval_note?: string;
  asn?: number | null;
  category: string;
  city?: string;
  country?: string | null;
  enabled?: boolean;
  entity_id?: string | null;
  host: string;
  ip_version?: number;
  is_anchor?: boolean;
  latitude?: number | null;
  longitude?: number | null;
  max_nodes?: number;
  max_requests_per_min?: number;
  measurement_config?: Record<string, unknown>;
  min_nodes?: number;
  name: string;
  ports?: number[];
  priority?: number;
  protocols: string[];
  provider_id?: string | null;
  scope?: string;
  slug?: string;
  source_url?: string;
  tags?: string[];
}

export interface TargetMerge {
  source_id: string;
  target_id: string;
}

export interface TargetNode {
  asn: number | null;
  assignment_id: string;
  bucket: string;
  country: string | null;
  distance_km: number | null;
  interval_sec: number;
  ip_version: number;
  measurement_type: string;
  network_type: string;
  node: IDName;
  plan: IDName;
  score: number;
  status: string;
}

export interface TargetOverBudget {
  budget_per_min: number;
  name: string;
  requested_per_min: number;
  target_id: string;
}

export interface TargetRegionStat {
  continent: string;
  country: string | null;
  median_latency_ms: number | null;
  nodes: number;
  success_rate: number | null;
}

export interface TargetReview {
  action: string;
  approval_basis?: string;
  note: string;
}

export interface TargetSelector {
  categories?: string[];
  countries?: string[];
  tags?: string[];
  target_ids?: string[];
}

export interface TargetSourceRef {
  id: string;
  license: string;
  name: string;
  url: string;
}

export interface TargetStats {
  asns_reporting: number;
  category: string;
  host_display: string;
  ip_versions: number[];
  loss_pct: number | null;
  measurements: number;
  median_latency_ms: number | null;
  name: string;
  nodes_reporting: number;
  p95_latency_ms: number | null;
  protocols: string[];
  provider: string | null;
  slug: string;
  state: string;
  success_rate: number | null;
  success_rate_change_24h: number | null;
  target_id: string;
}

export interface TargetUnderObserved {
  name: string;
  nodes: number;
  target_id: string;
  wanted: number;
}

export interface TargetValidation {
  checked_at: string;
  detail: string;
  status: string;
}

export interface TimeseriesResponse {
  annotations: Annotation[];
  range: string;
  resolution: string;
  series: Series[];
}

export interface TokenRequest {
  token: string;
}

export interface Trust {
  asn_concentration: Concentration[];
  levels: TrustLevelCount[];
  newest_score_at: string | null;
  owner_concentration: Concentration[];
  score_histogram: ScoreBucket[];
  shared_prefixes: PrefixCluster[];
  sybil_groups: SybilGroup[];
  thresholds: TrustThresholds;
}

export interface TrustLevelCount {
  level: string;
  nodes: number;
}

export interface TrustThresholds {
  concentration_min_nodes: number;
  concentration_min_share: number;
  shared_prefix_min_nodes: number;
}

export interface UnderrepresentedCountry {
  code: string;
  nodes: number;
  wanted: number;
}

export interface UpdateChannelRequest {
  config: ChannelConfig | null;
  enabled: boolean | null;
  kind: string | null;
  name: string | null;
}

export interface UpdateRuleRequest {
  channel_id: string | null;
  cooldown_sec: number | null;
  digest: string | null;
  enabled: boolean | null;
  filter: RuleFilter | null;
  name: string | null;
}

export interface User {
  created_at: string;
  deletion_scheduled_at: string | null;
  display_name: string;
  email: string;
  email_verified: boolean;
  has_password: boolean;
  id: string;
  last_login_at: string | null;
  locale: string;
  locked_until: string | null;
  mfa_enabled: boolean;
  must_change_password: boolean;
  role: string;
  status: string;
  updated_at: string;
}

export interface UserCreate {
  display_name: string;
  email: string;
  locale: string;
  role: string;
}

export interface UserDetail {
  active_sessions: number;
  api_keys: number;
  created_at: string;
  deletion_scheduled_at: string | null;
  display_name: string;
  email: string;
  email_verified: boolean;
  has_password: boolean;
  id: string;
  last_login_at: string | null;
  locale: string;
  locked_until: string | null;
  mfa_enabled: boolean;
  must_change_password: boolean;
  owned_nodes: number;
  role: string;
  status: string;
  updated_at: string;
}

export interface UserPatch {
  display_name: string | null;
  locale: string | null;
  role: string | null;
  status: string | null;
}

export interface UserSavedView {
  created_at: string;
  id: string;
  name: string;
  query: Record<string, unknown>;
  scope: string;
  updated_at: string;
}

export interface UserSavedViewCreate {
  name: string;
  query: unknown;
  scope: string;
}

export interface UserSavedViewPatch {
  name?: string | null;
  query?: unknown;
}

export interface VerifyChannelResult {
  channel: Channel;
  error: string;
  method: string;
  sent: boolean;
}

export interface WatchlistCreate {
  expected_origins: number[];
  label: string;
  prefix: string;
}

export interface WatchlistEntry {
  created_at: string;
  entity_id: string;
  entity_type: string;
  expected_origins: number[];
  id: string;
  label: string;
  origin: string;
  prefix: string;
  updated_at: string;
}

export interface WatchlistPatch {
  expected_origins: number[] | null;
  label: string | null;
  prefix: string | null;
}

/** Response data of every operation, keyed by "METHOD path". void: no body (204). string: not JSON. */
export interface OperationResponses {
  "GET /api/admin/v1/account-deletions": PendingDeletion[];
  "POST /api/admin/v1/account-deletions/{id}/cancel": void;
  "POST /api/admin/v1/account-deletions/{id}/execute": AccountDeletionExecuted;
  "GET /api/admin/v1/anomalies": Anomaly[];
  "GET /api/admin/v1/api-keys": AdminAPIKey[];
  "POST /api/admin/v1/api-keys": CreatedAPIKey;
  "DELETE /api/admin/v1/api-keys/{id}": void;
  "POST /api/admin/v1/api-keys/{id}/rotate": CreatedAPIKey;
  "GET /api/admin/v1/assignments": Assignment[];
  "GET /api/admin/v1/audit-logs": AuditLog[];
  "POST /api/admin/v1/auth/login": SessionInfo;
  "POST /api/admin/v1/auth/logout": void;
  "GET /api/admin/v1/auth/mfa": MFAStatus;
  "POST /api/admin/v1/auth/mfa/disable": SessionInfo;
  "POST /api/admin/v1/auth/mfa/enable": MFAEnabledResponse;
  "POST /api/admin/v1/auth/mfa/passkey/begin": PasskeyOptions;
  "POST /api/admin/v1/auth/mfa/passkey/verify": SessionInfo;
  "POST /api/admin/v1/auth/mfa/recovery-codes": RecoveryCodesResponse;
  "POST /api/admin/v1/auth/mfa/setup": TOTPSetup;
  "POST /api/admin/v1/auth/mfa/verify": SessionInfo;
  "GET /api/admin/v1/auth/passkeys": Passkey[];
  "POST /api/admin/v1/auth/passkeys/login/begin": PasskeyOptions;
  "POST /api/admin/v1/auth/passkeys/login/finish": SessionInfo;
  "POST /api/admin/v1/auth/passkeys/register/begin": PasskeyOptions;
  "POST /api/admin/v1/auth/passkeys/register/finish": PasskeyRegistered;
  "DELETE /api/admin/v1/auth/passkeys/{id}": void;
  "PATCH /api/admin/v1/auth/passkeys/{id}": Passkey;
  "POST /api/admin/v1/auth/password/change": SessionInfo;
  "GET /api/admin/v1/auth/sessions": SessionView[];
  "DELETE /api/admin/v1/auth/sessions/{id}": void;
  "GET /api/admin/v1/blocklist": BlocklistEntry[];
  "POST /api/admin/v1/blocklist": BlocklistResult;
  "DELETE /api/admin/v1/blocklist/{id}": void;
  "PATCH /api/admin/v1/blocklist/{id}": BlocklistResult;
  "POST /api/admin/v1/blocklist/{id}/erase-measurements": MeasurementErasure;
  "GET /api/admin/v1/campaigns": Campaign[];
  "POST /api/admin/v1/campaigns": Campaign;
  "DELETE /api/admin/v1/campaigns/{id}": void;
  "GET /api/admin/v1/campaigns/{id}": Campaign;
  "PATCH /api/admin/v1/campaigns/{id}": Campaign;
  "GET /api/admin/v1/correlation": Correlation;
  "GET /api/admin/v1/coverage": CoverageReport;
  "GET /api/admin/v1/discovery/credentials": SourceCredential[];
  "GET /api/admin/v1/discovery/runs": DiscoveryRun[];
  "GET /api/admin/v1/discovery/sources": DiscoverySource[];
  "PATCH /api/admin/v1/discovery/sources/{id}": DiscoverySource;
  "DELETE /api/admin/v1/discovery/sources/{id}/credentials/{key}": void;
  "PUT /api/admin/v1/discovery/sources/{id}/credentials/{key}": SourceCredentialChange;
  "POST /api/admin/v1/discovery/sources/{id}/sync": DiscoverySyncStarted;
  "GET /api/admin/v1/enrollment-tokens": EnrollmentToken[];
  "POST /api/admin/v1/enrollment-tokens": EnrollmentTokenCreated;
  "DELETE /api/admin/v1/enrollment-tokens/{id}": void;
  "GET /api/admin/v1/entities": Entity[];
  "GET /api/admin/v1/erasures": MeasurementErasure[];
  "GET /api/admin/v1/erasures/{id}": MeasurementErasure;
  "GET /api/admin/v1/external-status": ExternalStatusEvent[];
  "GET /api/admin/v1/geo/cities": GeoCity[];
  "GET /api/admin/v1/incidents": AdminIncident[];
  "POST /api/admin/v1/incidents": AdminIncident;
  "GET /api/admin/v1/incidents/{id}": AdminIncidentDetail;
  "PATCH /api/admin/v1/incidents/{id}": AdminIncident;
  "POST /api/admin/v1/incidents/{id}/events": AdminIncidentEvent;
  "GET /api/admin/v1/jobs": Job[];
  "POST /api/admin/v1/jobs": Job[];
  "POST /api/admin/v1/jobs/{id}/cancel": Job;
  "GET /api/admin/v1/logs": Logs;
  "GET /api/admin/v1/measurements": MeasurementRow[];
  "GET /api/admin/v1/networks": AdminapiNetworkSummary[];
  "GET /api/admin/v1/node-groups": NodeGroup[];
  "POST /api/admin/v1/node-groups": NodeGroup;
  "POST /api/admin/v1/node-groups/preview": NodeGroupPreview;
  "DELETE /api/admin/v1/node-groups/{id}": void;
  "GET /api/admin/v1/node-groups/{id}": NodeGroup;
  "PATCH /api/admin/v1/node-groups/{id}": NodeGroup;
  "GET /api/admin/v1/node-groups/{id}/members": AdminNode[];
  "GET /api/admin/v1/nodes": AdminNode[];
  "POST /api/admin/v1/nodes/bulk": NodeBulkResult;
  "GET /api/admin/v1/nodes/export.csv": string;
  "GET /api/admin/v1/nodes/{id}": AdminNodeDetail;
  "POST /api/admin/v1/nodes/{id}/actions": NodeActionResult;
  "GET /api/admin/v1/nodes/{id}/assignments": NodeAssignment[];
  "GET /api/admin/v1/nodes/{id}/commands": NodeCommand[];
  "POST /api/admin/v1/nodes/{id}/erase-measurements": MeasurementErasure;
  "GET /api/admin/v1/nodes/{id}/events": NodeEvent[];
  "GET /api/admin/v1/nodes/{id}/explain": NodeExplanation;
  "GET /api/admin/v1/nodes/{id}/locations": NodeLocationObservation[];
  "GET /api/admin/v1/nodes/{id}/measurements": MeasurementRow[];
  "GET /api/admin/v1/nodes/{id}/metrics": TimeseriesResponse;
  "GET /api/admin/v1/nodes/{id}/networks": NodeNetworkObservation[];
  "GET /api/admin/v1/notifications/channels": ManageChannel[];
  "POST /api/admin/v1/notifications/channels": ManageChannel;
  "DELETE /api/admin/v1/notifications/channels/{id}": void;
  "PATCH /api/admin/v1/notifications/channels/{id}": ManageChannel;
  "POST /api/admin/v1/notifications/channels/{id}/test": ChannelTestResult;
  "GET /api/admin/v1/notifications/deliveries": Delivery[];
  "GET /api/admin/v1/notifications/rules": ManageRule[];
  "POST /api/admin/v1/notifications/rules": ManageRule;
  "DELETE /api/admin/v1/notifications/rules/{id}": void;
  "PATCH /api/admin/v1/notifications/rules/{id}": ManageRule;
  "GET /api/admin/v1/operator-tokens": OperatorToken[];
  "POST /api/admin/v1/operator-tokens": CreatedOperatorToken;
  "DELETE /api/admin/v1/operator-tokens/{id}": void;
  "GET /api/admin/v1/organizations": AdminOrganization[];
  "DELETE /api/admin/v1/organizations/{id}": void;
  "GET /api/admin/v1/organizations/{id}": AdminOrganizationDetail;
  "PATCH /api/admin/v1/organizations/{id}": AdminOrganization;
  "GET /api/admin/v1/overview": AdminOverview;
  "GET /api/admin/v1/pipeline": Pipeline;
  "GET /api/admin/v1/plans": MeasurementPlan[];
  "POST /api/admin/v1/plans": MeasurementPlan;
  "POST /api/admin/v1/plans/simulate": PlanSimulation;
  "DELETE /api/admin/v1/plans/{id}": void;
  "GET /api/admin/v1/plans/{id}": MeasurementPlan;
  "PATCH /api/admin/v1/plans/{id}": MeasurementPlan;
  "POST /api/admin/v1/plans/{id}/activate": MeasurementPlan;
  "POST /api/admin/v1/plans/{id}/pause": MeasurementPlan;
  "GET /api/admin/v1/policies": NodePolicy[];
  "POST /api/admin/v1/policies": NodePolicy;
  "DELETE /api/admin/v1/policies/{id}": void;
  "GET /api/admin/v1/policies/{id}": NodePolicy;
  "PATCH /api/admin/v1/policies/{id}": NodePolicy;
  "GET /api/admin/v1/providers": Provider[];
  "POST /api/admin/v1/providers": Provider;
  "DELETE /api/admin/v1/providers/{id}": void;
  "GET /api/admin/v1/providers/{id}": Provider;
  "PATCH /api/admin/v1/providers/{id}": Provider;
  "GET /api/admin/v1/queues": QueueInfo[];
  "GET /api/admin/v1/regions": RegionSummary[];
  "GET /api/admin/v1/registrations": Registrations;
  "GET /api/admin/v1/releases": Release[];
  "POST /api/admin/v1/releases": Release;
  "DELETE /api/admin/v1/releases/{id}": void;
  "GET /api/admin/v1/releases/{id}": Release;
  "PATCH /api/admin/v1/releases/{id}": Release;
  "GET /api/admin/v1/reports": Report[];
  "PATCH /api/admin/v1/reports/{id}": Report;
  "GET /api/admin/v1/roles": RoleInfo[];
  "GET /api/admin/v1/rollouts": Rollout[];
  "POST /api/admin/v1/rollouts": Rollout;
  "DELETE /api/admin/v1/rollouts/{id}": void;
  "GET /api/admin/v1/rollouts/{id}": Rollout;
  "PATCH /api/admin/v1/rollouts/{id}": Rollout;
  "GET /api/admin/v1/routing/events": AdminRoutingEvent[];
  "GET /api/admin/v1/routing/watchlist": WatchlistEntry[];
  "POST /api/admin/v1/routing/watchlist": WatchlistEntry;
  "DELETE /api/admin/v1/routing/watchlist/{id}": void;
  "GET /api/admin/v1/routing/watchlist/{id}": WatchlistEntry;
  "PATCH /api/admin/v1/routing/watchlist/{id}": WatchlistEntry;
  "GET /api/admin/v1/saved-views": SavedView[];
  "POST /api/admin/v1/saved-views": SavedView;
  "DELETE /api/admin/v1/saved-views/{id}": void;
  "PATCH /api/admin/v1/saved-views/{id}": SavedView;
  "GET /api/admin/v1/scheduler": SchedulerStatus;
  "POST /api/admin/v1/scheduler/emergency-stop": SchedulerStatus;
  "POST /api/admin/v1/scheduler/resume": SchedulerStatus;
  "POST /api/admin/v1/scheduler/run": SchedulerRunStarted;
  "GET /api/admin/v1/search": SearchResponse;
  "GET /api/admin/v1/session": SessionInfo;
  "GET /api/admin/v1/settings": Setting[];
  "PATCH /api/admin/v1/settings": Setting[];
  "GET /api/admin/v1/storage": Storage;
  "PATCH /api/admin/v1/storage/retention": RetentionResult;
  "GET /api/admin/v1/stream": string;
  "GET /api/admin/v1/system/health": SystemHealth;
  "POST /api/admin/v1/system/instances/{instance}/retire": ServerInstance;
  "GET /api/admin/v1/system/update": ServerUpdateStatus;
  "POST /api/admin/v1/system/update": ServerUpdateJob;
  "GET /api/admin/v1/targets": AdminTarget[];
  "POST /api/admin/v1/targets": AdminTarget;
  "POST /api/admin/v1/targets/merge": AdminTarget;
  "GET /api/admin/v1/targets/pending": AdminTarget[];
  "DELETE /api/admin/v1/targets/{id}": void;
  "GET /api/admin/v1/targets/{id}": AdminTarget;
  "PATCH /api/admin/v1/targets/{id}": AdminTarget;
  "GET /api/admin/v1/targets/{id}/history": TargetHistoryEntry[];
  "GET /api/admin/v1/targets/{id}/nodes": TargetNode[];
  "POST /api/admin/v1/targets/{id}/review": AdminTarget;
  "POST /api/admin/v1/targets/{id}/validate": TargetValidation;
  "GET /api/admin/v1/trust": Trust;
  "GET /api/admin/v1/users": User[];
  "POST /api/admin/v1/users": User;
  "DELETE /api/admin/v1/users/{id}": void;
  "GET /api/admin/v1/users/{id}": UserDetail;
  "PATCH /api/admin/v1/users/{id}": User;
  "POST /api/admin/v1/users/{id}/reset-mfa": void;
  "POST /api/admin/v1/users/{id}/revoke-sessions": void;
  "POST /api/admin/v1/users/{id}/send-password-reset": void;
  "POST /api/v1/account/deletion/cancel": DeletionStatus;
  "GET /api/v1/anchors": GlobePoint[];
  "POST /api/v1/auth/login": SessionInfo;
  "POST /api/v1/auth/logout": void;
  "GET /api/v1/auth/mfa": MFAStatus;
  "POST /api/v1/auth/mfa/disable": SessionInfo;
  "POST /api/v1/auth/mfa/enable": MFAEnabledResponse;
  "POST /api/v1/auth/mfa/passkey/begin": PasskeyOptions;
  "POST /api/v1/auth/mfa/passkey/verify": SessionInfo;
  "POST /api/v1/auth/mfa/recovery-codes": RecoveryCodesResponse;
  "POST /api/v1/auth/mfa/setup": TOTPSetup;
  "POST /api/v1/auth/mfa/verify": SessionInfo;
  "GET /api/v1/auth/passkeys": Passkey[];
  "POST /api/v1/auth/passkeys/login/begin": PasskeyOptions;
  "POST /api/v1/auth/passkeys/login/finish": SessionInfo;
  "POST /api/v1/auth/passkeys/register/begin": PasskeyOptions;
  "POST /api/v1/auth/passkeys/register/finish": PasskeyRegistered;
  "DELETE /api/v1/auth/passkeys/{id}": void;
  "PATCH /api/v1/auth/passkeys/{id}": Passkey;
  "POST /api/v1/auth/password/change": SessionInfo;
  "POST /api/v1/auth/password/forgot": StatusResponse;
  "POST /api/v1/auth/password/reset": void;
  "POST /api/v1/auth/register": StatusResponse;
  "GET /api/v1/auth/sessions": SessionView[];
  "DELETE /api/v1/auth/sessions/{id}": void;
  "POST /api/v1/auth/verify-email": void;
  "GET /api/v1/cloud": CloudProvider[];
  "GET /api/v1/countries": CountrySummary[];
  "GET /api/v1/countries/{code}": CountryDetail;
  "GET /api/v1/coverage": CoverageReport;
  "GET /api/v1/dns": TargetStats[];
  "GET /api/v1/dns/{slug}": TargetDetail;
  "GET /api/v1/globe": GlobeData;
  "GET /api/v1/incidents": IncidentSummary[];
  "GET /api/v1/incidents.rss": string;
  "GET /api/v1/incidents/{id}": IncidentDetail;
  "GET /api/v1/ixps": RegistryEntity[];
  "GET /api/v1/ixps/{slug}": RegistryEntity;
  "GET /api/v1/latency-matrix": LatencyMatrix;
  "DELETE /api/v1/me": AccountDeletionResult;
  "GET /api/v1/me": SessionInfo;
  "GET /api/v1/me/api-keys": APIKey[];
  "POST /api/v1/me/api-keys": CreatedAPIKey;
  "DELETE /api/v1/me/api-keys/{id}": void;
  "POST /api/v1/me/api-keys/{id}/rotate": CreatedAPIKey;
  "GET /api/v1/me/deletion": AccountDeletionOptions;
  "POST /api/v1/me/deletion/code": DeletionStatus;
  "GET /api/v1/me/erasures": MeasurementErasure[];
  "GET /api/v1/me/export": Export;
  "POST /api/v1/me/nodes/{id}/erase-measurements": MeasurementErasure;
  "GET /api/v1/me/notifications/channels": Channel[];
  "POST /api/v1/me/notifications/channels": Channel;
  "DELETE /api/v1/me/notifications/channels/{id}": void;
  "PATCH /api/v1/me/notifications/channels/{id}": Channel;
  "POST /api/v1/me/notifications/channels/{id}/confirm": Channel;
  "POST /api/v1/me/notifications/channels/{id}/verify": VerifyChannelResult;
  "GET /api/v1/me/notifications/rules": Rule[];
  "POST /api/v1/me/notifications/rules": Rule;
  "DELETE /api/v1/me/notifications/rules/{id}": void;
  "PATCH /api/v1/me/notifications/rules/{id}": Rule;
  "GET /api/v1/me/organization-invitations": MyInvitation[];
  "POST /api/v1/me/organization-invitations/{id}/accept": Organization;
  "POST /api/v1/me/organization-invitations/{id}/decline": void;
  "GET /api/v1/me/organizations": Organization[];
  "POST /api/v1/me/organizations": Organization;
  "DELETE /api/v1/me/organizations/{id}": void;
  "GET /api/v1/me/organizations/{id}": OrganizationDetail;
  "PATCH /api/v1/me/organizations/{id}": Organization;
  "GET /api/v1/me/organizations/{id}/enrollment-tokens": OrganizationToken[];
  "POST /api/v1/me/organizations/{id}/enrollment-tokens": OrganizationTokenCreated;
  "DELETE /api/v1/me/organizations/{id}/enrollment-tokens/{token_id}": void;
  "POST /api/v1/me/organizations/{id}/invitations": OrganizationInvitation;
  "DELETE /api/v1/me/organizations/{id}/invitations/{invitation_id}": void;
  "POST /api/v1/me/organizations/{id}/leave": void;
  "DELETE /api/v1/me/organizations/{id}/members/{user_id}": void;
  "PATCH /api/v1/me/organizations/{id}/members/{user_id}": OrganizationMember;
  "GET /api/v1/me/organizations/{id}/nodes": OrganizationNode[];
  "DELETE /api/v1/me/organizations/{id}/nodes/{node_id}": void;
  "POST /api/v1/me/organizations/{id}/transfer": Organization;
  "GET /api/v1/me/saved-views": UserSavedView[];
  "POST /api/v1/me/saved-views": UserSavedView;
  "DELETE /api/v1/me/saved-views/{id}": void;
  "PATCH /api/v1/me/saved-views/{id}": UserSavedView;
  "GET /api/v1/measurements": ExploreResult;
  "GET /api/v1/meta": SiteMeta;
  "GET /api/v1/networks": NetworkSummary[];
  "GET /api/v1/networks/{asn}": NetworkDetail;
  "GET /api/v1/openapi.json": unknown;
  "GET /api/v1/organizations": PublicOrganization[];
  "GET /api/v1/organizations/{slug}": PublicOrganization;
  "GET /api/v1/overview": Overview;
  "GET /api/v1/probes": ProbeCell[];
  "GET /api/v1/replay": Replay;
  "POST /api/v1/reports": ReportReceipt;
  "GET /api/v1/routing/events": RoutingEventSummary[];
  "GET /api/v1/routing/stats": TimeseriesResponse;
  "GET /api/v1/services": TargetStats[];
  "GET /api/v1/status": Status;
  "GET /api/v1/stream": string;
  "GET /api/v1/targets/{slug}": TargetDetail;
  "GET /api/v1/timeseries/{metric}": TimeseriesResponse;
}

/** Request body of every operation that takes one. */
export interface OperationBodies {
  "POST /api/admin/v1/api-keys": APIKeyCreate;
  "POST /api/admin/v1/auth/login": LoginRequest;
  "POST /api/admin/v1/auth/mfa/disable": MFADisableRequest;
  "POST /api/admin/v1/auth/mfa/enable": CodeRequest;
  "POST /api/admin/v1/auth/mfa/passkey/verify": PasskeyAssertion;
  "POST /api/admin/v1/auth/mfa/recovery-codes": RecoveryCodesRequest;
  "POST /api/admin/v1/auth/mfa/verify": CodeRequest;
  "POST /api/admin/v1/auth/passkeys/login/finish": PasskeyAssertion;
  "POST /api/admin/v1/auth/passkeys/register/begin": PasskeyRegisterBegin;
  "POST /api/admin/v1/auth/passkeys/register/finish": PasskeyRegisterFinish;
  "DELETE /api/admin/v1/auth/passkeys/{id}": PasskeyDelete;
  "PATCH /api/admin/v1/auth/passkeys/{id}": PasskeyRename;
  "POST /api/admin/v1/auth/password/change": PasswordChangeRequest;
  "POST /api/admin/v1/blocklist": BlocklistInput;
  "PATCH /api/admin/v1/blocklist/{id}": BlocklistInput;
  "POST /api/admin/v1/campaigns": CampaignInput;
  "PATCH /api/admin/v1/campaigns/{id}": CampaignInput;
  "PATCH /api/admin/v1/discovery/sources/{id}": DiscoverySourceUpdate;
  "PUT /api/admin/v1/discovery/sources/{id}/credentials/{key}": SourceCredentialInput;
  "POST /api/admin/v1/enrollment-tokens": EnrollmentTokenInput;
  "POST /api/admin/v1/incidents": IncidentCreate;
  "PATCH /api/admin/v1/incidents/{id}": IncidentPatch;
  "POST /api/admin/v1/incidents/{id}/events": IncidentEventCreate;
  "POST /api/admin/v1/jobs": JobCreate;
  "POST /api/admin/v1/node-groups": NodeGroupInput;
  "POST /api/admin/v1/node-groups/preview": NodeGroupPreviewRequest;
  "PATCH /api/admin/v1/node-groups/{id}": NodeGroupPatch;
  "POST /api/admin/v1/nodes/bulk": NodeBulkRequest;
  "POST /api/admin/v1/nodes/{id}/actions": NodeActionRequest;
  "POST /api/admin/v1/notifications/channels": ChannelCreate;
  "PATCH /api/admin/v1/notifications/channels/{id}": ChannelPatch;
  "POST /api/admin/v1/notifications/rules": RuleCreate;
  "PATCH /api/admin/v1/notifications/rules/{id}": RulePatch;
  "POST /api/admin/v1/operator-tokens": OperatorTokenCreate;
  "DELETE /api/admin/v1/organizations/{id}": AdminOrganizationDelete;
  "PATCH /api/admin/v1/organizations/{id}": AdminOrganizationPatch;
  "POST /api/admin/v1/plans": PlanInput;
  "POST /api/admin/v1/plans/simulate": PlanInput;
  "PATCH /api/admin/v1/plans/{id}": PlanInput;
  "POST /api/admin/v1/policies": NodePolicyInput;
  "PATCH /api/admin/v1/policies/{id}": NodePolicyPatch;
  "POST /api/admin/v1/providers": ProviderInput;
  "PATCH /api/admin/v1/providers/{id}": ProviderInput;
  "POST /api/admin/v1/releases": ReleaseCreate;
  "PATCH /api/admin/v1/releases/{id}": ReleasePatch;
  "PATCH /api/admin/v1/reports/{id}": ReportPatch;
  "POST /api/admin/v1/rollouts": RolloutCreate;
  "PATCH /api/admin/v1/rollouts/{id}": RolloutPatch;
  "POST /api/admin/v1/routing/watchlist": WatchlistCreate;
  "PATCH /api/admin/v1/routing/watchlist/{id}": WatchlistPatch;
  "POST /api/admin/v1/saved-views": SavedViewCreate;
  "PATCH /api/admin/v1/saved-views/{id}": SavedViewPatch;
  "POST /api/admin/v1/scheduler/emergency-stop": EmergencyStop;
  "POST /api/admin/v1/scheduler/resume": EmergencyResume;
  "PATCH /api/admin/v1/settings": Record<string, unknown>;
  "PATCH /api/admin/v1/storage/retention": RetentionPatch;
  "POST /api/admin/v1/system/update": ServerUpdateRequest;
  "POST /api/admin/v1/targets": TargetInput;
  "POST /api/admin/v1/targets/merge": TargetMerge;
  "PATCH /api/admin/v1/targets/{id}": TargetInput;
  "POST /api/admin/v1/targets/{id}/review": TargetReview;
  "POST /api/admin/v1/users": UserCreate;
  "PATCH /api/admin/v1/users/{id}": UserPatch;
  "POST /api/v1/account/deletion/cancel": CancelDeletionRequest;
  "POST /api/v1/auth/login": LoginRequest;
  "POST /api/v1/auth/mfa/disable": MFADisableRequest;
  "POST /api/v1/auth/mfa/enable": CodeRequest;
  "POST /api/v1/auth/mfa/passkey/verify": PasskeyAssertion;
  "POST /api/v1/auth/mfa/recovery-codes": RecoveryCodesRequest;
  "POST /api/v1/auth/mfa/verify": CodeRequest;
  "POST /api/v1/auth/passkeys/login/finish": PasskeyAssertion;
  "POST /api/v1/auth/passkeys/register/begin": PasskeyRegisterBegin;
  "POST /api/v1/auth/passkeys/register/finish": PasskeyRegisterFinish;
  "DELETE /api/v1/auth/passkeys/{id}": PasskeyDelete;
  "PATCH /api/v1/auth/passkeys/{id}": PasskeyRename;
  "POST /api/v1/auth/password/change": PasswordChangeRequest;
  "POST /api/v1/auth/password/forgot": EmailRequest;
  "POST /api/v1/auth/password/reset": PasswordResetRequest;
  "POST /api/v1/auth/register": RegisterRequest;
  "POST /api/v1/auth/verify-email": TokenRequest;
  "DELETE /api/v1/me": DeleteAccountRequest;
  "POST /api/v1/me/api-keys": CreateKeyRequest;
  "POST /api/v1/me/notifications/channels": CreateChannelRequest;
  "PATCH /api/v1/me/notifications/channels/{id}": UpdateChannelRequest;
  "POST /api/v1/me/notifications/channels/{id}/confirm": ConfirmChannelRequest;
  "POST /api/v1/me/notifications/rules": CreateRuleRequest;
  "PATCH /api/v1/me/notifications/rules/{id}": UpdateRuleRequest;
  "POST /api/v1/me/organizations": OrganizationCreate;
  "DELETE /api/v1/me/organizations/{id}": PasswordConfirm;
  "PATCH /api/v1/me/organizations/{id}": OrganizationPatch;
  "POST /api/v1/me/organizations/{id}/enrollment-tokens": OrganizationTokenCreate;
  "POST /api/v1/me/organizations/{id}/invitations": InvitationCreate;
  "PATCH /api/v1/me/organizations/{id}/members/{user_id}": MemberRole;
  "POST /api/v1/me/organizations/{id}/transfer": OwnershipTransfer;
  "POST /api/v1/me/saved-views": UserSavedViewCreate;
  "PATCH /api/v1/me/saved-views/{id}": UserSavedViewPatch;
  "POST /api/v1/reports": ReportRequest;
}

/** Query parameters every operation reads. */
export interface OperationQueries {
  "GET /api/admin/v1/account-deletions": never;
  "POST /api/admin/v1/account-deletions/{id}/cancel": never;
  "POST /api/admin/v1/account-deletions/{id}/execute": never;
  "GET /api/admin/v1/anomalies": "asn" | "attached" | "country" | "cursor" | "from" | "incident" | "kind" | "limit" | "scope_type" | "severity" | "sort" | "status" | "target" | "to";
  "GET /api/admin/v1/api-keys": "cursor" | "limit" | "revoked" | "sort" | "user";
  "POST /api/admin/v1/api-keys": never;
  "DELETE /api/admin/v1/api-keys/{id}": never;
  "POST /api/admin/v1/api-keys/{id}/rotate": never;
  "GET /api/admin/v1/assignments": "active" | "bucket" | "cursor" | "limit" | "node" | "plan" | "sort" | "target" | "type";
  "GET /api/admin/v1/audit-logs": "action" | "actor" | "actor_type" | "cursor" | "entity_id" | "entity_type" | "from" | "ip" | "limit" | "q" | "sort" | "to";
  "POST /api/admin/v1/auth/login": never;
  "POST /api/admin/v1/auth/logout": never;
  "GET /api/admin/v1/auth/mfa": never;
  "POST /api/admin/v1/auth/mfa/disable": never;
  "POST /api/admin/v1/auth/mfa/enable": never;
  "POST /api/admin/v1/auth/mfa/passkey/begin": never;
  "POST /api/admin/v1/auth/mfa/passkey/verify": never;
  "POST /api/admin/v1/auth/mfa/recovery-codes": never;
  "POST /api/admin/v1/auth/mfa/setup": never;
  "POST /api/admin/v1/auth/mfa/verify": never;
  "GET /api/admin/v1/auth/passkeys": never;
  "POST /api/admin/v1/auth/passkeys/login/begin": never;
  "POST /api/admin/v1/auth/passkeys/login/finish": never;
  "POST /api/admin/v1/auth/passkeys/register/begin": never;
  "POST /api/admin/v1/auth/passkeys/register/finish": never;
  "DELETE /api/admin/v1/auth/passkeys/{id}": never;
  "PATCH /api/admin/v1/auth/passkeys/{id}": never;
  "POST /api/admin/v1/auth/password/change": never;
  "GET /api/admin/v1/auth/sessions": never;
  "DELETE /api/admin/v1/auth/sessions/{id}": never;
  "GET /api/admin/v1/blocklist": "cursor" | "in_force" | "kind" | "limit" | "origin" | "q" | "sort";
  "POST /api/admin/v1/blocklist": never;
  "DELETE /api/admin/v1/blocklist/{id}": never;
  "PATCH /api/admin/v1/blocklist/{id}": never;
  "POST /api/admin/v1/blocklist/{id}/erase-measurements": never;
  "GET /api/admin/v1/campaigns": "cursor" | "incident" | "kind" | "limit" | "q" | "sort" | "status" | "type";
  "POST /api/admin/v1/campaigns": never;
  "DELETE /api/admin/v1/campaigns/{id}": never;
  "GET /api/admin/v1/campaigns/{id}": never;
  "PATCH /api/admin/v1/campaigns/{id}": never;
  "GET /api/admin/v1/correlation": never;
  "GET /api/admin/v1/coverage": never;
  "GET /api/admin/v1/discovery/credentials": never;
  "GET /api/admin/v1/discovery/runs": "cursor" | "limit" | "sort" | "source" | "status";
  "GET /api/admin/v1/discovery/sources": never;
  "PATCH /api/admin/v1/discovery/sources/{id}": never;
  "DELETE /api/admin/v1/discovery/sources/{id}/credentials/{key}": never;
  "PUT /api/admin/v1/discovery/sources/{id}/credentials/{key}": never;
  "POST /api/admin/v1/discovery/sources/{id}/sync": never;
  "GET /api/admin/v1/enrollment-tokens": "cursor" | "limit" | "sort" | "state";
  "POST /api/admin/v1/enrollment-tokens": never;
  "DELETE /api/admin/v1/enrollment-tokens/{id}": never;
  "GET /api/admin/v1/entities": "active" | "country" | "cursor" | "kind" | "limit" | "provider" | "q" | "sort" | "source";
  "GET /api/admin/v1/erasures": "cursor" | "kind" | "limit" | "node" | "status";
  "GET /api/admin/v1/erasures/{id}": never;
  "GET /api/admin/v1/external-status": "cursor" | "from" | "limit" | "provider" | "q" | "resolved" | "sort" | "status" | "to";
  "GET /api/admin/v1/geo/cities": "country" | "limit" | "q";
  "GET /api/admin/v1/incidents": "asn" | "category" | "country" | "cursor" | "from" | "limit" | "origin" | "public" | "q" | "severity" | "sort" | "status" | "to";
  "POST /api/admin/v1/incidents": never;
  "GET /api/admin/v1/incidents/{id}": never;
  "PATCH /api/admin/v1/incidents/{id}": never;
  "POST /api/admin/v1/incidents/{id}/events": never;
  "GET /api/admin/v1/jobs": "campaign" | "cursor" | "limit" | "node" | "sort" | "status" | "target" | "type";
  "POST /api/admin/v1/jobs": never;
  "POST /api/admin/v1/jobs/{id}/cancel": never;
  "GET /api/admin/v1/logs": "cursor" | "from" | "limit" | "node" | "severity" | "source" | "to";
  "GET /api/admin/v1/measurements": "asn" | "country" | "cursor" | "error_class" | "from" | "ip_version" | "limit" | "node" | "success" | "target" | "to" | "type";
  "GET /api/admin/v1/networks": "country" | "cursor" | "limit" | "sort";
  "GET /api/admin/v1/node-groups": "cursor" | "kind" | "limit" | "q" | "sort";
  "POST /api/admin/v1/node-groups": never;
  "POST /api/admin/v1/node-groups/preview": never;
  "DELETE /api/admin/v1/node-groups/{id}": never;
  "GET /api/admin/v1/node-groups/{id}": never;
  "PATCH /api/admin/v1/node-groups/{id}": never;
  "GET /api/admin/v1/node-groups/{id}/members": "asn" | "country" | "cursor" | "health" | "ipv6" | "limit" | "network_type" | "ownership" | "q" | "role" | "sort" | "status" | "tag" | "trust_level" | "version";
  "GET /api/admin/v1/nodes": "asn" | "country" | "cursor" | "group" | "health" | "ipv6" | "limit" | "network_type" | "ownership" | "q" | "role" | "sort" | "status" | "tag" | "trust_level" | "version";
  "POST /api/admin/v1/nodes/bulk": never;
  "GET /api/admin/v1/nodes/export.csv": "asn" | "country" | "group" | "health" | "ipv6" | "network_type" | "ownership" | "q" | "role" | "sort" | "status" | "tag" | "trust_level" | "version";
  "GET /api/admin/v1/nodes/{id}": never;
  "POST /api/admin/v1/nodes/{id}/actions": never;
  "GET /api/admin/v1/nodes/{id}/assignments": "active" | "cursor" | "limit" | "sort";
  "GET /api/admin/v1/nodes/{id}/commands": never;
  "POST /api/admin/v1/nodes/{id}/erase-measurements": never;
  "GET /api/admin/v1/nodes/{id}/events": "cursor" | "kind" | "limit" | "severity" | "sort";
  "GET /api/admin/v1/nodes/{id}/explain": "target";
  "GET /api/admin/v1/nodes/{id}/locations": "cursor" | "limit";
  "GET /api/admin/v1/nodes/{id}/measurements": "cursor" | "from" | "limit" | "range" | "success" | "target" | "to" | "type";
  "GET /api/admin/v1/nodes/{id}/metrics": "from" | "range" | "to";
  "GET /api/admin/v1/nodes/{id}/networks": "cursor" | "limit";
  "GET /api/admin/v1/notifications/channels": never;
  "POST /api/admin/v1/notifications/channels": never;
  "DELETE /api/admin/v1/notifications/channels/{id}": never;
  "PATCH /api/admin/v1/notifications/channels/{id}": never;
  "POST /api/admin/v1/notifications/channels/{id}/test": never;
  "GET /api/admin/v1/notifications/deliveries": "channel" | "cursor" | "limit" | "sort" | "status";
  "GET /api/admin/v1/notifications/rules": "channel";
  "POST /api/admin/v1/notifications/rules": never;
  "DELETE /api/admin/v1/notifications/rules/{id}": never;
  "PATCH /api/admin/v1/notifications/rules/{id}": never;
  "GET /api/admin/v1/operator-tokens": never;
  "POST /api/admin/v1/operator-tokens": never;
  "DELETE /api/admin/v1/operator-tokens/{id}": never;
  "GET /api/admin/v1/organizations": "cursor" | "kind" | "limit" | "q" | "sort" | "status";
  "DELETE /api/admin/v1/organizations/{id}": never;
  "GET /api/admin/v1/organizations/{id}": never;
  "PATCH /api/admin/v1/organizations/{id}": never;
  "GET /api/admin/v1/overview": never;
  "GET /api/admin/v1/pipeline": never;
  "GET /api/admin/v1/plans": "bucket" | "built_in" | "cursor" | "limit" | "q" | "sort" | "status" | "type";
  "POST /api/admin/v1/plans": never;
  "POST /api/admin/v1/plans/simulate": never;
  "DELETE /api/admin/v1/plans/{id}": never;
  "GET /api/admin/v1/plans/{id}": never;
  "PATCH /api/admin/v1/plans/{id}": never;
  "POST /api/admin/v1/plans/{id}/activate": never;
  "POST /api/admin/v1/plans/{id}/pause": never;
  "GET /api/admin/v1/policies": "cursor" | "enabled" | "group" | "limit" | "q" | "sort";
  "POST /api/admin/v1/policies": never;
  "DELETE /api/admin/v1/policies/{id}": never;
  "GET /api/admin/v1/policies/{id}": never;
  "PATCH /api/admin/v1/policies/{id}": never;
  "GET /api/admin/v1/providers": "country" | "cursor" | "kind" | "limit" | "q" | "sort";
  "POST /api/admin/v1/providers": never;
  "DELETE /api/admin/v1/providers/{id}": never;
  "GET /api/admin/v1/providers/{id}": never;
  "PATCH /api/admin/v1/providers/{id}": never;
  "GET /api/admin/v1/queues": never;
  "GET /api/admin/v1/regions": "country" | "cursor" | "level" | "limit" | "sort";
  "GET /api/admin/v1/registrations": "cursor" | "limit" | "sort";
  "GET /api/admin/v1/releases": "channel" | "cursor" | "limit" | "q" | "sort" | "status";
  "POST /api/admin/v1/releases": never;
  "DELETE /api/admin/v1/releases/{id}": never;
  "GET /api/admin/v1/releases/{id}": never;
  "PATCH /api/admin/v1/releases/{id}": never;
  "GET /api/admin/v1/reports": "cursor" | "kind" | "limit" | "q" | "sort" | "status";
  "PATCH /api/admin/v1/reports/{id}": never;
  "GET /api/admin/v1/roles": never;
  "GET /api/admin/v1/rollouts": "cursor" | "group" | "limit" | "release" | "sort" | "status";
  "POST /api/admin/v1/rollouts": never;
  "DELETE /api/admin/v1/rollouts/{id}": never;
  "GET /api/admin/v1/rollouts/{id}": never;
  "PATCH /api/admin/v1/rollouts/{id}": never;
  "GET /api/admin/v1/routing/events": "asn" | "cursor" | "from" | "kind" | "limit" | "prefix" | "range" | "rpki" | "severity" | "to";
  "GET /api/admin/v1/routing/watchlist": "asn" | "cursor" | "limit" | "origin" | "prefix" | "q" | "sort";
  "POST /api/admin/v1/routing/watchlist": never;
  "DELETE /api/admin/v1/routing/watchlist/{id}": never;
  "GET /api/admin/v1/routing/watchlist/{id}": never;
  "PATCH /api/admin/v1/routing/watchlist/{id}": never;
  "GET /api/admin/v1/saved-views": "scope" | "sort";
  "POST /api/admin/v1/saved-views": never;
  "DELETE /api/admin/v1/saved-views/{id}": never;
  "PATCH /api/admin/v1/saved-views/{id}": never;
  "GET /api/admin/v1/scheduler": never;
  "POST /api/admin/v1/scheduler/emergency-stop": never;
  "POST /api/admin/v1/scheduler/resume": never;
  "POST /api/admin/v1/scheduler/run": never;
  "GET /api/admin/v1/search": "limit" | "q";
  "GET /api/admin/v1/session": never;
  "GET /api/admin/v1/settings": never;
  "PATCH /api/admin/v1/settings": never;
  "GET /api/admin/v1/storage": never;
  "PATCH /api/admin/v1/storage/retention": never;
  "GET /api/admin/v1/stream": "events";
  "GET /api/admin/v1/system/health": never;
  "POST /api/admin/v1/system/instances/{instance}/retire": never;
  "GET /api/admin/v1/system/update": never;
  "POST /api/admin/v1/system/update": never;
  "GET /api/admin/v1/targets": "anchor" | "asn" | "category" | "country" | "cursor" | "enabled" | "limit" | "protocol" | "provider" | "q" | "scope" | "sort" | "source" | "status" | "tag";
  "POST /api/admin/v1/targets": never;
  "POST /api/admin/v1/targets/merge": never;
  "GET /api/admin/v1/targets/pending": "anchor" | "asn" | "category" | "country" | "cursor" | "enabled" | "limit" | "protocol" | "provider" | "q" | "scope" | "sort" | "source" | "tag";
  "DELETE /api/admin/v1/targets/{id}": never;
  "GET /api/admin/v1/targets/{id}": never;
  "PATCH /api/admin/v1/targets/{id}": never;
  "GET /api/admin/v1/targets/{id}/history": "cursor" | "limit";
  "GET /api/admin/v1/targets/{id}/nodes": "cursor" | "limit" | "sort";
  "POST /api/admin/v1/targets/{id}/review": never;
  "POST /api/admin/v1/targets/{id}/validate": never;
  "GET /api/admin/v1/trust": never;
  "GET /api/admin/v1/users": "cursor" | "limit" | "q" | "role" | "sort" | "status";
  "POST /api/admin/v1/users": never;
  "DELETE /api/admin/v1/users/{id}": never;
  "GET /api/admin/v1/users/{id}": never;
  "PATCH /api/admin/v1/users/{id}": never;
  "POST /api/admin/v1/users/{id}/reset-mfa": never;
  "POST /api/admin/v1/users/{id}/revoke-sessions": never;
  "POST /api/admin/v1/users/{id}/send-password-reset": never;
  "POST /api/v1/account/deletion/cancel": never;
  "GET /api/v1/anchors": never;
  "POST /api/v1/auth/login": never;
  "POST /api/v1/auth/logout": never;
  "GET /api/v1/auth/mfa": never;
  "POST /api/v1/auth/mfa/disable": never;
  "POST /api/v1/auth/mfa/enable": never;
  "POST /api/v1/auth/mfa/passkey/begin": never;
  "POST /api/v1/auth/mfa/passkey/verify": never;
  "POST /api/v1/auth/mfa/recovery-codes": never;
  "POST /api/v1/auth/mfa/setup": never;
  "POST /api/v1/auth/mfa/verify": never;
  "GET /api/v1/auth/passkeys": never;
  "POST /api/v1/auth/passkeys/login/begin": never;
  "POST /api/v1/auth/passkeys/login/finish": never;
  "POST /api/v1/auth/passkeys/register/begin": never;
  "POST /api/v1/auth/passkeys/register/finish": never;
  "DELETE /api/v1/auth/passkeys/{id}": never;
  "PATCH /api/v1/auth/passkeys/{id}": never;
  "POST /api/v1/auth/password/change": never;
  "POST /api/v1/auth/password/forgot": never;
  "POST /api/v1/auth/password/reset": never;
  "POST /api/v1/auth/register": never;
  "GET /api/v1/auth/sessions": never;
  "DELETE /api/v1/auth/sessions/{id}": never;
  "POST /api/v1/auth/verify-email": never;
  "GET /api/v1/cloud": never;
  "GET /api/v1/countries": never;
  "GET /api/v1/countries/{code}": never;
  "GET /api/v1/coverage": never;
  "GET /api/v1/dns": "cursor" | "limit" | "sort";
  "GET /api/v1/dns/{slug}": never;
  "GET /api/v1/globe": "layers";
  "GET /api/v1/incidents": "asn" | "category" | "country" | "cursor" | "from" | "limit" | "severity" | "sort" | "status" | "to";
  "GET /api/v1/incidents.rss": never;
  "GET /api/v1/incidents/{id}": never;
  "GET /api/v1/ixps": "cursor" | "limit" | "sort";
  "GET /api/v1/ixps/{slug}": never;
  "GET /api/v1/latency-matrix": "from" | "ip_version" | "range" | "to" | "type";
  "DELETE /api/v1/me": never;
  "GET /api/v1/me": never;
  "GET /api/v1/me/api-keys": never;
  "POST /api/v1/me/api-keys": never;
  "DELETE /api/v1/me/api-keys/{id}": never;
  "POST /api/v1/me/api-keys/{id}/rotate": never;
  "GET /api/v1/me/deletion": never;
  "POST /api/v1/me/deletion/code": never;
  "GET /api/v1/me/erasures": never;
  "GET /api/v1/me/export": never;
  "POST /api/v1/me/nodes/{id}/erase-measurements": never;
  "GET /api/v1/me/notifications/channels": never;
  "POST /api/v1/me/notifications/channels": never;
  "DELETE /api/v1/me/notifications/channels/{id}": never;
  "PATCH /api/v1/me/notifications/channels/{id}": never;
  "POST /api/v1/me/notifications/channels/{id}/confirm": never;
  "POST /api/v1/me/notifications/channels/{id}/verify": never;
  "GET /api/v1/me/notifications/rules": never;
  "POST /api/v1/me/notifications/rules": never;
  "DELETE /api/v1/me/notifications/rules/{id}": never;
  "PATCH /api/v1/me/notifications/rules/{id}": never;
  "GET /api/v1/me/organization-invitations": never;
  "POST /api/v1/me/organization-invitations/{id}/accept": never;
  "POST /api/v1/me/organization-invitations/{id}/decline": never;
  "GET /api/v1/me/organizations": never;
  "POST /api/v1/me/organizations": never;
  "DELETE /api/v1/me/organizations/{id}": never;
  "GET /api/v1/me/organizations/{id}": never;
  "PATCH /api/v1/me/organizations/{id}": never;
  "GET /api/v1/me/organizations/{id}/enrollment-tokens": never;
  "POST /api/v1/me/organizations/{id}/enrollment-tokens": never;
  "DELETE /api/v1/me/organizations/{id}/enrollment-tokens/{token_id}": never;
  "POST /api/v1/me/organizations/{id}/invitations": never;
  "DELETE /api/v1/me/organizations/{id}/invitations/{invitation_id}": never;
  "POST /api/v1/me/organizations/{id}/leave": never;
  "DELETE /api/v1/me/organizations/{id}/members/{user_id}": never;
  "PATCH /api/v1/me/organizations/{id}/members/{user_id}": never;
  "GET /api/v1/me/organizations/{id}/nodes": never;
  "DELETE /api/v1/me/organizations/{id}/nodes/{node_id}": never;
  "POST /api/v1/me/organizations/{id}/transfer": never;
  "GET /api/v1/me/saved-views": "cursor" | "limit" | "scope" | "sort";
  "POST /api/v1/me/saved-views": never;
  "DELETE /api/v1/me/saved-views/{id}": never;
  "PATCH /api/v1/me/saved-views/{id}": never;
  "GET /api/v1/measurements": "asn" | "category" | "country" | "from" | "group_by" | "ip_version" | "limit" | "metric" | "range" | "sort" | "target" | "to" | "type";
  "GET /api/v1/meta": never;
  "GET /api/v1/networks": "cursor" | "limit" | "q" | "sort";
  "GET /api/v1/networks/{asn}": never;
  "GET /api/v1/openapi.json": never;
  "GET /api/v1/organizations": never;
  "GET /api/v1/organizations/{slug}": never;
  "GET /api/v1/overview": never;
  "GET /api/v1/probes": never;
  "GET /api/v1/replay": "at";
  "POST /api/v1/reports": never;
  "GET /api/v1/routing/events": "asn" | "cursor" | "from" | "kind" | "limit" | "range" | "severity" | "to";
  "GET /api/v1/routing/stats": "from" | "ip_version" | "range" | "to";
  "GET /api/v1/services": "cursor" | "limit" | "sort";
  "GET /api/v1/status": never;
  "GET /api/v1/stream": "events";
  "GET /api/v1/targets/{slug}": never;
  "GET /api/v1/timeseries/{metric}": "asn" | "category" | "country" | "from" | "ip_version" | "range" | "target" | "to" | "type";
}
