import { ApiError } from '../errors';
import type { AdminNode, NodeStatus } from '../types';
import { demoClient } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

async function firstNode(client: ReturnType<typeof demoClient>, status: NodeStatus): Promise<AdminNode> {
  const page = await client.admin.nodes.list({ status, limit: 1 });
  const node = page.data[0];
  if (!node) throw new Error(`The world has no ${status} node.`);
  return node;
}

describe('node actions', () => {
  const client = demoClient(61);

  it('quarantines a node and shows it everywhere', async () => {
    const before = (await client.admin.overview()).data.nodes;
    const node = await firstNode(client, 'online');

    const missing = await problemOf(client.admin.nodes.action(node.id, { action: 'quarantine', reason: '' }));
    expect(missing.code).toBe('validation');
    expect(missing.fieldErrors).toHaveProperty('reason');

    const changed = (await client.admin.nodes.action(node.id, { action: 'quarantine', reason: 'Results deviate from its neighbors.' })).data.node;
    expect(changed.status).toBe('quarantined');
    expect(changed.trust_level).toBe('quarantined');
    expect(changed.status_reason).toBe('Results deviate from its neighbors.');

    const after = (await client.admin.overview()).data.nodes;
    expect(after.quarantined).toBe(before.quarantined + 1);
    expect(after.online).toBe(before.online - 1);
    expect(after.total).toBe(before.total);
    expect((await client.public.overview()).data.stats.nodes_online).toBe(after.online);

    const events = (await client.admin.nodes.events(node.id)).data;
    expect(events[0]?.kind).toBe('quarantined');
    expect(events[0]?.severity).toBe('critical');
    expect(events[0]?.actor).not.toBeNull();
    expect(events.length).toBeGreaterThan(2);
    const times = events.map((event) => event.at);
    expect(times).toEqual([...times].sort().reverse());

    const released = (await client.admin.nodes.action(node.id, { action: 'release_quarantine' })).data.node;
    expect(released.status).toBe('online');
    expect(released.trust_level).toBe('reduced');
    expect(released.live.measurements_per_min).not.toBeNull();
    expect((await client.admin.overview()).data.nodes.online).toBe(before.online);
  });

  it('renames, tags, pauses and changes the role', async () => {
    const node = await firstNode(client, 'online');
    expect((await client.admin.nodes.action(node.id, { action: 'rename', display_name: 'Rack 4, upper shelf' })).data.node.display_name).toBe('Rack 4, upper shelf');
    expect((await client.admin.nodes.action(node.id, { action: 'set_tags', tags: ['Lab', 'lab', 'fiber'] })).data.node.tags).toEqual(['lab', 'fiber']);
    expect((await client.admin.nodes.list({ tag: 'lab', q: 'Rack 4' })).data.map((entry) => entry.id)).toContain(node.id);
    expect((await client.admin.nodes.action(node.id, { action: 'pause', reason: 'Line maintenance.' })).data.node.paused).toBe(true);
    expect((await client.admin.nodes.action(node.id, { action: 'resume' })).data.node.paused).toBe(false);
    expect((await client.admin.nodes.action(node.id, { action: 'set_role', role: 'anchor' })).data.node.role).toBe('anchor');
    const moved = (
      await client.admin.nodes.action(node.id, { action: 'set_location', country: 'is', city: 'Reykjavik', latitude: 64.1466, longitude: -21.9426 })
    ).data.node;
    expect(moved.country).toBe('IS');
    expect(moved.geo_source).toBe('operator');
    const detail = (await client.admin.nodes.get(node.id)).data;
    expect(detail.location_override).toBe(true);
    expect(detail.groups.map((group) => group.id)).toContain('grp-anchors');

    const badPlace = await problemOf(
      client.admin.nodes.action(node.id, { action: 'set_location', country: 'XX', city: '', latitude: 120, longitude: 0 }),
    );
    expect(Object.keys(badPlace.fieldErrors).sort()).toEqual(['country', 'latitude']);
  });

  it('finds a city and moves a node to it by its GeoNames id', async () => {
    const node = await firstNode(client, 'online');
    const cities = (await client.admin.geo.cities({ country: 'de', q: 'mun' })).data;
    expect(cities[0]?.name).toBe('Munich');
    expect(cities.every((city) => city.country === 'DE')).toBe(true);
    const largest = (await client.admin.geo.cities({ country: 'DE', limit: 2 })).data;
    expect(largest.map((city) => city.name)).toEqual(['Berlin', 'Hamburg']);
    expect((await client.admin.geo.cities({ q: 'zzzz' })).data).toEqual([]);
    expect((await problemOf(client.admin.geo.cities({ limit: 51 }))).fieldErrors).toHaveProperty('limit');

    const munich = cities[0];
    if (!munich) throw new Error('no city');
    const moved = (
      await client.admin.nodes.action(node.id, { action: 'set_location', city_id: munich.id })
    ).data.node;
    expect(moved.country).toBe('DE');
    expect(moved.city).toBe('Munich');
    expect(moved.region_name).toBe('Bavaria');
    expect([moved.latitude, moved.longitude]).toEqual([munich.latitude, munich.longitude]);

    const unknown = await problemOf(client.admin.nodes.action(node.id, { action: 'set_location', city_id: 1 }));
    expect(unknown.fieldErrors).toHaveProperty('city_id');
  });

  it('approves a pending node and takes an offline node out of service', async () => {
    const pending = await firstNode(client, 'pending');
    expect(pending.live.measurements_per_min).toBeNull();
    const approved = (await client.admin.nodes.action(pending.id, { action: 'approve' })).data.node;
    expect(approved.status).toBe('online');
    expect(approved.live.measurements_per_min).toBeGreaterThan(0);
    expect(approved.online_since).not.toBeNull();
    expect((await problemOf(client.admin.nodes.action(pending.id, { action: 'approve' }))).status).toBe(409);

    const maintenance = (await client.admin.nodes.action(approved.id, { action: 'maintenance', enabled: true })).data.node;
    expect(maintenance.status).toBe('maintenance');
    expect(maintenance.live.measurements_per_min).toBeNull();
    expect(maintenance.live.uptime_sec).not.toBeNull();
    expect((await client.admin.nodes.action(approved.id, { action: 'maintenance', enabled: false })).data.node.status).toBe('online');

    const revoked = (await client.admin.nodes.action(approved.id, { action: 'revoke', reason: 'Key was published by mistake.' })).data.node;
    expect(revoked.status).toBe('revoked');
    expect(revoked.live.cpu_percent).toBeNull();
    expect(revoked.live.assignments).toBe(0);
    expect((await problemOf(client.admin.nodes.action(approved.id, { action: 'resume' }))).code).toBe('conflict');
    expect((await client.admin.nodes.action(approved.id, { action: 'rename', display_name: '' })).data.node.display_name).toBe('');
  });

  it('queues a diagnostic and rejects an unknown action', async () => {
    const node = await firstNode(client, 'online');
    const target = (await client.admin.targets.list({ status: 'approved', limit: 1 })).data[0];
    const queued = (await client.admin.nodes.action(node.id, { action: 'diagnostic', measurement_type: 'traceroute', target_id: target?.id ?? '' })).data;
    expect(queued.job_id).not.toBeNull();
    expect((await client.admin.nodes.events(node.id)).data[0]?.kind).toBe('diagnostic_queued');
    expect((await client.admin.jobs.list({ node: node.id })).data.map((job) => job.id)).toContain(queued.job_id);
    const unknown = await problemOf(
      client.admin.nodes.action(node.id, { action: 'reboot' } as unknown as Parameters<typeof client.admin.nodes.action>[1]),
    );
    expect(unknown.fieldErrors).toHaveProperty('action');
    expect((await problemOf(client.admin.nodes.action('nope', { action: 'resume' }))).code).toBe('not_found');
  });

  it('applies a bulk action to all nodes or to none', async () => {
    const online = (await client.admin.nodes.list({ status: 'online', limit: 3 })).data.map((node) => node.id);
    const retired = await firstNode(client, 'retired');
    const refused = await problemOf(client.admin.nodes.bulk({ ids: [...online, retired.id], action: { action: 'maintenance', enabled: true } }));
    expect(refused.code).toBe('conflict');
    for (const id of online) expect((await client.admin.nodes.get(id)).data.status).toBe('online');
    expect((await problemOf(client.admin.nodes.bulk({ ids: [...online, 'missing'], action: { action: 'refresh_plan' } }))).code).toBe('not_found');
    const result = (await client.admin.nodes.bulk({ ids: online, action: { action: 'maintenance', enabled: true } })).data;
    expect(result).toEqual({ action: 'maintenance', applied: online.length, node_ids: online });
    for (const id of online) expect((await client.admin.nodes.get(id)).data.status).toBe('maintenance');
    expect((await problemOf(client.admin.nodes.bulk({ ids: online, action: { action: 'rename', display_name: 'x' } }))).code).toBe('validation');
    expect((await problemOf(client.admin.nodes.bulk({ ids: [], action: { action: 'resume' } }))).code).toBe('validation');
  });

  it('exports the filtered list as CSV', async () => {
    const csv = await client.admin.nodes.exportCsv({ status: 'offline', sort: 'name' });
    const lines = csv.trimEnd().split('\r\n');
    const total = (await client.admin.nodes.list({ status: 'offline', limit: 1 })).page?.total ?? 0;
    expect(lines).toHaveLength(total + 1);
    expect(lines[0]?.split(',').slice(0, 4)).toEqual(['name', 'display_name', 'id', 'status']);
    expect(lines.slice(1).every((line) => line.includes(',offline,'))).toBe(true);
    // Unknown live values stay empty cells. They are not written as 0.
    expect(lines[1]?.endsWith(',,,,,,')).toBe(true);
  });

  it('describes a node in detail', async () => {
    const node = await firstNode(client, 'degraded');
    const detail = (await client.admin.nodes.get(node.id)).data;
    expect(detail.id).toBe(node.id);
    expect(detail.identities.length).toBeGreaterThan(0);
    expect(detail.policy_trace.length).toBeGreaterThan(3);
    expect(detail.trust.score).toBe(node.trust_score);
    expect(detail.name_history.at(-1)?.name).toBe(node.name);
    if (detail.prefix_v4 !== null) expect(detail.prefix_v4).toMatch(/^(192\.0\.2|198\.51\.100|203\.0\.113)\.0\/24$/);

    const assignments = await client.admin.nodes.assignments(node.id, { limit: 200 });
    expect(assignments.page?.total).toBe(node.live.assignments);
    expect(assignments.data.every((entry) => entry.reasons.length === 3)).toBe(true);
    const metrics = (await client.admin.nodes.metrics(node.id, { range: '24h' })).data;
    expect(metrics.series.map((series) => series.key)).toEqual([
      'cpu_percent',
      'memory_rss_mb',
      'queue_results',
      'traffic_bytes_day',
      'clock_offset_ms',
      'heartbeat_gap_ms',
    ]);
    expect(metrics.range).toBe('24h');
    const rows = await client.admin.nodes.measurements(node.id);
    expect(rows.data.every((row) => row.node.id === node.id)).toBe(true);
    expect((await client.admin.measurements.list({ node: node.id })).data.every((row) => row.node.id === node.id)).toBe(true);

    const offline = await firstNode(client, 'offline');
    const silent = (await client.admin.nodes.metrics(offline.id, { range: '1h' })).data;
    expect(silent.series.every((series) => series.points.every((point) => point.v === null))).toBe(true);
    expect((await client.admin.nodes.assignments(offline.id)).data).toEqual([]);
  });
});

