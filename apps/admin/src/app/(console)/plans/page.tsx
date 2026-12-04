import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { PAGE_SIZE } from '@/components/ops/planning/constants';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { PlansView } from './PlansView';

export const generateMetadata = titled('routes.plans.title');

export default async function PlansPage() {
  const route = findRoute('plans');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.plans.list({ limit: PAGE_SIZE }));
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader title={t('routes.plans.title')} description={t('routes.plans.description')} />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <PlansView initial={first.envelope} />
    </div>
  );
}
