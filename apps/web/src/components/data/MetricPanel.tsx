'use client';

import { useState } from 'react';

import {
  buildQuery,
  type Envelope,
  type Query,
  type Range,
  type TimeseriesMetric,
  type TimeseriesParams,
  type TimeseriesResponse,
} from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { localizeTitles } from '@netpulse/i18n';
import { CoverageLine, EmptyState, ErrorState, Freshness, Panel, SegmentedControl } from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './data.module.css';

export const DEFAULT_RANGES = ['6h', '24h', '7d', '30d'] as const satisfies readonly Range[];

export interface MetricPanelProps {
  metric: TimeseriesMetric;
  /** Scope of the series: country, network, target and so on. */
  filters?: Omit<TimeseriesParams, 'range' | 'from' | 'to'>;
  title: string;
  /** One sentence under the head: what the line means. */
  description?: string;
  chartLabel: string;
  ranges?: readonly Range[];
  defaultRange?: Range;
  /** What the server component fetched for the default range. */
  initial?: Envelope<TimeseriesResponse> | undefined;
  height?: number;
}

const EMPTY_SERIES: TimeseriesResponse['series'] = [];

/**
 * One metric of GET /timeseries over a selectable range, with incidents as shaded ranges.
 * Coverage and data age of the series stand in the panel, a range without values says so.
 */
export function MetricPanel({
  metric,
  filters,
  title,
  description,
  chartLabel,
  ranges = DEFAULT_RANGES,
  defaultRange = '24h',
  initial,
  height = 220,
}: MetricPanelProps) {
  const t = useT();
  const [range, setRange] = useState<Range>(defaultRange);
  const scope = buildQuery({ ...(filters as Query | undefined), range });
  const { data, meta, error, isLoading, isValidating, reload } = useQuery(
    `public/timeseries/${metric}${scope}`,
    (api, signal) => api.public.timeseries(metric, { ...filters, range }, { signal }),
    { fallbackData: range === defaultRange ? initial : undefined, refreshInterval: 60_000 },
  );

  const hasPoints = data?.series.some((series) => series.points.some((point) => point.v !== null));

  return (
    // The charts stand beside the Sections of a page, so their title is a second-level heading.
    <Panel
      level={2}
      title={title}
      demo={meta?.demo}
      busy={isValidating}
      aside={
        <div className={styles.panelAside}>
          <Freshness freshness={meta?.freshness} compact />
          <SegmentedControl
            aria-label={t('data.range')}
            size="sm"
            value={range}
            onChange={setRange}
            options={ranges.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          />
        </div>
      }
      footer={<CoverageLine coverage={meta?.coverage} />}
    >
      {description ? <p className={styles.panelNote}>{description}</p> : null}
      {error && !data ? (
        <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
      ) : data && !hasPoints ? (
        <EmptyState compact title={t('data.noSeriesTitle')} description={t('data.noSeriesText')} />
      ) : (
        <TimeSeriesChart
          aria-label={chartLabel}
          series={data?.series ?? EMPTY_SERIES}
          annotations={data ? localizeTitles(t, data.annotations) : undefined}
          loading={isLoading || isValidating}
          height={height}
          showNoDataBand
        />
      )}
    </Panel>
  );
}
