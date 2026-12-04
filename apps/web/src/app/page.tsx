import { settle } from '@netpulse/api-client';

import { OverviewView } from '@/components/overview/OverviewView';
import { getApi } from '@/lib/api';

/** The overview: the live state of the observed Internet as one composition. */
export default async function OverviewPage() {
  const api = await getApi();
  const [overview, availability, resolvers, globe] = await Promise.all([
    settle(api.public.overview()),
    settle(api.public.timeseries('availability', { range: '24h' })),
    // All of the first page: the resolver table picks the most observed ones.
    settle(api.public.dns.list({ limit: 200 })),
    settle(api.public.globe()),
  ]);

  return (
    <OverviewView
      overview={overview.envelope}
      availability={availability.envelope}
      resolvers={resolvers.envelope}
      globe={globe.envelope}
    />
  );
}
