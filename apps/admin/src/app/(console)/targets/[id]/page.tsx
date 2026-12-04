import type { Metadata } from 'next';

import { isDemoMode, settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { DemoDetail } from '@/components/records/DemoDetail';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute } from '@/routes';

import { TargetDetailView } from './TargetDetailView';

interface TargetPageProps {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: TargetPageProps): Promise<Metadata> {
  const [{ t }, api, { id }] = await Promise.all([getI18n(), getApi(), params]);
  const target = await settle(api.admin.targets.get(id));
  return { title: target.ok ? target.envelope.data.name : t('routes.targets.title') };
}

export default async function TargetPage({ params }: TargetPageProps) {
  const route = findRoute('targets');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api, { id }] = await Promise.all([getI18n(), getApi(), params]);
  const target = await settle(api.admin.targets.get(id));
  if (!target.ok) {
    const failed = (
      <>
        <PageHeader title={t('routes.targets.title')} />
        <ErrorState
          problem={target.problem}
          description={target.problem.status === 404 ? t('opsTargets.detail.notFound') : undefined}
        />
      </>
    );
    return (
      <div className="np-page np-stack">
        {isDemoMode && target.problem.status === 404 ? (
          <DemoDetail kind="target" id={id} fallback={failed} />
        ) : (
          failed
        )}
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <TargetDetailView initial={target.envelope} />
    </div>
  );
}
