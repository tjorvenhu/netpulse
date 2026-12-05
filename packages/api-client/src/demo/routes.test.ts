import {
  createApiClient,
  type AdminDocumentResource,
  type AdminRecordResource,
  type TimeseriesMetric,
} from '../client';
import { ApiError } from '../errors';
import type { ApiRequest, Transport } from '../transport';
import type { Envelope, Range } from '../types';
import { UNKNOWN_ROUTE_DETAIL } from './http';
import { createDemoTransport } from './index';
import { iso } from './rng';
import { demoOptions, recording, TEST_NOW } from './testkit';

const RECORDS = [
  'node-groups',
  'policies',
  'enrollment-tokens',
  'regions',
  'networks',
  'jobs',
  'campaigns',
  'assignments',
  'providers',
  'entities',
  'blocklist',
  'discovery/sources',
  'discovery/runs',
  'anomalies',
  'routing/watchlist',
  'external-status',
  'releases',
  'rollouts',
  'queues',
  'logs',
  'registrations',
  'reports',
  'users',
  'roles',
  'api-keys',
  'audit-logs',
  'notifications/channels',
  'notifications/rules',
] as const satisfies readonly AdminRecordResource[];

const DOCUMENTS = [
  'correlation',
  'pipeline',
  'storage',
  'settings',
  'trust',
  'community/stats',
] as const satisfies readonly AdminDocumentResource[];

// Both lists must name every member of their union. A new resource fails the type check here.
type Complete<All, Listed> = Exclude<All, Listed> extends never ? true : never;
const allRecordsListed: Complete<AdminRecordResource, (typeof RECORDS)[number]> = true;
const allDocumentsListed: Complete<AdminDocumentResource, (typeof DOCUMENTS)[number]> = true;

const METRICS: TimeseriesMetric[] = ['availability', 'latency', 'loss', 'measurements', 'nodes', 'dns_latency'];
const RANGES: Range[] = ['1h', '6h', '24h', '7d', '30d', '90d'];

type Client = ReturnType<typeof createApiClient>;

