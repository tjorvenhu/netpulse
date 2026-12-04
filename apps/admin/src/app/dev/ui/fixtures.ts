import type {
  AchievementAward,
  AchievementDefinition,
  CoverageSummary,
  Freshness,
  NeedLevel,
  NodeStatus,
  ObservedState,
  Point,
  Problem,
  ScoreComponent,
  Series,
  Severity,
  TimeseriesResponse,
} from '@netpulse/api-client';
import type { DistinctionCategory } from '@netpulse/ui';

/**
 * Sample data of the component reference. Everything here is invented and deterministic: no
 * random numbers, fixed timestamps, reserved example values only (hostnames under .example,
 * addresses from 192.0.2.0/24 and 2001:db8::/32, AS numbers from 64496 to 64511). The page
 * labels it as demo data.
 */

export const OBSERVED_STATES: ObservedState[] = [
  'operational',
  'degraded',
  'outage',
  'unknown',
  'insufficient_data',
];

export const NODE_STATUSES: NodeStatus[] = [
  'online',
  'degraded',
  'offline',
  'pending',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];

export const SEVERITIES: Severity[] = ['informational', 'minor', 'moderate', 'major', 'critical'];

export const NEED_LEVELS: NeedLevel[] = ['none', 'low', 'medium', 'high', 'critical'];

export const SIZES = ['sm', 'md', 'lg'] as const;

// Time.

const MINUTE = 60_000;
/** Start of every sample series. */
export const SERIES_START = Date.UTC(2026, 10, 30, 0, 0, 0);

export function iso(ms: number): string {
  return new Date(ms).toISOString();
}

function round(value: number, digits = 1): number {
  const factor = 10 ** digits;
  return Math.round(value * factor) / factor;
}

/** A smooth curve with a ripple. The same index always gives the same value. */
function wave(index: number, base: number, swing: number, period: number, ripple: number): number {
  return base + swing * Math.sin(index / period) + ripple * Math.cos(index * 1.7);
}

function points(
  count: number,
  stepMinutes: number,
  value: (index: number) => number | null,
): Point[] {
  return Array.from({ length: count }, (_, index) => ({
    t: iso(SERIES_START + index * stepMinutes * MINUTE),
    v: value(index),
  }));
}

const COUNT = 48;
const STEP = 30;
const inGap = (index: number) => index >= 19 && index <= 24;

// Series.

/** One series with a stretch of nulls: the line breaks, the band shows "no data". */
export const LATENCY_WITH_GAP: Series[] = [
  {
    key: 'median',
    label: 'Median resolution time',
    unit: 'ms',
    points: points(COUNT, STEP, (i) => (inGap(i) ? null : round(wave(i, 24, 6, 5, 1.5)))),
  },
];

/** Two units on two axes, one of them with the same gap. */
export const LATENCY_AND_SUCCESS: Series[] = [
  {
    key: 'fra',
    label: 'fra-01.probe.example',
    unit: 'ms',
    points: points(COUNT, STEP, (i) => round(wave(i, 18, 4, 6, 1))),
  },
  {
    key: 'sin',
    label: 'sin-02.probe.example',
    unit: 'ms',
    points: points(COUNT, STEP, (i) => (inGap(i) ? null : round(wave(i + 9, 41, 9, 4, 2)))),
  },
  {
    key: 'success',
    label: 'Success rate',
    unit: 'ratio',
    points: points(COUNT, STEP, (i) => round(0.985 + 0.012 * Math.sin(i / 7), 4)),
  },
];

export const SERIES_ALL_NULL: Series[] = [
  {
    key: 'median',
    label: 'Median resolution time',
    unit: 'ms',
    points: points(COUNT, STEP, () => null),
  },
];

export const NO_SERIES: Series[] = [];

