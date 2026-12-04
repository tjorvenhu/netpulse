import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { TrustView } from '@/components/community/TrustView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.trust.title');

export default async function TrustPage() {
  const route = findRoute('trust');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const result = await settle(api.admin.trust());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.trust.title')}
        description={t('routes.trust.description')}
        demo={result.envelope?.meta.demo}
      />
      {result.ok ? (
        <TrustView trust={result.envelope.data} demo={result.envelope.meta.demo} />
      ) : (
        <ProblemView problem={result.problem} />
      )}
    </div>
  );
}
