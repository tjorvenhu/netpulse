import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { NeedsView } from '@/components/community/NeedsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.needs.title');

export default async function NeedsPage() {
  const route = findRoute('needs');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.community.needs({ limit: 50 }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.needs.title')}
        description={t('routes.needs.description')}
        demo={first.envelope?.meta.demo}
      />
      {first.ok ? <NeedsView initial={first.envelope} /> : <ProblemView problem={first.problem} />}
    </div>
  );
}