describe('plans, scheduler and targets', () => {
  const client = demoClient(62);

  it('lists eight plans and switches their status', async () => {
    const plans = (await client.admin.plans.list()).data;
    expect(plans).toHaveLength(8);
    const paused = plans.find((plan) => plan.status === 'paused');
    const active = plans.find((plan) => plan.status === 'active');
    if (!paused || !active) throw new Error('The world lacks a paused or an active plan.');
    expect(paused.live.assignments).toBe(0);
    const activated = (await client.admin.plans.activate(paused.id)).data;
    expect(activated.status).toBe('active');
    expect(activated.live.assignments).toBeGreaterThan(0);
    expect((await problemOf(client.admin.plans.activate(paused.id))).code).toBe('conflict');
    const stopped = (await client.admin.plans.pause(active.id)).data;
    expect(stopped.status).toBe('paused');
    expect(stopped.live.requests_per_min).toBe(0);
    expect((await client.admin.plans.get(active.id)).data.status).toBe('paused');
  });

  it('simulates a plan', async () => {
    const simulation = (
      await client.admin.plans.simulate({
        measurement_type: 'dns',
        interval_sec: 60,
        nodes_per_target: 50,
        target_selector: { categories: ['dns_resolver'] },
        node_selector: { network_types: ['RES'], min_trust: 'trusted' },
      })
    ).data;
    expect(simulation.targets).toBeGreaterThan(3);
    expect(simulation.assignments).toBe(simulation.targets * 50);
    expect(simulation.requests_per_min).toBe(simulation.assignments);
    expect(simulation.per_target_max_requests_per_min).toBe(50);
    expect(simulation.estimated_bytes_day).toBeGreaterThan(0);
    expect(simulation.sample.length).toBeGreaterThan(0);
    expect(simulation.sample.every((entry) => entry.measurement_type === 'dns' && entry.target.category === 'dns_resolver')).toBe(true);

    const empty = (await client.admin.plans.simulate({ target_selector: { countries: ['AQ'] } })).data;
    expect(empty.targets).toBe(0);
    expect(empty.assignments).toBe(0);
    expect(empty.warnings.length).toBeGreaterThan(0);
    expect((await problemOf(client.admin.plans.simulate({ interval_sec: 1 }))).fieldErrors).toHaveProperty('interval_sec');
  });

  it('runs, stops and resumes the scheduler', async () => {
    const before = (await client.admin.scheduler.status()).data;
    expect(before.enabled).toBe(true);
    expect(before.emergency_stop).toBe(false);
    expect(before.last_runs).toHaveLength(12);
    expect(before.node_load).toHaveLength(20);
    const byBucket = Object.values(before.assignments_by_bucket).reduce((a, b) => a + b, 0);
    expect(byBucket).toBe((await client.admin.overview()).data.scheduler.assignments_active);
    expect(Object.values(before.bucket_shares).reduce((a, b) => a + b, 0)).toBeCloseTo(1);

    await client.admin.scheduler.run();
    expect((await client.admin.scheduler.status()).data.last_runs[0]?.trigger).toBe('manual');

    expect((await problemOf(client.admin.scheduler.emergencyStop({ reason: '' }))).fieldErrors).toHaveProperty('reason');
    expect((await client.admin.scheduler.emergencyStop({ reason: 'Abuse report, cause unknown.' })).data.emergency_stop).toBe(true);
    const stopped = (await client.admin.scheduler.status()).data;
    expect(stopped.emergency_stop).toBe(true);
    expect(Object.values(stopped.assignments_by_bucket).every((value) => value === 0)).toBe(true);
    expect((await problemOf(client.admin.scheduler.run())).code).toBe('conflict');
    const overview = (await client.admin.overview()).data;
    expect(overview.scheduler.assignments_active).toBe(0);
    expect(overview.alerts[0]?.scope).toBe('platform');
    expect(overview.alerts.some((alert) => alert.href === '/scheduler')).toBe(true);

    expect((await client.admin.scheduler.resume()).data.emergency_stop).toBe(false);
    expect((await problemOf(client.admin.scheduler.resume())).code).toBe('conflict');
    expect((await client.admin.overview()).data.scheduler.assignments_active).toBe(byBucket);
  });

  it('reviews and validates targets', async () => {
    const pending = (await client.admin.targets.pending()).data;
    const [first, second] = pending;
    if (!first || !second) throw new Error('The world lacks pending targets.');
    expect((await problemOf(client.admin.targets.review(second.id, { action: 'reject', note: '' }))).fieldErrors).toHaveProperty('note');
    expect((await problemOf(client.admin.targets.review(first.id, { action: 'approve', note: '', approval_basis: 'nonsense' }))).fieldErrors).toHaveProperty('approval_basis');
    const approved = (
      await client.admin.targets.review(first.id, { action: 'approve', note: 'Consent of the operator is on file.', approval_basis: 'explicit_permission' })
    ).data;
    expect(approved.status).toBe('approved');
    expect(approved.approval_basis).toBe('explicit_permission');
    expect(approved.enabled).toBe(true);
    const rejected = (await client.admin.targets.review(second.slug, { action: 'reject', note: 'No contact of the operator.' })).data;
    expect(rejected.status).toBe('rejected');
    expect((await client.admin.targets.pending()).page?.total).toBe(pending.length - 2);
    expect((await problemOf(client.admin.targets.review(first.id, { action: 'reject', note: 'Again.' }))).code).toBe('conflict');
    const validated = (await client.admin.targets.validate(first.id)).data;
    expect(validated.status).toBe('ok');
    const stored = (await client.admin.targets.get(first.id)).data;
    expect(stored.validation_status).toBe('ok');
    expect(stored.last_validated_at).toBe(validated.checked_at);
    // Approved a moment ago: listed for the public, without invented numbers.
    const shown = (await client.public.targets.get(first.slug)).data;
    expect(shown.median_latency_ms).toBeNull();
    expect(shown.success_rate).toBeNull();
  });

  it('shows false positives to operators only', async () => {
    const admin = await client.admin.incidents.list({ limit: 200 });
    const publicList = await client.public.incidents.list({ limit: 200 });
    const hidden = admin.data.filter((incident) => incident.status === 'false_positive');
    expect((admin.page?.total ?? 0) - (publicList.page?.total ?? 0)).toBe(hidden.length);
    const one = hidden[0];
    if (one) {
      expect((await client.admin.incidents.get(one.id)).data.public_id).toBe(one.public_id);
      expect((await problemOf(client.public.incidents.get(one.public_id))).code).toBe('not_found');
    }
  });
});

