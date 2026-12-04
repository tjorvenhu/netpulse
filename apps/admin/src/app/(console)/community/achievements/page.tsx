import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { AchievementsView } from '@/components/community/AchievementsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.achievements.title');

export default async function AchievementsPage() {
  const route = findRoute('achievements');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const result = await settle(api.admin.community.achievements());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.achievements.title')}
        description={t('routes.achievements.description')}
        demo={result.envelope?.meta.demo}
      />
      {result.ok ? (
        <AchievementsView catalog={result.envelope.data} demo={result.envelope.meta.demo} />
      ) : (
        <ProblemView problem={result.problem} />
      )}
    </div>
  );
}
