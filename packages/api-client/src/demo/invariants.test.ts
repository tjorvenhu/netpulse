import type { TimeseriesMetric } from '../client';
import type { AdminNode, NodeStatus, Range } from '../types';
import { demoClient } from './testkit';

const SEED = 31;
const client = demoClient(SEED);

const STATUSES: NodeStatus[] = [
  'pending',
  'online',
  'degraded',
  'offline',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];

async function allNodes(params: Parameters<typeof client.admin.nodes.list>[0] = {}): Promise<AdminNode[]> {
  const out: AdminNode[] = [];
  let cursor: string | null = null;
  do {
    const page = await client.admin.nodes.list({ ...params, limit: 200, cursor });
    out.push(...page.data);
    cursor = page.page?.next_cursor ?? null;
  } while (cursor !== null);
  return out;
}

/** Every key of a JSON value, at any depth. */
function keysOf(value: unknown, into = new Map<string, unknown[]>()): Map<string, unknown[]> {
  if (Array.isArray(value)) value.forEach((entry) => keysOf(entry, into));
  else if (typeof value === 'object' && value !== null) {
    for (const [key, entry] of Object.entries(value)) {
      into.set(key, [...(into.get(key) ?? []), entry]);
      keysOf(entry, into);
    }
  }
  return into;
}

