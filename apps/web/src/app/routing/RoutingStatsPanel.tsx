'use client';

import { useState } from 'react';

import type { Envelope, Range, TimeseriesResponse } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { localizeTitles } from '@netpulse/i18n';
import { EmptyState, ErrorState, Freshness, Panel, SegmentedControl } from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import styles from '@/components/data/data.module.css';
import { useT } from '@/i18n/client';

const RANGES = ['1h', '6h', '24h', '7d'] as const satisfies readonly Range[];
type StatsRange = (typeof RANGES)[number];
const EMPTY_SERIES: TimeseriesResponse['series'] = [];

/** Announcements and withdrawals per minute in the public BGP data the platform reads. */
export function RoutingStatsPanel({ initial }: { initial: Envelope<TimeseriesResponse> | undefined }) {
  const t = useT();
  const [range, setRange] = useState<StatsRange>('24h');
  const { data, meta, error, isLoading, isValidating, reload } = useQuery(
    `public/routing/stats?range=${range}`,
    (api, signal) => api.public.routing.stats({ range }, { signal }),
    { fallbackData: range === '24h' ? initial : undefined, refreshInterval: 60_000 },
  );
  const hasPoints = data?.series.some((series) => series.points.some((point) => point.v !== null));

  return (
    <Panel
      level={2}
      title={t('routing.statsTitle')}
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
            options={RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          />
        </div>
      }
    >
      <p className={styles.panelNote}>{t('routing.statsNote')}</p>
      {error && !data ? (
        <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
      ) : data && !hasPoints ? (
        <EmptyState compact title={t('data.noSeriesTitle')} description={t('data.noSeriesText')} />
      ) : (
        <TimeSeriesChart
          aria-label={t('routing.statsLabel')}
          series={data?.series ?? EMPTY_SERIES}
          annotations={data ? localizeTitles(t, data.annotations) : undefined}
          loading={isLoading || isValidating}
          height={200}
          showNoDataBand
        />
      )}
    </Panel>
  );
}
