import { settle } from '@netpulse/api-client';

import { DataRightsView } from '@/components/accounts/DataRightsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('dataRights');

export const generateMetadata = titled('routes.dataRights.title');

export default async function DataRightsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const [deletions, erasures] = await Promise.all([
    settle(api.admin.dataRights.deletions()),
    settle(api.admin.dataRights.erasures({ limit: 50 })),
  ]);
  return (
    <div className="np-page np-stack">
      <DataRightsView
        deletions={deletions.ok ? deletions.envelope : undefined}
        erasures={erasures.ok ? erasures.envelope : undefined}
      />
    </div>
  );
}
