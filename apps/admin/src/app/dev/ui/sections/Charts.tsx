'use client';

import { useState } from 'react';

import { useFormatters } from '@netpulse/i18n/react';
import { cx, Value } from '@netpulse/ui';
import {
  BarList,
  Heatmap,
  Histogram,
  PercentileBand,
  Sparkline,
  TimeSeriesChart,
  type SparklineTone,
} from '@netpulse/ui/charts';

import {
  ANNOTATIONS,
  BAR_ITEMS,
  HEATMAP_CELLS,
  HEATMAP_COLUMNS,
  HEATMAP_ROWS,
  HISTOGRAM_BINS,
  HISTOGRAM_MARKERS,
  LATENCY_AND_SUCCESS,
  LATENCY_WITH_GAP,
  NO_SERIES,
  PERCENTILES,
  SERIES_ALL_NULL,
  SPARK_EMPTY,
  SPARK_POINTS,
  SPARK_RISING,
  SPARK_VALUES,
  SPARK_WITH_GAP,
} from '../fixtures';
import { Sample, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const TONES: SparklineTone[] = ['neutral', 'accent', 'warn', 'crit'];
const NO_BINS: never[] = [];
const PERCENTILES_TAIL = PERCENTILES.slice(26);

function SparklineExample() {
  return (
    <>
      <Variant label="tone">
        {TONES.map((tone) => (
          <Sample key={tone} caption={tone}>
            <Sparkline points={tone === 'warn' || tone === 'crit' ? SPARK_RISING : SPARK_VALUES} tone={tone} />
          </Sample>
        ))}
      </Variant>
      <Variant label="showLast">
        <Sparkline points={SPARK_VALUES} tone="accent" showLast />
      </Variant>
      <Variant label="points with null">
        <Sparkline points={SPARK_WITH_GAP} showLast />
        <Sparkline points={SPARK_POINTS} />
      </Variant>
      <Variant label="only null">
        <Sparkline points={SPARK_EMPTY} aria-label="Resolution time, last 24 hours: no data" />
      </Variant>
      <Variant label="width, height, min, max">
        <Sparkline points={SPARK_VALUES} width={200} height={40} min={0} max={40} />
      </Variant>
      <Variant label="next to its value">
        <Value value={24.8} unit="ms" />
        <Sparkline points={SPARK_VALUES} aria-label="Resolution time, last 24 hours" />
      </Variant>
    </>
  );
}

function TimeSeriesChartExample() {
  const fmt = useFormatters();
  const [range, setRange] = useState<[Date, Date] | null>(null);
  return (
    <>
      <Variant label="series with null, showNoDataBand" layout="block">
        <div className={styles.chart}>
          <TimeSeriesChart
            aria-label="Median resolution time, 24 hours, with a gap"
            title="Median resolution time"
            series={LATENCY_WITH_GAP}
            showNoDataBand
            demo
          />
        </div>
      </Variant>
      <Variant label="two units, annotations" layout="block">
        <div className={styles.chart}>
          <TimeSeriesChart
            aria-label="Latency of two nodes and the success rate, with incidents"
            series={LATENCY_AND_SUCCESS}
            annotations={ANNOTATIONS}
            height={260}
          />
        </div>
      </Variant>
      <Variant label="onRangeSelect" layout="block">
        <div className={styles.chart}>
          <TimeSeriesChart
            aria-label="Median resolution time, drag to select a range"
            series={LATENCY_WITH_GAP}
            height={160}
            showTimeZoneToggle={false}
            onRangeSelect={(from, to) => setRange([from, to])}
          />
          <code className={cx('np-mono', styles.readout)}>
            range: {range ? `${fmt.stamp(range[0])} to ${fmt.stamp(range[1])}` : 'null'}
          </code>
        </div>
      </Variant>
      <Variant label="loading" layout="block">
        <div className={styles.chart}>
          <TimeSeriesChart
            aria-label="Median resolution time, loading"
            series={NO_SERIES}
            height={160}
            showTimeZoneToggle={false}
            loading
          />
        </div>
      </Variant>
      <Variant label="only null" layout="block">
        <div className={styles.chart}>
          <TimeSeriesChart
            aria-label="Median resolution time, no data in the range"
            series={SERIES_ALL_NULL}
            height={160}
            showTimeZoneToggle={false}
          />
        </div>
      </Variant>
    </>
  );
}

function PercentileBandExample() {
  return (
    <>
      <Variant label="points with null" layout="block">
        <div className={styles.chart}>
          <PercentileBand aria-label="Spread of the resolution time, 24 hours" points={PERCENTILES} unit="ms" />
        </div>
      </Variant>
      <Variant label='timeZone="local", height' layout="block">
        <div className={styles.chart}>
          <PercentileBand
            aria-label="Spread of the resolution time, local time"
            points={PERCENTILES_TAIL}
            unit="ms"
            timeZone="local"
            height={120}
          />
        </div>
      </Variant>
    </>
  );
}

function HistogramExample() {
  return (
    <>
      <Variant label="bins, markers" layout="block">
        <div className={styles.chart}>
          <Histogram
            aria-label="Distribution of the resolution time"
            bins={HISTOGRAM_BINS}
            unit="ms"
            markers={HISTOGRAM_MARKERS}
          />
        </div>
      </Variant>
      <Variant label="bins={[]}" layout="block">
        <div className={styles.chart}>
          <Histogram aria-label="Distribution of the resolution time, no data" bins={NO_BINS} unit="ms" height={96} />
        </div>
      </Variant>
    </>
  );
}

function BarListExample() {
  return (
    <>
      <Variant label="items with null" layout="block">
        <div className={styles.fieldWide}>
          <BarList aria-label="Nodes per network" items={BAR_ITEMS} unit="count" />
        </div>
      </Variant>
      <Variant label="limit, max" layout="block">
        <div className={styles.fieldWide}>
          <BarList aria-label="Nodes per network, first three" items={BAR_ITEMS} unit="count" limit={3} max={500} />
        </div>
      </Variant>
      <Variant label="formatValue" layout="block">
        <div className={styles.fieldWide}>
          <BarList
            aria-label="Nodes per network, custom format"
            items={BAR_ITEMS.slice(0, 3)}
            formatValue={(value) => `${value} of 899`}
          />
        </div>
      </Variant>
    </>
  );
}

function HeatmapExample() {
  return (
    <>
      <Variant label="cells with null" layout="scroll">
        <Heatmap
          aria-label="Median latency per node and time of day"
          rows={HEATMAP_ROWS}
          columns={HEATMAP_COLUMNS}
          cells={HEATMAP_CELLS}
          unit="ms"
        />
      </Variant>
      <Variant label="showValues, cellSize, min, max" layout="scroll">
        <Heatmap
          aria-label="Median latency per node and time of day, with values"
          rows={HEATMAP_ROWS.slice(0, 3)}
          columns={HEATMAP_COLUMNS.slice(0, 8)}
          cells={HEATMAP_CELLS}
          unit="ms"
          cellSize={40}
          min={0}
          max={120}
          showValues
        />
      </Variant>
      <Variant label="legend={false}" layout="scroll">
        <Heatmap
          aria-label="Median latency per node and time of day, without legend"
          rows={HEATMAP_ROWS.slice(3)}
          columns={HEATMAP_COLUMNS}
          cells={HEATMAP_CELLS.slice(3)}
          unit="ms"
          cellSize={18}
          legend={false}
        />
      </Variant>
    </>
  );
}

export const charts: SectionDef = {
  id: 'charts',
  title: 'Charts',
  examples: [
    { name: 'Sparkline', entry: 'charts', Component: SparklineExample },
    { name: 'TimeSeriesChart', entry: 'charts', Component: TimeSeriesChartExample },
    { name: 'PercentileBand', entry: 'charts', Component: PercentileBandExample },
    { name: 'Histogram', entry: 'charts', Component: HistogramExample },
    { name: 'BarList', entry: 'charts', Component: BarListExample },
    { name: 'Heatmap', entry: 'charts', Component: HeatmapExample },
  ],
};
