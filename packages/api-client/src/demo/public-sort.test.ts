import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import type { CoverageNeed } from '../types-community';
import type { Envelope, IncidentSummary, NetworkSummary, TargetStats } from '../types';
import type { RegistryEntity } from '../types-public';
import { SEVERITY_RANK } from './incidents';
import { demoClient } from './testkit';

type Key = string | number | boolean | null | undefined;
type Params = { sort?: string; limit: number; cursor?: string | null };

interface SortCase<T> {
  name: string;
  fetch: (params: Params) => Promise<Envelope<T[]>>;
  id: (row: T) => string;
  /** Tie-breaker ascending, as the server breaks ties. Default: the id. */
  tie?: (a: T, b: T) => number;
  keys: Record<string, (row: T) => Key>;
  defaultSort: string;
}

const missing = (value: Key): boolean => value === null || value === undefined || value === '';

function compareKeys(a: Key, b: Key): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  const left = String(a);
  const right = String(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

/** The order of the contract: by the key, rows without one last, ties in the same direction. */
function expected<T>(rows: T[], c: SortCase<T>, spec: string): string[] {
  const desc = spec.startsWith('-');
  const key = c.keys[desc ? spec.slice(1) : spec];
  if (!key) throw new Error(`no key for ${spec}`);
  const direction = desc ? -1 : 1;
  const tie = c.tie ?? ((a: T, b: T) => compareKeys(c.id(a), c.id(b)));
  return [...rows]
    .sort((a, b) => {
      const ka = key(a);
      const kb = key(b);
      if (missing(ka) !== missing(kb)) return missing(ka) ? 1 : -1;
      const order = missing(ka) ? 0 : compareKeys(ka, kb);
      return order !== 0 ? order * direction : tie(a, b) * direction;
    })
    .map(c.id);
}

async function walk<T>(c: SortCase<T>, sort: string | undefined, limit: number): Promise<T[]> {
  const rows: T[] = [];
  let cursor: string | null = null;
  for (let page = 0; page < 1000; page += 1) {
    const params: Params = { limit, cursor };
    if (sort) params.sort = sort;
    const reply = await c.fetch(params);
    rows.push(...reply.data);
    cursor = reply.page?.next_cursor ?? null;
    if (!cursor) return rows;
  }
  throw new Error('the list did not end');
}

const client = demoClient(7);

const CASES = [
  {
    name: 'incidents',
    fetch: (p: Params) => client.public.incidents.list(p as never),
    id: (row: IncidentSummary) => row.id,
    keys: {
      started_at: (row: IncidentSummary) => row.started_at,
      updated_at: (row: IncidentSummary) => row.updated_at,
      resolved_at: (row: IncidentSummary) => row.resolved_at,
      severity: (row: IncidentSummary) => SEVERITY_RANK[row.severity],
      status: (row: IncidentSummary) => row.status,
      title: (row: IncidentSummary) => row.title,
      nodes_affected: (row: IncidentSummary) => row.nodes_affected,
      asns_affected: (row: IncidentSummary) => row.asns_affected,
    },
    defaultSort: '-started_at',
  } satisfies SortCase<IncidentSummary>,
  {
    name: 'networks',
    fetch: (p: Params) => client.public.networks.list(p as never),
    id: (row: NetworkSummary) => String(row.asn),
    tie: (a: NetworkSummary, b: NetworkSummary) => b.asn - a.asn,
    keys: {
      nodes_online: (row: NetworkSummary) => (row.suppressed ? 0 : row.nodes_online),
      asn: (row: NetworkSummary) => row.asn,
      name: (row: NetworkSummary) => row.name,
      country: (row: NetworkSummary) => row.country,
      network_type: (row: NetworkSummary) => row.network_type,
      prefixes_v4: (row: NetworkSummary) => row.prefixes_v4,
      prefixes_v6: (row: NetworkSummary) => row.prefixes_v6,
    },
    defaultSort: '-nodes_online',
  } satisfies SortCase<NetworkSummary>,
  ...(['dns', 'services'] as const).map(
    (list) =>
      ({
        name: list,
        fetch: (p: Params) => client.public[list].list(p as never),
        id: (row: TargetStats) => row.target_id,
        keys: {
          name: (row: TargetStats) => row.name,
          slug: (row: TargetStats) => row.slug,
          category: (row: TargetStats) => row.category,
          provider: (row: TargetStats) => row.provider,
        },
        defaultSort: 'name',
      }) satisfies SortCase<TargetStats>,
  ),
  {
    name: 'ixps',
    fetch: (p: Params) => client.public.ixps.list(p as never),
    id: (row: RegistryEntity) => row.id,
    keys: {
      name: (row: RegistryEntity) => row.name,
      country: (row: RegistryEntity) => row.country,
      city: (row: RegistryEntity) => row.city,
      asn: (row: RegistryEntity) => row.asn,
      provider: (row: RegistryEntity) => row.provider,
    },
    defaultSort: 'name',
  } satisfies SortCase<RegistryEntity>,
  {
    name: 'community needs',
    fetch: (p: Params) => client.public.community.needs.list(p as never),
    id: (row: CoverageNeed) => row.id,
    keys: {
      priority: (row: CoverageNeed) => row.priority,
      level: (row: CoverageNeed) =>
        ['none', 'low', 'medium', 'high', 'critical'].indexOf(row.level),
      country: (row: CoverageNeed) => row.country,
      scope_type: (row: CoverageNeed) => row.scope_type,
      nodes_wanted: (row: CoverageNeed) => row.nodes_wanted,
    },
    defaultSort: '-priority',
  } satisfies SortCase<CoverageNeed>,
] as SortCase<unknown>[];

describe('demo public lists sort like the server', () => {
  for (const c of CASES) {
    describe(c.name, () => {
      for (const field of Object.keys(c.keys)) {
        for (const spec of [field, `-${field}`]) {
          it(`walks ${spec} page by page`, async () => {
            const all = await walk(c, spec, 200);
            expect(all.length).toBeGreaterThan(1);
            const paged = await walk(c, spec, 3);
            expect(paged.map(c.id)).toEqual(all.map(c.id));
            expect(all.map(c.id)).toEqual(expected(all, c, spec));
          });
        }
      }

      it('uses the server default without sort', async () => {
        const plain = await walk(c, undefined, 200);
        const sorted = await walk(c, c.defaultSort, 200);
        expect(plain.map(c.id)).toEqual(sorted.map(c.id));
      });

      it('refuses a field the server refuses', async () => {
        await expect(c.fetch({ sort: 'password_hash', limit: 5 })).rejects.toBeInstanceOf(ApiError);
      });
    });
  }

  it('cannot order public needs by the withheld node count', async () => {
    await expect(
      client.public.community.needs.list({ sort: 'nodes_current' as never, limit: 5 }),
    ).rejects.toBeInstanceOf(ApiError);
  });
});
