import { settle } from '@netpulse/api-client';

import { ApiKeysView } from '@/components/accounts/ApiKeysView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('apiKeys');

export const generateMetadata = titled('routes.apiKeys.title');

export default async function ApiKeysPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const first = await settle(api.admin.apiKeys.list({ limit: 50 }));
  return (
    <div className="np-page np-stack">
      <ApiKeysView initial={first.ok ? first.envelope : undefined} />
    </div>
  );
}
