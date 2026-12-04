import type {
  AdminTarget,
  AdminTargetListParams,
  MeasurementType,
  TargetCategory,
  TargetStatus,
} from '@netpulse/api-client';

export const PAGE_SIZE = 50;

/** Filters of the target list. Keys are the query parameters of the API. */
export type TargetFilters = Record<string, string[]>;

const KEYS = [
  'status',
  'category',
  'scope',
  'protocol',
  'provider',
  'enabled',
  'anchor',
  'source',
  'tag',
  'country',
  'asn',
] as const;

/** Search and filters from the address, so links like /targets?provider=… open a filtered list. */
export function readFilters(query: Record<string, string | string[] | undefined>): {
  q: string;
  filters: TargetFilters;
} {
  const filters: TargetFilters = {};
  for (const key of KEYS) {
    const raw = query[key];
    const values = (Array.isArray(raw) ? raw : raw ? [raw] : [])
      .flatMap((value) => value.split(','))
      .filter((value) => value !== '');
    if (values.length > 0) filters[key] = values;
  }
  const q = typeof query.q === 'string' ? query.q.trim() : '';
  return { q, filters };
}

function single(values: string[] | undefined): boolean | undefined {
  const value = values?.[0];
  return value === 'true' ? true : value === 'false' ? false : undefined;
}

export function toParams(q: string, filters: TargetFilters): AdminTargetListParams {
  return {
    q: q === '' ? undefined : q,
    status: filters.status as TargetStatus[] | undefined,
    category: filters.category as TargetCategory[] | undefined,
    scope: filters.scope as AdminTarget['scope'][] | undefined,
    protocol: filters.protocol as MeasurementType[] | undefined,
    provider: filters.provider,
    source: filters.source,
    tag: filters.tag,
    country: filters.country,
    asn: filters.asn?.map(Number).filter((asn) => Number.isInteger(asn)),
    enabled: single(filters.enabled),
    anchor: single(filters.anchor),
  };
}

/** The address of the list with the given search and filters, for replaceState. */
export function writeFilters(q: string, filters: TargetFilters): string {
  const params = new URLSearchParams();
  if (q) params.set('q', q);
  for (const [key, values] of Object.entries(filters))
    if (values.length > 0) params.set(key, values.join(','));
  const text = params.toString();
  return text ? `?${text}` : '';
}
