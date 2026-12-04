/**
 * Incidents and routing events of the demo world.
 *
 * Three incidents are open and anchored to the start of the world day. Resolved incidents are a
 * pure function of (seed, UTC day), so the history does not change when the day rolls over.
 * Routing events are a pure function of (seed, 40 minute slot).
 */

import type {
  IncidentCategory,
  IncidentDetail,
  IncidentEvent,
  IncidentEvidence,
  IncidentStatus,
  IncidentSummary,
  RoutingEventSummary,
  Series,
  Severity,
} from '../types';
import { DEGRADED_RESOLVER_SLUG } from './catalog';
import { countryByCode, countryName } from './geo';
import type { DemoIncident, DemoNetwork, DemoTarget, World } from './model';
import { clamp, DAY, HOUR, iso, MINUTE, noise, pad, rngFor, round, type Rng } from './rng';

export const OUTAGE_STARTED_BEFORE_DAY_MS = 190 * MINUTE;
const DNS_STARTED_BEFORE_DAY_MS = 105 * MINUTE;
const ROUTING_STARTED_BEFORE_DAY_MS = 50 * MINUTE;
const HISTORY_DAYS = 90;
const COLLECTOR_PEERS = 42;

export const SEVERITY_RANK: Record<Severity, number> = {
  informational: 0,
  minor: 1,
  moderate: 2,
  major: 3,
  critical: 4,
};

const OPEN: ReadonlySet<IncidentStatus> = new Set<IncidentStatus>([
  'suspected',
  'investigating',
  'confirmed',
  'monitoring',
]);

export function isOpen(incident: DemoIncident): boolean {
  return OPEN.has(incident.summary.status);
}

export function utcTime(ms: number): string {
  const date = new Date(ms);
  return `${pad(date.getUTCHours(), 2)}:${pad(date.getUTCMinutes(), 2)} UTC`;
}

function publicId(startMs: number, slot: number): string {
  const date = new Date(startMs);
  const yearStart = Date.UTC(date.getUTCFullYear(), 0, 1);
  const dayOfYear = Math.floor((startMs - yearStart) / DAY) + 1;
  return `NP-${date.getUTCFullYear()}-${pad(dayOfYear * 3 + slot, 6)}`;
}

function syntheticNetworks(world: World): DemoNetwork[] {
  return world.networks.filter((network) => !network.real);
}

// ---------------------------------------------------------------------------
// Open incidents
// ---------------------------------------------------------------------------

function ispOutage(world: World): DemoIncident {
  const { network, affected, total, startMs } = world.outage;
  const country = network.country;
  const others = world.nodes.filter(
    (node) => node.country === country && node.asn !== network.asn && node.status === 'online',
  );
  const observingAsns = new Set(others.map((node) => node.asn)).size;
  const place = countryByCode(country);
  const rng = rngFor(world.seed, 'incident', 'isp-outage');
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 0),
    title: `Outage at ${network.name} in ${countryName(country)}`,
    category: 'isp_outage',
    status: 'confirmed',
    severity: 'major',
    impact: 'outage',
    confidence: 0.93,
    started_at: iso(startMs),
    updated_at: iso(world.dayStart - 20 * MINUTE),
    resolved_at: null,
    affected_countries: [country],
    affected_asns: [network.asn],
    affected_providers: [network.name],
    nodes_affected: affected.length,
    nodes_observing: others.length,
    asns_affected: 1,
  };
  return {
    summary,
    kind: 'isp_outage',
    seed: rng.int(1, 2 ** 31),
    lat: place?.lat ?? null,
    lon: place?.lon ?? null,
    radius_km: 320,
    targetSlug: null,
    prefix: null,
    startMs,
    endMs: null,
    text: {
      summary: `${affected.length} of ${total} nodes in AS${network.asn} (${network.name}) stopped reporting at ${utcTime(startMs)}. Probes from ${others.length} nodes in ${observingAsns} other networks in ${countryName(country)} do not reach addresses of the network.`,
      observations: [
        `${affected.length} of ${total} nodes in AS${network.asn} sent their last heartbeat between ${utcTime(startMs - MINUTE)} and ${utcTime(startMs)}.`,
        `Ping and TCP probes to addresses in AS${network.asn} fail from ${others.length} nodes in ${observingAsns} other networks.`,
        `${total - affected.length} nodes of the network still report. Their paths leave through a second uplink.`,
        `Route collectors see ${Math.max(4, Math.round(network.prefixes_v4 * 0.7))} of ${network.prefixes_v4} IPv4 prefixes of AS${network.asn} withdrawn.`,
      ],
      hypotheses: [
        'A fault on the backbone of the operator separates a large part of the customers from the upstream.',
        'A failed configuration change on the border routers would explain the withdrawn prefixes.',
      ],
      confirmed_cause: `The operator reports a fiber cut on its backbone on its status page (entry from ${utcTime(startMs + 42 * MINUTE)}).`,
      explanation: [
        `Rule "node loss in one network": more than 60 % of the nodes of AS${network.asn} went silent within 2 minutes.`,
        `Rule "independent perspectives": ${observingAsns} other networks confirm the loss from outside. The minimum is 3.`,
        'Rule "platform check": ingest lag and scheduler were normal, so the loss is not a platform problem.',
      ],
    },
  };
}

