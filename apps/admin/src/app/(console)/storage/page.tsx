import { settle } from '@netpulse/api-client';

import { StorageView } from '@/components/platform/StorageView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('storage');

export const generateMetadata = titled('routes.storage.title');

export default async function StoragePage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.storage.get());
  return (
    <div className="np-page np-stack">
      <StorageView initial={first.ok ? first.envelope : undefined} problem={first.ok ? null : first.problem} />
    </div>
  );
}
