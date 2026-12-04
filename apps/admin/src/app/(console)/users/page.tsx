import { settle } from '@netpulse/api-client';

import { UsersView } from '@/components/accounts/UsersView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('users');

export const generateMetadata = titled('routes.users.title');

export default async function UsersPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.users.list({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <UsersView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
