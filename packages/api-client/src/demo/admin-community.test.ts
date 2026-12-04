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

describe('admin community: contributors', () => {
  it('filters by the flag codes of the backend and checks sort keys', async () => {
    const client = demoClient(81);
    const flagged = await client.admin.community.contributors.list({ flag: 'any', limit: 200 });
    expect(flagged.data.length).toBeGreaterThan(0);
    const codes = new Set(flagged.data.flatMap((row) => row.flags.map((flag) => flag.code)));
    for (const code of codes) expect(['prefix_cluster', 'enrollment_burst', 'identical_capabilities', 'score_jump']).toContain(code);
    const cluster = await client.admin.community.contributors.list({ flag: 'prefix_cluster', limit: 200 });
    expect(cluster.data.every((row) => row.flags.some((flag) => flag.code === 'prefix_cluster'))).toBe(true);
    // @ts-expect-error the server knows no such flag
    expect((await problemOf(client.admin.community.contributors.list({ flag: 'same_prefix_cluster' }))).fieldErrors).toHaveProperty('flag');
    expect((await problemOf(client.admin.community.contributors.list({ sort: 'email' }))).fieldErrors).toHaveProperty('sort');
    const byNodes = (await client.admin.community.contributors.list({ sort: '-nodes', limit: 50 })).data.map((row) => row.nodes_total);
    expect(byNodes).toEqual([...byNodes].sort((a, b) => b - a));
  });

  it('awards and revokes a distinction and keeps the history', async () => {
    const client = demoClient(82);
    const row = (await client.admin.community.contributors.list({ limit: 1 })).data[0];
    if (!row) throw new Error('no contributor');
    const catalog = (await client.admin.community.achievements()).data;
    const single = catalog.find((entry) => entry.grades === 1 && !row.achievements.some((award) => award.key === entry.key));
    if (!single) throw new Error('no free distinction');

    const badGrade = await problemOf(client.admin.community.contributors.achievement(row.user_id, { action: 'award', key: single.key, grade: 2, note: '' }));
    expect(badGrade.fieldErrors).toHaveProperty('grade');

    const awarded = (await client.admin.community.contributors.achievement(row.user_id, { action: 'award', key: single.key, grade: 0, note: 'Hosts the event node.' })).data;
    const added = awarded.find((award) => award.key === single.key);
    expect(added?.origin).toBe('manual');
    expect(added?.note).toBe('Hosts the event node.');
    expect(added?.revoked_at).toBeNull();
    const again = await problemOf(client.admin.community.contributors.achievement(row.user_id, { action: 'award', key: single.key, grade: 0, note: '' }));
    expect(again.status).toBe(409);

    const noReason = await problemOf(client.admin.community.contributors.achievement(row.user_id, { action: 'revoke', key: single.key, grade: 0, reason: '' }));
    expect(noReason.fieldErrors).toHaveProperty('reason');
    const revoked = (await client.admin.community.contributors.achievement(row.user_id, { action: 'revoke', key: single.key, grade: 0, reason: 'Given by mistake.' })).data;
    expect(revoked.find((award) => award.key === single.key)?.revoked_reason).toBe('Given by mistake.');

    const detail = (await client.admin.community.contributors.get(row.user_id)).data;
    expect(detail.achievements.some((award) => award.key === single.key)).toBe(false);
    expect(detail.all_awards?.some((award) => award.key === single.key && award.revoked_at !== null)).toBe(true);
    const missing = await problemOf(client.admin.community.contributors.achievement(row.user_id, { action: 'revoke', key: single.key, grade: 0, reason: 'Twice.' }));
    expect(missing.status).toBe(404);
  });

  it('moderates with a reason and returns the detail', async () => {
    const client = demoClient(83);
    const row = (await client.admin.community.contributors.list({ limit: 1, sort: 'member_number' })).data[0];
    if (!row) throw new Error('no contributor');
    const noReason = await problemOf(client.admin.community.contributors.moderate(row.user_id, { action: 'hide', reason: '' }));
    expect(noReason.fieldErrors).toHaveProperty('reason');

    const hidden = (await client.admin.community.contributors.moderate(row.user_id, { action: 'hide', reason: 'Offensive display name.' })).data;
    expect(hidden.hidden_by_admin).toBe(true);
    expect(hidden.moderation_reason).toBe('Offensive display name.');
    expect(hidden.nodes?.length).toBe(hidden.nodes_total);

    const reset = (await client.admin.community.contributors.moderate(row.user_id, { action: 'reset_handle', reason: 'Impersonates a company.' })).data;
    expect(reset.handle).toMatch(/^contributor-[0-9a-f]{12}$/);
    const excluded = (await client.admin.community.contributors.moderate(row.user_id, { action: 'exclude_from_leaderboard', reason: 'Score under review.' })).data;
    expect(excluded.leaderboard_excluded).toBe(true);
    expect(excluded.rank_overall).toBeNull();
    const shown = (await client.admin.community.contributors.moderate(row.user_id, { action: 'unhide', reason: '' })).data;
    expect(shown.hidden_by_admin).toBe(false);
  });
});

