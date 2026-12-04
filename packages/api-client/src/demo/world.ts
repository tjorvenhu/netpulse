/**
 * The synthetic world of the demo: networks, nodes, targets, plans. Built once per seed and UTC
 * day and kept at module level, so the server, the browser and every request see the same
 * world. Incidents (incidents.ts) and the community (community.ts) are built on top of it.
 */

import type {
  AdminNode,
  AdminTarget,
  MeasurementPlan,
  MeasurementType,
  NetworkType,
  NodeHealth,
  NodeStatus,
  ObservedState,
  Ownership,
  TargetCategory,
  TargetStatus,
  TrustLevel,
} from '../types';
import type { SavedView } from '../types-additions';
import {
  AGENT_VERSIONS,
  DEGRADED_RESOLVER_SLUG,
  MISSING_NETWORKS,
  NETWORK_ROOTS,
  NETWORK_SUFFIXES,
  REAL_NETWORKS,
  staticTargetSeeds,
  TAGS_BY_TYPE,
  type NetworkRow,
  type TargetSeed,
} from './catalog';
import { buildCommunity } from './community';
import { COUNTRIES, countryByCode, rirFor, type GeoCountry, type GeoLocation } from './geo';
import { buildIncidents, OUTAGE_STARTED_BEFORE_DAY_MS } from './incidents';
import type { DemoNetwork, DemoTarget, NodeClock, Outage, World } from './model';
import { clamp, createRng, DAY, HOUR, iso, MINUTE, pad, rngFor, round, type Rng } from './rng';

export const NODE_TOTAL = 5000;
const NETWORK_TARGET = 600;
const ANCHOR_TOTAL = 60;

const REPORTING: ReadonlySet<NodeStatus> = new Set<NodeStatus>([
  'online',
  'degraded',
  'updating',
  'maintenance',
  'quarantined',
  'pending',
]);

/** True while the agent of a node in this status still sends heartbeats. */
export function isReporting(status: NodeStatus): boolean {
  return REPORTING.has(status);
}

export function emptyLive(): AdminNode['live'] {
  return {
    uptime_sec: null,
    measurements_per_min: null,
    error_rate: null,
    cpu_percent: null,
    memory_rss_mb: null,
    traffic_bytes_day: null,
    queue_results: null,
    clock_offset_ms: null,
    assignments: 0,
  };
}

// ---------------------------------------------------------------------------
// Memo
// ---------------------------------------------------------------------------

const worlds = new Map<string, World>();

export function getWorld(seed: number, now: number): World {
  const day = Math.floor(now / DAY);
  const key = `${seed}:${day}`;
  let world = worlds.get(key);
  if (!world) {
    world = buildWorld(seed, day);
    worlds.set(key, world);
    // A session that crosses midnight UTC or a test with several clocks: keep a few, drop the oldest.
    while (worlds.size > 4) {
      const oldest = worlds.keys().next().value;
      if (oldest === undefined) break;
      worlds.delete(oldest);
    }
  }
  return world;
}

/** Forgets every built world, including what requests changed in it. For tests. */
export function resetDemoWorlds(): void {
  worlds.clear();
}

function positiveMod(value: number, modulus: number): number {
  return ((value % modulus) + modulus) % modulus;
}

/**
 * Moves the heartbeat and result timestamps of reporting nodes to the given clock. A pure
 * function of node and time: a node reports every `interval` ms at its own offset.
 */
export function syncWorld(world: World, now: number): void {
  const sec = Math.floor(now / 1000);
  if (sec === world.syncedSec) return;
  world.syncedSec = sec;
  for (let i = 0; i < world.nodes.length; i += 1) {
    const node = world.nodes[i];
    const clock = world.clocks[i];
    if (!node || !clock) continue;
    if (!isReporting(node.status)) {
      clock.beat = undefined;
      clock.result = undefined;
      continue;
    }
    // Formatting 10,000 timestamps per request is what costs time here. Most have not moved.
    const beat = now - positiveMod(now - clock.phase, clock.interval);
    if (beat !== clock.beat) {
      clock.beat = beat;
      node.last_heartbeat_at = iso(beat);
    }
    if (node.live.measurements_per_min === null) continue;
    const result = now - positiveMod(now - clock.phase * 3, 15_000);
    if (result !== clock.result) {
      clock.result = result;
      node.last_result_at = iso(result);
    }
  }
}

export function touch(world: World): void {
  world.revision += 1;
}

export function nextId(world: World, prefix: string): string {
  world.counter += 1;
  return `${prefix}-${rngFor(world.seed, prefix, world.counter).hex(12)}`;
}

// ---------------------------------------------------------------------------
// Networks
// ---------------------------------------------------------------------------

function allocate(weights: number[], total: number): number[] {
  const sum = weights.reduce((a, b) => a + b, 0);
  const raw = weights.map((weight) => (weight / sum) * total);
  const out = raw.map((value) => Math.max(1, Math.floor(value)));
  let rest = total - out.reduce((a, b) => a + b, 0);
  const order = raw
    .map((value, index) => ({ index, frac: value - Math.floor(value) }))
    .sort((a, b) => b.frac - a.frac || a.index - b.index);
  for (let k = 0; rest > 0; k += 1, rest -= 1) {
    const entry = order[k % order.length];
    if (entry) out[entry.index] = (out[entry.index] ?? 0) + 1;
  }
  while (rest < 0) {
    let big = 0;
    for (let i = 1; i < out.length; i += 1) if ((out[i] ?? 0) > (out[big] ?? 0)) big = i;
    out[big] = (out[big] ?? 1) - 1;
    rest += 1;
  }
  return out;
}

function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

