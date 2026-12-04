import { settle } from '@netpulse/api-client';

import { AnomaliesView } from '@/components/intel/AnomaliesView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.anomalies.title');

const route = findRoute('anomalies');

/** Anomalies with their scope, values and incident. */
export default async function AnomaliesPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.anomalies());
  return (
    <div className="np-page np-stack">
      <AnomaliesView initial={first.envelope} problem={first.problem} />
    </div>
  );
}
