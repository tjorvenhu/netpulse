import { settle } from '@netpulse/api-client';
import { Freshness, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { RoutingTable } from './RoutingTable';

export const generateMetadata = titled('routing.title');

export default async function RoutingPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.routing.events({ limit: 50, sort: '-at' }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routing.title')}
        description={t('routing.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <Freshness freshness={first.envelope.meta.freshness} /> : undefined}
      />
      <RoutingTable initial={first.envelope} />
    </div>
  );
}