function toNetwork(row: NetworkRow, rng: Rng, real: boolean, weight: number): DemoNetwork {
  const [asn, name, org, country, type] = row;
  const continent = countryByCode(country)?.continent ?? 'EU';
  const v4 = real ? rng.int(300, 6000) : rng.int(2, 60);
  return {
    asn,
    name,
    org_name: org,
    country,
    network_type: type,
    real,
    website: real ? '' : `https://www.${slugify(name)}.example`,
    rir: rirFor(continent),
    prefixes_v4: v4,
    prefixes_v6: Math.max(1, Math.round(v4 / rng.int(6, 14))),
    weight,
  };
}

const SYNTHETIC_TYPES: [NetworkType, number][] = [
  ['RES', 45],
  ['DC', 25],
  ['MOB', 12],
  ['ENT', 12],
  ['EDU', 6],
];

const LEGAL_FORMS = ['Ltd.', 'GmbH', 'S.A.', 'B.V.', 'Inc.', 'AS', 'Oy', 'S.r.l.'];

function buildNetworks(
  rng: Rng,
  countries: GeoCountry[],
  counts: number[],
): Map<string, DemoNetwork[]> {
  const realByCountry = new Map<string, NetworkRow[]>();
  for (const row of REAL_NETWORKS) {
    const list = realByCountry.get(row[3]) ?? [];
    list.push(row);
    realByCountry.set(row[3], list);
  }
  const rawSum = counts.reduce((sum, count) => sum + count ** 0.62, 0);
  const factor = NETWORK_TARGET / rawSum;
  const used = new Set<string>(REAL_NETWORKS.map((row) => row[1]));
  let nextAsn = 64512;
  const out = new Map<string, DemoNetwork[]>();

  countries.forEach((country, index) => {
    const nodes = counts[index] ?? 1;
    const reals = realByCountry.get(country.code) ?? [];
    const wanted = clamp(Math.round(factor * nodes ** 0.62), Math.max(1, reals.length), nodes);
    const list: DemoNetwork[] = [];
    for (let rank = 0; rank < wanted; rank += 1) {
      const weight = 1 / (rank + 1) ** 0.85;
      const real = reals[rank];
      if (real) {
        list.push(toNetwork(real, rng, true, weight));
        continue;
      }
      const type = rng.weighted(SYNTHETIC_TYPES, (entry) => entry[1])[0];
      let name = '';
      for (let attempt = 0; attempt < 40 && (name === '' || used.has(name)); attempt += 1) {
        name = `${rng.pick(NETWORK_ROOTS)} ${rng.pick(NETWORK_SUFFIXES[type])}`;
      }
      if (used.has(name)) name = `${name} ${country.code}`;
      used.add(name);
      const org = `${name} ${rng.pick(LEGAL_FORMS)}`;
      list.push(toNetwork([nextAsn, name, org, country.code, type], rng, false, weight));
      nextAsn += 1;
    }
    out.set(country.code, list);
  });
  return out;
}

// ---------------------------------------------------------------------------
// Nodes
// ---------------------------------------------------------------------------

const STATUS_WEIGHTS: [NodeStatus, number][] = [
  ['online', 852],
  ['degraded', 38],
  ['offline', 50],
  ['maintenance', 10],
  ['updating', 8],
  ['pending', 12],
  ['quarantined', 8],
  ['revoked', 6],
  ['retired', 16],
];

// prettier-ignore
const OWNERSHIP_BY_TYPE: Record<NetworkType, [Ownership, number][]> = {
  DC: [['platform', 45], ['enterprise', 35], ['community', 20]],
  RES: [['community', 50], ['enterprise', 20], ['platform', 30]],
  MOB: [['community', 40], ['enterprise', 25], ['platform', 35]],
  ENT: [['enterprise', 75], ['community', 15], ['platform', 10]],
  EDU: [['community', 35], ['enterprise', 35], ['platform', 30]],
  UNK: [['community', 60], ['enterprise', 40]],
};

const IPV6_SHARE: Record<NetworkType, number> = {
  DC: 0.82,
  RES: 0.56,
  MOB: 0.72,
  ENT: 0.4,
  EDU: 0.78,
  UNK: 0.3,
};

const SYSTEMS: [os: string, family: string, weight: number][] = [
  ['Debian 12', 'linux', 38],
  ['Ubuntu 24.04', 'linux', 30],
  ['Alpine 3.21', 'linux', 10],
  ['Raspberry Pi OS 12', 'linux', 11],
  ['Fedora 42', 'linux', 4],
  ['OpenWrt 24.10', 'linux', 4],
  ['FreeBSD 14.2', 'freebsd', 3],
];

const ORG_KINDS = ['Labs', 'Systems', 'Logistics', 'Media', 'Energy', 'Retail', 'Research', 'Mobility'];

const DEGRADED_REASONS: [reason: string, health: NodeHealth][] = [
  ['Error rate is above 20 % over the last hour.', 'measurements_failing'],
  ['CPU load stayed above 90 % for 15 minutes.', 'overloaded'],
  ['The reported plan is 2 versions behind the current plan.', 'stale_config'],
  ['Heartbeats arrive, results are 12 minutes late.', 'measurements_failing'],
];

const V4_RANGES = ['192.0.2', '198.51.100', '203.0.113'];

interface NodeDraft {
  node: AdminNode;
  clock: NodeClock;
}

