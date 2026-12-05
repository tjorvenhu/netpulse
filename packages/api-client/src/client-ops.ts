import type { RequestOptions, SortableListParams } from './client';
import type { Envelope, MeasurementType } from './types';
import type {
  AdminNetworkSummary,
  Assignment,
  BlocklistEntry,
  BlocklistInput,
  BlocklistResult,
  Campaign,
  CampaignInput,
  DiscoveryRun,
  DiscoverySource,
  DiscoverySourceUpdate,
  DiscoverySyncStarted,
  EnrollmentToken,
  EnrollmentTokenCreated,
  EnrollmentTokenInput,
  Entity,
  Job,
  JobCreate,
  NodeCommand,
  NodeGroup,
  NodeGroupInput,
  NodeGroupPatch,
  NodeGroupPreview,
  NodePolicy,
  NodePolicyInput,
  NodePolicyPatch,
  Provider,
  ProviderInput,
  RegionSummary,
  Registrations,
  SourceCredential,
  SourceCredentialChange,
  SourceCredentialInput,
} from './types-ops';
import type { AdminNode } from './types';

const ADMIN = '/api/admin/v1';

type Many<T> = T | readonly T[] | undefined;

/** The request helpers of createApiClient, handed in so this file adds endpoints without its own transport. */
export interface OpsHelpers {
  get: <T>(path: string, query?: object, options?: RequestOptions) => Promise<Envelope<T>>;
  post: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  patch: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  put: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  del: (path: string, options?: RequestOptions) => Promise<Envelope<void>>;
}

/** Sort fields of GET /node-groups. */
export type GroupSortField =
  'slug' | 'name' | 'kind' | 'members' | 'policies' | 'created_at' | 'updated_at';

export interface GroupListParams extends SortableListParams<GroupSortField> {
  q?: string | undefined;
  kind?: Many<'static' | 'dynamic'>;
}

/** Sort fields of GET /policies. */
export type PolicySortField =
  'priority' | 'name' | 'group' | 'enabled' | 'created_at' | 'updated_at';

export interface PolicyListParams extends SortableListParams<PolicySortField> {
  q?: string | undefined;
  group?: string | undefined;
  enabled?: boolean | undefined;
}

/** Sort fields of GET /enrollment-tokens. */
export type EnrollmentTokenSortField = 'created_at' | 'label' | 'state' | 'uses' | 'expires_at';

export interface EnrollmentTokenListParams extends SortableListParams<EnrollmentTokenSortField> {
  state?: Many<'active' | 'expired' | 'exhausted' | 'revoked'>;
}

/** Sort fields of GET /regions. */
export type RegionSortField = 'country' | 'nodes' | 'asns' | 'ipv6_nodes';

export interface RegionListParams extends SortableListParams<RegionSortField> {
  level?: 'country' | 'region' | 'city' | undefined;
  country?: Many<string>;
}

/** Sort fields of GET /networks (admin). */
export type NetworkSortField = 'asn' | 'name' | 'nodes' | 'countries' | 'ipv6_nodes';

export interface NetworkListParams extends SortableListParams<NetworkSortField> {
  country?: Many<string>;
}

/** Sort fields of GET /registrations (the pending nodes). */
export type RegistrationSortField =
  | 'registered_at'
  | 'name'
  | 'country'
  | 'asn'
  | 'network_type'
  | 'ownership'
  | 'agent_version';

export type RegistrationListParams = SortableListParams<RegistrationSortField>;

/** Sort fields of GET /assignments. Default `id` (creation order). */
export type AssignmentSortField =
  | 'id'
  | 'node'
  | 'target'
  | 'plan'
  | 'type'
  | 'bucket'
  | 'priority'
  | 'interval_sec'
  | 'distance_km'
  | 'score';

export interface AssignmentListParams extends SortableListParams<AssignmentSortField> {
  node?: Many<string>;
  target?: Many<string>;
  plan?: Many<string>;
  type?: Many<MeasurementType>;
  bucket?: Many<string>;
  active?: boolean | undefined;
}

/** Sort fields of GET /jobs. Default `-created_at`. */
export type JobSortField =
  | 'created_at'
  | 'not_before'
  | 'not_after'
  | 'completed_at'
  | 'status'
  | 'type'
  | 'priority'
  | 'results_received'
  | 'node'
  | 'target';

export interface JobListParams extends SortableListParams<JobSortField> {
  node?: Many<string>;
  target?: Many<string>;
  campaign?: Many<string>;
  status?: Many<string>;
  type?: Many<MeasurementType>;
}

/** Sort fields of GET /campaigns. Default `-created_at`. */
export type CampaignSortField =
  | 'created_at'
  | 'updated_at'
  | 'starts_at'
  | 'ends_at'
  | 'name'
  | 'status'
  | 'kind'
  | 'type'
  | 'max_jobs';

export interface CampaignListParams extends SortableListParams<CampaignSortField> {
  q?: string | undefined;
  status?: Many<string>;
  kind?: Many<string>;
  type?: Many<MeasurementType>;
  incident?: string | undefined;
}

