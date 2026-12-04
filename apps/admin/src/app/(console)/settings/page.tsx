import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { SettingsView } from '@/components/accounts/SettingsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('settings');

export const generateMetadata = titled('routes.settings.title');

export default async function SettingsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.settings.list());
  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.settings.title')}
        description={t('routes.settings.description')}
        demo={first.envelope?.meta.demo}
      />
      {first.ok ? (
        <SettingsView initial={first.envelope} />
      ) : (
        <ProblemView problem={first.problem} />
      )}
    </div>
  );
}
