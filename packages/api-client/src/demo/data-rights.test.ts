import { ApiError } from '../errors';
import { DEMO_LOGIN_PASSWORD, DEMO_WEB_COOKIE } from './contract';
import { createJar, demoClient, signedInJar, TEST_NOW } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

/** A clock the test moves. */
function clock(start = TEST_NOW) {
  let now = start;
  return { now: () => now, add: (ms: number) => (now += ms) };
}

const LINK_TOKEN = 'demo-cancel-token-0123456789';

describe('demo account deletion', () => {
  it('schedules, cancels by link and deletes at once', async () => {
    const jar = createJar({ [DEMO_WEB_COOKIE]: 'ok' });
    const client = demoClient(501, jar);
    const options = (await client.public.me.deletionOptions()).data;
    expect(options).toMatchObject({ allowed: true, grace_days: 14, has_password: true });
    expect(options.owned_nodes).toBeGreaterThanOrEqual(options.active_nodes);

    expect((await problemOf(client.public.me.deleteAccount({}))).code).toBe('validation');
    expect((await problemOf(client.public.me.deleteAccount('short'))).code).toBe('validation');
    expect((await problemOf(client.public.me.cancelDeletion(LINK_TOKEN))).code).toBe('validation');

    const scheduled = (await client.public.me.deleteAccount({ password: DEMO_LOGIN_PASSWORD, erase_measurements: true })).data;
    expect(scheduled.status).toBe('scheduled');
    expect(scheduled.scheduled_at).toBe(new Date(TEST_NOW + 14 * 86_400_000).toISOString());
    expect(scheduled.nodes_paused).toBe(options.active_nodes);
    expect(jar.values.has(DEMO_WEB_COOKIE)).toBe(false);
    expect((await problemOf(client.public.me.deletionOptions())).code).toBe('unauthenticated');

    // The cancel link needs no session and works once.
    expect((await problemOf(client.public.me.cancelDeletion('short'))).code).toBe('validation');
    expect((await client.public.me.cancelDeletion(LINK_TOKEN)).data.status).toBe('cancelled');
    expect((await problemOf(client.public.me.cancelDeletion(LINK_TOKEN))).code).toBe('validation');

    jar.values.set(DEMO_WEB_COOKIE, 'ok');
    const deleted = (await client.public.me.deleteAccount({ password: DEMO_LOGIN_PASSWORD, immediately: true, erase_measurements: true })).data;
    expect(deleted).toMatchObject({ status: 'deleted', scheduled_at: null, measurement_erasures: options.owned_nodes });
  });

  it('confirms with a mailed code, and passkeys need a real server', async () => {
    const jar = createJar({ [DEMO_WEB_COOKIE]: 'ok' });
    const client = demoClient(502, jar);
    expect((await problemOf(client.public.me.deleteAccount({ code: 'abcde-fghij' }))).code).toBe('validation');
    expect((await client.public.me.deletionCode()).data.status).toBe('code_sent');
    expect((await problemOf(client.public.me.deleteAccount({ code: 'not a code' }))).code).toBe('validation');
    expect((await problemOf(client.public.me.deleteAccount({ challenge_id: 'x', credential: {} }))).status).toBe(503);
    expect((await client.public.me.deleteAccount({ code: 'ABCDEFGHIJ' })).data.status).toBe('scheduled');
  });
});