describe('admin community: settings, needs, recompute, stats', () => {
  const client = demoClient(84);

  it('validates settings like the backend and keeps the interval', async () => {
    const settings = (await client.admin.community.settings.get()).data;
    expect(settings.recompute_interval_sec).toBe(900);
    const bad = await problemOf(client.admin.community.settings.update({ min_node_age_days: 400, recompute_interval_sec: 10 }));
    expect(bad.fieldErrors).toHaveProperty('min_node_age_days');
    expect(bad.fieldErrors).toHaveProperty('recompute_interval_sec');
    expect((await problemOf(client.admin.community.settings.update({}))).code).toBe('validation');
    const changed = (await client.admin.community.settings.update({ recompute_interval_sec: 1800, founding_max_number: null })).data;
    expect(changed.recompute_interval_sec).toBe(1800);
    expect(changed.founding_max_number).toBeNull();
    expect((await client.admin.community.stats()).data.recompute.interval_sec).toBe(1800);
  });

  it('lists needs with their state, open ones first', async () => {
    const all = (await client.admin.community.needs({ limit: 200 })).data;
    const firstClosed = all.findIndex((need) => need.status === 'closed');
    expect(firstClosed).toBeGreaterThan(0);
    expect(all.slice(firstClosed).every((need) => need.status === 'closed' && need.closed_at !== null)).toBe(true);
    const open = (await client.admin.community.needs({ status: 'open', limit: 200 })).data;
    expect(open.every((need) => need.status === 'open' && need.closed_at === null)).toBe(true);
    expect(open.length).toBe(firstClosed);
  });

  it('answers stats in the shape of the backend and starts a run', async () => {
    const stats = (await client.admin.community.stats()).data;
    expect(stats.growth_per_week).toHaveLength(26);
    expect(new Date(`${stats.growth_per_week[0]?.week ?? ''}T00:00:00Z`).getUTCDay()).toBe(1);
    expect(stats.score_distribution).toHaveLength(10);
    expect(stats.totals.contributors).toBe(300);
    const started = (await client.admin.community.recompute()).data;
    expect(started.run_id).not.toBe('');
    expect(started.status.last_run_id).toBe(started.run_id);
    expect((await client.admin.community.stats()).data.recompute.runs_completed).toBe(stats.recompute.runs_completed + 1);
  });
});