describe('the world', () => {
  it('has about 5,000 nodes in about 90 countries and 600 networks', async () => {
    const nodes = await allNodes();
    expect(nodes).toHaveLength(5000);
    expect(new Set(nodes.map((node) => node.country)).size).toBeGreaterThanOrEqual(85);
    const asns = new Set(nodes.map((node) => node.asn)).size;
    expect(asns).toBeGreaterThanOrEqual(550);
    expect(asns).toBeLessThanOrEqual(650);
    const online = nodes.filter((node) => node.status === 'online').length / nodes.length;
    expect(online).toBeGreaterThan(0.82);
    expect(online).toBeLessThan(0.89);
    expect(new Set(nodes.map((node) => node.agent_version)).size).toBe(4);
    const anchors = nodes.filter((node) => node.role === 'anchor').length;
    expect(anchors).toBeGreaterThanOrEqual(55);
    expect(anchors).toBeLessThanOrEqual(65);
    for (const node of nodes) expect(node.name).toMatch(/^[A-Z]{2}-[A-Z0-9]{2,4}-(DC|RES|MOB|ENT|EDU|UNK)-\d{3}$/);
  });

  it('pages through the nodes without a gap or a repeat', async () => {
    const first = await client.admin.nodes.list({ limit: 200 });
    expect(first.page?.total).toBe(5000);
    expect(first.page?.limit).toBe(200);
    const ids = (await allNodes()).map((node) => node.id);
    expect(ids).toHaveLength(5000);
    expect(new Set(ids).size).toBe(5000);
  });

  it('clamps the limit and defaults to 50', async () => {
    expect((await client.admin.nodes.list()).data).toHaveLength(50);
    const big = await client.admin.nodes.list({ limit: 100_000 });
    expect(big.data).toHaveLength(200);
    expect(big.page?.limit).toBe(200);
  });

  it('filters and sorts the node list', async () => {
    const offline = await allNodes({ status: 'offline' });
    expect(offline.length).toBeGreaterThan(50);
    expect(offline.every((node) => node.status === 'offline')).toBe(true);

    const two = await client.admin.nodes.list({ status: ['offline', 'degraded'], country: 'DE', limit: 200 });
    expect(two.data.length).toBeGreaterThan(0);
    expect(two.data.every((node) => node.country === 'DE' && ['offline', 'degraded'].includes(node.status))).toBe(true);

    const trust = (await client.admin.nodes.list({ sort: '-trust_score', limit: 200 })).data.map((node) => node.trust_score);
    expect(trust).toEqual([...trust].sort((a, b) => b - a));

    const named = (await client.admin.nodes.list({ sort: 'name', limit: 200 })).data.map((node) => node.name);
    expect(named).toEqual([...named].sort());

    const search = await client.admin.nodes.list({ q: named[0] ?? '' });
    expect(search.data[0]?.name).toBe(named[0]);

    const v6 = await client.admin.nodes.list({ ipv6: true, role: 'anchor', limit: 200 });
    expect(v6.data.length).toBeGreaterThan(0);
    expect(v6.data.every((node) => node.has_ipv6 && node.role === 'anchor')).toBe(true);
  });

  it('sorts by live values with unknown values last in both directions', async () => {
    for (const field of ['cpu_percent', 'measurements_per_min', 'error_rate', 'uptime_sec', 'memory_rss_mb', 'traffic_bytes_day'] as const) {
      for (const direction of ['', '-']) {
        const nodes = await allNodes({ sort: `${direction}${field}` });
        const values = nodes.map((node) => node.live[field]);
        const firstNull = values.indexOf(null);
        expect(firstNull, field).toBeGreaterThan(0);
        expect(values.slice(firstNull).every((value) => value === null), field).toBe(true);
        const known = values.slice(0, firstNull) as number[];
        const sorted = [...known].sort((a, b) => (direction === '-' ? b - a : a - b));
        expect(known, `${direction}${field}`).toEqual(sorted);
      }
    }
  });

  it('answers a filtered list of 5,000 nodes fast', async () => {
    await client.admin.nodes.list({ limit: 1 });
    const started = performance.now();
    for (let i = 0; i < 20; i += 1) await client.admin.nodes.list({ q: 'res', status: 'online', sort: '-cpu_percent' });
    expect((performance.now() - started) / 20).toBeLessThan(150);
  });

  it('shows no live values for nodes that do not report', async () => {
    const silent = await allNodes({ status: ['offline', 'revoked', 'retired'] });
    expect(silent.length).toBeGreaterThan(100);
    for (const node of silent) {
      expect(node.live).toEqual({
        uptime_sec: null,
        measurements_per_min: null,
        error_rate: null,
        cpu_percent: null,
        memory_rss_mb: null,
        traffic_bytes_day: null,
        queue_results: null,
        clock_offset_ms: null,
        assignments: 0,
      });
      expect(node.online_since).toBeNull();
    }
  });

  it('uses documentation address ranges only', async () => {
    for (const node of await allNodes()) {
      if (node.ipv4 !== null) expect(node.ipv4).toMatch(/^(192\.0\.2|198\.51\.100|203\.0\.113)\.\d{1,3}$/);
      if (node.ipv6 !== null) expect(node.ipv6.startsWith('2001:db8:')).toBe(true);
      expect(node.has_ipv4).toBe(node.ipv4 !== null);
      expect(node.has_ipv6).toBe(node.ipv6 !== null);
    }
  });

  it('adds up in the admin overview', async () => {
    const overview = (await client.admin.overview()).data;
    const sum = STATUSES.reduce((total, status) => total + overview.nodes[status], 0);
    expect(sum).toBe(overview.nodes.total);
    expect(overview.nodes.total).toBe(5000);
    expect(overview.nodes.platform + overview.nodes.community).toBeLessThanOrEqual(overview.nodes.total);
    // Versions count the nodes that are still part of the fleet.
    expect(overview.agent_versions.reduce((total, entry) => total + entry.nodes, 0)).toBe(
      overview.nodes.total - overview.nodes.revoked - overview.nodes.retired,
    );

    const nodes = await allNodes();
    for (const status of STATUSES) {
      expect(overview.nodes[status], status).toBe(nodes.filter((node) => node.status === status).length);
    }
    expect(overview.nodes.anchors).toBe(nodes.filter((node) => node.role === 'anchor').length);

    const stats = (await client.public.overview()).data.stats;
    expect(stats.nodes_online).toBe(overview.nodes.online);
    expect(overview.incidents.open).toBe(3);
    expect(Object.values(overview.incidents.by_severity).reduce((a, b) => a + (b ?? 0), 0)).toBe(3);

    expect(overview.alerts.length).toBeGreaterThanOrEqual(5);
    expect(overview.alerts.length).toBeLessThanOrEqual(7);
    expect(new Set(overview.alerts.map((alert) => alert.scope))).toEqual(new Set(['platform', 'internet']));
  });

  it('reports nine components, one of them degraded', async () => {
    const health = (await client.admin.health()).data;
    expect(health.components.map((component) => component.id)).toEqual([
      'api',
      'scheduler',
      'ingest',
      'intelligence',
      'routing',
      'discovery',
      'postgres',
      'clickhouse',
      'nats',
    ]);
    const degraded = health.components.filter((component) => component.state !== 'operational');
    expect(degraded).toHaveLength(1);
    expect(degraded[0]?.detail).not.toBe('');
  });

  it('has exactly three open incidents', async () => {
    const incidents = await client.public.incidents.list({ limit: 200 });
    const open = incidents.data.filter((incident) => incident.resolved_at === null);
    expect(open.map((incident) => `${incident.status}/${incident.severity}`).sort()).toEqual([
      'confirmed/major',
      'investigating/moderate',
      'suspected/minor',
    ]);
    expect(incidents.data.length).toBeGreaterThanOrEqual(30);
    expect(incidents.data.every((incident) => incident.status !== 'false_positive')).toBe(true);
    expect((await client.public.overview()).data.observed.active_incidents).toBe(3);
    for (const incident of open) {
      const detail = (await client.public.incidents.get(incident.public_id)).data;
      expect(detail.timeline.length).toBeGreaterThan(0);
      expect(detail.evidence.length).toBeGreaterThan(0);
      expect(detail.analysis.observations.length).toBeGreaterThan(0);
    }
  });

  it('has targets that wait for review and about sixty routing events', async () => {
    const targets = await client.admin.targets.list({ limit: 200 });
    expect(targets.page?.total).toBeGreaterThanOrEqual(130);
    expect(targets.page?.total).toBeLessThanOrEqual(160);
    const pending = await client.admin.targets.pending();
    expect(pending.data).toHaveLength(9);
    expect(pending.data.every((target) => target.status === 'pending_review' && !target.enabled)).toBe(true);
    const routing = await client.public.routing.events({ limit: 200 });
    expect(routing.page?.total).toBe(60);
  });
});

