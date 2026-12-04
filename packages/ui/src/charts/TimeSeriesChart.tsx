'use client';

import type { Series, TimeseriesResponse } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
} from 'react';
import type uPlot from 'uplot';

import { DemoTag } from '../components/Demo/DemoTag';
import { cx } from '../utils/cx';
import { SeriesKey, ValueText } from './internal';
import { valueText } from './scale';
import shared from './shared.module.css';
import {
  alignSeries,
  annotationAt,
  assignAxes,
  chooseAxisFormat,
  gapRanges,
  lastValue,
  maxAbsValue,
  type AxisSide,
  type ChartTimeZone,
} from './timeseries-data';
import {
  applyPlotData,
  buildPlotOptions,
  hidePlotCursor,
  movePlotCursor,
  readPlotTokens,
  resetPlotZoom,
  type CursorMove,
  type PlotHover,
  type PlotLive,
} from './timeseries-plot';
import styles from './TimeSeriesChart.module.css';

export interface TimeSeriesChartProps {
  /**
   * The series to draw. A point with `v: null` is "no data": the line breaks there. Pass a
   * stable array (the one from the API response), not one built on every render.
   *
   * Units: a chart has at most two y axes. The first unit goes left, the second right. Series
   * of a third unit are not drawn and their legend entry says so. Up to eight series get their
   * own color, any further one is neutral and dotted.
   */
  series: Series[];
  /** Incidents as shaded ranges with a marker on top. `to: null` is ongoing and runs to the right edge. */
  annotations?: TimeseriesResponse['annotations'];
  'aria-label': string;
  /** Height of the plot in pixels. Default 240. */
  height?: number;
  /** Hatched band where every visible series is null. */
  showNoDataBand?: boolean;
  /** Default: shown for more than one series. Click or Enter toggles a series. */
  legend?: boolean;
  /** Controlled time zone of axis and tooltip. */
  timeZone?: ChartTimeZone;
  /** Default 'utc'. */
  defaultTimeZone?: ChartTimeZone;
  onTimeZoneChange?: (zone: ChartTimeZone) => void;
  /** Default true. */
  showTimeZoneToggle?: boolean;
  /** Fixed ends of the left axis. */
  yMin?: number;
  yMax?: number;
  /**
   * Range brush: dragging selects a time range and calls this. Without it, dragging zooms and
   * the chart offers "Reset zoom".
   */
  onRangeSelect?: (from: Date, to: Date) => void;
  /** Without data: a skeleton of the plot. With data: the last render stays, dimmed. */
  loading?: boolean;
  /** Marks the chart as demo data. */
  demo?: boolean;
  title?: string;
  className?: string;
}

const FALLBACK_WIDTH = 640;
// Distance between the tick labels and the plot. The unit above an axis lines up with its labels.
const AXIS_GAP = 6;
const ZONES = ['utc', 'local'] as const;

const subscribeNever = () => () => {};
const KEY_MOVES: Record<string, CursorMove> = {
  ArrowLeft: 'previous',
  ArrowRight: 'next',
  Home: 'first',
  End: 'last',
};
const EMPTY_LIVE: PlotLive = {
  series: [],
  leftUnit: null,
  rightUnit: null,
  height: 240,
  annotations: [],
  gaps: [],
  showNoDataBand: false,
  onRangeSelect: undefined,
};

function sameHover(a: PlotHover | null, b: PlotHover | null): boolean {
  if (a === null || b === null) return a === b;
  return a.index === b.index && a.x === b.x && a.flip === b.flip;
}

/**
 * Time series on a shared time axis, drawn with uPlot. One crosshair, one tooltip that lists
 * every series at the hovered time. The canvas is created in the browser only: on the server
 * and before the first effect the frame and a skeleton are rendered.
 */
