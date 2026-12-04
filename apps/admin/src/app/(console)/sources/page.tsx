import { settle } from '@netpulse/api-client';

import { SourcesView } from '@/components/intel/SourcesView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.sources.title');

const route = findRoute('sources');

/** External sources: incidents on the status pages of providers. */
export default async function SourcesPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.externalStatus());
  return (
    <div className="np-page np-stack">
      <SourcesView initial={first.envelope} problem={first.problem} />
    </div>
  );
}