export const ANNOTATIONS: TimeseriesResponse['annotations'] = [
  {
    incident_id: '0195c7a0-0000-7000-8000-000000000001',
    public_id: 'INC-EXAMPLE-1',
    title: 'Elevated resolution time at resolver-a.example',
    severity: 'moderate',
    from: iso(SERIES_START + 30 * STEP * MINUTE),
    to: iso(SERIES_START + 36 * STEP * MINUTE),
  },
  {
    incident_id: '0195c7a0-0000-7000-8000-000000000002',
    public_id: 'INC-EXAMPLE-2',
    title: 'Packet loss toward AS64500',
    severity: 'major',
    from: iso(SERIES_START + 44 * STEP * MINUTE),
    to: null,
  },
];

export const PERCENTILES = Array.from({ length: COUNT }, (_, i) => {
  const median = round(wave(i, 32, 7, 5, 1.5));
  const empty = inGap(i);
  return {
    t: iso(SERIES_START + i * STEP * MINUTE),
    p5: empty ? null : round(median * 0.62),
    p50: empty ? null : median,
    p95: empty ? null : round(median * 1.9 + 3 * Math.cos(i)),
  };
});

export const SPARK_VALUES: (number | null)[] = Array.from({ length: 24 }, (_, i) =>
  round(wave(i, 20, 5, 3, 1.2)),
);
export const SPARK_WITH_GAP: (number | null)[] = SPARK_VALUES.map((value, i) =>
  i >= 9 && i <= 12 ? null : value,
);
export const SPARK_RISING: (number | null)[] = Array.from({ length: 24 }, (_, i) =>
  round(18 + i * 1.4 + 2 * Math.sin(i)),
);
export const SPARK_EMPTY: (number | null)[] = Array.from({ length: 24 }, () => null);
export const SPARK_POINTS: Point[] = points(24, 60, (i) => (i === 11 ? null : round(wave(i, 30, 8, 4, 1))));

export const HISTOGRAM_BINS = Array.from({ length: 16 }, (_, i) => ({
  from: i * 5,
  to: (i + 1) * 5,
  // A skewed bell: most results fall between 15 and 30 ms.
  count: Math.round(900 * Math.exp(-((i - 4) ** 2) / (i < 4 ? 3 : 14))),
}));
export const HISTOGRAM_MARKERS = [
  { value: 23, label: 'p50' },
  { value: 52, label: 'p95' },
];

export const BAR_ITEMS = [
  { id: '64496', label: 'Example Transit', detail: 'AS64496', value: 412, href: '#c-barlist' },
  { id: '64497', label: 'Example Broadband', detail: 'AS64497', value: 268, href: '#c-barlist' },
  { id: '64498', label: 'Example Mobile', detail: 'AS64498', value: 131 },
  { id: '64499', label: 'Example Hosting', detail: 'AS64499', value: null },
  { id: '64500', label: 'Example University', detail: 'AS64500', value: 57 },
  { id: '64501', label: 'Example Exchange', detail: 'AS64501', value: 22 },
  { id: '64502', label: 'Example Cloud', detail: 'AS64502', value: 9 },
];

export const HEATMAP_ROWS = [
  { id: 'fra', label: 'fra-01' },
  { id: 'ams', label: 'ams-01' },
  { id: 'nyc', label: 'nyc-03' },
  { id: 'sin', label: 'sin-02' },
  { id: 'syd', label: 'syd-01' },
];
export const HEATMAP_COLUMNS = Array.from({ length: 12 }, (_, i) => ({
  id: `h${i}`,
  label: `${String(i * 2).padStart(2, '0')}:00`,
}));
export const HEATMAP_CELLS: (number | null)[][] = HEATMAP_ROWS.map((_, r) =>
  HEATMAP_COLUMNS.map((__, c) =>
    // sin-02 did not report for three intervals.
    r === 3 && c >= 4 && c <= 6 ? null : Math.round(wave(c + r * 3, 30 + r * 14, 12, 2.5, 3)),
  ),
);

// Envelope metadata.

export const COVERAGE: Record<CoverageSummary['level'], CoverageSummary> = {
  enough: { nodes_reporting: 214, asns: 61, countries: 37, level: 'enough' },
  limited: { nodes_reporting: 12, asns: 5, countries: 4, level: 'limited' },
  insufficient: { nodes_reporting: 1, asns: 1, countries: 1, level: 'insufficient' },
};

