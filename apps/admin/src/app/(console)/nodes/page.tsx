import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { NodesView } from './NodesView';
import { formatSort, PAGE_SIZE, readUrlState, toListParams, writeUrlState } from './view-state';

export const generateMetadata = titled('routes.nodes.title');

interface NodesPageProps {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

export default async function NodesPage({ searchParams }: NodesPageProps) {
  const [{ t }, api, query] = await Promise.all([getI18n(), getApi(), searchParams]);
  const state = readUrlState(query);

  // Countries and versions only fill the filter menus. Without them the filters are left out.
  const [first, countries, overview] = await Promise.all([
    settle(
      api.admin.nodes.list({
        ...toListParams(state.q, state.filters),
        sort: formatSort(state.sort),
        limit: PAGE_SIZE,
      }),
    ),
    settle(api.public.countries.list({ limit: 200 })),
    settle(api.admin.overview()),
  ]);

  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader title={t('routes.nodes.title')} description={t('routes.nodes.description')} />
        <ErrorState problem={first.problem} />
      </div>
    );
  }

  const countryCodes = countries.ok ? countries.envelope.data.map((country) => country.code) : [];
  const versions = overview.ok ? overview.envelope.data.agent_versions.map((entry) => entry.version) : [];

  return (
    <div className="np-page np-stack">
      {/* A link to /nodes with other filters starts the view over. */}
      <NodesView
        key={writeUrlState(state)}
        initial={first.envelope}
        initialState={state}
        countries={countryCodes}
        versions={versions}
      />
    </div>
  );
}
