import type { Severity } from '@netpulse/api-client/types';
import type { Formatters } from '@netpulse/i18n';
import type uPlot from 'uplot';

import { CHART_SERIES_TOKENS, readToken, readTokens } from '../utils/tokens';
import { seriesDash } from './scale';
import {
  chooseAxisFormat,
  formatTimeTick,
  type AxisSide,
  type ChartAnnotation,
  type ChartTimeZone,
  type SeriesUnit,
  type TimeRange,
} from './timeseries-data';

/**
 * The uPlot side of TimeSeriesChart: options, canvas drawing and the few calls the component
 * makes on a live plot. No React in here. Colors arrive as token values read at run time.
 */

export interface PlotTokens {
  grid: string;
  axis: string;
  nodata: string;
  hatchLine: string;
  surface: string;
  fontMono: string;
  series: string[];
  severity: Record<Severity, string>;
}

export function readPlotTokens(element: Element): PlotTokens {
  const base = readTokens(
    {
      grid: '--np-chart-grid',
      axis: '--np-chart-axis',
      nodata: '--np-chart-nodata',
      hatchLine: '--np-hatch-line',
      surface: '--np-bg',
      fontMono: '--np-font-mono',
    },
    element,
  );
  const severity = readTokens(
    {
      informational: '--np-sev-informational',
      minor: '--np-sev-minor',
      moderate: '--np-sev-moderate',
      major: '--np-sev-major',
      critical: '--np-sev-critical',
    },
    element,
  );
  return {
    ...base,
    severity,
    series: CHART_SERIES_TOKENS.map((name) => readToken(name, element)),
  };
}

export interface PlotSeriesSpec {
  label: string;
  side: AxisSide;
  /** Position of the series in the `series` prop. Decides color and dash, so a hidden neighbor never repaints it. */
  colorIndex: number;
  show: boolean;
}

/** What the drawing and the event hooks read at the moment they run. */
export interface PlotLive {
  series: PlotSeriesSpec[];
  leftUnit: SeriesUnit | null;
  rightUnit: SeriesUnit | null;
  height: number;
  annotations: readonly ChartAnnotation[];
  gaps: readonly TimeRange[];
  showNoDataBand: boolean;
  onRangeSelect: ((from: Date, to: Date) => void) | undefined;
}

export interface PlotHover {
  /** Index on the shared time axis. */
  index: number;
  /** Horizontal position of that timestamp, in CSS pixels from the left edge of the chart. */
  x: number;
  /** True in the right half of the plot: the tooltip goes to the left of the crosshair. */
  flip: boolean;
}

export interface PlotSpec {
  width: number;
  zone: ChartTimeZone;
  yMin: number | undefined;
  yMax: number | undefined;
  /** True when a range handler is set: dragging selects a range and does not zoom. */
  brush: boolean;
  /** The fade under the line. Only for a chart with exactly one series. */
  fade: boolean;
  formatters: Formatters;
  tokens: PlotTokens;
  live: () => PlotLive;
  onHover: (hover: PlotHover | null) => void;
  onZoom: (zoomed: boolean) => void;
  /** Largest absolute value of a y scale, so the unit label can follow the axis. */
  onScale: (side: AxisSide, maxAbs: number) => void;
  /** Width of the axis areas left and right of the plot, in CSS pixels. */
  onLayout: (left: number, right: number) => void;
}

const AXIS_FONT_PX = 11;
const AXIS_CHAR_PX = 6.7;
const HATCH_STEP_PX = 7;

function scaleKey(side: AxisSide): 'y' | 'y2' {
  return side === 'left' ? 'y' : 'y2';
}

function seriesColor(tokens: PlotTokens, index: number): string {
  return tokens.series[index] ?? tokens.axis;
}

/** A token color with an alpha, for canvas gradient stops. */
export function withAlpha(color: string, alpha: number): string {
  const hex = /^#([0-9a-f]{6})$/i.exec(color)?.[1];
  if (hex) {
    const n = Number.parseInt(hex, 16);
    return `rgba(${n >> 16}, ${(n >> 8) & 255}, ${n & 255}, ${alpha})`;
  }
  return `color-mix(in srgb, ${color} ${Math.round(alpha * 100)}%, transparent)`;
}

