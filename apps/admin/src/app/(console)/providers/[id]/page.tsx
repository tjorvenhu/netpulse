import type { Metadata } from 'next';

import { isDemoMode, settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { DemoDetail } from '@/components/records/DemoDetail';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute } from '@/routes';

import { ProviderDetailView } from './ProviderDetailView';

interface ProviderPageProps {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: ProviderPageProps): Promise<Metadata> {
  const [{ t }, api, { id }] = await Promise.all([getI18n(), getApi(), params]);
  const provider = await settle(api.admin.providers.get(id));
  return { title: provider.ok ? provider.envelope.data.name : t('routes.providers.title') };
}

export default async function ProviderPage({ params }: ProviderPageProps) {
  const route = findRoute('providers');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api, { id }] = await Promise.all([getI18n(), getApi(), params]);
  const provider = await settle(api.admin.providers.get(id));
  if (!provider.ok) {
    const failed = (
      <>
        <PageHeader title={t('routes.providers.title')} />
        <ErrorState
          problem={provider.problem}
          description={
            provider.problem.status === 404 ? t('opsTargets.providers.notFound') : undefined
          }
        />
      </>
    );
    return (
      <div className="np-page np-stack">
        {isDemoMode && provider.problem.status === 404 ? (
          <DemoDetail kind="provider" id={id} fallback={failed} />
        ) : (
          failed
        )}
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <ProviderDetailView initial={provider.envelope} />
    </div>
  );
}
