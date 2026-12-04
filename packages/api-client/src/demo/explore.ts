/**
 * GET /api/v1/measurements of the demo: the Explore query. Groups are built from the derived
 * countries, networks and targets of the world, crossed with measurement types and IP versions.
 * As on the server, measured values of a group that rests on too few nodes or networks are null,
 * counts are always given, and a query over time refuses more than 20 series.
 */

import type { CoverageSummary, MeasurementType } from '../types';
import type { ExploreResult, ExploreRow } from '../types-public';
import { coverageLevel, derive } from './aggregates';
import { invalid, validation, type Ctx, type Reply } from './http';
import { publicTargets, aggregateMeta, targetStats } from './routes-public';
import { clamp, iso, noise, round } from './rng';
import { bucketTimes, isGap, parseRange, RANGES } from './timeseries';

const DIMENSIONS = ['time', 'target', 'type', 'ip_version', 'country', 'asn'] as const;
type Dimension = (typeof DIMENSIONS)[number];

const METRICS = [
  'measurements',
  'success_rate',
  'latency_p50',
  'latency_p90',
  'latency_p95',
  'latency_p99',
  'latency_avg',
  'loss_pct',
  'nodes',
  'asns',
  'throughput_mbps',
  'throughput_upload_mbps',
] as const;
type Metric = (typeof METRICS)[number];

/** Counts are published whatever the coverage is. */
const FACTS: ReadonlySet<Metric> = new Set(['measurements', 'nodes', 'asns']);
const DEFAULT_METRICS: Metric[] = ['measurements', 'success_rate', 'latency_p50'];
const SORTS = ['time', '-measurements', '-nodes', 'success_rate', '-latency_p50'] as const;
type Sort = (typeof SORTS)[number];

const TYPES: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'throughput'];
const TYPE_FACTOR: Record<string, number> = { ping: 1, dns: 0.8, http: 2.6, tcp: 1.1, tls: 2.2, traceroute: 1.4 };
const MAX_SERIES = 20;
const MAX_GROUPS = 4000;

interface Group {
  target: { id: string; slug: string } | null;
  type: string | null;
  ip_version: number | null;
  country: string | null;
  asn: number | null;
  nodes: number;
  asns: number;
  /** Median latency in ms, null without a measured value. */
  latency: number | null;
  success: number | null;
  loss: number | null;
  /** Median download rate of the throughput tests in Mbit/s, null where the group has none. */
  throughput: number | null;
  /** Measurements per minute. */
  rate: number;
  key: string;
}

function readEnums<T extends string>(ctx: Ctx, name: string, allowed: readonly T[]): T[] {
  const values = ctx.query.list(name) ?? [];
  for (const value of values) {
    if (!(allowed as readonly string[]).includes(value)) {
      throw invalid(name, `"${value}" is not allowed. Use ${allowed.join(', ')}.`);
    }
  }
  return values as T[];
}

function baseGroup(ctx: Ctx): Group {
  const derived = derive(ctx.world);
  const latencies = derived.countries.map((entry) => entry.median_latency_ms).filter((value): value is number => value !== null);
  const latency = latencies.length > 0 ? latencies.reduce((sum, value) => sum + value, 0) / latencies.length : null;
  const types = ctx.query.list('type');
  return {
    target: null,
    type: null,
    ip_version: null,
    country: null,
    asn: null,
    nodes: derived.online,
    asns: derived.asnsOnline,
    latency,
    success: derived.online > 0 ? 0.992 : null,
    loss: derived.online > 0 ? 0.6 : null,
    throughput: derived.online > 0 && (types === null || types.includes('throughput')) ? 180 : null,
    rate: derived.perMin,
    key: '',
  };
}

