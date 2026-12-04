import { settle, type ObservedState, type TargetStats } from '@netpulse/api-client';
import {
  CoverageLine,
  EmptyState,
  ErrorState,
  Freshness,
  PageHeader,
  Section,
  StatusText,
} from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { MetricPanel } from '@/components/data/MetricPanel';
import { TargetTable } from '@/components/data/TargetTable';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('cloud.title');

const STATE_ORDER: ObservedState[] = ['outage', 'degraded', 'operational', 'insufficient_data', 'unknown'];

/** Regions per state, worst first. Only states that occur. */
function stateCounts(regions: TargetStats[]): { state: ObservedState; count: number }[] {
  return STATE_ORDER.map((state) => ({ state, count: regions.filter((region) => region.state === state).length })).filter(
    (entry) => entry.count > 0,
  );
}

/** Cloud providers with their regions. Each region is a measured target. */
export default async function CloudPage() {
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const [result, series] = await Promise.all([
    settle(api.public.cloud.list()),
    settle(api.public.timeseries('availability', { range: '24h', category: 'cloud' })),
  ]);
  const demo = result.envelope?.meta.demo;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('cloud.title')}
        description={t('cloud.description')}
        demo={demo}
        meta={
          result.envelope ? (
            <span className={styles.headerMeta}>
              <CoverageLine coverage={result.envelope.meta.coverage} />
              <Freshness freshness={result.envelope.meta.freshness} />
            </span>
          ) : undefined
        }
      />
      <MetricPanel
        metric="availability"
        filters={{ category: 'cloud' }}
        title={t('cloud.chartTitle')}
        description={t('cloud.chartNote')}
        chartLabel={t('cloud.chartLabel')}
        initial={series.envelope}
      />
      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : result.envelope.data.length === 0 ? (
        <EmptyState title={t('cloud.emptyTitle')} description={t('cloud.emptyText')} />
      ) : (
        result.envelope.data.map((provider) => (
          <Section
            key={provider.provider}
            title={provider.provider}
            count={t('cloud.regions', { count: provider.regions.length })}
          >
            <p className={styles.rowMeta}>
              {stateCounts(provider.regions).map((entry) => (
                <span key={entry.state} className={styles.headerMeta}>
                  <StatusText state={entry.state} size="sm" />
                  <span className="np-mono">{fmt.integer(entry.count)}</span>
                </span>
              ))}
            </p>
            <TargetTable
              rows={provider.regions}
              demo={demo}
              hideCategory
              aria-label={t('cloud.tableLabel', { provider: provider.provider })}
              storageKey="web.cloud"
              emptyTitle={t('cloud.emptyTitle')}
            />
          </Section>
        ))
      )}
    </div>
  );
}