describe('search and saved views', () => {
  const client = demoClient(63);

  it('finds nodes, targets, incidents, networks and staff accounts in the shape of the server', async () => {
    const node = await firstNode(client, 'online');
    const byName = (await client.admin.search(node.name)).data;
    expect(byName.query).toBe(node.name);
    expect(byName.results[0]).toMatchObject({ kind: 'node', id: node.id, title: node.name, href: `/nodes/${node.id}` });

    const kinds = new Set<string>();
    for (const q of ['de-', 'dns', 'outage', 'telekom', 'AS3320', 'operator']) {
      for (const result of (await client.admin.search(q)).data.results) {
        kinds.add(result.kind);
        expect(result.href.startsWith('/')).toBe(true);
        expect(result.title).not.toBe('');
      }
    }
    expect([...kinds].sort()).toEqual(['asn', 'incident', 'node', 'target', 'user']);
    expect((await client.admin.search('AS3320')).data.results).toContainEqual(
      expect.objectContaining({ kind: 'asn', id: '3320', href: '/nodes?asn=3320' }),
    );
    expect((await client.admin.search('zzzzqqqq')).data.results).toEqual([]);
    expect((await problemOf(client.admin.search('x'))).fieldErrors).toHaveProperty('q');
    expect((await client.admin.search('de-', { limit: 2 })).data.results.filter((hit) => hit.kind === 'node')).toHaveLength(2);
  });

  it('creates, changes and deletes own saved views; shared views of others stay read only', async () => {
    const initial = (await client.admin.savedViews.list('admin.nodes')).data;
    expect(initial).toHaveLength(3);
    expect(initial.filter((view) => !view.own)).toEqual([
      expect.objectContaining({ shared: true, owner_name: 'Keiko Arai' }),
    ]);
    expect((await client.admin.savedViews.list('admin.targets')).data).toEqual([]);
    expect((await problemOf(client.admin.savedViews.list('nodes' as 'admin.nodes'))).fieldErrors).toHaveProperty('scope');

    const created = (
      await client.admin.savedViews.create({
        scope: 'admin.nodes',
        name: 'Mobile nodes in Brazil',
        shared: false,
        query: { filters: { country: ['BR'], network_type: ['MOB'] }, sort: '-uptime_sec', columns: ['name', 'status'] },
      })
    ).data;
    expect(created).toMatchObject({ scope: 'admin.nodes', own: true, owner_name: 'Demo Operator', shared: false });
    expect(created.query.filters).toEqual({ country: ['BR'], network_type: ['MOB'] });
    expect((await client.admin.savedViews.list('admin.nodes')).data).toHaveLength(4);

    const badScope = await problemOf(
      client.admin.savedViews.create({ scope: 'nodes' as 'admin.nodes', name: 'x', shared: false, query: {} }),
    );
    expect(badScope.fieldErrors).toHaveProperty('scope');
    const badQuery = await problemOf(
      client.admin.savedViews.create({ scope: 'admin.nodes', name: 'x', shared: false, query: [] }),
    );
    expect(badQuery.fieldErrors).toHaveProperty('query');
    const noName = await problemOf(client.admin.savedViews.create({ scope: 'admin.nodes', name: ' ', shared: false, query: {} }));
    expect(noName.fieldErrors).toHaveProperty('name');

    const updated = (await client.admin.savedViews.update(created.id, { name: 'Mobile, Brazil', shared: true })).data;
    expect(updated.name).toBe('Mobile, Brazil');
    expect(updated.shared).toBe(true);
    expect(updated.query.sort).toBe('-uptime_sec');

    const foreign = initial.find((view) => !view.own);
    expect((await problemOf(client.admin.savedViews.update(foreign?.id ?? '', { name: 'Mine now' }))).code).toBe('not_found');
    expect((await problemOf(client.admin.savedViews.remove(foreign?.id ?? ''))).code).toBe('not_found');

    await client.admin.savedViews.remove(created.id);
    expect((await client.admin.savedViews.list('admin.nodes')).data).toHaveLength(3);
    expect((await problemOf(client.admin.savedViews.remove(created.id))).code).toBe('not_found');
  });

  it('applies the query of a seeded view to the node list', async () => {
    for (const view of (await client.admin.savedViews.list('admin.nodes')).data) {
      const filters = view.query.filters as Record<string, string[]>;
      const sort = typeof view.query.sort === 'string' ? view.query.sort : undefined;
      const page = await client.admin.nodes.list({ ...filters, sort, limit: 5 });
      expect(page.data.length).toBeGreaterThan(0);
    }
  });
});

