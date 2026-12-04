import { settle } from '@netpulse/api-client';
import { CoverageLine, Freshness, PageHeader } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { MetricPanel } from '@/components/data/MetricPanel';
import { TargetTable } from '@/components/data/TargetTable';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('services.title');

/** Public services, CDNs and time servers that the network measures. */
export default async function ServicesPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const [first, series] = await Promise.all([
    settle(api.public.services.list({ limit: 50 })),
    settle(api.public.timeseries('availability', { range: '24h', category: 'service' })),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('services.title')}
        description={t('services.description')}
        demo={first.envelope?.meta.demo}
        meta={
          first.envelope ? (
            <span className={styles.headerMeta}>
              <CoverageLine coverage={first.envelope.meta.coverage} />
              <Freshness freshness={first.envelope.meta.freshness} />
            </span>
          ) : undefined
        }
      />
      <MetricPanel
        metric="availability"
        filters={{ category: 'service' }}
        title={t('services.chartTitle')}
        description={t('services.chartNote')}
        chartLabel={t('services.chartLabel')}
        initial={series.envelope}
      />
      <TargetTable
        kind="services"
        initial={first.envelope}
        aria-label={t('services.tableLabel')}
        storageKey="web.services"
        emptyTitle={t('services.emptyTitle')}
        emptyText={t('services.emptyText')}
      />
    </div>
  );
}
