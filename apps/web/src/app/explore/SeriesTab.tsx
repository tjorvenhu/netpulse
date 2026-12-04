'use client';

import { buildQuery, type TimeseriesResponse } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { localizeTitles } from '@netpulse/i18n';
import { CoverageLine, EmptyState, ErrorState, Freshness, Panel, SegmentedControl, Select } from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './explore.module.css';
import { SERIES_METRICS, SERIES_RANGES, scopeParams, type Scope, type SeriesSettings } from './exploreState';

const EMPTY_SERIES: TimeseriesResponse['series'] = [];

/** One metric of GET /timeseries over the scope, with incidents of the scope as shaded ranges. */
export function SeriesTab({
  scope,
  settings,
  onSettingsChange,
}: {
  scope: Scope;
  settings: SeriesSettings;
  onSettingsChange: (settings: SeriesSettings) => void;
}) {
  const t = useT();
  const { metric, range } = settings;
  const params = { ...scopeParams(scope), range };
  const { data, meta, error, isLoading, isValidating, reload } = useQuery(
    `public/timeseries/${metric}${buildQuery(params)}`,
    (api, signal) => api.public.timeseries(metric, params, { signal }),
  );
  const hasPoints = data?.series.some((series) => series.points.some((point) => point.v !== null));

  return (
    <div className="np-stack">
      <div className={styles.controls}>
        <Select
          label={t('explore.series.metric')}
          items={SERIES_METRICS.map((id) => ({ id, label: t(`explore.metrics.${id}`) }))}
          selectedKey={metric}
          onSelectionChange={(next) => onSettingsChange({ ...settings, metric: next })}
          size="sm"
        />
        <div className={styles.field}>
          <span className={styles.fieldLabel} aria-hidden="true">
            {t('data.range')}
          </span>
          <SegmentedControl
            aria-label={t('data.range')}
            size="sm"
            value={range}
            onChange={(next) => onSettingsChange({ ...settings, range: next })}
            options={SERIES_RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          />
        </div>
      </div>
      <Panel
        level={2}
        title={t(`explore.metrics.${metric}`)}
        demo={meta?.demo}
        busy={isValidating}
        aside={<Freshness freshness={meta?.freshness} compact />}
        footer={
          <span className={styles.footerLine}>
            <CoverageLine coverage={meta?.coverage} />
            {data ? <span className={styles.quiet}>{t('explore.resolution', { resolution: data.resolution })}</span> : null}
          </span>
        }
      >
        <p className={styles.note}>{t(`explore.metricNotes.${metric}`)}</p>
        {error && !data ? (
          <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
        ) : data && !hasPoints ? (
          <EmptyState compact title={t('data.noSeriesTitle')} description={t('explore.series.emptyText')} />
        ) : (
          <TimeSeriesChart
            aria-label={t('explore.series.chartLabel', { metric: t(`explore.metrics.${metric}`) })}
            series={data?.series ?? EMPTY_SERIES}
            annotations={data ? localizeTitles(t, data.annotations) : undefined}
            loading={isLoading || isValidating}
            height={300}
            showNoDataBand
          />
        )}
      </Panel>
    </div>
  );
}