/** Narrows a group by one dimension value. Shares and factors are pure functions of the seed. */
function narrow(ctx: Ctx, group: Group, dimension: Exclude<Dimension, 'time'>, value: string): Group {
  const seed = ctx.world.seed;
  const key = `${group.key}|${dimension}=${value}`;
  const share = 0.25 + noise(seed, `explore-share:${key}`, 0) * 0.75;
  const next: Group = { ...group, key };
  if (dimension === 'type') {
    next.type = value;
    const throughput = value === 'throughput';
    next.latency = group.latency === null || throughput ? null : group.latency * (TYPE_FACTOR[value] ?? 1);
    next.loss = throughput ? null : group.loss;
    next.throughput = throughput ? group.throughput : null;
    next.rate = group.rate * share * (throughput ? 0.002 : 0.4);
  } else if (dimension === 'ip_version') {
    next.ip_version = Number(value);
    const v6 = value === '6';
    next.nodes = Math.round(group.nodes * (v6 ? 0.38 : 1));
    next.asns = Math.max(next.nodes > 0 ? 1 : 0, Math.round(group.asns * (v6 ? 0.45 : 1)));
    next.latency = group.latency === null ? null : group.latency * (v6 ? 1.04 : 1);
    next.success = group.success === null ? null : group.success - (v6 ? 0.003 : 0);
    next.rate = group.rate * (v6 ? 0.36 : 0.64);
    next.throughput = group.throughput === null ? null : group.throughput * (v6 ? 0.94 : 1);
  } else {
    next.nodes = Math.max(0, Math.round(Math.min(group.nodes, group.nodes * share + 1)));
    next.asns = Math.max(next.nodes > 0 ? 1 : 0, Math.min(group.asns, Math.round(next.nodes / 3)));
    next.rate = group.rate * share * 0.3;
    // Throughput tests run against the platform's own endpoints, which are not public targets.
    next.throughput =
      group.throughput === null || dimension === 'target' ? null : group.throughput * (0.45 + noise(seed, `explore-tp:${key}`, 0) * 1.3);
  }
  next.success = next.success === null ? null : clamp(next.success + (noise(seed, `explore-ok:${key}`, 0) - 0.6) * 0.01, 0, 1);
  next.loss = next.loss === null ? null : next.loss * (0.6 + noise(seed, `explore-loss:${key}`, 0));
  return next;
}

function expand(ctx: Ctx, groups: Group[], dimension: Exclude<Dimension, 'time'>): Group[] {
  const { world } = ctx;
  const derived = derive(world);
  const filters = {
    country: ctx.query.list('country')?.map((code) => code.toUpperCase()) ?? null,
    asn: ctx.query.list('asn')?.map(Number) ?? null,
    target: ctx.query.list('target'),
    type: ctx.query.list('type'),
    ip: ctx.query.text('ip_version'),
  };
  const out: Group[] = [];
  for (const group of groups) {
    if (dimension === 'country') {
      for (const country of derived.countries) {
        if (country.nodes_online === 0) continue;
        if (filters.country && !filters.country.includes(country.code)) continue;
        out.push({
          ...narrow(ctx, group, 'country', country.code),
          country: country.code,
          nodes: Math.min(group.nodes, country.nodes_online),
          asns: Math.min(group.asns, country.asns),
          latency: country.median_latency_ms,
          loss: country.loss_pct,
          rate: (derived.perMin * country.nodes_online) / Math.max(1, derived.online),
        });
      }
    } else if (dimension === 'asn') {
      for (const network of derived.networks) {
        if (network.nodes_online === 0) continue;
        if (filters.asn && !filters.asn.includes(network.asn)) continue;
        if (group.country !== null && network.country !== group.country) continue;
        out.push({
          ...narrow(ctx, group, 'asn', String(network.asn)),
          asn: network.asn,
          nodes: Math.min(group.nodes, network.nodes_online),
          asns: 1,
          latency: network.median_latency_ms,
          loss: network.loss_pct,
          rate: (derived.perMin * network.nodes_online) / Math.max(1, derived.online),
        });
      }
    } else if (dimension === 'target') {
      for (const target of publicTargets(world)) {
        const stats = targetStats(target);
        if (filters.target && !filters.target.includes(stats.slug)) continue;
        const narrowed = narrow(ctx, group, 'target', stats.slug);
        out.push({
          ...narrowed,
          target: { id: stats.target_id, slug: stats.slug },
          nodes: Math.min(narrowed.nodes, stats.nodes_reporting),
          asns: Math.min(narrowed.asns, stats.asns_reporting),
          latency: stats.median_latency_ms === null || narrowed.latency === null ? null : stats.median_latency_ms * (narrowed.latency / Math.max(1, group.latency ?? narrowed.latency)),
          success: stats.success_rate,
          loss: stats.loss_pct,
        });
      }
    } else if (dimension === 'type') {
      for (const type of TYPES) {
        if (filters.type && !filters.type.includes(type)) continue;
        out.push(narrow(ctx, group, 'type', type));
      }
    } else {
      for (const version of ['4', '6']) {
        if (filters.ip && filters.ip !== version) continue;
        out.push(narrow(ctx, group, 'ip_version', version));
      }
    }
    if (out.length > MAX_GROUPS) break;
  }
  return out;
}

