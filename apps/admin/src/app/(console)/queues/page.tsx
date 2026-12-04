import { settle } from '@netpulse/api-client';

import { QueuesView } from '@/components/platform/QueuesView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('queues');

export const generateMetadata = titled('routes.queues.title');

export default async function QueuesPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.queues());
  return (
    <div className="np-page np-stack">
      <QueuesView initial={first.ok ? first.envelope : undefined} problem={first.ok ? null : first.problem} />
    </div>
  );
}