const NEWEST = iso(SERIES_START + (COUNT - 1) * STEP * MINUTE);
export const FRESHNESS: Record<Freshness['state'], Freshness> = {
  live: { newest_data_at: NEWEST, lag_sec: 12, state: 'live' },
  delayed: { newest_data_at: NEWEST, lag_sec: 260, state: 'delayed' },
  stale: { newest_data_at: NEWEST, lag_sec: 5400, state: 'stale' },
  no_data: { newest_data_at: null, lag_sec: null, state: 'no_data' },
};

export const PROBLEM_UNAVAILABLE: Problem = {
  type: 'about:blank',
  title: 'Service Unavailable',
  status: 503,
  code: 'unavailable',
  detail: 'ClickHouse did not answer within 5 s.',
};

export const PROBLEM_FORBIDDEN: Problem = {
  type: 'about:blank',
  title: 'Forbidden',
  status: 403,
  code: 'forbidden',
};

export const PROBLEM_UNAUTHENTICATED: Problem = {
  type: 'about:blank',
  title: 'Unauthorized',
  status: 401,
  code: 'unauthenticated',
};

// Table rows.

export interface SampleNode {
  id: string;
  name: string;
  status: NodeStatus;
  country: string | null;
  asn: number | null;
  as_name: string | null;
  network_type: 'DC' | 'RES' | 'MOB' | 'EDU';
  ipv4: string;
  ipv6: string | null;
  version: string;
  latency_ms: number | null;
  success_rate: number | null;
  trend: (number | null)[];
  /** Minutes before the page was loaded. null: the node never reported. */
  heartbeat_min_ago: number | null;
}

const PLACES: [string, string | null, number | null, string | null, SampleNode['network_type']][] = [
  ['fra-01', 'DE', 64496, 'Example Transit', 'DC'],
  ['fra-02', 'DE', 64497, 'Example Broadband', 'RES'],
  ['ams-01', 'NL', 64496, 'Example Transit', 'DC'],
  ['lon-04', 'GB', 64498, 'Example Mobile', 'MOB'],
  ['nyc-03', 'US', 64499, 'Example Hosting', 'DC'],
  ['sfo-01', 'US', 64500, 'Example University', 'EDU'],
  ['gru-02', 'BR', 64501, 'Example Exchange', 'DC'],
  ['jnb-01', 'ZA', 64502, 'Example Cloud', 'DC'],
  ['sin-02', 'SG', 64503, 'Example Carrier', 'DC'],
  ['syd-01', 'AU', 64504, 'Example Net', 'RES'],
  ['nrt-05', 'JP', 64505, 'Example Fiber', 'RES'],
  ['uln-01', 'MN', null, null, 'MOB'],
  ['xxx-09', null, 64511, 'Example Lab', 'DC'],
  ['del-02', 'IN', 64506, 'Example Telecom', 'MOB'],
];

export const SAMPLE_NODES: SampleNode[] = PLACES.map(([place, country, asn, asName, type], i) => {
  const status = NODE_STATUSES[i % NODE_STATUSES.length] ?? 'online';
  const measuring = status === 'online' || status === 'degraded' || status === 'updating';
  return {
    id: `0195c7a0-1000-7000-8000-${String(i + 1).padStart(12, '0')}`,
    name: `${place.toLowerCase()}.probe.example`,
    status,
    country,
    asn,
    as_name: asName,
    network_type: type,
    ipv4: `192.0.2.${10 + i}`,
    ipv6: i % 4 === 3 ? null : `2001:db8:${(i + 1).toString(16)}::1`,
    version: i % 5 === 4 ? '1.3.9' : '1.4.2',
    latency_ms: measuring ? round(wave(i, 34, 18, 2, 4)) : null,
    success_rate: measuring ? round(0.97 + 0.028 * Math.abs(Math.sin(i)), 4) : null,
    trend: measuring
      ? Array.from({ length: 16 }, (_, k) => (i === 1 && k >= 6 && k <= 8 ? null : round(wave(k + i, 30, 8, 2, 2))))
      : SPARK_EMPTY,
    heartbeat_min_ago: status === 'pending' ? null : measuring ? 1 + (i % 3) : 90 * (i + 1),
  };
});

