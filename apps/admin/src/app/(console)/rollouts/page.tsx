import { settle } from '@netpulse/api-client';

import { RolloutsView } from '@/components/platform/RolloutsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('rollouts');

export const generateMetadata = titled('routes.rollouts.title');

export default async function RolloutsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.rollouts.list({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <RolloutsView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
