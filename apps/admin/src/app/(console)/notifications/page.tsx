import { settle } from '@netpulse/api-client';

import { NotificationsView } from '@/components/accounts/NotificationsView';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

const route = findRoute('notifications');

export const generateMetadata = titled('routes.notifications.title');

export default async function NotificationsPage() {
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const api = await getApi();
  const [channels, rules, deliveries] = await Promise.all([
    settle(api.admin.notifications.channels.list()),
    settle(api.admin.notifications.rules.list()),
    settle(api.admin.notifications.deliveries({ limit: 50 })),
  ]);
  return (
    <div className="np-page np-stack">
      <NotificationsView
        channels={channels.ok ? channels.envelope : undefined}
        rules={rules.ok ? rules.envelope : undefined}
        deliveries={deliveries.ok ? deliveries.envelope : undefined}
      />
    </div>
  );
}
