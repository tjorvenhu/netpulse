'use client';

import type { Series } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { useId, useMemo, useState, useSyncExternalStore, type KeyboardEvent, type PointerEvent } from 'react';

import { cx } from '../utils/cx';
import { SeriesKey, ValueText } from './internal';
import styles from './PercentileBand.module.css';
import { PlotFrame } from './PlotFrame';
import { extent, fraction, niceTicks, valueText } from './scale';
import shared from './shared.module.css';
import {
  chooseAxisFormat,
  formatTimeTick,
  nearestIndex,
  timeTicks,
  type ChartTimeZone,
} from './timeseries-data';

export interface PercentilePoint {
  t: string;
  p5: number | null;
  p50: number | null;
  p95: number | null;
}

export interface PercentileBandProps {
  /** null is "no data": band and median break there. */
  points: PercentilePoint[];
  unit: Series['unit'];
  /** Height of the plot in pixels. Default 160. */
  height?: number;
  'aria-label': string;
  /** Zone of the time axis and the tooltip. Default 'utc'. */
  timeZone?: ChartTimeZone;
  className?: string;
}

interface Row {
  time: number;
  p5: number | null;
  p50: number | null;
  p95: number | null;
}

// The plot is drawn in a fixed box and stretched to its place. Strokes do not scale with it.
const VIEW_WIDTH = 1000;
const VIEW_HEIGHT = 100;

function finite(value: number | null): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

function round(value: number): number {
  return Math.round(value * 100) / 100;
}

/** Unbroken runs of rows that pass the test. Each null ends a run. */
function runs(rows: readonly Row[], test: (row: Row) => boolean): number[][] {
  const out: number[][] = [];
  let run: number[] = [];
  rows.forEach((row, i) => {
    if (test(row)) run.push(i);
    else if (run.length > 0) {
      out.push(run);
      run = [];
    }
  });
  if (run.length > 0) out.push(run);
  return out;
}

export interface PercentileGeometry {
  /** Closed shapes between p5 and p95, one per unbroken run. */
  bands: string[];
  /** A run of one point has no area: a vertical stroke from p5 to p95. */
  stems: string[];
  /** Median lines, one per unbroken run. */
  medians: string[];
  /** A median without neighbors: a dot. */
  dots: string[];
}

/** Paths of band and median in the fixed drawing box. Pure. */
export function percentileGeometry(
  points: readonly PercentilePoint[],
): PercentileGeometry & { rows: Row[]; yTicks: number[] } {
  const rows = points
    .map((point) => ({
      time: Date.parse(point.t) / 1000,
      p5: finite(point.p5),
      p50: finite(point.p50),
      p95: finite(point.p95),
    }))
    .filter((row) => Number.isFinite(row.time))
    .sort((a, b) => a.time - b.time);

  const range = extent(rows.flatMap((row) => [row.p5, row.p50, row.p95]));
  const yTicks = range ? niceTicks(range[0], range[1], 2) : [0, 1];
  const y0 = yTicks[0] ?? 0;
  const y1 = yTicks[yTicks.length - 1] ?? 1;
  const t0 = rows[0]?.time ?? 0;
  const t1 = rows[rows.length - 1]?.time ?? 0;

  const x = (i: number) =>
    round(t1 > t0 ? fraction(rows[i]?.time ?? t0, t0, t1) * VIEW_WIDTH : VIEW_WIDTH / 2);
  const y = (value: number | null | undefined) =>
    round((1 - fraction(value ?? y0, y0, y1)) * VIEW_HEIGHT);

  const geometry: PercentileGeometry = { bands: [], stems: [], medians: [], dots: [] };
  for (const run of runs(rows, (row) => row.p5 !== null && row.p95 !== null)) {
    const first = run[0];
    if (first === undefined) continue;
    if (run.length === 1) {
      geometry.stems.push(`M${x(first)} ${y(rows[first]?.p95)}L${x(first)} ${y(rows[first]?.p5)}`);
      continue;
    }
    const upper = run.map((i, n) => `${n === 0 ? 'M' : 'L'}${x(i)} ${y(rows[i]?.p95)}`);
    const lower = [...run].reverse().map((i) => `L${x(i)} ${y(rows[i]?.p5)}`);
    geometry.bands.push(`${upper.join('')}${lower.join('')}Z`);
  }
  for (const run of runs(rows, (row) => row.p50 !== null)) {
    const first = run[0];
    if (first === undefined) continue;
    if (run.length === 1) {
      geometry.dots.push(`M${x(first)} ${y(rows[first]?.p50)}L${x(first)} ${y(rows[first]?.p50)}`);
      continue;
    }
    geometry.medians.push(
      run.map((i, n) => `${n === 0 ? 'M' : 'L'}${x(i)} ${y(rows[i]?.p50)}`).join(''),
    );
  }
  return { ...geometry, rows, yTicks };
}

