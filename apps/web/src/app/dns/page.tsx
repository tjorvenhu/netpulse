import { settle } from '@netpulse/api-client';
import { CoverageLine, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { DnsTable } from './DnsTable';

export const generateMetadata = titled('dns.title');

export default async function DnsPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const first = await settle(api.public.dns.list({ limit: 50, sort: '-nodes_reporting' }));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('dns.title')}
        description={t('dns.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <CoverageLine coverage={first.envelope.meta.coverage} /> : undefined}
      />
      <DnsTable initial={first.envelope} />
    </div>
  );
}
