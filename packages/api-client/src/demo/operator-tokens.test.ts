import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import { DEMO_OPERATOR_TOKEN_SECRET } from './operator-tokens';
import { createJar, demoClient, TEST_NOW } from './testkit';
import { DAY, iso } from './rng';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (reason: unknown) => reason,
  );
  if (!(error instanceof ApiError)) throw new Error('expected an ApiError');
  return error;
}

describe('demo operator tokens', () => {
  it('lists the tokens of the demo operator, newest first, with meta.demo', async () => {
    const answer = await demoClient(31).admin.operatorTokens.list();
    expect(answer.meta.demo).toBe(true);
    expect(answer.data.length).toBeGreaterThan(0);
    const created = answer.data.map((token) => Date.parse(token.created_at));
    expect(created).toEqual([...created].sort((a, b) => b - a));
    for (const token of answer.data) {
      expect(token.prefix).toMatch(/^demo\d{4}$/);
      expect(token).not.toHaveProperty('token');
    }
  });

  it('makes a token that says it is a demo, lists it and revokes it', async () => {
    const tokens = demoClient(32).admin.operatorTokens;
    const made = await tokens.create({ name: '  Claude Code  ' });
    expect(made.meta.demo).toBe(true);
    expect(made.data.name).toBe('Claude Code');
    expect(made.data.token).toBe(`npo_${made.data.prefix}_${DEMO_OPERATOR_TOKEN_SECRET}`);
    expect(made.data.token).toMatch(/^npo_demo\d{4}_demo-/);
    expect(made.data.expires_at).toBe(iso(TEST_NOW + 30 * DAY));
    expect(made.data.last_used_at).toBeNull();

    const listed = (await tokens.list()).data;
    expect(listed[0]?.id).toBe(made.data.id);
    expect(listed[0]).not.toHaveProperty('token');

    await tokens.revoke(made.data.id);
    const after = (await tokens.list()).data.find((token) => token.id === made.data.id);
    expect(after?.revoked_at).toBe(iso(TEST_NOW));
    expect((await problemOf(tokens.revoke(made.data.id))).status).toBe(404);
    expect((await problemOf(tokens.revoke('unknown'))).status).toBe(404);
  });

  it('takes the expiry in days and checks name and days like the server', async () => {
    const tokens = demoClient(33).admin.operatorTokens;
    expect((await tokens.create({ name: 'Week', expires_in_days: 7 })).data.expires_at).toBe(
      iso(TEST_NOW + 7 * DAY),
    );
    const cases: [name: string, days: number | undefined, field: string][] = [
      ['', 30, 'name'],
      ['x'.repeat(81), 30, 'name'],
      ['Valid', 0, 'expires_in_days'],
      ['Valid', 91, 'expires_in_days'],
      ['Valid', 2.5, 'expires_in_days'],
    ];
    for (const [name, days, field] of cases) {
      const error = await problemOf(tokens.create({ name, expires_in_days: days }));
      expect(error.status).toBe(400);
      expect(error.fieldErrors).toHaveProperty(field);
    }
  });

  it('takes the scope read (default) or write and lists it', async () => {
    const tokens = demoClient(37).admin.operatorTokens;
    expect((await tokens.create({ name: 'Reader' })).data.scope).toBe('read');
    const writer = (await tokens.create({ name: 'Writer', scope: 'write' })).data;
    expect(writer.scope).toBe('write');
    const listed = (await tokens.list()).data;
    expect(listed.find((token) => token.id === writer.id)?.scope).toBe('write');
    expect(new Set(listed.map((token) => token.scope))).toEqual(new Set(['read', 'write']));
    const error = await problemOf(tokens.create({ name: 'Odd', scope: 'admin' as never }));
    expect(error.status).toBe(400);
    expect(error.fieldErrors).toHaveProperty('scope');
  });

  it('refuses an eleventh active token with a conflict', async () => {
    const tokens = demoClient(34).admin.operatorTokens;
    const activeNow = (await tokens.list()).data.filter(
      (token) => token.revoked_at === null,
    ).length;
    for (let i = activeNow; i < 10; i += 1) await tokens.create({ name: `Token ${i}` });
    expect((await problemOf(tokens.create({ name: 'One too many' }))).status).toBe(409);
  });

  it('needs a signed-in operator', async () => {
    const error = await problemOf(demoClient(35, createJar()).admin.operatorTokens.list());
    expect(error.status).toBe(401);
  });

  it('builds the same list for the same seed', async () => {
    const first = (await demoClient(36).admin.operatorTokens.list()).data;
    const second = (await demoClient(36).admin.operatorTokens.list()).data;
    expect(second).toEqual(first);
  });
});
