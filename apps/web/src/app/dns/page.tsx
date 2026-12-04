import { settle } from '@netpulse/api-client';
import { CoverageLine, Freshness, PageHeader } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { MetricPanel } from '@/components/data/MetricPanel';
import { TargetTable } from '@/components/data/TargetTable';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('dns.title');

/** Resolvers, root and TLD servers: resolution time over time and every target as a row. */
export default async function DnsPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const [first, series] = await Promise.all([
    settle(api.public.dns.list({ limit: 50 })),
    settle(api.public.timeseries('dns_latency', { range: '24h', category: 'dns_resolver' })),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('dns.title')}
        description={t('dns.description')}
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
        metric="dns_latency"
        filters={{ category: 'dns_resolver' }}
        title={t('dns.chartTitle')}
        description={t('dns.chartNote')}
        chartLabel={t('dns.chartLabel')}
        initial={series.envelope}
      />
      <TargetTable
        kind="dns"
        initial={first.envelope}
        hrefBase="/dns/"
        aria-label={t('dns.tableLabel')}
        storageKey="web.dns"
        emptyTitle={t('dns.emptyTitle')}
        emptyText={t('dns.emptyText')}
      />
    </div>
  );
}