export function buildLive(rng: Rng, status: NodeStatus, profile: string): AdminNode['live'] {
  if (!isReporting(status)) return emptyLive();
  const uptime = Math.round(600 + rng.next() ** 2 * 60 * 86_400);
  const cpuBase = profile === 'anchor' ? rng.float(4, 28) : rng.float(0.4, 14);
  const idle: AdminNode['live'] = {
    ...emptyLive(),
    uptime_sec: uptime,
    cpu_percent: rng.chance(0.03) ? null : round(cpuBase, 1),
    memory_rss_mb: rng.chance(0.02) ? null : round(rng.float(18, 96), 1),
    clock_offset_ms: rng.chance(0.04) ? null : round(rng.normal(0, 9), 1),
    queue_results: 0,
  };
  if (status === 'maintenance' || status === 'updating' || status === 'pending') return idle;
  const perMin =
    profile === 'anchor' ? rng.int(60, 140) : profile === 'light' ? rng.int(2, 8) : rng.int(8, 40);
  const degraded = status === 'degraded';
  return {
    ...idle,
    measurements_per_min: perMin,
    error_rate: round(degraded ? rng.float(0.18, 0.55) : rng.next() ** 3 * 0.05, 4),
    cpu_percent: idle.cpu_percent === null ? null : degraded ? round(rng.float(40, 97), 1) : idle.cpu_percent,
    traffic_bytes_day: rng.chance(0.02) ? null : perMin * 1440 * rng.int(700, 1300),
    queue_results: degraded ? rng.int(40, 900) : rng.int(0, 18),
    assignments: Math.round(perMin * rng.float(1.2, 2.2)),
  };
}

function buildNodes(
  rng: Rng,
  dayStart: number,
  countries: GeoCountry[],
  counts: number[],
  networksByCountry: Map<string, DemoNetwork[]>,
): NodeDraft[] {
  const drafts: NodeDraft[] = [];
  const sequences = new Map<string, number>();
  const orgs = Array.from({ length: 40 }, () => ({
    id: rng.uuid(),
    label: `${rng.pick(NETWORK_ROOTS)} ${rng.pick(ORG_KINDS)}`,
  }));
  let serial = 0;

  countries.forEach((country, countryIndex) => {
    const total = counts[countryIndex] ?? 1;
    const networks = networksByCountry.get(country.code) ?? [];
    for (let n = 0; n < total; n += 1) {
      // Every network gets one node first, so no network of the world is empty.
      const network = networks[n] ?? rng.weighted(networks, (entry) => entry.weight);
      const location: GeoLocation = rng.weighted(
        country.locations,
        (entry) => 1 / (country.locations.indexOf(entry) + 1) ** 0.6,
      );
      const type: NetworkType = rng.chance(0.02) ? 'UNK' : network.network_type;
      const ownership = rng.weighted(OWNERSHIP_BY_TYPE[type], (entry) => entry[1])[0];
      const status = rng.weighted(STATUS_WEIGHTS, (entry) => entry[1])[0];
      const key = `${country.code}-${location.code}-${type}`;
      const sequence = (sequences.get(key) ?? 0) + 1;
      sequences.set(key, sequence);

      const system = rng.weighted(SYSTEMS, (entry) => entry[2]);
      const arch = system[0].startsWith('Raspberry')
        ? 'arm64'
        : rng.weighted(['amd64', 'arm64', 'armv7'], (entry) => (entry === 'amd64' ? 72 : entry === 'arm64' ? 23 : 5));
      const profile = type === 'DC' ? 'standard' : rng.chance(0.25) ? 'light' : 'standard';
      const version = rng.weighted(AGENT_VERSIONS, (entry) => entry.weight).version;
      const hasV6 = rng.chance(IPV6_SHARE[type]);
      const hasV4 = hasV6 ? rng.chance(0.985) : true;

      let trustLevel: TrustLevel = rng.chance(0.88) ? 'trusted' : 'reduced';
      let health: NodeHealth = 'ok';
      let reason = '';
      let heartbeat: string | null = null;
      const registeredDays = status === 'pending' ? rng.int(0, 3) : rng.int(8, 720);
      switch (status) {
        case 'online': {
          const roll = rng.next();
          if (roll > 0.99) health = 'suspicious';
          else if (roll > 0.97) health = 'stale_config';
          else if (roll > 0.95) health = 'overloaded';
          else if (roll > 0.93) health = 'measurements_failing';
          break;
        }
        case 'degraded': {
          const pick = rng.pick(DEGRADED_REASONS);
          reason = pick[0];
          health = pick[1];
          break;
        }
        case 'offline': {
          const hours = Math.round(1 + rng.next() ** 2 * 480);
          reason = hours >= 48 ? `No heartbeat for ${Math.round(hours / 24)} days.` : `No heartbeat for ${hours} hours.`;
          heartbeat = iso(dayStart - hours * HOUR - rng.int(0, 59) * MINUTE);
          health = 'unknown';
          break;
        }
        case 'maintenance':
          reason = 'Maintenance was set by the owner.';
          break;
        case 'updating':
          reason = `The agent is updating from ${version} to ${AGENT_VERSIONS[0]?.version ?? version}.`;
          break;
        case 'pending':
          reason = 'The node waits for approval.';
          trustLevel = 'pending';
          health = 'unknown';
          break;
        case 'quarantined':
          reason = `Results deviate from ${rng.int(4, 9)} other nodes in the same network.`;
          trustLevel = 'quarantined';
          health = 'suspicious';
          break;
        case 'revoked':
          reason = 'The identity was revoked by an operator.';
          trustLevel = 'revoked';
          health = 'unknown';
          heartbeat = iso(dayStart - rng.int(5, 200) * DAY);
          break;
        case 'retired':
          reason = 'The node was retired by its owner.';
          health = 'unknown';
          heartbeat = iso(dayStart - rng.int(5, 200) * DAY);
          break;
      }
      const trustScore =
        trustLevel === 'trusted'
          ? rng.int(70, 99)
          : trustLevel === 'reduced'
            ? rng.int(40, 69)
            : trustLevel === 'quarantined'
              ? rng.int(10, 39)
              : trustLevel === 'pending'
                ? 50
                : 0;

      const live = buildLive(rng, status, profile);
      const tagCount = rng.weighted([0, 1, 2, 3], (entry) => [45, 30, 18, 7][entry] ?? 1);
      // A tag says something about the line of the node, so it has to fit the network type.
      const tagPool = TAGS_BY_TYPE[type].filter((tag) => hasV6 || tag !== 'dual-stack');
      const tags: string[] = [];
      while (tags.length < tagCount) {
        const tag = rng.pick(tagPool);
        if (!tags.includes(tag)) tags.push(tag);
      }

      const interval = rng.int(30, 60) * 1000;
      const node: AdminNode = {
        id: rng.uuid(),
        name: `${key}-${pad(sequence, 3)}`,
        display_name: rng.chance(0.22) ? `${rng.pick(tagPool)}-${location.code.toLowerCase()}-${rng.int(1, 99)}` : '',
        public_id: `np-${rng.hex(10)}`,
        status,
        status_reason: reason,
        health,
        ownership,
        owner: ownership === 'enterprise' ? rng.pick(orgs) : null,
        role: 'probe',
        trust_level: trustLevel,
        trust_score: trustScore,
        tags,
        country: country.code,
        continent: country.continent,
        region_code: `${country.code}-${location.code}`,
        region_name: location.city,
        city: location.city,
        latitude: round(location.lat + rng.float(-0.45, 0.45), 4),
        longitude: round(location.lon + rng.float(-0.45, 0.45), 4),
        geo_confidence: round(rng.float(0.55, 0.98), 2),
        geo_source: rng.weighted(['geoip', 'operator', 'latency'], (entry) => (entry === 'geoip' ? 80 : entry === 'operator' ? 15 : 5)),
        network_type: type,
        asn: network.asn,
        as_name: network.name,
        isp: network.org_name,
        ipv4: hasV4 ? `${V4_RANGES[serial % 3] ?? V4_RANGES[0]}.${1 + (Math.floor(serial / 3) % 254)}` : null,
        ipv6: hasV6 ? `2001:db8:${(network.asn % 65536).toString(16)}:${serial.toString(16)}::1` : null,
        has_ipv4: hasV4,
        has_ipv6: hasV6,
        agent_version: version,
        agent_os: system[0],
        agent_os_family: system[1],
        agent_arch: arch,
        agent_runtime: rng.weighted(['docker', 'binary', 'podman'], (entry) => (entry === 'docker' ? 74 : entry === 'binary' ? 21 : 5)),
        agent_channel: rng.chance(0.9) ? 'stable' : 'beta',
        profile,
        paused: status === 'online' && rng.chance(0.015),
        plan_in_sync: health === 'stale_config' ? false : rng.chance(0.97),
        registered_at: iso(dayStart - registeredDays * DAY - rng.int(0, 86_399) * 1000),
        last_heartbeat_at: heartbeat,
        last_result_at: heartbeat && status !== 'pending' ? iso(Date.parse(heartbeat) - rng.int(5, 600) * 1000) : null,
        online_since:
          status === 'online' || status === 'degraded'
            ? iso(dayStart - Math.min(live.uptime_sec ?? 0, registeredDays * 86_400) * 1000)
            : null,
        live,
      };
      drafts.push({ node, clock: { interval, phase: rng.int(0, interval - 1), live: { ...live } } });
      serial += 1;
    }
  });
  return drafts;
}

