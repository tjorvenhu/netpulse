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
  IncidentExternalSignal,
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
import {
  availability,
  availabilityNodes,
  divergence,
  dropoutWithin,
  errorClasses,
  externalStatus,
  hypothesis,
  incidentSummary,
  instability,
  latencyTo,
  leakSuspected,
  limitedToAsn,
  lossRose,
  massWithdrawalOrigin,
  networksHypothesis,
  newPrefix,
  originChange,
  originChanged,
  pathChange,
  type Phrase,
  routingObservation,
  rpkiInvalid,
  title,
  visibilityLost,
} from './texts';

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
  const label = `AS${network.asn} ${network.name}`;
  const heading = title('isp_inside', label);
  const observations = [
    dropoutWithin(affected.length, total, label, 2),
    errorClasses([
      ['timeout', others.length * 14],
      ['network_unreachable', others.length * 3],
    ]),
    externalStatus(network.name, 'Fiber cut on the backbone', 'investigating'),
  ];
  const hypotheses = [limitedToAsn(label), hypothesis('dropout_only')];
  const lead = incidentSummary(observations[0]!, { status: 'confirmed_at', at: startMs + 40 * MINUTE });
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 0),
    title: heading.en,
    title_text: heading.text,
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
      ...phrases(lead, observations, hypotheses),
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
  const lastBad = world.dayStart - 35 * MINUTE;
  const peak = { affected: 14, observing, networks: 6 };
  const heading = title('resolver_elevated', name);
  const observations = [
    latencyTo(name, 22, 66, startMs, lastBad, peak),
    availability('dns', name, 8.8, 14 * 165, { from: startMs, to: lastBad }, peak),
    errorClasses([
      ['dns_timeout', 203],
      ['dns_servfail', 9],
    ]),
  ];
  const hypotheses = [networksHypothesis(name, 6, 19, 3), hypothesis('dns_timeouts')];
  const lead = incidentSummary(observations[0]!, { status: 'not_confirmed' });
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 1),
    title: heading.en,
    title_text: heading.text,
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
      ...phrases(lead, observations, hypotheses),
      confirmed_cause: null,
      explanation: [
        'Rule "latency against baseline": resolution time is above 2.5 times the 7 day baseline for 10 minutes.',
        'Rule "independent perspectives": the affected nodes are in 6 networks. The minimum is 3.',
        'Severity is moderate because less than half of the observing nodes are affected.',
      ],
    },
  };
}

/** The routing event behind the open routing incident. */
function pinnedOriginChange(prefix: string): Phrase {
  return originChange(64511, prefix, 64500, 18, 3, 'invalid');
}

function routingAnomaly(world: World): DemoIncident {
  const startMs = world.dayStart - ROUTING_STARTED_BEFORE_DAY_MS;
  const rng = rngFor(world.seed, 'incident', 'routing-anomaly');
  const prefix = '203.0.113.0/24';
  const heading = title('routing_change', prefix);
  const observations = [routingObservation(prefix, pinnedOriginChange(prefix), 64511, 64500, 18)];
  const hypotheses = [originChanged(prefix, 64500, 64511)];
  const lead = incidentSummary(observations[0]!, { status: 'not_confirmed' });
  const summary: IncidentSummary = {
    id: rng.uuid(),
    public_id: publicId(world.dayStart, 2),
    title: heading.en,
    title_text: heading.text,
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
      ...phrases(lead, observations, hypotheses),
      confirmed_cause: null,
      explanation: [
        'Rule "origin change": a prefix on the watchlist is seen with a new origin by more than 10 collector peers.',
        'The incident stays "suspected" because routing data alone does not show an effect on reachability.',
      ],
    },
  };
}

/** The generated texts of an incident in English and as keys. */
function phrases(lead: Phrase, observations: Phrase[], hypotheses: Phrase[]) {
  return {
    summary: lead.en,
    summary_text: lead.text,
    observations: observations.map((p) => p.en),
    observations_text: observations.map((p) => p.text),
    hypotheses: hypotheses.map((p) => p.en),
    hypotheses_text: hypotheses.map((p) => p.text),
  };
}

// ---------------------------------------------------------------------------
// Resolved incidents, one candidate per UTC day
// ---------------------------------------------------------------------------

interface Template {
  category: IncidentCategory;
  weight: number;
  /**
   * `rng` draws what the incident is about. Numbers that only appear in the generated texts come
   * from `extra`, so the incidents stay what they were before the texts had keys.
   */
  build: (rng: Rng, world: World, counts: Counts, extra: Rng) => Draft | null;
}