describe('time series', () => {
  const metrics: TimeseriesMetric[] = ['availability', 'latency', 'loss', 'measurements', 'nodes', 'dns_latency'];
  const ranges: Range[] = ['1h', '6h', '24h', '7d', '30d', '90d'];

  it('never holds NaN and never more than 500 points', async () => {
    for (const metric of metrics) {
      for (const range of ranges) {
        const { data } = await client.public.timeseries(metric, { range });
        expect(data.series.length, `${metric} ${range}`).toBeGreaterThan(0);
        for (const series of data.series) {
          expect(series.points.length, `${metric} ${range}`).toBeGreaterThan(1);
          expect(series.points.length, `${metric} ${range}`).toBeLessThanOrEqual(500);
          for (const point of series.points) {
            expect(point.v === null || Number.isFinite(point.v), `${metric} ${range} ${point.t}`).toBe(true);
          }
        }
      }
    }
  });

  it('has gaps in the 7d and the 30d range', async () => {
    for (const range of ['7d', '30d'] as const) {
      const { data } = await client.public.timeseries('availability', { range });
      const values = data.series[0]?.points.map((point) => point.v) ?? [];
      expect(values.some((value) => value === null), range).toBe(true);
      expect(values.some((value) => value !== null), range).toBe(true);
    }
  });

  it('is a function of the bucket: a later clock keeps earlier points', async () => {
    const early = await client.public.timeseries('latency', { range: '24h' });
    const late = await demoClient(SEED, undefined, () => Date.parse(early.meta.generated_at) + 3600_000).public.timeseries('latency', { range: '24h' });
    // The newest bucket of the earlier answer was still filling, so it is left out.
    const settled = new Map((early.data.series[0]?.points ?? []).slice(0, -1).map((point) => [point.t, point.v]));
    const shared = (late.data.series[0]?.points ?? []).filter((point) => settled.has(point.t));
    expect(shared.length).toBeGreaterThan(200);
    for (const point of shared) expect(settled.get(point.t), point.t).toBe(point.v);
  });

  it('marks incidents in the series', async () => {
    const { data } = await client.public.timeseries('availability', { range: '24h' });
    expect(data.annotations.length).toBeGreaterThan(0);
  });
});

describe('measurements', () => {
  it('have no latency when they failed', async () => {
    const failed = await client.admin.measurements.list({ success: false, limit: 200 });
    expect(failed.data.length).toBeGreaterThan(0);
    for (const row of failed.data) {
      expect(row.success).toBe(false);
      expect(row.latency_ms).toBeNull();
      expect(row.error_class).not.toBe('');
    }
    const all = await client.admin.measurements.list({ limit: 200 });
    expect(all.page?.total).toBeGreaterThanOrEqual(300);
    expect(all.data.filter((row) => row.success).every((row) => row.latency_ms !== null && row.error_class === '')).toBe(true);
  });
});

