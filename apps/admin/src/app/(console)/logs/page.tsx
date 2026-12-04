import { settle } from '@netpulse/api-client';

import { LogsView } from '@/components/platform/LogsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('logs');

export const generateMetadata = titled('routes.logs.title');

export default async function LogsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.logs({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <LogsView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
