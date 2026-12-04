import { ApiError } from '../errors';
import { demoClient } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

describe('users', () => {
  const client = demoClient(81);
  const users = client.admin.users;

  it('lists staff and contributors with filters', async () => {
    const all = (await users.list({ limit: 200 })).data;
    expect(all.some((user) => user.role === 'contributor')).toBe(true);
    expect(all.some((user) => user.role === 'super_administrator')).toBe(true);
    const analysts = (await users.list({ role: ['analyst'] })).data;
    expect(analysts.length).toBeGreaterThan(0);
    expect(analysts.every((user) => user.role === 'analyst')).toBe(true);
    const found = (await users.list({ q: 'keiko' })).data;
    expect(found.map((user) => user.display_name)).toEqual(['Keiko Arai']);
    expect((await problemOf(users.list({ status: ['locked'] }))).status).toBe(400);
  });

  it('shows the detail and refuses an unknown id', async () => {
    const first = (await users.list({ role: ['contributor'], limit: 1 })).data[0];
    const detail = (await users.get(first?.id ?? '')).data;
    expect(detail.owned_nodes).toBeGreaterThanOrEqual(0);
    expect(detail).toHaveProperty('active_sessions');
    expect((await problemOf(users.get('nope'))).status).toBe(404);
  });

  it('invites an account within the rights of an administrator', async () => {
    const created = (
      await users.invite({
        email: 'New.Analyst@Example.org',
        display_name: 'New Analyst',
        role: 'analyst',
        locale: '',
      })
    ).data;
    expect(created).toMatchObject({
      email: 'new.analyst@example.org',
      status: 'active',
      has_password: false,
      locale: 'en',
    });
    expect(
      (
        await problemOf(
          users.invite({
            email: 'new.analyst@example.org',
            display_name: '',
            role: 'analyst',
            locale: 'en',
          }),
        )
      ).status,
    ).toBe(409);
    expect(
      (
        await problemOf(
          users.invite({
            email: 'boss@example.org',
            display_name: '',
            role: 'administrator',
            locale: 'en',
          }),
        )
      ).status,
    ).toBe(403);
    const bad = await problemOf(
      users.invite({ email: 'x@example.org', display_name: '', role: 'king', locale: 'en' }),
    );
    expect(bad.problem.errors?.[0]?.field).toBe('role');
    const audit = (await client.admin.audit({ action: 'user.create' })).data;
    expect(audit[0]?.entity_id).toBe(created.id);
  });

  it('changes role and status, but never of the own account or a higher role', async () => {
    const session = (await client.admin.auth.session()).data;
    const me = session.user.id;
    expect((await problemOf(users.update(me, { role: 'analyst' }))).status).toBe(403);
    expect((await problemOf(users.update(me, { status: 'disabled' }))).status).toBe(403);
    const renamed = (await users.update(me, { display_name: 'Demo Admin' })).data;
    expect(renamed.display_name).toBe('Demo Admin');

    const operator = (await users.list({ role: ['operator'], status: ['active'] })).data[0];
    const id = operator?.id ?? '';
    expect((await users.update(id, { role: 'analyst' })).data.role).toBe('analyst');
    expect((await users.update(id, { status: 'disabled' })).data.status).toBe('disabled');
    expect((await problemOf(users.sendPasswordReset(id))).status).toBe(409);
    expect((await problemOf(users.update(id, { status: 'locked' }))).status).toBe(400);
    expect((await problemOf(users.update(id, { role: 'administrator' }))).status).toBe(403);

    const superAdmin = (await users.list({ role: ['super_administrator'] })).data[0];
    expect(
      (await problemOf(users.update(superAdmin?.id ?? '', { display_name: 'x' }))).status,
    ).toBe(403);
  });

  it('resets the second factor and ends sessions', async () => {
    const analyst = (await users.list({ role: ['analyst'], status: ['active'] })).data.find(
      (user) => user.mfa_enabled,
    );
    const id = analyst?.id ?? '';
    await users.resetMfa(id);
    const detail = (await users.get(id)).data;
    expect(detail.mfa_enabled).toBe(false);
    expect(detail.active_sessions).toBe(0);
    await users.revokeSessions(id);
    const actions = (await client.admin.audit({ entity_id: id })).data.map((row) => row.action);
    expect(actions).toEqual(expect.arrayContaining(['user.mfa_reset', 'user.sessions_revoked']));
  });

  it('refuses to delete an account that owns nodes', async () => {
    const contributors = (await users.list({ role: ['contributor'], limit: 200 })).data;
    const owners = await Promise.all(
      contributors.map(async (user) => (await users.get(user.id)).data),
    );
    const owner = owners.find((user) => user.owned_nodes > 0);
    const free = owners.find((user) => user.owned_nodes === 0);
    expect((await problemOf(users.remove(owner?.id ?? ''))).status).toBe(409);
    if (free) {
      await users.remove(free.id);
      expect((await problemOf(users.get(free.id))).status).toBe(404);
    }
  });

  it('lists the roles like rbac.go', async () => {
    const roles = (await client.admin.roles()).data;
    expect(roles.map((role) => role.role)).toEqual([
      'contributor',
      'analyst',
      'operator',
      'administrator',
      'super_administrator',
    ]);
    const admin = roles.find((role) => role.role === 'administrator');
    expect(admin?.requires_mfa).toBe(true);
    expect(admin?.permissions).toContain('users.write');
    expect(admin?.permissions).not.toContain('roles.write');
    expect(roles.find((role) => role.role === 'analyst')?.permissions).not.toContain('nodes.write');
  });
});

