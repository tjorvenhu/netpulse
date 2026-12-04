/**
 * Everything that is counted from the nodes: status counts, grid cells, countries, networks.
 * Computed once per revision of the world, so a request never walks the 5,000 nodes twice and a
 * node action or a stream event shows up in the next aggregate.
 */

import type {
  CountrySummary,
  CoverageSummary,
  NetworkSummary,
  NetworkType,
  NodeStatus,
  ObservedState,
  ProbeCell,
} from '../types';
import type { Continent } from './geo';
import { isOpen, SEVERITY_RANK } from './incidents';
import type { World } from './model';
import { asnKey, countryAsnKey, countryKey, Gate, isMember, operators, passes, regionKey } from './privacy';
import { noise, rngFor, round } from './rng';

export interface CountryCount {
  nodes: number;
  online: number;
  asns: Set<number>;
  asnsOnline: Set<number>;
  ipv6Online: number;
  types: Partial<Record<NetworkType, number>>;
}

export interface Derived {
  revision: number;
  status: Record<NodeStatus, number>;
  total: number;
  online: number;
  platform: number;
  community: number;
  communityOnline: number;
  anchors: number;
  ipv6Online: number;
  residentialOnline: number;
  mobileOnline: number;
  /** Sum of the measurement rates of all online nodes. */
  perMin: number;
  asnsOnline: number;
  countriesCovered: number;
  versions: { version: string; nodes: number }[];
  perCountry: Map<string, CountryCount>;
  perAsn: Map<number, { nodes: number; online: number }>;
  cells: ProbeCell[];
  countries: CountrySummary[];
  networks: NetworkSummary[];
  coverage: CoverageSummary;
  /** The minimum group over countries, networks and regions (./privacy). */
  gate: Gate;
  /** Groups the breakdowns above leave out or mark as suppressed. */
  withheld: { cells: number; countries: number; networks: number };
}

const BASE_LATENCY: Record<Continent, number> = { EU: 24, NA: 31, AS: 58, SA: 64, AF: 96, OC: 49 };

const cache = new WeakMap<World, Derived>();

export function coverageLevel(online: number, asns: number): CoverageSummary['level'] {
  if (online >= 10 && asns >= 3) return 'enough';
  if (online >= 3 && asns >= 2) return 'limited';
  return 'insufficient';
}

function emptyStatus(): Record<NodeStatus, number> {
  return {
    pending: 0,
    online: 0,
    degraded: 0,
    offline: 0,
    maintenance: 0,
    updating: 0,
    quarantined: 0,
    revoked: 0,
    retired: 0,
  };
}

interface CellDraft {
  id: string;
  lat: number;
  lon: number;
  country: string | null;
  nodes: number;
  online: number;
  ipv6: number;
  types: Partial<Record<NetworkType, number>>;
  community: number;
  operators: Set<string>;
}

function addToCell(cell: CellDraft, online: boolean, ipv6: boolean, type: NetworkType, operator: string | null): void {
  cell.nodes += 1;
  if (operator !== null) {
    cell.community += 1;
    cell.operators.add(operator);
  }
  if (online) cell.online += 1;
  if (online && ipv6) cell.ipv6 += 1;
  cell.types[type] = (cell.types[type] ?? 0) + 1;
}

