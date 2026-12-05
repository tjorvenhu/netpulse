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

const NEW_TARGET = {
  name: 'Example status endpoint',
  host: 'status.example-isp.example',
  category: 'service',
  protocols: ['ping', 'http'],
  ports: [443],
};

describe('target registry', () => {
  it('creates a target in review, edits it and deletes it', async () => {
    const adm = demoClient(71).admin;
    const bad = await problemOf(
      adm.targets.create({ ...NEW_TARGET, host: 'https://x/', protocols: [] }),
    );
    expect(bad.fieldErrors).toHaveProperty('host');
    expect(bad.fieldErrors).toHaveProperty('protocols');

    const ports = await problemOf(adm.targets.create({ ...NEW_TARGET, ports: [22] }));
    expect(ports.fieldErrors).toHaveProperty('ports');

    const created = (await adm.targets.create(NEW_TARGET)).data;
    expect(created.status).toBe('pending_review');
    expect(created.slug).toBe('example-status-endpoint');
    expect((await adm.targets.pending({ limit: 200 })).data.some((t) => t.id === created.id)).toBe(
      true,
    );
    expect((await problemOf(adm.targets.create(NEW_TARGET))).code).toBe('conflict');

    const edited = (await adm.targets.update(created.id, { priority: 70, tags: ['status'] })).data;
    expect(edited.priority).toBe(70);
    expect(edited.tags).toEqual(['status']);
    const history = (await adm.targets.history(created.id)).data;
    expect(history.map((entry) => entry.action)).toEqual(['edited', 'submitted']);

    await adm.targets.remove(created.id);
    expect((await problemOf(adm.targets.get(created.id))).status).toBe(404);
  });

  it('sends an approved target back to review when its host changes', async () => {
    const adm = demoClient(72).admin;
    const approved = (await adm.targets.list({ status: 'approved', category: 'service', limit: 1 }))
      .data[0];
    if (!approved) throw new Error('no approved service target');
    const moved = (await adm.targets.update(approved.id, { host: 'moved.example.org' })).data;
    expect(moved.status).toBe('pending_review');
    expect(moved.live.nodes_assigned).toBe(0);
  });

  it('merges a duplicate into another target', async () => {
    const adm = demoClient(73).admin;
    const [first, second] = (
      await adm.targets.list({ status: 'approved', category: 'dns_resolver', limit: 2 })
    ).data;
    if (!first || !second) throw new Error('two resolvers expected');
    expect(
      (await problemOf(adm.targets.merge({ source_id: first.id, target_id: first.id })))
        .fieldErrors,
    ).toHaveProperty('target_id');
    const survivor = (await adm.targets.merge({ source_id: first.id, target_id: second.id })).data;
    expect(survivor.id).toBe(second.id);
    const source = (await adm.targets.get(first.id)).data;
    expect(source.status).toBe('disabled');
    expect(source.enabled).toBe(false);
    expect(
      (await problemOf(adm.targets.merge({ source_id: first.id, target_id: second.id }))).code,
    ).toBe('conflict');
    expect((await adm.targets.history(second.id)).data[0]?.action).toBe('merged');
  });

  it('lists the nodes that measure a target', async () => {
    const adm = demoClient(74).admin;
    const target = (await adm.targets.list({ status: 'approved', limit: 1 })).data[0];
    if (!target) throw new Error('no approved target');
    const nodes = await adm.targets.nodes(target.id, { limit: 10 });
    expect(nodes.page?.total).toBe(target.live.nodes_assigned);
    expect(nodes.data[0]?.plan.id).toBeTruthy();
  });
});

describe('providers and entities', () => {
  it('lists providers with target counts and keeps those with targets', async () => {
    const adm = demoClient(75).admin;
    const list = (await adm.providers.list({ limit: 200 })).data;
    expect(list.length).toBeGreaterThan(5);
    const used = list.find((provider) => provider.targets > 0);
    if (!used) throw new Error('a provider with targets expected');
    expect((await problemOf(adm.providers.remove(used.id))).code).toBe('conflict');

    const bad = await problemOf(
      adm.providers.create({ name: '', status_api_url: 'https://status.example.org/api' }),
    );
    expect(bad.fieldErrors).toHaveProperty('name');
    expect(bad.fieldErrors).toHaveProperty('status_api_kind');

    const created = (
      await adm.providers.create({ name: 'Example Transit', kind: 'transit', country: 'de' })
    ).data;
    expect(created.slug).toBe('example-transit');
    expect(created.country).toBe('DE');
    const renamed = (await adm.providers.update(created.id, { name: 'Example Transit AG' })).data;
    expect(renamed.name).toBe('Example Transit AG');
    await adm.providers.remove(created.id);
    expect((await problemOf(adm.providers.get(created.id))).status).toBe(404);

    const entities = (await adm.entities({ provider: used.id })).data;
    expect(entities.every((entity) => entity.provider?.id === used.id)).toBe(true);
  });
});

