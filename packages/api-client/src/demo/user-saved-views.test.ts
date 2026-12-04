import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import type { UserSavedViewCreate } from '../types';
import { createJar, demoClient } from './testkit';
import { MAX_USER_VIEWS } from './user-saved-views';

const SEED = 61;

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

function view(name: string, query: UserSavedViewCreate['query'] = {}): UserSavedViewCreate {
  return { scope: 'explore', name, query };
}

describe('saved views of a website account', () => {
  it('needs a web session', async () => {
    const client = demoClient(SEED, createJar());
    expect((await problemOf(client.public.me.savedViews.list())).code).toBe('unauthenticated');
  });

  it('creates, renames, replaces and deletes a view', async () => {
    const client = demoClient(SEED);
    const before = (await client.public.me.savedViews.list({ scope: 'explore' })).data.length;
    const created = (
      await client.public.me.savedViews.create(view('  Latency in Germany ', { country: 'DE', view: 'series', metric: 'latency' }))
    ).data;
    expect(created.name).toBe('Latency in Germany');
    expect(Object.keys(created.query)).toEqual(['country', 'metric', 'view']);
    expect((await client.public.me.savedViews.list()).data).toHaveLength(before + 1);

    const renamed = (await client.public.me.savedViews.update(created.id, { name: 'DE latency' })).data;
    expect(renamed.name).toBe('DE latency');
    expect(renamed.query.country).toBe('DE');
    const replaced = (await client.public.me.savedViews.update(created.id, { query: { group_by: ['asn'] } })).data;
    expect(replaced.query).toEqual({ group_by: ['asn'] });

    await client.public.me.savedViews.remove(created.id);
    expect((await problemOf(client.public.me.savedViews.remove(created.id))).status).toBe(404);
    expect((await client.public.me.savedViews.list()).data).toHaveLength(before);
  });

  it.each([
    ['name', view(' ')],
    ['name', view('x'.repeat(81))],
    ['scope', { scope: 'admin.nodes', name: 'x', query: {} } as unknown as UserSavedViewCreate],
    ['query', { scope: 'explore', name: 'x', query: ['a'] } as unknown as UserSavedViewCreate],
    ['query.password', view('x', { password: 'x' })],
    ['query.asn', { scope: 'explore', name: 'x', query: { asn: 3320 } } as unknown as UserSavedViewCreate],
    ['query.target', view('x', { target: 't'.repeat(201) })],
    ['query', view('x', { target: 't'.repeat(200), group_by: Array.from({ length: 60 }, () => 'g'.repeat(199)) })],
  ])('refuses a bad %s like the server', async (field, body) => {
    const client = demoClient(SEED);
    const problem = await problemOf(client.public.me.savedViews.create(body));
    expect(problem.status).toBe(400);
    expect(problem.fieldErrors).toHaveProperty(field);
  });

  it('keeps names unique per account without regard to case', async () => {
    const client = demoClient(SEED);
    await client.public.me.savedViews.create(view('Mine'));
    const again = await problemOf(client.public.me.savedViews.create(view('MINE')));
    expect(again.status).toBe(409);
    expect(again.fieldErrors).toHaveProperty('name');
  });

  it('caps the views of an account and sorts them server side', async () => {
    const client = demoClient(SEED + 1);
    const existing = (await client.public.me.savedViews.list()).data.length;
    for (let i = existing; i < MAX_USER_VIEWS; i += 1) {
      await client.public.me.savedViews.create(view(`View ${String(MAX_USER_VIEWS - i).padStart(2, '0')}`));
    }
    expect((await problemOf(client.public.me.savedViews.create(view('One too many')))).status).toBe(409);

    const names = async (sort?: 'name' | '-name') => {
      const out: string[] = [];
      let cursor: string | null = null;
      do {
        const page = await client.public.me.savedViews.list({ sort, limit: 7, cursor });
        out.push(...page.data.map((entry) => entry.name.toLowerCase()));
        cursor = page.page?.next_cursor ?? null;
      } while (cursor);
      return out;
    };
    const ascending = await names('name');
    expect(ascending).toHaveLength(MAX_USER_VIEWS);
    expect(ascending).toEqual([...ascending].sort());
    expect(await names('-name')).toEqual([...ascending].reverse());
    expect(await names()).toEqual(ascending);
    expect((await problemOf(client.public.me.savedViews.list({ sort: 'query' as 'name' }))).fieldErrors).toHaveProperty('sort');
  });

  it('is part of the account export', async () => {
    const client = demoClient(SEED + 2);
    const created = (await client.public.me.savedViews.create(view('Exported'))).data;
    const exported = (await client.public.me.export()).data;
    expect(exported.website_saved_views.map((entry) => entry.id)).toContain(created.id);
  });
});
