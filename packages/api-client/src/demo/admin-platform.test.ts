import { ApiError } from '../errors';
import type { ReleaseArtifact } from '../types-admin-ops';
import { demoClient, TEST_NOW } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

const SIGNATURE = btoa('x'.repeat(64));

/** An artifact with the signed manifest `netpulse-release sign` prints for it. */
function signed(version: string, size = 12_000_000): ReleaseArtifact {
  const art = {
    os: 'linux',
    arch: 'amd64',
    url: `https://downloads.netpulse.example/agent/${version}/netpulse-agent-linux-amd64`,
    sha256: 'a'.repeat(64),
    size,
  };
  return { ...art, manifest: btoa(JSON.stringify({ version, ...art, url: undefined })), signature: SIGNATURE, key_id: 'ab12' };
}

const ARTIFACT = signed('9.0.0');

describe('releases', () => {
  const client = demoClient(71);

  it('lists releases of every channel with counts', async () => {
    const all = (await client.admin.releases.list({ limit: 50 })).data;
    expect(new Set(all.map((release) => release.channel))).toEqual(new Set(['stable', 'beta', 'canary']));
    expect(all.some((release) => release.nodes > 0)).toBe(true);
    expect(all.some((release) => release.rollouts > 0)).toBe(true);
    const beta = (await client.admin.releases.list({ channel: 'beta' })).data;
    expect(beta.every((release) => release.channel === 'beta')).toBe(true);
    const withdrawn = (await client.admin.releases.list({ status: 'withdrawn' })).data;
    expect(withdrawn.every((release) => release.status === 'withdrawn')).toBe(true);
  });

  it('checks a new release like the server', async () => {
    const bad = await problemOf(
      client.admin.releases.create({
        version: 'v2',
        channel: 'nightly',
        min_protocol: 7,
        manifest: { artifacts: [{ ...ARTIFACT, url: 'http://example.org/a', sha256: 'xyz' }] },
        manifest_signature: 'short',
      }),
    );
    expect(bad.code).toBe('validation');
    expect(Object.keys(bad.fieldErrors).sort()).toEqual(
      [
        'channel',
        'manifest.artifacts[0].sha256',
        'manifest.artifacts[0].url',
        'manifest_signature',
        'min_protocol',
        'version',
      ].sort(),
    );

    const unsigned = await problemOf(
      client.admin.releases.create({ version: '9.1.0', channel: 'stable', manifest: { artifacts: [{ ...signed('9.1.0'), manifest: '' }] } }),
    );
    expect(Object.keys(unsigned.fieldErrors)).toEqual(['manifest.artifacts[0].manifest']);
    const otherBuild = await problemOf(
      client.admin.releases.create({ version: '9.1.0', channel: 'stable', manifest: { artifacts: [signed('9.0.0')] } }),
    );
    expect(Object.keys(otherBuild.fieldErrors)).toEqual(['manifest.artifacts[0].manifest']);

    const taken = (await client.admin.releases.list({ channel: 'stable', limit: 1 })).data[0];
    const duplicate = await problemOf(client.admin.releases.create({ version: taken?.version ?? '', channel: 'stable' }));
    expect(duplicate.status).toBe(409);
  });

  it('registers, edits, withdraws and deletes a release', async () => {
    const created = (
      await client.admin.releases.create({
        version: '9.0.0',
        channel: 'canary',
        notes: ' Test ',
        manifest: { artifacts: [ARTIFACT] },
      })
    ).data;
    expect(created).toMatchObject({
      version: '9.0.0',
      status: 'available',
      notes: 'Test',
      min_protocol: 1,
      rollouts: 0,
      signature_status: 'verified',
    });
    expect(created.released_at).toBe(new Date(TEST_NOW).toISOString());

    const moved = (await client.admin.releases.update(created.id, { channel: 'beta' })).data;
    expect(moved.channel).toBe('beta');
    expect((await client.admin.releases.get(created.id)).data.channel).toBe('beta');

    const rollout = (await client.admin.rollouts.create({ release_id: created.id, percent: 10, status: 'running' })).data;
    const artifacts = await problemOf(
      client.admin.releases.update(created.id, { manifest: { artifacts: [signed('9.0.0', 5)] } }),
    );
    expect(artifacts.status).toBe(409);

    await client.admin.releases.update(created.id, { status: 'withdrawn' });
    expect((await client.admin.rollouts.get(rollout.id)).data.status).toBe('aborted');
    const restart = await problemOf(client.admin.rollouts.create({ release_id: created.id }));
    expect(restart.status).toBe(409);

    const used = await problemOf(client.admin.releases.remove(created.id));
    expect(used.status).toBe(409);
    await client.admin.rollouts.remove(rollout.id);
    await client.admin.releases.remove(created.id);
    expect((await problemOf(client.admin.releases.get(created.id))).code).toBe('not_found');
  });
});

