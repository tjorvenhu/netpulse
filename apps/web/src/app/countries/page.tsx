import { settle } from '@netpulse/api-client';
import { CoverageLine, Freshness, PageHeader } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { CountriesTable } from './CountriesTable';

export const generateMetadata = titled('countries.title');

/** Every country with nodes or measurements, with the coverage each row rests on. */
export default async function CountriesPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.countries.list());
  const withheld = first.envelope?.meta.privacy;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('countries.title')}
        description={t('countries.description')}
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
      {withheld && withheld.suppressed > 0 ? (
        <p className={styles.quiet}>{t('data.privacyNote', { count: withheld.suppressed, k: withheld.min_group })}</p>
      ) : null}
      <CountriesTable initial={first.envelope} />
    </div>
  );
}