/** Sort fields of GET /providers. Default `slug`. */
export type ProviderSortField =
  'slug' | 'name' | 'kind' | 'country' | 'source' | 'created_at' | 'updated_at' | 'targets';

export interface ProviderListParams extends SortableListParams<ProviderSortField> {
  q?: string | undefined;
  kind?: Many<string>;
  country?: Many<string>;
}

/** Sort fields of GET /entities. Default `name`. */
export type EntitySortField =
  | 'name'
  | 'slug'
  | 'kind'
  | 'country'
  | 'asn'
  | 'provider'
  | 'source'
  | 'active'
  | 'created_at'
  | 'updated_at'
  | 'targets';

export interface EntityListParams extends SortableListParams<EntitySortField> {
  q?: string | undefined;
  kind?: Many<string>;
  country?: Many<string>;
  provider?: Many<string>;
  source?: Many<string>;
  active?: boolean | undefined;
}

/** Sort fields of GET /blocklist. Default `-created_at`. */
export type BlocklistSortField = 'created_at' | 'expires_at' | 'kind' | 'value' | 'origin';

export interface BlocklistListParams extends SortableListParams<BlocklistSortField> {
  q?: string | undefined;
  kind?: Many<'cidr' | 'hostname' | 'domain_suffix' | 'asn'>;
  origin?: Many<'admin' | 'opt_out' | 'abuse_report' | 'system'>;
  in_force?: boolean | undefined;
}

/** Sort fields of GET /discovery/runs. Default `-started_at`. */
export type DiscoveryRunSortField =
  | 'started_at'
  | 'finished_at'
  | 'source'
  | 'status'
  | 'items_seen'
  | 'items_created'
  | 'items_updated';

export interface DiscoveryRunListParams extends SortableListParams<DiscoveryRunSortField> {
  source?: Many<string>;
  status?: Many<'running' | 'success' | 'partial' | 'failed'>;
}

export type BlocklistPatch = Partial<
  Pick<BlocklistInput, 'reason' | 'requested_by' | 'expires_at'>
>;

function seg(value: string | number): string {
  return encodeURIComponent(String(value));
}

/**
 * Admin endpoints of the operations area that have no typed function in client.ts yet. Spread
 * into `admin` by createApiClient.
 */
