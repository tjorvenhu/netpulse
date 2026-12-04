import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { OverviewView } from '@/components/community/OverviewView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.communityOverview.title');

export default async function CommunityOverviewPage() {
  const route = findRoute('communityOverview');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const [stats, handles] = await Promise.all([
    settle(api.admin.community.stats()),
    settle(api.admin.community.reservedHandles.list({ limit: 50 })),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.communityOverview.title')}
        description={t('routes.communityOverview.description')}
        demo={stats.envelope?.meta.demo}
      />
      {stats.ok ? (
        <OverviewView initial={stats.envelope.data} demo={stats.envelope.meta.demo} handles={handles.envelope} />
      ) : (
        <ProblemView problem={stats.problem} />
      )}
    </div>
  );
}
