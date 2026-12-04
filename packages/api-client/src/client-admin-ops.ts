/**
 * Admin endpoints of intelligence, operations, community and administration
 * (docs/api/contract.md, "Admin API", and docs/api/contract-community.md, "Admin"). Kept apart
 * from client.ts so the two halves of the admin client can grow without touching each other.
 * createApiClient() spreads the result into `admin`.
 */

import type { ListParams, ModerationAction, RequestOptions, SortableListParams } from './client';
import type {
  CreatedOperatorToken,
  Envelope,
  IncidentCategory,
  IncidentStatus,
  OperatorToken,
  OperatorTokenCreate,
  Severity,
} from './types';
import type { AchievementDefinition, AdminAchievementAction, AdminContributor } from './types-community';
import type {
  AdminAPIKey,
  AdminAward,
  AdminCommunitySettings,
  AdminContributorDetail,
  AdminCoverageNeed,
  AdminIncident,
  AdminIncidentDetail,
  AdminIncidentEvent,
  AdminRoutingEvent,
  Anomaly,
  APIKeyCreate,
  AuditLog,
  ChannelCreate,
  ChannelPatch,
  ChannelTestResult,
  CommunityRecomputeStarted,
  CommunityStats,
  Correlation,
  CreatedAPIKey,
  Delivery,
  ExternalStatusEvent,
  IncidentCreate,
  IncidentEventCreate,
  IncidentPatch,
  Logs,
  ManageChannel,
  ManageRule,
  Pipeline,
  QueueInfo,
  Release,
  ReleaseCreate,
  ReleasePatch,
  Report,
  ReportPatch,
  ReservedHandle,
  ReservedHandleCreate,
  RetentionPatch,
  RetentionResult,
  RoleInfo,
  Rollout,
  RolloutCreate,
  RolloutPatch,
  RuleCreate,
  RulePatch,
  Setting,
  Storage,
  Trust,
  User,
  UserCreate,
  UserDetail,
  UserPatch,
  WatchlistCreate,
  WatchlistEntry,
  WatchlistPatch,
} from './types-admin-ops';

type Many<T> = T | readonly T[] | undefined;
type Text = string | undefined;

/** Request helpers of createApiClient(). */
export interface AdminCallHelpers {
  get: <T>(path: string, query?: object, options?: RequestOptions) => Promise<Envelope<T>>;
  post: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  patch: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  put: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  del: (path: string, options?: RequestOptions) => Promise<Envelope<void>>;
}

/** Sort fields of GET /incidents. severity and status sort by rank, not alphabetically. */
export type AdminIncidentSortField =
  | 'started_at'
  | 'detected_at'
  | 'updated_at'
  | 'resolved_at'
  | 'severity'
  | 'status'
  | 'category'
  | 'title'
  | 'public_id'
  | 'confidence'
  | 'nodes_affected'
  | 'nodes_observing'
  | 'asns_affected';

export interface AdminIncidentListParams extends SortableListParams<AdminIncidentSortField> {
  status?: Many<IncidentStatus>;
  severity?: Many<Severity>;
  category?: Many<IncidentCategory>;
  country?: Many<string>;
  asn?: Many<number>;
  /** true: published incidents only, false: internal only. */
  public?: boolean | undefined;
  /** "automatic" or "manual". */
  origin?: Text;
  from?: Text;
  to?: Text;
  q?: Text;
}

/** Sort fields of GET /anomalies. severity and status sort by rank. */
export type AnomalySortField =
  | 'detected_at'
  | 'window_start'
  | 'closed_at'
  | 'severity'
  | 'status'
  | 'kind'
  | 'scope_type'
  | 'deviation'
  | 'nodes_affected'
  | 'nodes_observing'
  | 'asns_affected';

export interface AnomalyListParams extends SortableListParams<AnomalySortField> {
  status?: Many<string>;
  kind?: Many<string>;
  severity?: Many<string>;
  scope_type?: Many<string>;
  target?: Text;
  country?: Many<string>;
  asn?: Many<number>;
  /** Incident ID or public ID. */
  incident?: Text;
  /** true: attached to an incident, false: not attached. */
  attached?: boolean | undefined;
  from?: Text;
  to?: Text;
}

