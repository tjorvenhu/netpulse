/** Handlers of the public API (/api/v1) apart from the community, which has its own file. */

import { readServerConfig } from '../config';
import type {
  CountryDetail,
  CountryState,
  CountrySummary,
  CoverageReport,
  Freshness,
  GlobeBgpEvent,
  GlobeData,
  GlobeIncident,
  GlobeLink,
  GlobePoint,
  IncidentDetail,
  IncidentSummary,
  Meta,
  NetworkDetail,
  NetworkSummary,
  NetworkType,
  Overview,
  ProbeCell,
  RoutingEventSummary,
  SiteMeta,
  TargetCategory,
  TargetDetail,
  TargetStats,
  TimeseriesResponse,
} from '../types';
import type { CloudProviderStats, PlatformStatus } from '../types-additions';
import type { LatencyMatrix, MatrixCell, RegistryEntity, Replay } from '../types-public';
import { coverageLevel, derive, probeCells } from './aggregates';
import { AGENT_VERSIONS } from './catalog';
import { CONTINENT_NAMES, CONTINENTS, countryByCode, countryName, distanceKm } from './geo';
import { invalid, notFound, param, type Ctx, type Reply } from './http';
import { findIncident, incidentDetail, isOpen, routingEvents, SEVERITY_RANK, withdrawalOf } from './incidents';
import { listReply, oneOf, type ListSpec } from './lists';
import type { DemoIncident, DemoTarget, World } from './model';
import { countryAsnKey, privacyMeta, regionKey } from './privacy';
import { DAY, iso, noise, rngFor, round } from './rng';
import {
  buildTimeseries,
  currentAvailability,
  parseRange,
  readFilters,
  RANGES,
  routingStats as buildRoutingStats,
  TIMESERIES_METRICS,
  type Metric,
} from './timeseries';

// ---------------------------------------------------------------------------
// Meta
// ---------------------------------------------------------------------------

export function freshness(ctx: Ctx): Freshness {
  const lag = 4 + Math.floor(noise(ctx.world.seed, 'ingest-lag', Math.floor(ctx.now / 5000)) * 8);
  return { newest_data_at: iso(ctx.now - lag * 1000), lag_sec: lag, state: 'live' };
}

/** Meta of an aggregate: how fresh it is and how much of the world it stands for. */
export function aggregateMeta(ctx: Ctx, coverage = derive(ctx.world).coverage): Partial<Meta> {
  return { freshness: freshness(ctx), coverage };
}

export function siteMeta(): Reply<SiteMeta> {
  const config = readServerConfig(typeof process === 'undefined' ? {} : process.env);
  return {
    data: {
      brand: { name: config.brandName, tagline: 'A public observatory of the Internet.' },
      urls: {
        public: config.publicUrl,
        admin: config.adminUrl,
        api: config.apiUrl,
        agent: 'https://agent.netpulse.example',
        repository: 'https://git.netpulse.example/netpulse/netpulse',
        docs: `${config.publicUrl}/docs`,
      },
      agent: {
        latest_version: AGENT_VERSIONS[0]?.version ?? null,
        image: 'registry.netpulse.example/netpulse-agent',
        install_script_url: 'https://agent.netpulse.example/install.sh',
        install_ps1_url: 'https://agent.netpulse.example/install.ps1',
        channels: ['stable', 'beta'],
      },
      features: { public_registration: true, accounts: true, demo_mode: true },
      attributions: [
        { id: 'db-ip', name: 'IP geolocation by DB-IP', license: 'CC BY 4.0', url: 'https://db-ip.com' },
        { id: 'natural-earth', name: 'Natural Earth', license: 'Public domain', url: 'https://www.naturalearthdata.com' },
        { id: 'nasa-blue-marble', name: 'NASA Blue Marble', license: 'Public domain', url: 'https://visibleearth.nasa.gov/collection/1484/blue-marble' },
        { id: 'ripe-ris', name: 'RIPE NCC Routing Information Service', license: 'RIPE NCC terms of service', url: 'https://www.ripe.net/ris' },
      ],
    },
  };
}

// ---------------------------------------------------------------------------
// Overview
// ---------------------------------------------------------------------------

export function openIncidents(world: World): DemoIncident[] {
  return world.incidents
    .filter(isOpen)
    .sort((a, b) => SEVERITY_RANK[b.summary.severity] - SEVERITY_RANK[a.summary.severity] || b.startMs - a.startMs);
}

function platformStatus(world: World): PlatformStatus {
  const derived = derive(world);
  const open = openIncidents(world);
  const top = open[0];
  let state: Overview['observed']['state'] = 'operational';
  if (top) {
    const rank = SEVERITY_RANK[top.summary.severity];
    state = rank >= SEVERITY_RANK.critical ? 'outage' : rank >= SEVERITY_RANK.moderate ? 'degraded' : 'operational';
  }
  const reporting = { nodes: derived.online, networks: derived.asnsOnline, countries: derived.countriesCovered, window_min: 15 };
  const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
  // Same sentences as observedState in the server.
  const based = `${plural(reporting.nodes, 'node', 'nodes')} in ${plural(reporting.networks, 'network', 'networks')} and ${plural(reporting.countries, 'country', 'countries')} reported in the last ${reporting.window_min} minutes.`;
  const basis = top
    ? `${plural(open.length, 'open incident', 'open incidents')}, highest severity ${top.summary.severity}. ${based}`
    : `No open incidents. ${based}`;
  return {
    platform: { state: 'operational', message: null },
    observed: {
      state,
      basis,
      basis_code: top ? 'open_incidents' : 'no_incidents',
      reporting,
      active_incidents: open.length,
      highest_severity: top?.summary.severity ?? null,
    },
  };
}

