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
      return (order !== 0 ? order : compareKeys(c.id(a), c.id(b))) * direction;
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

async function walk<T>(c: SortCase<T>, sort: string | undefined): Promise<string[]> {
  const ids = (await rowsOf(c, sort, 7)).map(c.id);
  expect(new Set(ids).size).toBe(ids.length);
  return ids;
}

type Row<F extends (...args: never[]) => Promise<Envelope<unknown[]>>> = Awaited<
  ReturnType<F>
>['data'][number];

describe('server-side sorting of the measurement and target lists (demo)', async () => {
  const adm = demoClient(23).admin;
  const target = (
    await adm.targets.list({ status: 'approved', sort: '-priority', limit: 50 })
  ).data.find((row) => row.enabled && row.live.nodes_assigned > 2);
  if (!target) throw new Error('the demo world has no measured target');
  const measuring = (await adm.targets.nodes(target.id, { limit: 1 })).data[0];
  if (!measuring) throw new Error('the demo target has no nodes');

  const targetKeys = {
    name: (r: Row<typeof adm.targets.list>) => r.name,
    slug: (r: Row<typeof adm.targets.list>) => r.slug,
    host: (r: Row<typeof adm.targets.list>) => r.host,
    priority: (r: Row<typeof adm.targets.list>) => r.priority,
    created_at: (r: Row<typeof adm.targets.list>) => r.created_at,
    updated_at: (r: Row<typeof adm.targets.list>) => r.updated_at,
  };

  const cases = [
    {
      name: 'targets',
      fetch: (p) => adm.targets.list(p as never),
      id: (row) => row.id,
      keys: targetKeys,
      defaultSort: 'name',
    } satisfies SortCase<Row<typeof adm.targets.list>>,
    {
      name: 'plans',
      fetch: (p) => adm.plans.list(p as never),
      id: (row) => row.id,
      keys: {
        name: (r) => r.name,
        status: (r) => r.status,
        type: (r) => r.measurement_type,
        bucket: (r) => r.bucket,
        priority: (r) => r.priority,
        interval_sec: (r) => r.interval_sec,
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
        targets: (r) => r.live.targets,
        nodes: (r) => r.live.nodes,
        assignments: (r) => r.live.assignments,
      },
      defaultSort: 'name',
    } satisfies SortCase<Row<typeof adm.plans.list>>,
    {
      name: 'target nodes',
      fetch: (p) => adm.targets.nodes(target.id, p as never),
      id: (row) => row.assignment_id,
      keys: {
        node: (r) => r.node.name,
        status: (r) => r.status,
        country: (r) => r.country,
        asn: (r) => r.asn,
        network_type: (r) => r.network_type,
        plan: (r) => r.plan.name,
        type: (r) => r.measurement_type,
        interval_sec: (r) => r.interval_sec,
        distance_km: (r) => r.distance_km,
        score: (r) => r.score,
      },
      defaultSort: 'node',
    } satisfies SortCase<Row<typeof adm.targets.nodes>>,
    {
      name: 'assignments of one node',
      fetch: (p) => adm.assignments({ ...(p as object), node: measuring.node.id }),
      id: (row) => row.id,
      keys: {
        id: (r) => r.id,
        node: (r) => r.node.name,
        target: (r) => r.target.name,
        plan: (r) => r.plan.name,
        type: (r) => r.measurement_type,
        bucket: (r) => r.bucket,
        priority: (r) => r.priority,
        interval_sec: (r) => r.interval_sec,
        distance_km: (r) => r.distance_km,
        score: (r) => r.score,
      },
      defaultSort: 'id',
    } satisfies SortCase<Row<typeof adm.assignments>>,
    {
      name: 'jobs',
      fetch: (p) => adm.jobs.list(p as never),
      id: (row) => row.id,
      keys: {
        created_at: (r) => r.created_at,
        not_before: (r) => r.not_before,
        not_after: (r) => r.not_after,
        completed_at: (r) => r.completed_at,
        status: (r) => r.status,
        type: (r) => r.measurement_type,
        priority: (r) => r.priority,
        results_received: (r) => r.results_received,
        node: (r) => r.node.name,
        target: (r) => r.target.name,
      },
      defaultSort: '-created_at',
    } satisfies SortCase<Row<typeof adm.jobs.list>>,
    {
      name: 'campaigns',
      fetch: (p) => adm.campaigns.list(p as never),
      id: (row) => row.id,
      keys: {
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
        starts_at: (r) => r.starts_at,
        ends_at: (r) => r.ends_at,
        name: (r) => r.name,
        status: (r) => r.status,
        kind: (r) => r.kind,
        type: (r) => r.measurement_type,
        max_jobs: (r) => r.max_jobs,
      },
      defaultSort: '-created_at',
    } satisfies SortCase<Row<typeof adm.campaigns.list>>,
    {
      name: 'providers',
      fetch: (p) => adm.providers.list(p as never),
      id: (row) => row.id,
      keys: {
        slug: (r) => r.slug,
        name: (r) => r.name,
        kind: (r) => r.kind,
        country: (r) => r.country,
        source: (r) => r.source,
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
        targets: (r) => r.targets,
      },
      defaultSort: 'slug',
    } satisfies SortCase<Row<typeof adm.providers.list>>,
    {
      name: 'entities',
      fetch: (p) => adm.entities(p as never),
      id: (row) => row.id,
      keys: {
        name: (r) => r.name,
        slug: (r) => r.slug,
        kind: (r) => r.kind,
        country: (r) => r.country,
        asn: (r) => r.asn,
        provider: (r) => r.provider?.name,
        source: (r) => r.source_id,
        active: (r) => r.active,
        created_at: (r) => r.created_at,
        updated_at: (r) => r.updated_at,
        targets: (r) => r.targets,
      },
      defaultSort: 'name',
    } satisfies SortCase<Row<typeof adm.entities>>,
    {
      name: 'blocklist',
      fetch: (p) => adm.blocklist.list(p as never),
      id: (row) => row.id,
      keys: {
        created_at: (r) => r.created_at,
        expires_at: (r) => r.expires_at,
        kind: (r) => r.kind,
        value: (r) => r.value,
        origin: (r) => r.origin,
      },
      defaultSort: '-created_at',
    } satisfies SortCase<Row<typeof adm.blocklist.list>>,
    {
      name: 'discovery runs',
      fetch: (p) => adm.discovery.runs(p as never),
      id: (row) => row.id,
      keys: {
        started_at: (r) => r.started_at,
        finished_at: (r) => r.finished_at,
        source: (r) => r.source_id,
        status: (r) => r.status,
        items_seen: (r) => r.items_seen,
        items_created: (r) => r.items_created,
        items_updated: (r) => r.items_updated,
      },
      defaultSort: '-started_at',
    } satisfies SortCase<Row<typeof adm.discovery.runs>>,
  ] as SortCase<unknown>[];

  it.each(cases.map((c) => [c.name, c]))(
    '%s: every field in both directions, page by page',
    async (_, c) => {
      const all = await rowsOf(c, undefined, 200);
      expect(all.length).toBeGreaterThan(1);
      expect(await walk(c, undefined)).toEqual(expected(all, c, c.defaultSort));
      for (const field of Object.keys(c.keys)) {
        for (const spec of [field, `-${field}`]) {
          expect(await walk(c, spec), spec).toEqual(expected(all, c, spec));
        }
      }
    },
  );

  it.each(cases.map((c) => [c.name, c]))('%s: refuses a field the server refuses', async (_, c) => {
    const error = await c.fetch({ sort: 'password_hash', limit: 2 }).then(
      () => null,
      (caught: unknown) => caught,
    );
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).status).toBe(400);
  });

  it('pending targets: oldest first by default, every field', async () => {
    const c: SortCase<Row<typeof adm.targets.pending>> = {
      name: 'pending targets',
      fetch: (p) => adm.targets.pending(p as never),
      id: (row) => row.id,
      keys: targetKeys,
      defaultSort: 'created_at',
    };
    const all = await rowsOf(c, undefined, 200);
    expect(await walk(c, undefined)).toEqual(expected(all, c, 'created_at'));
    for (const field of Object.keys(c.keys)) {
      for (const spec of [field, `-${field}`])
        expect(await walk(c, spec), spec).toEqual(expected(all, c, spec));
    }
  });
});
