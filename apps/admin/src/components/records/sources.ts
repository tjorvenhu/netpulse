import type { ApiClient, Envelope, ListParams, RequestOptions } from '@netpulse/api-client';

/**
 * Where the generic pages of the route table (src/routes.ts) get their data. A list source
 * answers one page of a cursor list, a document source one object. Rows are plain records:
 * the generic views render every field with src/components/records/cells.tsx.
 *
 * Used on the server for the first page and in the browser for the following ones, so the
 * functions take the client as their first argument.
 */

export type RecordRow = Record<string, unknown>;

export interface ListRequest extends ListParams {
  q?: string | undefined;
}

export interface ListSource {
  fetch: (api: ApiClient, request: ListRequest, options?: RequestOptions) => Promise<Envelope<RecordRow[]>>;
  /** False for endpoints that answer the whole list at once: sorting and paging stay off. */
  paged?: boolean;
}

export type DocumentSource = (api: ApiClient, options?: RequestOptions) => Promise<Envelope<RecordRow>>;

/** Typed rows are records as well; this widens the envelope without copying it. */
function rows<T>(call: Promise<Envelope<T[]>>): Promise<Envelope<RecordRow[]>> {
  return call as unknown as Promise<Envelope<RecordRow[]>>;
}

function doc<T>(call: Promise<Envelope<T>>): Promise<Envelope<RecordRow>> {
  return call as unknown as Promise<Envelope<RecordRow>>;
}

const record = (resource: Parameters<ApiClient['admin']['records']>[0]): ListSource => ({
  fetch: (api, request, options) => api.admin.records(resource, request, options),
});

export const LIST_SOURCES = {
  anchors: {
    fetch: (api, request, options) => rows(api.admin.nodes.list({ ...request, role: 'anchor' }, options)),
  },
  'node-groups': record('node-groups'),
  regions: record('regions'),
  networks: record('networks'),
  measurements: {
    fetch: (api, { q: _q, ...request }, options) => rows(api.admin.measurements.list(request, options)),
  },
  plans: { fetch: (api, { q: _q, ...request }, options) => rows(api.admin.plans.list(request, options)) },
  jobs: record('jobs'),
  campaigns: record('campaigns'),
  targets: { fetch: (api, request, options) => rows(api.admin.targets.list(request, options)) },
  'targets-pending': {
    fetch: (api, { q: _q, ...request }, options) => rows(api.admin.targets.pending(request, options)),
  },
  'discovery/runs': record('discovery/runs'),
  providers: record('providers'),
  incidents: {
    fetch: (api, { q: _q, ...request }, options) => rows(api.admin.incidents.list(request, options)),
  },
  routing: {
    fetch: (api, { q: _q, ...request }, options) => rows(api.admin.routing.events(request, options)),
  },
  anomalies: record('anomalies'),
  'external-status': record('external-status'),
  releases: record('releases'),
  rollouts: record('rollouts'),
  queues: record('queues'),
  logs: record('logs'),
  contributors: {
    fetch: (api, request, options) => rows(api.admin.community.contributors.list(request, options)),
  },
  registrations: record('registrations'),
  reports: record('reports'),
  achievements: { fetch: (api, _request, options) => rows(api.admin.community.achievements(options)), paged: false },
  needs: {
    fetch: (api, { q: _q, ...request }, options) => rows(api.admin.community.needs(request, options)),
  },
  users: record('users'),
  roles: record('roles'),
  'api-keys': record('api-keys'),
  'audit-logs': record('audit-logs'),
  'notifications/channels': record('notifications/channels'),
} satisfies Record<string, ListSource>;

export const DOCUMENT_SOURCES = {
  coverage: (api, options) => doc(api.admin.coverage(options)),
  scheduler: (api, options) => doc(api.admin.scheduler.status(options)),
  correlation: (api, options) => api.admin.document('correlation', options),
  pipeline: (api, options) => api.admin.document('pipeline', options),
  trust: (api, options) => api.admin.document('trust', options),
  settings: (api, options) => api.admin.document('settings', options),
  'community-settings': (api, options) => doc(api.admin.community.settings.get(options)),
} satisfies Record<string, DocumentSource>;

export type ListSourceId = keyof typeof LIST_SOURCES;
export type DocumentSourceId = keyof typeof DOCUMENT_SOURCES;

export function listSource(id: string): ListSource {
  const source = (LIST_SOURCES as Record<string, ListSource>)[id];
  if (!source) throw new Error(`Unknown list source "${id}"`);
  return source;
}

export function documentSource(id: string): DocumentSource {
  const source = (DOCUMENT_SOURCES as Record<string, DocumentSource>)[id];
  if (!source) throw new Error(`Unknown document source "${id}"`);
  return source;
}

/** A stable id for a row: its id field, or another field that identifies it. */
export function rowId(row: RecordRow): string {
  for (const key of ['id', 'public_id', 'user_id', 'key', 'slug', 'code', 'name']) {
    const value = row[key];
    if (typeof value === 'string' || typeof value === 'number') return String(value);
  }
  return JSON.stringify(row);
}