export function overviewStats(world: World, now: number): Overview['stats'] {
  const derived = derive(world);
  const base = derived.perMin / 60;
  const wobble = 1 + (noise(world.seed, 'rate', Math.floor(now / 5000)) - 0.5) * 0.03;
  const sinceMidnight = (now % DAY) / 1000;
  const day = Math.floor(now / DAY);
  return {
    nodes_online: derived.online,
    nodes_total: derived.total - derived.status.revoked - derived.status.retired,
    countries_covered: derived.countriesCovered,
    networks_observed: derived.asnsOnline,
    targets_monitored: world.targets.filter((target) => target.admin.status === 'approved' && target.admin.enabled).length,
    measurements_per_sec: derived.online > 0 ? round(base * wobble, 1) : null,
    measurements_today: derived.online > 0 ? Math.round(base * sinceMidnight) : null,
    observed_availability: currentAvailability(world, now),
    ipv6_node_share: derived.online > 0 ? round(derived.ipv6Online / derived.online, 3) : null,
    change_24h: {
      nodes_online: round((noise(world.seed, 'change-nodes', day) - 0.45) * 0.02, 4),
      measurements_per_sec: round((noise(world.seed, 'change-rate', day) - 0.45) * 0.03, 4),
    },
  };
}

export function status(ctx: Ctx): Reply<PlatformStatus> {
  return { data: platformStatus(ctx.world), meta: aggregateMeta(ctx) };
}

export function overview(ctx: Ctx): Reply<Overview> {
  const { world, now } = ctx;
  return {
    data: {
      ...platformStatus(world),
      stats: overviewStats(world, now),
      incidents: openIncidents(world)
        .slice(0, 10)
        .map((incident) => incident.summary),
      routing_events: routingEvents(world, now, 10),
    },
    meta: aggregateMeta(ctx),
  };
}

// ---------------------------------------------------------------------------
// Globe
// ---------------------------------------------------------------------------

function cityPosition(country: string | null, city: string): { lat: number; lon: number } | null {
  const entry = countryByCode(country ?? '');
  const location = entry?.locations.find((candidate) => candidate.city === city) ?? entry?.locations[0];
  return location ? { lat: location.lat, lon: location.lon } : null;
}

/** Platform anchors in public data centers, at city precision and under their anonymous id. */
export function anchorPoints(world: World): GlobePoint[] {
  const perCity = new Map<string, number>();
  const points: GlobePoint[] = [];
  for (const node of world.nodes) {
    if (node.role !== 'anchor' || node.ownership !== 'platform') continue;
    if (node.status === 'revoked' || node.status === 'retired') continue;
    const position = cityPosition(node.country, node.city);
    if (!position) continue;
    const count = (perCity.get(node.region_code) ?? 0) + 1;
    perCity.set(node.region_code, count);
    const slug = `anchor-${node.region_code.toLowerCase()}`;
    points.push({
      id: node.public_id,
      kind: 'anchor',
      name: count === 1 ? `Anchor ${node.city}` : `Anchor ${node.city} ${count}`,
      lat: position.lat,
      lon: position.lon,
      country: node.country,
      state: node.status === 'online' ? 'operational' : node.status === 'degraded' ? 'degraded' : 'unknown',
      href: count === 1 && world.targetBySlug.has(slug) ? `/targets/${slug}` : null,
    });
  }
  return points;
}

function globeIncidents(incidents: DemoIncident[]): GlobeIncident[] {
  return incidents.map((incident) => ({
    id: incident.summary.id,
    public_id: incident.summary.public_id,
    title: incident.summary.title,
    title_text: incident.summary.title_text,
    severity: incident.summary.severity,
    status: incident.summary.status,
    countries: incident.summary.affected_countries,
    lat: incident.lat,
    lon: incident.lon,
    radius_km: incident.radius_km,
  }));
}

function facilities(world: World): GlobePoint[] {
  const points: GlobePoint[] = [];
  for (const target of publicTargets(world)) {
    const { admin } = target;
    if (admin.latitude === null || admin.longitude === null) continue;
    if (admin.category !== 'ixp' && admin.category !== 'cloud') continue;
    points.push({
      id: admin.slug,
      kind: admin.category === 'ixp' ? 'ixp' : 'cloud_region',
      name: admin.name,
      lat: admin.latitude,
      lon: admin.longitude,
      country: admin.country,
      state: target.state,
      href: `/targets/${admin.slug}`,
    });
  }
  return points;
}

/** Relations that are measured: the largest cells to targets with a known place. */
function links(world: World, cells: ProbeCell[]): GlobeLink[] {
  const placed = publicTargets(world).filter(
    (target) => target.admin.latitude !== null && target.admin.longitude !== null && target.state !== 'unknown',
  );
  if (placed.length === 0) return [];
  const out: GlobeLink[] = [];
  const largest = [...cells].sort((a, b) => b.online - a.online || (a.id < b.id ? -1 : 1)).slice(0, 36);
  for (const cell of largest) {
    if (cell.online === 0) continue;
    const rng = rngFor(world.seed, 'link', cell.id);
    for (let i = 0; i < 2; i += 1) {
      const target = rng.pick(placed);
      const lat = target.admin.latitude ?? 0;
      const lon = target.admin.longitude ?? 0;
      const distance = distanceKm(cell.lat, cell.lon, lat, lon);
      const insufficient = target.state === 'insufficient_data';
      out.push({
        from: { lat: cell.lat, lon: cell.lon, label: countryName(cell.country) },
        to: { lat, lon, label: target.admin.name },
        kind: 'measurement',
        median_latency_ms: insufficient ? null : round(4 + distance / 95 + rng.float(0, 12), 1),
        loss_pct: insufficient ? null : round(rng.next() ** 3 * 2, 2),
        state: target.state,
        samples: cell.online * rng.int(20, 60),
      });
    }
  }
  return out;
}

