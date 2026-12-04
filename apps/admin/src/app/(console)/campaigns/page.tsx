import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { PAGE_SIZE } from '@/components/ops/planning/constants';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { CampaignsView } from './CampaignsView';

export const generateMetadata = titled('routes.campaigns.title');

export default async function CampaignsPage() {
  const route = findRoute('campaigns');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.campaigns.list({ limit: PAGE_SIZE }));
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.campaigns.title')}
          description={t('routes.campaigns.description')}
        />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <CampaignsView initial={first.envelope} />
    </div>
  );
}
