import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import type { Envelope } from '../types';
import { API_KEY_SORT, AUDIT_SORT, DELIVERY_SORT, USER_SORT } from './admin-accounts';
import { REPORT_SORT } from './admin-community';
import { createDemoTransport } from './index';
import { REGISTRATION_SORT } from './ops-nodes';
import { ADMIN_ORG_SORT } from './organizations';
import { SAVED_VIEW_SORT } from './saved-views';
import { demoOptions } from './testkit';

const ADMIN = '/api/admin/v1';

type Row = Record<string, unknown> & { id: string };

interface SortedList {
  path: string;
  fields: readonly string[];
  defaultSort: string;
  rows: (data: unknown) => Row[];
  /** Key of a field when it is not the plain property. */
  key?: (row: Row, field: string) => unknown;
  paginated: boolean;
}

const asRows = (data: unknown): Row[] => data as Row[];

const LISTS: SortedList[] = [
  { path: '/users', fields: USER_SORT, defaultSort: '-created_at', rows: asRows, paginated: true },
  {
    path: '/api-keys',
    fields: API_KEY_SORT,
    defaultSort: '-created_at',
    rows: asRows,
    paginated: true,
  },
  { path: '/audit-logs', fields: AUDIT_SORT, defaultSort: '-at', rows: asRows, paginated: true },
  {
    path: '/notifications/deliveries',
    fields: DELIVERY_SORT,
    defaultSort: '-created_at',
    rows: asRows,
    paginated: true,
  },
  {
    path: '/organizations',
    fields: ADMIN_ORG_SORT,
    defaultSort: '-created_at',
    rows: asRows,
    paginated: true,
  },
  {
    path: '/reports',
    fields: REPORT_SORT,
    defaultSort: '-created_at',
    rows: asRows,
    paginated: true,
  },
  {
    path: '/registrations',
    fields: REGISTRATION_SORT,
    defaultSort: '-registered_at',
    rows: (data) => (data as { nodes: Row[] }).nodes,
    paginated: true,
  },
  {
    path: '/saved-views',
    fields: SAVED_VIEW_SORT,
    defaultSort: '',
    rows: asRows,
    key: (row, field) => (field === 'name' ? String(row.name).toLowerCase() : row[field]),
    paginated: false,
  },
];

function missing(value: unknown): boolean {
  return value === null || value === undefined || value === '';
}

function compare(a: unknown, b: unknown): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  const left = String(a);
  const right = String(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

/** The order the server gives: the key in the direction, rows without one last, ties by ID. */
function expected(rows: Row[], list: SortedList, spec: string): string[] {
  const desc = spec.startsWith('-');
  const field = desc ? spec.slice(1) : spec;
  const key = (row: Row) => (list.key ? list.key(row, field) : row[field]);
  const dir = desc ? -1 : 1;
  return [...rows]
    .sort((a, b) => {
      const ka = key(a);
      const kb = key(b);
      if (missing(ka) !== missing(kb)) return missing(ka) ? 1 : -1;
      const order = missing(ka) ? 0 : compare(ka, kb) * dir;
      return order !== 0 ? order : compare(a.id, b.id) * dir;
    })
    .map((row) => row.id);
}

describe('admin manage lists sort on the demo transport like the server', () => {
  const transport = createDemoTransport(demoOptions(91));

  async function get(list: SortedList, query: Record<string, string>): Promise<Envelope<unknown>> {
    return transport.request<unknown>({ method: 'GET', path: ADMIN + list.path, query });
  }

  async function walk(list: SortedList, sort: string, limit: number): Promise<string[]> {
    const ids: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 500; page += 1) {
      const query: Record<string, string> = { sort, limit: String(limit) };
      if (cursor) query.cursor = cursor;
      const reply = await get(list, query);
      ids.push(...list.rows(reply.data).map((row) => row.id));
      cursor = reply.page?.next_cursor ?? null;
      if (!cursor) return ids;
    }
    throw new Error('the list did not end');
  }

  for (const list of LISTS) {
    it(`${list.path}: every field in both directions, across pages`, async () => {
      const all = list.rows((await get(list, { limit: '200' })).data);
      expect(all.length).toBeGreaterThan(1);
      for (const field of list.fields) {
        for (const spec of [field, `-${field}`]) {
          const want = expected(all, list, spec);
          expect(
            await walk(list, spec, list.paginated ? 3 : 200),
            `${list.path}?sort=${spec}`,
          ).toEqual(want);
        }
      }
      if (list.defaultSort) {
        const defaultOrder = list
          .rows((await get(list, { limit: '200' })).data)
          .map((row) => row.id);
        expect(defaultOrder).toEqual(expected(all, list, list.defaultSort));
      }
    });

    it(`${list.path}: refuses a field outside the whitelist`, async () => {
      const error = await get(list, { sort: 'password_hash' }).then(
        () => null,
        (caught: unknown) => caught,
      );
      expect(error).toBeInstanceOf(ApiError);
      expect((error as ApiError).status).toBe(400);
    });
  }
});
