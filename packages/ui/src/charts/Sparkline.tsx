import type { Point } from '@netpulse/api-client/types';

import { cx } from '../utils/cx';
import { extent } from './scale';
import styles from './Sparkline.module.css';

export type SparklineTone = 'accent' | 'neutral' | 'warn' | 'crit';

export interface SparklineProps {
  /** Values in order, or points with a time. null is "no data" and breaks the line. */
  points: (number | null)[] | Point[];
  /** Default 96. */
  width?: number;
  /** Default 24. */
  height?: number;
  /**
   * Default 'neutral'. Color means a state in this interface: use 'accent' for the one live
   * series of a view, 'warn' and 'crit' only when the row is in that state.
   */
  tone?: SparklineTone;
  /** Without a label the sparkline is decoration next to a value that is written out. */
  'aria-label'?: string;
  /** Fixed ends of the value scale. Default: the extent of the data. */
  min?: number;
  max?: number;
  /** Marks the last point with a dot. Nothing is marked when the last point is null. */
  showLast?: boolean;
  className?: string;
}

export interface SparklineGeometry {
  /** One path per unbroken run of two or more values. */
  paths: string[];
  /** Values with no neighbor: drawn as dots. */
  dots: { x: number; y: number }[];
  last: { x: number; y: number } | null;
}

const PAD = 2;
const HATCH_STEP = 7;

function round(value: number): number {
  return Math.round(value * 100) / 100;
}

/** Geometry of a sparkline. Pure, so the gap rule can be tested without a DOM. */
export function sparklineGeometry(
  points: readonly (number | null | Point)[],
  width: number,
  height: number,
  min?: number,
  max?: number,
): SparklineGeometry {
  const values = points.map((point) => {
    const value = typeof point === 'object' && point !== null ? point.v : point;
    return typeof value === 'number' && Number.isFinite(value) ? value : null;
  });
  const times = points.map((point) =>
    typeof point === 'object' && point !== null ? Date.parse(point.t) : Number.NaN,
  );
  // Real times place the points when they are usable. Otherwise the points are evenly spaced.
  const timed =
    times.length > 1 &&
    times.every((time, i) => Number.isFinite(time) && (i === 0 || time > (times[i - 1] ?? Infinity)));
  const xs = timed ? times : times.map((_, i) => i);

  const range = extent(values);
  const lo = min ?? range?.[0] ?? 0;
  const hi = max ?? range?.[1] ?? 0;
  const x0 = xs[0] ?? 0;
  const x1 = xs[xs.length - 1] ?? 0;
  const innerWidth = Math.max(0, width - 2 * PAD);
  const innerHeight = Math.max(0, height - 2 * PAD);

  const place = (i: number, value: number) => ({
    x: round(x1 > x0 ? PAD + (((xs[i] ?? x0) - x0) / (x1 - x0)) * innerWidth : width / 2),
    y: round(
      hi > lo
        ? PAD + (1 - Math.min(1, Math.max(0, (value - lo) / (hi - lo)))) * innerHeight
        : height / 2,
    ),
  });

  const geometry: SparklineGeometry = { paths: [], dots: [], last: null };
  let run: { x: number; y: number }[] = [];
  const flush = () => {
    const first = run[0];
    if (run.length === 1 && first) geometry.dots.push(first);
    else if (run.length > 1) {
      geometry.paths.push(run.map((p, i) => `${i === 0 ? 'M' : 'L'}${p.x} ${p.y}`).join(' '));
    }
    run = [];
  };
  values.forEach((value, i) => {
    if (value === null) flush();
    else run.push(place(i, value));
  });
  flush();

  const lastIndex = values.length - 1;
  const lastValue = values[lastIndex];
  if (lastValue != null) geometry.last = place(lastIndex, lastValue);
  return geometry;
}

function hatchPath(width: number, height: number): string {
  let d = '';
  for (let x = -height; x < width; x += HATCH_STEP) d += `M${x} ${height}L${x + height} 0`;
  return d;
}

/**
 * A word-sized line for a table cell or next to a figure. No axes, no interaction: the value
 * it belongs to is written next to it. Without any value it shows the "no data" hatch.
 */
export function Sparkline({
  points,
  width = 96,
  height = 24,
  tone = 'neutral',
  'aria-label': label,
  min,
  max,
  showLast = false,
  className,
}: SparklineProps) {
  const geometry = sparklineGeometry(points, width, height, min, max);
  const empty = geometry.paths.length === 0 && geometry.dots.length === 0;
  const lastIsDot = geometry.dots.some(
    (dot) => dot.x === geometry.last?.x && dot.y === geometry.last?.y,
  );

  return (
    <svg
      className={cx(styles.sparkline, styles[tone], className)}
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      data-nodata={empty || undefined}
      focusable="false"
      {...(label ? { role: 'img', 'aria-label': label } : { 'aria-hidden': true })}
    >
      {empty ? (
        <>
          <rect className={styles.nodata} width={width} height={height} />
          <path className={styles.hatch} d={hatchPath(width, height)} />
        </>
      ) : null}
      {geometry.paths.map((d, i) => (
        <path key={i} className={styles.line} d={d} data-segment="" />
      ))}
      {geometry.dots.map((dot, i) => (
        <circle key={i} className={styles.dot} cx={dot.x} cy={dot.y} r="1.5" data-point="isolated" />
      ))}
      {showLast && geometry.last && !lastIsDot ? (
        <circle className={styles.dot} cx={geometry.last.x} cy={geometry.last.y} r="2" data-point="last" />
      ) : null}
    </svg>
  );
}
