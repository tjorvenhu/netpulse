import { settle } from '@netpulse/api-client';
import { CoverageLine, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { IncidentsTable } from './IncidentsTable';

export const generateMetadata = titled('incidents.title');

export default async function IncidentsPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.incidents.list({ limit: 50, sort: '-started_at' }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('incidents.title')}
        description={t('incidents.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <CoverageLine coverage={first.envelope.meta.coverage} /> : undefined}
      />
      <IncidentsTable initial={first.envelope} />
    </div>
  );
}
