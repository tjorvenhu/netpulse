import type {
  AdminNodeListParams,
  NetworkType,
  NodeHealth,
  NodeStatus,
  Ownership,
  SavedViewScope,
  SavedViewState,
  TrustLevel,
} from '@netpulse/api-client';

/**
 * Search, filters and sort of the node list as plain data. The server page reads them from the
 * URL for the first page, the client view keeps them in the URL and in saved views. Filter ids
 * are the query parameters of GET /api/admin/v1/nodes, so a saved view, the URL and the request
 * use the same names.
 */

export type NodeFilters = Record<string, string[]>;

export interface NodeSort {
  id: string;
  desc: boolean;
}

export const FILTER_KEYS = [
  'status',
  'health',
  'ownership',
  'role',
  'trust_level',
  'network_type',
  'country',
  'version',
  'ipv6',
  'asn',
] as const;

/** Columns the API can sort by. The ids are the sort fields of the endpoint. */
export const SORTABLE = new Set<string>([
  'status',
  'name',
  'display_name',
  'health',
  'ownership',
  'role',
  'trust_level',
  'country',
  'region_name',
  'asn',
  'isp',
  'network_type',
  'agent_version',
  'agent_os',
  'agent_arch',
  'last_heartbeat_at',
  'uptime_sec',
  'measurements_per_min',
  'error_rate',
  'cpu_percent',
  'memory_rss_mb',
  'traffic_bytes_day',
  'trust_score',
]);

export const DEFAULT_SORT: NodeSort = { id: 'name', desc: false };
export const PAGE_SIZE = 100;
export const SAVED_VIEW_SCOPE: SavedViewScope = 'admin.nodes';

function stringList(value: unknown): string[] | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.filter((entry): entry is string => typeof entry === 'string');
}

/**
 * The table state stored in the query of a saved view. The server keeps any JSON object there,
 * so fields of the wrong type are left out instead of trusted.
 */
export function readSavedViewState(query: Record<string, unknown>): SavedViewState {
  const state: SavedViewState = {};
  if (typeof query.q === 'string') state.q = query.q;
  if (typeof query.sort === 'string') state.sort = query.sort;
  if (typeof query.dense === 'boolean') state.dense = query.dense;
  const columns = stringList(query.columns);
  if (columns) state.columns = columns;
  const filters = query.filters;
  if (filters !== null && typeof filters === 'object' && !Array.isArray(filters)) {
    const out: Record<string, string[]> = {};
    for (const [key, entry] of Object.entries(filters as Record<string, unknown>)) {
      const values = stringList(entry);
      if (values) out[key] = values;
    }
    state.filters = out;
  }
  return state;
}

/** "field" or "-field" to a sort, when the field is sortable. */
export function parseSort(value: string | undefined | null): NodeSort | null {
  if (!value) return null;
  const desc = value.startsWith('-');
  const id = desc ? value.slice(1) : value;
  return SORTABLE.has(id) ? { id, desc } : null;
}

export function formatSort(sort: NodeSort | null): string | undefined {
  return sort ? `${sort.desc ? '-' : ''}${sort.id}` : undefined;
}

function first(value: string | string[] | undefined): string | undefined {
  return Array.isArray(value) ? value[0] : value;
}

function split(value: string | string[] | undefined): string[] {
  const parts = Array.isArray(value) ? value : value === undefined ? [] : [value];
  return parts
    .flatMap((part) => part.split(','))
    .map((part) => part.trim())
    .filter((part) => part !== '');
}

/** Drops empty and unknown filters, so equal states compare equal. */
export function cleanFilters(filters: NodeFilters | undefined): NodeFilters {
  const out: NodeFilters = {};
  if (!filters) return out;
  for (const key of FILTER_KEYS) {
    const values = filters[key];
    if (values && values.length > 0) out[key] = [...values];
  }
  return out;
}

export interface UrlState {
  q: string;
  filters: NodeFilters;
  sort: NodeSort | null;
}

/** State of the list from the query string of /nodes, e.g. a link from the search. */
export function readUrlState(params: Record<string, string | string[] | undefined>): UrlState {
  const filters: NodeFilters = {};
  for (const key of FILTER_KEYS) {
    const values = split(params[key]);
    if (values.length > 0) filters[key] = key === 'ipv6' ? values.slice(0, 1) : values;
  }
  return {
    q: first(params.q)?.trim() ?? '',
    filters,
    sort: parseSort(first(params.sort)) ?? DEFAULT_SORT,
  };
}

/** The query string for the address bar. The default sort is left out. */
export function writeUrlState(state: UrlState): string {
  const params = new URLSearchParams();
  if (state.q) params.set('q', state.q);
  for (const key of FILTER_KEYS) {
    const values = state.filters[key];
    if (values && values.length > 0) params.set(key, values.join(','));
  }
  const sort = formatSort(state.sort);
  if (sort && sort !== formatSort(DEFAULT_SORT)) params.set('sort', sort);
  const text = params.toString();
  return text ? `?${text}` : '';
}

function list<T extends string>(filters: NodeFilters, key: string): T[] | undefined {
  const values = filters[key];
  return values && values.length > 0 ? (values as T[]) : undefined;
}

/** Search and filters as parameters of the list and export endpoints. Sort is separate. */
export function toListParams(q: string, filters: NodeFilters): AdminNodeListParams {
  const ipv6 = filters.ipv6?.[0];
  const asn = (filters.asn ?? [])
    .map(Number)
    .filter((value) => Number.isInteger(value) && value > 0);
  return {
    q: q || undefined,
    status: list<NodeStatus>(filters, 'status'),
    health: list<NodeHealth>(filters, 'health'),
    ownership: list<Ownership>(filters, 'ownership'),
    role: list<'probe' | 'anchor'>(filters, 'role'),
    trust_level: list<TrustLevel>(filters, 'trust_level'),
    network_type: list<NetworkType>(filters, 'network_type'),
    country: list<string>(filters, 'country'),
    version: list<string>(filters, 'version'),
    asn: asn.length > 0 ? asn : undefined,
    ipv6: ipv6 === 'true' ? true : ipv6 === 'false' ? false : undefined,
  };
}