describe('rollouts', () => {
  const client = demoClient(72);

  it('reports progress as the controller counts it, and a deleted group as missing', async () => {
    const all = (await client.admin.rollouts.list({ limit: 50 })).data;
    for (const rollout of all) {
      if (rollout.status === 'draft') {
        expect(rollout.stats).toEqual({});
        continue;
      }
      const s = rollout.stats as Record<string, number>;
      expect(s.nodes).toBe(s.fetched! + s.staged! + s.updated! + s.failed!);
      expect(s.finished).toBe(s.updated! + s.failed!);
    }
    expect(all.find((rollout) => rollout.status === 'aborted')?.stats).toHaveProperty('auto_paused');

    const release = (await client.admin.releases.list({ status: 'available', limit: 1 })).data[0];
    if (!release) throw new Error('The world has no available release.');
    const group = (
      await client.admin.groups.create({ slug: 'rollout-test', name: 'Rollout test', description: '', kind: 'static', node_ids: [] })
    ).data;
    const scoped = (await client.admin.rollouts.create({ release_id: release.id, group_id: group.id })).data;
    expect(scoped).toMatchObject({ group_name: 'Rollout test', group_missing: false });
    await client.admin.groups.remove(group.id);
    expect((await client.admin.rollouts.get(scoped.id)).data).toMatchObject({ group_id: null, group_name: null, group_missing: true });
  });

  it('follows the allowed transitions', async () => {
    const release = (await client.admin.releases.list({ status: 'available', channel: 'stable', limit: 1 })).data[0];
    if (!release) throw new Error('The world has no available release.');
    const bounds = await problemOf(client.admin.rollouts.create({ release_id: release.id, percent: 120, status: 'paused' }));
    expect(Object.keys(bounds.fieldErrors).sort()).toEqual(['percent', 'status']);
    const group = await problemOf(client.admin.rollouts.create({ release_id: release.id, group_id: 'grp-none' }));
    expect(group.fieldErrors).toHaveProperty('group_id');

    const draft = (await client.admin.rollouts.create({ release_id: release.id, group_id: 'grp-beta', percent: 5 })).data;
    expect(draft).toMatchObject({ status: 'draft', started_at: null, group_id: 'grp-beta', max_failure_pct: 10, stats: {} });
    expect((await problemOf(client.admin.rollouts.update(draft.id, { status: 'paused' }))).status).toBe(409);

    const running = (await client.admin.rollouts.update(draft.id, { status: 'running', percent: 25 })).data;
    expect(running.status).toBe('running');
    expect(running.started_at).not.toBeNull();
    expect((await problemOf(client.admin.rollouts.remove(draft.id))).status).toBe(409);

    await client.admin.rollouts.update(draft.id, { status: 'paused' });
    await client.admin.rollouts.update(draft.id, { status: 'running' });
    const done = (await client.admin.rollouts.update(draft.id, { status: 'completed' })).data;
    expect(done.finished_at).not.toBeNull();
    expect((await problemOf(client.admin.rollouts.update(draft.id, { percent: 50 }))).status).toBe(409);

    const listed = (await client.admin.rollouts.list({ status: 'completed', release: release.id })).data;
    expect(listed.some((rollout) => rollout.id === draft.id)).toBe(true);
    await client.admin.rollouts.remove(draft.id);
  });
});

