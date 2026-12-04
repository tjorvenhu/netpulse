'use client';

import type { Envelope, TargetStats } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import {
  CoverageLine,
  EmptyState,
  ErrorState,
  Link,
  Panel,
  Skeleton,
  StatusText,
  Value,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './ResolverTable.module.css';

/**
 * The most observed public resolvers. A plain table that turns into two-line rows on a phone:
 * name and address first, the numbers below.
 */
export function ResolverTable({ initial }: { initial: Envelope<TargetStats[]> | undefined }) {
  const t = useT();
  const { data, meta, error, isLoading, reload } = useQuery(
    'public/dns?limit=8',
    (api, signal) => api.public.dns.list({ limit: 8, sort: '-nodes_reporting' }, { signal }),
    { fallbackData: initial, refreshInterval: 60_000 },
  );

  return (
    <Panel
      title={t('overview.resolvers.title')}
      demo={meta?.demo}
      padded={false}
      aside={
        <Link href="/dns" variant="quiet">
          {t('overview.resolvers.all')}
        </Link>
      }
      footer={<CoverageLine coverage={meta?.coverage} />}
    >
      {error && !data ? (
        <ErrorState problem={error.problem} onRetry={() => void reload()} compact />
      ) : isLoading || !data ? (
        <div className={styles.skeleton} aria-busy="true">
          {Array.from({ length: 6 }, (_, index) => (
            <Skeleton key={index} variant="block" height={20} />
          ))}
        </div>
      ) : data.length === 0 ? (
        <EmptyState
          compact
          title={t('overview.resolvers.emptyTitle')}
          description={t('overview.resolvers.emptyText')}
        />
      ) : (
        <div className={styles.scroll}>
          <table className={styles.table}>
            <thead>
              <tr>
                <th scope="col">{t('overview.resolvers.name')}</th>
                <th scope="col">{t('overview.resolvers.state')}</th>
                <th scope="col" className={styles.num}>
                  {t('overview.resolvers.latency')}
                </th>
                <th scope="col" className={styles.num}>
                  {t('overview.resolvers.p95')}
                </th>
                <th scope="col" className={styles.num}>
                  {t('overview.resolvers.success')}
                </th>
                <th scope="col" className={styles.num}>
                  {t('overview.resolvers.nodes')}
                </th>
              </tr>
            </thead>
            <tbody>
              {data.map((target) => (
                <tr key={target.target_id}>
                  <th scope="row" className={styles.name}>
                    <span>{target.name}</span>
                    <span className={styles.host}>{target.host_display}</span>
                  </th>
                  <td data-label={t('overview.resolvers.state')}>
                    <StatusText state={target.state} />
                  </td>
                  <td className={styles.num} data-label={t('overview.resolvers.latency')}>
                    <Value value={target.median_latency_ms} unit="ms" />
                  </td>
                  <td className={styles.num} data-label={t('overview.resolvers.p95')}>
                    <Value value={target.p95_latency_ms} unit="ms" />
                  </td>
                  <td className={styles.num} data-label={t('overview.resolvers.success')}>
                    <Value value={target.success_rate} unit="ratio" />
                  </td>
                  <td className={styles.num} data-label={t('overview.resolvers.nodes')}>
                    <Value value={target.nodes_reporting} unit="integer" />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}