function dnsDegradation(world: World): DemoIncident {
  const target = world.targetBySlug.get(DEGRADED_RESOLVER_SLUG);
  const startMs = world.dayStart - DNS_STARTED_BEFORE_DAY_MS;
  const rng = rngFor(world.seed, 'incident', 'dns-degradation');
  const name = target?.admin.name ?? 'Meridian DNS';
  const observing = target?.nodes ?? 31;
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 1),
    title: `Slow answers from ${name}`,
    category: 'dns_resolver_outage',
    status: 'investigating',
    severity: 'moderate',
    impact: 'degraded',
    confidence: 0.71,
    started_at: iso(startMs),
    updated_at: iso(world.dayStart - 35 * MINUTE),
    resolved_at: null,
    affected_countries: ['DE', 'NL', 'FR'],
    affected_asns: target?.admin.asn ? [target.admin.asn] : [],
    affected_providers: [name],
    nodes_affected: 14,
    nodes_observing: observing,
    asns_affected: 6,
  };
  return {
    summary,
    kind: 'dns_degradation',
    seed: rng.int(1, 2 ** 31),
    lat: 50.11,
    lon: 8.68,
    radius_km: 600,
    targetSlug: target?.admin.slug ?? null,
    prefix: null,
    startMs,
    endMs: null,
    text: {
      summary: `Resolution time is 3 times the normal value from 14 of ${observing} nodes in 6 networks. The other ${observing - 14} nodes measure normal values.`,
      observations: [
        `Median resolution time rose from 22 ms to 66 ms for 14 of ${observing} nodes in 6 networks since ${utcTime(startMs)}.`,
        '8.8 % of the queries from the affected nodes time out after 5 seconds. Before the change it was 0.3 %.',
        'All 14 affected nodes are in Germany, the Netherlands and France. Nodes in 9 other countries are not affected.',
      ],
      hypotheses: [
        'One anycast site of the resolver in Western Europe is overloaded or withdrawn, and queries travel to a site further away.',
      ],
      confirmed_cause: null,
      explanation: [
        'Rule "latency against baseline": resolution time is above 2.5 times the 7 day baseline for 10 minutes.',
        'Rule "independent perspectives": the affected nodes are in 6 networks. The minimum is 3.',
        'Severity is moderate because less than half of the observing nodes are affected.',
      ],
    },
  };
}