/** Calls every GET function of the client with arguments that exist in the demo world. */
async function walk(client: Client): Promise<void> {
  const pub = client.public;
  const adm = client.admin;

  await pub.meta();
  await pub.status();
  await pub.overview();
  await pub.globe();
  await pub.globe(['nodes', 'anchors', 'incidents', 'links', 'facilities', 'countries', 'bgp']);
  await pub.replay(iso(TEST_NOW - 2 * 3600_000));
  for (const metric of METRICS) for (const range of RANGES) await pub.timeseries(metric, { range });
  const incidents = await pub.incidents.list();
  await pub.incidents.get(incidents.data[0]?.public_id ?? '');
  await pub.countries.list();
  await pub.countries.get('DE');
  const networks = await pub.networks.list({ q: 'net' });
  await pub.networks.get(networks.data[0]?.asn ?? 0);
  const dns = await pub.dns.list();
  await pub.dns.get(dns.data[0]?.slug ?? '');
  await pub.cloud.list();
  const services = await pub.services.list();
  await pub.targets.get(services.data[0]?.slug ?? '');
  await pub.coverage();
  await pub.probes();
  await pub.anchors();
  await pub.routing.events();
  await pub.routing.stats({ range: '24h' });
  await pub.latencyMatrix();
  await pub.latencyMatrix({ range: '7d', ip_version: 6 });
  const ixps = await pub.ixps.list();
  await pub.ixps.get(ixps.data[0]?.slug ?? '');
  await pub.measurements();
  await pub.measurements({ group_by: ['country', 'type'], metric: ['nodes', 'latency_p95'], sort: '-nodes', limit: 20 });
  await pub.measurements({ group_by: ['time', 'ip_version'], range: '6h', country: 'DE' });
  await pub.routing.events({ range: '24h', kind: ['origin_change'] });
  await pub.me.session();

  await pub.community.overview();
  const board = await pub.community.leaderboard({ board: 'overall', period: 'all' });
  await pub.community.leaderboard({ board: 'reliability', period: '30d', limit: 10 });
  await pub.community.contributor(board.data.entries[0]?.handle ?? '');
  await pub.community.achievements();
  await pub.community.coverageMap();
  const needs = await pub.community.needs.list();
  await pub.community.needs.get(needs.data[0]?.id ?? '');
  await pub.contributor.dashboard();
  const mine = await pub.contributor.nodes.list();
  await pub.contributor.nodes.get(mine.data[0]?.id ?? '');
  await pub.contributor.export();
  await pub.auth.sessions.list();
  await pub.me.export();
  await pub.me.apiKeys.list();
  await pub.me.savedViews.list();
  await pub.me.notifications.channels.list();
  await pub.me.notifications.rules.list();
  await pub.auth.mfaStatus();
  await pub.auth.passkeys.list();
  const orgs = await pub.me.organizations.list();
  const org = orgs.data.find((o) => o.role === 'owner')?.id ?? '';
  await pub.me.organizations.get(org);
  await pub.me.organizations.nodes(org);
  await pub.me.organizations.tokens.list(org);
  await pub.me.organizations.invitations.list();
  await pub.me.deletionOptions();
  await pub.me.erasures();
  const publicOrgs = await pub.organizations.list();
  await pub.organizations.get(publicOrgs.data[0]?.slug ?? '');

  await adm.auth.session();
  await adm.auth.mfaStatus();
  await adm.auth.passkeys.list();
  await adm.operatorTokens.list();
  const adminOrgs = await adm.organizations.list();
  await adm.organizations.get(adminOrgs.data[0]?.id ?? '');
  await adm.overview();
  await adm.health();
  await adm.update.status();
  await adm.search('de');
  const nodes = await adm.nodes.list({ status: 'online', limit: 5 });
  const nodeId = nodes.data[0]?.id ?? '';
  await adm.nodes.get(nodeId);
  await adm.nodes.events(nodeId);
  await adm.nodes.assignments(nodeId);
  await adm.nodes.measurements(nodeId);
  await adm.nodes.metrics(nodeId, { range: '24h' });
  await adm.nodes.exportCsv({ status: 'offline' });
  await adm.coverage();
  await adm.measurements.list({ success: false });
  const plans = await adm.plans.list();
  await adm.plans.get(plans.data[0]?.id ?? '');
  await adm.scheduler.status();
  const targets = await adm.targets.list({ category: 'dns_resolver' });
  await adm.targets.pending();
  await adm.targets.get(targets.data[0]?.id ?? '');
  const adminIncidents = await adm.incidents.list();
  await adm.incidents.get(adminIncidents.data[0]?.id ?? '');
  await adm.routing.events();
  const watch = await adm.routing.watchlist.list();
  await adm.routing.watchlist.get(watch.data[0]?.id ?? '');
  await adm.anomalies();
  await adm.correlation();
  await adm.externalStatus();
  await adm.savedViews.list('admin.nodes');
  const contributors = await adm.community.contributors.list({ limit: 5 });
  await adm.community.contributors.get(contributors.data[0]?.user_id ?? '');
  await adm.community.achievements();
  await adm.community.settings.get();
  await adm.community.needs();
  await adm.community.stats();
  await adm.community.reservedHandles.list();
  await adm.reports.list();
  await adm.trust();
  const releases = await adm.releases.list();
  await adm.releases.get(releases.data[0]?.id ?? '');
  const rollouts = await adm.rollouts.list();
  await adm.rollouts.get(rollouts.data[0]?.id ?? '');
  await adm.logs({ source: 'node' });
  const users = await adm.users.list({ role: ['administrator'] });
  await adm.users.get(users.data[0]?.id ?? '');
  await adm.notifications.deliveries({ status: ['sent'] });
  await adm.dataRights.deletions();
  const erasures = await adm.dataRights.erasures({ kind: 'node' });
  await adm.dataRights.erasure(erasures.data[0]?.id ?? '');
  // Operations and measurement planning (ops-*.ts).
  const groups = await adm.groups.list();
  await adm.groups.get(groups.data[0]?.id ?? '');
  await adm.groups.members(groups.data[0]?.id ?? '');
  const policies = await adm.policies.list();
  await adm.policies.get(policies.data[0]?.id ?? '');
  await adm.enrollmentTokens.list();
  await adm.registrations();
  await adm.regions({ level: 'country' });
  await adm.networks();
  await adm.nodeCommands(nodeId);
  await adm.assignments({ node: nodeId });
  await adm.jobs.list();
  const campaigns = await adm.campaigns.list();
  await adm.campaigns.get(campaigns.data[0]?.id ?? '');
  const providers = await adm.providers.list();
  await adm.providers.get(providers.data[0]?.id ?? '');
  await adm.entities();
  await adm.geo.cities({ country: 'DE', q: 'ber' });
  await adm.blocklist.list();
  await adm.discovery.sources();
  await adm.discovery.runs();
  await adm.discovery.credentials.list();
  await adm.targets.history(targets.data[0]?.id ?? '');
  await adm.targets.nodes(targets.data[0]?.id ?? '');
  // Like the server, the demo has no message bus behind the queues and answers 503.
  for (const resource of RECORDS) if (resource !== 'queues') await adm.records(resource, { limit: 20 });
  for (const resource of DOCUMENTS) await adm.document(resource);
}

