/**
 * Shapes the frontends need for endpoints that docs/api/contract.md lists without naming a type.
 * They are additive proposals to the contract. Same rules as types.ts: snake_case keys, RFC 3339
 * timestamps, null means "not known".
 *
 * Kept in a separate file so that types.ts can be extended by the backend without conflicts.
 */

import type { IncidentCategory, NodeAction, Overview, Severity, TargetStats } from './types';

/** GET /api/v1/status */
export type PlatformStatus = Pick<Overview, 'platform' | 'observed'>;

/** One element of GET /api/v1/cloud */
export interface CloudProviderStats {
  provider: string;
  regions: TargetStats[];
}

/**
 * Shapes the server sends for routes that types.ts does not describe. They come from the Go
 * handlers (types-public.ts, generated) and are re-exported here so the apps import them from
 * the package root.
 *
 * GET /api/v1/latency-matrix: LatencyMatrix (cells only for pairs with measurements).
 * GET /api/v1/ixps, /ixps/{slug}: RegistryEntity.
 * GET /api/v1/measurements: ExploreResult.
 * GET /api/v1/replay: Replay.
 */
export type {
  ExploreResult,
  ExploreRow,
  LatencyMatrix,
  MatrixCell,
  MatrixRegion,
  RegistryEntity,
  Replay,
} from './types-public';

/** POST /api/v1/auth/login and /api/admin/v1/auth/login */
export interface LoginRequest {
  email: string;
  password: string;
}

/** POST /api/v1/auth/mfa/verify and /api/admin/v1/auth/mfa/verify */
export interface MfaVerifyRequest {
  code: string;
}

/** POST /api/admin/v1/nodes/bulk */
export interface BulkNodeRequest {
  ids: string[];
  action: NodeAction;
}

/**
 * The action applied to all nodes or to none: the server runs it in one transaction and answers
 * with a problem when one node cannot take it.
 */
export interface BulkNodeResult {
  action: NodeAction['action'];
  applied: number;
  node_ids: string[];
}

/**
 * GET /api/admin/v1/search?q= (2 to 100 characters) and CRUD /api/admin/v1/saved-views. These
 * are the server's shapes, generated from its Go types.
 *
 * Search kinds the server sends today: node, target, incident, asn, user. `kind` stays a string,
 * so a newer server can add kinds without breaking a client.
 */
export type {
  SavedView,
  SavedViewCreate,
  SavedViewPatch,
  SearchResponse,
  SearchResult,
} from './types-admin';

/** Tables and tools a saved view can belong to (`scope`). The server rejects other values. */
export type SavedViewScope =
  | 'admin.nodes'
  | 'admin.targets'
  | 'admin.incidents'
  | 'admin.measurements'
  | 'admin.anomalies'
  | 'admin.audit'
  | 'admin.users'
  | 'explore';

/**
 * What the tables of the operations center store in `SavedView.query`. The server keeps any JSON
 * object of at most 16 KiB, so a reader checks every field before it uses it.
 */
export interface SavedViewState {
  q?: string;
  /** Filter id to selected values. */
  filters?: Record<string, string[]>;
  /** "field" or "-field". */
  sort?: string;
  /** Visible column ids in display order. */
  columns?: string[];
  dense?: boolean;
}

/**
 * A row of an admin list whose shape the contract does not define yet. The operations center
 * renders such rows with columns derived from the keys, until the page gets a typed table.
 */
export type AdminRecord = { id: string } & Record<string, unknown>;

/**
 * The own account: API keys, notification channels and rules (/api/v1/me/api-keys,
 * /api/v1/me/notifications/*), and reports (POST /api/v1/reports). Answers are the generated
 * shapes of types-public.ts. Request bodies name the vocabularies of the handlers in
 * backend/internal/publicapi/account and backend/internal/auth.
 */
export type {
  APIKey as ApiKey,
  Channel as NotificationChannel,
  ConfirmChannelRequest as NotificationChannelConfirm,
  ReportReceipt,
  Rule as NotificationRule,
  RuleFilter as NotificationRuleFilter,
  VerifyChannelResult as NotificationChannelVerifyResult,
} from './types-public';

/** abuse_reports.kind (account.ReportKinds). */
export type ReportKind = 'opt_out' | 'abuse' | 'data_removal' | 'other';

/** POST /api/v1/reports. Subject or message must be given. 5 per hour and address. */
export interface ReportCreate {
  kind: ReportKind;
  /** At most 200 characters on one line. */
  contact?: string;
  /** Host, prefix or node concerned. At most 300 characters on one line. */
  subject?: string;
  /** At most 5000 characters. */
  message?: string;
}

/** auth.KeyScopes. */
export type ApiKeyScope = 'read' | 'explore';

/** POST /api/v1/me/api-keys. The rate limit cannot be chosen by the account. */
export interface ApiKeyCreate {
  /** 1 to 80 characters. */
  name: string;
  /** Empty: read. */
  scopes?: ApiKeyScope[];
  /** RFC 3339, in the future. null: no expiry. */
  expires_at?: string | null;
}

/** auth.ChannelKinds. */
export type NotificationChannelKind = 'email' | 'webhook' | 'discord' | 'slack' | 'matrix';

/**
 * The write-only configuration of a channel. email: address. webhook: url, optional secret.
 * discord, slack: url. matrix: homeserver, room_id, access_token.
 */
export interface NotificationChannelConfig {
  address?: string;
  url?: string;
  secret?: string;
  homeserver?: string;
  room_id?: string;
  access_token?: string;
}