describe('privacy of public shapes', () => {
  it('carries no address, email, owner or user id', async () => {
    const board = await client.public.community.leaderboard();
    const answers = [
      await client.public.overview(),
      await client.public.globe(['nodes', 'anchors', 'incidents', 'links', 'facilities', 'countries', 'bgp']),
      await client.public.probes(),
      await client.public.anchors(),
      await client.public.community.overview(),
      board,
      await client.public.community.contributor(board.data.entries[0]?.handle ?? ''),
      await client.public.community.coverageMap(),
      await client.public.countries.get('DE'),
    ];
    const nodes = await allNodes();
    const secrets = new Set(nodes.flatMap((node) => [node.id, node.name, node.ipv4, node.ipv6]).filter((value) => value !== null));
    for (const answer of answers) {
      const keys = keysOf(answer.data);
      for (const forbidden of ['ipv4', 'email', 'owner', 'user_id', 'latitude', 'longitude', 'node_id']) {
        expect(keys.has(forbidden), forbidden).toBe(false);
      }
      // The contract has a key "ipv6" in ProbeCell (a count) and PublicContributor (a flag). Never an address.
      for (const value of keys.get('ipv6') ?? []) expect(['number', 'boolean']).toContain(typeof value);
      const strings = [...keys.values()].flat().filter((value): value is string => typeof value === 'string');
      for (const text of strings) expect(secrets.has(text), text).toBe(false);
    }
  });

  it('publishes grid cells with at least three nodes and the rest at country level', async () => {
    const cells = (await client.public.probes()).data;
    expect(cells.length).toBeGreaterThan(100);
    const grid = cells.filter((cell) => cell.id.startsWith('g-'));
    expect(grid.length).toBeGreaterThan(100);
    expect(grid.every((cell) => cell.nodes >= 3)).toBe(true);
    // What is left stands at the center of its country, one cell per country.
    const rest = cells.filter((cell) => !cell.id.startsWith('g-'));
    expect(rest.every((cell) => cell.id === `c-${cell.country}`)).toBe(true);
    expect(new Set(rest.map((cell) => cell.id)).size).toBe(rest.length);
    const online = (await client.public.overview()).data.stats.nodes_online;
    expect(cells.reduce((sum, cell) => sum + cell.online, 0)).toBeLessThanOrEqual(online);
  });

  it('hands out a key prefix and a masked token, never a secret', async () => {
    const keys = await client.admin.records('api-keys');
    for (const row of keys.data) {
      expect(Object.keys(row)).toContain('prefix');
      for (const forbidden of ['secret', 'key', 'token', 'hash']) expect(Object.keys(row)).not.toContain(forbidden);
    }
    // The secret of an enrollment token is only part of the answer that creates it.
    const tokens = await client.admin.enrollmentTokens.list();
    expect(tokens.data.length).toBeGreaterThan(0);
    for (const row of tokens.data) expect(Object.keys(row)).not.toContain('token');
  });
});

describe('community', () => {
  it('has 300 contributors, twelve achievements and about forty needs', async () => {
    const contributors = await client.admin.community.contributors.list({ limit: 1 });
    expect(contributors.page?.total).toBe(300);
    expect((await client.public.community.achievements()).data).toHaveLength(12);
    const needs = await client.public.community.needs.list({ limit: 200 });
    expect(needs.page?.total).toBeGreaterThanOrEqual(30);
    expect(needs.page?.total).toBeLessThanOrEqual(50);
    const board = (await client.public.community.leaderboard()).data;
    expect(board.contributors_listed + board.contributors_unlisted).toBe(300);
    const scores = board.entries.map((entry) => entry.score);
    expect(scores).toEqual([...scores].sort((a, b) => b - a));
  });

  it('gives the demo user four nodes', async () => {
    const dashboard = (await client.public.contributor.dashboard()).data;
    expect(dashboard.nodes).toHaveLength(4);
    expect((await client.public.contributor.nodes.list()).data).toHaveLength(4);
  });
});
