import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { RolesView } from '@/components/accounts/RolesView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('roles');

export const generateMetadata = titled('routes.roles.title');

export default async function RolesPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const roles = await settle(api.admin.roles());
  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.roles.title')}
        description={t('routes.roles.description')}
        demo={roles.envelope?.meta.demo}
      />
      {roles.ok ? (
        <RolesView roles={roles.envelope.data} />
      ) : (
        <ProblemView problem={roles.problem} />
      )}
    </div>
  );
}
