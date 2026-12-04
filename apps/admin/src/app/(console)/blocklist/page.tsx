import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { BlocklistView } from './BlocklistView';

export const generateMetadata = titled('routes.blocklist.title');

export default async function BlocklistPage() {
  const route = findRoute('blocklist');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const first = await settle(api.admin.blocklist.list({ limit: 50 }));
  if (!first.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.blocklist.title')}
          description={t('routes.blocklist.description')}
        />
        <ErrorState problem={first.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <BlocklistView initial={first.envelope} />
    </div>
  );
}
