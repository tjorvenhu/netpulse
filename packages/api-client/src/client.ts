import { createAdminOpsApi } from './client-admin-ops';
import type { ApiRequest, Query, Transport } from './transport';
import type {
  AdminNode,
  AdminNodeDetail,
  AdminOverview,
  AdminTarget,
  CountryDetail,
  CountrySummary,
  CoverageReport,
  Envelope,
  GeoCity,
  GlobeData,
  GlobePoint,
  IncidentCategory,
  IncidentDetail,
  IncidentStatus,
  IncidentSummary,
  MeasurementPlan,
  MeasurementRow,
  MeasurementType,
  NetworkDetail,
  NetworkSummary,
  NetworkType,
  NodeAction,
  NodeAssignment,
  NodeEvent,
  NodeHealth,
  NodeStatus,
  Overview,
  Ownership,
  PlanSimulation,
  ProbeCell,
  Range,
  RoutingEventSummary,
  SchedulerStatus,
  ServerInstance,
  ServerUpdateJob,
  ServerUpdateRequest,
  ServerUpdateStatus,
  Series,
  SessionInfo,
  Severity,
  SiteMeta,
  SystemHealth,
  TargetCategory,
  TargetDetail,
  TargetStats,
  TargetStatus,
  TimeseriesResponse,
  TrustLevel,
  UserSavedView,
  UserSavedViewCreate,
  UserSavedViewPatch,
  UserSavedViewScope,
} from './types';
import type {
  AccountDeletionExecuted,
  AccountDeletionOptions,
  AccountDeletionResult,
  AdminRecord,
  ApiKey,
  ApiKeyCreate,
  BulkNodeRequest,
  BulkNodeResult,
  CloudProviderStats,
  DeleteAccountRequest,
  DeletionStatus,
  ErasureListParams,
  ExploreResult,
  LatencyMatrix,
  LoginRequest,
  MeasurementErasure,
  MfaVerifyRequest,
  NotificationChannel,
  NotificationChannelCreate,
  NotificationChannelUpdate,
  NotificationChannelConfirm,
  NotificationChannelVerifyResult,
  NotificationRule,
  NotificationRuleCreate,
  NotificationRuleUpdate,
  PendingAccountDeletion,
  PlatformStatus,
  RegistryEntity,
  Replay,
  ReportCreate,
  ReportReceipt,
  SavedView,
  SavedViewCreate,
  SavedViewPatch,
  SavedViewScope,
  SearchResponse,
} from './types-additions';
import { opsAdminApi } from './client-ops';
import type {
  NodeActionResult,
  PlanInput,
  SchedulerRunStarted,
  TargetHistoryEntry,
  TargetInput,
  TargetNode,
  TargetReview,
  TargetValidation,
} from './types-ops';
import type {
  CreatedAPIKey,
  Export as AccountExport,
  MFADisableRequest,
  MFAEnabledResponse,
  MFAStatus,
  Passkey,
  PasskeyAssertion,
  PasskeyOptions,
  PasskeyRegistered,
  RecoveryCodesRequest,
  RecoveryCodesResponse,
  RegisterRequest,
  SessionView,
  StatusResponse,
  TOTPSetup,
} from './types-public';
import type {
  AdminOrganization,
  AdminOrganizationDetail,
  MyInvitation,
  Organization,
  OrganizationDetail,
  OrganizationInvitation,
  OrganizationKind,
  OrganizationMember,
  OrganizationNode,
  OrganizationStatus,
  OrganizationToken,
  OrganizationTokenCreated,
  PublicOrganization,
} from './types-organizations';
import type {
  AchievementDefinition,
  CommunityOverview,
  ContributorDashboard,
  ContributorNode,
  ContributorNodePatch,
  ContributorProfileSettings,
  CoverageMap,
  CoverageNeed,
  Leaderboard,
  LeaderboardBoard,
  LeaderboardPeriod,
  NeedLevel,
  PublicContributor,
} from './types-community';

/** Sort fields of GET /organizations (admin). */
export type AdminOrganizationSortField =
  | 'name'
  | 'slug'
  | 'kind'
  | 'status'
  | 'members'
  | 'active_nodes'
  | 'created_at'
  | 'updated_at';

export interface AdminOrganizationListParams extends SortableListParams<AdminOrganizationSortField> {
  q?: string | undefined;
  status?: Many<OrganizationStatus>;
  kind?: Many<OrganizationKind>;
}

export interface AdminOrganizationUpdate {
  name?: string | undefined;
  kind?: OrganizationKind | undefined;
  is_public?: boolean | undefined;
  status?: OrganizationStatus | undefined;
  suspended_reason?: string | undefined;
}

const PUBLIC = '/api/v1';
const ADMIN = '/api/admin/v1';

export interface RequestOptions {
  signal?: AbortSignal | undefined;
}

/** Parameters every paginated list endpoint understands (docs/api/contract.md, "Lists"). */
export interface ListParams {
  /** Default 50, at most 200. */
  limit?: number | undefined;
  cursor?: string | null | undefined;
}

/** GET /api/v1/me/saved-views. Default order: by name. */
export interface UserSavedViewListParams extends SortableListParams<
  'name' | 'created_at' | 'updated_at'
> {
  scope?: Many<UserSavedViewScope>;
}

/** Lists that the server sorts on request. The others answer in a fixed order. */
export interface SortableListParams<Field extends string = string> extends ListParams {
  /** "field" or "-field". */
  sort?: Field | `-${Field}` | undefined;
}

/** GET /nodes/{id}/events. Severity sorts by weight, not alphabetically. */
export interface NodeEventListParams extends SortableListParams<'at' | 'kind' | 'severity'> {
  kind?: string | readonly string[] | undefined;
  severity?:
    'info' | 'warning' | 'critical' | readonly ('info' | 'warning' | 'critical')[] | undefined;
}

/** GET /nodes/{id}/assignments. */
export interface NodeAssignmentListParams extends SortableListParams<
  'target' | 'plan' | 'type' | 'interval_sec' | 'priority' | 'score' | 'distance_km' | 'created_at'
> {
  active?: boolean | undefined;
}

type Many<T> = T | readonly T[] | undefined;

/** Sort fields of the public GET /incidents. Default `-started_at`. */
export type IncidentSortField =
  | 'started_at'
  | 'updated_at'
  | 'resolved_at'
  | 'severity'
  | 'status'
  | 'title'
  | 'nodes_affected'
  | 'asns_affected';

/** Sort fields of GET /networks. Default `-nodes_online`. Measured values cannot be sorted. */
export type PublicNetworkSortField =
  | 'nodes_online'
  | 'asn'
  | 'name'
  | 'country'
  | 'network_type'
  | 'prefixes_v4'
  | 'prefixes_v6';