/**
 * Picks the four nodes of the demo web user: the only node in Mongolia, two nodes in Germany
 * (one of them degraded) and one in a Dutch data center.
 */
function reserveDemoNodes(rng: Rng, dayStart: number, drafts: NodeDraft[]): string[] {
  const chosen: NodeDraft[] = [];
  const take = (match: (node: AdminNode) => boolean): NodeDraft | undefined => {
    const found = drafts.find((draft) => !chosen.includes(draft) && match(draft.node));
    if (found) chosen.push(found);
    return found;
  };
  const usable = (node: AdminNode) => node.ownership === 'community' && node.status === 'online';

  const first = take((node) => node.country === 'MN');
  if (first) {
    const live = buildLive(rng, 'online', 'standard');
    Object.assign(first.node, {
      ownership: 'community',
      owner: null,
      status: 'online',
      status_reason: '',
      health: 'ok',
      trust_level: 'trusted',
      trust_score: 91,
      paused: false,
      plan_in_sync: true,
      profile: 'standard',
      has_ipv6: true,
      ipv6: first.node.ipv6 ?? '2001:db8:4d4e:1::1',
      registered_at: iso(dayStart - 212 * DAY - 7 * HOUR),
      online_since: iso(dayStart - 19 * DAY),
      live,
    } satisfies Partial<AdminNode>);
    first.clock.live = { ...live };
  }
  if (!take((node) => usable(node) && node.country === 'DE' && node.network_type === 'RES' && node.has_ipv6)) {
    take(usable);
  }
  if (!take((node) => usable(node) && node.country === 'NL' && node.network_type === 'DC')) take(usable);
  const last =
    take((node) => node.ownership === 'community' && node.status === 'degraded' && node.country === 'DE') ??
    take((node) => node.ownership === 'community' && node.status === 'degraded') ??
    take(usable);
  if (last) last.node.health = last.node.health === 'ok' ? 'measurements_failing' : last.node.health;
  return chosen.map((draft) => draft.node.id);
}