/** Sort fields of GET /external-status. */
export type ExternalStatusSortField = 'updated_at' | 'started_at' | 'resolved_at' | 'provider' | 'title' | 'status' | 'impact';

export interface ExternalStatusListParams extends SortableListParams<ExternalStatusSortField> {
  provider?: Text;
  status?: Many<string>;
  resolved?: boolean | undefined;
  from?: Text;
  to?: Text;
  q?: Text;
}

export interface AdminRoutingEventListParams extends ListParams {
  kind?: Many<string>;
  severity?: Many<string>;
  rpki?: Many<string>;
  asn?: number | undefined;
  prefix?: Text;
  range?: Text;
  from?: Text;
  to?: Text;
}

/** Sort fields of GET /routing/watchlist. prefix sorts in address order. */
export type WatchlistSortField = 'prefix' | 'label' | 'origin' | 'created_at' | 'updated_at';

export interface WatchlistListParams extends SortableListParams<WatchlistSortField> {
  q?: Text;
  origin?: Text;
  prefix?: Text;
  asn?: number | undefined;
}

/** Sort fields of GET /releases. */
export type ReleaseSortField = 'released_at' | 'created_at' | 'channel' | 'status' | 'min_protocol' | 'nodes';

export interface ReleaseListParams extends SortableListParams<ReleaseSortField> {
  channel?: Many<string>;
  status?: Many<string>;
  q?: Text;
}

/** Sort fields of GET /rollouts. release sorts by the release date of the version. */
export type RolloutSortField =
  | 'created_at'
  | 'started_at'
  | 'finished_at'
  | 'status'
  | 'percent'
  | 'max_failure_pct'
  | 'release'
  | 'group';

export interface RolloutListParams extends SortableListParams<RolloutSortField> {
  status?: Many<string>;
  release?: Text;
  group?: Text;
}

export interface LogListParams extends ListParams {
  /** "audit" or "node". */
  source?: Many<string>;
  severity?: Many<string>;
  node?: Text;
  from?: Text;
  to?: Text;
}

/** Sort fields of GET /reports. */
export type ReportSortField = 'created_at' | 'updated_at' | 'status' | 'kind' | 'subject' | 'contact';

export interface ReportListParams extends SortableListParams<ReportSortField> {
  status?: Many<string>;
  kind?: Many<string>;
  q?: Text;
}

/** Sort fields of GET /users. */
export type UserSortField = 'email' | 'display_name' | 'role' | 'status' | 'last_login_at' | 'created_at' | 'updated_at';

export interface UserListParams extends SortableListParams<UserSortField> {
  q?: Text;
  role?: Many<string>;
  status?: Many<string>;
}

/** Sort fields of GET /api-keys. */
export type ApiKeySortField =
  | 'name'
  | 'prefix'
  | 'owner_email'
  | 'rate_limit_per_min'
  | 'last_used_at'
  | 'expires_at'
  | 'revoked_at'
  | 'created_at';

export interface ApiKeyListParams extends SortableListParams<ApiKeySortField> {
  user?: Text;
  revoked?: boolean | undefined;
}

/** Sort fields of GET /audit-logs. */
export type AuditSortField = 'at' | 'actor_type' | 'actor_label' | 'action' | 'entity_type' | 'entity_id';

export interface AuditListParams extends SortableListParams<AuditSortField> {
  actor?: Text;
  actor_type?: Many<string>;
  action?: Many<string>;
  entity_type?: Many<string>;
  entity_id?: Text;
  ip?: Text;
  from?: Text;
  to?: Text;
  q?: Text;
}

/** Sort fields of GET /notifications/deliveries. */
export type DeliverySortField = 'created_at' | 'sent_at' | 'status' | 'event_type' | 'subject' | 'attempts';

export interface DeliveryListParams extends SortableListParams<DeliverySortField> {
  channel?: Text;
  status?: Many<string>;
}

export type ContributorFlag = 'prefix_cluster' | 'enrollment_burst' | 'identical_capabilities' | 'score_jump';

