import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { AuditView } from '@/components/accounts/AuditView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('audit');

export const generateMetadata = titled('routes.audit.title');

export default async function AuditPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.audit({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.audit.title')}
        description={t('routes.audit.description')}
        demo={first.envelope?.meta.demo}
      />
      <AuditView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
