import { settle } from '@netpulse/api-client';
import { CoverageLine, PageHeader } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { NetworksTable } from './NetworksTable';

export const generateMetadata = titled('networks.title');

export default async function NetworksPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.networks.list({ limit: 50 }));
  const withheld = first.envelope?.meta.privacy;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('networks.title')}
        description={t('networks.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <CoverageLine coverage={first.envelope.meta.coverage} /> : undefined}
      />
      {withheld && withheld.suppressed > 0 ? (
        <p className={styles.quiet}>{t('data.privacyNote', { count: withheld.suppressed, k: withheld.min_group })}</p>
      ) : null}
      <NetworksTable initial={first.envelope} />
    </div>
  );
}
