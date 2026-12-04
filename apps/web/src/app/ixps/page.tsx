import { settle } from '@netpulse/api-client';
import { CoverageLine, Freshness, PageHeader } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { IxpTable } from './IxpTable';

export const generateMetadata = titled('ixps.title');

/** Internet exchange points of the registry with what the network measures of them. */
export default async function IxpsPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.ixps.list({ limit: 50 }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('ixps.title')}
        description={t('ixps.description')}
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
      <p className={styles.prose}>{t('ixps.valuesNote')}</p>
      <IxpTable initial={first.envelope} />
    </div>
  );
}