function routingAnomaly(world: World): DemoIncident {
  const startMs = world.dayStart - ROUTING_STARTED_BEFORE_DAY_MS;
  const rng = rngFor(world.seed, 'incident', 'routing-anomaly');
  const prefix = '203.0.113.0/24';
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 2),
    title: `Possible origin change for ${prefix}`,
    category: 'routing_anomaly',
    status: 'suspected',
    severity: 'minor',
    impact: 'unknown',
    confidence: 0.42,
    started_at: iso(startMs),
    updated_at: iso(world.dayStart - 40 * MINUTE),
    resolved_at: null,
    affected_countries: [],
    affected_asns: [64500, 64511],
    affected_providers: [],
    nodes_affected: 0,
    nodes_observing: 0,
    asns_affected: 2,
  };
  return {
    summary,
    kind: 'routing_anomaly',
    seed: rng.int(1, 2 ** 31),
    lat: null,
    lon: null,
    radius_km: null,
    targetSlug: null,
    prefix,
    startMs,
    endMs: null,
    text: {
      summary: `18 of ${COLLECTOR_PEERS} route collector peers see ${prefix} announced by AS64511 instead of AS64500 since ${utcTime(startMs)}. No measurement node reports a failure toward the prefix.`,
      observations: [
        `18 of ${COLLECTOR_PEERS} collector peers see AS64511 as origin of ${prefix}. The other 24 still see AS64500.`,
        `The published route origin authorization for ${prefix} names AS64500.`,
        'No node measures loss or added latency toward addresses in the prefix.',
      ],
      hypotheses: [
        'AS64511 announces the prefix by mistake.',
        'The holder moves the prefix to AS64511 and has not updated the authorization yet.',
      ],
      confirmed_cause: null,
      explanation: [
        'Rule "origin change": a prefix on the watchlist is seen with a new origin by more than 10 collector peers.',
        'The incident stays "suspected" because routing data alone does not show an effect on reachability.',
      ],
    },
  };
}

// ---------------------------------------------------------------------------
// Resolved incidents, one candidate per UTC day
// ---------------------------------------------------------------------------

interface Template {
  category: IncidentCategory;
  weight: number;
  build: (rng: Rng, world: World, counts: Counts) => Draft | null;
}

interface Counts {
  affected: number;
  observing: number;
  asns: number;
}

interface Draft {
  title: string;
  impact: IncidentSummary['impact'];
  countries: string[];
  asns: number[];
  providers: string[];
  targetSlug: string | null;
  prefix: string | null;
  lat: number | null;
  lon: number | null;
  observation: string;
  hypothesis: string;
  rule: string;
}

function pickTarget(rng: Rng, world: World, categories: string[]): DemoTarget | null {
  const pool = world.targets.filter(
    (target) => target.admin.status === 'approved' && categories.includes(target.admin.category),
  );
  return pool.length > 0 ? rng.pick(pool) : null;
}

function pickCountry(rng: Rng, world: World): string {
  const pool = world.countries.filter((country) => country.weight >= 10);
  return rng.pick(pool).code;
}

function docPrefix(rng: Rng): string {
  if (rng.chance(0.3)) return `2001:db8:${rng.hex(4)}::/48`;
  const base = rng.pick(['192.0.2', '198.51.100', '203.0.113']);
  const length = rng.pick([24, 24, 25, 26]);
  const step = 2 ** (32 - length);
  return `${base}.${rng.int(0, 256 / step - 1) * step}/${length}`;
}

