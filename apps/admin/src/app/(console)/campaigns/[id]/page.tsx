import type { Metadata } from 'next';

import { isDemoMode, settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { DemoDetail } from '@/components/records/DemoDetail';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute } from '@/routes';

import { CampaignDetailView } from './CampaignDetailView';

interface CampaignPageProps {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: CampaignPageProps): Promise<Metadata> {
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const campaign = await settle(api.admin.campaigns.get(id));
  return { title: campaign.ok ? campaign.envelope.data.name : t('routes.campaigns.title') };
}

export default async function CampaignPage({ params }: CampaignPageProps) {
  const route = findRoute('campaigns');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const first = await settle(api.admin.campaigns.get(id));
  if (!first.ok) {
    const failed = (
      <>
        <PageHeader title={t('routes.campaigns.title')} />
        <ErrorState problem={first.problem} />
      </>
    );
    return (
      <div className="np-page np-stack">
        {isDemoMode && first.problem.status === 404 ? (
          <DemoDetail kind="campaign" id={id} fallback={failed} />
        ) : (
          failed
        )}
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <CampaignDetailView id={id} initial={first.envelope} />
    </div>
  );
}