function scaleMaxAbs(u: uPlot, key: string): number {
  const scale = u.scales[key];
  return Math.max(Math.abs(scale?.min ?? 0), Math.abs(scale?.max ?? 0));
}

function xExtent(u: uPlot): [number, number] | null {
  const xs = u.data[0];
  const first = xs?.[0];
  const last = xs?.[xs.length - 1];
  return first != null && last != null ? [first, last] : null;
}

function isZoomed(u: uPlot): boolean {
  const all = xExtent(u);
  const { min, max } = u.scales.x ?? {};
  if (!all || min == null || max == null || !(all[1] > all[0])) return false;
  const tolerance = (all[1] - all[0]) * 1e-6;
  return min > all[0] + tolerance || max < all[1] - tolerance;
}

function drawHatch(
  ctx: CanvasRenderingContext2D,
  tokens: PlotTokens,
  pxRatio: number,
  x: number,
  y: number,
  width: number,
  height: number,
): void {
  const step = HATCH_STEP_PX * pxRatio;
  ctx.save();
  ctx.beginPath();
  ctx.rect(x, y, width, height);
  ctx.clip();
  ctx.fillStyle = tokens.nodata;
  ctx.globalAlpha = 0.55;
  ctx.fillRect(x, y, width, height);
  ctx.globalAlpha = 1;
  ctx.strokeStyle = tokens.hatchLine;
  ctx.lineWidth = pxRatio;
  ctx.beginPath();
  // Anchored to the canvas, not to the band, so that neighboring bands share one pattern.
  for (let i = Math.floor((x - height) / step) * step; i < x + width; i += step) {
    ctx.moveTo(i, y + height);
    ctx.lineTo(i + height, y);
  }
  ctx.stroke();
  ctx.restore();
}

/** Drawn after grid and axes, before the series: "no data" bands and incident ranges. */
function drawBackdrop(u: uPlot, pxRatio: number, tokens: PlotTokens, live: PlotLive): void {
  const { ctx, bbox } = u;
  if (!(bbox.width > 0) || !(bbox.height > 0)) return;
  const left = bbox.left;
  const right = bbox.left + bbox.width;

  const span = (from: number, to: number): [number, number] | null => {
    const x0 = u.valToPos(from, 'x', true);
    const x1 = u.valToPos(to, 'x', true);
    if (!(x1 >= left) || !(x0 <= right)) return null;
    return [Math.max(left, x0), Math.min(right, x1)];
  };

  if (live.showNoDataBand) {
    for (const gap of live.gaps) {
      const range = span(gap.from, gap.to);
      if (range && range[1] > range[0]) {
        drawHatch(ctx, tokens, pxRatio, range[0], bbox.top, range[1] - range[0], bbox.height);
      }
    }
  }

  ctx.save();
  for (const annotation of live.annotations) {
    const from = Date.parse(annotation.from) / 1000;
    // An ongoing incident has no end: its range runs to the right edge of the plot.
    const to = annotation.to === null ? Infinity : Date.parse(annotation.to) / 1000;
    const range = span(from, to);
    if (!range) continue;
    const width = Math.max(range[1] - range[0], pxRatio);
    ctx.fillStyle = tokens.severity[annotation.severity] ?? tokens.axis;
    ctx.globalAlpha = 0.1;
    ctx.fillRect(range[0], bbox.top, width, bbox.height);
    ctx.globalAlpha = 1;
    ctx.fillRect(range[0], bbox.top, width, 2 * pxRatio);
    if (u.valToPos(from, 'x', true) >= left) {
      const flag = 6 * pxRatio;
      ctx.beginPath();
      ctx.moveTo(range[0], bbox.top);
      ctx.lineTo(range[0] + flag, bbox.top);
      ctx.lineTo(range[0], bbox.top + flag);
      ctx.closePath();
      ctx.fill();
    }
  }
  ctx.restore();
}

/**
 * A value with a null on both sides has no line to belong to. uPlot would draw nothing for
 * it, so these points are drawn as dots even when the plot is too dense for regular points.
 */
