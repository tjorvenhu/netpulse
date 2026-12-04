/**
 * Time series of the demo. Every point is a pure function of (seed, series key, bucket): two
 * calls with the same clock return the same data, and a later call extends the same curve.
 * Incidents of the world lower or raise the curve while they last. Short stretches have no data
 * (v = null), so the interface has gaps to show.
 */

import type { AdminNode, CoverageSummary, Point, Range, Resolution, Series, TimeseriesResponse } from '../types';
import { coverageLevel, derive } from './aggregates';
import { invalid, type QueryReader } from './http';
import { SEVERITY_RANK } from './incidents';
import type { DemoIncident, World } from './model';
import { clamp, DAY, HOUR, iso, MINUTE, noise, round, smoothNoise } from './rng';

export const TIMESERIES_METRICS = ['availability', 'latency', 'loss', 'measurements', 'nodes', 'dns_latency'] as const;
export type Metric = (typeof TIMESERIES_METRICS)[number];

interface RangeSpec {
  ms: number;
  resolution: Resolution;
  step: number;
}

/** At most 500 points per series, as the contract caps public queries. */
export const RANGES: Record<Range, RangeSpec> = {
  '1h': { ms: HOUR, resolution: '1m', step: MINUTE },
  '6h': { ms: 6 * HOUR, resolution: '5m', step: 5 * MINUTE },
  '24h': { ms: DAY, resolution: '5m', step: 5 * MINUTE },
  '7d': { ms: 7 * DAY, resolution: '1h', step: HOUR },
  '30d': { ms: 30 * DAY, resolution: '1d', step: DAY },
  '90d': { ms: 90 * DAY, resolution: '1d', step: DAY },
};

export function parseRange(query: QueryReader, fallback: Range = '24h'): Range {
  const from = query.time('from');
  const to = query.time('to');
  if (from !== null && to !== null) {
    if (to <= from) throw invalid('to', 'The end of the range must be after its start.');
    const span = to - from;
    const fitting = (Object.keys(RANGES) as Range[]).find((range) => RANGES[range].ms >= span);
    return fitting ?? '90d';
  }
  const text = query.text('range');
  if (text === null) return fallback;
  if (!(text in RANGES)) throw invalid('range', `"${text}" is not a range. Use 1h, 6h, 24h, 7d, 30d or 90d.`);
  return text as Range;
}

/** Start times of the buckets of a range that ends at `now`. Aligned to multiples of the step. */
export function bucketTimes(range: Range, now: number): number[] {
  const { ms, step } = RANGES[range];
  const last = Math.floor(now / step) * step;
  const count = Math.min(500, Math.round(ms / step));
  const times: number[] = [];
  for (let i = count - 1; i >= 0; i -= 1) times.push(last - i * step);
  return times;
}

/**
 * True when the bucket has no data. Fine resolutions lose a stretch of up to three hours in
 * every period of three days, daily resolution loses one day in every period of two weeks. A
 * window of 7 days always contains a whole period of the first kind, one of 30 days a whole
 * period of the second kind.
 */
export function isGap(seed: number, key: string, start: number, step: number): boolean {
  if (step >= DAY) {
    const period = Math.floor(start / (14 * DAY));
    const day = Math.floor(noise(seed, `${key}:gap-day`, period) * 14);
    return Math.floor(start / DAY) === period * 14 + day;
  }
  const length = step >= HOUR ? 3 * HOUR : step >= 5 * MINUTE ? 40 * MINUTE : 12 * MINUTE;
  const periodMs = 3 * DAY;
  const period = Math.floor(start / periodMs);
  const offset = Math.floor((noise(seed, `${key}:gap`, period) * (periodMs - 4 * HOUR)) / HOUR) * HOUR;
  const gapStart = period * periodMs + offset;
  return start >= gapStart && start < gapStart + length;
}

const SEVERITY_WEIGHT = [0.1, 0.25, 0.5, 1, 1.6];

export interface Relevance {
  (incident: DemoIncident): number;
}

/** How strongly the incidents of the world press on a bucket. 0 without an incident. */
export function incidentWeight(world: World, from: number, to: number, relevance: Relevance): number {
  let weight = 0;
  for (const incident of world.incidents) {
    if (incident.summary.status === 'false_positive') continue;
    const end = incident.endMs ?? Number.POSITIVE_INFINITY;
    if (incident.startMs >= to || end <= from) continue;
    const overlap = (Math.min(end, to) - Math.max(incident.startMs, from)) / (to - from);
    const factor = relevance(incident);
    if (factor === 0) continue;
    weight += (SEVERITY_WEIGHT[SEVERITY_RANK[incident.summary.severity]] ?? 0.25) * clamp(overlap, 0.35, 1) * factor;
  }
  return weight;
}

