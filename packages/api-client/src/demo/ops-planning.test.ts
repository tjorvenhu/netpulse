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

describe('plans', () => {
  const client = demoClient(71);

  it('creates a draft, changes, archives, restores and deletes it', async () => {
    const invalid = await problemOf(
      client.admin.plans.create({
        name: '',
        measurement_type: 'ping',
        target_selector: {},
        interval_sec: 10,
      }),
    );
    expect(invalid.fieldErrors).toHaveProperty('name');
    expect(invalid.fieldErrors).toHaveProperty('target_selector');
    expect(invalid.fieldErrors).toHaveProperty('interval_sec');

    const created = (
      await client.admin.plans.create({
        name: 'Resolver latency, Nordics',
        measurement_type: 'dns',
        target_selector: { categories: ['dns_resolver'], countries: ['se', 'no'] },
      })
    ).data;
    expect(created.status).toBe('draft');
    expect(created.built_in).toBe(false);
    expect(created.target_selector.countries).toEqual(['SE', 'NO']);
    expect((await client.admin.plans.list({ q: 'Nordics' })).data.map((plan) => plan.id)).toContain(
      created.id,
    );

    const changed = (
      await client.admin.plans.update(created.id, { interval_sec: 600, nodes_per_target: 8 })
    ).data;
    expect(changed.interval_sec).toBe(600);
    expect(changed.nodes_per_target).toBe(8);

    const typeChange = await problemOf(
      client.admin.plans.update(created.id, { measurement_type: 'ping' }),
    );
    expect(typeChange.fieldErrors).toHaveProperty('measurement_type');
    const statusChange = await problemOf(
      client.admin.plans.update(created.id, { status: 'active' }),
    );
    expect(statusChange.fieldErrors).toHaveProperty('status');

    expect((await client.admin.plans.activate(created.id)).data.status).toBe('active');
    expect((await problemOf(client.admin.plans.remove(created.id))).problem.status).toBe(409);
    expect((await client.admin.plans.pause(created.id)).data.status).toBe('paused');
    expect((await client.admin.plans.update(created.id, { status: 'archived' })).data.status).toBe(
      'archived',
    );
    expect((await client.admin.plans.update(created.id, { status: 'draft' })).data.status).toBe(
      'draft',
    );
    await client.admin.plans.remove(created.id);
    expect((await problemOf(client.admin.plans.get(created.id))).problem.status).toBe(404);
  });

  it('refuses to delete a built-in plan and filters by type', async () => {
    const builtIn = (await client.admin.plans.list({ built_in: true })).data[0];
    if (!builtIn) throw new Error('The world has no built-in plan.');
    expect((await problemOf(client.admin.plans.remove(builtIn.id))).problem.status).toBe(409);
    const pings = (await client.admin.plans.list({ type: 'ping' })).data;
    expect(pings.every((plan) => plan.measurement_type === 'ping')).toBe(true);
  });
});

describe('assignments', () => {
  const client = demoClient(72);

  it('lists assignments with node and filters them', async () => {
    const all = (await client.admin.assignments({ limit: 200 })).data;
    expect(all.length).toBeGreaterThan(0);
    const first = all[0];
    if (!first) throw new Error('no assignment');
    expect(first.active).toBe(true);
    const ofNode = (await client.admin.assignments({ node: first.node.id })).data;
    expect(ofNode.length).toBeGreaterThan(0);
    expect(ofNode.every((row) => row.node.id === first.node.id)).toBe(true);
    const ofPlan = (await client.admin.assignments({ plan: first.plan.id, limit: 200 })).data;
    expect(ofPlan.every((row) => row.plan.id === first.plan.id)).toBe(true);
  });
});

