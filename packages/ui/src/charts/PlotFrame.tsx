import type { ReactNode } from 'react';

import { cx } from '../utils/cx';
import styles from './PlotFrame.module.css';
import shared from './shared.module.css';

export interface FrameTick {
  /** 0..1 along the axis: from the bottom for y, from the left for x. */
  position: number;
  label: string;
}

export interface PlotFrameProps {
  /** Height of the plot in pixels, without the x axis. */
  height: number;
  yTicks: FrameTick[];
  /** Stated once above the y axis. */
  yUnit?: string;
  xTicks: FrameTick[];
  /** Stated once, after the last x tick. */
  xUnit?: string;
  /** Room above the top of the scale, e.g. for marker labels. */
  topInset?: number;
  /** Drawn inside the scale box: 0..100 % of it is the full range of both axes. */
  children: ReactNode;
}

/**
 * Axes and grid of the small SVG charts, in the axis style of TimeSeriesChart: hairline grid,
 * mono 11 px labels, units stated once. The labels are HTML text, so they keep their size
 * whatever the width of the plot. Internal to the charts.
 */
export function PlotFrame({
  height,
  yTicks,
  yUnit,
  xTicks,
  xUnit,
  topInset = 0,
  children,
}: PlotFrameProps) {
  const widest = yTicks.reduce(
    (longest, tick) => (tick.label.length > longest.length ? tick.label : longest),
    '',
  );
  const lastX = xTicks.length - 1;

  return (
    <div className={styles.frame}>
      {yUnit ? (
        <span className={cx(shared.axisText, styles.yUnit)} aria-hidden="true">
          {yUnit}
        </span>
      ) : null}
      <div className={styles.yAxis} style={{ height }} aria-hidden="true">
        <span className={cx(shared.axisText, styles.sizer)}>{widest}</span>
        <div className={styles.scale} style={{ top: topInset }}>
          {yTicks.map((tick) => (
            <span
              key={tick.position}
              className={cx(shared.axisText, styles.yTick)}
              style={{ bottom: `${tick.position * 100}%` }}
            >
              {tick.label}
            </span>
          ))}
        </div>
      </div>
      <div className={styles.plot} style={{ height }}>
        <div className={styles.scale} style={{ top: topInset }}>
          {yTicks.map((tick) => (
            <span
              key={tick.position}
              className={styles.gridLine}
              style={{ bottom: `${tick.position * 100}%` }}
            />
          ))}
          {children}
        </div>
      </div>
      <div className={styles.xAxis} aria-hidden="true">
        {xTicks.map((tick, i) => (
          <span
            key={tick.position}
            className={cx(shared.axisText, styles.xTick)}
            data-edge={tick.position < 0.04 ? 'start' : tick.position > 0.96 ? 'end' : undefined}
            style={{ left: `${tick.position * 100}%` }}
          >
            {tick.label}
            {i === lastX && xUnit ? <span className={shared.unit}>{xUnit}</span> : null}
          </span>
        ))}
      </div>
    </div>
  );
}