export interface SeriesSpec {
  key: string;
  label: string;
  unit: Series['unit'];
  base: number;
  /** Relative size of the daily pattern. */
  daily: number;
  /** Relative size of the noise. */
  jitter: number;
  /** Absolute change per unit of incident weight. */
  effect: number;
  min: number;
  max: number;
  digits: number;
}

export function sampleSeries(
  world: World,
  noiseKey: string,
  spec: SeriesSpec,
  times: number[],
  step: number,
  relevance: Relevance | null,
  measured = true,
): Series {
  const points: Point[] = times.map((start) => {
    if (!measured || isGap(world.seed, noiseKey, start, step)) return { t: iso(start), v: null };
    const mid = start + step / 2;
    const daily = step >= DAY ? 0 : Math.sin(((mid % DAY) / DAY - 0.3) * 2 * Math.PI);
    const weekly = Math.sin((((mid / DAY + 3) % 7) / 7) * 2 * Math.PI);
    const drift = smoothNoise(world.seed, `${noiseKey}:${spec.key}:drift`, mid / (6 * HOUR)) - 0.5;
    const jitter = noise(world.seed, `${noiseKey}:${spec.key}:${step}`, start / step) - 0.5;
    const pattern = spec.daily * daily + spec.daily * 0.3 * weekly + spec.jitter * 2 * (jitter + drift);
    const pressed = relevance ? spec.effect * incidentWeight(world, start, start + step, relevance) : 0;
    return { t: iso(start), v: round(clamp(spec.base * (1 + pattern) + pressed, spec.min, spec.max), spec.digits) };
  });
  return { key: spec.key, label: spec.label, unit: spec.unit, points };
}

// ---------------------------------------------------------------------------
// Public time series
// ---------------------------------------------------------------------------

export interface TimeseriesFilters {
  target: string | null;
  category: string | null;
  country: string | null;
  asn: number | null;
  ip_version: number | null;
  type: string | null;
}

export function readFilters(query: QueryReader): TimeseriesFilters {
  return {
    target: query.text('target'),
    category: query.text('category'),
    country: query.text('country')?.toUpperCase() ?? null,
    asn: query.number('asn'),
    ip_version: query.number('ip_version'),
    type: query.text('type'),
  };
}

function relevanceFor(world: World, metric: Metric | 'routing', filters: TimeseriesFilters): Relevance {
  const target = filters.target ? (world.targetBySlug.get(filters.target) ?? world.targetById.get(filters.target)) : undefined;
  const scoped = filters.country !== null || filters.asn !== null || filters.target !== null;
  return (incident) => {
    const { summary } = incident;
    if (metric === 'routing') return summary.category === 'routing_anomaly' || summary.category === 'isp_outage' ? 3 : 0;
    let factor = 1;
    if (metric === 'dns_latency') factor = summary.category.startsWith('dns') || summary.category === 'authoritative_dns_issue' ? 3 : 0.2;
    if (summary.category === 'routing_anomaly') factor *= 0.2;
    if (!scoped) return factor;
    const hit =
      (filters.country !== null && summary.affected_countries.includes(filters.country)) ||
      (filters.asn !== null && summary.affected_asns.includes(filters.asn)) ||
      (target !== undefined && incident.targetSlug === target.admin.slug);
    return hit ? factor * 3 : factor * 0.15;
  };
}

function scopeCoverage(world: World, filters: TimeseriesFilters): CoverageSummary {
  const derived = derive(world);
  if (filters.asn !== null) {
    const count = derived.perAsn.get(filters.asn);
    const online = count?.online ?? 0;
    return { nodes_reporting: online, asns: online > 0 ? 1 : 0, countries: online > 0 ? 1 : 0, level: online >= 5 ? 'limited' : 'insufficient' };
  }
  if (filters.country !== null) {
    const count = derived.perCountry.get(filters.country);
    const online = count?.online ?? 0;
    const asns = count?.asnsOnline.size ?? 0;
    return { nodes_reporting: online, asns, countries: online > 0 ? 1 : 0, level: coverageLevel(online, asns) };
  }
  if (filters.target !== null) {
    const target = world.targetBySlug.get(filters.target) ?? world.targetById.get(filters.target);
    const nodes = target?.nodes ?? 0;
    const asns = target?.asns ?? 0;
    return { nodes_reporting: nodes, asns, countries: Math.min(derived.countriesCovered, Math.ceil(nodes / 4)), level: coverageLevel(nodes, asns) };
  }
  return derived.coverage;
}

