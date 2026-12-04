import { settle } from '@netpulse/api-client';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { NetworksView } from './NetworksView';

export const generateMetadata = titled('routes.networks.title');

export default async function NetworksPage() {
  const route = findRoute('networks');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  // Countries only fill the filter. Without them the filter is left out.
  const [first, countries] = await Promise.all([
    settle(api.admin.networks({ limit: 100 })),
    settle(api.public.countries.list({ limit: 200 })),
  ]);
  return (
    <div className="np-page np-stack">
      <NetworksView
        initial={first.ok ? first.envelope : undefined}
        countries={countries.ok ? countries.envelope.data.map((country) => country.code) : []}
      />
    </div>
  );
}
