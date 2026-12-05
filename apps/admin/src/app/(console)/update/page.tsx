import { settle } from '@netpulse/api-client';

import { UpdateView } from '@/components/platform/UpdateView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.update.title');

const route = findRoute('update');

/** Server update: installed and available version, the update button and its progress. */
export default async function UpdatePage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const status = await settle(api.admin.update.status());
  return <UpdateView initial={status.envelope} problem={status.problem} />;
}