/** sort: score, joined_at, nodes, handle or member_number, each with an optional leading minus. */
export interface ContributorListParams extends SortableListParams {
  q?: Text;
  /** Only contributors with this flag, or "any" for every flagged one. */
  flag?: ContributorFlag | 'any' | undefined;
}

/** Sort fields of the admin needs list. Without sort: open first, then by priority. */
export type AdminNeedSortField =
  | 'priority'
  | 'level'
  | 'country'
  | 'scope_type'
  | 'scope_key'
  | 'nodes_current'
  | 'nodes_wanted'
  | 'status'
  | 'opened_at'
  | 'closed_at';

/** The admin list of needs filters by status only. */
export interface AdminNeedListParams extends SortableListParams<AdminNeedSortField> {
  status?: 'open' | 'closed' | undefined;
}

function seg(value: string | number): string {
  return encodeURIComponent(String(value));
}

const ADMIN = '/api/admin/v1';

export function createAdminOpsApi({ get, post, patch, del }: AdminCallHelpers) {
  return {
    incidents: {
      list: (params?: AdminIncidentListParams, o?: RequestOptions) =>
        get<AdminIncident[]>(`${ADMIN}/incidents`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<AdminIncidentDetail>(`${ADMIN}/incidents/${seg(id)}`, undefined, o),
      create: (body: IncidentCreate, o?: RequestOptions) =>
        post<AdminIncident>(`${ADMIN}/incidents`, body, o),
      update: (id: string, body: Partial<IncidentPatch>, o?: RequestOptions) =>
        patch<AdminIncident>(`${ADMIN}/incidents/${seg(id)}`, body, o),
      addEvent: (id: string, body: Partial<IncidentEventCreate> & { message: string }, o?: RequestOptions) =>
        post<AdminIncidentEvent>(`${ADMIN}/incidents/${seg(id)}/events`, body, o),
    },
    anomalies: (params?: AnomalyListParams, o?: RequestOptions) =>
      get<Anomaly[]>(`${ADMIN}/anomalies`, params, o),
    correlation: (o?: RequestOptions) => get<Correlation>(`${ADMIN}/correlation`, undefined, o),
    externalStatus: (params?: ExternalStatusListParams, o?: RequestOptions) =>
      get<ExternalStatusEvent[]>(`${ADMIN}/external-status`, params, o),
    routing: {
      events: (params?: AdminRoutingEventListParams, o?: RequestOptions) =>
        get<AdminRoutingEvent[]>(`${ADMIN}/routing/events`, params, o),
      watchlist: {
        list: (params?: WatchlistListParams, o?: RequestOptions) =>
          get<WatchlistEntry[]>(`${ADMIN}/routing/watchlist`, params, o),
        get: (id: string, o?: RequestOptions) =>
          get<WatchlistEntry>(`${ADMIN}/routing/watchlist/${seg(id)}`, undefined, o),
        create: (body: WatchlistCreate, o?: RequestOptions) =>
          post<WatchlistEntry>(`${ADMIN}/routing/watchlist`, body, o),
        update: (id: string, body: Partial<WatchlistPatch>, o?: RequestOptions) =>
          patch<WatchlistEntry>(`${ADMIN}/routing/watchlist/${seg(id)}`, body, o),
        remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/routing/watchlist/${seg(id)}`, o),
      },
    },

    releases: {
      list: (params?: ReleaseListParams, o?: RequestOptions) => get<Release[]>(`${ADMIN}/releases`, params, o),
      get: (id: string, o?: RequestOptions) => get<Release>(`${ADMIN}/releases/${seg(id)}`, undefined, o),
      create: (body: Partial<ReleaseCreate> & Pick<ReleaseCreate, 'version' | 'channel'>, o?: RequestOptions) =>
        post<Release>(`${ADMIN}/releases`, body, o),
      update: (id: string, body: Partial<ReleasePatch>, o?: RequestOptions) =>
        patch<Release>(`${ADMIN}/releases/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/releases/${seg(id)}`, o),
    },
    rollouts: {
      list: (params?: RolloutListParams, o?: RequestOptions) => get<Rollout[]>(`${ADMIN}/rollouts`, params, o),
      get: (id: string, o?: RequestOptions) => get<Rollout>(`${ADMIN}/rollouts/${seg(id)}`, undefined, o),
      create: (body: Partial<RolloutCreate> & Pick<RolloutCreate, 'release_id'>, o?: RequestOptions) =>
        post<Rollout>(`${ADMIN}/rollouts`, body, o),
      update: (id: string, body: Partial<RolloutPatch>, o?: RequestOptions) =>
        patch<Rollout>(`${ADMIN}/rollouts/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/rollouts/${seg(id)}`, o),
    },
    pipeline: (o?: RequestOptions) => get<Pipeline>(`${ADMIN}/pipeline`, undefined, o),
    queues: (o?: RequestOptions) => get<QueueInfo[]>(`${ADMIN}/queues`, undefined, o),
    storage: {
      get: (o?: RequestOptions) => get<Storage>(`${ADMIN}/storage`, undefined, o),
      retention: (body: Partial<RetentionPatch>, o?: RequestOptions) =>
        patch<RetentionResult>(`${ADMIN}/storage/retention`, body, o),
    },
    logs: (params?: LogListParams, o?: RequestOptions) => get<Logs>(`${ADMIN}/logs`, params, o),

    reports: {
      list: (params?: ReportListParams, o?: RequestOptions) => get<Report[]>(`${ADMIN}/reports`, params, o),
      update: (id: string, body: Partial<ReportPatch>, o?: RequestOptions) =>
        patch<Report>(`${ADMIN}/reports/${seg(id)}`, body, o),
    },
    trust: (o?: RequestOptions) => get<Trust>(`${ADMIN}/trust`, undefined, o),
    community: {
      contributors: {
        list: (params?: ContributorListParams, o?: RequestOptions) =>
          get<AdminContributor[]>(`${ADMIN}/community/contributors`, params, o),
        get: (userId: string, o?: RequestOptions) =>
          get<AdminContributorDetail>(`${ADMIN}/community/contributors/${seg(userId)}`, undefined, o),
        /** Answers every award row of the contributor, revoked ones included. */
        achievement: (userId: string, body: AdminAchievementAction, o?: RequestOptions) =>
          post<AdminAward[]>(`${ADMIN}/community/contributors/${seg(userId)}/achievements`, body, o),
        moderate: (userId: string, body: { action: ModerationAction; reason: string }, o?: RequestOptions) =>
          post<AdminContributorDetail>(`${ADMIN}/community/contributors/${seg(userId)}/moderation`, body, o),
      },
      achievements: (o?: RequestOptions) =>
        get<(AchievementDefinition & { holders?: number })[]>(`${ADMIN}/community/achievements`, undefined, o),
      settings: {
        get: (o?: RequestOptions) => get<AdminCommunitySettings>(`${ADMIN}/community/settings`, undefined, o),
        update: (body: Partial<AdminCommunitySettings>, o?: RequestOptions) =>
          patch<AdminCommunitySettings>(`${ADMIN}/community/settings`, body, o),
      },
      needs: (params?: AdminNeedListParams, o?: RequestOptions) =>
        get<AdminCoverageNeed[]>(`${ADMIN}/community/needs`, params, o),
      recompute: (o?: RequestOptions) =>
        post<CommunityRecomputeStarted>(`${ADMIN}/community/recompute`, undefined, o),
      stats: (o?: RequestOptions) => get<CommunityStats>(`${ADMIN}/community/stats`, undefined, o),
      reservedHandles: {
        list: (params?: ListParams & { q?: Text }, o?: RequestOptions) =>
          get<ReservedHandle[]>(`${ADMIN}/community/reserved-handles`, params, o),
        create: (body: ReservedHandleCreate, o?: RequestOptions) =>
          post<ReservedHandle>(`${ADMIN}/community/reserved-handles`, body, o),
        remove: (handle: string, o?: RequestOptions) =>
          del(`${ADMIN}/community/reserved-handles/${seg(handle)}`, o),
      },
    },

    users: {
      list: (params?: UserListParams, o?: RequestOptions) => get<User[]>(`${ADMIN}/users`, params, o),
      get: (id: string, o?: RequestOptions) => get<UserDetail>(`${ADMIN}/users/${seg(id)}`, undefined, o),
      invite: (body: UserCreate, o?: RequestOptions) => post<User>(`${ADMIN}/users`, body, o),
      update: (id: string, body: Partial<UserPatch>, o?: RequestOptions) =>
        patch<User>(`${ADMIN}/users/${seg(id)}`, body, o),
      resetMfa: (id: string, o?: RequestOptions) => post<void>(`${ADMIN}/users/${seg(id)}/reset-mfa`, undefined, o),
      revokeSessions: (id: string, o?: RequestOptions) =>
        post<void>(`${ADMIN}/users/${seg(id)}/revoke-sessions`, undefined, o),
      sendPasswordReset: (id: string, o?: RequestOptions) =>
        post<void>(`${ADMIN}/users/${seg(id)}/send-password-reset`, undefined, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/users/${seg(id)}`, o),
    },
    roles: (o?: RequestOptions) => get<RoleInfo[]>(`${ADMIN}/roles`, undefined, o),
    apiKeys: {
      list: (params?: ApiKeyListParams, o?: RequestOptions) => get<AdminAPIKey[]>(`${ADMIN}/api-keys`, params, o),
      create: (body: APIKeyCreate, o?: RequestOptions) => post<CreatedAPIKey>(`${ADMIN}/api-keys`, body, o),
      rotate: (id: string, o?: RequestOptions) =>
        post<CreatedAPIKey>(`${ADMIN}/api-keys/${seg(id)}/rotate`, undefined, o),
      revoke: (id: string, o?: RequestOptions) => del(`${ADMIN}/api-keys/${seg(id)}`, o),
    },
    /** Tokens of the signed-in account for the read-only MCP endpoint (POST /api/admin/v1/mcp). */
    operatorTokens: {
      /** Newest first, revoked and expired ones included, at most 100. */
      list: (o?: RequestOptions) => get<OperatorToken[]>(`${ADMIN}/operator-tokens`, undefined, o),
      /** The answer carries the full token. The server shows it this one time only. */
      create: (body: OperatorTokenCreate, o?: RequestOptions) =>
        post<CreatedOperatorToken>(`${ADMIN}/operator-tokens`, body, o),
      revoke: (id: string, o?: RequestOptions) => del(`${ADMIN}/operator-tokens/${seg(id)}`, o),
    },
    audit: (params?: AuditListParams, o?: RequestOptions) => get<AuditLog[]>(`${ADMIN}/audit-logs`, params, o),
    notifications: {
      channels: {
        list: (o?: RequestOptions) => get<ManageChannel[]>(`${ADMIN}/notifications/channels`, undefined, o),
        create: (body: ChannelCreate, o?: RequestOptions) =>
          post<ManageChannel>(`${ADMIN}/notifications/channels`, body, o),
        update: (id: string, body: Partial<ChannelPatch>, o?: RequestOptions) =>
          patch<ManageChannel>(`${ADMIN}/notifications/channels/${seg(id)}`, body, o),
        remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/notifications/channels/${seg(id)}`, o),
        test: (id: string, o?: RequestOptions) =>
          post<ChannelTestResult>(`${ADMIN}/notifications/channels/${seg(id)}/test`, undefined, o),
      },
      rules: {
        list: (params?: { channel?: Text }, o?: RequestOptions) =>
          get<ManageRule[]>(`${ADMIN}/notifications/rules`, params, o),
        create: (body: RuleCreate, o?: RequestOptions) => post<ManageRule>(`${ADMIN}/notifications/rules`, body, o),
        update: (id: string, body: Partial<RulePatch>, o?: RequestOptions) =>
          patch<ManageRule>(`${ADMIN}/notifications/rules/${seg(id)}`, body, o),
        remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/notifications/rules/${seg(id)}`, o),
      },
      deliveries: (params?: DeliveryListParams, o?: RequestOptions) =>
        get<Delivery[]>(`${ADMIN}/notifications/deliveries`, params, o),
    },
    settings: {
      list: (o?: RequestOptions) => get<Setting[]>(`${ADMIN}/settings`, undefined, o),
      /** Object of key to value. All keys are stored or none. */
      update: (body: Record<string, unknown>, o?: RequestOptions) => patch<Setting[]>(`${ADMIN}/settings`, body, o),
    },
  };
}
