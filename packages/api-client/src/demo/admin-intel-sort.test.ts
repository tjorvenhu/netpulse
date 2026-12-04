import { ApiError } from '../errors';
import type { Envelope } from '../types';
import { prefixKey } from './admin-intel';
import { demoClient } from './testkit';

type Key = string | number | null | undefined;
type Row = Record<string, unknown> & { id: string };
type Fetch = (params: {
  sort?: string;
  cursor?: string | null;
  limit?: number;
}) => Promise<Envelope<Row[]>>;

const SEVERITY = ['informational', 'minor', 'moderate', 'major', 'critical'];

function rank(order: string[]): (value: unknown) => number {
  return (value) => order.indexOf(String(value)) + 1;
}

function plain(field: string): (row: Row) => Key {
  return (row) => row[field] as Key;
}

interface ListCase {
  name: string;
  fetch: (client: ReturnType<typeof demoClient>) => Fetch;
  defaultSort: string;
  /** Sort field to the key the server orders by. */
  fields: Record<string, (row: Row) => Key>;
}

const CASES: ListCase[] = [
  {
    name: 'incidents',
    fetch: (client) => (params) =>
      client.admin.incidents.list(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: '-started_at',
    fields: {
      started_at: plain('started_at'),
      detected_at: plain('detected_at'),
      updated_at: plain('updated_at'),
      resolved_at: plain('resolved_at'),
      severity: (row) => rank(SEVERITY)(row.severity),
      status: (row) =>
        rank([
          'suspected',
          'investigating',
          'confirmed',
          'monitoring',
          'resolved',
          'false_positive',
        ])(row.status),
      category: plain('category'),
      title: plain('title'),
      public_id: plain('public_id'),
      confidence: plain('confidence'),
      nodes_affected: plain('nodes_affected'),
      nodes_observing: plain('nodes_observing'),
      asns_affected: plain('asns_affected'),
    },
  },
  {
    name: 'anomalies',
    fetch: (client) => (params) =>
      client.admin.anomalies(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: '-detected_at',
    fields: {
      detected_at: plain('detected_at'),
      window_start: plain('window_start'),
      closed_at: plain('closed_at'),
      severity: (row) => rank(SEVERITY)(row.severity),
      status: (row) => rank(['open', 'closed', 'dismissed'])(row.status),
      kind: plain('kind'),
      scope_type: plain('scope_type'),
      deviation: plain('deviation'),
      nodes_affected: plain('nodes_affected'),
      nodes_observing: plain('nodes_observing'),
      asns_affected: plain('asns_affected'),
    },
  },
  {
    name: 'external status',
    fetch: (client) => (params) =>
      client.admin.externalStatus(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: '-updated_at',
    fields: {
      updated_at: plain('updated_at'),
      started_at: plain('started_at'),
      resolved_at: plain('resolved_at'),
      provider: plain('provider'),
      title: plain('title'),
      status: plain('status'),
      impact: plain('impact'),
    },
  },
  {
    name: 'watchlist',
    fetch: (client) => (params) =>
      client.admin.routing.watchlist.list(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: 'prefix',
    fields: {
      prefix: (row) => prefixKey(String(row.prefix)),
      label: plain('label'),
      origin: plain('origin'),
      created_at: plain('created_at'),
      updated_at: plain('updated_at'),
    },
  },
  {
    name: 'releases',
    fetch: (client) => (params) =>
      client.admin.releases.list(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: '-released_at',
    fields: {
      released_at: plain('released_at'),
      created_at: plain('created_at'),
      channel: (row) => rank(['stable', 'beta', 'canary'])(row.channel),
      status: plain('status'),
      min_protocol: plain('min_protocol'),
      nodes: plain('nodes'),
    },
  },
  {
    name: 'rollouts',
    fetch: (client) => (params) =>
      client.admin.rollouts.list(params as never) as unknown as Promise<Envelope<Row[]>>,
    defaultSort: '-created_at',
    fields: {
      created_at: plain('created_at'),
      started_at: plain('started_at'),
      finished_at: plain('finished_at'),
      status: (row) => rank(['draft', 'running', 'paused', 'completed', 'aborted'])(row.status),
      percent: plain('percent'),
      max_failure_pct: plain('max_failure_pct'),
      group: plain('group_name'),
      // Orders by the release date of the version, which the row does not carry: the walk is checked.
      release: () => 0,
    },
  },
];

function missing(key: Key): boolean {
  return key === null || key === undefined || key === '';
}

function compare(a: Key, b: Key): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  const left = String(a);
  const right = String(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

/** Keys in the direction of the sort, rows without a value last. */
function expectOrdered(rows: Row[], key: (row: Row) => Key, desc: boolean, label: string) {
  const keys = rows.map(key);
  const firstMissing = keys.findIndex(missing);
  if (firstMissing >= 0) {
    expect(keys.slice(firstMissing).every(missing), `${label}: values after a missing one`).toBe(
      true,
    );
  }
  const present = firstMissing >= 0 ? keys.slice(0, firstMissing) : keys;
  for (let i = 1; i < present.length; i += 1) {
    const order = compare(present[i - 1], present[i]) * (desc ? -1 : 1);
    expect(
      order,
      `${label}: row ${i} out of order (${String(present[i - 1])}, ${String(present[i])})`,
    ).toBeLessThanOrEqual(0);
  }
}

async function walk(fetch: Fetch, sort: string | undefined, limit: number): Promise<Row[]> {
  const out: Row[] = [];
  let cursor: string | null = null;
  for (let page = 0; page < 500; page += 1) {
    const reply: Envelope<Row[]> = await fetch({ sort, cursor, limit });
    out.push(...reply.data);
    cursor = reply.page?.next_cursor ?? null;
    if (!cursor) return out;
  }
  throw new Error('the list did not end');
}

describe('admin intelligence and platform lists sort like the server', () => {
  for (const list of CASES) {
    describe(list.name, () => {
      it('has rows to sort', async () => {
        const rows = await walk(list.fetch(demoClient(5)), undefined, 200);
        expect(rows.length).toBeGreaterThan(1);
      });

      for (const [field, key] of Object.entries(list.fields)) {
        for (const desc of [false, true]) {
          const sort = `${desc ? '-' : ''}${field}`;
          it(`sorts by ${sort} and walks the cursor`, async () => {
            const fetch = list.fetch(demoClient(5));
            const all = await walk(fetch, sort, 200);
            expectOrdered(all, key, desc, `${list.name} ${sort}`);
            const paged = await walk(fetch, sort, 3);
            expect(paged.map((row) => row.id)).toEqual(all.map((row) => row.id));
          });
        }
      }

      it('uses the default order of the server without sort', async () => {
        const fetch = list.fetch(demoClient(5));
        const plainRows = await walk(fetch, undefined, 200);
        const sorted = await walk(fetch, list.defaultSort, 200);
        expect(plainRows.map((row) => row.id)).toEqual(sorted.map((row) => row.id));
      });

      it('refuses a field the server does not sort by', async () => {
        const error = await list
          .fetch(demoClient(5))({ sort: 'password_hash' })
          .then(
            () => null,
            (caught: unknown) => caught,
          );
        expect(error).toBeInstanceOf(ApiError);
        expect((error as ApiError).fieldErrors).toHaveProperty('sort');
      });
    });
  }

  it('orders prefixes like cidr: IPv4 first, then address, then length', () => {
    const prefixes = [
      '2001:db8::/32',
      '10.1.0.0/16',
      '10.0.0.0/8',
      '9.255.0.0/16',
      '2001:db8:1::/48',
      '10.0.0.0/24',
      '::/0',
    ];
    const sorted = [...prefixes].sort((a, b) => compare(prefixKey(a), prefixKey(b)));
    expect(sorted).toEqual([
      '9.255.0.0/16',
      '10.0.0.0/8',
      '10.0.0.0/24',
      '10.1.0.0/16',
      '::/0',
      '2001:db8::/32',
      '2001:db8:1::/48',
    ]);
  });
});
