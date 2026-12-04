import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import { QueryReader } from './http';
import { listReply, type ListSpec } from './lists';

interface Row {
  id: string;
  name: string;
  score: number | null;
}

const ROWS: Row[] = [
  { id: 'a', name: 'beta', score: 2 },
  { id: 'b', name: 'alpha', score: null },
  { id: 'c', name: 'beta', score: 1 },
  { id: 'd', name: 'alpha', score: 2 },
  { id: 'e', name: 'gamma', score: null },
];

const SPEC: ListSpec<Row> = { sortable: ['name', 'score'], defaultSort: 'name' };

function reader(values: Record<string, string>): QueryReader {
  return new QueryReader(values);
}

function walk(sort: string, limit: number): string[] {
  const ids: string[] = [];
  let cursor: string | null = null;
  for (let i = 0; i < 20; i += 1) {
    const query: Record<string, string> = { sort, limit: String(limit) };
    if (cursor) query.cursor = cursor;
    const reply = listReply(ROWS, reader(query), SPEC);
    ids.push(...reply.data.map((row) => row.id));
    cursor = reply.page?.next_cursor ?? null;
    if (!cursor) break;
  }
  return ids;
}

describe('demo list sorting', () => {
  it.each([
    ['name', ['b', 'd', 'a', 'c', 'e']],
    ['-name', ['e', 'c', 'a', 'd', 'b']],
    ['score', ['c', 'a', 'd', 'b', 'e']],
    ['-score', ['d', 'a', 'c', 'e', 'b']],
  ])('sorts by %s with ties on the id and missing values last', (sort, want) => {
    for (const limit of [1, 2, 50]) expect(walk(sort, limit)).toEqual(want);
  });

  it('refuses a field outside the whitelist like the server', () => {
    expect(() => listReply(ROWS, reader({ sort: 'id' }), SPEC)).toThrow(ApiError);
  });

  it('uses the default order without sort', () => {
    expect(listReply(ROWS, reader({}), SPEC).data.map((row) => row.id)).toEqual(['b', 'd', 'a', 'c', 'e']);
  });
});
