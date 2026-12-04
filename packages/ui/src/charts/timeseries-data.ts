import type { Point, Series, TimeseriesResponse } from '@netpulse/api-client/types';
import type { Formatters } from '@netpulse/i18n';

/**
 * Pure data logic of the time based charts. No DOM, no React.
 *
 * The rule that runs through all of it: `null` is "no data". A null is never turned into 0 and
 * never bridged by a line.
 */

export type SeriesUnit = Series['unit'];
export type ChartTimeZone = 'utc' | 'local';
export type ChartAnnotation = TimeseriesResponse['annotations'][number];

export interface AlignedSeries {
  /** Unix seconds, ascending, without duplicates. */
  times: number[];
  /** One array per input series, each as long as `times`. A missing timestamp is null. */
  values: (number | null)[][];
}

/** Start and end of a stretch of the time axis, in unix seconds. */
export interface TimeRange {
  from: number;
  to: number;
}

function toSeconds(iso: string): number {
  return Date.parse(iso) / 1000;
}

/**
 * Puts several series onto one time axis: the union of all timestamps. Where a series has no
 * point at a timestamp, its value there is null. Points with an unreadable timestamp are
 * dropped, values that are not finite numbers become null.
 */
export function alignSeries(series: readonly Pick<Series, 'points'>[]): AlignedSeries {
  const seen = new Set<number>();
  for (const s of series) {
    for (const point of s.points) {
      const t = toSeconds(point.t);
      if (Number.isFinite(t)) seen.add(t);
    }
  }
  const times = [...seen].sort((a, b) => a - b);
  const index = new Map<number, number>();
  times.forEach((t, i) => index.set(t, i));

  const values = series.map((s) => {
    const column = new Array<number | null>(times.length).fill(null);
    for (const point of s.points) {
      const i = index.get(toSeconds(point.t));
      if (i === undefined) continue;
      column[i] = typeof point.v === 'number' && Number.isFinite(point.v) ? point.v : null;
    }
    return column;
  });

  return { times, values };
}

/**
 * The stretches where every visible series is null. A stretch reaches from the last timestamp
 * with data to the next one with data, which is exactly where no line is drawn. At the edges
 * it starts or ends at the first or last timestamp. Hidden series do not count. Without a
 * visible series there is nothing to claim, so the result is empty.
 */
export function gapRanges(
  times: readonly number[],
  values: readonly (readonly (number | null)[])[],
  visible?: readonly boolean[],
): TimeRange[] {
  const columns = values.filter((_, i) => visible?.[i] ?? true);
  const last = times.length - 1;
  if (columns.length === 0 || last < 0) return [];

  const ranges: TimeRange[] = [];
  let start = -1;
  for (let i = 0; i <= times.length; i += 1) {
    const empty = i <= last && columns.every((column) => column[i] == null);
    if (empty && start === -1) start = i;
    if (!empty && start !== -1) {
      const from = times[Math.max(0, start - 1)];
      const to = times[Math.min(last, i)];
      if (from !== undefined && to !== undefined && to > from) ranges.push({ from, to });
      start = -1;
    }
  }
  return ranges;
}

/** Index of the timestamp closest to `t`. -1 for an empty axis. Ties go to the earlier one. */
export function nearestIndex(times: readonly number[], t: number): number {
  const n = times.length;
  if (n === 0) return -1;
  let lo = 0;
  let hi = n - 1;
  while (hi - lo > 1) {
    const mid = (lo + hi) >> 1;
    if ((times[mid] ?? Infinity) <= t) lo = mid;
    else hi = mid;
  }
  const a = times[lo] ?? Infinity;
  const b = times[hi] ?? Infinity;
  return Math.abs(b - t) < Math.abs(t - a) ? hi : lo;
}

/** The last point that holds a value. null when the series has none. */
export function lastValue(points: readonly Point[]): { t: string; v: number } | null {
  for (let i = points.length - 1; i >= 0; i -= 1) {
    const point = points[i];
    if (point && typeof point.v === 'number' && Number.isFinite(point.v)) {
      return { t: point.t, v: point.v };
    }
  }
  return null;
}

export type AxisSide = 'left' | 'right';

export interface AxisAssignment {
  left: SeriesUnit | null;
  right: SeriesUnit | null;
  /** Per series: its axis, or null when its unit is a third one and the series is not drawn. */
  sides: (AxisSide | null)[];
}

/**
 * A chart has at most two y axes. The first unit in series order goes left, the second right.
 * Series of any further unit get no axis and are not drawn.
 */
export function assignAxes(series: readonly Pick<Series, 'unit'>[]): AxisAssignment {
  let left: SeriesUnit | null = null;
  let right: SeriesUnit | null = null;
  const sides = series.map((s): AxisSide | null => {
    if (left === null || left === s.unit) {
      left = s.unit;
      return 'left';
    }
    if (right === null || right === s.unit) {
      right = s.unit;
      return 'right';
    }
    return null;
  });
  return { left, right, sides };
}

export interface AxisFormat {
  /** Stated once next to the axis. Empty for plain counts. */
  unit: string;
  /** A tick label without the unit. */
  format: (value: number) => string;
}