/** Finds every GET path of the client by calling each function against a transport that only takes notes. */
function getPatterns(): RegExp[] {
  const paths = new Set<string>();
  const note = (request: ApiRequest): void => {
    if (request.method === 'GET') paths.add(request.path);
  };
  const probe: Transport = {
    request<T>(request: ApiRequest): Promise<Envelope<T>> {
      note(request);
      return Promise.resolve({ data: undefined as T, meta: { generated_at: '' } });
    },
    text(request: ApiRequest): Promise<string> {
      note(request);
      return Promise.resolve('');
    },
  };
  const visit = (value: unknown): void => {
    if (typeof value === 'function') void (value as (...args: unknown[]) => unknown)('~', '~', '~');
    else if (typeof value === 'object' && value !== null) Object.values(value).forEach(visit);
  };
  const { public: pub, admin } = createApiClient(probe);
  visit(pub);
  visit(admin);
  return [...paths].map((path) => {
    const source = path
      .split('/')
      .map((segment) => (segment === '~' ? '.+' : segment.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')))
      .join('/');
    return new RegExp(`^${source}$`);
  });
}

describe('routes', () => {
  it('lists every record and document resource', () => {
    expect(allRecordsListed && allDocumentsListed).toBe(true);
    expect(RECORDS).toHaveLength(28);
    expect(DOCUMENTS).toHaveLength(6);
  });

  it('answers every GET function of the client, each with meta.demo', async () => {
    const { transport, log } = recording(createDemoTransport(demoOptions(21)));
    await walk(createApiClient(transport));

    const walked = [...new Set(log.filter((entry) => entry.method === 'GET').map((entry) => entry.path))];
    const answered = [...walked, '/api/admin/v1/queues'];
    const missing = getPatterns().filter((pattern) => !answered.some((path) => pattern.test(path)));
    expect(missing.map(String)).toEqual([]);
    const queues = await createApiClient(transport).admin.queues().catch((caught: unknown) => caught);
    expect((queues as ApiError).status).toBe(503);
    expect((queues as ApiError).code).toBe('unavailable');

    const envelopes = log.flatMap((entry) => (entry.envelope ? [{ path: entry.path, envelope: entry.envelope }] : []));
    expect(new Set(envelopes.map((entry) => entry.path)).size).toBeGreaterThanOrEqual(25);
    for (const { path, envelope } of envelopes) {
      expect(envelope.meta.demo, path).toBe(true);
      expect(envelope.meta.generated_at, path).toBe(iso(TEST_NOW));
      expect(envelope.data, path).toBeDefined();
    }
  });

  it('adds freshness and coverage to aggregates', async () => {
    const client = createApiClient(createDemoTransport(demoOptions(21)));
    const overview = await client.public.overview();
    expect(overview.meta.freshness?.state).toBe('live');
    expect(overview.meta.freshness?.lag_sec).toBeGreaterThan(0);
    expect(overview.meta.coverage?.level).toBe('enough');
    expect(overview.meta.coverage?.nodes_reporting).toBe(overview.data.stats.nodes_online);
    const nodes = await client.admin.nodes.list({ limit: 1 });
    expect(nodes.meta.freshness?.newest_data_at).not.toBeNull();
  });

  it('tells an unknown route from an unknown record', async () => {
    const transport = createDemoTransport(demoOptions(21));
    const unknownRoute = await transport
      .request({ method: 'GET', path: '/api/v1/does-not-exist' })
      .catch((error: unknown) => error);
    expect(unknownRoute).toBeInstanceOf(ApiError);
    expect((unknownRoute as ApiError).status).toBe(404);
    expect((unknownRoute as ApiError).code).toBe('not_found');
    expect((unknownRoute as ApiError).detail).toContain(UNKNOWN_ROUTE_DETAIL);

    const client = createApiClient(transport);
    for (const call of [
      () => client.public.incidents.get('NP-0000-000000'),
      () => client.public.countries.get('ZZ'),
      () => client.public.networks.get(4_199_999_999),
      () => client.public.community.contributor('nobody-here'),
      () => client.admin.nodes.get('no-such-node'),
      () => client.admin.targets.get('no-such-target'),
      () => client.admin.plans.get('no-such-plan'),
    ]) {
      const error = await call().catch((caught: unknown) => caught);
      expect(error).toBeInstanceOf(ApiError);
      expect((error as ApiError).code).toBe('not_found');
      expect((error as ApiError).detail).not.toContain(UNKNOWN_ROUTE_DETAIL);
    }
  });

  it('rejects bad parameters with a validation problem', async () => {
    const client = createApiClient(createDemoTransport(demoOptions(21)));
    const sort = await client.admin.nodes.list({ sort: 'shoe_size' }).catch((caught: unknown) => caught);
    expect((sort as ApiError).status).toBe(400);
    expect((sort as ApiError).code).toBe('validation');
    expect((sort as ApiError).fieldErrors).toHaveProperty('sort');
    const cursor = await client.admin.nodes.list({ cursor: '%%%' }).catch((caught: unknown) => caught);
    expect((cursor as ApiError).fieldErrors).toHaveProperty('cursor');
  });

  it('waits for the configured latency', async () => {
    vi.useFakeTimers();
    try {
      const transport = createDemoTransport({ ...demoOptions(21), latencyMs: 300 });
      let done = false;
      const pending = transport.request({ method: 'GET', path: '/api/v1/status' }).then(() => {
        done = true;
      });
      await vi.advanceTimersByTimeAsync(299);
      expect(done).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      await pending;
      expect(done).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