describe('pipeline, queues and storage', () => {
  const client = demoClient(73);

  it('shows the pipeline without invented counters', async () => {
    const pipeline = (await client.admin.pipeline()).data;
    expect(pipeline.rows_per_minute).toHaveLength(60);
    expect(pipeline.rows_1h).toBe(pipeline.rows_per_minute.reduce((sum, point) => sum + (point.v ?? 0), 0));
    expect(pipeline.rejected_1h).toBeNull();
    expect(pipeline.duplicates_1h).toBeNull();
    expect(pipeline.queue_depth).toBeNull();
    expect(pipeline.notes.length).toBeGreaterThan(0);
  });

  it('answers the queues with 503 like the server', async () => {
    const error = await problemOf(client.admin.queues());
    expect(error.status).toBe(503);
    expect(error.code).toBe('unavailable');
  });

  it('changes the retention within bounds and in order', async () => {
    const storage = (await client.admin.storage.get()).data;
    expect(storage.clickhouse.growth).toHaveLength(14);
    expect(storage.retention.map((setting) => setting.key)).toEqual([
      'retention.raw_days',
      'retention.agg_1m_days',
      'retention.agg_5m_days',
      'retention.agg_1h_days',
      'retention.agg_1d_days',
      'retention.traceroute_days',
      'retention.node_metrics_days',
      'retention.agg_node_1h_days',
      'retention.routing_raw_days',
      'retention.audit_log_days',
    ]);
    const daily = storage.retention.find((setting) => setting.key === 'retention.agg_1d_days');
    expect(daily).toMatchObject({ days: 0, min_days: 0, applied_days: 0 });
    expect(storage.clickhouse.tables.find((table) => table.name === 'agg_1d')?.ttl_days).toBeNull();
    expect(storage.clickhouse.tables.some((table) => table.name === 'audit_logs')).toBe(false);

    expect((await problemOf(client.admin.storage.retention({}))).code).toBe('validation');
    const unknown = await problemOf(client.admin.storage.retention({ 'retention.forever': 3 } as never));
    expect(unknown.fieldErrors).toHaveProperty(['retention.forever']);
    const audit = await problemOf(client.admin.storage.retention({ 'retention.audit_log_days': 30 }));
    expect(audit.fieldErrors).toHaveProperty(['retention.audit_log_days']);
    // agg_1h may not outlive a limited agg_1d; 0 (no limit) is longer than any number.
    const chain = await problemOf(client.admin.storage.retention({ 'retention.agg_1d_days': 365 }));
    expect(chain.fieldErrors).toHaveProperty(['retention.agg_1d_days']);
    const limited = (
      await client.admin.storage.retention({ 'retention.agg_1d_days': 3650, 'retention.traceroute_days': 14 })
    ).data;
    expect(limited.changed).toEqual([
      { key: 'retention.agg_1d_days', table: 'agg_1d', from_days: 0, to_days: 3650 },
      { key: 'retention.traceroute_days', table: 'traceroutes', from_days: 30, to_days: 14 },
    ]);
    expect(
      (await client.admin.storage.get()).data.clickhouse.tables.find((table) => table.name === 'agg_1d')?.ttl_days,
    ).toBe(3650);
    expect((await client.admin.storage.retention({ 'retention.agg_1d_days': 0 })).data.changed).toEqual([
      { key: 'retention.agg_1d_days', table: 'agg_1d', from_days: 3650, to_days: 0 },
    ]);
    const bounds = await problemOf(client.admin.storage.retention({ 'retention.raw_days': 91 }));
    expect(bounds.fieldErrors).toHaveProperty(['retention.raw_days']);
    const order = await problemOf(client.admin.storage.retention({ 'retention.agg_1m_days': 3 }));
    expect(order.fieldErrors).toHaveProperty(['retention.agg_1m_days']);

    const result = (await client.admin.storage.retention({ 'retention.raw_days': 14 })).data;
    expect(result.changed).toEqual([{ key: 'retention.raw_days', table: 'measurements', from_days: 7, to_days: 14 }]);
    expect(result.notes.length).toBeGreaterThan(0);
    const raw = (await client.admin.storage.get()).data.retention[0];
    expect(raw).toMatchObject({ days: 14, stored: true });
    const measurements = (await client.admin.storage.get()).data.clickhouse.tables.find((table) => table.name === 'measurements');
    expect(measurements?.ttl_days).toBe(14);
  });
});

describe('logs', () => {
  const client = demoClient(74);

  it('merges audit entries and node events with filters and cursor', async () => {
    const first = await client.admin.logs({ limit: 20 });
    expect(first.data.entries).toHaveLength(20);
    expect(first.data.notes.length).toBeGreaterThan(0);
    expect(new Set(first.data.entries.map((entry) => entry.source))).toEqual(new Set(['audit', 'node']));
    const cursor = first.page?.next_cursor;
    expect(cursor).toBeTruthy();
    const second = await client.admin.logs({ limit: 20, cursor: cursor ?? '' });
    expect(second.data.entries[0]?.id).not.toBe(first.data.entries[0]?.id);

    const critical = (await client.admin.logs({ severity: 'critical', limit: 50 })).data.entries;
    expect(critical.every((entry) => entry.source === 'node' && entry.severity === 'critical')).toBe(true);
    const node = critical[0]?.node_id ?? '';
    const own = (await client.admin.logs({ node, limit: 50 })).data.entries;
    expect(own.every((entry) => entry.node_id === node)).toBe(true);

    const bad = await problemOf(client.admin.logs({ source: 'kernel' }));
    expect(bad.fieldErrors).toHaveProperty('source');
  });
});