describe('blocklist', () => {
  it('blocks a host at once and switches the matching target off', async () => {
    const adm = demoClient(76).admin;
    const target = (await adm.targets.list({ status: 'approved', category: 'service', limit: 1 }))
      .data[0];
    if (!target) throw new Error('no approved service target');

    expect(
      (await problemOf(adm.blocklist.create({ kind: 'cidr', value: 'nonsense', reason: 'x' })))
        .fieldErrors,
    ).toMatchObject({
      value: expect.any(String),
      reason: expect.any(String),
    });

    const result = (
      await adm.blocklist.create({
        kind: 'hostname',
        value: target.host.toUpperCase(),
        reason: 'Opt-out by mail.',
        origin: 'opt_out',
      })
    ).data;
    expect(result.value).toBe(target.host);
    expect(result.effect.targets_disabled).toBe(1);
    expect(result.effect.nodes_bumped).toBeGreaterThan(0);
    expect((await adm.targets.get(target.id)).data.status).toBe('opted_out');
    expect(
      (
        await problemOf(
          adm.blocklist.create({ kind: 'hostname', value: target.host, reason: 'Again.' }),
        )
      ).code,
    ).toBe('conflict');
    expect(
      (await problemOf(adm.targets.create({ ...NEW_TARGET, host: target.host }))).fieldErrors,
    ).toHaveProperty('host');

    const changed = (
      await adm.blocklist.update(result.id, { reason: 'Opt-out by mail, ticket 4711.' })
    ).data;
    expect(changed.reason).toBe('Opt-out by mail, ticket 4711.');
    expect(
      (
        await problemOf(
          adm.blocklist.update(result.id, { expires_at: new Date(TEST_NOW - 1000).toISOString() }),
        )
      ).fieldErrors,
    ).toHaveProperty('expires_at');

    const optOuts = (await adm.blocklist.list({ origin: 'opt_out' })).data;
    expect(optOuts.every((entry) => entry.origin === 'opt_out')).toBe(true);
    expect((await adm.blocklist.list({ in_force: false })).data.length).toBeGreaterThan(0);

    await adm.blocklist.remove(result.id);
    expect((await adm.blocklist.list({ q: target.host })).data).toHaveLength(0);
  });
});

describe('discovery', () => {
  it('starts a sync that finishes after a few seconds', async () => {
    let now = TEST_NOW;
    const adm = demoClient(77, undefined, () => now).admin;
    const list = (await adm.discovery.sources()).data;
    const peeringdb = list.find((source) => source.id === 'peeringdb');
    expect(peeringdb?.health).toBe('failing');
    const disabled = list.find((source) => !source.enabled);
    if (!disabled) throw new Error('a disabled source expected');
    expect((await problemOf(adm.discovery.sync(disabled.id))).code).toBe('conflict');

    const started = (await adm.discovery.sync('ripestat')).data;
    expect(started.source_id).toBe('ripestat');
    const running = (await adm.discovery.runs({ source: 'ripestat', limit: 1 })).data[0];
    expect(running?.id).toBe(started.run_id);
    expect(running?.status).toBe('running');

    now += 60_000;
    const finished = (await adm.discovery.runs({ source: 'ripestat', limit: 1 })).data[0];
    expect(finished?.status).toBe('success');
    expect(finished?.items_seen).toBeGreaterThan(0);
    const source = (await adm.discovery.sources()).data.find((entry) => entry.id === 'ripestat');
    expect(source?.last_run?.id).toBe(started.run_id);
    expect(source?.health).toBe('ok');
  });

  it('keeps credentials write-only and starts a waiting source once its token is set', async () => {
    const adm = demoClient(78).admin;
    const before = (await adm.discovery.credentials.list()).data;
    expect(before.map((entry) => `${entry.source_id}/${entry.key}`)).toEqual([
      'cloud_regions/hetzner_api_token',
      'cloudflare_radar/api_token',
      'peeringdb/api_key',
      'routeviews/collectors',
    ]);
    const pdb = before.find((entry) => entry.source_id === 'peeringdb');
    expect(pdb?.origin).toBe('environment');
    expect(pdb?.value).toBeNull();
    expect(pdb?.hint).toMatch(/^….{4}$/);

    const radar = (await adm.discovery.sources()).data.find((s) => s.id === 'cloudflare_radar');
    expect(radar?.last_error).toBe('not configured: NETPULSE_CLOUDFLARE_RADAR_TOKEN is not set');
    expect((await problemOf(adm.discovery.sync('cloudflare_radar'))).status).toBe(503);

    const bad = await problemOf(
      adm.discovery.credentials.set('cloudflare_radar', 'api_token', { value: 'has a space' }),
    );
    expect(bad.fieldErrors).toHaveProperty('value');

    const token = 'demo-radar-token-0123456789-WXYZ';
    const changed = (
      await adm.discovery.credentials.set('cloudflare_radar', 'api_token', { value: token })
    ).data;
    expect(JSON.stringify(changed)).not.toContain(token);
    expect(changed.credential.origin).toBe('stored');
    expect(changed.credential.hint).toBe('…WXYZ');
    expect(changed.sync_started).toBe(true);
    const runs = (await adm.discovery.runs({ source: 'cloudflare_radar' })).data;
    expect(runs[0]?.status).toBe('running');
    expect(JSON.stringify((await adm.discovery.credentials.list()).data)).not.toContain(token);

    await adm.discovery.credentials.clear('peeringdb', 'api_key');
    await adm.discovery.credentials.set('peeringdb', 'api_key', { value: 'gui-key-abcdefgh-1234' });
    await adm.discovery.credentials.clear('peeringdb', 'api_key');
    const after = (await adm.discovery.credentials.list()).data;
    expect(after.find((entry) => entry.source_id === 'peeringdb')?.origin).toBe('environment');

    const off = (await adm.discovery.credentials.set('routeviews', 'collectors', { value: 'off' }))
      .data;
    expect(off.credential.value).toBe('off');
    const routeviews = (await adm.discovery.sources()).data.find((s) => s.id === 'routeviews');
    expect(routeviews?.enabled).toBe(false);
    expect(
      (await problemOf(adm.discovery.credentials.set('nope', 'api_key', { value: token }))).status,
    ).toBe(404);
  });
});
