import { settle } from '@netpulse/api-client';

import { PipelineView } from '@/components/platform/PipelineView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('pipeline');

export const generateMetadata = titled('routes.pipeline.title');

export default async function PipelinePage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.pipeline());
  return (
    <div className="np-page np-stack">
      <PipelineView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
