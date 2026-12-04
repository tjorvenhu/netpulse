import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { ReportsView } from '@/components/community/ReportsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.reports.title');

export default async function ReportsPage() {
  const route = findRoute('reports');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.reports.list({ limit: 50 }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.reports.title')}
        description={t('routes.reports.description')}
        demo={first.envelope?.meta.demo}
      />
      {first.ok ? <ReportsView initial={first.envelope} /> : <ProblemView problem={first.problem} />}
    </div>
  );
}