describe('records and documents', () => {
  const client = demoClient(64);

  it('searches, sorts and pages a record list', async () => {
    const logs = await client.admin.records('audit-logs', { limit: 20 });
    expect(logs.data).toHaveLength(20);
    expect(logs.page?.total).toBeNull(); // listAudit in manage/keys.go counts nothing
    expect(logs.page?.next_cursor).not.toBeNull();
    const times = logs.data.map((row) => String(row.at));
    expect(times).toEqual([...times].sort().reverse());
    const next = await client.admin.records('audit-logs', { limit: 20, cursor: logs.page?.next_cursor });
    expect(next.data[0]?.id).not.toBe(logs.data[0]?.id);

    const users = await client.admin.records('users', { q: 'operator' });
    expect(users.data.length).toBeGreaterThan(0);
    expect(users.data.every((row) => JSON.stringify(row).toLowerCase().includes('operator'))).toBe(true);
    for (const row of users.data) expect(String(row.email)).toMatch(/@(example\.org|demo\.example)$/);
  });

  it('keeps records in agreement with the world', async () => {
    const groups = (await client.admin.records('node-groups')).data;
    const anchors = groups.find((group) => group.id === 'grp-anchors');
    const listed = await client.admin.nodes.list({ group: 'grp-anchors', limit: 1 });
    expect(anchors?.members).toBe(listed.page?.total);
    expect(listed.page?.total).toBe((await client.admin.overview()).data.nodes.anchors);

    const registrations = (await client.admin.registrations({ limit: 200 })).data.nodes;
    const pending = new Set((await client.admin.nodes.list({ status: 'pending', limit: 200 })).data.map((node) => node.id));
    expect(registrations.every((row) => pending.has(row.id))).toBe(true);

    const overview = (await client.admin.overview()).data;
    const storage = (await client.admin.storage.get()).data;
    expect(overview.storage.clickhouse_bytes).toBe(storage.clickhouse.bytes_on_disk);
    expect(overview.storage.postgres_bytes).toBe(storage.postgres.database_bytes);
    const pipeline = (await client.admin.pipeline()).data;
    expect(overview.pipeline.ingest_lag_sec).toBe(pipeline.ingest_lag_sec);
    const failing = overview.feeds.filter((feed) => feed.health !== 'ok');
    expect(failing).toHaveLength(1);
  });
});