interface Counts {
  affected: number;
  observing: number;
  asns: number;
}

interface Window {
  from: number;
  to: number;
}

interface Draft {
  title: Phrase;
  impact: IncidentSummary['impact'];
  countries: string[];
  asns: number[];
  providers: string[];
  targetSlug: string | null;
  prefix: string | null;
  lat: number | null;
  lon: number | null;
  observations: (window: Window) => Phrase[];
  hypotheses: Phrase[];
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

function peakOf(counts: Counts) {
  return { affected: counts.affected, observing: counts.observing, networks: counts.asns };
}

/** The hypothesis on independent networks, with an invented number of observing networks. */
function spread(label: string, counts: Counts, extra: Rng): Phrase {
  return networksHypothesis(label, counts.asns, counts.asns + extra.int(0, counts.asns * 2), extra.int(1, 6));
}

const TEMPLATES: Template[] = [
  {
    category: 'isp_outage',
    weight: 20,
    build(rng, world, counts, extra) {
      const network = rng.pick(syntheticNetworks(world));
      const place = countryByCode(network.country);
      const label = `AS${network.asn} ${network.name}`;
      const share = extra.int(55, 95);
      const total = extra.int(400, 3000);
      const targets = extra.int(4, 12);
      const targetNetworks = extra.int(3, targets);
      return {
        title: title('isp_inside', label),
        impact: 'outage',
        countries: [network.country],
        asns: [network.asn],
        providers: [network.name],
        targetSlug: null,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observations: (w) => [
          availabilityNodes(label, share, total, targets, targetNetworks, w, { ...peakOf(counts), networks: 1 }),
        ],
        hypotheses: [limitedToAsn(label)],
        rule: `Rule "node loss in one network": the majority of the nodes of AS${network.asn} went silent within 2 minutes.`,
      };
    },
  },
  {
    category: 'elevated_latency',
    weight: 18,
    build(rng, world, counts, extra) {
      const target = pickTarget(rng, world, ['cloud', 'ixp', 'anchor']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const before = rng.int(18, 60);
      const place = countryByCode(country);
      const after = Math.round(before * rng.float(2.2, 3.6));
      const label = target.admin.name;
      return {
        title: title('latency', label),
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observations: (w) => [latencyTo(label, before, after, w.from, w.to, peakOf(counts))],
        hypotheses: [spread(label, counts, extra), hypothesis('latency_without_loss')],
        rule: 'Rule "latency against baseline": latency stayed above 2 times the 7 day baseline for 10 minutes.',
      };
    },
  },
  {
    category: 'packet_loss',
    weight: 14,
    build(rng, world, counts, extra) {
      const target = pickTarget(rng, world, ['cloud', 'ixp', 'cdn']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const place = countryByCode(country);
      const loss = rng.int(6, 28);
      const label = target.admin.name;
      const before = round(extra.float(0.1, 0.9), 1);
      return {
        title: title('loss', label),
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observations: (w) => [lossRose(label, before, loss, w.from, w.to, peakOf(counts))],
        hypotheses: [spread(label, counts, extra)],
        rule: 'Rule "loss against baseline": loss stayed above 5 % for 5 minutes in at least 3 networks.',
      };
    },
  },
  {
    category: 'dns_resolver_outage',
    weight: 10,
    build(rng, world, counts, extra) {
      const pool = world.targets.filter((target) => target.admin.host.endsWith('.example') && target.admin.category === 'dns_resolver');
      if (pool.length === 0) return null;
      const target = rng.pick(pool);
      const share = rng.int(12, 60);
      const label = target.admin.name;
      const total = extra.int(600, 4000);
      const failed = Math.round((total * share) / 100);
      const servfail = Math.round(failed * extra.float(0.65, 0.9));
      return {
        title: title('resolver_elevated', label),
        impact: 'degraded',
        countries: [],
        asns: target.admin.asn ? [target.admin.asn] : [],
        providers: [target.admin.name],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: null,
        lon: null,
        observations: (w) => [
          availability('dns', label, share, total, w, peakOf(counts)),
          errorClasses([
            ['dns_servfail', servfail],
            ['dns_timeout', failed - servfail],
          ]),
        ],
        hypotheses: [spread(label, counts, extra), hypothesis('dns_servfail')],
        rule: 'Rule "error share": more than 10 % failed queries for 5 minutes in at least 3 networks.',
      };
    },
  },
  {
    category: 'cloud_region_outage',
    weight: 10,
    build(rng, world, counts, extra) {
      const target = pickTarget(rng, world, ['cloud']);
      if (!target) return null;
      const label = target.admin.name;
      const share = extra.int(55, 95);
      const total = extra.int(400, 3000);
      return {
        title: title('unreachable', label),
        impact: 'outage',
        countries: target.admin.country ? [target.admin.country] : [],
        asns: target.admin.asn ? [target.admin.asn] : [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: target.admin.latitude,
        lon: target.admin.longitude,
        observations: (w) => [availability('tcp', label, share, total, w, peakOf(counts))],
        hypotheses: [spread(label, counts, extra)],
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
      const picked = rng.pick(networks);
      const to = picked.asn !== from.asn ? picked : (networks.find((network) => network.asn !== from.asn) ?? picked);
      const peers = rng.int(11, 36);
      const event = originChange(to.asn, prefix, from.asn, peers, 1 + (peers % 4), 'not_found');
      return {
        title: title('routing_change', prefix),
        impact: 'unknown',
        countries: [],
        asns: [from.asn, to.asn],
        providers: [],
        targetSlug: null,
        prefix,
        lat: null,
        lon: null,
        observations: () => [routingObservation(prefix, event, to.asn, from.asn, peers)],
        hypotheses: [originChanged(prefix, from.asn, to.asn)],
        rule: 'Rule "origin change": a watched prefix was seen with a new origin by more than 10 collector peers.',
      };
    },
  },
  {
    category: 'ipv6_connectivity',
    weight: 8,
    build(rng, world, counts, extra) {
      const network = rng.pick(syntheticNetworks(world));
      const place = countryByCode(network.country);
      const label = `AS${network.asn} ${network.name}`;
      const share = extra.int(40, 90);
      const total = extra.int(300, 2000);
      return {
        title: title('ipv6', label),
        impact: 'degraded',
        countries: [network.country],
        asns: [network.asn],
        providers: [network.name],
        targetSlug: null,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observations: (w) => [divergence('ping', label, 6, share, total, w)],
        hypotheses: [limitedToAsn(label), hypothesis('ipv6_only')],
        rule: 'Rule "IPv6 against IPv4": the success rate over IPv6 fell 30 points below IPv4 for 10 minutes.',
      };
    },
  },
  {
    category: 'cdn_degradation',
    weight: 5,
    build(rng, world, counts, extra) {
      const target = pickTarget(rng, world, ['cdn']);
      if (!target) return null;
      const country = pickCountry(rng, world);
      const place = countryByCode(country);
      const total = rng.int(400, 1800);
      const label = target.admin.name;
      const share = extra.int(12, 45);
      return {
        title: title('elevated', label),
        impact: 'degraded',
        countries: [country],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: place?.lat ?? null,
        lon: place?.lon ?? null,
        observations: (w) => [availability('http', label, share, total, w, peakOf(counts))],
        hypotheses: [spread(label, counts, extra)],
        rule: 'Rule "latency against baseline": response time stayed above 3 times the baseline for 10 minutes.',
      };
    },
  },
  {
    category: 'service_outage',
    weight: 5,
    build(rng, world, counts, extra) {
      const target = pickTarget(rng, world, ['service']);
      if (!target) return null;
      const label = target.admin.name;
      const share = extra.int(20, 60);
      const total = extra.int(400, 3000);
      const failed = Math.round((total * share) / 100);
      const statuses = Math.round(failed * extra.float(0.6, 0.9));
      return {
        title: title('elevated', label),
        impact: 'degraded',
        countries: [],
        asns: [],
        providers: target.admin.provider ? [target.admin.provider.name] : [],
        targetSlug: target.admin.slug,
        prefix: null,
        lat: null,
        lon: null,
        observations: (w) => [
          availability('http', label, share, total, w, peakOf(counts)),
          errorClasses([
            ['http_status', statuses],
            ['timeout', failed - statuses],
          ]),
        ],
        hypotheses: [spread(label, counts, extra)],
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
  const draft = template.build(rng, world, counts, rngFor(world.seed, 'incident-text', day));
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
    title: draft.title.en,
    title_text: draft.title.text,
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
  const observations = draft.observations({ from: startMs, to: endMs });
  const lead = incidentSummary(
    observations[0]!,
    falsePositive ? { status: 'false_positive' } : { status: 'resolved_at', at: endMs },
  );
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
      ...phrases(lead, observations, draft.hypotheses),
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
  // Demo data: an outage signal as IODA would report it for the network of the ISP outage.
  const network = world.outage.network;
  const signals: IncidentExternalSignal[] =
    incident.kind === 'isp_outage'
      ? [
          {
            source: 'IODA (Internet Outage Detection and Analysis)',
            source_id: 'ioda',
            signal_type: 'outage',
            scope_type: 'asn',
            scope_name: network.name,
            country: network.country,
            asn: network.asn,
            title: '',
            status: '',
            started_at: iso(startMs + 4 * MINUTE),
            ended_at: incident.endMs ? iso(incident.endMs) : null,
            // The network is invented, so there is no page at the source to link to.
            url: '',
            license: 'No published terms. API responses state: Copyright Georgia Tech Research Corporation, All Rights Reserved',
            license_url: 'https://ioda.inetintel.cc.gatech.edu/',
            attribution: 'Outage signals from IODA, Georgia Tech Internet Intelligence Lab (https://ioda.inetintel.cc.gatech.edu/)',
          },
        ]
      : [];
  return {
    ...summary,
    summary: text.summary,
    summary_text: text.summary_text,
    detected_at: iso(startMs + 3 * MINUTE),
    confirmed_at: confirmed ? iso(startMs + 40 * MINUTE) : null,
    analysis: {
      observations: text.observations,
      hypotheses: text.hypotheses,
      confirmed_cause: text.confirmed_cause,
      explanation: text.explanation,
      observations_text: text.observations_text,
      hypotheses_text: text.hypotheses_text,
    },
    timeline: timeline(incident, now),
    evidence: evidence(incident),
    entities,
    charts: charts(incident, now),
    external_status: external,
    external_signals: signals,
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
  const collectors = 1 + (peers % 4);
  let text: Phrase;
  let severity: Severity = 'informational';
  let suspected = false;
  let carrying = peers;
  let rpki: RoutingEventSummary['rpki'] = rng.weighted(['valid', 'not_found', 'unknown'] as const, (entry) =>
    entry === 'valid' ? 55 : entry === 'not_found' ? 35 : 10,
  );
  switch (kind) {
    case 'origin_change':
      severity = 'minor';
      suspected = true;
      rpki = rng.chance(0.5) ? 'invalid' : 'not_found';
      text = originChange(origin.asn, prefix ?? '', other.asn, peers, collectors, rpki);
      break;
    case 'mass_withdrawal':
      text = massWithdrawalOrigin(count, origin.asn, 4, count + Math.ceil(count / 4), 3, collectors);
      severity = count > 120 ? 'moderate' : 'minor';
      suspected = true;
      rpki = 'unknown';
      break;
    case 'leak_suspected':
      text = leakSuspected(prefix ?? '', origin.asn, other.asn, 64496, Math.max(3, Math.round(peers / 3)), collectors);
      severity = 'minor';
      suspected = true;
      break;
    case 'rpki_invalid':
      text = rpkiInvalid(prefix ?? '', origin.asn, other.asn, peers, collectors);
      severity = 'minor';
      suspected = true;
      rpki = 'invalid';
      break;
    case 'visibility_loss':
      carrying = Math.min(peers, 18);
      text = visibilityLost(prefix ?? '', carrying, COLLECTOR_PEERS, 50, 10);
      severity = 'minor';
      break;
    case 'new_prefix':
      text = newPrefix(origin.asn, prefix ?? '', peers);
      break;
    case 'instability':
      text = instability(prefix ?? '', count, peers, 10, Math.max(1, Math.round(count / 12)));
      break;
    case 'path_change':
      text = pathChange(prefix ?? '', other.asn, peers);
      break;
  }
  return {
    at: iso(at),
    kind,
    prefix,
    origin_asn: origin.asn,
    origin_name: origin.name,
    previous_origin_asn: kind === 'origin_change' ? other.asn : null,
    summary: text.en,
    summary_text: text.text,
    severity,
    suspected,
    rpki,
    country: origin.country,
    peers_seen: carrying,
  };
}

/** The summary of a withdrawal of prefixes of one network, as the routing observatory writes it. */
export function withdrawalOf(asn: number, prefixes: number, known: number): Pick<RoutingEventSummary, 'summary' | 'summary_text'> {
  const text = massWithdrawalOrigin(prefixes, asn, 2, known, 3, 4);
  return { summary: text.en, summary_text: text.text };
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
    summary: pinnedOriginChange(incident.prefix).en,
    summary_text: pinnedOriginChange(incident.prefix).text,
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
