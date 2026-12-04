import type { ListParams, RequestOptions, SortableListParams } from './client';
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
} from './types-ops';
import type { AdminNode } from './types';

const ADMIN = '/api/admin/v1';

type Many<T> = T | readonly T[] | undefined;

/** The request helpers of createApiClient, handed in so this file adds endpoints without its own transport. */
export interface OpsHelpers {
  get: <T>(path: string, query?: object, options?: RequestOptions) => Promise<Envelope<T>>;
  post: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  patch: <T>(path: string, body?: unknown, options?: RequestOptions) => Promise<Envelope<T>>;
  del: (path: string, options?: RequestOptions) => Promise<Envelope<void>>;
}

export interface GroupListParams extends ListParams {
  q?: string | undefined;
  kind?: Many<'static' | 'dynamic'>;
}

export interface PolicyListParams extends ListParams {
  q?: string | undefined;
  group?: string | undefined;
  enabled?: boolean | undefined;
}

export interface EnrollmentTokenListParams extends ListParams {
  state?: Many<'active' | 'expired' | 'exhausted' | 'revoked'>;
}

export interface RegionListParams extends ListParams {
  level?: 'country' | 'region' | 'city' | undefined;
  country?: Many<string>;
}

export interface NetworkListParams extends ListParams {
  country?: Many<string>;
}

export interface AssignmentListParams extends ListParams {
  node?: Many<string>;
  target?: Many<string>;
  plan?: Many<string>;
  type?: Many<MeasurementType>;
  bucket?: Many<string>;
  active?: boolean | undefined;
}

export interface JobListParams extends ListParams {
  node?: Many<string>;
  target?: Many<string>;
  campaign?: Many<string>;
  status?: Many<string>;
  type?: Many<MeasurementType>;
}

export interface CampaignListParams extends ListParams {
  q?: string | undefined;
  status?: Many<string>;
  kind?: Many<string>;
  type?: Many<MeasurementType>;
  incident?: string | undefined;
}

export interface ProviderListParams extends ListParams {
  q?: string | undefined;
  kind?: Many<string>;
  country?: Many<string>;
}

export interface EntityListParams extends ListParams {
  q?: string | undefined;
  kind?: Many<string>;
  country?: Many<string>;
  provider?: Many<string>;
  source?: Many<string>;
  active?: boolean | undefined;
}

export interface BlocklistListParams extends ListParams {
  q?: string | undefined;
  kind?: Many<'cidr' | 'hostname' | 'domain_suffix' | 'asn'>;
  origin?: Many<'admin' | 'opt_out' | 'abuse_report' | 'system'>;
  in_force?: boolean | undefined;
}

export interface DiscoveryRunListParams extends ListParams {
  source?: Many<string>;
  status?: Many<'running' | 'success' | 'partial' | 'failed'>;
}

export type BlocklistPatch = Partial<Pick<BlocklistInput, 'reason' | 'requested_by' | 'expires_at'>>;

function seg(value: string | number): string {
  return encodeURIComponent(String(value));
}

/**
 * Admin endpoints of the operations area that have no typed function in client.ts yet. Spread
 * into `admin` by createApiClient.
 */
