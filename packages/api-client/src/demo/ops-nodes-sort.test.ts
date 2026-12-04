import type { Envelope } from '../types';
import { ApiError } from '../errors';
import { demoClient } from './testkit';

type Key = string | number | boolean | null | undefined;

interface SortCase<T> {
  name: string;
  fetch: (params: {
    sort?: string;
    limit: number;
    cursor?: string | null;
  }) => Promise<Envelope<T[]>>;
  id: (row: T) => string;
  /** Ties compare like the server's ID column. */
  tie: (a: T, b: T) => number;
  keys: Record<string, (row: T) => Key>;
  defaultSort: string;
}

function missing(value: Key): boolean {
  return value === null || value === undefined;
}

function compareKeys(a: Key, b: Key): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  if (typeof a === 'boolean' && typeof b === 'boolean') return Number(a) - Number(b);
  const left = String(a);
  const right = String(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

/** The order of the contract: by the key, rows without one last, ties by the ID in the same direction. */
function expected<T>(rows: T[], c: SortCase<T>, spec: string): string[] {
  const desc = spec.startsWith('-');
  const key = c.keys[desc ? spec.slice(1) : spec];
  if (!key) throw new Error(`no key for ${spec}`);
  const direction = desc ? -1 : 1;
  return [...rows]
    .sort((a, b) => {
      const ka = key(a);
      const kb = key(b);
      if (missing(ka) !== missing(kb)) return missing(ka) ? 1 : -1;
      const order = missing(ka) ? 0 : compareKeys(ka, kb);
      return (order !== 0 ? order : c.tie(a, b)) * direction;
    })
    .map(c.id);
}

async function rowsOf<T>(c: SortCase<T>, sort: string | undefined, limit: number): Promise<T[]> {
  const rows: T[] = [];
  let cursor: string | null = null;
  for (let page = 0; page < 1000; page += 1) {
    const params: { sort?: string; limit: number; cursor?: string | null } = { limit, cursor };
    if (sort) params.sort = sort;
    const reply = await c.fetch(params);
    rows.push(...reply.data);
    cursor = reply.page?.next_cursor ?? null;
    if (!cursor) return rows;
  }
  throw new Error('the list did not end');
}

/** Small pages: about ten of them, so that page borders fall between equal keys. */
async function walk<T>(c: SortCase<T>, sort: string | undefined, total: number): Promise<string[]> {
  const ids = (await rowsOf(c, sort, Math.max(2, Math.ceil(total / 10)))).map(c.id);
  expect(new Set(ids).size).toBe(ids.length);
  return ids;
}

const byText = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const place = (row: { country: string | null; region_code: string; city: string }) =>
  `${row.country ?? ''}\u0001${row.region_code}\u0001${row.city}`;
const SEVERITY: Record<string, number> = { info: 0, warning: 1, critical: 2 };

describe('server-side sorting of the node operations lists (demo)', async () => {
  const adm = demoClient(17).admin;
  const node = (await adm.nodes.list({ limit: 1 })).data[0];
  if (!node) throw new Error('the demo world has no nodes');

  const newestFirst = await rowsOf(
    {
      name: 'node events, newest first',
      fetch: (p: { limit: number; cursor?: string | null }) =>
        adm.nodes.events(node.id, { limit: p.limit, cursor: p.cursor, sort: '-at' }),
      id: (row: { id: string }) => row.id,
      tie: () => 0,
      keys: {},
      defaultSort: '-at',
    } satisfies SortCase<{ id: string }>,
    undefined,
    200,
  );
  const eventAge = new Map(newestFirst.map((row, index) => [row.id, index]));

  const cases = [
    {
      name: 'node groups',
      fetch: (p) => adm.groups.list(p as never),
      id: (row) => row.id,
      tie: (a, b) => byText(a.id, b.id),
      keys: {
        slug: (r) => r.slug,
        name: (r) => r.name,
        kind: (r) => r.kind,
        members: (r) => r.members,
        policies: (r) => r.policies,
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
      },
      defaultSort: 'slug',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.groups.list>>['data'][number]>,
    {
      name: 'policies',
      fetch: (p) => adm.policies.list(p as never),
      id: (row) => row.id,
      tie: (a, b) => byText(a.id, b.id),
      keys: {
        priority: (r) => r.priority,
        name: (r) => r.name,
        group: (r) => r.group?.name ?? null,
        enabled: (r) => r.enabled,
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
      },
      defaultSort: '-priority',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.policies.list>>['data'][number]>,
    {
      name: 'enrollment tokens',
      fetch: (p) => adm.enrollmentTokens.list(p as never),
      id: (row) => row.id,
      tie: (a, b) => byText(a.id, b.id),
      keys: {
        created_at: (r) => r.created_at,
        label: (r) => r.label,
        state: (r) => r.state,
        uses: (r) => r.uses,
        expires_at: (r) => r.expires_at,
      },
      defaultSort: '-created_at',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.enrollmentTokens.list>>['data'][number]>,
    {
      name: 'regions by city',
      fetch: (p) => adm.regions({ ...(p as object), level: 'city' }),
      id: place,
      tie: (a, b) => byText(place(a), place(b)),
      keys: {
        country: (r) => r.country ?? '',
        nodes: (r) => r.nodes,
        asns: (r) => r.asns,
        ipv6_nodes: (r) => r.ipv6_nodes,
      },
      defaultSort: 'country',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.regions>>['data'][number]>,
    {
      name: 'networks',
      fetch: (p) => adm.networks(p as never),
      id: (row) => String(row.asn),
      tie: (a, b) => b.asn - a.asn,
      keys: {
        asn: (r) => r.asn,
        name: (r) => r.name,
        nodes: (r) => r.nodes,
        countries: (r) => r.countries,
        ipv6_nodes: (r) => r.ipv6_nodes,
      },
      defaultSort: '-nodes',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.networks>>['data'][number]>,
    {
      name: 'node events',
      fetch: (p) => adm.nodes.events(node.id, p as never),
      id: (row) => row.id,
      // Demo IDs are random: ties follow creation, like UUIDv7 IDs on the server.
      tie: (a, b) => (eventAge.get(b.id) ?? 0) - (eventAge.get(a.id) ?? 0),
      keys: { at: (r) => r.at, kind: (r) => r.kind, severity: (r) => SEVERITY[r.severity] ?? null },
      defaultSort: '-at',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.nodes.events>>['data'][number]>,
    {
      name: 'node assignments',
      fetch: (p) => adm.nodes.assignments(node.id, p as never),
      id: (row) => row.id,
      tie: (a, b) => byText(a.id, b.id),
      keys: {
        target: (r) => r.target.name,
        plan: (r) => r.plan.name,
        type: (r) => r.measurement_type,
        interval_sec: (r) => r.interval_sec,
        priority: (r) => r.priority,
        score: (r) => r.score,
        distance_km: (r) => r.distance_km,
        created_at: () => null,
      },
      defaultSort: 'target',
    } satisfies SortCase<Awaited<ReturnType<typeof adm.nodes.assignments>>['data'][number]>,
  ] as SortCase<unknown>[];

  it.each(cases.map((c) => [c.name, c]))(
    '%s: every field in both directions, page by page',
    async (_, c) => {
      const all = await rowsOf(c, undefined, 200);
      expect(all.length).toBeGreaterThan(1);
      expect(await walk(c, undefined, all.length)).toEqual(expected(all, c, c.defaultSort));
      for (const field of Object.keys(c.keys)) {
        for (const spec of [field, `-${field}`]) {
          expect(await walk(c, spec, all.length), spec).toEqual(expected(all, c, spec));
        }
      }
    },
    60_000,
  );

  it.each(cases.map((c) => [c.name, c]))('%s: refuses a field the server refuses', async (_, c) => {
    const error = await c.fetch({ sort: 'password_hash', limit: 2 }).then(
      () => null,
      (caught: unknown) => caught,
    );
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).status).toBe(400);
  });
});