const BYTE_UNITS = ['B', 'kB', 'MB', 'GB', 'TB', 'PB'] as const;
const TICK_DIGITS: Intl.NumberFormatOptions = { maximumFractionDigits: 3 };

/**
 * Picks how the ticks of one axis are written, from the unit of its series and the largest
 * absolute value on the axis. The whole axis uses one scale (all ticks in ms, or all in s),
 * so the unit can be stated once.
 */
export function chooseAxisFormat(
  unit: SeriesUnit | null | undefined,
  maxAbs: number,
  formatters: Pick<Formatters, 'number' | 'compact'>,
): AxisFormat {
  const plain = (value: number) => formatters.number(value, TICK_DIGITS);
  const counted = (value: number) => (maxAbs >= 10_000 ? formatters.compact(value) : plain(value));
  switch (unit) {
    case 'ms':
      return maxAbs >= 10_000
        ? { unit: 's', format: (value) => plain(value / 1000) }
        : { unit: 'ms', format: plain };
    case 'percent':
      return { unit: '%', format: plain };
    case 'ratio':
      return { unit: '%', format: (value) => plain(value * 100) };
    case 'count':
      return { unit: '', format: counted };
    case 'per_sec':
      return { unit: '/s', format: counted };
    case 'per_minute':
      return { unit: '/min', format: counted };
    case 'megabytes':
    case 'bytes': {
      const factor = unit === 'megabytes' ? 1e6 : 1;
      let index = 0;
      let scaled = Math.abs(maxAbs) * factor;
      while (scaled >= 1000 && index < BYTE_UNITS.length - 1) {
        scaled /= 1000;
        index += 1;
      }
      const divisor = 1000 ** index / factor;
      return { unit: BYTE_UNITS[index] ?? 'B', format: (value) => plain(value / divisor) };
    }
    default:
      return { unit: '', format: plain };
  }
}

/** The largest absolute value in a set of columns. 0 when there is none. */
export function maxAbsValue(columns: readonly (readonly (number | null)[])[]): number {
  let max = 0;
  for (const column of columns) {
    for (const value of column) {
      if (value != null && Math.abs(value) > max) max = Math.abs(value);
    }
  }
  return max;
}

const MINUTE = 60;
const HOUR = 3600;
const DAY = 86_400;
// Consecutive steps are at most 2.5 times apart, so a range never drops from many ticks to one.
const TIME_STEPS = [
  ...[1, 2, 5, 10, 15, 30],
  ...[1, 2, 5, 10, 15, 30].map((n) => n * MINUTE),
  ...[1, 2, 3, 6, 12].map((n) => n * HOUR),
  ...[1, 2, 4, 7, 14, 30, 60, 90, 180, 365].map((n) => n * DAY),
];

/**
 * Tick positions on a time axis: multiples of a round step (seconds, minutes, hours, days), at
 * most `maxCount` of them. `offsetSeconds` is the distance of the shown zone from UTC, so that
 * ticks fall on round local times.
 */
export function timeTicks(
  from: number,
  to: number,
  maxCount: number,
  offsetSeconds = 0,
): { ticks: number[]; step: number } {
  const span = to - from;
  if (!(span > 0) || maxCount < 1) return { ticks: Number.isFinite(from) ? [from] : [], step: 0 };
  let step = TIME_STEPS[TIME_STEPS.length - 1] ?? 365 * DAY;
  for (const candidate of TIME_STEPS) {
    if (Math.floor(span / candidate) + 1 <= maxCount) {
      step = candidate;
      break;
    }
  }
  while (Math.floor(span / step) + 1 > maxCount) step *= 2;
  const ticks: number[] = [];
  const first = Math.ceil((from + offsetSeconds) / step) * step - offsetSeconds;
  for (let t = first; t <= to; t += step) ticks.push(t);
  return { ticks, step };
}

/**
 * One tick label on a time axis in the given zone. Time of day for steps below a day, with the
 * date in place of midnight, so a change of day is visible. The date alone for longer steps.
 */
export function formatTimeTick(
  seconds: number,
  stepSeconds: number,
  zone: ChartTimeZone,
  formatters: Pick<Formatters, 'stamp' | 'clock'>,
): string {
  const options = { timeZone: zone === 'utc' ? 'UTC' : 'local' };
  const ms = seconds * 1000;
  const monthDay = formatters.stamp(ms, options).slice(5, 10);
  if (stepSeconds >= 86_400) return monthDay;
  if (stepSeconds < 60) return formatters.clock(ms, { ...options, seconds: true });
  const time = formatters.clock(ms, { ...options, seconds: false });
  return time === '00:00' ? monthDay : time;
}

/** The annotation whose range holds `seconds`. `to: null` is ongoing and has no end. */
export function annotationAt(
  annotations: readonly ChartAnnotation[] | undefined,
  seconds: number,
): ChartAnnotation | null {
  if (!annotations) return null;
  for (const annotation of annotations) {
    const from = toSeconds(annotation.from);
    const to = annotation.to === null ? Infinity : toSeconds(annotation.to);
    if (seconds >= from && seconds <= to) return annotation;
  }
  return null;
}