describe('jobs', () => {
  it('has seeded jobs, creates one per node, moves them on and cancels them', async () => {
    let now = TEST_NOW;
    const client = demoClient(73, undefined, () => now);
    const seeded = (await client.admin.jobs.list({ limit: 200 })).data;
    expect(seeded.length).toBeGreaterThan(10);
    expect(new Set(seeded.map((job) => job.status)).size).toBeGreaterThan(3);

    const nodes = (await client.admin.nodes.list({ status: 'online', limit: 2 })).data;
    const target = (
      await client.admin.targets.list({
        status: 'approved',
        protocol: 'ping',
        enabled: true,
        limit: 1,
      })
    ).data[0];
    if (!target || nodes.length < 2) throw new Error('no node or target');

    const tooMany = await problemOf(
      client.admin.jobs.create({
        node_ids: [],
        target_id: target.id,
        measurement_type: 'ping',
        repeat: 9,
      }),
    );
    expect(tooMany.fieldErrors).toHaveProperty('node_ids');
    expect(tooMany.fieldErrors).toHaveProperty('repeat');

    const created = (
      await client.admin.jobs.create({
        node_ids: nodes.map((node) => node.id),
        target_id: target.id,
        measurement_type: 'ping',
      })
    ).data;
    expect(created).toHaveLength(2);
    expect(created.every((job) => job.status === 'queued')).toBe(true);

    const [first, second] = created;
    if (!first || !second) throw new Error('no jobs');
    expect((await client.admin.jobs.cancel(first.id)).data.status).toBe('cancelled');
    expect((await problemOf(client.admin.jobs.cancel(first.id))).problem.status).toBe(409);

    now += 60_000;
    const later = (await client.admin.jobs.list({ node: second.node.id, limit: 200 })).data.find(
      (job) => job.id === second.id,
    );
    expect(later?.status).toBe('completed');
    expect(later?.results_received).toBe(1);
  });

  it('refuses jobs during the emergency stop', async () => {
    const client = demoClient(74);
    const node = (await client.admin.nodes.list({ status: 'online', limit: 1 })).data[0];
    const target = (
      await client.admin.targets.list({
        status: 'approved',
        protocol: 'ping',
        enabled: true,
        limit: 1,
      })
    ).data[0];
    if (!node || !target) throw new Error('no node or target');
    await client.admin.scheduler.emergencyStop({ reason: 'Abuse report' });
    const refused = await problemOf(
      client.admin.jobs.create({
        node_ids: [node.id],
        target_id: target.id,
        measurement_type: 'ping',
      }),
    );
    expect(refused.problem.status).toBe(409);
  });
});

describe('measurements', () => {
  const client = demoClient(76);

  it('keeps results inside the window and refuses more than a day', async () => {
    const to = new Date(TEST_NOW - 6 * 3_600_000).toISOString();
    const from = new Date(TEST_NOW - 8 * 3_600_000).toISOString();
    const rows = (await client.admin.measurements.list({ from, to, limit: 200 })).data;
    expect(rows.length).toBeGreaterThan(0);
    expect(rows.every((row) => row.started_at >= from && row.started_at < to)).toBe(true);
    const wide = await problemOf(
      client.admin.measurements.list({ from: new Date(TEST_NOW - 30 * 3_600_000).toISOString() }),
    );
    expect(wide.fieldErrors).toHaveProperty('from');
  });
});

describe('campaigns', () => {
  const client = demoClient(75);

  it('has seeded campaigns with job counts', async () => {
    const list = (await client.admin.campaigns.list()).data;
    expect(list.length).toBeGreaterThan(2);
    const running = list.find((entry) => entry.status === 'running');
    expect(running?.live.jobs).toBeGreaterThan(0);
    expect(Object.keys(running?.live.by_status ?? {})).toContain('completed');
  });

  it('creates, pauses, continues, cancels and deletes a campaign', async () => {
    const targets = (
      await client.admin.targets.list({
        status: 'approved',
        protocol: 'ping',
        enabled: true,
        limit: 3,
      })
    ).data;
    const invalid = await problemOf(
      client.admin.campaigns.create({
        name: 'x',
        measurement_type: 'ping',
        target_ids: [],
        ends_at: null,
      }),
    );
    expect(invalid.fieldErrors).toHaveProperty('target_ids');
    expect(invalid.fieldErrors).toHaveProperty('ends_at');
    const tooLong = await problemOf(
      client.admin.campaigns.create({
        name: 'Too long',
        measurement_type: 'ping',
        target_ids: targets.map((target) => target.id),
        ends_at: new Date(TEST_NOW + 8 * 86_400_000).toISOString(),
      }),
    );
    expect(tooLong.fieldErrors).toHaveProperty('ends_at');

    const created = (
      await client.admin.campaigns.create({
        name: 'Ping survey',
        measurement_type: 'ping',
        target_ids: targets.map((target) => target.id),
        ends_at: new Date(TEST_NOW + 86_400_000).toISOString(),
      })
    ).data;
    expect(created.status).toBe('running');
    expect(created.targets).toHaveLength(targets.length);

    expect((await problemOf(client.admin.campaigns.remove(created.id))).problem.status).toBe(409);
    expect(
      (await client.admin.campaigns.update(created.id, { status: 'paused' })).data.status,
    ).toBe('paused');
    expect(
      (await client.admin.campaigns.update(created.id, { status: 'scheduled' })).data.status,
    ).toBe('scheduled');
    const wrong = await problemOf(
      client.admin.campaigns.update(created.id, { status: 'completed' }),
    );
    expect(wrong.fieldErrors).toHaveProperty('status');
    expect(
      (await client.admin.campaigns.update(created.id, { status: 'cancelled' })).data.status,
    ).toBe('cancelled');
    expect(
      (await problemOf(client.admin.campaigns.update(created.id, { name: 'Again' }))).problem
        .status,
    ).toBe(409);
    await client.admin.campaigns.remove(created.id);
    expect((await problemOf(client.admin.campaigns.get(created.id))).problem.status).toBe(404);
  });
});