/** POST /api/v1/me/notifications/channels. At most 10 channels per account. */
export interface NotificationChannelCreate {
  /** 1 to 80 characters on one line. */
  name: string;
  kind: NotificationChannelKind;
  config: NotificationChannelConfig;
  /** Default true. */
  enabled?: boolean;
}

/**
 * PATCH /api/v1/me/notifications/channels/{id}. Absent fields stay. A config replaces the stored
 * one as a whole, and the channel has to be verified again. The kind cannot change.
 */
export interface NotificationChannelUpdate {
  name?: string;
  config?: NotificationChannelConfig;
  enabled?: boolean;
}

/** account.RuleEvents. */
export type NotificationRuleEvent = 'incident.created' | 'incident.resolved';

/** account.RuleDigests. */
export type NotificationDigest = 'immediate' | 'hourly' | 'daily';

/** The filter of a rule. An empty list does not restrict, min_severity null means every severity. */
export interface NotificationRuleFilterInput {
  events?: NotificationRuleEvent[];
  min_severity?: Severity | null;
  categories?: IncidentCategory[];
  /** ISO 3166-1 alpha-2, at most 250. */
  countries?: string[];
  /** At most 100. */
  asns?: number[];
  /** Provider slugs, at most 100. */
  providers?: string[];
}

/** POST /api/v1/me/notifications/rules. At most 50 rules per account. */
export interface NotificationRuleCreate {
  /** One of the own channels. */
  channel_id: string;
  /** 1 to 80 characters on one line. */
  name: string;
  /** Default true. */
  enabled?: boolean;
  /** Replaces the stored filter as a whole. */
  filter?: NotificationRuleFilterInput;
  /** 60 to 86400, default 900. */
  cooldown_sec?: number;
  /** Default immediate. */
  digest?: NotificationDigest;
}

/** PATCH /api/v1/me/notifications/rules/{id}. Absent fields stay. */
export type NotificationRuleUpdate = Partial<NotificationRuleCreate>;

/**
 * Data rights: account deletion with a grace period and deletion of stored measurements
 * (backend/internal/datarights). The generated types carry the vocabularies as plain strings.
 */

/** GET /api/v1/me/deletion */
export interface AccountDeletionOptions {
  /** False for staff accounts: an administrator removes them. */
  allowed: boolean;
  /** Days between the request and the deletion. */
  grace_days: number;
  /** False for an account that signs in with passkeys only: it confirms with a passkey or a mailed code. */
  has_password: boolean;
  /** Own nodes that measure and are paused by the request. */
  active_nodes: number;
  /** Own nodes of any status, retired ones included. */
  owned_nodes: number;
}

/**
 * DELETE /api/v1/me. One proof: the password, a code from POST /me/deletion/code, or a passkey
 * answer (challenge_id and credential, from the passkey check of the second factor).
 */
export interface DeleteAccountRequest {
  password?: string;
  code?: string;
  challenge_id?: string;
  credential?: unknown;
  /** Delete now instead of after the grace period. */
  immediately?: boolean;
  /** Delete the stored measurements of the own nodes together with the account. */
  erase_measurements?: boolean;
}

export type AccountDeletionStatus = 'scheduled' | 'deleted';

/** Answer to DELETE /api/v1/me. */
export interface AccountDeletionResult {
  status: AccountDeletionStatus;
  /** Set when the deletion is scheduled, null when the account is already gone. */
  scheduled_at: string | null;
  nodes_paused: number;
  measurement_erasures: number;
}

/** POST /api/v1/me/deletion/code answers code_sent, POST /api/v1/account/deletion/cancel cancelled. */
export interface DeletionStatus {
  status: 'code_sent' | 'cancelled';
}

export type MeasurementErasureKind = 'node' | 'network';
export type MeasurementErasureStatus = 'pending' | 'running' | 'done' | 'failed';
export type MeasurementErasureOrigin = 'owner' | 'admin' | 'account_deletion' | 'opt_out';

/** A request to delete stored measurements: of one node, or about the targets of a network. */
export interface MeasurementErasure {
  id: string;
  kind: MeasurementErasureKind;
  node_id: string | null;
  blocklist_id: string | null;
  /** For a network: the kind and value of the blocklist entry. Empty for a node. */
  scope_kind: string;
  scope_value: string;
  /** Targets a network request covers. */
  targets: number;
  origin: MeasurementErasureOrigin;
  status: MeasurementErasureStatus;
  /** The tables to clear, and those already cleared. */
  tables: string[];
  tables_done: string[];
  rows_deleted: number;
  /** Rows up to this time are deleted. null: every row (the node no longer measures). */
  cutoff: string | null;
  attempts: number;
  /** Empty for the owner. */
  last_error: string;
  /** null for the owner. */
  requested_by: string | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

/** One element of GET /api/admin/v1/account-deletions, soonest first. */
export interface PendingAccountDeletion {
  user_id: string;
  email: string;
  display_name: string;
  requested_at: string;
  scheduled_at: string;
  erase_measurements: boolean;
  nodes_paused: number;
  owned_nodes: number;
}

/** POST /api/admin/v1/account-deletions/{id}/execute */
export interface AccountDeletionExecuted {
  nodes_detached: number;
  nodes_retired: number;
  organizations_deleted: number;
  enrollments_revoked: number;
  measurement_erasures: number;
}

/** GET /api/admin/v1/erasures */
export interface ErasureListParams {
  kind?: MeasurementErasureKind;
  /** Comma-separated statuses. */
  status?: string;
  /** A node id. */
  node?: string;
  limit?: number;
  cursor?: string;
}
