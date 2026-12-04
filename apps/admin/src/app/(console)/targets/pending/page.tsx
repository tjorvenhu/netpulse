import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { PAGE_SIZE } from '../_parts/filters';
import { PendingView } from './PendingView';

export const generateMetadata = titled('routes.pending.title');

export default async function PendingPage() {
  const route = findRoute('pending');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.targets.pending({ sort: 'created_at', limit: PAGE_SIZE }));
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.pending.title')}
          description={t('routes.pending.description')}
        />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <PendingView initial={first.envelope} />
    </div>
  );
}
