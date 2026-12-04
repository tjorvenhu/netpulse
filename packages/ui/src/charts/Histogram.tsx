'use client';

import type { Series } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { useRef, useState, type KeyboardEvent } from 'react';

import { cx } from '../utils/cx';
import styles from './Histogram.module.css';
import { PlotFrame } from './PlotFrame';
import { extent, fraction, niceTicks } from './scale';
import shared from './shared.module.css';
import { chooseAxisFormat } from './timeseries-data';

export interface HistogramBin {
  from: number;
  to: number;
  count: number;
}

export interface HistogramMarker {
  value: number;
  /** Short, e.g. "p50". */
  label: string;
}

export interface HistogramProps {
  /** Bins in ascending order. Each bar spans its bin on the value axis, its height is the count. */
  bins: HistogramBin[];
  /** Unit of the bin edges. */
  unit?: Series['unit'];
  /** Height of the plot in pixels. Default 160. */
  height?: number;
  'aria-label': string;
  /** Thin vertical rules with a label, e.g. p50 and p95. */
  markers?: HistogramMarker[];
  className?: string;
}

const MARKER_INSET = 18;
const BAR_GAP = 1;
// A bin that holds something stays visible next to a tall neighbor: at least this share of the height.
const MIN_BAR_PERCENT = 0.75;

/**
 * Distribution of a measured value. Hover or focus on a bin shows its range and count. One
 * tab stop: the arrow keys walk the bins.
 */
