import { settle } from '@netpulse/api-client';

import { OverviewView } from '@/components/overview/OverviewView';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('routes.overview.title');

/** State of the platform and of the observed Internet, side by side. Refreshes on the client. */
export default async function OverviewPage() {
  const api = await getApi();
  const overview = await settle(api.admin.overview());
  return <OverviewView initial={overview.envelope} problem={overview.problem} />;
}