export function opsAdminApi({ get, post, patch, del }: OpsHelpers) {
  return {
    groups: {
      list: (params?: GroupListParams, o?: RequestOptions) => get<NodeGroup[]>(`${ADMIN}/node-groups`, params, o),
      get: (id: string, o?: RequestOptions) => get<NodeGroup>(`${ADMIN}/node-groups/${seg(id)}`, undefined, o),
      create: (body: NodeGroupInput, o?: RequestOptions) => post<NodeGroup>(`${ADMIN}/node-groups`, body, o),
      update: (id: string, body: NodeGroupPatch, o?: RequestOptions) =>
        patch<NodeGroup>(`${ADMIN}/node-groups/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/node-groups/${seg(id)}`, o),
      /** The nodes of a group, with the filters and sort orders of the node list. */
      members: (id: string, params?: SortableListParams & { q?: string | undefined }, o?: RequestOptions) =>
        get<AdminNode[]>(`${ADMIN}/node-groups/${seg(id)}/members`, params, o),
      /** Count and sample of the nodes a rule tree matches now. Stores nothing. */
      preview: (rules: unknown, o?: RequestOptions) =>
        post<NodeGroupPreview>(`${ADMIN}/node-groups/preview`, { rules }, o),
    },
    policies: {
      list: (params?: PolicyListParams, o?: RequestOptions) => get<NodePolicy[]>(`${ADMIN}/policies`, params, o),
      get: (id: string, o?: RequestOptions) => get<NodePolicy>(`${ADMIN}/policies/${seg(id)}`, undefined, o),
      create: (body: NodePolicyInput, o?: RequestOptions) => post<NodePolicy>(`${ADMIN}/policies`, body, o),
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
    registrations: (params?: ListParams, o?: RequestOptions) => get<Registrations>(`${ADMIN}/registrations`, params, o),
    regions: (params?: RegionListParams, o?: RequestOptions) => get<RegionSummary[]>(`${ADMIN}/regions`, params, o),
    networks: (params?: NetworkListParams, o?: RequestOptions) =>
      get<AdminNetworkSummary[]>(`${ADMIN}/networks`, params, o),
    assignments: (params?: AssignmentListParams, o?: RequestOptions) =>
      get<Assignment[]>(`${ADMIN}/assignments`, params, o),
    jobs: {
      list: (params?: JobListParams, o?: RequestOptions) => get<Job[]>(`${ADMIN}/jobs`, params, o),
      /** One job per node. */
      create: (body: JobCreate, o?: RequestOptions) => post<Job[]>(`${ADMIN}/jobs`, body, o),
      cancel: (id: string, o?: RequestOptions) => post<Job>(`${ADMIN}/jobs/${seg(id)}/cancel`, undefined, o),
    },
    campaigns: {
      list: (params?: CampaignListParams, o?: RequestOptions) => get<Campaign[]>(`${ADMIN}/campaigns`, params, o),
      get: (id: string, o?: RequestOptions) => get<Campaign>(`${ADMIN}/campaigns/${seg(id)}`, undefined, o),
      create: (body: CampaignInput, o?: RequestOptions) => post<Campaign>(`${ADMIN}/campaigns`, body, o),
      /** Edits, or pauses (status paused), continues (scheduled) and cancels (cancelled) a campaign. */
      update: (id: string, body: Partial<CampaignInput>, o?: RequestOptions) =>
        patch<Campaign>(`${ADMIN}/campaigns/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/campaigns/${seg(id)}`, o),
    },
    providers: {
      list: (params?: ProviderListParams, o?: RequestOptions) => get<Provider[]>(`${ADMIN}/providers`, params, o),
      get: (id: string, o?: RequestOptions) => get<Provider>(`${ADMIN}/providers/${seg(id)}`, undefined, o),
      create: (body: ProviderInput, o?: RequestOptions) => post<Provider>(`${ADMIN}/providers`, body, o),
      update: (id: string, body: Partial<ProviderInput>, o?: RequestOptions) =>
        patch<Provider>(`${ADMIN}/providers/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/providers/${seg(id)}`, o),
    },
    entities: (params?: EntityListParams, o?: RequestOptions) => get<Entity[]>(`${ADMIN}/entities`, params, o),
    blocklist: {
      list: (params?: BlocklistListParams, o?: RequestOptions) =>
        get<BlocklistEntry[]>(`${ADMIN}/blocklist`, params, o),
      /** Takes effect at once: matching targets are switched off and every node fetches a new plan. */
      create: (body: BlocklistInput, o?: RequestOptions) => post<BlocklistResult>(`${ADMIN}/blocklist`, body, o),
      update: (id: string, body: BlocklistPatch, o?: RequestOptions) =>
        patch<BlocklistEntry>(`${ADMIN}/blocklist/${seg(id)}`, body, o),
      remove: (id: string, o?: RequestOptions) => del(`${ADMIN}/blocklist/${seg(id)}`, o),
    },
    discovery: {
      /** Every source at once. Not paginated. */
      sources: (o?: RequestOptions) => get<DiscoverySource[]>(`${ADMIN}/discovery/sources`, undefined, o),
      sync: (id: string, o?: RequestOptions) =>
        post<DiscoverySyncStarted>(`${ADMIN}/discovery/sources/${seg(id)}/sync`, undefined, o),
      runs: (params?: DiscoveryRunListParams, o?: RequestOptions) =>
        get<DiscoveryRun[]>(`${ADMIN}/discovery/runs`, params, o),
    },
  };
}