export function opsAdminApi({ get, post, patch, put, del }: OpsHelpers) {
  return {
    groups: {
      list: (params?: GroupListParams, o?: RequestOptions) =>
        get<NodeGroup[]>(`${ADMIN}/node-groups`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<NodeGroup>(`${ADMIN}/node-groups/${seg(id)}`, undefined, o),
      create: (body: NodeGroupInput, o?: RequestOptions) =>
        post<NodeGroup>(`${ADMIN}/node-groups`, body, o),
      update: (id: string, body: NodeGroupPatch, o?: RequestOptions) =>
        patch<NodeGroup>(`${ADMIN}/node-groups/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/node-groups/${seg(id)}`, o),
      /** The nodes of a group, with the filters and sort orders of the node list. */
      members: (
        id: string,
        params?: SortableListParams & { q?: string | undefined },
        o?: RequestOptions,
      ) => get<AdminNode[]>(`${ADMIN}/node-groups/${seg(id)}/members`, params, o),
      /** Count and sample of the nodes a rule tree matches now. Stores nothing. */
      preview: (rules: unknown, o?: RequestOptions) =>
        post<NodeGroupPreview>(`${ADMIN}/node-groups/preview`, { rules }, o),
    },
    policies: {
      list: (params?: PolicyListParams, o?: RequestOptions) =>
        get<NodePolicy[]>(`${ADMIN}/policies`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<NodePolicy>(`${ADMIN}/policies/${seg(id)}`, undefined, o),
      create: (body: NodePolicyInput, o?: RequestOptions) =>
        post<NodePolicy>(`${ADMIN}/policies`, body, o),
      update: (id: string, body: NodePolicyPatch, o?: RequestOptions) =>
        patch<NodePolicy>(`${ADMIN}/policies/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/policies/${seg(id)}`, o),
    },
    enrollmentTokens: {
      list: (params?: EnrollmentTokenListParams, o?: RequestOptions) =>
        get<EnrollmentToken[]>(`${ADMIN}/enrollment-tokens`, params, o),
      /** The answer carries the secret. It is shown once and never again. */
      create: (body: EnrollmentTokenInput, o?: RequestOptions) =>
        post<EnrollmentTokenCreated>(`${ADMIN}/enrollment-tokens`, body, o),
      revoke: (id: string, o?: RequestOptions) => del(`${ADMIN}/enrollment-tokens/${seg(id)}`, o),
    },
    /** Commands queued for a node that it has not fetched with a heartbeat yet, oldest first. */
    nodeCommands: (id: string, o?: RequestOptions) =>
      get<NodeCommand[]>(`${ADMIN}/nodes/${seg(id)}/commands`, undefined, o),
    /** Nodes waiting for approval and unverified accounts. */
    registrations: (params?: RegistrationListParams, o?: RequestOptions) =>
      get<Registrations>(`${ADMIN}/registrations`, params, o),
    regions: (params?: RegionListParams, o?: RequestOptions) =>
      get<RegionSummary[]>(`${ADMIN}/regions`, params, o),
    networks: (params?: NetworkListParams, o?: RequestOptions) =>
      get<AdminNetworkSummary[]>(`${ADMIN}/networks`, params, o),
    assignments: (params?: AssignmentListParams, o?: RequestOptions) =>
      get<Assignment[]>(`${ADMIN}/assignments`, params, o),
    jobs: {
      list: (params?: JobListParams, o?: RequestOptions) => get<Job[]>(`${ADMIN}/jobs`, params, o),
      /** One job per node. */
      create: (body: JobCreate, o?: RequestOptions) => post<Job[]>(`${ADMIN}/jobs`, body, o),
      cancel: (id: string, o?: RequestOptions) =>
        post<Job>(`${ADMIN}/jobs/${seg(id)}/cancel`, undefined, o),
    },
    campaigns: {
      list: (params?: CampaignListParams, o?: RequestOptions) =>
        get<Campaign[]>(`${ADMIN}/campaigns`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<Campaign>(`${ADMIN}/campaigns/${seg(id)}`, undefined, o),
      create: (body: CampaignInput, o?: RequestOptions) =>
        post<Campaign>(`${ADMIN}/campaigns`, body, o),
      /** Edits, or pauses (status paused), continues (scheduled) and cancels (cancelled) a campaign. */
      update: (id: string, body: Partial<CampaignInput>, o?: RequestOptions) =>
        patch<Campaign>(`${ADMIN}/campaigns/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/campaigns/${seg(id)}`, o),
    },
    providers: {
      list: (params?: ProviderListParams, o?: RequestOptions) =>
        get<Provider[]>(`${ADMIN}/providers`, params, o),
      get: (id: string, o?: RequestOptions) =>
        get<Provider>(`${ADMIN}/providers/${seg(id)}`, undefined, o),
      create: (body: ProviderInput, o?: RequestOptions) =>
        post<Provider>(`${ADMIN}/providers`, body, o),
      update: (id: string, body: Partial<ProviderInput>, o?: RequestOptions) =>
        patch<Provider>(`${ADMIN}/providers/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/providers/${seg(id)}`, o),
    },
    entities: (params?: EntityListParams, o?: RequestOptions) =>
      get<Entity[]>(`${ADMIN}/entities`, params, o),
    blocklist: {
      list: (params?: BlocklistListParams, o?: RequestOptions) =>
        get<BlocklistEntry[]>(`${ADMIN}/blocklist`, params, o),
      /** Takes effect at once: matching targets are switched off and every node fetches a new plan. */
      create: (body: BlocklistInput, o?: RequestOptions) =>
        post<BlocklistResult>(`${ADMIN}/blocklist`, body, o),
      update: (id: string, body: BlocklistPatch, o?: RequestOptions) =>
        patch<BlocklistEntry>(`${ADMIN}/blocklist/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/blocklist/${seg(id)}`, o),
    },
    discovery: {
      /** Every source at once. Not paginated. */
      sources: (o?: RequestOptions) =>
        get<DiscoverySource[]>(`${ADMIN}/discovery/sources`, undefined, o),
      /** Switches a source on or off. Needs settings.write: running a source is a licence decision. */
      update: (id: string, body: DiscoverySourceUpdate, o?: RequestOptions) =>
        patch<DiscoverySource>(`${ADMIN}/discovery/sources/${seg(id)}`, body, o),
      sync: (id: string, o?: RequestOptions) =>
        post<DiscoverySyncStarted>(`${ADMIN}/discovery/sources/${seg(id)}/sync`, undefined, o),
      runs: (params?: DiscoveryRunListParams, o?: RequestOptions) =>
        get<DiscoveryRun[]>(`${ADMIN}/discovery/runs`, params, o),
      /**
       * Credentials and connection settings of the sources. Secret values are write-only: the
       * answers carry where the active value comes from and a hint, never the value.
       */
      credentials: {
        list: (o?: RequestOptions) =>
          get<SourceCredential[]>(`${ADMIN}/discovery/credentials`, undefined, o),
        /** Stored encrypted. Wins over the environment variable from the next run on. */
        set: (sourceId: string, key: string, body: SourceCredentialInput, o?: RequestOptions) =>
          put<SourceCredentialChange>(
            `${ADMIN}/discovery/sources/${seg(sourceId)}/credentials/${seg(key)}`,
            body,
            o,
          ),
        /** Removes the stored value. The environment variable applies again. */
        clear: (sourceId: string, key: string, o?: RequestOptions) =>
          del(`${ADMIN}/discovery/sources/${seg(sourceId)}/credentials/${seg(key)}`, o),
      },
    },
  };
}
