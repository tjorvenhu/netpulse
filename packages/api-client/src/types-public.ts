/**
 * Shapes of the public API (/api/v1) beyond types.ts.
 *
 * Generated from the Go types of the handlers. Do not edit:
 *   cd backend && go test ./api -run TestTypeScript -update
 * The shapes here are what the server sends today. types.ts stays the
 * hand-written contract; whatever is declared there is imported, not repeated.
 * Strings with a fixed vocabulary are typed as string; see
 * backend/api/openapi.yaml and docs/api/contract.md for the values.
 */

import type { GlobeData, LocalizedText, SessionInfo, SourceRef, TargetStats, UserSavedView } from "./types";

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

export interface Annotation {
  from: string;
  incident_id: string;
  public_id: string;
  severity: string;
  title: string;
  title_text?: LocalizedText | null;
  to: string | null;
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

export interface CloudProvider {
  name: string;
  provider: string;
  regions: TargetStats[];
}

export interface CodeRequest {
  code: string;
}

export interface ConfirmChannelRequest {
  code: string;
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

export interface EmailRequest {
  email: string;
}

export interface ErrorClassCount {
  count: number;
  error_class: string;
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

export interface GlobeLinkEnd {
  label: string;
  lat: number;
  lon: number;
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

export interface IncidentEntity {
  id: string;
  label: string;
  role: string;
  type: string;
}

export interface IncidentExternalStatus {
  provider: string;
  status: string;
  title: string;
  updated_at: string;
  url: string;
}

export interface InvitationCreate {
  email: string;
  role: string;
}

export interface LatencyMatrix {
  cells: MatrixCell[];
  range: string;
  regions: MatrixRegion[];
  resolution: string;
}

export interface LoginRequest {
  email: string;
  password: string;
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

export interface MemberRole {
  role: string;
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

export interface ObservedReporting {
  countries: number;
  networks: number;
  nodes: number;
  window_min: number;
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

export interface PublicOrganization {
  active_nodes: number;
  kind: string;
  name: string;
  since: string;
  slug: string;
}

export interface RecoveryCodesRequest {
  challenge_id?: string;
  code: string;
  credential?: unknown;
}

export interface RecoveryCodesResponse {
  recovery_codes: string[];
}

export interface RegisterRequest {
  display_name: string;
  email: string;
  locale: string;
  password: string;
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

export interface Replay {
  at: string;
  globe: GlobeData;
  snapshot_at: string | null;
  stats: OverviewStats;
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

export interface RuleFilter {
  asns: number[];
  categories: string[];
  countries: string[];
  events: string[];
  min_severity: string | null;
  providers: string[];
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

export interface SiteURLs {
  admin: string;
  agent: string;
  api: string;
  docs: string;
  public: string;
  repository: string;
}

export interface Status {
  observed: OverviewObserved;
  platform: OverviewPlatform;
}

export interface StatusResponse {
  status: string;
}

export interface TOTPSetup {
  provisioning_uri: string;
  secret: string;
}

export interface TargetRegionStat {
  continent: string;
  country: string | null;
  median_latency_ms: number | null;
  nodes: number;
  success_rate: number | null;
}

export interface TargetUnderObserved {
  name: string;
  nodes: number;
  target_id: string;
  wanted: number;
}

export interface TokenRequest {
  token: string;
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

export interface VerifyChannelResult {
  channel: Channel;
  error: string;
  method: string;
  sent: boolean;
}
