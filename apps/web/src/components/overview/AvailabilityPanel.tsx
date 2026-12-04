'use client';

import { useState } from 'react';

import type { Envelope, Range, TimeseriesResponse } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { localizeTitles } from '@netpulse/i18n';
import {
  CoverageLine,
  EmptyState,
  ErrorState,
  Freshness,
  Panel,
  SegmentedControl,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './Overview.module.css';

const RANGES = ['24h', '7d', '30d'] as const satisfies readonly Range[];
type PanelRange = (typeof RANGES)[number];
const INITIAL_RANGE: PanelRange = '24h';

/** Share of successful measurements over time, with incidents as shaded ranges. */
export function AvailabilityPanel({ initial }: { initial: Envelope<TimeseriesResponse> | undefined }) {
  const t = useT();
  const [range, setRange] = useState<PanelRange>(INITIAL_RANGE);
  const { data, meta, error, isLoading, isValidating, reload } = useQuery(
    `public/timeseries/availability?range=${range}`,
    (api, signal) => api.public.timeseries('availability', { range }, { signal }),
    {
      fallbackData: range === INITIAL_RANGE ? initial : undefined,
      refreshInterval: 60_000,
    },
  );

  const hasPoints = data?.series.some((series) => series.points.some((point) => point.v !== null));

  return (
    <Panel
      title={t('overview.availability.title')}
      demo={meta?.demo}
      busy={isValidating}
      aside={
        <div className={styles.panelAside}>
          <Freshness freshness={meta?.freshness} compact />
          <SegmentedControl
            aria-label={t('overview.availability.range')}
            size="sm"
            value={range}
            onChange={setRange}
            options={RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          />
        </div>
      }
      footer={<CoverageLine coverage={meta?.coverage} />}
    >
      <p className={styles.panelNote}>{t('overview.availability.description')}</p>
      {error && !data ? (
        <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
      ) : data && !hasPoints ? (
        <EmptyState
          compact
          title={t('overview.availability.emptyTitle')}
          description={t('overview.availability.emptyText')}
        />
      ) : (
        <TimeSeriesChart
          aria-label={t('overview.availability.chartLabel')}
          series={data?.series ?? EMPTY_SERIES}
          annotations={data ? localizeTitles(t, data.annotations) : undefined}
          loading={isLoading || isValidating}
          height={260}
          showNoDataBand
        />
      )}
    </Panel>
  );
}

const EMPTY_SERIES: TimeseriesResponse['series'] = [];