/** Sort fields of GET /dns and GET /services. Default `name`. */
export type PublicTargetSortField = 'name' | 'slug' | 'category' | 'provider';

/** Sort fields of GET /ixps. Default `name`. */
export type IxpSortField = 'name' | 'country' | 'city' | 'asn' | 'provider';

/** Sort fields of GET /community/needs. Default `-priority`. */
export type NeedSortField = 'priority' | 'level' | 'country' | 'scope_type' | 'nodes_wanted';

export interface IncidentListParams extends SortableListParams<IncidentSortField> {
  status?: Many<IncidentStatus>;
  severity?: Many<Severity>;
  category?: Many<IncidentCategory>;
  country?: Many<string>;
  asn?: Many<number>;
  from?: string | undefined;
  to?: string | undefined;
}

export type TimeseriesMetric =
  'availability' | 'latency' | 'loss' | 'measurements' | 'nodes' | 'dns_latency';

export interface TimeseriesParams {
  range?: Range | undefined;
  from?: string | undefined;
  to?: string | undefined;
  target?: string | undefined;
  category?: TargetCategory | undefined;
  country?: string | undefined;
  asn?: number | undefined;
  ip_version?: 4 | 6 | undefined;
  type?: MeasurementType | undefined;
}

export interface RoutingEventListParams extends ListParams {
  kind?: Many<RoutingEventSummary['kind']>;
  severity?: Many<Severity>;
  asn?: Many<number>;
  range?: Range | undefined;
  from?: string | undefined;
  to?: string | undefined;
}

export interface LatencyMatrixParams {
  range?: Range | undefined;
  from?: string | undefined;
  to?: string | undefined;
  ip_version?: 4 | 6 | undefined;
  type?: Many<MeasurementType>;
}

/** Dimensions of GET /api/v1/measurements. */
export type ExploreDimension = 'time' | 'target' | 'type' | 'ip_version' | 'country' | 'asn';

/** Metrics of GET /api/v1/measurements. Counts are always given, measured values can be null. */
export type ExploreMetric =
  | 'measurements'
  | 'success_rate'
  | 'latency_p50'
  | 'latency_p90'
  | 'latency_p95'
  | 'latency_p99'
  | 'latency_avg'
  | 'loss_pct'
  | 'nodes'
  | 'asns'
  /** Median Mbit/s of the throughput tests of the group, null below the coverage thresholds of those tests. */
  | 'throughput_mbps'
  | 'throughput_upload_mbps';

/** Orders of GET /api/v1/measurements. "time" only with group_by time, and then only "time". */
export type ExploreSort = 'time' | '-measurements' | '-nodes' | 'success_rate' | '-latency_p50';

export interface ExploreParams {
  group_by?: Many<ExploreDimension>;
  metric?: Many<ExploreMetric>;
  sort?: ExploreSort | undefined;
  /** Default 100, at most 1000 without an API key. */
  limit?: number | undefined;
  range?: Range | undefined;
  from?: string | undefined;
  to?: string | undefined;
  /** Target slugs. */
  target?: Many<string>;
  category?: Many<TargetCategory>;
  country?: Many<string>;
  asn?: Many<number>;
  ip_version?: 4 | 6 | undefined;
  type?: Many<MeasurementType>;
}

export type GlobeLayer =
  'nodes' | 'anchors' | 'incidents' | 'links' | 'facilities' | 'countries' | 'bgp';

/** GET /api/admin/v1/geo/cities. */
export interface GeoCityParams {
  /** Name, ASCII name or German or English name, without case and accents. Empty: the largest places. */
  q?: string | undefined;
  /** One ISO 3166-1 alpha-2 code. */
  country?: string | undefined;
  /** 1 to 50, default 20. */
  limit?: number | undefined;
}

export interface AdminNodeListParams extends SortableListParams {
  q?: string | undefined;
  status?: Many<NodeStatus>;
  health?: Many<NodeHealth>;
  country?: Many<string>;
  asn?: Many<number>;
  network_type?: Many<NetworkType>;
  ownership?: Many<Ownership>;
  role?: Many<'probe' | 'anchor'>;
  trust_level?: Many<TrustLevel>;
  tag?: Many<string>;
  version?: Many<string>;
  group?: Many<string>;
  ipv6?: boolean | undefined;
}

/** Sort fields of GET /targets (default `name`) and /targets/pending (default `created_at`). */
export type TargetSortField = 'name' | 'slug' | 'host' | 'priority' | 'created_at' | 'updated_at';

export interface AdminTargetListParams extends SortableListParams<TargetSortField> {
  q?: string | undefined;
  status?: Many<TargetStatus>;
  category?: Many<TargetCategory>;
  country?: Many<string>;
  provider?: Many<string>;
  asn?: Many<number>;
  enabled?: boolean | undefined;
  protocol?: Many<MeasurementType>;
  tag?: Many<string>;
  source?: Many<string>;
  scope?: Many<AdminTarget['scope']>;
  anchor?: boolean | undefined;
}

/** Sort fields of GET /plans. Default `name`. */
export type PlanSortField =
  | 'name'
  | 'status'
  | 'type'
  | 'bucket'
  | 'priority'
  | 'interval_sec'
  | 'created_at'
  | 'updated_at'
  | 'targets'
  | 'nodes'
  | 'assignments';

/** Sort fields of GET /targets/{id}/nodes. Default `node`. */
export type TargetNodeSortField =
  | 'node'
  | 'status'
  | 'country'
  | 'asn'
  | 'network_type'
  | 'plan'
  | 'type'
  | 'interval_sec'
  | 'distance_km'
  | 'score';

export type TargetNodeListParams = SortableListParams<TargetNodeSortField>;

export interface AdminPlanListParams extends SortableListParams<PlanSortField> {
  q?: string | undefined;
  status?: Many<MeasurementPlan['status']>;
  type?: Many<MeasurementType>;
  bucket?: Many<string>;
  built_in?: boolean | undefined;
}

export interface AdminMeasurementListParams extends ListParams {
  node?: string | undefined;
  target?: string | undefined;
  type?: Many<MeasurementType>;
  success?: boolean | undefined;
  country?: Many<string>;
  asn?: Many<number>;
  ip_version?: 4 | 6 | undefined;
  error_class?: Many<string>;
  /** RFC 3339. The window spans at most 24 hours. Default: the last hour. */
  from?: string | undefined;
  to?: string | undefined;
}

/** One value per filter. */
export interface NeedListParams extends SortableListParams<NeedSortField> {
  country?: string | undefined;
  scope_type?: CoverageNeed['scope_type'] | undefined;
  level?: Exclude<NeedLevel, 'none'> | undefined;
}

