import { settle } from '@netpulse/api-client';
import { CoverageLine, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { CountriesTable } from './CountriesTable';

export const generateMetadata = titled('explore.title');

export default async function ExplorePage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.countries.list({ limit: 200, sort: '-nodes_online' }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('explore.title')}
        description={t('explore.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <CoverageLine coverage={first.envelope.meta.coverage} /> : undefined}
      />
      <CountriesTable initial={first.envelope} />
    </div>
  );
}