const TEMPLATES: Template[] = [
  {
    category: 'isp_outage',
    weight: 20,
    build(rng, world, counts) {
      const network = rng.pick(syntheticNetworks(world));
      const place = countryByCode(network.country);
      return {
        title: `Outage at ${network.name} in ${countryName(network.country)}`,
        impact: 'outage',
        countries: [network.country],
        asns: [network.asn],
        providers: [network.name],
        targetSlug: null,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observation: `${counts.affected} nodes in AS${network.asn} stopped reporting, and probes from ${counts.observing} nodes in ${counts.asns} other networks did not reach the network.`,
        hypothesis: 'A fault inside the network of the operator separated its customers from the upstream.',
        rule: `Rule "node loss in one network": the majority of the nodes of AS${network.asn} went silent within 2 minutes.`,
      };
    },
  },
  {
    category: 'elevated_latency',
    weight: 18,
    build(rng, world, counts) {
      const target = pickTarget(rng, world, ['cloud', 'ixp', 'anchor']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const before = rng.int(18, 60);
      const place = countryByCode(country);
      return {
        title: `Higher latency from ${countryName(country)} to ${target.admin.name}`,
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observation: `Median latency rose from ${before} ms to ${Math.round(before * rng.float(2.2, 3.6))} ms for ${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks.`,
        hypothesis: 'Traffic took a longer path while a link on the usual path was out of service.',
        rule: 'Rule "latency against baseline": latency stayed above 2 times the 7 day baseline for 10 minutes.',
      };
    },
  },
  {
    category: 'packet_loss',
    weight: 14,
    build(rng, world, counts) {
      const target = pickTarget(rng, world, ['cloud', 'ixp', 'cdn']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const place = countryByCode(country);
      return {
        title: `Packet loss from ${countryName(country)} to ${target.admin.name}`,
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observation: `Packet loss was ${rng.int(6, 28)} % for ${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks. The normal value is below 1 %.`,
        hypothesis: 'A congested or faulty link between the networks of the nodes and the target dropped packets.',
        rule: 'Rule "loss against baseline": loss stayed above 5 % for 5 minutes in at least 3 networks.',
      };
    },
  },
  {
    category: 'dns_resolver_outage',
    weight: 10,
    build(rng, world, counts) {
      const pool = world.targets.filter((target) => target.admin.host.endsWith('.example') && target.admin.category === 'dns_resolver');
      if (pool.length === 0) return null;
      const target = rng.pick(pool);
      return {
        title: `Failed queries at ${target.admin.name}`,
        impact: 'degraded',
        countries: [],
        asns: target.admin.asn ? [target.admin.asn] : [],
        providers: [target.admin.name],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: null,
        lon: null,
        observation: `${rng.int(12, 60)} % of the queries from ${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks ended in SERVFAIL or a timeout.`,
        hypothesis: 'A part of the resolver fleet answered with errors after a software rollout.',
        rule: 'Rule "error share": more than 10 % failed queries for 5 minutes in at least 3 networks.',
      };
    },
  },
  {
    category: 'cloud_region_outage',
    weight: 10,
    build(rng, world, counts) {
      const target = pickTarget(rng, world, ['cloud']);
      if (!target) return null;
      return {
        title: `Connection failures to ${target.admin.name}`,
        impact: 'outage',
        countries: target.admin.country ? [target.admin.country] : [],
        asns: target.admin.asn ? [target.admin.asn] : [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: target.admin.latitude,
        lon: target.admin.longitude,
        observation: `TCP connections to the regional endpoint failed from ${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks.`,
        hypothesis: 'The regional endpoint was unreachable from outside while the region itself kept running.',
        rule: 'Rule "target unreachable": more than half of the observing nodes failed for 3 minutes.',
      };
    },
  },
  {
    category: 'routing_anomaly',
    weight: 10,
    build(rng, world) {
      const prefix = docPrefix(rng);
      const networks = syntheticNetworks(world);
      const from = rng.pick(networks);
      const to = rng.pick(networks);
      return {
        title: `Origin change for ${prefix}`,
        impact: 'unknown',
        countries: [],
        asns: [from.asn, to.asn],
        providers: [],
        targetSlug: null,
        prefix,
        lat: null,
        lon: null,
        observation: `${rng.int(11, 36)} of ${COLLECTOR_PEERS} collector peers saw ${prefix} announced by AS${to.asn} instead of AS${from.asn}.`,
        hypothesis: `AS${to.asn} announced the prefix by mistake.`,
        rule: 'Rule "origin change": a watched prefix was seen with a new origin by more than 10 collector peers.',
      };
    },
  },
  {
    category: 'ipv6_connectivity',
    weight: 8,
    build(rng, world, counts) {
      const network = rng.pick(syntheticNetworks(world));
      const place = countryByCode(network.country);
      return {
        title: `IPv6 failures in ${network.name}`,
        impact: 'degraded',
        countries: [network.country],
        asns: [network.asn],
        providers: [network.name],
        targetSlug: null,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observation: `IPv6 measurements failed from ${counts.affected} of ${counts.observing} nodes, while IPv4 measurements from the same nodes succeeded.`,
        hypothesis: 'The IPv6 routes of the network were withdrawn or filtered at an upstream.',
        rule: 'Rule "IPv6 against IPv4": the success rate over IPv6 fell 30 points below IPv4 for 10 minutes.',
      };
    },
  },
  {
    category: 'cdn_degradation',
    weight: 5,
    build(rng, world, counts) {
      const target = pickTarget(rng, world, ['cdn']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const place = countryByCode(country);
      return {
        title: `Slow responses from ${target.admin.name} in ${countryName(country)}`,
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observation: `Time to first byte rose to ${rng.int(400, 1800)} ms for ${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks.`,
        hypothesis: 'Requests were served from an edge location further away.',
        rule: 'Rule "latency against baseline": response time stayed above 3 times the baseline for 10 minutes.',
      };
    },
  },
  {
    category: 'service_outage',
    weight: 5,
    build(rng, world, counts) {
      const target = pickTarget(rng, world, ['service']);
      if (!target) return null;
      return {
        title: `HTTP errors from ${target.admin.name}`,
        impact: 'degraded',
        countries: [],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: null,
        lon: null,
        observation: `${counts.affected} of ${counts.observing} nodes in ${counts.asns} networks received HTTP 502 or 503.`,
        hypothesis: 'The origin of the service was overloaded.',
        rule: 'Rule "error share": more than 20 % failed requests for 5 minutes in at least 3 networks.',
      };
    },
  },
];

const SEVERITIES: [Severity, number][] = [
  ['informational', 10],
  ['minor', 45],
  ['moderate', 30],
  ['major', 13],
  ['critical', 2],
];

function historicIncident(world: World, day: number): DemoIncident | null {
  if (noise(world.seed, 'incident-day', day) >= 0.45) return null;
  const rng = rngFor(world.seed, 'incident', day);
  const template = rng.weighted(TEMPLATES, (entry) => entry.weight);
  const observing = rng.int(18, 260);
  const counts: Counts = {
    observing,
    affected: clamp(Math.round(observing * rng.float(0.25, 0.9)), 4, observing),
    asns: rng.int(3, 24),
  };
  const draft = template.build(rng, world, counts);
  if (!draft) return null;
  // Starts in the first 16 hours and lasts at most 4, so it never overlaps the next world day.
  const startMs = day * DAY + rng.int(0, 16 * 60 - 1) * MINUTE;
  const endMs = startMs + rng.int(15, 240) * MINUTE;
  const falsePositive = rng.chance(0.07);
  const severity = rng.weighted(SEVERITIES, (entry) => entry[1])[0];
  const routing = template.category === 'routing_anomaly';
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(startMs, 1),
    title: draft.title,
    category: template.category,
    status: falsePositive ? 'false_positive' : 'resolved',
    severity: falsePositive ? 'informational' : severity,
    impact: draft.impact,
    confidence: round(falsePositive ? rng.float(0.2, 0.4) : rng.float(0.6, 0.98), 2),
    started_at: iso(startMs),
    updated_at: iso(endMs + rng.int(5, 90) * MINUTE),
    resolved_at: iso(endMs),
    affected_countries: draft.countries,
    affected_asns: draft.asns,
    affected_providers: draft.providers,
    nodes_affected: routing ? 0 : counts.affected,
    nodes_observing: routing ? 0 : counts.observing,
    asns_affected: routing ? draft.asns.length : counts.asns,
  };
  const minutes = Math.round((endMs - startMs) / MINUTE);
  return {
    summary,
    kind: 'generated',
    seed: rng.int(1, 2 ** 31),
    lat: draft.lat,
    lon: draft.lon,
    radius_km: draft.lat === null ? null : rng.int(150, 900),
    targetSlug: draft.targetSlug,
    prefix: draft.prefix,
    startMs,
    endMs,
    text: {
      summary: falsePositive
        ? `${draft.observation} An operator closed the incident as a false positive after ${minutes} minutes: the affected nodes shared one upstream and were not independent.`
        : `${draft.observation} Values returned to normal after ${minutes} minutes.`,
      observations: [draft.observation, `The first deviation was measured at ${utcTime(startMs)}, the last at ${utcTime(endMs)}.`],
      hypotheses: [draft.hypothesis],
      confirmed_cause: null,
      explanation: [draft.rule, `Rule "independent perspectives": the deviation was seen from ${Math.max(3, counts.asns)} networks. The minimum is 3.`],
    },
  };
}

/** All incidents of the world, open ones first, then newest first. */
export function buildIncidents(world: World): DemoIncident[] {
  const open = [ispOutage(world), dnsDegradation(world), routingAnomaly(world)];
  const history: DemoIncident[] = [];
  for (let day = world.day - 1; day >= world.day - HISTORY_DAYS; day -= 1) {
    const incident = historicIncident(world, day);
    if (incident) history.push(incident);
  }
  return [...open, ...history];
}

// ---------------------------------------------------------------------------
// Detail
// ---------------------------------------------------------------------------

function timeline(incident: DemoIncident, now: number): IncidentEvent[] {
  const { summary, startMs, endMs } = incident;
  const rng = rngFor(incident.seed, 'timeline');
  const events: IncidentEvent[] = [];
  const add = (at: number, kind: string, from: string, to: string, message: string) => {
    if (at > now) return;
    events.push({ id: `evt-${rng.hex(10)}`, at: iso(at), kind, from_value: from, to_value: to, message });
  };
  const detected = startMs + 3 * MINUTE;
  add(detected, 'status', '', 'suspected', 'The correlation engine opened the incident.');
  if (summary.status !== 'suspected') {
    add(detected + 6 * MINUTE, 'status', 'suspected', 'investigating', 'An operator took the incident.');
  }
  if (summary.severity !== 'minor' && summary.severity !== 'informational') {
    add(detected + 9 * MINUTE, 'severity', 'minor', summary.severity, 'More networks reported the same deviation.');
  }
  if (summary.status === 'confirmed' || (summary.status === 'resolved' && summary.confidence > 0.8)) {
    add(startMs + 40 * MINUTE, 'status', 'investigating', 'confirmed', 'A second, independent source confirmed the observation.');
  }
  if (incident.kind === 'isp_outage') {
    add(startMs + 44 * MINUTE, 'note', '', '', 'The status page of the operator names a fiber cut on its backbone.');
  }
  if (endMs !== null) {
    if (summary.status === 'false_positive') {
      add(endMs, 'status', 'investigating', 'false_positive', 'Closed as a false positive: the affected nodes were not independent.');
    } else {
      add(endMs - 5 * MINUTE, 'status', 'investigating', 'monitoring', 'Measurements returned to normal values.');
      add(endMs, 'status', 'monitoring', 'resolved', 'Values stayed normal for the observation period.');
    }
  }
  return events.sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0));
}

function evidence(incident: DemoIncident): IncidentEvidence[] {
  const { summary, text, startMs } = incident;
  const rng = rngFor(incident.seed, 'evidence');
  const out: IncidentEvidence[] = text.observations.map((observation, index) => ({
    id: `evd-${rng.hex(10)}`,
    at: iso(startMs + (index * 4 + 2) * MINUTE),
    kind: incident.prefix && index === 0 ? 'routing' : 'measurement',
    classification: 'observation',
    summary: observation,
    data: { nodes_affected: summary.nodes_affected, nodes_observing: summary.nodes_observing, asns: summary.asns_affected },
  }));
  text.hypotheses.forEach((hypothesis) => {
    out.push({
      id: `evd-${rng.hex(10)}`,
      at: iso(startMs + 20 * MINUTE),
      kind: 'analysis',
      classification: 'hypothesis',
      summary: hypothesis,
      data: {},
    });
  });
  if (text.confirmed_cause) {
    out.push({
      id: `evd-${rng.hex(10)}`,
      at: iso(startMs + 44 * MINUTE),
      kind: 'external_status',
      classification: 'confirmed',
      summary: text.confirmed_cause,
      data: { source: 'operator status page' },
    });
  }
  return out;
}

function charts(incident: DemoIncident, now: number): Series[] {
  const { summary, startMs } = incident;
  const end = incident.endMs ?? now;
  const from = startMs - HOUR;
  const to = Math.min(now, end + HOUR);
  const span = Math.max(to - from, 10 * MINUTE);
  const step = span <= 6 * HOUR ? 5 * MINUTE : span <= 36 * HOUR ? 15 * MINUTE : HOUR;
  const first = Math.ceil(from / step) * step;
  const depth = (SEVERITY_RANK[summary.severity] + 1) / 5;
  const inside = (t: number) => t >= startMs && t < end;
  const series = (key: string, label: string, unit: Series['unit'], value: (t: number, hit: boolean, jitter: number) => number): Series => {
    const points = [];
    for (let t = first; t <= to && points.length < 300; t += step) {
      const jitter = noise(incident.seed, key, t / step) - 0.5;
      points.push({ t: iso(t), v: round(value(t, inside(t), jitter), 2) });
    }
    return { key, label, unit, points };
  };
  const out: Series[] = [
    series('success_rate', 'Success rate of the observing nodes', 'percent', (_t, hit, jitter) =>
      clamp((hit ? 99.2 - depth * (summary.impact === 'outage' ? 62 : 24) : 99.2) + jitter * (hit ? 6 : 0.6), 0, 100),
    ),
    series('latency', 'Median latency', 'ms', (_t, hit, jitter) =>
      Math.max(1, (hit && summary.impact !== 'outage' ? 34 * (1 + depth * 2.4) : 34) + jitter * (hit ? 14 : 4)),
    ),
  ];
  if (summary.nodes_observing > 0) {
    out.push(
      series('nodes_affected', 'Nodes that measure the deviation', 'count', (_t, hit, jitter) =>
        hit ? Math.max(0, Math.round(summary.nodes_affected * (0.9 + jitter * 0.2))) : 0,
      ),
    );
  }
  return out;
}

export function incidentDetail(world: World, incident: DemoIncident, now: number): IncidentDetail {
  const { summary, text, startMs } = incident;
  const entities: IncidentDetail['entities'] = [];
  for (const code of summary.affected_countries) {
    entities.push({ type: 'country', id: code, label: countryName(code), role: 'affected' });
  }
  summary.affected_asns.forEach((asn, index) => {
    const label = world.networkByAsn.get(asn)?.name ?? `AS${asn}`;
    const suspected = incident.prefix !== null && index === summary.affected_asns.length - 1;
    entities.push({ type: 'asn', id: String(asn), label: `AS${asn} ${label}`.trim(), role: suspected ? 'suspected_origin' : 'affected' });
  });
  for (const provider of summary.affected_providers) {
    entities.push({ type: 'provider', id: provider.toLowerCase().replace(/[^a-z0-9]+/g, '-'), label: provider, role: 'affected' });
  }
  const target = incident.targetSlug ? world.targetBySlug.get(incident.targetSlug) : undefined;
  if (target) entities.push({ type: 'target', id: target.admin.slug, label: target.admin.name, role: 'affected' });
  if (incident.prefix) entities.push({ type: 'prefix', id: incident.prefix, label: incident.prefix, role: 'affected' });

  const confirmed = summary.status === 'confirmed' || (summary.status === 'resolved' && summary.confidence > 0.8);
  const external: IncidentDetail['external_status'] =
    incident.kind === 'isp_outage'
      ? [
          {
            provider: world.outage.network.name,
            title: 'Fiber cut on the backbone',
            status: 'investigating',
            url: `${world.outage.network.website.replace('www.', 'status.')}/incidents`,
            updated_at: iso(startMs + 42 * MINUTE),
          },
        ]
      : [];
  return {
    ...summary,
    summary: text.summary,
    detected_at: iso(startMs + 3 * MINUTE),
    confirmed_at: confirmed ? iso(startMs + 40 * MINUTE) : null,
    analysis: {
      observations: text.observations,
      hypotheses: text.hypotheses,
      confirmed_cause: text.confirmed_cause,
      explanation: text.explanation,
    },
    timeline: timeline(incident, now),
    evidence: evidence(incident),
    entities,
    charts: charts(incident, now),
    external_status: external,
  };
}

export function findIncident(world: World, idOrPublicId: string): DemoIncident | undefined {
  return world.incidents.find(
    (incident) => incident.summary.id === idOrPublicId || incident.summary.public_id === idOrPublicId,
  );
}

// ---------------------------------------------------------------------------
// Routing events
// ---------------------------------------------------------------------------

const ROUTING_SLOT = 40 * MINUTE;

type RoutingKind = RoutingEventSummary['kind'];

const ROUTING_KINDS: [RoutingKind, number][] = [
  ['path_change', 25],
  ['new_prefix', 15],
  ['instability', 15],
  ['origin_change', 10],
  ['rpki_invalid', 10],
  ['visibility_loss', 10],
  ['leak_suspected', 8],
  ['mass_withdrawal', 7],
];

/** One routing event. Only invented networks appear as actors. */
export function makeRoutingEvent(world: World, rng: Rng, at: number): RoutingEventSummary {
  const networks = syntheticNetworks(world);
  const origin = rng.pick(networks);
  const other = rng.pick(networks);
  const kind = rng.weighted(ROUTING_KINDS, (entry) => entry[1])[0];
  const prefix = kind === 'mass_withdrawal' ? null : docPrefix(rng);
  const peers = rng.int(6, COLLECTOR_PEERS);
  const count = rng.int(12, 180);
  let summary = '';
  let severity: Severity = 'informational';
  let suspected = false;
  let rpki: RoutingEventSummary['rpki'] = rng.weighted(['valid', 'not_found', 'unknown'] as const, (entry) =>
    entry === 'valid' ? 55 : entry === 'not_found' ? 35 : 10,
  );
  switch (kind) {
    case 'origin_change':
      summary = `${prefix} is announced by AS${origin.asn} instead of AS${other.asn}. ${peers} of ${COLLECTOR_PEERS} collector peers see the new origin.`;
      severity = 'minor';
      suspected = true;
      rpki = rng.chance(0.5) ? 'invalid' : 'not_found';
      break;
    case 'mass_withdrawal':
      summary = `AS${origin.asn} withdrew ${count} prefixes within 4 minutes.`;
      severity = count > 120 ? 'moderate' : 'minor';
      suspected = true;
      rpki = 'unknown';
      break;
    case 'leak_suspected':
      summary = `${count} prefixes of AS${other.asn} are seen through AS${origin.asn}, which is not a known upstream of that network.`;
      severity = 'minor';
      suspected = true;
      break;
    case 'rpki_invalid':
      summary = `${prefix} from AS${origin.asn} fails route origin validation. The published authorization names AS${other.asn}.`;
      severity = 'minor';
      suspected = true;
      rpki = 'invalid';
      break;
    case 'visibility_loss':
      summary = `${prefix} is visible from ${Math.min(peers, 30)} of ${COLLECTOR_PEERS} collector peers, down from ${COLLECTOR_PEERS - 1}.`;
      severity = 'minor';
      break;
    case 'new_prefix':
      summary = `AS${origin.asn} announced ${prefix} for the first time.`;
      break;
    case 'instability':
      summary = `The path to ${prefix} changed ${count} times within 10 minutes.`;
      break;
    case 'path_change':
      summary = `The path to ${prefix} now passes AS${other.asn} for ${peers} of ${COLLECTOR_PEERS} collector peers.`;
      break;
  }
  return {
    at: iso(at),
    kind,
    prefix,
    origin_asn: origin.asn,
    origin_name: origin.name,
    previous_origin_asn: kind === 'origin_change' ? other.asn : null,
    summary,
    severity,
    suspected,
    rpki,
    country: origin.country,
    peers_seen: kind === 'visibility_loss' ? Math.min(peers, 30) : peers,
  };
}

function pinnedRoutingEvent(world: World): RoutingEventSummary | null {
  const incident = world.incidents.find((entry) => entry.kind === 'routing_anomaly');
  if (!incident || !incident.prefix) return null;
  return {
    at: iso(incident.startMs),
    kind: 'origin_change',
    prefix: incident.prefix,
    origin_asn: 64511,
    origin_name: null,
    previous_origin_asn: 64500,
    summary: `${incident.prefix} is announced by AS64511 instead of AS64500. 18 of ${COLLECTOR_PEERS} collector peers see the new origin.`,
    severity: 'minor',
    suspected: true,
    rpki: 'invalid',
    country: null,
    peers_seen: 18,
  };
}

/** The newest routing events before `now`, newest first. */
export function routingEvents(world: World, now: number, count = 60): RoutingEventSummary[] {
  const out: RoutingEventSummary[] = [];
  const pinned = pinnedRoutingEvent(world);
  let pinnedAt = pinned ? Date.parse(pinned.at) : null;
  for (let slot = Math.floor(now / ROUTING_SLOT); out.length < count; slot -= 1) {
    const rng = rngFor(world.seed, 'routing', slot);
    const at = slot * ROUTING_SLOT + rng.int(0, ROUTING_SLOT / 1000 - 1) * 1000;
    if (at > now) continue;
    if (pinned && pinnedAt !== null && pinnedAt > at && pinnedAt <= now) {
      out.push(pinned);
      pinnedAt = null;
      if (out.length >= count) break;
    }
    out.push(makeRoutingEvent(world, rng, at));
  }
  return out;
}
