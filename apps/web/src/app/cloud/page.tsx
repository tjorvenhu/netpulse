import { settle } from '@netpulse/api-client';
import { CoverageLine, DemoTag, EmptyState, ErrorState, PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { CloudRegionsTable } from './CloudRegionsTable';

export const generateMetadata = titled('cloud.title');

export default async function CloudPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.cloud.list());
  const demo = result.envelope?.meta.demo;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('cloud.title')}
        description={t('cloud.description')}
        demo={demo}
        meta={result.envelope ? <CoverageLine coverage={result.envelope.meta.coverage} /> : undefined}
      />
      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : result.envelope.data.length === 0 ? (
        <EmptyState title={t('cloud.emptyTitle')} description={t('cloud.emptyText')} />
      ) : (
        result.envelope.data.map((provider) => (
          <Section
            key={provider.provider}
            title={provider.provider}
            count={t('cloud.regions', { count: provider.regions.length })}
            aside={demo ? <DemoTag /> : undefined}
          >
            <CloudRegionsTable provider={provider.provider} regions={provider.regions} demo={demo} />
          </Section>
        ))
      )}
    </div>
  );
}
