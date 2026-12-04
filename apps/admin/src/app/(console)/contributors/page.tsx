import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { ContributorsView } from '@/components/community/ContributorsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.contributors.title');

export default async function ContributorsPage() {
  const route = findRoute('contributors');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.community.contributors.list({ sort: '-score', limit: 50 }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.contributors.title')}
        description={t('routes.contributors.description')}
        demo={first.envelope?.meta.demo}
      />
      {first.ok ? <ContributorsView initial={first.envelope} /> : <ProblemView problem={first.problem} />}
    </div>
  );
}
