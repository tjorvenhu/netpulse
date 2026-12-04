import { settle, type IncidentStatus } from '@netpulse/api-client';

import { IncidentsView } from '@/components/intel/IncidentsView';
import { INCIDENT_STATUSES } from '@/components/intel/statuses';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.incidents.title');

const route = findRoute('incidents');

interface IncidentsPageProps {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

/** Incidents: list with filters, manual incidents for incidents.write. ?status= preselects a filter. */
export default async function IncidentsPage({ searchParams }: IncidentsPageProps) {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [api, query] = await Promise.all([getApi(), searchParams]);
  const status = ([] as string[])
    .concat(query.status ?? [])
    .filter((value): value is IncidentStatus => (INCIDENT_STATUSES as string[]).includes(value));
  const filters: Record<string, string[]> = status.length > 0 ? { status } : {};
  const first = await settle(api.admin.incidents.list({ status: status.length > 0 ? status : undefined }));
  return (
    <div className="np-page np-stack">
      <IncidentsView key={status.join(',')} initial={first.envelope} problem={first.problem} initialFilters={filters} />
    </div>
  );
}
