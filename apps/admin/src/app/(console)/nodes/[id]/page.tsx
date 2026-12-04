import type { Metadata } from 'next';

import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute } from '@/routes';

import { NodeDetailView } from './NodeDetailView';

interface NodePageProps {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: NodePageProps): Promise<Metadata> {
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const node = await settle(api.admin.nodes.get(id));
  return { title: node.ok ? node.envelope.data.name : t('nodes.detail.title') };
}

export default async function NodePage({ params }: NodePageProps) {
  const route = findRoute('nodes');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, { id }, api] = await Promise.all([getI18n(), params, getApi()]);
  const first = await settle(api.admin.nodes.get(id));
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader title={t('nodes.detail.title')} />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <NodeDetailView id={id} initial={first.envelope} />
    </div>
  );
}
