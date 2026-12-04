/**
 * DEVELOPMENT FIXTURE. Synthetic data for the harness, generated from a seed.
 * None of it is measured. It exists to exercise the renderer with realistic
 * amounts and distributions: cells weighted toward populated regions,
 * facilities at the coordinates of real metro areas, links from cells to
 * resolver and cloud locations. Never ship it to production.
 */
import type { CountryIndex } from "../src/core/countries";
import type { CountryState, GlobeBgpEvent, GlobeCable, GlobeData, GlobeIncident, GlobeLink, GlobePoint, ObservedState, ProbeCell, Severity } from "../src/types";

export interface FixtureOptions {
  seed: number;
  cells: number;
  facilities: number;
  incidents: number;
  links: number;
  /** Reference time for ages and routing events. */
  nowMs: number;
}

export const DEFAULT_FIXTURE: Omit<FixtureOptions, "nowMs"> = { seed: 7, cells: 5000, facilities: 500, incidents: 8, links: 300 };

function mulberry32(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** [name, lat, lon, weight] of metro areas. Weight is a rough share of Internet users, for density only. */
const METROS: readonly [string, number, number, number][] = [
  ["Frankfurt", 50.11, 8.68, 9], ["Amsterdam", 52.37, 4.9, 8], ["London", 51.51, -0.13, 9], ["Paris", 48.86, 2.35, 8],
  ["Madrid", 40.42, -3.7, 5], ["Milan", 45.46, 9.19, 5], ["Stockholm", 59.33, 18.07, 4], ["Warsaw", 52.23, 21.01, 5],
  ["Vienna", 48.21, 16.37, 4], ["Zurich", 47.37, 8.54, 4], ["Prague", 50.08, 14.44, 3], ["Bucharest", 44.43, 26.1, 3],
  ["Istanbul", 41.01, 28.98, 6], ["Moscow", 55.76, 37.62, 6], ["Kyiv", 50.45, 30.52, 3], ["Helsinki", 60.17, 24.94, 2],
  ["Dublin", 53.35, -6.26, 3], ["Lisbon", 38.72, -9.14, 2], ["Athens", 37.98, 23.73, 2], ["Sofia", 42.7, 23.32, 2],
  ["New York", 40.71, -74.01, 9], ["Ashburn", 39.04, -77.49, 8], ["Chicago", 41.88, -87.63, 7], ["Dallas", 32.78, -96.8, 6],
  ["Los Angeles", 34.05, -118.24, 8], ["San Jose", 37.34, -121.89, 7], ["Seattle", 47.61, -122.33, 5], ["Miami", 25.76, -80.19, 5],
  ["Atlanta", 33.75, -84.39, 5], ["Denver", 39.74, -104.99, 3], ["Toronto", 43.65, -79.38, 5], ["Montreal", 45.5, -73.57, 3],
  ["Vancouver", 49.28, -123.12, 2], ["Mexico City", 19.43, -99.13, 5], ["Bogota", 4.71, -74.07, 3], ["Lima", -12.05, -77.04, 2],
  ["Sao Paulo", -23.55, -46.63, 8], ["Rio de Janeiro", -22.91, -43.17, 4], ["Buenos Aires", -34.6, -58.38, 4], ["Santiago", -33.45, -70.67, 3],
  ["Johannesburg", -26.2, 28.05, 4], ["Cape Town", -33.92, 18.42, 2], ["Lagos", 6.52, 3.38, 4], ["Nairobi", -1.29, 36.82, 3],
  ["Cairo", 30.04, 31.24, 4], ["Casablanca", 33.57, -7.59, 2], ["Accra", 5.6, -0.19, 1.5], ["Dubai", 25.2, 55.27, 4],
  ["Riyadh", 24.71, 46.68, 3], ["Tel Aviv", 32.09, 34.78, 3], ["Tehran", 35.69, 51.39, 3], ["Karachi", 24.86, 67.0, 3],
  ["Mumbai", 19.08, 72.88, 8], ["Delhi", 28.61, 77.21, 7], ["Chennai", 13.08, 80.27, 5], ["Bangalore", 12.97, 77.59, 5],
  ["Dhaka", 23.81, 90.41, 3], ["Singapore", 1.35, 103.82, 8], ["Jakarta", -6.21, 106.85, 5], ["Bangkok", 13.76, 100.5, 4],
  ["Kuala Lumpur", 3.14, 101.69, 3], ["Ho Chi Minh City", 10.82, 106.63, 3], ["Manila", 14.6, 120.98, 3], ["Hong Kong", 22.32, 114.17, 7],
  ["Taipei", 25.03, 121.57, 4], ["Shanghai", 31.23, 121.47, 6], ["Beijing", 39.9, 116.41, 6], ["Shenzhen", 22.54, 114.06, 5],
  ["Seoul", 37.57, 126.98, 6], ["Tokyo", 35.68, 139.69, 9], ["Osaka", 34.69, 135.5, 5], ["Sydney", -33.87, 151.21, 5],
  ["Melbourne", -37.81, 144.96, 3], ["Perth", -31.95, 115.86, 1.5], ["Auckland", -36.85, 174.76, 1.5], ["Honolulu", 21.31, -157.86, 0.6],
];

const TOTAL_WEIGHT = METROS.reduce((sum, metro) => sum + metro[3], 0);

export function generateFixture(options: FixtureOptions, land: CountryIndex): GlobeData {
  const random = mulberry32(options.seed);
  const gaussian = (): number => {
    const u = Math.max(random(), 1e-9);
    return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * random());
  };
  const pick = <T,>(items: readonly T[]): T => items[Math.floor(random() * items.length)]!;
  const metro = (): (typeof METROS)[number] => {
    let roll = random() * TOTAL_WEIGHT;
    for (const item of METROS) {
      roll -= item[3];
      if (roll <= 0) return item;
    }
    return METROS[0]!;
  };
  const countryAt = (lat: number, lon: number): string | null => {
    const index = land.locate(lat, lon);
    return index >= 0 ? (land.world.countries[index]!.code ?? null) : null;
  };

  // --- Probe cells: one per degree, on land only -------------------------------
  const cellMap = new Map<string, ProbeCell>();
  let guard = 0;
  while (cellMap.size < options.cells && guard++ < options.cells * 200) {
    let lat: number;
    let lon: number;
    if (random() < 0.82) {
      const [, mLat, mLon] = metro();
      const spread = random() < 0.6 ? 2.2 : 7;
      lat = mLat + gaussian() * spread;
      lon = mLon + (gaussian() * spread) / Math.max(0.35, Math.cos((mLat * Math.PI) / 180));
    } else {
      lat = Math.asin(random() * 1.7 - 0.82) * (180 / Math.PI);
      lon = random() * 360 - 180;
    }
    if (lat > 72 || lat < -56) continue;
    lat = Math.floor(lat) + 0.5;
    lon = Math.floor(((lon + 540) % 360) - 180) + 0.5;
    const id = `c_${lat}_${lon}`;
    const known = cellMap.get(id);
    if (known) {
      known.nodes += 1;
      known.online += random() < 0.94 ? 1 : 0;
      known.ipv6 += random() < 0.42 ? 1 : 0;
      continue;
    }
    const country = countryAt(lat, lon);
    if (!country) continue;
    const nodes = 1 + Math.floor(random() ** 3 * 9);
    const online = Math.max(0, nodes - (random() < 0.08 ? 1 + Math.floor(random() * nodes) : 0));
    const roll = random();
    const state: ObservedState | undefined = online === 0 ? "unknown" : roll < 0.035 ? "degraded" : roll < 0.045 ? "outage" : roll < 0.06 ? "insufficient_data" : undefined;
    cellMap.set(id, {
      id,
      lat,
      lon,
      country,
      nodes,
      online,
      ipv6: Math.floor(nodes * random() * 0.7),
      network_types: { RES: Math.ceil(nodes * 0.6), DC: Math.floor(nodes * 0.4) },
      last_result_age_sec: online > 0 ? Math.floor(random() * 50) : null,
      median_latency_ms: online > 0 ? Math.round((12 + random() ** 2 * 180) * 10) / 10 : null,
      loss_pct: online > 0 ? Math.round(random() ** 4 * 300) / 100 : null,
      state,
    });
  }
  const cells = [...cellMap.values()];

  // --- Anchors, facilities, targets at metro coordinates -----------------------
  const near = (lat: number, lon: number, spread: number): [number, number] => [lat + gaussian() * spread, lon + gaussian() * spread];
  const pointState = (): ObservedState => {
    const roll = random();
    return roll < 0.9 ? "operational" : roll < 0.95 ? "degraded" : roll < 0.97 ? "outage" : "unknown";
  };
  const anchors: GlobePoint[] = METROS.filter(() => random() < 0.75).map(([name, lat, lon], index) => ({
    id: `anchor-${index}`,
    kind: "anchor",
    name: `Anchor ${name} (fixture)`,
    lat,
    lon,
    country: countryAt(lat, lon),
    state: pointState(),
    href: `/nodes/anchor-${index}`,
  }));
  const facilities: GlobePoint[] = [];
  for (let i = 0; i < options.facilities; i++) {
    const [name, mLat, mLon] = metro();
    const ixp = random() < 0.16;
    const [lat, lon] = near(mLat, mLon, ixp ? 0.15 : 0.45);
    facilities.push({
      id: `fac-${i}`,
      kind: ixp ? "ixp" : "datacenter",
      name: ixp ? `IX ${name} (fixture)` : `${name} DC ${String(i).padStart(3, "0")} (fixture)`,
      lat,
      lon,
      country: countryAt(mLat, mLon),
      state: pointState(),
      href: `/facilities/fac-${i}`,
    });
  }
  const targets: GlobePoint[] = METROS.filter((item) => item[3] >= 5).map(([name, lat, lon], index) => {
    const [tLat, tLon] = near(lat, lon, 0.3);
    return {
      id: `target-${index}`,
      kind: index % 3 === 0 ? "dns_site" : index % 3 === 1 ? "cloud_region" : "target",
      name: `${index % 3 === 0 ? "Resolver site" : index % 3 === 1 ? "Cloud region" : "Target"} ${name} (fixture)`,
      lat: tLat,
      lon: tLon,
      country: countryAt(lat, lon),
      state: pointState(),
      href: `/targets/target-${index}`,
    };
  });

  // --- Links: cells to resolver and cloud locations ----------------------------
  const links: GlobeLink[] = [];
  const distance = (a: { lat: number; lon: number }, b: { lat: number; lon: number }): number => Math.hypot(a.lat - b.lat, (a.lon - b.lon) * Math.cos((a.lat * Math.PI) / 180));
  for (let i = 0; i < options.links && cells.length > 0; i++) {
    const cell = pick(cells);
    const byDistance = [...targets].sort((a, b) => distance(cell, a) - distance(cell, b));
    const target = random() < 0.86 ? byDistance[Math.floor(random() * 3)]! : pick(targets);
    const roll = random();
    links.push({
      id: `link-${i}`,
      from: { lat: cell.lat, lon: cell.lon, label: `Cell ${cell.country ?? ""} ${cell.id.slice(2)}` },
      to: { lat: target.lat, lon: target.lon, label: target.name },
      kind: random() < 0.12 ? "as_path_estimate" : "measurement",
      median_latency_ms: roll < 0.97 ? Math.round((8 + distance(cell, target) * 1.4 + random() * 20) * 10) / 10 : null,
      loss_pct: roll < 0.97 ? Math.round(random() ** 5 * 400) / 100 : null,
      state: roll < 0.86 ? "operational" : roll < 0.95 ? "degraded" : roll < 0.975 ? "outage" : "unknown",
      samples: 20 + Math.floor(random() * 4000),
    });
  }

  // --- Incidents ---------------------------------------------------------------
  const curated: [string, Severity, GlobeIncident["status"], number, number, number | null, string[]][] = [
    ["Packet loss toward resolvers from networks in Turkey", "major", "confirmed", 39.0, 34.5, 620, ["TR"]],
    ["Elevated latency on routes between Western Europe and the US East Coast", "moderate", "investigating", 47.5, -28.0, 1100, ["GB", "FR", "IE", "US"]],
    ["Resolution failures at a public resolver site in Sao Paulo", "minor", "confirmed", -23.5, -46.6, 280, ["BR"]],
    ["Regional outage of one access network in Kenya", "critical", "confirmed", -0.4, 37.6, 380, ["KE"]],
    ["Routing instability for prefixes originated in Bangladesh", "moderate", "suspected", 23.8, 90.4, null, ["BD"]],
    ["IPv6 reachability reduced from nodes in Western Australia", "minor", "monitoring", -31.9, 116.2, 450, ["AU"]],
    ["TLS handshake errors toward a CDN from Japan", "informational", "suspected", 35.6, 138.9, null, ["JP"]],
    ["Cloud region connectivity degraded in the central US", "major", "investigating", 37.5, -96.5, 800, ["US"]],
  ];
  const severities: Severity[] = ["informational", "minor", "moderate", "major", "critical"];
  const statuses: GlobeIncident["status"][] = ["suspected", "investigating", "confirmed", "monitoring"];
  const incidents: GlobeIncident[] = [];
  for (let i = 0; i < options.incidents; i++) {
    const preset = curated[i];
    if (preset) {
      const [title, severity, status, lat, lon, radius, countries] = preset;
      incidents.push({ id: `inc-${i}`, public_id: `NP-2026-${String(100 + i).padStart(6, "0")}`, title, severity, status, countries, lat, lon, radius_km: radius });
      continue;
    }
    const cell = pick(cells);
    incidents.push({
      id: `inc-${i}`,
      public_id: `NP-2026-${String(100 + i).padStart(6, "0")}`,
      title: `Fixture incident ${i} near ${cell.country ?? "unknown"}`,
      severity: pick(severities),
      status: pick(statuses),
      countries: cell.country ? [cell.country] : [],
      lat: cell.lat,
      lon: cell.lon,
      radius_km: random() < 0.5 ? null : 120 + Math.floor(random() * 500),
    });
  }

  // --- Countries: aggregated from the cells ------------------------------------
  const byCountry = new Map<string, ProbeCell[]>();
  for (const cell of cells) {
    if (!cell.country) continue;
    let list = byCountry.get(cell.country);
    if (!list) byCountry.set(cell.country, (list = []));
    list.push(cell);
  }
  const affected = new Map<string, Severity>();
  for (const incident of incidents) {
    if (incident.status !== "confirmed") continue;
    for (const code of incident.countries) affected.set(code, incident.severity);
  }
  const countries: CountryState[] = [...byCountry.entries()].map(([code, list]) => {
    const nodesOnline = list.reduce((sum, cell) => sum + cell.online, 0);
    const latencies = list.map((cell) => cell.median_latency_ms).filter((value): value is number => value !== null).sort((a, b) => a - b);
    const losses = list.map((cell) => cell.loss_pct).filter((value): value is number => value !== null);
    const severity = affected.get(code);
    const state: ObservedState = nodesOnline < 3 ? "insufficient_data" : severity === "critical" ? "outage" : severity ? "degraded" : "operational";
    const sparse = state === "insufficient_data";
    return {
      code,
      state,
      nodes_online: nodesOnline,
      asns: Math.max(1, Math.round(Math.sqrt(nodesOnline) * 1.6)),
      median_latency_ms: sparse ? null : (latencies[Math.floor(latencies.length / 2)] ?? null),
      loss_pct: sparse || losses.length === 0 ? null : Math.round((losses.reduce((a, b) => a + b, 0) / losses.length) * 100) / 100,
      ipv6_node_share: sparse ? null : Math.round(random() * 75) / 100,
      incidents: incidents.filter((incident) => incident.countries.includes(code)).length,
      dns_median_ms: sparse ? null : Math.round((6 + random() ** 2 * 140) * 10) / 10,
    };
  });

  // --- Routing events ----------------------------------------------------------
  const bgp: GlobeBgpEvent[] = [];
  for (let i = 0; i < 14; i++) {
    const [, lat, lon] = metro();
    bgp.push({
      at: new Date(options.nowMs - Math.floor(random() * 13 * 60_000)).toISOString(),
      kind: pick(["origin_change", "path_change", "visibility_loss", "new_prefix", "rpki_invalid"]),
      prefix: `198.51.${100 + i}.0/24`,
      origin_asn: 64500 + i,
      lat: lat + gaussian() * 1.5,
      lon: lon + gaussian() * 1.5,
      estimated: true,
    });
  }

  return { cells, anchors: [...anchors, ...targets], facilities, incidents, links, countries, bgp };
}

/** Three made-up cable routes, to exercise the cable layer hook. Not real cable paths. */
export const FIXTURE_CABLES: GlobeCable[] = [
  { id: "fx-atlantic", name: "Fixture cable Atlantic", path: [[-74, 40.5], [-60, 43], [-40, 47], [-20, 49.5], [-5.5, 50]] },
  { id: "fx-pacific", name: "Fixture cable Pacific", path: [[-122, 37], [-140, 34], [-160, 30], [180, 30], [160, 32], [140, 35]] },
  { id: "fx-indian", name: "Fixture cable Indian Ocean", path: [[72.8, 19], [65, 15], [55, 13], [45, 12], [43, 13], [39, 20], [32.5, 30]] },
];