/** Marks platform nodes in data centers as anchors, spread over as many locations as possible. */
function chooseAnchors(rng: Rng, drafts: NodeDraft[], reserved: ReadonlySet<string>): void {
  const seen = new Map<string, number>();
  const candidates = drafts
    .filter(({ node }) => node.ownership === 'platform' && node.network_type === 'DC' && node.status === 'online')
    .map((draft) => ({ draft, order: rng.next() }))
    .sort((a, b) => a.order - b.order);
  const ranked = candidates
    .map((entry) => {
      const used = seen.get(entry.draft.node.region_code) ?? 0;
      seen.set(entry.draft.node.region_code, used + 1);
      return { ...entry, used };
    })
    .sort((a, b) => a.used - b.used || a.order - b.order);
  for (const { draft } of ranked.slice(0, ANCHOR_TOTAL - 4)) markAnchor(rng, draft);
  const community = drafts.filter(
    ({ node }) =>
      node.ownership === 'community' &&
      node.network_type === 'DC' &&
      node.status === 'online' &&
      !reserved.has(node.id),
  );
  for (let i = 0; i < 4 && community.length > 0; i += 1) {
    const index = rng.int(0, community.length - 1);
    const [draft] = community.splice(index, 1);
    if (draft) markAnchor(rng, draft);
  }
}

function markAnchor(rng: Rng, draft: NodeDraft): void {
  const perMin = rng.int(60, 140);
  draft.node.role = 'anchor';
  draft.node.profile = 'anchor';
  draft.node.trust_level = 'trusted';
  draft.node.trust_score = rng.int(90, 99);
  draft.node.live.measurements_per_min = perMin;
  draft.node.live.assignments = Math.round(perMin * 1.8);
  draft.node.live.traffic_bytes_day = perMin * 1440 * 1100;
  draft.clock.live = { ...draft.node.live };
}

/** The open ISP outage: most nodes of one invented residential network stopped reporting. */
function applyOutage(rng: Rng, dayStart: number, drafts: NodeDraft[], networks: DemoNetwork[]): Outage {
  const perNetwork = new Map<number, NodeDraft[]>();
  for (const draft of drafts) {
    if (draft.node.asn === null) continue;
    const list = perNetwork.get(draft.node.asn) ?? [];
    list.push(draft);
    perNetwork.set(draft.node.asn, list);
  }
  const size = (network: DemoNetwork) => perNetwork.get(network.asn)?.length ?? 0;
  const pool = networks.filter((network) => !network.real && network.network_type === 'RES');
  const preferred = pool.filter((network) => network.country === 'PL');
  const network = [...(preferred.length > 0 ? preferred : pool.length > 0 ? pool : networks)].sort(
    (a, b) => size(b) - size(a) || a.asn - b.asn,
  )[0];
  if (!network) throw new Error('the demo world has no network');

  const startMs = dayStart - OUTAGE_STARTED_BEFORE_DAY_MS;
  const members = (perNetwork.get(network.asn) ?? []).filter(({ node }) => isReporting(node.status));
  const total = perNetwork.get(network.asn)?.length ?? 0;
  const affected: string[] = [];
  members.forEach((draft, index) => {
    // Every fourth node keeps reporting: it reaches the controller through another uplink.
    if (index % 4 === 3) return;
    const lastSeen = startMs - rng.int(0, 50) * 1000;
    draft.node.status = 'offline';
    draft.node.health = 'unknown';
    draft.node.status_reason = 'No heartbeat for 3 hours.';
    draft.node.last_heartbeat_at = iso(lastSeen);
    draft.node.last_result_at = iso(lastSeen - rng.int(2, 20) * 1000);
    draft.node.online_since = null;
    draft.node.paused = false;
    draft.node.live = emptyLive();
    affected.push(draft.node.id);
  });
  return { network, affected, total, startMs };
}

// ---------------------------------------------------------------------------
// Targets
// ---------------------------------------------------------------------------

const PORTS: Partial<Record<MeasurementType, number[]>> = {
  dns: [53],
  http: [80, 443],
  tls: [443],
  tcp: [443],
  ntp: [123],
  quic: [443],
};

const LATENCY_RANGE: Record<TargetCategory, [number, number]> = {
  dns_resolver: [11, 28],
  dns_root: [18, 58],
  dns_tld: [22, 70],
  dns_authoritative: [25, 80],
  cloud: [38, 140],
  cdn: [9, 30],
  ixp: [28, 120],
  isp: [30, 100],
  service: [35, 160],
  anchor: [30, 150],
  ntp: [18, 90],
  reference: [20, 60],
  test: [20, 60],
  throughput: [20, 60],
};

const SOURCES: Record<string, { id: string; name: string; url: string; license: string }> = {
  iana: { id: 'iana-root-zone', name: 'IANA root zone database', url: 'https://www.iana.org/domains/root', license: 'Public domain' },
  peeringdb: { id: 'peeringdb', name: 'PeeringDB', url: 'https://www.peeringdb.com', license: 'PeeringDB acceptable use policy' },
  providers: { id: 'provider-docs', name: 'Provider documentation', url: 'https://docs.netpulse.example/sources/providers', license: 'Public documentation' },
};

function sourceFor(category: TargetCategory): AdminTarget['source'] {
  if (category === 'dns_root' || category === 'dns_tld') return SOURCES.iana ?? null;
  if (category === 'ixp' || category === 'isp') return SOURCES.peeringdb ?? null;
  if (category === 'cloud') return SOURCES.providers ?? null;
  return null;
}

