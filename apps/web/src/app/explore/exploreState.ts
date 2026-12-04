import type {
  ExploreDimension,
  ExploreMetric,
  ExploreSort,
  MeasurementType,
  Range,
  TimeseriesMetric,
  UserSavedViewQuery,
} from '@netpulse/api-client';

/** What every Explore query is narrowed to. null means "all". */
export interface Scope {
  country: string | null;
  asn: number | null;
  target: string | null;
  ipVersion: 4 | 6 | null;
  type: MeasurementType | null;
}

export type ExploreTab = 'series' | 'groups' | 'matrix';

export const EMPTY_SCOPE: Scope = { country: null, asn: null, target: null, ipVersion: null, type: null };

export const MEASUREMENT_TYPES: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp', 'quic', 'throughput'];

export const SERIES_METRICS: TimeseriesMetric[] = ['availability', 'latency', 'loss', 'measurements', 'nodes', 'dns_latency'];
export const SERIES_RANGES = ['1h', '6h', '24h', '7d', '30d', '90d'] as const satisfies readonly Range[];

export const GROUP_DIMENSIONS: ExploreDimension[] = ['country', 'asn', 'target', 'type', 'ip_version', 'time'];
export const GROUP_METRICS: ExploreMetric[] = [
  'measurements',
  'success_rate',
  'latency_p50',
  'latency_p95',
  'latency_p99',
  'latency_avg',
  'loss_pct',
  'nodes',
  'asns',
  'throughput_mbps',
  'throughput_upload_mbps',
];
export type GroupSort = Exclude<ExploreSort, 'time'>;
export const GROUP_SORTS: GroupSort[] = ['-measurements', '-nodes', 'success_rate', '-latency_p50'];
export const GROUP_RANGES = ['1h', '6h', '24h', '7d', '30d'] as const satisfies readonly Range[];

export interface SeriesSettings {
  metric: TimeseriesMetric;
  range: (typeof SERIES_RANGES)[number];
}

export interface GroupsSettings {
  dims: ExploreDimension[];
  metrics: ExploreMetric[];
  sort: GroupSort;
  range: (typeof GROUP_RANGES)[number];
}

/** Everything a saved view brings back: tab, scope and the settings of the tab. */
export interface ExploreState {
  tab: ExploreTab;
  scope: Scope;
  series: SeriesSettings;
  groups: GroupsSettings;
}

export const DEFAULT_SERIES: SeriesSettings = { metric: 'availability', range: '24h' };
export const DEFAULT_GROUPS: GroupsSettings = {
  dims: ['country'],
  metrics: ['measurements', 'success_rate', 'latency_p50', 'nodes'],
  sort: '-measurements',
  range: '24h',
};

/** The scope as query parameters of /timeseries and /measurements. */
export function scopeParams(scope: Scope) {
  return {
    country: scope.country ?? undefined,
    asn: scope.asn ?? undefined,
    target: scope.target ?? undefined,
    ip_version: scope.ipVersion ?? undefined,
    type: scope.type ?? undefined,
  };
}

/**
 * The state as the query of a saved view: the parameters of the request the active tab makes,
 * plus `view` for the tab. Only the settings of the active tab are kept.
 */
export function toViewQuery(state: ExploreState): UserSavedViewQuery {
  const query: UserSavedViewQuery = { view: state.tab };
  const { scope } = state;
  if (state.tab !== 'matrix') {
    if (scope.country !== null) query.country = scope.country;
    if (scope.asn !== null) query.asn = String(scope.asn);
    if (scope.target !== null) query.target = scope.target;
    if (scope.ipVersion !== null) query.ip_version = String(scope.ipVersion);
    if (scope.type !== null) query.type = scope.type;
  }
  if (state.tab === 'series') {
    query.metric = state.series.metric;
    query.range = state.series.range;
  } else if (state.tab === 'groups') {
    query.group_by = [...state.groups.dims];
    query.metric = [...state.groups.metrics];
    query.sort = state.groups.sort;
    query.range = state.groups.range;
  }
  return query;
}

function one(query: UserSavedViewQuery, key: string): string | null {
  const value = query[key];
  const text = Array.isArray(value) ? value[0] : value;
  return typeof text === 'string' && text.trim() !== '' ? text.trim() : null;
}

function many(query: UserSavedViewQuery, key: string): string[] {
  const value = query[key];
  if (value === undefined) return [];
  return (Array.isArray(value) ? value : value.split(',')).map((entry) => entry.trim()).filter((entry) => entry !== '');
}

function pick<T extends string>(allowed: readonly T[], value: string | null, fallback: T): T {
  return value !== null && (allowed as readonly string[]).includes(value) ? (value as T) : fallback;
}

/** The allowed values in the order of the query, each once. */
function pickAll<T extends string>(allowed: readonly T[], values: string[]): T[] {
  const out: T[] = [];
  for (const value of values) {
    if ((allowed as readonly string[]).includes(value) && !out.includes(value as T)) out.push(value as T);
  }
  return out;
}

/** Reads a scope from query parameters, as links into Explore and saved views write them. */
export function readScope(query: UserSavedViewQuery): Scope {
  const country = one(query, 'country');
  const asn = Number(one(query, 'asn')?.replace(/^AS/i, ''));
  const ip = one(query, 'ip_version');
  const type = one(query, 'type');
  return {
    country: country && /^[A-Za-z]{2}$/.test(country) ? country.toUpperCase() : null,
    asn: Number.isInteger(asn) && asn > 0 && asn <= 4294967295 ? asn : null,
    target: one(query, 'target'),
    ipVersion: ip === '4' ? 4 : ip === '6' ? 6 : null,
    type: type !== null && (MEASUREMENT_TYPES as string[]).includes(type) ? (type as MeasurementType) : null,
  };
}

export function readTab(query: UserSavedViewQuery): ExploreTab {
  return pick<ExploreTab>(['series', 'groups', 'matrix'], one(query, 'view'), 'series');
}

/**
 * The state a saved view describes. Values that are not known (an older or edited view) fall
 * back to the defaults instead of breaking the page; the settings of the other tab stay.
 */
export function fromViewQuery(query: UserSavedViewQuery, current: ExploreState): ExploreState {
  const tab = readTab(query);
  const next: ExploreState = { ...current, tab, scope: tab === 'matrix' ? current.scope : readScope(query) };
  if (tab === 'series') {
    next.series = {
      metric: pick(SERIES_METRICS, one(query, 'metric'), DEFAULT_SERIES.metric),
      range: pick(SERIES_RANGES, one(query, 'range'), DEFAULT_SERIES.range),
    };
  } else if (tab === 'groups') {
    const metrics = pickAll(GROUP_METRICS, many(query, 'metric'));
    next.groups = {
      dims: pickAll(GROUP_DIMENSIONS, many(query, 'group_by')),
      metrics: metrics.length > 0 ? metrics : [...DEFAULT_GROUPS.metrics],
      sort: pick(GROUP_SORTS, one(query, 'sort'), DEFAULT_GROUPS.sort),
      range: pick(GROUP_RANGES, one(query, 'range'), DEFAULT_GROUPS.range),
    };
  }
  return next;
}