export const NO_NODES: SampleNode[] = [];

// Community.

export const ACHIEVEMENT_CATEGORIES: DistinctionCategory[] = [
  'founding',
  'coverage',
  'network',
  'longevity',
  'reliability',
  'quality',
  'milestone',
];

export const ACHIEVEMENT_DEFINITIONS: AchievementDefinition[] = [
  {
    key: 'founding_contributor',
    category: 'founding',
    name: 'Founding Contributor',
    description: 'Operated a validated node while the network was being founded. Carries the member number.',
    criteria: 'The member number is at most 100.',
    grades: 1,
    limited: true,
    held_by_share: null,
  },
  {
    key: 'network_pioneer',
    category: 'coverage',
    name: 'Network Pioneer',
    description: 'Operated the first validated node in a country or in a network.',
    criteria: 'Grade I: 1 first, grade II: 5 firsts, grade III: 15 firsts.',
    grades: 3,
    limited: false,
    held_by_share: 0.04,
  },
  {
    key: 'high_availability',
    category: 'reliability',
    name: 'High Availability',
    description: 'Kept a counted node online almost without interruption for 90 days.',
    criteria: 'Grade I: 99.5 % uptime, grade II: 99.9 % uptime over 90 days for one counted node.',
    grades: 2,
    limited: false,
    held_by_share: 0.31,
  },
  {
    key: 'ipv6_pioneer',
    category: 'network',
    name: 'IPv6 Pioneer',
    description: 'Brought working IPv6 measurements to a country where they were missing or rare.',
    criteria: 'Operated the first validated node with working IPv6 in a country.',
    grades: 1,
    limited: false,
    held_by_share: 0.06,
  },
];

export const ACHIEVEMENT_AWARDS: AchievementAward[] = [
  { key: 'founding_contributor', grade: 0, awarded_at: '2026-03-02T09:00:00Z', context: { member_number: 87 } },
  { key: 'network_pioneer', grade: 1, awarded_at: '2026-05-18T14:30:00Z', context: { country: 'MN', firsts: 2 } },
  { key: 'high_availability', grade: 2, awarded_at: '2026-09-01T00:00:00Z', context: { uptime_percent: 99.93 } },
  { key: 'ipv6_pioneer', grade: 0, awarded_at: '2026-10-11T06:15:00Z', context: { country: 'MN' } },
];

export const NO_AWARDS: AchievementAward[] = [];

export const SCORE_COMPONENTS: ScoreComponent[] = [
  {
    key: 'reliability',
    label: 'Reliability',
    value: 0.92,
    points: 276,
    max_points: 300,
    explanation: '3 of 4 nodes were online more than 99 % of the last 30 days.',
  },
  {
    key: 'data_quality',
    label: 'Data quality',
    value: 0.88,
    points: 176,
    max_points: 200,
    explanation: '0.4 % of the results of the last 30 days failed a plausibility check.',
  },
  {
    key: 'coverage',
    label: 'Coverage',
    value: 0.5,
    points: 100,
    max_points: 200,
    explanation: 'One node closes an open coverage need. Three are in well covered places.',
  },
  {
    key: 'network_diversity',
    label: 'Network diversity',
    value: 0.4,
    points: 60,
    max_points: 150,
    explanation: 'The nodes measure from 2 networks. One of them has no other node.',
  },
  {
    key: 'longevity',
    label: 'Longevity',
    value: 0.6,
    points: 90,
    max_points: 150,
    explanation: 'Contributing for 9 months without a break longer than 7 days.',
  },
];

export const SCORE_TOTAL = SCORE_COMPONENTS.reduce((sum, component) => sum + component.points, 0);

export const SCORE_COMPONENTS_NEW: ScoreComponent[] = SCORE_COMPONENTS.map((component) => ({
  ...component,
  value: 0,
  points: 0,
  explanation: 'Not enough days of data yet.',
}));
