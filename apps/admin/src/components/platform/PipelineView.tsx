'use client';

import { useMemo } from 'react';

import type { Envelope, Pipeline, Series } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { Freshness, PageHeader, Panel, Section, Stat } from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { ProblemView } from '@/components/work/ProblemView';
import { useT } from '@/i18n/client';

import { ServerNotes } from './parts';
import styles from './platform.module.css';

const REFRESH_MS = 30_000;

export interface PipelineViewProps {
  initial: Envelope<Pipeline> | undefined;
}

export function PipelineView({ initial }: PipelineViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const { data, meta, error, reload } = useQuery('admin/pipeline', (client, signal) => client.admin.pipeline({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });

  const series = useMemo<Series[]>(
    () => (data ? [{ key: 'rows', label: t('platform.pipeline.rowsSeries'), unit: 'count', points: data.rows_per_minute }] : []),
    [data, t],
  );

  return (
    <>
      <PageHeader
        title={t('routes.pipeline.title')}
        description={t('routes.pipeline.description')}
        meta={<Freshness freshness={data?.freshness ?? meta?.freshness} />}
        demo={meta?.demo}
      />
      {!data && error ? (
        <ProblemView problem={error.problem} onRetry={() => void reload()} />
      ) : (
        <>
          <div className={styles.stats}>
            <Stat label={t('platform.pipeline.lag')} value={data?.ingest_lag_sec} format={fmt.duration} />
            <Stat label={t('platform.pipeline.rows1h')} value={data?.rows_1h} unit="compact" />
            <Stat label={t('platform.pipeline.rejected')} value={data?.rejected_1h} />
            <Stat label={t('platform.pipeline.duplicates')} value={data?.duplicates_1h} />
            <Stat label={t('platform.pipeline.queueDepth')} value={data?.queue_depth} />
          </div>
          <Section title={t('platform.pipeline.rowsChart')} description={t('platform.pipeline.rowsChartText')}>
            <Panel padded={false} demo={meta?.demo}>
              <TimeSeriesChart
                aria-label={t('platform.pipeline.rowsChart')}
                series={series}
                showNoDataBand
                loading={!data}
                demo={meta?.demo}
              />
            </Panel>
          </Section>
          <ServerNotes notes={data?.notes} />
        </>
      )}
    </>
  );
}