describe('community administration', () => {
  const client = demoClient(65);

  it('reads and changes the settings in memory', async () => {
    const settings = (await client.admin.community.settings.get()).data;
    const changed = (await client.admin.community.settings.update({ leaderboard_enabled: !settings.leaderboard_enabled })).data;
    expect(changed.leaderboard_enabled).toBe(!settings.leaderboard_enabled);
    expect((await client.admin.community.settings.get()).data.leaderboard_enabled).toBe(!settings.leaderboard_enabled);
    await client.admin.community.settings.update({ leaderboard_enabled: settings.leaderboard_enabled });
  });

  it('lists contributors with flags and starts a recompute', async () => {
    const flagged = await client.admin.community.contributors.list({ flag: 'any', limit: 200 });
    expect(flagged.data.length).toBeGreaterThan(0);
    expect(flagged.data.every((contributor) => contributor.flags.length > 0)).toBe(true);
    expect(flagged.data.every((contributor) => contributor.email.endsWith('@example.org') || contributor.email.endsWith('@demo.example'))).toBe(true);
    expect((await client.admin.community.recompute()).data.run_id).not.toBe('');
    expect((await client.admin.community.needs({ limit: 200 })).data.length).toBeGreaterThan(30);
  });
});

describe('server processes', () => {
  const client = demoClient(67);

  it('lists the processes, announces the silent one and retires it', async () => {
    const health = (await client.admin.health()).data;
    expect(health.instances.map((instance) => `${instance.instance} ${instance.state}`)).toEqual([
      'api-7f3c2a:1 reporting',
      'worker-91be0d:1 reporting',
      'ingest-2c81d4:1 silent',
    ]);
    expect(health.instances[0]?.self).toBe(true);
    const silent = health.instances[2];
    expect(silent?.silent_since).not.toBeNull();
    expect(Date.parse(silent?.last_report_at ?? '')).toBeLessThan(Date.parse(silent?.silent_since ?? ''));
    expect(health.state).toBe('degraded');
    const alert = (await client.admin.overview()).data.alerts.find((a) => a.code === 'instance_silent');
    expect(alert?.params.instance).toBe('ingest-2c81d4:1');
    expect(alert?.href).toBe('/health');

    expect((await problemOf(client.admin.retireInstance('api-7f3c2a:1'))).status).toBe(409);
    expect((await problemOf(client.admin.retireInstance('nobody:1'))).status).toBe(404);
    expect((await client.admin.retireInstance('ingest-2c81d4:1')).data.instance).toBe('ingest-2c81d4:1');

    const after = (await client.admin.health()).data;
    expect(after.instances).toHaveLength(2);
    expect((await client.admin.overview()).data.alerts.some((a) => a.code === 'instance_silent')).toBe(false);
  });
});
