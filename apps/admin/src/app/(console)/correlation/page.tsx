import { settle } from '@netpulse/api-client';

import { CorrelationView } from '@/components/intel/CorrelationView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.correlation.title');

const route = findRoute('correlation');

/** Correlation engine: activity, open anomalies by kind, incidents by status, settings. */
export default async function CorrelationPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const correlation = await settle(api.admin.correlation());
  return <CorrelationView initial={correlation.envelope} problem={correlation.problem} />;
}