/**
 * Admin lists whose row shape the contract does not define yet. They are served as AdminRecord
 * and rendered generically. Give an endpoint a type in the contract, then move it out of here
 * into a typed function.
 */
export type AdminRecordResource =
  | 'node-groups'
  | 'policies'
  | 'enrollment-tokens'
  | 'regions'
  | 'networks'
  | 'jobs'
  | 'campaigns'
  | 'assignments'
  | 'providers'
  | 'entities'
  | 'blocklist'
  | 'discovery/sources'
  | 'discovery/runs'
  | 'anomalies'
  | 'routing/watchlist'
  | 'external-status'
  | 'releases'
  | 'rollouts'
  | 'queues'
  | 'logs'
  | 'registrations'
  | 'reports'
  | 'users'
  | 'roles'
  | 'api-keys'
  | 'audit-logs'
  | 'notifications/channels'
  | 'notifications/rules';

/** Admin endpoints that return one object whose shape the contract does not define yet. */
export type AdminDocumentResource =
  'correlation' | 'pipeline' | 'storage' | 'settings' | 'trust' | 'community/stats';

export type ModerationAction =
  'hide' | 'unhide' | 'reset_handle' | 'exclude_from_leaderboard' | 'include';

function seg(value: string | number): string {
  return encodeURIComponent(String(value));
}

/**
 * The typed client. One function per endpoint of docs/api/contract.md and
 * docs/api/contract-community.md. Every function resolves with the Envelope and rejects with an
 * ApiError.
 *
 * Adding an endpoint is one line: pick get/post/patch/put/del, the path and the type.
 */