function bgpEvents(events: RoutingEventSummary[]): GlobeBgpEvent[] {
  return events.flatMap((event) => {
    if (event.prefix === null || event.origin_asn === null) return [];
    const country = countryByCode(event.country ?? '');
    return [
      {
        at: event.at,
        kind: event.kind,
        prefix: event.prefix,
        origin_asn: event.origin_asn,
        lat: country?.lat ?? null,
        lon: country?.lon ?? null,
        estimated: true as const,
      },
    ];
  });
}

function countryStates(world: World): CountryState[] {
  return derive(world).countries.filter((country) => !country.suppressed).map((country) => ({
    code: country.code,
    state: country.state,
    nodes_online: country.nodes_online,
    asns: country.asns,
    median_latency_ms: country.median_latency_ms,
    loss_pct: country.loss_pct,
    ipv6_node_share: country.ipv6_node_share,
    incidents: country.incidents,
  }));
}

const LAYERS = ['nodes', 'anchors', 'incidents', 'links', 'facilities', 'countries', 'bgp'];

function globeData(world: World, at: number, incidents: DemoIncident[], layers: string[] | null): GlobeData {
  const wanted = (layer: string) => layers === null || layers.includes(layer);
  const cells = wanted('nodes') || wanted('links') ? probeCells(world, at) : [];
  return {
    cells: wanted('nodes') ? cells : [],
    anchors: wanted('anchors') ? anchorPoints(world) : [],
    incidents: wanted('incidents') ? globeIncidents(incidents) : [],
    links: wanted('links') ? links(world, cells) : [],
    facilities: wanted('facilities') ? facilities(world) : [],
    countries: wanted('countries') ? countryStates(world) : [],
    bgp: wanted('bgp') ? bgpEvents(routingEvents(world, at, 30)) : [],
  };
}

/** How many groups the globe leaves out: cells and countries below the minimum group. */
function globeWithheld(world: World, layers: string[] | null): number {
  const { withheld } = derive(world);
  const wanted = (layer: string) => layers === null || layers.includes(layer);
  return (wanted('nodes') ? withheld.cells : 0) + (wanted('countries') ? withheld.countries : 0);
}

export function globe(ctx: Ctx): Reply<GlobeData> {
  const layers = ctx.query.list('layers');
  const unknown = layers?.find((layer) => !LAYERS.includes(layer));
  if (unknown) throw invalid('layers', `"${unknown}" is not a layer. Use ${LAYERS.join(', ')}.`);
  return {
    data: globeData(ctx.world, ctx.now, openIncidents(ctx.world), layers),
    meta: { ...aggregateMeta(ctx), ...privacyMeta(globeWithheld(ctx.world, layers)) },
  };
}

export function replay(ctx: Ctx): Reply<Replay> {
  const at = ctx.query.time('at');
  if (at === null) throw invalid('at', 'A timestamp is required.');
  if (at > ctx.now) throw invalid('at', 'The timestamp is in the future.');
  if (at < ctx.now - 90 * DAY) throw invalid('at', 'Replay reaches back 90 days.');
  const active = ctx.world.incidents.filter(
    (incident) =>
      incident.summary.status !== 'false_positive' && incident.startMs <= at && (incident.endMs ?? Number.POSITIVE_INFINITY) > at,
  );
  const lag = Math.round((ctx.now - at) / 1000);
  // The fleet snapshot of the server is written every five minutes.
  const snapshot = Math.floor(at / 300_000) * 300_000;
  return {
    data: {
      at: iso(at),
      snapshot_at: iso(snapshot),
      globe: globeData(ctx.world, at, active, null),
      stats: overviewStats(ctx.world, at),
    },
    meta: {
      freshness: { newest_data_at: iso(at), lag_sec: lag, state: lag > 300 ? 'stale' : 'live' },
      coverage: derive(ctx.world).coverage,
      ...privacyMeta(globeWithheld(ctx.world, null)),
    },
  };
}

export function probes(ctx: Ctx): Reply<ProbeCell[]> {
  return { data: probeCells(ctx.world, ctx.now), meta: { ...aggregateMeta(ctx), ...privacyMeta(derive(ctx.world).withheld.cells) } };
}

export function anchors(ctx: Ctx): Reply<GlobePoint[]> {
  return { data: anchorPoints(ctx.world), meta: aggregateMeta(ctx) };
}

// ---------------------------------------------------------------------------
// Time series
// ---------------------------------------------------------------------------

export function timeseries(ctx: Ctx): Reply<TimeseriesResponse> {
  const metric = param(ctx, 'metric');
  if (!(TIMESERIES_METRICS as readonly string[]).includes(metric)) {
    throw notFound(`"${metric}" is not a metric. Use ${TIMESERIES_METRICS.join(', ')}.`);
  }
  const range = parseRange(ctx.query);
  const { response, coverage } = buildTimeseries(ctx.world, metric as Metric, readFilters(ctx.query), range, ctx.now);
  return { data: response, meta: aggregateMeta(ctx, coverage) };
}

export function routingStats(ctx: Ctx): Reply<TimeseriesResponse> {
  return { data: buildRoutingStats(ctx.world, parseRange(ctx.query), ctx.now), meta: { freshness: freshness(ctx) } };
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

export const INCIDENT_LIST: ListSpec<IncidentSummary> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    severity: (item, values) => oneOf(item.severity, values),
    category: (item, values) => oneOf(item.category, values),
    country: (item, values) => item.affected_countries.some((code) => oneOf(code, values)),
    asn: (item, values) => item.affected_asns.some((asn) => oneOf(asn, values)),
  },
  search: (item) => [item.title, item.public_id, item.category, ...item.affected_providers],
  sort: { severity: (item) => SEVERITY_RANK[item.severity] },
  // The whitelist of the server (publicapi incidentSorts).
  sortable: [
    'started_at',
    'updated_at',
    'resolved_at',
    'severity',
    'status',
    'title',
    'nodes_affected',
    'asns_affected',
  ],
  defaultSort: '-started_at',
};

