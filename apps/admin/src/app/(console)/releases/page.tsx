import { settle } from '@netpulse/api-client';

import { ReleasesView } from '@/components/platform/ReleasesView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('releases');

export const generateMetadata = titled('routes.releases.title');

export default async function ReleasesPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.releases.list({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <ReleasesView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