/**
 * Throughput tests are opt-in and run a few times a day, so only a quarter of the nodes of a group
 * report them. Their values are judged on those nodes alone, as on the server.
 */
function throughputCoverage(group: Group): { nodes: number; asns: number } {
  const nodes = Math.floor(group.nodes / 4);
  return { nodes, asns: Math.min(group.asns, Math.ceil(nodes / 2)) };
}

function values(
  group: Group,
  metrics: Metric[],
  measurements: number,
  withhold: boolean,
  withholdThroughput: boolean,
): Record<string, number | null> {
  const out: Record<string, number | null> = {};
  const latency = group.latency;
  for (const metric of metrics) {
    let value: number | null;
    switch (metric) {
      case 'measurements':
        value = measurements;
        break;
      case 'nodes':
        value = group.nodes;
        break;
      case 'asns':
        value = group.asns;
        break;
      case 'success_rate':
        value = group.success === null ? null : round(group.success, 4);
        break;
      case 'loss_pct':
        value = group.loss === null ? null : round(group.loss, 2);
        break;
      case 'latency_p50':
        value = latency === null ? null : round(latency, 2);
        break;
      case 'latency_p90':
        value = latency === null ? null : round(latency * 1.8, 2);
        break;
      case 'latency_p95':
        value = latency === null ? null : round(latency * 2.4, 2);
        break;
      case 'latency_p99':
        value = latency === null ? null : round(latency * 3.6, 2);
        break;
      case 'latency_avg':
        value = latency === null ? null : round(latency * 1.25, 2);
        break;
      case 'throughput_mbps':
        value = group.throughput === null || withholdThroughput ? null : round(group.throughput, 1);
        break;
      case 'throughput_upload_mbps':
        value = group.throughput === null || withholdThroughput ? null : round(group.throughput * 0.38, 1);
        break;
    }
    out[metric] = FACTS.has(metric) || !withhold || metric.startsWith('throughput_') ? value : null;
  }
  return out;
}

function row(
  group: Group,
  grouped: Set<Dimension>,
  metrics: Metric[],
  measurements: number,
  level: CoverageSummary['level'],
  throughputLevel: CoverageSummary['level'],
  time: number | null,
): ExploreRow {
  const withhold = level === 'insufficient';
  return {
    time: grouped.has('time') && time !== null ? iso(time) : null,
    target_id: grouped.has('target') ? (group.target?.id ?? null) : null,
    target: grouped.has('target') ? (group.target?.slug ?? null) : null,
    type: grouped.has('type') ? group.type : null,
    ip_version: grouped.has('ip_version') ? group.ip_version : null,
    country: grouped.has('country') ? group.country : null,
    asn: grouped.has('asn') ? group.asn : null,
    values: values(group, metrics, measurements, withhold, throughputLevel === 'insufficient'),
    nodes: group.nodes,
    coverage_level: level,
  };
}

function sortRows(rows: ExploreRow[], sort: Sort): ExploreRow[] {
  const by = (pick: (entry: ExploreRow) => number | null | undefined, desc: boolean) =>
    rows.sort((a, b) => {
      const left = pick(a);
      const right = pick(b);
      if (left === null || left === undefined) return right === null || right === undefined ? 0 : 1;
      if (right === null || right === undefined) return -1;
      return desc ? right - left : left - right;
    });
  switch (sort) {
    case 'time':
      return rows.sort((a, b) => (a.time ?? '').localeCompare(b.time ?? ''));
    case '-measurements':
      return by((entry) => entry.values.measurements ?? entry.nodes, true);
    case '-nodes':
      return by((entry) => entry.nodes, true);
    case 'success_rate':
      return by((entry) => entry.values.success_rate, false);
    case '-latency_p50':
      return by((entry) => entry.values.latency_p50, true);
  }
}

