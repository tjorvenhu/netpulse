import { ApiError } from '../errors';
import { createJar, demoClient } from './testkit';
import { DEMO_ADMIN_COOKIE, DEMO_WEB_COOKIE } from './contract';
import { DEMO_PASSKEY_DETAIL } from './passkeys';

const SEED = 71;

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

describe('demo organizations', () => {
  it('needs a web session', async () => {
    const client = demoClient(SEED, createJar());
    expect((await problemOf(client.public.me.organizations.list())).code).toBe('unauthenticated');
  });

  it('lists, invites, hands over and deletes', async () => {
    const client = demoClient(SEED);
    const mine = (await client.public.me.organizations.list()).data;
    const owned = mine.find((o) => o.role === 'owner');
    const member = mine.find((o) => o.role === 'member');
    expect(owned && member).toBeTruthy();
    if (!owned || !member) return;

    const detail = (await client.public.me.organizations.get(owned.id)).data;
    expect(detail.members_list.some((m) => m.you && m.role === 'owner')).toBe(true);
    expect(detail.invitations.length).toBeGreaterThan(0);
    expect((await client.public.me.organizations.get(member.id)).data.invitations).toEqual([]);

    // A member manages nothing.
    expect((await problemOf(client.public.me.organizations.tokens.list(member.id))).status).toBe(
      403,
    );

    const inv = (
      await client.public.me.organizations.invite(owned.id, { email: 'New@Example.org' })
    ).data;
    expect(inv.email).toBe('new@example.org');
    expect(
      (await problemOf(client.public.me.organizations.invite(owned.id, { email: 'x' }))).code,
    ).toBe('validation');
    await client.public.me.organizations.revokeInvitation(owned.id, inv.id);

    const token = (await client.public.me.organizations.tokens.create(owned.id, { label: 'Lab' }))
      .data;
    expect(token.token).toMatch(/^demo_/);
    expect(token.state).toBe('active');

    const nodes = (await client.public.me.organizations.nodes(owned.id)).data;
    expect(nodes.length).toBeGreaterThan(0);
    expect(JSON.stringify(nodes)).not.toMatch(/ipv4|latitude/);

    expect((await problemOf(client.public.me.organizations.leave(owned.id))).status).toBe(409);
    const other = detail.members_list.find((m) => !m.you);
    if (!other) throw new Error('no other member');
    const after = (
      await client.public.me.organizations.transfer(owned.id, {
        user_id: other.user_id,
        password: 'demo-password',
      })
    ).data;
    expect(after.role).toBe('admin');
    await client.public.me.organizations.leave(owned.id);

    const created = (
      await client.public.me.organizations.create({ name: 'Demo Club', is_public: true })
    ).data;
    expect(created.slug).toBe('demo-club');
    expect((await client.public.organizations.get('demo-club')).data.name).toBe('Demo Club');
    await client.public.me.organizations.remove(created.id, 'demo-password');
    expect((await problemOf(client.public.organizations.get('demo-club'))).status).toBe(404);
  });

  it('accepts an invitation', async () => {
    const client = demoClient(SEED + 1);
    const open = (await client.public.me.organizations.invitations.list()).data;
    expect(open.length).toBe(1);
    const joined = (await client.public.me.organizations.invitations.accept(open[0]?.id ?? ''))
      .data;
    expect(joined.role).toBe('member');
    expect((await client.public.me.organizations.invitations.list()).data).toEqual([]);
  });

  it('lets the operations center suspend and delete', async () => {
    const client = demoClient(SEED + 2);
    const all = (await client.admin.organizations.list()).data;
    expect(all.some((o) => o.status === 'suspended')).toBe(true);
    const target = all.find((o) => o.status === 'active' && o.is_public);
    if (!target) throw new Error('no public organization');
    expect(
      (await problemOf(client.admin.organizations.update(target.id, { status: 'suspended' }))).code,
    ).toBe('validation');
    const suspended = (
      await client.admin.organizations.update(target.id, {
        status: 'suspended',
        suspended_reason: 'Spam',
      })
    ).data;
    expect(suspended.active_tokens).toBe(0);
    expect(
      (await client.public.organizations.list()).data.some((o) => o.slug === target.slug),
    ).toBe(false);
    const detail = (await client.admin.organizations.get(target.id)).data;
    expect(detail.members_list.length).toBe(target.members);
    await client.admin.organizations.remove(target.id, 'Asked by the owner');
    expect((await problemOf(client.admin.organizations.get(target.id))).status).toBe(404);
  });
});

describe('demo passkeys', () => {
  it('explains that ceremonies need a real server', async () => {
    const client = demoClient(SEED);
    for (const call of [
      client.public.auth.passkeyLoginBegin(),
      client.public.auth.passkeys.registerBegin('demo-password'),
      client.admin.auth.mfaPasskeyBegin(),
    ]) {
      const p = await problemOf(call);
      expect(p.status).toBe(503);
      expect(p.problem.detail).toBe(DEMO_PASSKEY_DETAIL);
    }
  });

  it('reports the factors and manages the listed passkey', async () => {
    const client = demoClient(SEED);
    const web = (await client.public.auth.mfaStatus()).data;
    expect(web).toMatchObject({ passkeys: 0, required: false });
    const admin = (await client.admin.auth.mfaStatus()).data;
    expect(admin).toMatchObject({ totp: true, passkeys: 1, required: true });
    const [key] = (await client.admin.auth.passkeys.list()).data;
    if (!key) throw new Error('no passkey');
    expect((await client.admin.auth.passkeys.rename(key.id, 'Desk key')).data.name).toBe(
      'Desk key',
    );
    expect((await problemOf(client.admin.auth.passkeys.remove(key.id, 'x'))).code).toBe(
      'validation',
    );
    await client.admin.auth.passkeys.remove(key.id, 'demo-password');
    expect((await client.admin.auth.passkeys.list()).data).toEqual([]);
  });

  it('serves the factor step before the second factor', async () => {
    const client = demoClient(
      SEED,
      createJar({ [DEMO_ADMIN_COOKIE]: 'mfa', [DEMO_WEB_COOKIE]: 'mfa' }),
    );
    expect((await client.admin.auth.mfaStatus()).data.totp).toBe(true);
    expect((await problemOf(client.admin.auth.mfaPasskeyBegin())).status).toBe(503);
    expect((await problemOf(client.admin.organizations.list())).code).toBe('mfa_required');
  });
});