describe('demo measurement erasures', () => {
  it('erases an own node once at a time and walks through the states', async () => {
    const time = clock();
    const client = demoClient(503, signedInJar(), time.now);
    const mine = (await client.public.contributor.nodes.list()).data;
    const nodeId = mine[0]?.id ?? '';
    expect((await client.public.me.erasures()).data).toEqual([]);

    const first = (await client.public.me.eraseNodeMeasurements(nodeId)).data;
    expect(first).toMatchObject({ kind: 'node', node_id: nodeId, origin: 'owner', status: 'pending', requested_by: null, last_error: '' });
    expect(first.tables).toContain('agg_perspective_1m');
    expect(first.tables).not.toContain('agg_1m');
    expect((await client.public.me.eraseNodeMeasurements(nodeId)).data.id).toBe(first.id);

    time.add(35_000);
    const running = (await client.public.me.erasures()).data[0];
    expect(running?.status).toBe('running');
    expect(running?.tables_done.length).toBeGreaterThan(0);
    time.add(120_000);
    const done = (await client.public.me.erasures()).data[0];
    expect(done?.status).toBe('done');
    expect(done?.tables_done).toEqual(done?.tables);
    expect(done?.rows_deleted).toBeGreaterThan(0);
    // A finished request does not block a new one.
    expect((await client.public.me.eraseNodeMeasurements(nodeId)).data.id).not.toBe(first.id);

    // Nodes of other owners answer like unknown nodes.
    const others = (await client.admin.nodes.list({ limit: 200 })).data.filter((node) => !mine.some((own) => own.id === node.id));
    expect((await problemOf(client.public.me.eraseNodeMeasurements(others[0]?.id ?? ''))).status).toBe(404);
  });

  it('retires a node with its measurements', async () => {
    const client = demoClient(504);
    const nodeId = (await client.public.contributor.nodes.list()).data[0]?.id ?? '';
    await client.public.contributor.nodes.retire(nodeId, { erase_measurements: true });
    const erasure = (await client.public.me.erasures()).data.find((entry) => entry.node_id === nodeId);
    expect(erasure?.cutoff).toBeNull();
  });

  it('lists, filters and queues erasures in the operations center', async () => {
    const client = demoClient(505);
    const seeded = (await client.admin.dataRights.erasures()).data;
    expect(seeded.map((entry) => entry.status).sort()).toEqual(['done', 'failed']);
    expect((await client.admin.dataRights.erasures({ status: 'failed' })).data).toHaveLength(1);
    expect((await problemOf(client.admin.dataRights.erasures({ status: 'lost' }))).code).toBe('validation');
    expect((await problemOf(client.admin.dataRights.erasure('nope'))).status).toBe(404);

    const node = (await client.admin.nodes.list({ status: 'online', limit: 1 })).data[0];
    const queued = (await client.admin.dataRights.eraseNode(node?.id ?? '')).data;
    expect(queued).toMatchObject({ origin: 'admin', status: 'pending' });
    expect(queued.requested_by).not.toBeNull();
    expect((await client.admin.dataRights.erasures({ node: node?.id ?? '' })).data[0]?.id).toBe(queued.id);

    const entries = (await client.admin.blocklist.list()).data;
    const cidr = entries.find((entry) => entry.kind === 'cidr');
    const network = (await client.admin.dataRights.eraseBlocklisted(cidr?.id ?? '')).data;
    expect(network).toMatchObject({ kind: 'network', scope_kind: 'cidr', scope_value: cidr?.value, blocklist_id: cidr?.id });
    expect(network.tables).toContain('measurements');
    expect(network.origin).toBe(cidr?.origin === 'opt_out' ? 'opt_out' : 'admin');
    expect((await client.admin.dataRights.eraseBlocklisted(cidr?.id ?? '')).data.id).toBe(network.id);
    expect((await problemOf(client.admin.dataRights.eraseBlocklisted('00000000-0000-7000-8000-000000000000'))).status).toBe(404);
  });

  it('cancels and executes scheduled deletions', async () => {
    const client = demoClient(506);
    const pending = (await client.admin.dataRights.deletions()).data;
    expect(pending).toHaveLength(2);
    expect(pending[0]?.scheduled_at.localeCompare(pending[1]?.scheduled_at ?? '')).toBeLessThan(0);
    const users = (await client.admin.users.list({ limit: 200 })).data;
    expect(users.filter((user) => user.deletion_scheduled_at !== null)).toHaveLength(2);

    const [first, second] = pending;
    await client.admin.dataRights.cancelDeletion(first?.user_id ?? '');
    expect((await problemOf(client.admin.dataRights.cancelDeletion(first?.user_id ?? ''))).status).toBe(404);
    const executed = (await client.admin.dataRights.executeDeletion(second?.user_id ?? '')).data;
    expect(executed.nodes_retired + executed.nodes_detached).toBe(second?.owned_nodes);
    expect((await client.admin.dataRights.deletions()).data).toEqual([]);
    expect((await problemOf(client.admin.users.get(second?.user_id ?? ''))).status).toBe(404);
  });
});
