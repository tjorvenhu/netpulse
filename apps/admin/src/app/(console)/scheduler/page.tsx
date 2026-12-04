import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { SchedulerView } from './SchedulerView';

export const generateMetadata = titled('routes.scheduler.title');

export default async function SchedulerPage() {
  const route = findRoute('scheduler');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const [first, plans] = await Promise.all([
    settle(api.admin.scheduler.status()),
    settle(api.admin.plans.list({ status: 'active', limit: 200 })),
  ]);
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.scheduler.title')}
          description={t('routes.scheduler.description')}
        />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  // Active plans only fill the plan filter of the assignments. Without them the filter is left out.
  const activePlans = plans.ok
    ? plans.envelope.data.map((plan) => ({ id: plan.id, name: plan.name }))
    : [];
  return (
    <div className="np-page np-stack">
      <SchedulerView initial={first.envelope} plans={activePlans} />
    </div>
  );
}
