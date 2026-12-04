import { ApiError } from '../errors';
import type { IncidentCreate } from '../types-admin-ops';
import { demoClient } from './testkit';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

const MANUAL: IncidentCreate = {
  title: 'Packet loss towards a transit provider',
  summary: 'Several nodes in Frankfurt see loss on the path to one transit provider.',
  message: '',
  category: 'packet_loss',
  severity: 'minor',
  impact: 'degraded',
  status: 'investigating',
  confidence: 0.4,
  started_at: null,
  public: false,
  affected_countries: ['de'],
  affected_asns: [3320],
  affected_providers: [],
  affected_targets: [],
};

describe('admin incidents', () => {
  it('creates a manual incident that stays internal', async () => {
    const client = demoClient(71);
    const publicBefore = (await client.public.incidents.list({ limit: 1 })).page?.total;

    const invalid = await problemOf(client.admin.incidents.create({ ...MANUAL, title: 'x', severity: 'huge', affected_asns: [0] }));
    expect(invalid.code).toBe('validation');
    expect(invalid.fieldErrors).toHaveProperty('title');
    expect(invalid.fieldErrors).toHaveProperty('severity');
    expect(invalid.fieldErrors).toHaveProperty('affected_asns');

    const created = (await client.admin.incidents.create(MANUAL)).data;
    expect(created.origin).toBe('manual');
    expect(created.visibility).toBe('internal');
    expect(created.status).toBe('investigating');
    expect(created.affected_countries).toEqual(['DE']);
    expect(created.public_id).toMatch(/^NP-\d{4}-\d{6}$/);

    const detail = (await client.admin.incidents.get(created.public_id)).data;
    expect(detail.summary).toBe(MANUAL.summary);
    expect(detail.charts_available).toBe(false);
    expect(detail.timeline).toHaveLength(1);
    expect(detail.timeline[0]?.kind).toBe('detected');
    expect(detail.timeline[0]?.message).toBe('Incident created manually.');

    const internal = (await client.admin.incidents.list({ public: false, origin: 'manual' })).data;
    expect(internal.map((entry) => entry.id)).toContain(created.id);
    expect((await client.public.incidents.list({ limit: 1 })).page?.total).toBe(publicBefore);
  });

  it('changes status, severity and texts with timeline entries', async () => {
    const client = demoClient(72);
    const open = (await client.admin.incidents.list({ status: 'investigating' })).data[0];
    if (!open) throw new Error('The world has no investigating incident.');

    const wrong = await problemOf(client.admin.incidents.update(open.id, { status: 'gone' }));
    expect(wrong.fieldErrors).toHaveProperty('status');

    const changed = (
      await client.admin.incidents.update(open.id, {
        status: 'monitoring',
        severity: 'critical',
        message: 'Traffic is coming back.',
        analysis: { observations: ['Loss fell below one percent.'], hypotheses: [], confirmed_cause: 'A fiber cut.', explanation: [] },
      })
    ).data;
    expect(changed.status).toBe('monitoring');
    expect(changed.severity).toBe('critical');
    expect(changed.recovering_since).not.toBeNull();

    const detail = (await client.admin.incidents.get(open.id)).data;
    expect(detail.analysis.confirmed_cause).toBe('A fiber cut.');
    expect(detail.analysis.observations).toEqual(['Loss fell below one percent.']);
    const kinds = detail.timeline.slice(0, 2).map((event) => event.kind);
    expect(kinds).toContain('recovery_started');
    expect(kinds).toContain('severity_change');
    expect(detail.timeline.find((event) => event.kind === 'recovery_started')?.message).toBe('Traffic is coming back.');

    const resolved = (await client.admin.incidents.update(open.id, { status: 'resolved' })).data;
    expect(resolved.resolved_at).not.toBeNull();
    const reopened = (await client.admin.incidents.update(open.id, { status: 'investigating' })).data;
    expect(reopened.resolved_at).toBeNull();
    expect((await client.admin.incidents.get(open.id)).data.timeline[0]?.kind).toBe('reopened');
  });

  it('adds notes and status changes as events', async () => {
    const client = demoClient(73);
    const open = (await client.admin.incidents.list({ status: 'investigating' })).data[0];
    if (!open) throw new Error('The world has no investigating incident.');

    const empty = await problemOf(client.admin.incidents.addEvent(open.id, { kind: 'note', message: '' }));
    expect(empty.fieldErrors).toHaveProperty('message');

    const note = (await client.admin.incidents.addEvent(open.id, { kind: 'note', message: 'Called the provider.' })).data;
    expect(note.kind).toBe('note');
    expect(note.public).toBe(false);
    expect(note.actor_email).not.toBeNull();

    const same = await problemOf(client.admin.incidents.addEvent(open.id, { kind: 'status_change', status: 'investigating', message: '' }));
    expect(same.status).toBe(409);

    const confirmed = (await client.admin.incidents.addEvent(open.id, { kind: 'status_change', status: 'confirmed', message: 'Provider confirmed.' })).data;
    expect(confirmed.kind).toBe('status_change');
    expect(confirmed.to_value).toBe('confirmed');
    expect((await client.admin.incidents.get(open.id)).data.confirmed_at).not.toBeNull();
  });

  it('lists anomalies linked to incidents and a correlation summary', async () => {
    const client = demoClient(74);
    const attached = (await client.admin.anomalies({ attached: true })).data;
    expect(attached.length).toBeGreaterThan(0);
    expect(attached.every((anomaly) => anomaly.incident_id !== null)).toBe(true);
    const open = (await client.admin.anomalies({ status: 'open' })).data;
    expect(open.every((anomaly) => anomaly.status === 'open')).toBe(true);

    const correlation = (await client.admin.correlation()).data;
    expect(correlation.open_anomalies_total).toBe(open.length);
    expect(Object.keys(correlation.incidents_by_status)).toHaveLength(6);
    expect(correlation.notes.length).toBeGreaterThan(0);
  });

  it('filters external status events', async () => {
    const client = demoClient(75);
    const unresolved = (await client.admin.externalStatus({ resolved: false })).data;
    expect(unresolved.length).toBeGreaterThan(0);
    expect(unresolved.every((entry) => entry.resolved_at === null)).toBe(true);
    const resolved = (await client.admin.externalStatus({ resolved: true })).data;
    expect(resolved.every((entry) => entry.resolved_at !== null)).toBe(true);
  });
});

