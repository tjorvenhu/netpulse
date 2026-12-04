import { settle } from '@netpulse/api-client';

import { RoutingView } from '@/components/intel/RoutingView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

export const generateMetadata = titled('routes.routing.title');

const route = findRoute('routing');

/** Routing: BGP events and the watchlist of prefixes. */
export default async function RoutingPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const [events, watchlist] = await Promise.all([
    settle(api.admin.routing.events({ range: '7d' })),
    settle(api.admin.routing.watchlist.list()),
  ]);
  return (
    <div className="np-page np-stack">
      <RoutingView
        initialEvents={events.envelope}
        eventsProblem={events.problem}
        initialWatchlist={watchlist.envelope}
        watchlistProblem={watchlist.problem}
      />
    </div>
  );
}