describe('api keys', () => {
  const client = demoClient(82);
  const keys = client.admin.apiKeys;

  it('creates a key, shows the secret once, rotates and revokes it', async () => {
    const owner = (await client.admin.users.list({ role: ['analyst'], status: ['active'] }))
      .data[0];
    const created = (
      await keys.create({
        user_id: owner?.id ?? '',
        name: 'Export',
        scopes: [],
        rate_limit_per_min: 0,
        expires_at: null,
      })
    ).data;
    expect(created.key).toMatch(new RegExp(`^np_${created.prefix}_[a-z2-7]{32}$`));
    expect(created.scopes).toEqual(['read']);
    expect(created.rate_limit_per_min).toBe(120);
    const listed = (await keys.list({ user: owner?.id ?? '' })).data.find(
      (key) => key.id === created.id,
    );
    expect(listed).toBeDefined();
    expect(listed).not.toHaveProperty('key');

    const rotated = (await keys.rotate(created.id)).data;
    expect(rotated.id).not.toBe(created.id);
    expect(rotated.key).not.toBe(created.key);
    const revokedOld = (await keys.list({ revoked: true })).data.find(
      (key) => key.id === created.id,
    );
    expect(revokedOld?.revoked_at).not.toBeNull();

    await keys.revoke(rotated.id);
    expect((await problemOf(keys.revoke(rotated.id))).status).toBe(404);
  });

  it('validates like the server', async () => {
    const owner = (await client.admin.users.list({ role: ['operator'], status: ['active'] }))
      .data[0];
    const base = {
      user_id: owner?.id ?? '',
      name: 'x',
      scopes: ['read'],
      rate_limit_per_min: 60,
      expires_at: null,
    };
    expect(
      (await problemOf(keys.create({ ...base, user_id: '' }))).problem.errors?.[0]?.field,
    ).toBe('user_id');
    expect((await problemOf(keys.create({ ...base, name: '' }))).problem.errors?.[0]?.field).toBe(
      'name',
    );
    expect(
      (await problemOf(keys.create({ ...base, scopes: ['write'] }))).problem.errors?.[0]?.field,
    ).toBe('scopes');
    expect(
      (await problemOf(keys.create({ ...base, rate_limit_per_min: 7000 }))).problem.errors?.[0]
        ?.field,
    ).toBe('rate_limit_per_min');
    expect(
      (await problemOf(keys.create({ ...base, expires_at: '2020-01-01T00:00:00Z' }))).problem
        .errors?.[0]?.field,
    ).toBe('expires_at');
  });
});

describe('audit log', () => {
  const client = demoClient(83);

  it('filters by actor type, action prefix, time and text', async () => {
    const system = (await client.admin.audit({ actor_type: ['system'] })).data;
    expect(system.length).toBeGreaterThan(0);
    expect(system.every((row) => row.actor_type === 'system' && row.ip === null)).toBe(true);
    const auth = (await client.admin.audit({ action: 'auth.' })).data;
    expect(auth.every((row) => row.action.startsWith('auth.'))).toBe(true);
    const all = (await client.admin.audit({ limit: 200 })).data;
    const middle = all[50]?.at ?? '';
    const older = (await client.admin.audit({ to: middle, limit: 200 })).data;
    expect(older.every((row) => row.at < middle)).toBe(true);
    expect((await problemOf(client.admin.audit({ actor_type: ['robot'] }))).status).toBe(400);
    expect((await problemOf(client.admin.audit({ actor: 'someone' }))).status).toBe(400);
  });
});

