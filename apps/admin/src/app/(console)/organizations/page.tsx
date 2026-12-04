import { settle } from '@netpulse/api-client';

import { OrganizationsView } from '@/components/community/OrganizationsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('organizations');

export const generateMetadata = titled('routes.organizations.title');

export default async function OrganizationsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.organizations.list({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <OrganizationsView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
