import { ApiError } from '../errors';
import { demoClient, TEST_NOW } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

describe('node groups', () => {
  const client = demoClient(71);
  const adm = client.admin;

  it('lists the seeded groups with members and bound policies', async () => {
    const groups = (await adm.groups.list()).data;
    const anchors = groups.find((group) => group.id === 'grp-anchors');
    expect(anchors?.kind).toBe('dynamic');
    expect(anchors?.rules).toEqual({ field: 'role', op: 'eq', value: 'anchor' });
    expect(anchors?.policies).toBe(1);
    const members = (await adm.groups.members('grp-anchors', { limit: 200 })).data;
    expect(members.length).toBe(anchors?.members);
    expect(members.every((node) => node.role === 'anchor')).toBe(true);
    const beta = groups.find((group) => group.id === 'grp-beta');
    expect(beta?.kind).toBe('static');
    expect(beta?.rules).toBeNull();
  });

  it('previews, creates, edits and deletes a dynamic group', async () => {
    const rules = { all: [{ field: 'network_type', op: 'eq', value: 'RES' }, { field: 'has_ipv6', op: 'eq', value: true }] };
    const preview = (await adm.groups.preview(rules)).data;
    expect(preview.count).toBeGreaterThan(0);
    expect(preview.sample.every((node) => node.network_type === 'RES')).toBe(true);

    const bad = await problemOf(adm.groups.preview({ field: 'colour', op: 'eq', value: 'red' }));
    expect(bad.fieldErrors).toHaveProperty('rules.field');

    const created = (await adm.groups.create({ slug: 'res-v6', name: 'Residential with IPv6', description: '', kind: 'dynamic', rules })).data;
    expect(created.members).toBe(preview.count);

    const duplicate = await problemOf(adm.groups.create({ slug: 'res-v6', name: 'Again', description: '', kind: 'dynamic', rules }));
    expect(duplicate.code).toBe('conflict');

    const edited = (await adm.groups.update(created.id, { name: 'Residential IPv6', rules: { field: 'network_type', op: 'eq', value: 'RES' } })).data;
    expect(edited.name).toBe('Residential IPv6');
    expect(edited.members).toBeGreaterThanOrEqual(created.members);

    await adm.groups.remove(created.id);
    expect((await problemOf(adm.groups.get(created.id))).status).toBe(404);
  });

  it('keeps a group that policies use', async () => {
    const blocked = await problemOf(adm.groups.remove('grp-mobile'));
    expect(blocked.code).toBe('conflict');
  });

  it('creates a static group from node ids', async () => {
    const nodes = (await adm.nodes.list({ limit: 3 })).data;
    const created = (await adm.groups.create({ slug: 'hand-picked', name: 'Hand picked', description: '', kind: 'static', node_ids: nodes.map((node) => node.id) })).data;
    expect(created.members).toBe(3);
    const unknown = await problemOf(adm.groups.create({ slug: 'unknown', name: 'Unknown', description: '', kind: 'static', node_ids: ['nope'] }));
    expect(unknown.fieldErrors).toHaveProperty('node_ids');
  });
});

describe('node policies', () => {
  const adm = demoClient(72).admin;

  it('lists policies by priority and validates settings', async () => {
    const policies = (await adm.policies.list()).data;
    const priorities = policies.map((policy) => policy.priority);
    expect(priorities).toEqual([...priorities].sort((a, b) => b - a));
    expect(policies.every((policy) => policy.group !== null)).toBe(true);

    const bad = await problemOf(adm.policies.create({ name: 'Bad', description: '', enabled: true, group_id: null, priority: 10, settings: { max_traffic_mb_day: -1 } }));
    expect(bad.fieldErrors).toHaveProperty('settings.max_traffic_mb_day');

    const created = (await adm.policies.create({ name: 'All nodes: slow', description: '', enabled: null, group_id: null, priority: null, settings: { max_measurements_per_min: 30 } })).data;
    expect(created.priority).toBe(100);
    expect(created.enabled).toBe(true);
    expect(created.group).toBeNull();

    const disabled = (await adm.policies.update(created.id, { enabled: false, group_id: 'grp-mobile' })).data;
    expect(disabled.enabled).toBe(false);
    expect(disabled.group?.id).toBe('grp-mobile');

    await adm.policies.remove(created.id);
    expect((await problemOf(adm.policies.get(created.id))).status).toBe(404);
  });
});

