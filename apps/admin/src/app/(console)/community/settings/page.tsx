import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { SettingsView } from '@/components/community/SettingsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.communitySettings.title');

export default async function CommunitySettingsPage() {
  const route = findRoute('communitySettings');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const result = await settle(api.admin.community.settings.get());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.communitySettings.title')}
        description={t('routes.communitySettings.description')}
        demo={result.envelope?.meta.demo}
      />
      {result.ok ? <SettingsView initial={result.envelope.data} /> : <ProblemView problem={result.problem} />}
    </div>
  );
}