export function Histogram({
  bins,
  unit,
  height = 160,
  'aria-label': label,
  markers,
  className,
}: HistogramProps) {
  const t = useSharedT();
  const formatters = useFormatters();
  const [active, setActive] = useState<number | null>(null);
  const [focusIndex, setFocusIndex] = useState(0);
  const hitsRef = useRef<HTMLDivElement>(null);

  if (bins.length === 0) {
    return (
      <div className={cx(styles.root, className)} role="group" aria-label={label}>
        <p className={styles.empty} style={{ height }}>
          <span className={cx(shared.hatch, styles.emptyMark)} aria-hidden="true" />
          {t('charts.noData')}
        </p>
      </div>
    );
  }

  const [dataFrom, dataTo] = extent(bins.flatMap((bin) => [bin.from, bin.to])) ?? [0, 1];
  const xValues = niceTicks(dataFrom, dataTo, 4);
  const x0 = xValues[0] ?? dataFrom;
  const x1 = xValues[xValues.length - 1] ?? dataTo;
  const xFormat = chooseAxisFormat(unit, Math.max(Math.abs(x0), Math.abs(x1)), formatters);

  const maxCount = bins.reduce((most, bin) => Math.max(most, bin.count), 0);
  const yValues = maxCount > 0 ? niceTicks(0, maxCount, 2) : [0, 1];
  const top = yValues[yValues.length - 1] ?? 1;
  const countTick = (count: number) =>
    top >= 10_000 ? formatters.compact(count) : formatters.integer(count);

  const withUnit = (text: string) => (xFormat.unit ? `${text} ${xFormat.unit}` : text);
  const geometry = bins.map((bin) => {
    const left = fraction(Math.min(bin.from, bin.to), x0, x1) * 100;
    const right = fraction(Math.max(bin.from, bin.to), x0, x1) * 100;
    const share = fraction(bin.count, 0, top) * 100;
    return {
      left,
      width: right - left,
      height: bin.count > 0 ? Math.max(share, MIN_BAR_PERCENT) : 0,
      range: t('charts.range', { from: xFormat.format(bin.from), to: xFormat.format(bin.to) }),
      count: formatters.integer(bin.count),
    };
  });

  const tabStop = Math.min(focusIndex, bins.length - 1);
  const onKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const last = bins.length - 1;
    let next = index;
    if (event.key === 'ArrowLeft') next = index - 1;
    else if (event.key === 'ArrowRight') next = index + 1;
    else if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = last;
    else return;
    event.preventDefault();
    next = Math.min(last, Math.max(0, next));
    const target = hitsRef.current?.children[next];
    if (target instanceof HTMLElement) target.focus();
  };

  const shownMarkers = (markers ?? []).filter((marker) => marker.value >= x0 && marker.value <= x1);
  const activeBin = active === null ? undefined : geometry[active];
  const flip = activeBin !== undefined && activeBin.left + activeBin.width / 2 > 50;

  return (
    <div className={cx(styles.root, className)} role="group" aria-label={label}>
      <PlotFrame
        height={height}
        yUnit={t('charts.count')}
        yTicks={yValues
          .filter((value) => Number.isInteger(value))
          .map((value) => ({ position: fraction(value, 0, top), label: countTick(value) }))}
        xTicks={xValues.map((value) => ({
          position: fraction(value, x0, x1),
          label: xFormat.format(value),
        }))}
        xUnit={xFormat.unit}
        topInset={shownMarkers.length > 0 ? MARKER_INSET : 0}
      >
        <svg className={styles.bars} width="100%" height="100%" aria-hidden="true" focusable="false">
          {geometry.map((bar, i) => (
            // The nested viewport clips the bar on the right, which leaves the gap to its neighbor.
            <svg key={i} x={`${bar.left}%`} width={`${bar.width}%`} height="100%">
              <rect
                className={cx(styles.bar, active === i && styles.barActive)}
                data-bin={i}
                x={BAR_GAP}
                y={`${100 - bar.height}%`}
                width="100%"
                height={`${bar.height}%`}
              />
            </svg>
          ))}
          {shownMarkers.map((marker) => {
            const x = `${fraction(marker.value, x0, x1) * 100}%`;
            return (
              <line
                key={`${marker.label}:${marker.value}`}
                className={styles.markerRule}
                x1={x}
                x2={x}
                y1={4 - MARKER_INSET}
                y2="100%"
              />
            );
          })}
        </svg>
        {shownMarkers.map((marker) => {
          const position = fraction(marker.value, x0, x1);
          return (
            <span
              key={`${marker.label}:${marker.value}`}
              className={cx(shared.axisText, styles.markerLabel)}
              data-flip={position > 0.8 || undefined}
              style={{ left: `${position * 100}%`, top: -MARKER_INSET }}
            >
              {marker.label}
              <span className="np-visually-hidden">: {withUnit(xFormat.format(marker.value))}</span>
            </span>
          );
        })}
        <div className={styles.hits} ref={hitsRef}>
          {geometry.map((bar, i) => (
            <button
              key={i}
              type="button"
              className={styles.hit}
              style={{ left: `${bar.left}%`, width: `${bar.width}%` }}
              tabIndex={i === tabStop ? 0 : -1}
              aria-label={t('charts.binLabel', {
                from: xFormat.format(bins[i]?.from ?? 0),
                to: withUnit(xFormat.format(bins[i]?.to ?? 0)),
                count: bar.count,
              })}
              onMouseEnter={() => setActive(i)}
              onMouseLeave={() => setActive((current) => (current === i ? null : current))}
              onFocus={() => {
                setActive(i);
                setFocusIndex(i);
              }}
              onBlur={() => setActive((current) => (current === i ? null : current))}
              onKeyDown={(event) => onKeyDown(event, i)}
            />
          ))}
        </div>
        {activeBin ? (
          <div
            className={cx(shared.tooltip, styles.tooltip)}
            data-flip={flip || undefined}
            style={{ left: `${flip ? activeBin.left : activeBin.left + activeBin.width}%` }}
          >
            <div className={shared.tooltipTitle}>{withUnit(activeBin.range)}</div>
            <div className={shared.tooltipRows} data-plain="true">
              <span className={shared.tooltipLabel}>{t('charts.count')}</span>
              <span className={shared.tooltipValue}>{activeBin.count}</span>
            </div>
          </div>
        ) : null}
      </PlotFrame>
    </div>
  );
}
