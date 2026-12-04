import { settle } from '@netpulse/api-client';

import { CoverageView } from '@/components/intel/CoverageView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.coverage.title');

const route = findRoute('coverage');

/** Coverage: score, components, totals and gaps. */
export default async function CoveragePage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const report = await settle(api.admin.coverage());
  return <CoverageView initial={report.envelope} problem={report.problem} />;
}
