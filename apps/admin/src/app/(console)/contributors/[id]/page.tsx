import { ArrowLeft } from 'lucide-react';

import { settle } from '@netpulse/api-client';
import { Button, PageHeader } from '@netpulse/ui';

import { ContributorDetailView } from '@/components/community/ContributorDetailView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { ProblemView } from '@/components/work/ProblemView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.contributors.title');

interface ContributorPageProps {
  params: Promise<{ id: string }>;
}

/** One contributor with nodes, score, distinctions, moderation and awards. */
export default async function ContributorPage({ params }: ContributorPageProps) {
  const route = findRoute('contributors');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api, { id }] = await Promise.all([getI18n(), getApi(), params]);
  const userId = decodeURIComponent(id);
  const [detail, catalog] = await Promise.all([
    settle(api.admin.community.contributors.get(userId)),
    settle(api.admin.community.achievements()),
  ]);

  return (
    <div className="np-page np-stack">
      <div>
        <Button href="/contributors" variant="ghost" size="sm" iconStart={<ArrowLeft />}>
          {t('community.detail.back')}
        </Button>
      </div>
      {detail.ok ? (
        <ContributorDetailView
          key={userId}
          initial={detail.envelope.data}
          catalog={catalog.ok ? catalog.envelope.data : []}
          demo={detail.envelope.meta.demo}
        />
      ) : (
        <>
          <PageHeader title={t('routes.contributors.title')} />
          <ProblemView problem={detail.problem} />
        </>
      )}
    </div>
  );
}