export function createApiClient(transport: Transport) {
  const call = <T>(
    method: ApiRequest['method'],
    path: string,
    query?: object,
    body?: unknown,
    options?: RequestOptions,
  ): Promise<Envelope<T>> =>
    transport.request<T>({
      method,
      path,
      query: query as Query | undefined,
      body,
      signal: options?.signal,
    });

  const get = <T>(path: string, query?: object, options?: RequestOptions) =>
    call<T>('GET', path, query, undefined, options);
  const post = <T>(path: string, body?: unknown, options?: RequestOptions) =>
    call<T>('POST', path, undefined, body, options);
  const put = <T>(path: string, body?: unknown, options?: RequestOptions) =>
    call<T>('PUT', path, undefined, body, options);
  const patch = <T>(path: string, body?: unknown, options?: RequestOptions) =>
    call<T>('PATCH', path, undefined, body, options);
  const del = (path: string, options?: RequestOptions) =>
    call<void>('DELETE', path, undefined, undefined, options);

  /**
   * Passkeys and the second factor, the same on both sites. The browser part (navigator.credentials)
   * is in webauthn.ts: begin returns the options for it, finish takes its answer.
   */
  const passkeyAuth = (base: string) => ({
    /** Which second factors the account has, and whether a passkey works on this site. */
    mfaStatus: (o?: RequestOptions) => get<MFAStatus>(`${base}/auth/mfa`, undefined, o),
    /** Options for navigator.credentials.get: second factor, or proof for new recovery codes. */
    mfaPasskeyBegin: (o?: RequestOptions) =>
      post<PasskeyOptions>(`${base}/auth/mfa/passkey/begin`, undefined, o),
    mfaPasskeyVerify: (body: PasskeyAssertion, o?: RequestOptions) =>
      post<SessionInfo>(`${base}/auth/mfa/passkey/verify`, body, o),
    /** Options for a sign-in with a passkey (no email needed). */
    passkeyLoginBegin: (o?: RequestOptions) =>
      post<PasskeyOptions>(`${base}/auth/passkeys/login/begin`, undefined, o),
    /** A passkey counts as both factors. */
    passkeyLoginFinish: (body: PasskeyAssertion, o?: RequestOptions) =>
      post<SessionInfo>(`${base}/auth/passkeys/login/finish`, body, o),
    passkeys: {
      list: (o?: RequestOptions) => get<Passkey[]>(`${base}/auth/passkeys`, undefined, o),
      /** Needs the password. Answers the options for navigator.credentials.create. */
      registerBegin: (password: string, o?: RequestOptions) =>
        post<PasskeyOptions>(`${base}/auth/passkeys/register/begin`, { password }, o),
      /** 201. The first second factor of an account also returns recovery codes, once. */
      registerFinish: (
        body: { challenge_id: string; name: string; credential: unknown },
        o?: RequestOptions,
      ) => post<PasskeyRegistered>(`${base}/auth/passkeys/register/finish`, body, o),
      rename: (id: string, name: string, o?: RequestOptions) =>
        patch<Passkey>(`${base}/auth/passkeys/${seg(id)}`, { name }, o),
      /** Needs the password. Refused (409) for the last factor of a role that requires one. */
      remove: (id: string, password: string, o?: RequestOptions) =>
        call<void>('DELETE', `${base}/auth/passkeys/${seg(id)}`, undefined, { password }, o),
    },
  });

  /**
   * Password and authenticator app of the own account, the same on both sites. All of them work
   * before the session may do anything else, so a first sign-in can complete itself.
   */
  const ownAccountAuth = (base: string) => ({
    /** Clears password_change_required. Field errors on current_password and new_password. */
    passwordChange: (
      body: { current_password: string; new_password: string },
      o?: RequestOptions,
    ) => post<SessionInfo>(`${base}/auth/password/change`, body, o),
    /** A new secret for the authenticator app. 409 when the app is already enabled. */
    mfaSetup: (o?: RequestOptions) => post<TOTPSetup>(`${base}/auth/mfa/setup`, undefined, o),
    /** The first code of the app turns it on. The recovery codes come back once. */
    mfaEnable: (code: string, o?: RequestOptions) =>
      post<MFAEnabledResponse>(`${base}/auth/mfa/enable`, { code }, o),
    /**
     * Needs a TOTP code, or a passkey check (mfaPasskeyBegin, then the assertion here with an
     * empty code). The old recovery codes stop working.
     */
    mfaRecoveryCodes: (code: string | RecoveryCodesRequest, o?: RequestOptions) =>
      post<RecoveryCodesResponse>(
        `${base}/auth/mfa/recovery-codes`,
        typeof code === 'string' ? { code } : code,
        o,
      ),
  });

  const publicApi = {
    meta: (o?: RequestOptions) => get<SiteMeta>(`${PUBLIC}/meta`, undefined, o),
    status: (o?: RequestOptions) => get<PlatformStatus>(`${PUBLIC}/status`, undefined, o),
    overview: (o?: RequestOptions) => get<Overview>(`${PUBLIC}/overview`, undefined, o),
    globe: (layers?: readonly GlobeLayer[], o?: RequestOptions) =>
      get<GlobeData>(`${PUBLIC}/globe`, { layers }, o),
    /** Globe and platform statistics as of a past time (at most 90 days back). */
    replay: (at: string, o?: RequestOptions) => get<Replay>(`${PUBLIC}/replay`, { at }, o),
    timeseries: (metric: TimeseriesMetric, params?: TimeseriesParams, o?: RequestOptions) =>
      get<TimeseriesResponse>(`${PUBLIC}/timeseries/${seg(metric)}`, params, o),

    incidents: {
      list: (params?: IncidentListParams, o?: RequestOptions) =>
        get<IncidentSummary[]>(`${PUBLIC}/incidents`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<IncidentDetail>(`${PUBLIC}/incidents/${seg(id)}`, undefined, o),
    },
    countries: {
      /** Every country at once, most nodes online first. Not paginated. */
      list: (o?: RequestOptions) => get<CountrySummary[]>(`${PUBLIC}/countries`, undefined, o),
      get: (code: string, o?: RequestOptions) =>
        get<CountryDetail>(`${PUBLIC}/countries/${seg(code)}`, undefined, o),
    },
    networks: {
      list: (
        params?: SortableListParams<PublicNetworkSortField> & { q?: string | undefined },
        o?: RequestOptions,
      ) => get<NetworkSummary[]>(`${PUBLIC}/networks`, params, o),
      get: (asn: number, o?: RequestOptions) =>
        get<NetworkDetail>(`${PUBLIC}/networks/${seg(asn)}`, undefined, o),
    },
    dns: {
      list: (params?: SortableListParams<PublicTargetSortField>, o?: RequestOptions) =>
        get<TargetStats[]>(`${PUBLIC}/dns`, params, o),
      get: (slug: string, o?: RequestOptions) =>
        get<TargetDetail>(`${PUBLIC}/dns/${seg(slug)}`, undefined, o),
    },
    cloud: {
      list: (o?: RequestOptions) => get<CloudProviderStats[]>(`${PUBLIC}/cloud`, undefined, o),
    },
    services: {
      list: (params?: SortableListParams<PublicTargetSortField>, o?: RequestOptions) =>
        get<TargetStats[]>(`${PUBLIC}/services`, params, o),
    },
    ixps: {
      list: (params?: SortableListParams<IxpSortField>, o?: RequestOptions) =>
        get<RegistryEntity[]>(`${PUBLIC}/ixps`, params, o),
      get: (slug: string, o?: RequestOptions) =>
        get<RegistryEntity>(`${PUBLIC}/ixps/${seg(slug)}`, undefined, o),
    },
    targets: {
      get: (slug: string, o?: RequestOptions) =>
        get<TargetDetail>(`${PUBLIC}/targets/${seg(slug)}`, undefined, o),
    },
    coverage: (o?: RequestOptions) => get<CoverageReport>(`${PUBLIC}/coverage`, undefined, o),
    probes: (o?: RequestOptions) => get<ProbeCell[]>(`${PUBLIC}/probes`, undefined, o),
    anchors: (o?: RequestOptions) => get<GlobePoint[]>(`${PUBLIC}/anchors`, undefined, o),
    routing: {
      events: (params?: RoutingEventListParams, o?: RequestOptions) =>
        get<RoutingEventSummary[]>(`${PUBLIC}/routing/events`, params, o),
      stats: (
        params?: { range?: Range | undefined; ip_version?: 4 | 6 | undefined },
        o?: RequestOptions,
      ) => get<TimeseriesResponse>(`${PUBLIC}/routing/stats`, params, o),
    },
    latencyMatrix: (params?: LatencyMatrixParams, o?: RequestOptions) =>
      get<LatencyMatrix>(`${PUBLIC}/latency-matrix`, params, o),
    /** Explore: aggregated measurements grouped by whitelisted dimensions. */
    measurements: (params?: ExploreParams, o?: RequestOptions) =>
      get<ExploreResult>(`${PUBLIC}/measurements`, params, o),

    auth: {
      login: (body: LoginRequest, o?: RequestOptions) =>
        post<SessionInfo>(`${PUBLIC}/auth/login`, body, o),
      /** 202: the account waits for the confirmation of its address. Same answer for known addresses. */
      register: (body: RegisterRequest, o?: RequestOptions) =>
        post<StatusResponse>(`${PUBLIC}/auth/register`, body, o),
      verifyEmail: (token: string, o?: RequestOptions) =>
        post<void>(`${PUBLIC}/auth/verify-email`, { token }, o),
      /** 202 for every address. */
      passwordForgot: (email: string, o?: RequestOptions) =>
        post<StatusResponse>(`${PUBLIC}/auth/password/forgot`, { email }, o),
      passwordReset: (body: { token: string; new_password: string }, o?: RequestOptions) =>
        post<void>(`${PUBLIC}/auth/password/reset`, body, o),
      mfaVerify: (body: MfaVerifyRequest, o?: RequestOptions) =>
        post<SessionInfo>(`${PUBLIC}/auth/mfa/verify`, body, o),
      /** Not for roles that require a second factor (409). A recovery code works as code. */
      mfaDisable: (body: MFADisableRequest, o?: RequestOptions) =>
        post<SessionInfo>(`${PUBLIC}/auth/mfa/disable`, body, o),
      ...ownAccountAuth(PUBLIC),
      ...passkeyAuth(PUBLIC),
      sessions: {
        list: (o?: RequestOptions) => get<SessionView[]>(`${PUBLIC}/auth/sessions`, undefined, o),
        revoke: (id: string, o?: RequestOptions) => del(`${PUBLIC}/auth/sessions/${seg(id)}`, o),
      },
      logout: (o?: RequestOptions) => post<void>(`${PUBLIC}/auth/logout`, undefined, o),
    },
    me: {
      session: (o?: RequestOptions) => get<SessionInfo>(`${PUBLIC}/me`, undefined, o),
      /** Everything stored about the account (6 per hour). */
      export: (o?: RequestOptions) => get<AccountExport>(`${PUBLIC}/me/export`, undefined, o),
      /** What a deletion of the account would do, and how it is confirmed. */
      deletionOptions: (o?: RequestOptions) =>
        get<AccountDeletionOptions>(`${PUBLIC}/me/deletion`, undefined, o),
      /** Mails a single-use code that confirms the deletion (3 per 10 minutes). 202. */
      deletionCode: (o?: RequestOptions) =>
        post<DeletionStatus>(`${PUBLIC}/me/deletion/code`, undefined, o),
      /**
       * Schedules the deletion after the grace period (signed out everywhere, nodes paused), or
       * deletes at once with `immediately`. A string is the password. Staff accounts: 403.
       */
      deleteAccount: (body: string | DeleteAccountRequest, o?: RequestOptions) =>
        call<AccountDeletionResult>(
          'DELETE',
          `${PUBLIC}/me`,
          undefined,
          typeof body === 'string' ? { password: body } : body,
          o,
        ),
      /** The token of the link in the confirmation mail. Works once, without a session. */
      cancelDeletion: (token: string, o?: RequestOptions) =>
        post<DeletionStatus>(`${PUBLIC}/account/deletion/cancel`, { token }, o),
      /** Requests to delete the stored measurements of own nodes, newest first. */
      erasures: (o?: RequestOptions) =>
        get<MeasurementErasure[]>(`${PUBLIC}/me/erasures`, undefined, o),
      /** Deletes the stored measurements of an own node (10 per hour). An open request is returned. 202. */
      eraseNodeMeasurements: (nodeId: string, o?: RequestOptions) =>
        post<MeasurementErasure>(`${PUBLIC}/me/nodes/${seg(nodeId)}/erase-measurements`, undefined, o),
      /** Own saved views (Explore). At most 50 per account, the query at most 8 KiB. */
      savedViews: {
        list: (params?: UserSavedViewListParams, o?: RequestOptions) =>
          get<UserSavedView[]>(`${PUBLIC}/me/saved-views`, params, o),
        /** 201. 409 when the name is taken or the account has 50 views. */
        create: (body: UserSavedViewCreate, o?: RequestOptions) =>
          post<UserSavedView>(`${PUBLIC}/me/saved-views`, body, o),
        update: (id: string, body: UserSavedViewPatch, o?: RequestOptions) =>
          patch<UserSavedView>(`${PUBLIC}/me/saved-views/${seg(id)}`, body, o),
        remove: (id: string, o?: RequestOptions) => del(`${PUBLIC}/me/saved-views/${seg(id)}`, o),
      },
      /** Own API keys, revoked ones included, newest first. At most 10 active keys. */
      apiKeys: {
        list: (o?: RequestOptions) => get<ApiKey[]>(`${PUBLIC}/me/api-keys`, undefined, o),
        /** 201. `key` is the only time the full key is shown. */
        create: (body: ApiKeyCreate, o?: RequestOptions) =>
          post<CreatedAPIKey>(`${PUBLIC}/me/api-keys`, body, o),
        revoke: (id: string, o?: RequestOptions) => del(`${PUBLIC}/me/api-keys/${seg(id)}`, o),
        /** Revokes the key and creates a new one with the same settings, shown once. */
        rotate: (id: string, o?: RequestOptions) =>
          post<CreatedAPIKey>(`${PUBLIC}/me/api-keys/${seg(id)}/rotate`, undefined, o),
      },
      /** Own notification channels and rules. The configuration of a channel is write-only. */
      notifications: {
        channels: {
          list: (o?: RequestOptions) =>
            get<NotificationChannel[]>(`${PUBLIC}/me/notifications/channels`, undefined, o),
          create: (body: NotificationChannelCreate, o?: RequestOptions) =>
            post<NotificationChannel>(`${PUBLIC}/me/notifications/channels`, body, o),
          update: (id: string, body: NotificationChannelUpdate, o?: RequestOptions) =>
            patch<NotificationChannel>(`${PUBLIC}/me/notifications/channels/${seg(id)}`, body, o),
          /** The rules of the channel are deleted with it. */
          remove: (id: string, o?: RequestOptions) =>
            del(`${PUBLIC}/me/notifications/channels/${seg(id)}`, o),
          /**
           * Sends a test message (method "test": verified when accepted) or, for an email
           * channel, a code (method "code": then call confirm). 503 where no notifier runs.
           */
          verify: (id: string, o?: RequestOptions) =>
            post<NotificationChannelVerifyResult>(
              `${PUBLIC}/me/notifications/channels/${seg(id)}/verify`,
              undefined,
              o,
            ),
          confirm: (id: string, body: NotificationChannelConfirm, o?: RequestOptions) =>
            post<NotificationChannel>(
              `${PUBLIC}/me/notifications/channels/${seg(id)}/confirm`,
              body,
              o,
            ),
        },
        rules: {
          list: (o?: RequestOptions) =>
            get<NotificationRule[]>(`${PUBLIC}/me/notifications/rules`, undefined, o),
          create: (body: NotificationRuleCreate, o?: RequestOptions) =>
            post<NotificationRule>(`${PUBLIC}/me/notifications/rules`, body, o),
          update: (id: string, body: NotificationRuleUpdate, o?: RequestOptions) =>
            patch<NotificationRule>(`${PUBLIC}/me/notifications/rules/${seg(id)}`, body, o),
          remove: (id: string, o?: RequestOptions) =>
            del(`${PUBLIC}/me/notifications/rules/${seg(id)}`, o),
        },
      },
      /** Organizations of the account: owner, admin or member. */
      organizations: {
        list: (o?: RequestOptions) =>
          get<Organization[]>(`${PUBLIC}/me/organizations`, undefined, o),
        /** 201. Without slug one is made from the name. */
        create: (
          body: { name: string; slug?: string | undefined; is_public?: boolean | undefined },
          o?: RequestOptions,
        ) => post<Organization>(`${PUBLIC}/me/organizations`, body, o),
        get: (id: string, o?: RequestOptions) =>
          get<OrganizationDetail>(`${PUBLIC}/me/organizations/${seg(id)}`, undefined, o),
        /** Owner and admins. */
        update: (
          id: string,
          body: { name?: string | undefined; is_public?: boolean | undefined },
          o?: RequestOptions,
        ) => patch<Organization>(`${PUBLIC}/me/organizations/${seg(id)}`, body, o),
        /** Owner, with the password. Nodes still in service are retired. */
        remove: (id: string, password: string, o?: RequestOptions) =>
          call<void>('DELETE', `${PUBLIC}/me/organizations/${seg(id)}`, undefined, { password }, o),
        /** Owner and admins; only the owner invites admins. The address gets a mail. */
        invite: (
          id: string,
          body: { email: string; role?: 'admin' | 'member' | undefined },
          o?: RequestOptions,
        ) =>
          post<OrganizationInvitation>(
            `${PUBLIC}/me/organizations/${seg(id)}/invitations`,
            body,
            o,
          ),
        revokeInvitation: (id: string, invitationId: string, o?: RequestOptions) =>
          del(`${PUBLIC}/me/organizations/${seg(id)}/invitations/${seg(invitationId)}`, o),
        /** Owner only. Ownership moves with transfer. */
        setRole: (id: string, userId: string, role: 'admin' | 'member', o?: RequestOptions) =>
          patch<OrganizationMember>(
            `${PUBLIC}/me/organizations/${seg(id)}/members/${seg(userId)}`,
            { role },
            o,
          ),
        removeMember: (id: string, userId: string, o?: RequestOptions) =>
          del(`${PUBLIC}/me/organizations/${seg(id)}/members/${seg(userId)}`, o),
        /** Not for the owner (409). */
        leave: (id: string, o?: RequestOptions) =>
          post<void>(`${PUBLIC}/me/organizations/${seg(id)}/leave`, undefined, o),
        /** Owner, with the password. The old owner becomes admin. */
        transfer: (id: string, body: { user_id: string; password: string }, o?: RequestOptions) =>
          post<Organization>(`${PUBLIC}/me/organizations/${seg(id)}/transfer`, body, o),
        nodes: (id: string, o?: RequestOptions) =>
          get<OrganizationNode[]>(`${PUBLIC}/me/organizations/${seg(id)}/nodes`, undefined, o),
        retireNode: (id: string, nodeId: string, o?: RequestOptions) =>
          del(`${PUBLIC}/me/organizations/${seg(id)}/nodes/${seg(nodeId)}`, o),
        tokens: {
          list: (id: string, o?: RequestOptions) =>
            get<OrganizationToken[]>(
              `${PUBLIC}/me/organizations/${seg(id)}/enrollment-tokens`,
              undefined,
              o,
            ),
          /** 201. `token` is the only time the secret is shown. */
          create: (
            id: string,
            body: {
              label: string;
              max_uses?: number | null | undefined;
              expires_at?: string | null | undefined;
            },
            o?: RequestOptions,
          ) =>
            post<OrganizationTokenCreated>(
              `${PUBLIC}/me/organizations/${seg(id)}/enrollment-tokens`,
              body,
              o,
            ),
          revoke: (id: string, tokenId: string, o?: RequestOptions) =>
            del(`${PUBLIC}/me/organizations/${seg(id)}/enrollment-tokens/${seg(tokenId)}`, o),
        },
        /** Open invitations to the address of the account. */
        invitations: {
          list: (o?: RequestOptions) =>
            get<MyInvitation[]>(`${PUBLIC}/me/organization-invitations`, undefined, o),
          accept: (id: string, o?: RequestOptions) =>
            post<Organization>(
              `${PUBLIC}/me/organization-invitations/${seg(id)}/accept`,
              undefined,
              o,
            ),
          decline: (id: string, o?: RequestOptions) =>
            post<void>(`${PUBLIC}/me/organization-invitations/${seg(id)}/decline`, undefined, o),
        },
      },
    },

    /** Organizations that chose to show their name. */
    organizations: {
      list: (o?: RequestOptions) =>
        get<PublicOrganization[]>(`${PUBLIC}/organizations`, undefined, o),
      get: (slug: string, o?: RequestOptions) =>
        get<PublicOrganization>(`${PUBLIC}/organizations/${seg(slug)}`, undefined, o),
    },

    /** Opt-out, abuse and data removal reports. No account needed, 5 per hour and address. */
    reports: {
      create: (body: ReportCreate, o?: RequestOptions) =>
        post<ReportReceipt>(`${PUBLIC}/reports`, body, o),
    },

    community: {
      overview: (o?: RequestOptions) => get<CommunityOverview>(`${PUBLIC}/community`, undefined, o),
      leaderboard: (
        params?: {
          board?: LeaderboardBoard | undefined;
          period?: LeaderboardPeriod | undefined;
          limit?: number | undefined;
        },
        o?: RequestOptions,
      ) => get<Leaderboard>(`${PUBLIC}/community/leaderboard`, params, o),
      contributor: (handle: string, o?: RequestOptions) =>
        get<PublicContributor>(`${PUBLIC}/community/contributors/${seg(handle)}`, undefined, o),
      achievements: (o?: RequestOptions) =>
        get<AchievementDefinition[]>(`${PUBLIC}/community/achievements`, undefined, o),
      coverageMap: (o?: RequestOptions) =>
        get<CoverageMap>(`${PUBLIC}/community/coverage-map`, undefined, o),
      needs: {
        list: (params?: NeedListParams, o?: RequestOptions) =>
          get<CoverageNeed[]>(`${PUBLIC}/community/needs`, params, o),
        get: (id: string, o?: RequestOptions) =>
          get<CoverageNeed>(`${PUBLIC}/community/needs/${seg(id)}`, undefined, o),
      },
    },

    /** The signed-in contributor (docs/api/contract-community.md, "Signed in"). */
    contributor: {
      dashboard: (o?: RequestOptions) =>
        get<ContributorDashboard>(`${PUBLIC}/me/contributor`, undefined, o),
      saveProfile: (
        body: Pick<
          ContributorProfileSettings,
          | 'handle'
          | 'display_name'
          | 'bio'
          | 'website'
          | 'is_public'
          | 'on_leaderboard'
          | 'show_countries'
          | 'show_networks'
          | 'show_since'
        >,
        o?: RequestOptions,
      ) => put<ContributorProfileSettings>(`${PUBLIC}/me/contributor/profile`, body, o),
      deleteProfile: (o?: RequestOptions) => del(`${PUBLIC}/me/contributor/profile`, o),
      /** Profile, nodes, score, history, distinctions and pledges as JSON. */
      export: (o?: RequestOptions) =>
        get<Record<string, unknown>>(`${PUBLIC}/me/contributor/export`, undefined, o),
      nodes: {
        list: (o?: RequestOptions) =>
          get<ContributorNode[]>(`${PUBLIC}/me/contributor/nodes`, undefined, o),
        get: (id: string, o?: RequestOptions) =>
          get<ContributorNode & { history: Series[] }>(
            `${PUBLIC}/me/contributor/nodes/${seg(id)}`,
            undefined,
            o,
          ),
        update: (id: string, body: ContributorNodePatch, o?: RequestOptions) =>
          patch<ContributorNode>(`${PUBLIC}/me/contributor/nodes/${seg(id)}`, body, o),
        /** With erase_measurements the stored measurements of the node are deleted as well. */
        retire: (id: string, params?: { erase_measurements?: boolean }, o?: RequestOptions) =>
          call<void>('DELETE', `${PUBLIC}/me/contributor/nodes/${seg(id)}`, params, undefined, o),
        claim: (code: string, o?: RequestOptions) =>
          post<ContributorNode>(`${PUBLIC}/me/contributor/nodes/claim`, { code }, o),
      },
      pledges: {
        create: (needId: string, o?: RequestOptions) =>
          post<{ need: CoverageNeed; created_at: string; status: string }>(
            `${PUBLIC}/me/contributor/pledges`,
            { need_id: needId },
            o,
          ),
        withdraw: (needId: string, o?: RequestOptions) =>
          del(`${PUBLIC}/me/contributor/pledges/${seg(needId)}`, o),
      },
    },
  };

  const adminApi = {
    auth: {
      login: (body: LoginRequest, o?: RequestOptions) =>
        post<SessionInfo>(`${ADMIN}/auth/login`, body, o),
      mfaVerify: (body: MfaVerifyRequest, o?: RequestOptions) =>
        post<SessionInfo>(`${ADMIN}/auth/mfa/verify`, body, o),
      logout: (o?: RequestOptions) => post<void>(`${ADMIN}/auth/logout`, undefined, o),
      session: (o?: RequestOptions) => get<SessionInfo>(`${ADMIN}/session`, undefined, o),
      ...ownAccountAuth(ADMIN),
      ...passkeyAuth(ADMIN),
    },
    /** Organizations of contributors: read with community.read, moderate with community.write. */
    organizations: {
      list: (params?: AdminOrganizationListParams, o?: RequestOptions) =>
        get<AdminOrganization[]>(`${ADMIN}/organizations`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<AdminOrganizationDetail>(`${ADMIN}/organizations/${seg(id)}`, undefined, o),
      /** A suspension needs suspended_reason; it revokes the open enrollment tokens. */
      update: (id: string, body: AdminOrganizationUpdate, o?: RequestOptions) =>
        patch<AdminOrganization>(`${ADMIN}/organizations/${seg(id)}`, body, o),
      /** Nodes still in service are retired. */
      remove: (id: string, reason: string, o?: RequestOptions) =>
        call<void>('DELETE', `${ADMIN}/organizations/${seg(id)}`, undefined, { reason }, o),
    },
    overview: (o?: RequestOptions) => get<AdminOverview>(`${ADMIN}/overview`, undefined, o),
    health: (o?: RequestOptions) => get<SystemHealth>(`${ADMIN}/system/health`, undefined, o),
    /** A server process that stopped reporting for good: its reports go, its platform problem ends. Needs settings.write. */
    retireInstance: (instance: string, o?: RequestOptions) =>
      post<ServerInstance>(`${ADMIN}/system/instances/${seg(instance)}/retire`, undefined, o),
    /** The server update through the host updater (docs/operations/deployment.md, "Updates"). */
    update: {
      /** Installed and available version, the state of the host updater and the running or last update. */
      status: (o?: RequestOptions) => get<ServerUpdateStatus>(`${ADMIN}/system/update`, undefined, o),
      /**
       * Asks the host updater to update the stack to `version` (the available one, or the installed one
       * to repair). Needs system.update. Answers 202 with the job in state requested; 409 while one runs.
       */
      request: (body: ServerUpdateRequest, o?: RequestOptions) =>
        post<ServerUpdateJob>(`${ADMIN}/system/update`, body, o),
    },
    /** `q` needs 2 to 100 characters. Results per kind, only kinds the role may read. */
    search: (q: string, params?: { limit?: number | undefined }, o?: RequestOptions) =>
      get<SearchResponse>(`${ADMIN}/search`, { q, ...params }, o),

    /** Data rights: scheduled account deletions and requests to delete stored measurements. */
    dataRights: {
      /** Accounts whose deletion is scheduled, soonest first (users.read). */
      deletions: (o?: RequestOptions) =>
        get<PendingAccountDeletion[]>(`${ADMIN}/account-deletions`, undefined, o),
      /** The paused nodes measure again and the user gets a mail (users.write). */
      cancelDeletion: (userId: string, o?: RequestOptions) =>
        post<void>(`${ADMIN}/account-deletions/${seg(userId)}/cancel`, undefined, o),
      /** Deletes the account now (users.write). */
      executeDeletion: (userId: string, o?: RequestOptions) =>
        post<AccountDeletionExecuted>(`${ADMIN}/account-deletions/${seg(userId)}/execute`, undefined, o),
      erasures: (params?: ErasureListParams, o?: RequestOptions) =>
        get<MeasurementErasure[]>(`${ADMIN}/erasures`, params, o),
      erasure: (id: string, o?: RequestOptions) =>
        get<MeasurementErasure>(`${ADMIN}/erasures/${seg(id)}`, undefined, o),
      /** Every table that carries the node id (nodes.write, 30 per hour). 202. */
      eraseNode: (nodeId: string, o?: RequestOptions) =>
        post<MeasurementErasure>(`${ADMIN}/nodes/${seg(nodeId)}/erase-measurements`, undefined, o),
      /** The targets the blocklist entry covers (blocklist.write, 30 per hour). 202. */
      eraseBlocklisted: (entryId: string, o?: RequestOptions) =>
        post<MeasurementErasure>(`${ADMIN}/blocklist/${seg(entryId)}/erase-measurements`, undefined, o),
    },

    nodes: {
      list: (params?: AdminNodeListParams, o?: RequestOptions) =>
        get<AdminNode[]>(`${ADMIN}/nodes`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<AdminNodeDetail>(`${ADMIN}/nodes/${seg(id)}`, undefined, o),
      /** The node as it is after the action, and the job id of a diagnostic. */
      action: (id: string, action: NodeAction, o?: RequestOptions) =>
        post<NodeActionResult>(`${ADMIN}/nodes/${seg(id)}/actions`, action, o),
      bulk: (body: BulkNodeRequest, o?: RequestOptions) =>
        post<BulkNodeResult>(`${ADMIN}/nodes/bulk`, body, o),
      events: (id: string, params?: NodeEventListParams, o?: RequestOptions) =>
        get<NodeEvent[]>(`${ADMIN}/nodes/${seg(id)}/events`, params, o),
      assignments: (id: string, params?: NodeAssignmentListParams, o?: RequestOptions) =>
        get<NodeAssignment[]>(`${ADMIN}/nodes/${seg(id)}/assignments`, params, o),
      measurements: (id: string, params?: ListParams, o?: RequestOptions) =>
        get<MeasurementRow[]>(`${ADMIN}/nodes/${seg(id)}/measurements`, params, o),
      /** Heartbeat metrics of the node: CPU, memory, queue, traffic, clock offset, heartbeat gap. */
      metrics: (
        id: string,
        params?: { range?: Range | undefined; from?: string | undefined; to?: string | undefined },
        o?: RequestOptions,
      ) => get<TimeseriesResponse>(`${ADMIN}/nodes/${seg(id)}/metrics`, params, o),
      /** CSV with the same filters as the list. */
      exportCsv: (params?: Omit<AdminNodeListParams, 'limit' | 'cursor'>, o?: RequestOptions) =>
        transport.text({
          method: 'GET',
          path: `${ADMIN}/nodes/export.csv`,
          query: params as Query | undefined,
          signal: o?.signal,
        }),
    },

    coverage: (o?: RequestOptions) => get<CoverageReport>(`${ADMIN}/coverage`, undefined, o),

    geo: {
      /** The GeoNames gazetteer behind the city_id of set_location (nodes.write). */
      cities: (params?: GeoCityParams, o?: RequestOptions) =>
        get<GeoCity[]>(`${ADMIN}/geo/cities`, params, o),
    },

    measurements: {
      list: (params?: AdminMeasurementListParams, o?: RequestOptions) =>
        get<MeasurementRow[]>(`${ADMIN}/measurements`, params, o),
    },
    plans: {
      list: (params?: AdminPlanListParams, o?: RequestOptions) =>
        get<MeasurementPlan[]>(`${ADMIN}/plans`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<MeasurementPlan>(`${ADMIN}/plans/${seg(id)}`, undefined, o),
      /** A new plan starts as a draft. */
      create: (body: PlanInput, o?: RequestOptions) =>
        post<MeasurementPlan>(`${ADMIN}/plans`, body, o),
      /** Changes the named fields. status takes "archived" or, for an archived plan, "draft". */
      update: (id: string, body: Partial<PlanInput>, o?: RequestOptions) =>
        patch<MeasurementPlan>(`${ADMIN}/plans/${seg(id)}`, body, o),
      /** Only a plan that is not built in and not active. */
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/plans/${seg(id)}`, o),
      simulate: (body: Partial<PlanInput>, o?: RequestOptions) =>
        post<PlanSimulation>(`${ADMIN}/plans/simulate`, body, o),
      activate: (id: string, o?: RequestOptions) =>
        post<MeasurementPlan>(`${ADMIN}/plans/${seg(id)}/activate`, undefined, o),
      pause: (id: string, o?: RequestOptions) =>
        post<MeasurementPlan>(`${ADMIN}/plans/${seg(id)}/pause`, undefined, o),
    },
    scheduler: {
      status: (o?: RequestOptions) => get<SchedulerStatus>(`${ADMIN}/scheduler`, undefined, o),
      run: (o?: RequestOptions) =>
        post<SchedulerRunStarted>(`${ADMIN}/scheduler/run`, undefined, o),
      /** Every node stops measuring. The reason (3 to 200 characters) goes to the nodes and the audit log. */
      emergencyStop: (body: { reason: string }, o?: RequestOptions) =>
        post<SchedulerStatus>(`${ADMIN}/scheduler/emergency-stop`, body, o),
      /** Lifts the emergency stop. Needs the permission scheduler.emergency_reset. */
      resume: (body?: { reason?: string }, o?: RequestOptions) =>
        post<SchedulerStatus>(`${ADMIN}/scheduler/resume`, body ?? {}, o),
    },

    targets: {
      list: (params?: AdminTargetListParams, o?: RequestOptions) =>
        get<AdminTarget[]>(`${ADMIN}/targets`, params, o),
      pending: (params?: Omit<AdminTargetListParams, 'status'>, o?: RequestOptions) =>
        get<AdminTarget[]>(`${ADMIN}/targets/pending`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<AdminTarget>(`${ADMIN}/targets/${seg(id)}`, undefined, o),
      /** A new target starts in review. */
      create: (body: TargetInput, o?: RequestOptions) =>
        post<AdminTarget>(`${ADMIN}/targets`, body, o),
      /** Changes the named fields. A new host sends an approved target back to review. */
      update: (id: string, body: Partial<TargetInput>, o?: RequestOptions) =>
        patch<AdminTarget>(`${ADMIN}/targets/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/targets/${seg(id)}`, o),
      /**
       * approve (from pending_review, rejected, disabled), reject (from pending_review), disable
       * (from pending_review, approved), opt_out (from any but opted_out). Every action but
       * approve needs a note of at least 3 characters.
       */
      review: (
        id: string,
        body: {
          action: 'approve' | 'reject' | 'disable' | 'opt_out';
          note: string;
          approval_basis?: TargetReview['approval_basis'];
        },
        o?: RequestOptions,
      ) => post<AdminTarget>(`${ADMIN}/targets/${seg(id)}/review`, body, o),
      validate: (id: string, o?: RequestOptions) =>
        post<TargetValidation>(`${ADMIN}/targets/${seg(id)}/validate`, undefined, o),
      /** source_id is merged into target_id, which stays. */
      merge: (body: { source_id: string; target_id: string }, o?: RequestOptions) =>
        post<AdminTarget>(`${ADMIN}/targets/merge`, body, o),
      history: (id: string, params?: ListParams, o?: RequestOptions) =>
        get<TargetHistoryEntry[]>(`${ADMIN}/targets/${seg(id)}/history`, params, o),
      nodes: (id: string, params?: TargetNodeListParams, o?: RequestOptions) =>
        get<TargetNode[]>(`${ADMIN}/targets/${seg(id)}/nodes`, params, o),
    },

    /** Own views and the views others shared. Only the owner changes or deletes a view. */
    savedViews: {
      list: (scope?: SavedViewScope | readonly SavedViewScope[], o?: RequestOptions) =>
        get<SavedView[]>(`${ADMIN}/saved-views`, { scope }, o),
      create: (body: SavedViewCreate & { scope: SavedViewScope }, o?: RequestOptions) =>
        post<SavedView>(`${ADMIN}/saved-views`, body, o),
      update: (id: string, body: Partial<SavedViewPatch>, o?: RequestOptions) =>
        patch<SavedView>(`${ADMIN}/saved-views/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/saved-views/${seg(id)}`, o),
    },

    ...opsAdminApi({ get, post, patch, put, del }),

    /** Lists without a typed row shape in the contract. See AdminRecordResource. */
    records: (
      resource: AdminRecordResource,
      params?: ListParams & { q?: string | undefined },
      o?: RequestOptions,
    ) => get<AdminRecord[]>(`${ADMIN}/${resource}`, params, o),
    /** Single objects without a typed shape in the contract. See AdminDocumentResource. */
    document: (resource: AdminDocumentResource, o?: RequestOptions) =>
      get<Record<string, unknown>>(`${ADMIN}/${resource}`, undefined, o),

    ...createAdminOpsApi({ get, post, patch, put, del }),
  };

  return { public: publicApi, admin: adminApi, transport };
}

export type ApiClient = ReturnType<typeof createApiClient>;