export function incidentList(ctx: Ctx, includeFalsePositives: boolean): Reply<IncidentSummary[]> {
  const from = ctx.query.time('from');
  const to = ctx.query.time('to');
  const items = ctx.world.incidents
    .filter((incident) => includeFalsePositives || incident.summary.status !== 'false_positive')
    .filter((incident) => to === null || incident.startMs <= to)
    .filter((incident) => from === null || (incident.endMs ?? Number.POSITIVE_INFINITY) >= from)
    .map((incident) => incident.summary);
  return { ...listReply(items, ctx.query, INCIDENT_LIST), meta: aggregateMeta(ctx) };
}

export function incidents(ctx: Ctx): Reply<IncidentSummary[]> {
  return incidentList(ctx, false);
}

export function incident(ctx: Ctx): Reply<IncidentDetail> {
  const found = findIncident(ctx.world, param(ctx, 'id'));
  if (!found || found.summary.status === 'false_positive') throw notFound('There is no incident with this id.');
  return { data: incidentDetail(ctx.world, found, ctx.now), meta: aggregateMeta(ctx) };
}

function xml(text: string): string {
  return text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

export function incidentsRss(ctx: Ctx): string {
  const config = readServerConfig(typeof process === 'undefined' ? {} : process.env);
  const items = ctx.world.incidents
    .filter((entry) => entry.summary.status !== 'false_positive')
    .slice(0, 30)
    .map(
      (entry) =>
        `<item><title>${xml(entry.summary.title)}</title><link>${xml(`${config.publicUrl}/incidents/${entry.summary.public_id}`)}</link>` +
        `<guid isPermaLink="false">${xml(entry.summary.public_id)}</guid><pubDate>${new Date(entry.startMs).toUTCString()}</pubDate>` +
        `<description>${xml(entry.text.summary)}</description></item>`,
    );
  return (
    `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><title>${xml(config.brandName)} incidents (demo data)</title>` +
    `<link>${xml(`${config.publicUrl}/incidents`)}</link><description>Synthetic incidents of the demo mode.</description>` +
    `${items.join('')}</channel></rss>`
  );
}

// ---------------------------------------------------------------------------
// Targets: DNS, cloud, services
// ---------------------------------------------------------------------------

export function publicTargets(world: World): DemoTarget[] {
  return world.targets.filter((target) => target.admin.status === 'approved' && target.admin.enabled);
}

export function targetStats(target: DemoTarget): TargetStats {
  const { admin } = target;
  return {
    target_id: admin.id,
    slug: admin.slug,
    name: admin.name,
    category: admin.category,
    provider: admin.provider?.name ?? null,
    host_display: admin.host,
    state: target.state,
    median_latency_ms: target.latency,
    p95_latency_ms: target.p95,
    success_rate: target.success,
    success_rate_change_24h: target.successChange,
    loss_pct: target.loss,
    nodes_reporting: target.nodes,
    asns_reporting: target.asns,
    measurements: target.measurements,
    protocols: admin.protocols,
    ip_versions: admin.ip_version === 0 ? [4, 6] : [admin.ip_version],
  };
}

const TARGET_LIST: ListSpec<TargetStats> = {
  filters: {
    category: (item, values) => oneOf(item.category, values),
    state: (item, values) => oneOf(item.state, values),
    provider: (item, values) => oneOf(item.provider, values),
  },
  search: (item) => [item.name, item.slug, item.host_display, item.provider],
  // The whitelist of the server (publicapi targetSorts). Ties go by target ID.
  sortable: ['name', 'slug', 'category', 'provider'],
  tieBreak: (a, b) => (a.target_id < b.target_id ? -1 : a.target_id > b.target_id ? 1 : 0),
  defaultSort: 'name',
};

function targetCoverage(ctx: Ctx, targets: DemoTarget[]) {
  const derived = derive(ctx.world);
  const nodes = targets.reduce((max, target) => Math.max(max, target.nodes), 0);
  const asns = targets.reduce((max, target) => Math.max(max, target.asns), 0);
  return aggregateMeta(ctx, {
    nodes_reporting: nodes,
    asns,
    countries: Math.min(derived.countriesCovered, Math.ceil(nodes / 4)),
    level: coverageLevel(nodes, asns),
  });
}

function targetList(ctx: Ctx, categories: TargetCategory[]): Reply<TargetStats[]> {
  const targets = publicTargets(ctx.world).filter((target) => categories.includes(target.admin.category));
  return { ...listReply(targets.map(targetStats), ctx.query, TARGET_LIST), meta: targetCoverage(ctx, targets) };
}

/** Like the server: the list leaves authoritative servers out, a detail page has them. */
const DNS_LIST_CATEGORIES: TargetCategory[] = ['dns_resolver', 'dns_root', 'dns_tld'];
const DNS_CATEGORIES: TargetCategory[] = [...DNS_LIST_CATEGORIES, 'dns_authoritative'];

export const dnsList = (ctx: Ctx): Reply<TargetStats[]> => targetList(ctx, DNS_LIST_CATEGORIES);
export const serviceList = (ctx: Ctx): Reply<TargetStats[]> => targetList(ctx, ['service', 'cdn', 'ntp']);
/** IXPs as registry entities with the statistics of their targets, as GET /ixps returns them. */
function registryEntity(target: DemoTarget): RegistryEntity {
  const { admin } = target;
  const geo = countryByCode(admin.country ?? '');
  return {
    id: admin.entity?.id ?? admin.id,
    kind: 'ixp',
    slug: admin.slug,
    name: admin.name,
    provider: admin.provider?.name ?? null,
    asn: admin.asn,
    country: admin.country,
    continent: geo?.continent ?? null,
    city: admin.city,
    lat: admin.latitude,
    lon: admin.longitude,
    website: '',
    state: target.state,
    source: admin.source,
    observations: [targetStats(target)],
  };
}

export const IXP_LIST: ListSpec<RegistryEntity> = {
  search: (item) => [item.name, item.slug, item.city],
  // The whitelist of the server (publicapi ixpSorts).
  sortable: ['name', 'country', 'city', 'asn', 'provider'],
  defaultSort: 'name',
};

export function ixpList(ctx: Ctx): Reply<RegistryEntity[]> {
  const targets = publicTargets(ctx.world).filter((target) => target.admin.category === 'ixp');
  return {
    ...listReply(targets.map(registryEntity), ctx.query, IXP_LIST),
    meta: targetCoverage(ctx, targets),
  };
}

export function ixpDetail(ctx: Ctx): Reply<RegistryEntity> {
  const target = ctx.world.targetBySlug.get(param(ctx, 'slug'));
  const visible = target && target.admin.status === 'approved' && target.admin.enabled && target.admin.category === 'ixp';
  if (!target || !visible) throw notFound('There is no Internet exchange point with this name.');
  return { data: registryEntity(target), meta: targetCoverage(ctx, [target]) };
}

export function cloudList(ctx: Ctx): Reply<CloudProviderStats[]> {
  const targets = publicTargets(ctx.world).filter((target) => target.admin.category === 'cloud');
  const groups = new Map<string, TargetStats[]>();
  for (const target of targets) {
    const provider = target.admin.provider?.name ?? 'Other';
    const list = groups.get(provider) ?? [];
    list.push(targetStats(target));
    groups.set(provider, list);
  }
  return {
    data: [...groups.entries()].map(([provider, regions]) => ({ provider, regions })),
    meta: targetCoverage(ctx, targets),
  };
}

function targetDetail(ctx: Ctx, target: DemoTarget): TargetDetail {
  const { world } = ctx;
  const { admin } = target;
  const stats = targetStats(target);
  const rng = rngFor(world.seed, 'target-detail', admin.slug);
  const measured = target.latency !== null;
  const home = countryByCode(admin.country ?? '')?.continent ?? null;
  const shares = [0.48, 0.2, 0.06, 0.2, 0.02, 0.04];
  const byRegion = CONTINENTS.map((continent, index) => {
    const nodes = Math.round(target.nodes * (shares[index] ?? 0.1));
    const far = admin.anycast || home === null || home === continent ? 1 : rng.float(2.2, 5.5);
    const enough = measured && nodes >= 3;
    return {
      continent,
      country: null,
      median_latency_ms: enough ? round((target.latency ?? 0) * far * rng.float(0.8, 1.25), 1) : null,
      success_rate: enough ? round(Math.min(1, (target.success ?? 0) + rng.float(-0.006, 0.004)), 4) : null,
      nodes,
    };
  });
  const byVersion = stats.ip_versions.map((version) => {
    const nodes = Math.round(target.nodes * (stats.ip_versions.length === 1 ? 1 : version === 4 ? 0.64 : 0.36));
    return {
      ip_version: version,
      median_latency_ms: measured ? round((target.latency ?? 0) * (version === 6 ? rng.float(0.94, 1.12) : 1), 1) : null,
      success_rate: measured ? round(Math.min(1, (target.success ?? 0) - (version === 6 ? rng.float(0, 0.008) : 0)), 4) : null,
      nodes,
    };
  });
  const byProtocol = admin.protocols.map((protocol, index) => ({
    key: protocol,
    median_latency_ms: measured ? round((target.latency ?? 0) * (1 + index * 0.35) * rng.float(0.9, 1.1), 1) : null,
    success_rate: measured ? round(Math.min(1, (target.success ?? 0) + rng.float(-0.004, 0.003)), 4) : null,
    measurements: Math.round(target.measurements / admin.protocols.length),
  }));
  const failed = target.success === null ? 0 : Math.round(target.measurements * (1 - target.success));
  const classes = admin.protocols.includes('dns') ? ['timeout', 'dns_servfail', 'dns_refused'] : ['timeout', 'connection_refused', 'tls_handshake'];
  const split = [0.62, 0.27, 0.11];
  const related = world.incidents
    .filter((entry) => entry.targetSlug === admin.slug && entry.summary.status !== 'false_positive')
    .map((entry) => entry.summary);
  return {
    ...stats,
    description: target.description,
    operator: target.operator,
    asn: admin.asn,
    anycast: admin.anycast,
    country: admin.country,
    source: admin.source,
    approval_basis: admin.approval_basis,
    by_region: byRegion,
    by_ip_version: byVersion,
    by_protocol: byProtocol,
    errors: failed === 0 ? [] : classes.map((error_class, index) => ({ error_class, count: Math.round(failed * (split[index] ?? 0)) })),
    incidents: related,
  };
}

function targetReply(ctx: Ctx, categories: TargetCategory[] | null): Reply<TargetDetail> {
  const target = ctx.world.targetBySlug.get(param(ctx, 'slug'));
  const visible = target && target.admin.status === 'approved' && target.admin.enabled;
  if (!target || !visible || (categories && !categories.includes(target.admin.category))) {
    throw notFound('There is no target with this name.');
  }
  return { data: targetDetail(ctx, target), meta: targetCoverage(ctx, [target]) };
}

export const dnsDetail = (ctx: Ctx): Reply<TargetDetail> => targetReply(ctx, DNS_CATEGORIES);
export const publicTarget = (ctx: Ctx): Reply<TargetDetail> => targetReply(ctx, null);

// ---------------------------------------------------------------------------
// Countries and networks
// ---------------------------------------------------------------------------

/** Every country at once, most nodes online first, like the server. Not paginated. */
export function countries(ctx: Ctx): Reply<CountrySummary[]> {
  const derived = derive(ctx.world);
  const data = derived.countries
    .filter((country) => !country.suppressed)
    .sort((a, b) => b.nodes_online - a.nodes_online || (a.code < b.code ? -1 : a.code > b.code ? 1 : 0));
  return { data, meta: { ...aggregateMeta(ctx), ...privacyMeta(derived.withheld.countries) } };
}

export function country(ctx: Ctx): Reply<CountryDetail> {
  const { world } = ctx;
  const code = param(ctx, 'code').toUpperCase();
  const derived = derive(world);
  const summary = derived.countries.find((entry) => entry.code === code);
  const geo = countryByCode(code);
  if (!summary || !geo) throw notFound('There is no country with this code.');
  const related = world.incidents.filter(
    (entry) => entry.summary.affected_countries.includes(code) && entry.summary.status !== 'false_positive',
  );
  const incidents = {
    incidents_open: related.filter(isOpen).map((entry) => entry.summary),
    incidents_recent: related
      .filter((entry) => !isOpen(entry))
      .slice(0, 10)
      .map((entry) => entry.summary),
  };
  if (summary.suppressed) {
    // A group below the minimum: the page names the country and nothing about its nodes.
    return {
      data: { ...summary, regions: [], providers: [], dns: [], ...incidents },
      meta: {
        ...aggregateMeta(ctx, { nodes_reporting: 0, asns: 0, countries: 0, level: 'insufficient' }),
        ...privacyMeta(1),
      },
    };
  }

  const perRegion = new Map<string, number>();
  for (const node of world.nodes) {
    if (node.country === code && node.status === 'online') {
      perRegion.set(node.region_code, (perRegion.get(node.region_code) ?? 0) + 1);
    }
  }
  let withheld = 0;
  const networks = derived.networks
    .filter((network) => network.country === code)
    .filter((network) => {
      const shown = !network.suppressed && derived.gate.allows(countryAsnKey(code, network.asn));
      if (!shown) withheld += 1;
      return shown;
    })
    .sort((a, b) => b.nodes_online - a.nodes_online || a.asn - b.asn);
  const regions = geo.locations.flatMap((location) => {
    const region = `${code}-${location.code}`;
    if (!derived.gate.allows(regionKey(code, region))) {
      withheld += 1;
      return [];
    }
    return [{ code: region, name: location.city, nodes_online: perRegion.get(region) ?? 0 }];
  });
  const measured = summary.coverage_level !== 'insufficient';
  const resolvers = publicTargets(world)
    .filter((target) => target.admin.category === 'dns_resolver')
    .slice(0, 8)
    .map((target) => {
      const stats = targetStats(target);
      const local = rngFor(world.seed, 'local-dns', `${code}:${target.admin.slug}`);
      const nodes = Math.min(summary.nodes_online, Math.round(target.nodes * (summary.nodes_online / Math.max(1, derived.online)) * 3));
      const known = measured && nodes >= 3 && stats.median_latency_ms !== null;
      return {
        ...stats,
        state: known ? stats.state : ('insufficient_data' as const),
        median_latency_ms: known ? round((stats.median_latency_ms ?? 0) * local.float(0.7, 1.9), 1) : null,
        p95_latency_ms: known && stats.p95_latency_ms !== null ? round(stats.p95_latency_ms * local.float(0.7, 1.9), 1) : null,
        success_rate: known ? stats.success_rate : null,
        success_rate_change_24h: known ? stats.success_rate_change_24h : null,
        loss_pct: known ? stats.loss_pct : null,
        nodes_reporting: nodes,
        asns_reporting: Math.min(summary.asns, Math.max(nodes > 0 ? 1 : 0, Math.round(nodes / 3))),
        measurements: nodes * 1440,
      };
    });
  return {
    data: {
      ...summary,
      regions,
      providers: networks.slice(0, 12).map((network) => ({
        asn: network.asn,
        name: network.name,
        nodes_online: network.nodes_online,
        network_type: network.network_type,
        median_latency_ms: network.median_latency_ms,
        loss_pct: network.loss_pct,
      })),
      dns: resolvers,
      ...incidents,
    },
    meta: {
      ...aggregateMeta(ctx, {
        nodes_reporting: summary.nodes_online,
        asns: summary.asns,
        countries: summary.nodes_online > 0 ? 1 : 0,
        level: summary.coverage_level,
      }),
      ...privacyMeta(withheld),
    },
  };
}

export const NETWORK_LIST: ListSpec<NetworkSummary> = {
  filters: {
    country: (item, values) => oneOf(item.country, values),
    network_type: (item, values) => oneOf(item.network_type, values),
    state: (item, values) => oneOf(item.state, values),
  },
  search: (item) => [item.name, item.org_name, item.asn, `AS${item.asn}`],
  // The whitelist of the server (publicapi networkSorts). A withheld network sorts as 0 online
  // nodes, like the server, so the order does not carry its count.
  sort: { nodes_online: (item) => (item.suppressed ? 0 : item.nodes_online) },
  sortable: ['nodes_online', 'asn', 'name', 'country', 'network_type', 'prefixes_v4', 'prefixes_v6'],
  // The server breaks ties on the negated AS number: ascending AS numbers under -nodes_online.
  tieBreak: (a, b) => b.asn - a.asn,
  defaultSort: '-nodes_online',
};

export function networks(ctx: Ctx): Reply<NetworkSummary[]> {
  const derived = derive(ctx.world);
  return {
    ...listReply(derived.networks, ctx.query, NETWORK_LIST),
    meta: { ...aggregateMeta(ctx), ...privacyMeta(derived.withheld.networks) },
  };
}

export function network(ctx: Ctx): Reply<NetworkDetail> {
  const { world, now } = ctx;
  const asn = Number(param(ctx, 'asn').replace(/^AS/i, ''));
  const info = world.networkByAsn.get(asn);
  const summary = derive(world).networks.find((entry) => entry.asn === asn);
  if (!info || !summary) throw notFound('There is no observed network with this AS number.');
  const rng = rngFor(world.seed, 'network-detail', asn);
  const measured = summary.median_latency_ms !== null;
  const v6 = world.nodes.filter((node) => node.asn === asn && node.status === 'online' && node.has_ipv6).length;
  const events = routingEvents(world, now, 60).filter(
    (event) => event.origin_asn === asn || event.previous_origin_asn === asn,
  );
  if (asn === world.outage.network.asn) {
    events.unshift({
      at: iso(world.outage.startMs + 60_000),
      kind: 'mass_withdrawal',
      prefix: null,
      origin_asn: asn,
      origin_name: info.name,
      previous_origin_asn: null,
      ...withdrawalOf(asn, Math.max(4, Math.round(info.prefixes_v4 * 0.7)), info.prefixes_v4),
      severity: 'major',
      suspected: false,
      rpki: 'unknown',
      country: info.country,
      peers_seen: 39,
    });
  }
  const nearby = publicTargets(world).filter(
    (target) => target.admin.category === 'ixp' && target.admin.country === info.country,
  );
  return {
    data: {
      ...summary,
      website: info.website,
      rir: info.rir,
      peeringdb_url: info.real ? `https://www.peeringdb.com/asn/${asn}` : null,
      by_ip_version: summary.suppressed
        ? []
        : [
        {
          ip_version: 4 as const,
          median_latency_ms: summary.median_latency_ms,
          success_rate: measured ? round(rng.float(0.985, 0.999), 4) : null,
          nodes: summary.nodes_online,
        },
        {
          ip_version: 6 as const,
          median_latency_ms: measured && v6 >= 3 ? round((summary.median_latency_ms ?? 0) * rng.float(0.95, 1.15), 1) : null,
          success_rate: measured && v6 >= 3 ? round(rng.float(0.975, 0.999), 4) : null,
          nodes: v6,
        },
      ],
      routing_events: events.slice(0, 10),
      incidents: world.incidents
        .filter((entry) => entry.summary.affected_asns.includes(asn) && entry.summary.status !== 'false_positive')
        .map((entry) => entry.summary),
      related_entities: nearby.map((target) => ({ kind: 'ixp', name: target.admin.name, href: `/targets/${target.admin.slug}` })),
    },
    meta: {
      ...aggregateMeta(ctx, {
        nodes_reporting: summary.nodes_online,
        asns: summary.nodes_online > 0 ? 1 : 0,
        countries: summary.nodes_online > 0 ? 1 : 0,
        level: summary.nodes_online >= 10 ? 'limited' : 'insufficient',
      }),
      ...privacyMeta(summary.suppressed ? 1 : 0),
    },
  };
}

// ---------------------------------------------------------------------------
// Coverage, routing, latency matrix
// ---------------------------------------------------------------------------

export function coverageReport(world: World): CoverageReport {
  const derived = derive(world);
  const online = Math.max(1, derived.online);
  const total = world.countries.length;
  const access = (derived.residentialOnline + derived.mobileOnline) / online;
  const v6 = derived.ipv6Online / online;
  const targets = publicTargets(world);
  const watched = targets.filter((target) => target.nodes >= target.admin.min_nodes).length;
  const percent = (value: number) => round(value * 100, 1);
  const components: CoverageReport['components'] = [
    {
      key: 'countries',
      label: 'Countries',
      value: round(derived.countriesCovered / total, 3),
      weight: 0.3,
      explanation: `Nodes report from ${derived.countriesCovered} of ${total} countries in the registry.`,
    },
    {
      key: 'networks',
      label: 'Networks',
      value: round(Math.min(1, derived.asnsOnline / 1000), 3),
      weight: 0.25,
      explanation: `${derived.asnsOnline} networks have at least one node online. The reference value is 1000 networks.`,
    },
    {
      key: 'access_types',
      label: 'Access types',
      value: round(Math.min(1, access / 0.5), 3),
      weight: 0.2,
      explanation: `${percent(access)} % of the online nodes are in residential or mobile networks. The reference value is 50 %.`,
    },
    {
      key: 'ipv6',
      label: 'IPv6',
      value: round(Math.min(1, v6 / 0.6), 3),
      weight: 0.1,
      explanation: `${percent(v6)} % of the online nodes have working IPv6. The reference value is 60 %.`,
    },
    {
      key: 'targets',
      label: 'Target observation',
      value: round(watched / Math.max(1, targets.length), 3),
      weight: 0.15,
      explanation: `${watched} of ${targets.length} targets are measured by at least their minimum number of nodes.`,
    },
  ];
  const missingTypes: { country: string; network_type: NetworkType }[] = [];
  const under: CoverageReport['gaps']['underrepresented_countries'] = [];
  for (const entry of world.countries) {
    const count = derived.perCountry.get(entry.code);
    if (!count) continue;
    if (count.online < 5) under.push({ code: entry.code, nodes: count.online, wanted: 5 });
    if (count.online >= 5) {
      for (const type of ['RES', 'MOB'] as const) {
        if (!count.types[type]) missingTypes.push({ country: entry.code, network_type: type });
      }
    }
  }
  return {
    score: round(components.reduce((sum, entry) => sum + entry.value * entry.weight, 0) * 100, 1),
    components,
    totals: {
      nodes_online: derived.online,
      countries: derived.countriesCovered,
      asns: derived.asnsOnline,
      ipv6_nodes: derived.ipv6Online,
      residential_nodes: derived.residentialOnline,
      mobile_nodes: derived.mobileOnline,
    },
    gaps: {
      countries_without_nodes: world.countries.filter((entry) => !derived.perCountry.get(entry.code)?.online).map((entry) => entry.code),
      underrepresented_countries: under.filter((entry) => entry.nodes > 0).slice(0, 20),
      overrepresented_asns: derived.networks
        .map((entry) => ({ asn: entry.asn, name: entry.name, share: round(entry.nodes_online / online, 4) }))
        .filter((entry) => entry.share >= 0.015)
        .sort((a, b) => b.share - a.share)
        .slice(0, 8),
      missing_network_types: missingTypes.slice(0, 20),
      targets_under_observed: targets
        .filter((target) => target.nodes < target.admin.min_nodes)
        .map((target) => ({ target_id: target.admin.id, name: target.admin.name, nodes: target.nodes, wanted: target.admin.min_nodes })),
    },
  };
}

export function coverage(ctx: Ctx): Reply<CoverageReport> {
  return { data: coverageReport(ctx.world), meta: aggregateMeta(ctx) };
}

export const ROUTING_LIST: ListSpec<RoutingEventSummary> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    severity: (item, values) => oneOf(item.severity, values),
    country: (item, values) => oneOf(item.country, values),
    asn: (item, values) => oneOf(item.origin_asn, values) || oneOf(item.previous_origin_asn, values),
    suspected: (item, values) => values.includes(String(item.suspected)),
  },
  search: (item) => [item.prefix, item.origin_name, item.summary, item.origin_asn],
  sort: { severity: (item) => SEVERITY_RANK[item.severity] },
};

