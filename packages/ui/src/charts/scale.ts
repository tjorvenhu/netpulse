import type { Formatters, ValueParts } from '@netpulse/i18n';

import type { SeriesUnit } from './timeseries-data';

/** Small numeric helpers of the SVG charts. No DOM, no React. */

const NICE = [1, 2, 2.5, 5, 10];

function niceStep(raw: number): number {
  const power = 10 ** Math.floor(Math.log10(raw));
  const fraction = raw / power;
  const nice = NICE.find((candidate) => candidate >= fraction - 1e-9) ?? 10;
  return nice * power;
}

function nextNiceStep(step: number): number {
  const power = 10 ** Math.floor(Math.log10(step) + 1e-9);
  const fraction = step / power;
  const next = NICE.find((candidate) => candidate > fraction + 1e-9);
  return next === undefined ? 2 * power * 10 : next * power;
}

function clean(value: number): number {
  return Number(value.toPrecision(12));
}

/**
 * Round tick values that enclose [min, max], with at most `maxIntervals` steps between them.
 * The first and last tick are the ends of the axis. A flat range is widened so that the one
 * value does not sit on the edge.
 */
export function niceTicks(min: number, max: number, maxIntervals: number): number[] {
  if (!Number.isFinite(min) || !Number.isFinite(max)) return [0, 1];
  let lo = Math.min(min, max);
  let hi = Math.max(min, max);
  if (lo === hi) {
    const pad = lo === 0 ? 1 : Math.abs(lo) * 0.1;
    lo = lo >= 0 && lo - pad < 0 ? 0 : lo - pad;
    hi += pad;
  }
  const intervals = Math.max(1, Math.floor(maxIntervals));
  let step = niceStep((hi - lo) / intervals);
  let first = Math.floor(lo / step + 1e-9);
  let last = Math.ceil(hi / step - 1e-9);
  while (last - first > intervals) {
    step = nextNiceStep(step);
    first = Math.floor(lo / step + 1e-9);
    last = Math.ceil(hi / step - 1e-9);
  }
  const ticks: number[] = [];
  for (let i = first; i <= last; i += 1) ticks.push(clean(i * step));
  return ticks;
}

/** Position of a value inside [min, max] as a fraction, clamped to 0..1. */
export function fraction(value: number, min: number, max: number): number {
  if (!(max > min)) return 0;
  return Math.min(1, Math.max(0, (value - min) / (max - min)));
}

export const RAMP_STEPS = 6;

/**
 * Step of the sequential ramp (1 dark to 6 bright) for a value between min and max. Values
 * outside are clamped to the ends. A flat range has one class, the middle one.
 */
export function rampStep(value: number, min: number, max: number): number {
  if (!(max > min)) return 3;
  const index = Math.floor(fraction(value, min, max) * RAMP_STEPS);
  return Math.min(RAMP_STEPS, index + 1);
}

/** Smallest and largest number in a list that may hold nulls. null when it holds no number. */
export function extent(values: Iterable<number | null | undefined>): [number, number] | null {
  let min = Infinity;
  let max = -Infinity;
  for (const value of values) {
    if (value == null || !Number.isFinite(value)) continue;
    if (value < min) min = value;
    if (value > max) max = value;
  }
  return min <= max ? [min, max] : null;
}

/** Number of categorical series colors (`--np-chart-1..8`). */
export const SERIES_COLORS = 8;

/**
 * Dash pattern of a series by its position. The first four lines are solid. From the fifth on
 * the colors alone are too close for some readers, so the line pattern carries identity too.
 * Past the eighth series there is no further color: those lines are neutral and dotted.
 */
export function seriesDash(index: number): number[] | undefined {
  if (index < 4) return undefined;
  if (index >= SERIES_COLORS) return [1, 3];
  return index % 2 === 0 ? [6, 3] : [2, 3];
}

/** A value and its unit, kept apart for typesetting. Without a unit: the plain number. */
export function valueParts(
  value: number,
  unit: SeriesUnit | undefined,
  formatters: Pick<Formatters, 'unit' | 'number'>,
): ValueParts {
  if (unit) return formatters.unit(value, unit);
  return { value: formatters.number(value, { maximumFractionDigits: 2 }), unit: '' };
}

/** "12.4 ms" as one string, for accessible names and summaries. */
export function valueText(parts: ValueParts): string {
  return parts.unit ? `${parts.value} ${parts.unit}` : parts.value;
}