export function derive(world: World): Derived {
  const cached = cache.get(world);
  if (cached && cached.revision === world.revision) return cached;

  const status = emptyStatus();
  const perCountry = new Map<string, CountryCount>();
  const perAsn = new Map<number, { nodes: number; online: number }>();
  const versions = new Map<string, number>();
  const grid = new Map<string, CellDraft>();
  const asnsOnline = new Set<number>();
  const hidden = world.community?.nodeSettings;
  const operatorOf = operators(world);
  const gate = new Gate();
  let platform = 0;
  let community = 0;
  let communityOnline = 0;
  let anchors = 0;
  let ipv6Online = 0;
  let residentialOnline = 0;
  let mobileOnline = 0;
  let perMin = 0;

  for (const node of world.nodes) {
    status[node.status] += 1;
    const online = node.status === 'online';
    if (node.ownership === 'platform') platform += 1;
    if (node.ownership === 'community') {
      community += 1;
      if (online) communityOnline += 1;
    }
    if (node.role === 'anchor') anchors += 1;
    const operator = operatorOf.get(node.id) ?? `n:${node.id}`;
    if (isMember(node)) {
      const own = node.ownership === 'platform';
      if (node.country) {
        gate.add(countryKey(node.country), operator, own);
        if (node.region_code) gate.add(regionKey(node.country, node.region_code), operator, own);
        if (node.asn !== null) gate.add(countryAsnKey(node.country, node.asn), operator, own);
      }
      if (node.asn !== null) gate.add(asnKey(node.asn), operator, own);
    }
    if (node.status === 'revoked' || node.status === 'retired') continue;
    versions.set(node.agent_version, (versions.get(node.agent_version) ?? 0) + 1);
    if (online) {
      if (node.has_ipv6) ipv6Online += 1;
      if (node.network_type === 'RES') residentialOnline += 1;
      if (node.network_type === 'MOB') mobileOnline += 1;
      if (node.asn !== null) asnsOnline.add(node.asn);
      perMin += node.live.measurements_per_min ?? 0;
    }
    if (node.asn !== null) {
      const entry = perAsn.get(node.asn) ?? { nodes: 0, online: 0 };
      entry.nodes += 1;
      if (online) entry.online += 1;
      perAsn.set(node.asn, entry);
    }
    if (node.country) {
      const entry = perCountry.get(node.country) ?? {
        nodes: 0,
        online: 0,
        asns: new Set<number>(),
        asnsOnline: new Set<number>(),
        ipv6Online: 0,
        types: {},
      };
      entry.nodes += 1;
      if (node.asn !== null) entry.asns.add(node.asn);
      if (online) {
        entry.online += 1;
        if (node.asn !== null) entry.asnsOnline.add(node.asn);
        if (node.has_ipv6) entry.ipv6Online += 1;
        entry.types[node.network_type] = (entry.types[node.network_type] ?? 0) + 1;
      }
      perCountry.set(node.country, entry);
    }
    if (node.latitude === null || node.longitude === null) continue;
    if (hidden?.get(node.id)?.public_visibility === 'hidden') continue;
    // Like the server: a node that is not a member of its groups is in no cell.
    if (!isMember(node)) continue;
    const latIndex = Math.floor(node.latitude / 2);
    const lonIndex = Math.floor(node.longitude / 2);
    const key = `g-${latIndex}-${lonIndex}`;
    const cell = grid.get(key) ?? {
      id: key,
      lat: latIndex * 2 + 1,
      lon: lonIndex * 2 + 1,
      country: node.country,
      nodes: 0,
      online: 0,
      ipv6: 0,
      types: {},
      community: 0,
      operators: new Set<string>(),
    };
    addToCell(cell, online, node.has_ipv6, node.network_type, node.ownership === 'platform' ? null : operator);
    grid.set(key, cell);
  }

  // A cell with fewer than three nodes, or with community nodes of fewer than three operators,
  // would single them out. It is published at country level, if the country passes.
  const merged = new Map<string, CellDraft>();
  for (const cell of grid.values()) {
    if (cell.nodes >= 3 && passes(gate.k, cell.community, cell.operators.size)) {
      merged.set(cell.id, cell);
      continue;
    }
    const country = world.countries.find((entry) => entry.code === cell.country);
    const key = `c-${cell.country ?? 'xx'}`;
    const target = merged.get(key) ?? {
      id: key,
      lat: country?.lat ?? cell.lat,
      lon: country?.lon ?? cell.lon,
      country: cell.country,
      nodes: 0,
      online: 0,
      ipv6: 0,
      types: {},
      community: 0,
      operators: new Set<string>(),
    };
    target.nodes += cell.nodes;
    target.online += cell.online;
    target.ipv6 += cell.ipv6;
    target.community += cell.community;
    for (const operator of cell.operators) target.operators.add(operator);
    for (const [type, count] of Object.entries(cell.types) as [NetworkType, number][]) {
      target.types[type] = (target.types[type] ?? 0) + count;
    }
    merged.set(key, target);
  }
  const continentOf = (code: string | null): Continent =>
    world.countries.find((entry) => entry.code === code)?.continent ?? 'EU';
  let cellsWithheld = 0;
  for (const [key, cell] of merged) {
    const country = cell.country === null || gate.allows(countryKey(cell.country));
    if (key.startsWith('c-') && (!country || !passes(gate.k, cell.community, cell.operators.size))) {
      merged.delete(key);
      cellsWithheld += 1;
    }
  }
  const cells: ProbeCell[] = [...merged.values()]
    .sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
    .map((cell) => {
      const base = BASE_LATENCY[continentOf(cell.country)];
      return {
        id: cell.id,
        lat: cell.lat,
        lon: cell.lon,
        country: cell.country,
        nodes: cell.nodes,
        online: cell.online,
        ipv6: cell.ipv6,
        network_types: cell.types,
        last_result_age_sec: null,
        median_latency_ms: cell.online > 0 ? round(base * (0.7 + noise(world.seed, cell.id, 1) * 0.7), 1) : null,
        loss_pct: cell.online > 0 ? round(noise(world.seed, cell.id, 2) ** 2 * 1.8, 2) : null,
      };
    });

  // Open incidents per country and network.
  const incidentsPerCountry = new Map<string, { count: number; rank: number }>();
  for (const incident of world.incidents) {
    if (!isOpen(incident)) continue;
    for (const code of incident.summary.affected_countries) {
      const entry = incidentsPerCountry.get(code) ?? { count: 0, rank: 0 };
      entry.count += 1;
      entry.rank = Math.max(entry.rank, SEVERITY_RANK[incident.summary.severity]);
      incidentsPerCountry.set(code, entry);
    }
  }

  const countries: CountrySummary[] = world.countries.map((country) => {
    const count = perCountry.get(country.code);
    const online = count?.online ?? 0;
    const asns = count?.asnsOnline.size ?? 0;
    const level = coverageLevel(online, asns);
    const incidents = incidentsPerCountry.get(country.code);
    if (count && !gate.allows(countryKey(country.code))) {
      return {
        code: country.code,
        state: 'insufficient_data' as const,
        nodes_online: 0,
        asns: 0,
        median_latency_ms: null,
        loss_pct: null,
        ipv6_node_share: null,
        incidents: incidents?.count ?? 0,
        suppressed: true,
        name: country.name,
        continent: country.continent,
        networks: 0,
        coverage_level: 'insufficient' as const,
      };
    }
    const measured = level !== 'insufficient';
    let state: ObservedState = 'insufficient_data';
    if (measured) state = incidents && incidents.rank >= SEVERITY_RANK.major ? 'degraded' : 'operational';
    const base = BASE_LATENCY[country.continent];
    return {
      code: country.code,
      state,
      nodes_online: online,
      asns,
      median_latency_ms: measured ? round(base * (0.75 + noise(world.seed, country.code, 1) * 0.6), 1) : null,
      loss_pct: measured ? round(noise(world.seed, country.code, 2) ** 2 * (country.continent === 'AF' ? 3 : 1.4), 2) : null,
      ipv6_node_share: online > 0 ? round((count?.ipv6Online ?? 0) / online, 3) : null,
      incidents: incidents?.count ?? 0,
      name: country.name,
      continent: country.continent,
      networks: count?.asns.size ?? 0,
      coverage_level: level,
    };
  });

  const outageAsn = world.outage.network.asn;
  const networks: NetworkSummary[] = world.networks.map((network) => {
    const count = perAsn.get(network.asn) ?? { nodes: 0, online: 0 };
    const rng = rngFor(world.seed, 'network-state', network.asn);
    const base = BASE_LATENCY[continentOf(network.country)];
    if (count.nodes > 0 && !gate.allows(asnKey(network.asn))) {
      return {
        asn: network.asn,
        name: network.name,
        org_name: network.org_name,
        country: network.country,
        network_type: network.network_type,
        nodes_online: 0,
        state: 'insufficient_data' as const,
        median_latency_ms: null,
        loss_pct: null,
        prefixes_v4: network.prefixes_v4,
        prefixes_v6: network.prefixes_v6,
        suppressed: true,
      };
    }
    let state: ObservedState = 'operational';
    if (network.asn === outageAsn) state = 'outage';
    else if (count.online === 0) state = 'unknown';
    else if (count.online < 3) state = 'insufficient_data';
    else if (rng.chance(0.03)) state = 'degraded';
    const measured = state === 'operational' || state === 'degraded';
    return {
      asn: network.asn,
      name: network.name,
      org_name: network.org_name,
      country: network.country,
      network_type: network.network_type,
      nodes_online: count.online,
      state,
      median_latency_ms: measured ? round(base * rng.float(0.7, 1.5) * (state === 'degraded' ? 1.9 : 1), 1) : null,
      loss_pct: measured ? round(rng.next() ** 2 * (state === 'degraded' ? 6 : 1.5), 2) : null,
      prefixes_v4: network.prefixes_v4,
      prefixes_v6: network.prefixes_v6,
    };
  });

  let countriesCovered = 0;
  for (const count of perCountry.values()) if (count.online > 0) countriesCovered += 1;
  const total = world.nodes.length;
  const derived: Derived = {
    revision: world.revision,
    status,
    total,
    online: status.online,
    platform,
    community,
    communityOnline,
    anchors,
    ipv6Online,
    residentialOnline,
    mobileOnline,
    perMin,
    asnsOnline: asnsOnline.size,
    countriesCovered,
    versions: [...versions.entries()]
      .map(([version, nodes]) => ({ version, nodes }))
      .sort((a, b) => (a.version < b.version ? 1 : -1)),
    perCountry,
    perAsn,
    cells,
    countries,
    networks,
    coverage: {
      nodes_reporting: status.online,
      asns: asnsOnline.size,
      countries: countriesCovered,
      level: coverageLevel(status.online, asnsOnline.size),
    },
    gate,
    withheld: {
      cells: cellsWithheld,
      countries: countries.filter((country) => country.suppressed).length,
      networks: networks.filter((network) => network.suppressed).length,
    },
  };
  cache.set(world, derived);
  return derived;
}

/** Grid cells with the age of their newest result at the given time. */
export function probeCells(world: World, now: number): ProbeCell[] {
  const bucket = Math.floor(now / 10_000);
  return derive(world).cells.map((cell) => ({
    ...cell,
    last_result_age_sec:
      cell.online > 0 ? Math.floor(noise(world.seed, cell.id, bucket) * Math.max(2, 40 / Math.sqrt(cell.online))) : null,
  }));
}