describe('enrollment tokens', () => {
  const adm = demoClient(73).admin;

  it('creates a token, shows the secret once and revokes it', async () => {
    const anchor = await problemOf(
      adm.enrollmentTokens.create({ label: 'x', ownership: 'community', is_anchor: true, auto_approve: null, default_tags: [], max_uses: null, expires_at: null, owner_user_id: null }),
    );
    expect(anchor.fieldErrors).toHaveProperty('is_anchor');

    const created = (
      await adm.enrollmentTokens.create({
        label: 'Lab rack',
        ownership: 'platform',
        is_anchor: false,
        auto_approve: null,
        default_tags: ['Lab'],
        max_uses: 5,
        expires_at: new Date(TEST_NOW + 86_400_000).toISOString(),
        owner_user_id: null,
      })
    ).data;
    expect(created.token).toMatch(/^npe_/);
    expect(created.state).toBe('active');
    expect(created.default_tags).toEqual(['lab']);

    const listed = (await adm.enrollmentTokens.list()).data.find((token) => token.id === created.id);
    expect(listed).toBeDefined();
    expect(listed).not.toHaveProperty('token');

    await adm.enrollmentTokens.revoke(created.id);
    const revoked = (await adm.enrollmentTokens.list({ state: 'revoked' })).data;
    expect(revoked.some((token) => token.id === created.id)).toBe(true);
  });
});

describe('node commands', () => {
  const adm = demoClient(75).admin;

  it('lists the commands an action queued until the next heartbeat', async () => {
    const node = (await adm.nodes.list({ status: 'online', limit: 1 })).data[0];
    if (!node) throw new Error('The world has no online node.');
    expect((await adm.nodeCommands(node.id)).data).toEqual([]);
    await adm.nodes.action(node.id, { action: 'pause', reason: 'Power work' });
    await adm.nodes.action(node.id, { action: 'refresh_plan' });
    const queued = (await adm.nodeCommands(node.id)).data;
    expect(queued.map((command) => command.type)).toEqual(['pause', 'refresh_plan']);
    expect(queued[0]?.reason).toBe('Power work');
    expect((await problemOf(adm.nodeCommands('nope'))).status).toBe(404);
  });
});

describe('registrations, regions and networks', () => {
  const adm = demoClient(74).admin;

  it('returns pending nodes and accounts as one object', async () => {
    const reply = await adm.registrations();
    expect(Array.isArray(reply.data.nodes)).toBe(true);
    expect(reply.data.accounts.length).toBeGreaterThan(0);
    const pending = (await adm.nodes.list({ status: 'pending', limit: 200 })).page?.total;
    expect(reply.page?.total).toBe(pending);
  });

  it('counts nodes per country, region and city', async () => {
    const countries = (await adm.regions({ level: 'country', limit: 200 })).data;
    const total = countries.reduce((sum, row) => sum + row.nodes, 0);
    expect(total).toBe((await adm.nodes.list({ limit: 1 })).page?.total);
    const first = countries[0];
    expect(first?.region_code).toBe('');
    const statusSum = Object.values(first?.status ?? {}).reduce((sum, value) => sum + value, 0);
    expect(statusSum).toBe(first?.nodes);

    const cities = (await adm.regions({ level: 'city', country: first?.country ?? 'DE', limit: 200 })).data;
    expect(cities.every((row) => row.country === first?.country && row.city !== '')).toBe(true);
    expect(await problemOf(adm.regions({ level: 'planet' as 'city' }))).toBeInstanceOf(ApiError);
  });

  it('lists networks largest first', async () => {
    const rows = (await adm.networks({ limit: 50 })).data;
    const sizes = rows.map((row) => row.nodes);
    expect(sizes).toEqual([...sizes].sort((a, b) => b - a));
    expect(rows[0]?.node_names.length).toBeLessThanOrEqual(10);
  });
});
