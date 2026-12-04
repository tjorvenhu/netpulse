import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { AnchorsView } from './AnchorsView';

const PAGE_SIZE = 50;

export const generateMetadata = titled('routes.anchors.title');

export default async function AnchorsPage() {
  const route = findRoute('anchors');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.nodes.list({ role: 'anchor', sort: 'name', limit: PAGE_SIZE }));
  return (
    <div className="np-page np-stack">
      {first.ok ? (
        <AnchorsView initial={first.envelope} pageSize={PAGE_SIZE} />
      ) : (
        <>
          <PageHeader title={t('routes.anchors.title')} description={t('routes.anchors.description')} />
          <ErrorState problem={first.problem} />
        </>
      )}
    </div>
  );
}