function buildTarget(
  seed: number,
  dayStart: number,
  spec: TargetSeed,
  status: TargetStatus,
  enabled: boolean,
  asnsOnline: number,
): DemoTarget {
  const rng = rngFor(seed, 'target', spec.slug);
  const observed = status === 'approved' && enabled;
  const [low, high] = LATENCY_RANGE[spec.category];
  const latency = round(rng.float(low, high), 1);
  const nodes = observed ? rng.int(40, 420) : 0;
  const asns = Math.min(asnsOnline, Math.round(nodes * rng.float(0.3, 0.6)));
  const success = round(rng.float(0.985, 0.9996), 4);
  const pings = spec.protocols.includes('ping');
  const ports = [...new Set(spec.protocols.flatMap((protocol) => PORTS[protocol] ?? []))].sort((a, b) => a - b);
  const interval = spec.category === 'dns_resolver' || spec.category === 'dns_root' ? 60 : 300;
  const createdDays = rng.int(20, 600);
  const source = sourceFor(spec.category);
  const provider = spec.provider
    ? { id: rngFor(seed, 'provider', spec.provider).uuid(), name: spec.provider }
    : null;
  const entityKind = spec.category === 'ixp' ? 'ixp' : spec.category === 'cloud' ? 'cloud_region' : null;

  const admin: AdminTarget = {
    id: rng.uuid(),
    slug: spec.slug,
    name: spec.name,
    category: spec.category,
    host: spec.host,
    ip_version: spec.ipVersion,
    provider,
    entity: entityKind ? { id: rng.uuid(), name: spec.name, kind: entityKind } : null,
    asn: spec.asn,
    country: spec.country,
    city: spec.city,
    latitude: spec.lat,
    longitude: spec.lon,
    scope: spec.anycast ? 'global' : spec.category === 'cloud' ? 'continental' : spec.category === 'isp' ? 'local' : 'regional',
    anycast: spec.anycast,
    is_anchor: spec.category === 'anchor',
    protocols: spec.protocols,
    ports,
    measurement_config: Object.fromEntries(
      spec.protocols.map((protocol) => [protocol, { interval_sec: protocol === 'traceroute' ? 900 : interval }]),
    ),
    priority: spec.category === 'dns_root' || spec.category === 'dns_resolver' ? 8 : rng.int(3, 7),
    max_requests_per_min: spec.anycast ? 600 : rng.pick([60, 120, 240]),
    max_nodes: spec.anycast ? 500 : rng.pick([100, 200, 300]),
    min_nodes: spec.category === 'isp' ? 5 : 20,
    status,
    // One of the approval bases of the API. The note says what the basis rests on.
    approval_basis:
      status === 'pending_review'
        ? ''
        : spec.category === 'anchor'
          ? 'own_infrastructure'
          : spec.category === 'isp'
            ? 'explicit_permission'
            : 'public_service',
    approval_note:
      status === 'rejected'
        ? 'The operator asked for at most 1 request per hour, below the minimum of a plan.'
        : status === 'pending_review'
          ? ''
          : spec.category === 'anchor'
            ? 'Operated by the platform.'
            : spec.category === 'isp'
              ? 'Consent of the operator is on file.'
              : 'Public infrastructure that is operated for general use.',
    source,
    source_url: source?.url ?? '',
    enabled,
    last_validated_at: status === 'pending_review' ? null : iso(dayStart - rng.int(1, 71) * HOUR),
    validation_status: status === 'pending_review' ? 'unknown' : 'ok',
    validation_detail: '',
    tags: spec.anycast ? ['anycast'] : [],
    created_at: iso(dayStart - createdDays * DAY - rng.int(0, 86_399) * 1000),
    updated_at: iso(dayStart - rng.int(0, Math.min(createdDays, 30)) * DAY - rng.int(0, 86_399) * 1000),
    live: {
      nodes_assigned: observed ? nodes + rng.int(0, 6) : 0,
      requests_per_min: observed ? Math.round((nodes * 60) / interval) : 0,
      success_rate_1h: observed ? success : null,
      median_latency_ms: observed ? latency : null,
    },
  };
  return {
    admin,
    description: spec.description,
    operator: spec.provider,
    state: observed ? 'operational' : 'unknown',
    nodes,
    asns,
    latency: observed ? latency : null,
    p95: observed && !rng.chance(0.06) ? round(latency * rng.float(2.2, 3.4), 1) : null,
    success: observed ? success : null,
    successChange: observed && !rng.chance(0.08) ? round(rng.normal(0, 0.12), 2) : null,
    loss: observed && pings ? round(rng.next() ** 2 * 1.4, 2) : null,
    measurements: observed ? nodes * rng.int(600, 2400) : 0,
  };
}

function setState(target: DemoTarget, state: ObservedState, nodes: number, asns: number): void {
  target.state = state;
  target.nodes = nodes;
  target.asns = asns;
  target.admin.live.nodes_assigned = nodes;
  if (state === 'unknown' || state === 'insufficient_data') {
    target.latency = null;
    target.p95 = null;
    target.success = null;
    target.successChange = null;
    target.loss = null;
    target.measurements = nodes * 40;
    target.admin.live.success_rate_1h = null;
    target.admin.live.median_latency_ms = null;
  }
}