export function TimeSeriesChart({
  series: given,
  annotations,
  'aria-label': ariaLabel,
  height = 240,
  showNoDataBand = false,
  legend,
  timeZone,
  defaultTimeZone = 'utc',
  onTimeZoneChange,
  showTimeZoneToggle = true,
  yMin,
  yMax,
  onRangeSelect,
  loading = false,
  demo = false,
  title,
  className,
}: TimeSeriesChartProps) {
  const t = useSharedT();
  const formatters = useFormatters();
  const summaryId = useId();
  const series = useMemo(
    () =>
      given.map((s) => {
        const label = t.dynamic(`charts.series.${s.key}`, undefined, s.label);
        return label === s.label ? s : { ...s, label };
      }),
    [given, t],
  );

  const [innerZone, setInnerZone] = useState<ChartTimeZone>(defaultTimeZone);
  // The zone of the server is not the zone of the browser: local times only after hydration,
  // UTC on the server and in the first render, or the hydration fails.
  const inBrowser = useSyncExternalStore(subscribeNever, () => true, () => false);
  const zone = inBrowser ? (timeZone ?? innerZone) : 'utc';
  const [hiddenKeys, setHiddenKeys] = useState<ReadonlySet<string>>(() => new Set());
  const [hover, setHover] = useState<PlotHover | null>(null);
  const [zoomed, setZoomed] = useState(false);
  const [scaleMax, setScaleMax] = useState<Record<AxisSide, number | null>>({
    left: null,
    right: null,
  });
  const [plot, setPlot] = useState<uPlot | null>(null);
  const [axisWidth, setAxisWidth] = useState<Record<AxisSide, number> | null>(null);

  const mountRef = useRef<HTMLDivElement>(null);
  const instanceRef = useRef<uPlot | null>(null);
  const liveRef = useRef<PlotLive>(EMPTY_LIVE);
  const dataRef = useRef<uPlot.AlignedData>([[]]);
  const appliedRef = useRef<uPlot.AlignedData | null>(null);

  const aligned = useMemo(() => alignSeries(series), [series]);
  const axes = useMemo(() => assignAxes(series), [series]);
  const plotData = useMemo<uPlot.AlignedData>(
    () => [aligned.times, ...aligned.values.filter((_, i) => axes.sides[i] != null)],
    [aligned, axes],
  );
  const plotSeries = useMemo(
    () =>
      series.flatMap((s, i) => {
        const side = axes.sides[i];
        return side ? [{ label: s.label, side, colorIndex: i, show: !hiddenKeys.has(s.key) }] : [];
      }),
    [series, axes, hiddenKeys],
  );
  const gaps = useMemo(
    () =>
      gapRanges(
        aligned.times,
        aligned.values,
        series.map((s, i) => axes.sides[i] != null && !hiddenKeys.has(s.key)),
      ),
    [aligned, axes, series, hiddenKeys],
  );
  const dataMax = useMemo(
    () => ({
      left: maxAbsValue(aligned.values.filter((_, i) => axes.sides[i] === 'left')),
      right: maxAbsValue(aligned.values.filter((_, i) => axes.sides[i] === 'right')),
    }),
    [aligned, axes],
  );
  const hasData = useMemo(
    () => aligned.values.some((column) => column.some((value) => value != null)),
    [aligned],
  );

  // What makes a different plot: the set of series, their names and units.
  const structureKey = series.map((s) => `${s.key}\u0000${s.label}\u0000${s.unit}`).join('\u0001');
  const brush = onRangeSelect !== undefined;
  const fade = series.length === 1;

  useEffect(() => {
    liveRef.current = {
      series: plotSeries,
      leftUnit: axes.left,
      rightUnit: axes.right,
      height,
      annotations: annotations ?? [],
      gaps,
      showNoDataBand,
      onRangeSelect,
    };
    dataRef.current = plotData;
  });

  // uPlot touches `window` when its module loads, so it is imported here and never on the server.
  useEffect(() => {
    const mount = mountRef.current;
    if (!mount) return;
    let cancelled = false;
    let instance: uPlot | null = null;
    import('uplot')
      .then((module) => {
        if (cancelled) return;
        const UPlot = module.default;
        setHover(null);
        setZoomed(false);
        const options = buildPlotOptions(UPlot, {
          width: mount.clientWidth || FALLBACK_WIDTH,
          zone,
          yMin,
          yMax,
          brush,
          fade,
          formatters,
          tokens: readPlotTokens(mount),
          live: () => liveRef.current,
          onHover: (next) => setHover((previous) => (sameHover(previous, next) ? previous : next)),
          onZoom: setZoomed,
          onScale: (side, maxAbs) =>
            setScaleMax((previous) =>
              previous[side] === maxAbs ? previous : { ...previous, [side]: maxAbs },
            ),
          onLayout: (left, right) =>
            setAxisWidth((previous) =>
              previous?.left === left && previous.right === right ? previous : { left, right },
            ),
        });
        instance = new UPlot(options, dataRef.current, mount);
        appliedRef.current = dataRef.current;
        instanceRef.current = instance;
        setPlot(instance);
      })
      .catch((error: unknown) => {
        console.error('TimeSeriesChart: the plot could not be created', error);
      });
    return () => {
      cancelled = true;
      if (instance) {
        if (instanceRef.current === instance) instanceRef.current = null;
        instance.destroy();
      }
    };
  }, [structureKey, zone, yMin, yMax, brush, fade, formatters]);

  useEffect(() => {
    if (!plot || instanceRef.current !== plot || appliedRef.current === plotData) return;
    appliedRef.current = plotData;
    applyPlotData(plot, plotData);
  }, [plot, plotData]);

  useEffect(() => {
    if (!plot || instanceRef.current !== plot) return;
    liveRef.current.series.forEach((spec, i) => {
      const current = plot.series[i + 1];
      if (current && current.show !== spec.show) plot.setSeries(i + 1, { show: spec.show });
    });
  }, [plot, hiddenKeys]);

  // Bands and incident ranges are drawn from the live values: a redraw picks them up.
  useEffect(() => {
    if (!plot || instanceRef.current !== plot) return;
    plot.redraw(false);
  }, [plot, annotations, gaps, showNoDataBand]);

  useEffect(() => {
    const mount = mountRef.current;
    if (!plot || !mount || instanceRef.current !== plot) return;
    const fit = () => {
      const width = mount.clientWidth;
      if (width > 0 && (width !== plot.width || height !== plot.height)) {
        plot.setSize({ width, height });
      }
    };
    fit();
    const observer = new ResizeObserver(fit);
    observer.observe(mount);
    return () => observer.disconnect();
  }, [plot, height]);

  const selectZone = (next: ChartTimeZone) => {
    if (timeZone === undefined) setInnerZone(next);
    onTimeZoneChange?.(next);
  };

  const toggleSeries = (key: string) => {
    setHiddenKeys((previous) => {
      const next = new Set(previous);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  };

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const u = instanceRef.current;
    if (!u) return;
    if (event.key === 'Escape') {
      hidePlotCursor(u);
      return;
    }
    const move = KEY_MOVES[event.key];
    if (!move) return;
    event.preventDefault();
    movePlotCursor(u, hover?.index ?? null, move);
  };

  const zoneOption = zone === 'utc' ? 'UTC' : 'local';
  const stamp = (seconds: number) =>
    formatters.stamp(seconds * 1000, { timeZone: zoneOption, seconds: seconds % 60 !== 0 });

  const unitLabel = (side: AxisSide): string => {
    const unit = axes[side];
    if (!unit) return '';
    return chooseAxisFormat(unit, scaleMax[side] ?? dataMax[side], formatters).unit;
  };
  const sideShown = (side: AxisSide) => plotSeries.some((s) => s.side === side && s.show);
  const leftUnitLabel = sideShown('left') ? unitLabel('left') : '';
  const rightUnitLabel = sideShown('right') ? unitLabel('right') : '';

  const firstTime = aligned.times[0];
  const lastTime = aligned.times[aligned.times.length - 1];
  const summary =
    firstTime === undefined || lastTime === undefined
      ? t('charts.noDataRange')
      : [
          t('charts.summary', {
            series: series.length,
            points: aligned.times.length,
            from: stamp(firstTime),
            to: stamp(lastTime),
          }),
          ...series.map((s) => {
            const last = lastValue(s.points);
            return last
              ? t('charts.lastValue', {
                  series: s.label,
                  value: valueText(formatters.unit(last.v, s.unit)),
                })
              : t('charts.seriesNoData', { series: s.label });
          }),
          t('charts.keyboardHint'),
        ].join('. ');

  const hoverTime = hover ? aligned.times[hover.index] : undefined;
  const hoverRows =
    hover && hoverTime !== undefined
      ? series.flatMap((s, i) =>
          axes.sides[i] == null || hiddenKeys.has(s.key)
            ? []
            : [{ series: s, index: i, value: aligned.values[i]?.[hover.index] ?? null }],
        )
      : [];
  const hoverIncident = hoverTime === undefined ? null : annotationAt(annotations, hoverTime);
  const incidentText = hoverIncident
    ? `${t('charts.incident')}: ${hoverIncident.title}${hoverIncident.to === null ? `, ${t('charts.ongoing')}` : ''}`
    : '';
  const liveText =
    hoverTime === undefined
      ? ''
      : [
          stamp(hoverTime),
          ...hoverRows.map(
            (row) =>
              `${row.series.label}: ${
                row.value === null
                  ? t('charts.noData')
                  : valueText(formatters.unit(row.value, row.series.unit))
              }`,
          ),
          ...(incidentText ? [incidentText] : []),
        ].join('. ');

  const showLegend = legend ?? series.length > 1;
  const showReset = zoomed && !brush;
  const showHeader = Boolean(title) || demo || showTimeZoneToggle || showReset;
  const showSkeleton = plot === null || (loading && !hasData);

  return (
    <div className={cx(styles.chart, className)} data-loading={loading || undefined}>
      {showHeader ? (
        <div className={styles.header}>
          <div className={styles.heading}>
            {title ? <p className={styles.title}>{title}</p> : null}
            {demo ? <DemoTag /> : null}
          </div>
          <div className={styles.tools}>
            {showReset ? (
              <button
                type="button"
                className={styles.tool}
                onClick={() => {
                  if (instanceRef.current) resetPlotZoom(instanceRef.current);
                }}
              >
                {t('charts.resetZoom')}
              </button>
            ) : null}
            {showTimeZoneToggle ? (
              <div className={styles.zones} role="group" aria-label={t('charts.timeZone')}>
                {ZONES.map((option) => (
                  <button
                    key={option}
                    type="button"
                    className={styles.tool}
                    aria-pressed={zone === option}
                    onClick={() => selectZone(option)}
                  >
                    {t(`charts.${option}`)}
                  </button>
                ))}
              </div>
            ) : null}
          </div>
        </div>
      ) : null}

      {showLegend ? (
        <ul className={shared.legend} aria-label={t('charts.legend')}>
          {series.map((s, i) => {
            const side = axes.sides[i] ?? null;
            const unit = side && axes.right ? unitLabel(side) : '';
            return (
              <li key={s.key}>
                <button
                  type="button"
                  className={cx(shared.legendItem, styles.legendButton)}
                  aria-pressed={side !== null && !hiddenKeys.has(s.key)}
                  disabled={side === null}
                  title={
                    side === null
                      ? t('charts.unitLimit')
                      : t('charts.toggleSeries', { series: s.label })
                  }
                  onClick={() => toggleSeries(s.key)}
                >
                  <SeriesKey index={i} />
                  <span className={styles.legendLabel}>{s.label}</span>
                  {unit ? <span className={shared.unit}>{unit}</span> : null}
                </button>
              </li>
            );
          })}
        </ul>
      ) : null}

      {leftUnitLabel || rightUnitLabel ? (
        <div className={styles.units} aria-hidden="true">
          <span
            className={cx(shared.axisText, styles.unitLeft)}
            style={axisWidth ? { width: Math.max(0, axisWidth.left - AXIS_GAP) } : undefined}
          >
            {leftUnitLabel}
          </span>
          <span
            className={shared.axisText}
            style={axisWidth ? { width: Math.max(0, axisWidth.right - AXIS_GAP) } : undefined}
          >
            {rightUnitLabel}
          </span>
        </div>
      ) : null}

      {/* The figure takes focus and arrow keys so that its values can be read without a pointer. */}
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <div
        className={styles.plot}
        role="img"
        aria-label={ariaLabel}
        aria-describedby={summaryId}
        aria-busy={loading || undefined}
        // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
        tabIndex={0}
        style={{ height }}
        onKeyDown={onKeyDown}
        onBlur={() => {
          if (instanceRef.current) hidePlotCursor(instanceRef.current);
        }}
      >
        <div ref={mountRef} className={styles.mount} data-stale={(loading && hasData) || undefined} />
        {showSkeleton ? <div className={styles.skeleton} aria-hidden="true" /> : null}
        {!showSkeleton && !hasData ? <p className={styles.empty}>{t('charts.noDataRange')}</p> : null}
        {hover && hoverTime !== undefined && !showSkeleton ? (
          <div
            className={cx(shared.tooltip, styles.tooltip)}
            data-flip={hover.flip || undefined}
            style={{ left: hover.x }}
          >
            <div className={shared.tooltipTitle}>{stamp(hoverTime)}</div>
            <div className={shared.tooltipRows}>
              {hoverRows.map((row) => (
                <div key={row.series.key} className={shared.tooltipRow}>
                  <SeriesKey index={row.index} />
                  <span className={shared.tooltipLabel}>{row.series.label}</span>
                  <span className={cx(shared.tooltipValue, row.value === null && shared.noData)}>
                    {row.value === null ? (
                      t('charts.noData')
                    ) : (
                      <ValueText parts={formatters.unit(row.value, row.series.unit)} />
                    )}
                  </span>
                </div>
              ))}
            </div>
            {hoverIncident ? (
              <div className={shared.tooltipNote}>
                <span className={styles.incidentMark} data-severity={hoverIncident.severity} />
                <span>{incidentText}</span>
              </div>
            ) : null}
          </div>
        ) : null}
      </div>

      <p id={summaryId} className="np-visually-hidden">
        {summary}
      </p>
      <div className="np-visually-hidden" aria-live="polite">
        {liveText}
      </div>
    </div>
  );
}