describe('admin community: reserved handles', () => {
  it('lists the seed, adds and releases own entries', async () => {
    const client = demoClient(85);
    const root = (await client.admin.community.reservedHandles.list({ q: 'root' })).data;
    expect(root).toEqual([{ handle: 'root', reason: 'role', system: true }]);
    expect((await client.admin.community.reservedHandles.list({ limit: 200 })).page?.total).toBe(18);

    const bad = await problemOf(client.admin.community.reservedHandles.create({ handle: 'two--hyphens', reason: 'route' }));
    expect(bad.fieldErrors).toHaveProperty('handle');
    expect(bad.fieldErrors).toHaveProperty('reason');
    const created = (await client.admin.community.reservedHandles.create({ handle: 'Partner-Lab', reason: 'Kept for the partner lab.' })).data;
    expect(created).toEqual({ handle: 'partner-lab', reason: 'Kept for the partner lab.', system: false });
    expect((await problemOf(client.admin.community.reservedHandles.create({ handle: 'partner-lab', reason: 'Again.' }))).status).toBe(409);
    const someone = (await client.admin.community.contributors.list({ limit: 1 })).data[0];
    if (someone?.handle) {
      expect((await problemOf(client.admin.community.reservedHandles.create({ handle: someone.handle, reason: 'In use.' }))).status).toBe(409);
    }
    expect((await client.admin.community.reservedHandles.list({ q: 'partner lab' })).data).toHaveLength(1);

    expect((await problemOf(client.admin.community.reservedHandles.remove('root'))).status).toBe(409);
    await client.admin.community.reservedHandles.remove('partner-lab');
    expect((await problemOf(client.admin.community.reservedHandles.remove('partner-lab'))).status).toBe(404);
  });
});

describe('admin community: reports and trust', () => {
  it('filters reports and needs a resolution to close one', async () => {
    const client = demoClient(86);
    const open = (await client.admin.reports.list({ status: 'open' })).data;
    expect(open.length).toBeGreaterThan(0);
    expect(open.every((report) => report.status === 'open')).toBe(true);
    expect((await problemOf(client.admin.reports.list({ kind: 'spam' }))).fieldErrors).toHaveProperty('kind');
    const report = open[0];
    if (!report) throw new Error('no open report');

    const closed = await problemOf(client.admin.reports.update(report.id, { status: 'resolved' }));
    expect(closed.fieldErrors).toHaveProperty('resolution');
    const done = (await client.admin.reports.update(report.id, { status: 'resolved', resolution: 'Rate lowered for this host.' })).data;
    expect(done.status).toBe('resolved');
    expect(done.handler_name).toBe('Demo Operator');
    expect((await client.admin.reports.list({ q: 'rate lowered' })).data).toHaveLength(0);
    expect((await client.admin.reports.list({ status: 'resolved' })).data.some((entry) => entry.id === report.id)).toBe(true);
    expect((await problemOf(client.admin.reports.update('nope', { status: 'open' }))).status).toBe(404);
  });

  it('answers the trust overview in the shape of the backend', async () => {
    const client = demoClient(87);
    const trust = (await client.admin.trust()).data;
    expect(trust.levels.map((entry) => entry.level)).toEqual(['pending', 'trusted', 'reduced', 'quarantined', 'revoked']);
    expect(trust.score_histogram).toHaveLength(10);
    expect(trust.thresholds.concentration_min_share).toBe(0.1);
    expect(trust.shared_prefixes.every((cluster) => cluster.nodes >= trust.thresholds.shared_prefix_min_nodes)).toBe(true);
    for (const entry of [...trust.asn_concentration, ...trust.owner_concentration]) {
      expect(entry.nodes).toBeGreaterThanOrEqual(trust.thresholds.concentration_min_nodes);
      expect(entry.share).toBeGreaterThanOrEqual(trust.thresholds.concentration_min_share);
    }
    expect(trust.sybil_groups.length).toBeGreaterThan(0);
    for (const group of trust.sybil_groups) {
      const ids = new Set(group.members.map((member) => member.id));
      expect(group.id).toBe(group.members[0]?.id);
      expect(['soft', 'hard']).toContain(group.flag);
      expect(group.indicators).toEqual(group.evidence.map((item) => item.indicator));
      for (const item of group.evidence) {
        expect(item.members.every((id) => ids.has(id))).toBe(true);
        for (const pair of item.pairs) expect(ids.has(pair.a) && ids.has(pair.b)).toBe(true);
      }
    }
  });
});
