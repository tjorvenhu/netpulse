import { settle } from '@netpulse/api-client';

import { HealthView } from '@/components/overview/HealthView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.health.title');

const route = findRoute('health');

/** System Health: the overall state of the platform and every component with its metrics. */
export default async function HealthPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const health = await settle(api.admin.health());
  return <HealthView initial={health.envelope} problem={health.problem} />;
}