export function routingEventList(ctx: Ctx): Reply<RoutingEventSummary[]> {
  const range = ctx.query.text('range');
  const from = ctx.query.time('from') ?? (range === null ? null : ctx.now - RANGES[parseRange(ctx.query)].ms);
  const to = ctx.query.time('to');
  const events = routingEvents(ctx.world, ctx.now, 60).filter((event) => {
    const at = Date.parse(event.at);
    return (from === null || at >= from) && (to === null || at <= to);
  });
  return {
    ...listReply(events, ctx.query, ROUTING_LIST),
    meta: { freshness: freshness(ctx) },
  };
}

// prettier-ignore
const MATRIX_BASE: number[][] = [
  // EU   NA   SA   AS   AF   OC
  [  28,  96, 212, 168, 148, 284],
  [  96,  34, 142, 164, 232, 172],
  [ 212, 142,  46, 302, 288, 314],
  [ 168, 164, 302,  52, 236, 124],
  [ 148, 232, 288, 236,  88, 352],
  [ 284, 172, 314, 124, 352,  38],
];

/**
 * Latency from the nodes of one continent to the targets located in another. Like the server it
 * lists only pairs with measurements, and a pair with too few nodes or networks has a state but
 * no numbers.
 */
export function latencyMatrix(ctx: Ctx): Reply<LatencyMatrix> {
  const { world } = ctx;
  const range = parseRange(ctx.query);
  const hour = Math.floor(ctx.now / 3_600_000);
  const derived = derive(world);
  const perContinent = new Map<string, { nodes: number; asns: number }>();
  for (const country of derived.countries) {
    const entry = perContinent.get(country.continent) ?? { nodes: 0, asns: 0 };
    entry.nodes += country.nodes_online;
    entry.asns += country.asns;
    perContinent.set(country.continent, entry);
  }
  const ipv6 = ctx.query.text('ip_version') === '6';
  const cells: MatrixCell[] = [];
  MATRIX_BASE.forEach((row, fromIndex) => {
    row.forEach((base, toIndex) => {
      const from = CONTINENTS[fromIndex];
      const to = CONTINENTS[toIndex];
      if (!from || !to) return;
      // No target of the registry sits in this region pair.
      if (from === 'AF' && to === 'OC') return;
      const source = perContinent.get(from) ?? { nodes: 0, asns: 0 };
      const share = 0.35 + noise(world.seed, `matrix-share:${from}:${to}`, 0) * 0.5;
      const nodes = Math.round(source.nodes * share * (ipv6 ? 0.38 : 1));
      const asns = Math.min(source.asns, Math.max(nodes > 0 ? 1 : 0, Math.round(nodes / 3)));
      const level = coverageLevel(nodes, asns);
      const measured = level !== 'insufficient';
      const median = round(base * (ipv6 ? 1.05 : 1) * (0.95 + noise(world.seed, `matrix:${fromIndex}:${toIndex}`, hour) * 0.1), 1);
      const success = round(0.985 + noise(world.seed, `matrix-ok:${from}:${to}`, hour) * 0.014, 4);
      cells.push({
        from,
        to,
        state: !measured ? 'insufficient_data' : success < 0.99 ? 'degraded' : 'operational',
        median_latency_ms: measured ? median : null,
        p95_latency_ms: measured ? round(median * 1.9, 1) : null,
        success_rate: measured ? success : null,
        nodes,
        asns,
        measurements: nodes * Math.round(RANGES[range].ms / 60_000),
      });
    });
  });
  return {
    data: {
      range,
      resolution: RANGES[range].resolution,
      regions: [...CONTINENTS].sort().map((code) => ({ code, name: CONTINENT_NAMES[code] })),
      cells,
    },
    meta: aggregateMeta(ctx),
  };
}