function specsFor(metric: Metric, scale: number, nodes: number): SeriesSpec[] {
  switch (metric) {
    case 'availability':
      return [{ key: 'availability', label: 'Successful measurements', unit: 'percent', base: 99.3, daily: 0.0006, jitter: 0.0009, effect: -0.55, min: 0, max: 100, digits: 2 }];
    case 'latency':
      return [
        { key: 'p50', label: 'Median latency', unit: 'ms', base: 38 * scale, daily: 0.06, jitter: 0.03, effect: 9, min: 1, max: 5000, digits: 1 },
        { key: 'p95', label: '95th percentile latency', unit: 'ms', base: 142 * scale, daily: 0.09, jitter: 0.05, effect: 46, min: 1, max: 9000, digits: 1 },
      ];
    case 'loss':
      return [{ key: 'loss', label: 'Packet loss', unit: 'percent', base: 0.55 * scale, daily: 0.12, jitter: 0.1, effect: 0.9, min: 0, max: 100, digits: 2 }];
    case 'measurements':
      return [{ key: 'measurements', label: 'Measurements per second', unit: 'per_sec', base: Math.max(0.2, nodes * 0.42), daily: 0.015, jitter: 0.01, effect: -nodes * 0.012, min: 0, max: 1e9, digits: 1 }];
    case 'nodes':
      return [{ key: 'nodes', label: 'Reporting nodes', unit: 'count', base: nodes, daily: 0.006, jitter: 0.003, effect: -Math.max(1, nodes * 0.004), min: 0, max: 1e9, digits: 0 }];
    case 'dns_latency':
      return [
        { key: 'p50', label: 'Median latency', unit: 'ms', base: 24 * scale, daily: 0.05, jitter: 0.03, effect: 6, min: 1, max: 5000, digits: 1 },
        { key: 'p95', label: '95th percentile latency', unit: 'ms', base: 88 * scale, daily: 0.08, jitter: 0.05, effect: 30, min: 1, max: 9000, digits: 1 },
      ];
  }
}

function annotations(world: World, from: number, to: number, relevance: Relevance): TimeseriesResponse['annotations'] {
  return world.incidents
    .filter((incident) => incident.summary.status !== 'false_positive')
    .filter((incident) => incident.startMs < to && (incident.endMs ?? Number.POSITIVE_INFINITY) > from)
    .filter((incident) => relevance(incident) >= 1)
    .slice(0, 20)
    .map(({ summary }) => ({
      incident_id: summary.id,
      public_id: summary.public_id,
      title: summary.title,
      title_text: summary.title_text,
      severity: summary.severity,
      from: summary.started_at,
      to: summary.resolved_at,
    }));
}

export function buildTimeseries(
  world: World,
  metric: Metric,
  filters: TimeseriesFilters,
  range: Range,
  now: number,
): { response: TimeseriesResponse; coverage: CoverageSummary } {
  const { resolution, step } = RANGES[range];
  const times = bucketTimes(range, now);
  const coverage = scopeCoverage(world, filters);
  const signature = [filters.target, filters.category, filters.country, filters.asn, filters.ip_version, filters.type]
    .map((value) => value ?? '')
    .join('|');
  const noiseKey = `ts:${metric}:${signature}`;
  const scoped = signature.replace(/\|/g, '') !== '';
  const scale = scoped ? 0.75 + noise(world.seed, `scale:${signature}`, 0) * 0.7 : 1;
  const counting = metric === 'nodes' || metric === 'measurements';
  // A count is known even where a rate cannot be judged: three nodes are three nodes.
  const measured = counting || coverage.level !== 'insufficient';
  const relevance = relevanceFor(world, metric, filters);
  const series = specsFor(metric, scale, coverage.nodes_reporting).map((spec) =>
    sampleSeries(world, noiseKey, spec, times, step, relevance, measured),
  );
  const from = times[0] ?? now;
  return {
    response: { range, resolution, series, annotations: annotations(world, from, now, relevance) },
    coverage,
  };
}

