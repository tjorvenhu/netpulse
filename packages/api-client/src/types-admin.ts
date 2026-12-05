/**
 * Shapes of the admin API (/api/admin/v1) beyond types.ts.
 *
 * Generated from the Go types of the handlers. Do not edit:
 *   cd backend && go test ./api -run TestTypeScript -update
 * The shapes here are what the server sends today. types.ts stays the
 * hand-written contract; whatever is declared there is imported, not repeated.
 * Strings with a fixed vocabulary are typed as string; see
 * backend/api/openapi.yaml and docs/api/contract.md for the values.
 */

import type { ChannelConfig, IDName, IncidentAnalysis, IncidentEntity, IncidentExternalStatus } from "./types-public";
import type { AdminNode, Freshness, LocalizedText, Point, Series } from "./types";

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

export interface Concentration {
  key: string;
  label: string;
  nodes: number;
  share: number;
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

export interface IncidentEventCreate {
  kind: string;
  message: string;
  public: boolean | null;
  status: string;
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

export interface Logs {
  entries: LogEntry[];
  notes: string[];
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

export interface PlanVerdict {
  assigned: boolean;
  code: string;
  plan: IDName | null;
  text: string;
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

export interface QueueInfo {
  consumers: number;
  depth: number;
  detail: string;
  name: string;
  oldest_age_sec: number | null;
  rate_per_sec: number | null;
  redelivered: number;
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

export interface Registrations {
  accounts: PendingAccount[];
  nodes: PendingNode[];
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

export interface RuleCreate {
  channel_id: string;
  cooldown_sec: number | null;
  digest: string;
  enabled: boolean | null;
  filter: unknown;
  name: string;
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

export interface TargetValidation {
  checked_at: string;
  detail: string;
  status: string;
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