const subscribeNever = () => () => {};

/**
 * The spread of a value over time: the band from p5 to p95 and the median as a line. Axes in
 * the style of TimeSeriesChart. Hover or the arrow keys read the three values at a time.
 */
export function PercentileBand({
  points,
  unit,
  height = 160,
  'aria-label': label,
  timeZone: requestedZone = 'utc',
  className,
}: PercentileBandProps) {
  // The zone of the server is not the zone of the browser: local times only after hydration,
  // UTC on the server and in the first render, or the hydration fails.
  const inBrowser = useSyncExternalStore(subscribeNever, () => true, () => false);
  const timeZone = inBrowser ? requestedZone : 'utc';
  const t = useSharedT();
  const formatters = useFormatters();
  const summaryId = useId();
  const [active, setActive] = useState<number | null>(null);

  const model = useMemo(() => percentileGeometry(points), [points]);
  const { rows, yTicks } = model;
  const times = useMemo(() => rows.map((row) => row.time), [rows]);

  const y0 = yTicks[0] ?? 0;
  const y1 = yTicks[yTicks.length - 1] ?? 1;
  const t0 = times[0] ?? 0;
  const t1 = times[times.length - 1] ?? 0;
  const hasData = rows.some((row) => row.p5 !== null || row.p50 !== null || row.p95 !== null);

  const axis = chooseAxisFormat(unit, Math.max(Math.abs(y0), Math.abs(y1)), formatters);
  const zoneOption = timeZone === 'utc' ? 'UTC' : 'local';
  const stamp = (seconds: number) =>
    formatters.stamp(seconds * 1000, { timeZone: zoneOption, seconds: seconds % 60 !== 0 });
  const offset = timeZone === 'utc' ? 0 : -new Date(t0 * 1000).getTimezoneOffset() * 60;
  const ticks = timeTicks(t0, t1, 5, offset);
  const xPosition = (seconds: number) => (t1 > t0 ? fraction(seconds, t0, t1) : 0.5);

  const activeRow = active === null ? undefined : rows[active];
  const activeX = activeRow ? xPosition(activeRow.time) : 0;
  const parts = (value: number) => formatters.unit(value, unit);
  const said = (value: number | null) => (value === null ? t('charts.noData') : valueText(parts(value)));
  const tooltipRows = activeRow
    ? [
        { id: 'p95', label: t('charts.p95'), value: activeRow.p95 },
        { id: 'p50', label: t('charts.median'), value: activeRow.p50 },
        { id: 'p5', label: t('charts.p5'), value: activeRow.p5 },
      ]
    : [];

  let lastMedian: number | null = null;
  for (const row of rows) if (row.p50 !== null) lastMedian = row.p50;
  const summary =
    rows.length === 0
      ? t('charts.noDataRange')
      : [
          t('charts.summary', { series: 1, points: rows.length, from: stamp(t0), to: stamp(t1) }),
          lastMedian === null
            ? `${t('charts.median')}: ${t('charts.noData')}`
            : t('charts.lastMedian', { value: valueText(parts(lastMedian)) }),
          t('charts.keyboardHint'),
        ].join('. ');
  const liveText = activeRow
    ? [stamp(activeRow.time), ...tooltipRows.map((row) => `${row.label}: ${said(row.value)}`)].join('. ')
    : '';

  const onPointerMove = (event: PointerEvent<HTMLDivElement>) => {
    const box = event.currentTarget.getBoundingClientRect();
    if (!(box.width > 0)) return;
    const index = nearestIndex(times, t0 + ((event.clientX - box.left) / box.width) * (t1 - t0));
    setActive(index < 0 ? null : index);
  };

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const last = rows.length - 1;
    if (last < 0) return;
    let next: number;
    if (event.key === 'ArrowLeft') next = (active ?? last + 1) - 1;
    else if (event.key === 'ArrowRight') next = (active ?? -1) + 1;
    else if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = last;
    else if (event.key === 'Escape') {
      setActive(null);
      return;
    } else return;
    event.preventDefault();
    setActive(Math.min(last, Math.max(0, next)));
  };

  return (
    <div className={cx(styles.root, className)}>
      <div className={shared.legend}>
        <span className={shared.legendItem}>
          <SeriesKey index={0} />
          {t('charts.median')}
        </span>
        <span className={shared.legendItem}>
          <span className={styles.bandKey} aria-hidden="true" />
          {t('charts.band')}
        </span>
      </div>

      <PlotFrame
        height={height}
        yUnit={axis.unit}
        yTicks={yTicks.map((value) => ({ position: fraction(value, y0, y1), label: axis.format(value) }))}
        xTicks={ticks.ticks.map((seconds) => ({
          position: xPosition(seconds),
          label: formatTimeTick(seconds, ticks.step, timeZone, formatters),
        }))}
      >
        <svg
          className={styles.drawing}
          viewBox={`0 0 ${VIEW_WIDTH} ${VIEW_HEIGHT}`}
          preserveAspectRatio="none"
          aria-hidden="true"
          focusable="false"
        >
          {model.bands.map((d, i) => (
            <path key={i} className={styles.band} d={d} data-band="" />
          ))}
          {model.stems.map((d, i) => (
            <path key={i} className={styles.stem} d={d} />
          ))}
          {model.medians.map((d, i) => (
            <path key={i} className={styles.median} d={d} data-median="" />
          ))}
          {model.dots.map((d, i) => (
            <path key={i} className={styles.medianDot} d={d} />
          ))}
        </svg>
        {!hasData ? <p className={styles.empty}>{t('charts.noDataRange')}</p> : null}
        {activeRow ? (
          <span className={styles.crosshair} style={{ left: `${activeX * 100}%` }} />
        ) : null}
        {activeRow && activeRow.p50 !== null ? (
          <span
            className={styles.point}
            style={{
              left: `${activeX * 100}%`,
              top: `${(1 - fraction(activeRow.p50, y0, y1)) * 100}%`,
            }}
          />
        ) : null}
        {/* The figure takes focus and arrow keys so that its values can be read without a pointer. */}
        {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
        <div
          className={styles.surface}
          role="img"
          aria-label={label}
          aria-describedby={summaryId}
          // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
          tabIndex={0}
          onPointerMove={onPointerMove}
          onPointerLeave={() => setActive(null)}
          onBlur={() => setActive(null)}
          onKeyDown={onKeyDown}
        />
        {activeRow ? (
          <div
            className={cx(shared.tooltip, styles.tooltip)}
            data-flip={activeX > 0.5 || undefined}
            style={{ left: `${activeX * 100}%` }}
          >
            <div className={shared.tooltipTitle}>{stamp(activeRow.time)}</div>
            <div className={shared.tooltipRows}>
              {tooltipRows.map((row) => (
                <div key={row.id} className={shared.tooltipRow}>
                  {row.id === 'p50' ? <SeriesKey index={0} /> : <span className={styles.bandKey} />}
                  <span className={shared.tooltipLabel}>{row.label}</span>
                  <span className={cx(shared.tooltipValue, row.value === null && shared.noData)}>
                    {row.value === null ? t('charts.noData') : <ValueText parts={parts(row.value)} />}
                  </span>
                </div>
              ))}
            </div>
          </div>
        ) : null}
      </PlotFrame>

      <p id={summaryId} className="np-visually-hidden">
        {summary}
      </p>
      <div className="np-visually-hidden" aria-live="polite">
        {liveText}
      </div>
    </div>
  );
}