export function routingStats(world: World, range: Range, now: number): TimeseriesResponse {
  const { resolution, step } = RANGES[range];
  const times = bucketTimes(range, now);
  const filters: TimeseriesFilters = { target: null, category: null, country: null, asn: null, ip_version: null, type: null };
  const relevance = relevanceFor(world, 'routing', filters);
  const specs: SeriesSpec[] = [
    { key: 'announcements', label: 'Announcements per minute', unit: 'per_minute', base: 4200, daily: 0.08, jitter: 0.06, effect: 900, min: 0, max: 1e9, digits: 0 },
    { key: 'withdrawals', label: 'Withdrawals per minute', unit: 'per_minute', base: 880, daily: 0.07, jitter: 0.09, effect: 1400, min: 0, max: 1e9, digits: 0 },
  ];
  return {
    range,
    resolution,
    series: specs.map((spec) => sampleSeries(world, 'routing-stats', spec, times, step, relevance)),
    annotations: annotations(world, times[0] ?? now, now, relevance),
  };
}

/** The last value of the public availability series as a ratio. Keeps the overview and the chart in agreement. */
export function currentAvailability(world: World, now: number): number | null {
  const filters: TimeseriesFilters = { target: null, category: null, country: null, asn: null, ip_version: null, type: null };
  const spec = specsFor('availability', 1, 0)[0];
  if (!spec) return null;
  const step = 5 * MINUTE;
  const start = Math.floor(now / step) * step;
  const series = sampleSeries(world, 'ts:availability:|||||', spec, [start - step, start], step, relevanceFor(world, 'availability', filters));
  const value = series.points[1]?.v ?? series.points[0]?.v ?? null;
  return value === null ? null : round(value / 100, 4);
}

// ---------------------------------------------------------------------------
// Node metrics (admin) and contributor history
// ---------------------------------------------------------------------------

/** The heartbeat series of GET /nodes/{id}/metrics, with the keys and units of the server. */
export function nodeMetrics(world: World, node: AdminNode, live: AdminNode['live'], range: Range, now: number): TimeseriesResponse {
  const { resolution, step } = RANGES[range];
  const times = bucketTimes(range, now);
  const key = `node:${node.id}`;
  const lastSeen = node.last_heartbeat_at ? Date.parse(node.last_heartbeat_at) : 0;
  const specs: SeriesSpec[] = [
    { key: 'cpu_percent', label: 'CPU', unit: 'percent', base: live.cpu_percent ?? 6, daily: 0.2, jitter: 0.18, effect: 0, min: 0, max: 100, digits: 3 },
    { key: 'memory_rss_mb', label: 'Memory (RSS)', unit: 'megabytes', base: live.memory_rss_mb ?? 40, daily: 0.02, jitter: 0.03, effect: 0, min: 1, max: 4096, digits: 3 },
    { key: 'queue_results', label: 'Results waiting on the node', unit: 'count', base: live.queue_results ?? 2, daily: 0.3, jitter: 0.6, effect: 0, min: 0, max: 1e6, digits: 0 },
    { key: 'traffic_bytes_day', label: 'Traffic of the day', unit: 'bytes', base: live.traffic_bytes_day ?? 4e7, daily: 0.4, jitter: 0.05, effect: 0, min: 0, max: 1e12, digits: 0 },
    { key: 'clock_offset_ms', label: 'Clock offset', unit: 'ms', base: live.clock_offset_ms ?? 2, daily: 0.1, jitter: 0.5, effect: 0, min: -1e4, max: 1e4, digits: 3 },
    { key: 'heartbeat_gap_ms', label: 'Longest heartbeat gap', unit: 'ms', base: 30_000, daily: 0.05, jitter: 0.1, effect: 0, min: 0, max: 1e7, digits: 0 },
  ];
  const series = specs.map((spec) => {
    const sampled = sampleSeries(world, key, spec, times, step, null);
    // Nothing arrives from a node after its last heartbeat.
    for (const point of sampled.points) if (Date.parse(point.t) > lastSeen) point.v = null;
    return sampled;
  });
  return { range, resolution, series, annotations: [] };
}

export function dailySeries(
  world: World,
  noiseKey: string,
  spec: SeriesSpec,
  days: number,
  now: number,
): Series {
  const last = Math.floor(now / DAY) * DAY;
  const times: number[] = [];
  for (let i = days - 1; i >= 0; i -= 1) times.push(last - i * DAY);
  return sampleSeries(world, noiseKey, spec, times, DAY, null);
}