describe('notifications', () => {
  const client = demoClient(84);
  const channels = client.admin.notifications.channels;
  const rules = client.admin.notifications.rules;

  it('creates a channel, tests it and verifies it', async () => {
    const created = (
      await channels.create({
        name: 'Ops hook',
        kind: 'webhook',
        config: { url: 'https://hooks.example.org/in/abc', secret: 'abc-signing-secret-01' },
        enabled: null,
      })
    ).data;
    expect(created).toMatchObject({
      config_summary: 'hooks.example.org',
      enabled: true,
      verified_at: null,
    });
    expect(created).not.toHaveProperty('config');
    const result = (await channels.test(created.id)).data;
    expect(result.sent).toBe(true);
    expect(result.channel.verified_at).not.toBeNull();
    const deliveries = (await client.admin.notifications.deliveries({ channel: created.id })).data;
    expect(deliveries[0]?.event_type).toBe('channel.test');

    const changed = (
      await channels.update(created.id, { config: { url: 'https://hooks.example.org/in/new' } })
    ).data;
    expect(changed.verified_at).toBeNull();
  });

  it('reports a refused test message without failing the request', async () => {
    const pager = (await channels.list()).data.find((channel) => channel.name === 'Old pager');
    const result = (await channels.test(pager?.id ?? '')).data;
    expect(result.sent).toBe(false);
    expect(result.error).toContain('HTTP 410');
  });

  it('validates channel configurations', async () => {
    const email = await problemOf(
      channels.create({ name: 'Mail', kind: 'email', config: { address: 'nope' }, enabled: null }),
    );
    expect(email.problem.errors?.[0]?.field).toBe('config.address');
    const http = await problemOf(
      channels.create({
        name: 'Hook',
        kind: 'slack',
        config: { url: 'http://insecure.example.org' },
        enabled: null,
      }),
    );
    expect(http.problem.errors?.[0]?.field).toBe('config.url');
    const matrix = await problemOf(
      channels.create({
        name: 'Room',
        kind: 'matrix',
        config: { homeserver: 'https://m.example.org', room_id: 'ops' },
        enabled: null,
      }),
    );
    expect(matrix.problem.errors?.map((error) => error.field)).toEqual([
      'config.room_id',
      'config.access_token',
    ]);
    expect(
      (await problemOf(channels.create({ name: 'Fax', kind: 'fax', config: {}, enabled: null })))
        .problem.errors?.[0]?.field,
    ).toBe('kind');
  });

  it('creates, changes and deletes rules', async () => {
    const channel = (await channels.list()).data[0];
    const rule = (
      await rules.create({
        channel_id: channel?.id ?? '',
        name: 'Hijacks',
        enabled: null,
        filter: {
          events: ['incident.created'],
          categories: ['potential_bgp_hijack'],
          countries: ['de'],
        },
        cooldown_sec: null,
        digest: '',
      })
    ).data;
    expect(rule).toMatchObject({ cooldown_sec: 900, digest: 'immediate', enabled: true });
    expect(rule.filter.countries).toEqual(['DE']);
    expect((await rules.update(rule.id, { enabled: false, digest: 'hourly' })).data).toMatchObject({
      enabled: false,
      digest: 'hourly',
    });
    const bad = await problemOf(
      rules.update(rule.id, { filter: { events: ['Incident Created'], min_severity: 'huge' } }),
    );
    expect(bad.problem.errors?.map((error) => error.field)).toEqual([
      'filter.events',
      'filter.min_severity',
    ]);
    expect(
      (await problemOf(rules.update(rule.id, { cooldown_sec: 10 }))).problem.errors?.[0]?.field,
    ).toBe('cooldown_sec');
    await rules.remove(rule.id);
    expect((await problemOf(rules.remove(rule.id))).status).toBe(404);
  });

  it('deletes the rules of a deleted channel', async () => {
    const list = (await channels.list()).data;
    const withRules = list.find((channel) => channel.name === 'On-call webhook');
    expect((await rules.list({ channel: withRules?.id ?? '' })).data.length).toBeGreaterThan(0);
    await channels.remove(withRules?.id ?? '');
    expect((await rules.list({ channel: withRules?.id ?? '' })).data).toEqual([]);
  });
});

describe('settings', () => {
  const client = demoClient(85);
  const settings = client.admin.settings;

  it('lists every known key with type and editability', async () => {
    const all = (await settings.list()).data;
    expect(all.map((setting) => setting.key)).toContain('scheduler.bucket_shares');
    const stop = all.find((setting) => setting.key === 'scheduler.emergency_stop');
    expect(stop?.editable).toBe(false);
    expect(stop?.read_only_reason).toContain('/scheduler/emergency-stop');
    expect(all.find((setting) => setting.key === 'public.min_cell_nodes')?.default).toBe(3);
  });

  it('changes all or nothing', async () => {
    const bad = await problemOf(
      settings.update({
        'scheduler.interval_sec': 5,
        'public.min_cell_nodes': 4,
        'retention.raw_days': 3,
        unknown: 1,
      }),
    );
    expect(bad.problem.errors?.map((error) => error.field)).toEqual([
      'retention.raw_days',
      'scheduler.interval_sec',
      'unknown',
    ]);
    const unchanged = (await settings.list()).data.find(
      (setting) => setting.key === 'public.min_cell_nodes',
    );
    expect(unchanged?.value).toBeNull();

    const shares = {
      regional: 0.5,
      global_reference: 0.2,
      supra_regional: 0.1,
      diagnostic: 0.1,
      node_to_node: 0.1,
    };
    const next = (
      await settings.update({ 'public.min_cell_nodes': 4, 'scheduler.bucket_shares': shares })
    ).data;
    expect(next.find((setting) => setting.key === 'public.min_cell_nodes')?.value).toBe(4);
    expect(next.find((setting) => setting.key === 'scheduler.bucket_shares')?.value).toEqual(
      shares,
    );
    const wrongSum = await problemOf(
      settings.update({ 'scheduler.bucket_shares': { ...shares, regional: 0.9 } }),
    );
    expect(wrongSum.problem.errors?.[0]?.field).toBe('scheduler.bucket_shares');
    expect((await problemOf(settings.update({}))).status).toBe(400);
  });
});
