import { settle } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { ExploreView } from './ExploreView';
import { readScope, readTab } from './exploreState';

export const generateMetadata = titled('explore.title');

type SearchParams = Record<string, string | string[] | undefined>;

interface Props {
  searchParams: Promise<SearchParams>;
}

/** The parameters of the address that are set, so country, network and target pages can link into Explore. */
function present(params: SearchParams): Record<string, string | string[]> {
  const out: Record<string, string | string[]> = {};
  for (const [key, value] of Object.entries(params)) if (value !== undefined) out[key] = value;
  return out;
}

export default async function ExplorePage({ searchParams }: Props) {
  const { t } = await getI18n();
  const api = await getApi();
  const [params, session] = await Promise.all([searchParams, settle(api.public.me.session())]);
  const query = present(params);

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('explore.title')} description={t('explore.description')} />
      <ExploreView initialScope={readScope(query)} initialTab={readTab(query)} signedIn={session.ok} />
    </div>
  );
}