describe('routing', () => {
  it('filters routing events and rejects an unknown range', async () => {
    const client = demoClient(76);
    const day = (await client.admin.routing.events({ range: '24h' })).data;
    const week = (await client.admin.routing.events({ range: '7d', limit: 200 })).page?.total ?? 0;
    expect(week).toBeGreaterThan(day.length);
    const invalid = (await client.admin.routing.events({ rpki: 'invalid', range: '7d' })).data;
    expect(invalid.every((event) => event.rpki === 'invalid')).toBe(true);
    const range = await problemOf(client.admin.routing.events({ range: '2y' }));
    expect(range.fieldErrors).toHaveProperty('range');
  });

  it('keeps the watchlist like the backend', async () => {
    const client = demoClient(77);
    const before = (await client.admin.routing.watchlist.list()).data.length;

    const cases: [string, number[], string][] = [
      ['10.0.0.0/8', [3320], 'prefix'],
      ['192.0.2.1/24', [3320], 'prefix'],
      ['8.0.0.0/4', [3320], 'prefix'],
      ['193.0.0.0/21', [64512], 'expected_origins'],
      ['193.0.0.0/21', [23456], 'expected_origins'],
    ];
    for (const [prefix, origins, field] of cases) {
      const problem = await problemOf(client.admin.routing.watchlist.create({ prefix, expected_origins: origins, label: '' }));
      expect(problem.fieldErrors, prefix).toHaveProperty(field);
    }

    const created = (await client.admin.routing.watchlist.create({ prefix: '193.0.0.0/21', expected_origins: [3333, 3320, 3333], label: 'RIPE NCC' })).data;
    expect(created.expected_origins).toEqual([3320, 3333]);
    expect(created.origin).toBe('manual');

    const duplicate = await problemOf(client.admin.routing.watchlist.create({ prefix: '193.0.0.0/21', expected_origins: [], label: '' }));
    expect(duplicate.status).toBe(409);

    const edited = (await client.admin.routing.watchlist.update(created.id, { label: 'Changed' })).data;
    expect(edited.label).toBe('Changed');
    expect(edited.prefix).toBe('193.0.0.0/21');

    expect((await client.admin.routing.watchlist.list()).data).toHaveLength(before + 1);
    await client.admin.routing.watchlist.remove(created.id);
    expect((await client.admin.routing.watchlist.list()).data).toHaveLength(before);
    const gone = await problemOf(client.admin.routing.watchlist.get(created.id));
    expect(gone.status).toBe(404);
  });
});