function buildTargets(
  seed: number,
  dayStart: number,
  nodes: AdminNode[],
  networks: DemoNetwork[],
  asnsOnline: number,
): DemoTarget[] {
  const rng = rngFor(seed, 'targets');
  const targets = staticTargetSeeds().map((spec) => buildTarget(seed, dayStart, spec, 'approved', true, asnsOnline));

  const anchorsSeen = new Set<string>();
  for (const node of nodes) {
    if (anchorsSeen.size >= 12) break;
    if (node.role !== 'anchor' || node.ownership !== 'platform' || anchorsSeen.has(node.region_code)) continue;
    anchorsSeen.add(node.region_code);
    const location = node.region_code.toLowerCase();
    const place = countryByCode(node.country ?? '')?.locations.find((entry) => entry.city === node.city);
    targets.push(
      buildTarget(
        seed,
        dayStart,
        {
          slug: `anchor-${location}`,
          name: `Anchor ${node.city}`,
          category: 'anchor',
          host: `anchor-${location}.anchors.netpulse.example`,
          provider: null,
          asn: node.asn,
          country: node.country,
          city: node.city,
          lat: place?.lat ?? null,
          lon: place?.lon ?? null,
          anycast: false,
          protocols: ['ping', 'tcp', 'http', 'traceroute'],
          ipVersion: 0,
          description: `Platform anchor in a public data center in ${node.city}.`,
        },
        'approved',
        true,
        asnsOnline,
      ),
    );
  }

  const statuses: [TargetStatus, boolean][] = [
    ...Array.from({ length: 9 }, (): [TargetStatus, boolean] => ['pending_review', false]),
    ['rejected', false],
    ['disabled', false],
    ['opted_out', false],
  ];
  const isps = networks.filter((network) => !network.real && network.network_type !== 'DC');
  statuses.forEach(([status, enabled], index) => {
    const network = isps[(index * 37 + 11) % Math.max(1, isps.length)];
    if (!network) return;
    const slug = slugify(network.name);
    const place = countryByCode(network.country);
    targets.push(
      buildTarget(
        seed,
        dayStart,
        {
          slug: `${slug}-looking-glass`,
          name: `${network.name} looking glass`,
          category: 'isp',
          host: `lg.${slug}.example`,
          provider: network.name,
          asn: network.asn,
          country: network.country,
          city: place?.locations[0]?.city ?? '',
          lat: place?.lat ?? null,
          lon: place?.lon ?? null,
          anycast: false,
          protocols: ['ping', 'http', 'traceroute'],
          ipVersion: 0,
          description: `Looking glass of ${network.name}, found by discovery.`,
        },
        status,
        enabled,
        asnsOnline,
      ),
    );
  });

  // A few targets are not fine, so every state of the interface has data behind it.
  const bySlug = new Map(targets.map((target) => [target.admin.slug, target]));
  const resolver = bySlug.get(DEGRADED_RESOLVER_SLUG);
  if (resolver) {
    resolver.state = 'degraded';
    resolver.nodes = 31;
    resolver.asns = 12;
    resolver.latency = 66.4;
    resolver.p95 = 312.8;
    resolver.success = 0.9124;
    resolver.successChange = -7.4;
    resolver.loss = 0.4;
    resolver.admin.live = { nodes_assigned: 31, requests_per_min: 31, success_rate_1h: 0.9124, median_latency_ms: 66.4 };
  }
  const thin = bySlug.get('northlight-resolver');
  if (thin) setState(thin, 'insufficient_data', 2, 1);

  const quiet = targets.filter(
    (target) => target.state === 'operational' && ['ixp', 'ntp', 'service', 'cdn'].includes(target.admin.category),
  );
  const take = (): DemoTarget | undefined => quiet.splice(rng.int(0, Math.max(0, quiet.length - 1)), 1)[0];
  const insufficient = take();
  if (insufficient) setState(insufficient, 'insufficient_data', 2, 2);
  for (let i = 0; i < 2; i += 1) {
    const unknown = take();
    if (unknown) setState(unknown, 'unknown', 0, 0);
  }
  for (let i = 0; i < 2; i += 1) {
    const slow = take();
    if (!slow || slow.latency === null) continue;
    slow.state = 'degraded';
    slow.latency = round(slow.latency * 2.1, 1);
    slow.p95 = slow.p95 === null ? null : round(slow.p95 * 2.4, 1);
    slow.success = 0.962;
    slow.successChange = -2.9;
    slow.admin.live.median_latency_ms = slow.latency;
    slow.admin.live.success_rate_1h = slow.success;
  }
  const failing = targets.filter((target) => target.admin.status === 'approved' && target.admin.category === 'service');
  for (let i = 0; i < 3; i += 1) {
    const target = failing[rng.int(0, Math.max(0, failing.length - 1))];
    if (!target) continue;
    target.admin.validation_status = 'failing';
    target.admin.validation_detail = 'The host did not answer on port 443 from 2 of 3 validation nodes.';
  }
  return targets;
}

// ---------------------------------------------------------------------------
// Plans and saved views
// ---------------------------------------------------------------------------

type PlanRow = [
  name: string,
  description: string,
  status: MeasurementPlan['status'],
  type: MeasurementType,
  interval: number,
  bucket: MeasurementPlan['bucket'],
  categories: TargetCategory[],
  nodesPerTarget: number,
];

const PLAN_ROWS: PlanRow[] = [
  ['Regional ping baseline', 'Ping from nearby nodes to every approved target.', 'active', 'ping', 60, 'regional', ['cloud', 'ixp', 'anchor', 'cdn'], 40],
  ['Public resolvers', 'DNS queries to public resolvers from all regions.', 'active', 'dns', 60, 'global_reference', ['dns_resolver'], 200],
  ['Root and TLD servers', 'DNS queries to root servers and TLD name servers.', 'active', 'dns', 300, 'global_reference', ['dns_root', 'dns_tld'], 120],
  ['Cloud region HTTP', 'HTTPS requests to the regional endpoints of cloud providers.', 'active', 'http', 300, 'supra_regional', ['cloud'], 60],
  ['TLS handshake checks', 'TLS handshakes with services and CDNs.', 'active', 'tls', 900, 'supra_regional', ['service', 'cdn'], 30],
  ['NTP offset', 'Clock offset against public time services.', 'active', 'ntp', 900, 'global_reference', ['ntp'], 50],
  ['Traceroute diagnostics', 'Traceroutes that start when an anomaly is detected.', 'paused', 'traceroute', 1800, 'diagnostic', ['cloud', 'dns_resolver', 'ixp'], 10],
  ['Anchor mesh', 'TCP connections between platform anchors.', 'draft', 'tcp', 120, 'node_to_node', ['anchor'], 12],
];

