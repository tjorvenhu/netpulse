import { settle, type AdminTargetListParams } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { PAGE_SIZE, readFilters, toParams } from './_parts/filters';
import { TargetsView } from './TargetsView';

export const generateMetadata = titled('routes.targets.title');

interface TargetsPageProps {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

export default async function TargetsPage({ searchParams }: TargetsPageProps) {
  const route = findRoute('targets');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api, query] = await Promise.all([getI18n(), getApi(), searchParams]);
  const { q, filters } = readFilters(query);
  const params: AdminTargetListParams = { ...toParams(q, filters), sort: 'name', limit: PAGE_SIZE };

  // Providers only fill the provider filter. Without them the filter is left out.
  const [first, providers] = await Promise.all([
    settle(api.admin.targets.list(params)),
    settle(api.admin.providers.list({ limit: 200 })),
  ]);
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.targets.title')}
          description={t('routes.targets.description')}
        />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <TargetsView
        initial={first.envelope}
        initialQ={q}
        initialFilters={filters}
        providers={
          providers.ok
            ? providers.envelope.data.map((provider) => ({ id: provider.id, name: provider.name }))
            : []
        }
      />
    </div>
  );
}
