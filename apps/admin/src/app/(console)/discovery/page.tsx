import { settle } from '@netpulse/api-client';
import { ErrorState, PageHeader } from '@netpulse/ui';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { DiscoveryView } from './DiscoveryView';

export const generateMetadata = titled('routes.discovery.title');

export default async function DiscoveryPage() {
  const route = findRoute('discovery');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [{ t }, api] = await Promise.all([getI18n(), getApi()]);
  const [sources, runs] = await Promise.all([
    settle(api.admin.discovery.sources({ limit: 200 })),
    settle(api.admin.discovery.runs({ limit: 50 })),
  ]);
  if (!sources.ok) {
    return (
      <div className="np-page np-stack">
        <PageHeader
          title={t('routes.discovery.title')}
          description={t('routes.discovery.description')}
        />
        <ErrorState problem={sources.problem} />
      </div>
    );
  }
  return (
    <div className="np-page np-stack">
      <DiscoveryView sources={sources.envelope} runs={runs.ok ? runs.envelope : undefined} />
    </div>
  );
}
