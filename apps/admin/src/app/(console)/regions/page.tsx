import { settle } from '@netpulse/api-client';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { RegionsView } from './RegionsView';

export const generateMetadata = titled('routes.regions.title');

export default async function RegionsPage() {
  const route = findRoute('regions');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  // Countries only fill the filter. Without them the filter is left out.
  const [first, countries] = await Promise.all([
    settle(api.admin.regions({ level: 'country', limit: 100 })),
    settle(api.public.countries.list({ limit: 200 })),
  ]);
  return (
    <div className="np-page np-stack">
      <RegionsView
        initial={first.ok ? first.envelope : undefined}
        countries={countries.ok ? countries.envelope.data.map((country) => country.code) : []}
      />
    </div>
  );
}