export function measurements(ctx: Ctx): Reply<ExploreResult> {
  const groupBy = readEnums(ctx, 'group_by', DIMENSIONS);
  const grouped = new Set<Dimension>(groupBy);
  const byTime = grouped.has('time');
  const wanted = readEnums(ctx, 'metric', METRICS);
  const metrics = METRICS.filter((metric) => (wanted.length > 0 ? wanted : DEFAULT_METRICS).includes(metric));
  const sortText = ctx.query.text('sort') ?? (byTime ? 'time' : '-measurements');
  if (!(SORTS as readonly string[]).includes(sortText)) {
    throw invalid('sort', 'must be one of: time, -measurements, -nodes, success_rate, -latency_p50');
  }
  const sort = sortText as Sort;
  if (byTime && sort !== 'time') throw invalid('sort', 'must be time when group_by contains time');
  if (!byTime && sort === 'time') throw invalid('sort', 'time needs group_by=time');
  const limitValue = ctx.query.number('limit') ?? 100;
  if (limitValue < 1 || limitValue > 1000) throw invalid('limit', 'must be between 1 and 1000');
  const limit = Math.floor(limitValue);
  const range = parseRange(ctx.query);
  const { step, ms } = RANGES[range];

  let groups = [baseGroup(ctx)];
  const dims = DIMENSIONS.filter((dimension): dimension is Exclude<Dimension, 'time'> => dimension !== 'time' && grouped.has(dimension));
  for (const dimension of dims) groups = expand(ctx, groups, dimension);
  const singleAsn = grouped.has('asn') || (ctx.query.list('asn')?.length ?? 0) === 1;
  // Within one network the number of networks cannot grow, so it does not count against coverage.
  const levelFor = (nodes: number, asns: number) => coverageLevel(nodes, singleAsn ? Math.max(3, asns) : asns);
  const levelOf = (group: Group) => levelFor(group.nodes, group.asns);
  const throughputLevelOf = (group: Group) => {
    const tested = throughputCoverage(group);
    return levelFor(tested.nodes, tested.asns);
  };

  let rows: ExploreRow[] = [];
  let truncated = false;
  if (byTime) {
    if (groups.length > MAX_SERIES) {
      throw validation(
        [{ field: 'group_by', message: `yields more than ${MAX_SERIES} series over time` }],
        'The query yields more than 20 series. Add filters or remove a dimension.',
      );
    }
    const times = bucketTimes(range, ctx.now);
    for (const group of groups) {
      const level = levelOf(group);
      const throughputLevel = throughputLevelOf(group);
      for (const start of times) {
        if (isGap(ctx.world.seed, `explore:${group.key}`, start, step)) continue;
        const wave = 1 + (noise(ctx.world.seed, `explore-t:${group.key}`, start / step) - 0.5) * 0.12;
        const bucket: Group = {
          ...group,
          latency: group.latency === null ? null : group.latency * wave,
          success: group.success === null ? null : clamp(group.success + (wave - 1) * 0.02, 0, 1),
          throughput: group.throughput === null ? null : group.throughput * (2 - wave),
        };
        rows.push(row(bucket, grouped, metrics, Math.round(group.rate * (step / 60_000)), level, throughputLevel, start));
      }
    }
  } else {
    rows = groups.map((group) =>
      row(group, grouped, metrics, Math.round(group.rate * (ms / 60_000)), levelOf(group), throughputLevelOf(group), null),
    );
    sortRows(rows, sort);
    if (rows.length > limit) {
      rows = rows.slice(0, limit);
      truncated = true;
    }
  }

  const total = groups.reduce(
    (sum, group) => ({ nodes: Math.max(sum.nodes, group.nodes), asns: Math.max(sum.asns, group.asns) }),
    { nodes: 0, asns: 0 },
  );
  const derived = derive(ctx.world);
  const coverage: CoverageSummary = {
    nodes_reporting: total.nodes,
    asns: total.asns,
    countries: Math.min(derived.countriesCovered, grouped.has('country') ? groups.length : Math.ceil(total.nodes / 4)),
    level: coverageLevel(total.nodes, total.asns),
  };
  return {
    data: {
      range,
      resolution: RANGES[range].resolution,
      group_by: DIMENSIONS.filter((dimension) => grouped.has(dimension)),
      metrics,
      rows,
      truncated,
    },
    meta: aggregateMeta(ctx, coverage),
  };
}