function isolatedPoints(u: uPlot, seriesIdx: number, show: boolean): number[] | null {
  if (show) return null;
  const column = u.data[seriesIdx];
  const [first, last] = u.series[seriesIdx]?.idxs ?? [0, -1];
  if (!column) return null;
  const out: number[] = [];
  for (let i = first; i <= last; i += 1) {
    if (column[i] != null && column[i - 1] == null && column[i + 1] == null) out.push(i);
  }
  return out.length > 0 ? out : null;
}

export function buildPlotOptions(UPlot: typeof uPlot, spec: PlotSpec): uPlot.Options {
  const { tokens, formatters, zone } = spec;
  const live = spec.live();
  const font = `${AXIS_FONT_PX}px ${tokens.fontMono || 'monospace'}`;
  const unitOf = (side: AxisSide) => (side === 'left' ? live.leftUnit : live.rightUnit);

  const yRange =
    (side: AxisSide) =>
    (_u: uPlot, dataMin: number | null, dataMax: number | null): uPlot.Range.MinMax => {
      let lo = 0;
      let hi = 1;
      if (dataMin != null && dataMax != null) {
        const [min, max] = UPlot.rangeNum(dataMin, dataMax, 0.1, true);
        lo = min ?? dataMin;
        hi = max ?? dataMax;
        // Padding must not invent values that cannot exist: nothing below 0, no share above 100 %.
        if (dataMin >= 0 && lo < 0) lo = 0;
        const unit = unitOf(side);
        const cap = unit === 'percent' ? 100 : unit === 'ratio' ? 1 : null;
        if (cap !== null && dataMax <= cap && hi > cap) hi = cap;
      }
      if (side === 'left') {
        if (spec.yMin !== undefined) lo = spec.yMin;
        if (spec.yMax !== undefined) hi = spec.yMax;
      }
      if (!(hi > lo)) hi = lo + 1;
      return [lo, hi];
    };

  const yAxis = (side: AxisSide): uPlot.Axis => ({
    scale: scaleKey(side),
    side: side === 'left' ? 3 : 1,
    stroke: tokens.axis,
    font,
    gap: 6,
    space: 36,
    size: (_u, values) => {
      const longest = (values ?? []).reduce((max, value) => Math.max(max, value.length), 0);
      return Math.max(28, Math.ceil(longest * AXIS_CHAR_PX) + 12);
    },
    values: (u, splits) => {
      const key = scaleKey(side);
      // With every series of this axis hidden there is no scale to label.
      if (!u.series.some((series, i) => i > 0 && series.scale === key && series.show)) {
        return splits.map(() => '');
      }
      const format = chooseAxisFormat(unitOf(side), scaleMaxAbs(u, key), formatters);
      return splits.map(format.format);
    },
    // One grid only. Lines of a second scale would not line up with the first.
    grid: side === 'left' ? { stroke: tokens.grid, width: 1 } : { show: false },
    ticks: { show: false },
  });

  const hasRight = live.rightUnit !== null;

  return {
    width: spec.width,
    height: live.height,
    tzDate:
      zone === 'utc'
        ? (seconds) => UPlot.tzDate(new Date(seconds * 1000), 'Etc/UTC')
        : (seconds) => new Date(seconds * 1000),
    padding: [10, hasRight ? 0 : 16, 0, 0],
    legend: { show: false },
    scales: {
      x: { time: true },
      y: { range: yRange('left') },
      ...(hasRight ? { y2: { range: yRange('right') } } : {}),
    },
    axes: [
      {
        scale: 'x',
        stroke: tokens.axis,
        font,
        gap: 4,
        size: 24,
        space: 72,
        values: (_u, splits, _axisIdx, _space, step) =>
          splits.map((seconds) => formatTimeTick(seconds, step, zone, formatters)),
        grid: { show: false },
        ticks: { show: true, size: 4, width: 1, stroke: tokens.grid },
      },
      yAxis('left'),
      ...(hasRight ? [yAxis('right')] : []),
    ],
    series: [
      {},
      ...live.series.map((series): uPlot.Series => {
        const color = seriesColor(tokens, series.colorIndex);
        const dash = seriesDash(series.colorIndex);
        return {
          label: series.label,
          scale: scaleKey(series.side),
          show: series.show,
          stroke: color,
          width: 1.5,
          // null is "no data": the line breaks, it is never bridged.
          spanGaps: false,
          ...(dash ? { dash } : {}),
          ...(spec.fade
            ? {
                fill: (u: uPlot) => {
                  const top = u.bbox.top;
                  const bottom = u.bbox.top + u.bbox.height;
                  if (!Number.isFinite(top) || !Number.isFinite(bottom) || !color) return 'transparent';
                  const gradient = u.ctx.createLinearGradient(0, top, 0, bottom);
                  gradient.addColorStop(0, withAlpha(color, 0.16));
                  gradient.addColorStop(1, withAlpha(color, 0));
                  return gradient;
                },
              }
            : {}),
          points: { size: 5, stroke: color, fill: color, filter: isolatedPoints },
        };
      }),
    ],
    cursor: {
      x: true,
      y: false,
      points: {
        size: 7,
        width: 2,
        stroke: tokens.surface,
        fill: (_u, seriesIdx) => seriesColor(tokens, live.series[seriesIdx - 1]?.colorIndex ?? 0),
      },
      drag: { x: true, y: false, setScale: !spec.brush, dist: 4 },
    },
    hooks: {
      drawAxes: [
        (u) => {
          const ratio = UPlot.pxRatio || 1;
          const left = Math.round(u.bbox.left / ratio);
          const right = Math.round(u.width - (u.bbox.left + u.bbox.width) / ratio);
          if (Number.isFinite(left) && Number.isFinite(right)) spec.onLayout(left, right);
          drawBackdrop(u, ratio, tokens, spec.live());
        },
      ],
      setCursor: [
        (u) => {
          const index = u.cursor.idx;
          const time = index == null ? null : u.data[0]?.[index];
          if (index == null || time == null || (u.cursor.left ?? -1) < 0) {
            spec.onHover(null);
            return;
          }
          const x = u.valToPos(time, 'x');
          spec.onHover({ index, x: u.over.offsetLeft + x, flip: x > u.over.clientWidth / 2 });
        },
      ],
      setSelect: [
        (u) => {
          const handler = spec.live().onRangeSelect;
          if (!handler || !(u.select.width > 0)) return;
          const from = u.posToVal(u.select.left, 'x');
          const to = u.posToVal(u.select.left + u.select.width, 'x');
          u.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false);
          if (Number.isFinite(from) && Number.isFinite(to)) {
            handler(new Date(from * 1000), new Date(to * 1000));
          }
        },
      ],
      setScale: [
        (u, key) => {
          if (key === 'x') spec.onZoom(isZoomed(u));
          else if (key === 'y') spec.onScale('left', scaleMaxAbs(u, key));
          else if (key === 'y2') spec.onScale('right', scaleMaxAbs(u, key));
        },
      ],
    },
  };
}

