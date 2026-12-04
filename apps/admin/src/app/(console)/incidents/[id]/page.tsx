import { settle } from '@netpulse/api-client';

import { IncidentDetailView } from '@/components/intel/IncidentDetailView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.incidents.title');

const route = findRoute('incidents');

interface IncidentPageProps {
  params: Promise<{ id: string }>;
}

/** One incident: facts, analysis, evidence, timeline and the actions of incidents.write. */
export default async function IncidentPage({ params }: IncidentPageProps) {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [api, { id }] = await Promise.all([getApi(), params]);
  const key = decodeURIComponent(id);
  const detail = await settle(api.admin.incidents.get(key));
  return <IncidentDetailView key={key} id={key} initial={detail.envelope} problem={detail.problem} />;
}
