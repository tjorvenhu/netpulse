import type { Metadata } from 'next';

import { isDemoMode, settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { DemoDetail } from '@/components/records/DemoDetail';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute } from '@/routes';

import { PlanDetailView } from './PlanDetailView';

interface PlanPageProps {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: PlanPageProps): Promise<Metadata> {
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const plan = await settle(api.admin.plans.get(id));
  return { title: plan.ok ? plan.envelope.data.name : t('opsPlanning.planDetail.title') };
}

export default async function PlanPage({ params }: PlanPageProps) {
  const route = findRoute('plans');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const first = await settle(api.admin.plans.get(id));
  if (!first.ok) {
    const failed = (
      <>
        <PageHeader title={t('opsPlanning.planDetail.title')} />
        <ErrorState problem={first.problem} />
      </>
    );
    return (
      <div className="np-page np-stack">
        {isDemoMode && first.problem.status === 404 ? (
          <DemoDetail kind="plan" id={id} fallback={failed} />
        ) : (
          failed
        )}
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <PlanDetailView id={id} initial={first.envelope} />
    </div>
  );
}