/** New data for a live plot. A zoomed chart keeps its time range. */
export function applyPlotData(u: uPlot, data: uPlot.AlignedData): void {
  const { min, max } = u.scales.x ?? {};
  if (isZoomed(u) && min != null && max != null) {
    u.setData(data, false);
    u.setScale('x', { min, max });
  } else {
    u.setData(data);
  }
}

export function resetPlotZoom(u: uPlot): void {
  const all = xExtent(u);
  if (all) u.setScale('x', { min: all[0], max: all[1] });
}

export function hidePlotCursor(u: uPlot): void {
  u.setCursor({ left: -10, top: -10 });
}

export type CursorMove = 'previous' | 'next' | 'first' | 'last';

/** Moves the crosshair point by point inside the visible time range. */
export function movePlotCursor(u: uPlot, current: number | null, move: CursorMove): void {
  const xs = u.data[0];
  if (!xs || xs.length === 0) return;
  const [first, last] = u.series[0]?.idxs ?? [0, xs.length - 1];
  let next: number;
  switch (move) {
    case 'previous':
      next = (current ?? last + 1) - 1;
      break;
    case 'next':
      next = (current ?? first - 1) + 1;
      break;
    case 'first':
      next = first;
      break;
    case 'last':
      next = last;
      break;
  }
  next = Math.min(last, Math.max(first, next));
  const time = xs[next];
  if (time == null) return;
  u.setCursor({ left: u.valToPos(time, 'x'), top: u.over.clientHeight / 2 });
}