function buildPlans(seed: number, dayStart: number, targets: DemoTarget[]): MeasurementPlan[] {
  return PLAN_ROWS.map(([name, description, status, type, interval, bucket, categories, nodesPerTarget], index) => {
    const rng = rngFor(seed, 'plan', index);
    const matching = targets.filter(
      (target) => target.admin.status === 'approved' && categories.includes(target.admin.category),
    ).length;
    const active = status === 'active';
    const assignments = active ? matching * nodesPerTarget : 0;
    const created = rng.int(60, 500);
    return {
      id: rng.uuid(),
      name,
      description,
      status,
      measurement_type: type,
      params: type === 'dns' ? { qname: 'example.com', qtype: 'A' } : type === 'ping' ? { count: 4 } : {},
      interval_sec: interval,
      timeout_ms: type === 'traceroute' ? 15_000 : 5_000,
      priority: 10 - index,
      bucket,
      target_selector: { categories },
      node_selector: type === 'tcp' ? { min_trust: 'trusted' } : { min_trust: 'reduced' },
      nodes_per_target: nodesPerTarget,
      min_distinct_asns: Math.max(3, Math.round(nodesPerTarget / 8)),
      max_distance_km: bucket === 'regional' ? 2500 : null,
      ip_versions: [4, 6],
      built_in: index < 4,
      created_at: iso(dayStart - created * DAY),
      updated_at: iso(dayStart - rng.int(0, 40) * DAY - rng.int(0, 86_399) * 1000),
      live: {
        targets: active ? matching : 0,
        nodes: active ? Math.min(NODE_TOTAL, Math.round(assignments * 0.6)) : 0,
        assignments,
        requests_per_min: Math.round((assignments * 60) / interval),
      },
    };
  });
}

const DEMO_OWNER = 'Demo Operator';

/** The views of a new world: two of the demo operator, one a colleague shared. */
function buildSavedViews(seed: number, dayStart: number): SavedView[] {
  const rng = rngFor(seed, 'saved-views');
  return [
    {
      id: rng.uuid(),
      scope: 'admin.nodes',
      name: 'Offline for more than a day',
      query: {
        filters: { status: ['offline'] },
        sort: 'last_heartbeat_at',
        columns: ['status', 'name', 'country', 'asn', 'last_heartbeat_at'],
      },
      shared: true,
      own: true,
      owner_name: DEMO_OWNER,
      created_at: iso(dayStart - 41 * DAY),
    },
    {
      id: rng.uuid(),
      scope: 'admin.nodes',
      name: 'Anchors by error rate',
      query: { filters: { role: ['anchor'] }, sort: '-error_rate', dense: true },
      shared: false,
      own: true,
      owner_name: DEMO_OWNER,
      created_at: iso(dayStart - 12 * DAY),
    },
    {
      id: rng.uuid(),
      scope: 'admin.nodes',
      name: 'Mobile networks with working IPv6',
      query: { filters: { network_type: ['MOB'], ipv6: ['true'] } },
      shared: true,
      own: false,
      owner_name: 'Keiko Arai',
      created_at: iso(dayStart - 27 * DAY),
    },
  ];
}

// ---------------------------------------------------------------------------
// Build
// ---------------------------------------------------------------------------

function clockMs(): number {
  return typeof performance !== 'undefined' ? performance.now() : 0;
}

export function buildWorld(seed: number, day: number): World {
  const started = clockMs();
  const dayStart = day * DAY;
  const rng = createRng(seed);

  const countries = COUNTRIES.filter((country) => country.weight > 0);
  const counts = allocate(countries.map((country) => country.weight), NODE_TOTAL);
  const networksByCountry = buildNetworks(rng, countries, counts);
  const networks = [...networksByCountry.values()].flat();

  const drafts = buildNodes(rng, dayStart, countries, counts, networksByCountry);
  const demoNodeIds = reserveDemoNodes(rng, dayStart, drafts);
  chooseAnchors(rng, drafts, new Set(demoNodeIds));
  const outage = applyOutage(rng, dayStart, drafts, networks);
  drafts.sort((a, b) => (a.node.name < b.node.name ? -1 : a.node.name > b.node.name ? 1 : 0));

  const nodes = drafts.map((draft) => draft.node);
  const asnsOnline = new Set(nodes.filter((node) => node.status === 'online').map((node) => node.asn)).size;
  const targets = buildTargets(seed, dayStart, nodes, networks, asnsOnline);

  const world: World = {
    seed,
    day,
    dayStart,
    revision: 0,
    syncedSec: -1,
    buildMs: 0,
    countries: COUNTRIES,
    networks,
    networkByAsn: new Map(networks.map((network) => [network.asn, network])),
    missingNetworks: MISSING_NETWORKS.map((row) => toNetwork(row, rng, true, 0)),
    nodes,
    nodeIndex: new Map(nodes.map((node, index) => [node.id, index])),
    clocks: drafts.map((draft) => draft.clock),
    nodeEvents: new Map(),
    outage,
    demoNodeIds,
    targets,
    targetById: new Map(targets.map((target) => [target.admin.id, target])),
    targetBySlug: new Map(targets.map((target) => [target.admin.slug, target])),
    incidents: [],
    plans: buildPlans(seed, dayStart, targets),
    scheduler: { enabled: true, emergency_stop: false, stopped_at: null, manual: [] },
    savedViews: buildSavedViews(seed, dayStart),
    community: undefined as unknown as World['community'],
    records: new Map(),
    counter: 0,
  };
  world.incidents = buildIncidents(world);
  world.community = buildCommunity(world);
  world.buildMs = round(clockMs() - started, 1);
  return world;
}
