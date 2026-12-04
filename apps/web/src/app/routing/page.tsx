import { settle } from '@netpulse/api-client';
import { Freshness, PageHeader, Section } from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { RoutingStatsPanel } from './RoutingStatsPanel';
import { RoutingTable } from './RoutingTable';

export const generateMetadata = titled('routing.title');

interface Props {
  searchParams: Promise<{ asn?: string | string[] }>;
}

function parseAsn(value: string | string[] | undefined): number | null {
  const text = Array.isArray(value) ? value[0] : value;
  if (!text) return null;
  const number = Number(text.replace(/^AS/i, ''));
  return Number.isInteger(number) && number > 0 && number <= 4294967295 ? number : null;
}

/** Routing activity and notable events from public BGP data. Anomalies are suspicions. */
export default async function RoutingPage({ searchParams }: Props) {
  const { t } = await getI18n();
  const asn = parseAsn((await searchParams).asn);
  const api = await getApi();
  const [first, stats] = await Promise.all([
    settle(api.public.routing.events({ limit: 50, range: '24h', asn: asn ?? undefined })),
    settle(api.public.routing.stats({ range: '24h' })),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routing.title')}
        description={t('routing.description')}
        demo={first.envelope?.meta.demo}
        meta={first.envelope ? <Freshness freshness={first.envelope.meta.freshness} /> : undefined}
      />
      <RoutingStatsPanel initial={stats.envelope} />
      <Section
        title={asn === null ? t('routing.eventsTitle') : t('routing.eventsOf', { asn: `AS${asn}` })}
        description={t('routing.suspicionNote')}
      >
        <RoutingTable initial={first.envelope} asn={asn} initialRange="24h" />
      </Section>
      <Section title={t('routing.aboutTitle')} level={2}>
        <div className={`site-prose ${styles.prose}`}>
          <p>{t('routing.about1')}</p>
          <p>{t('routing.about2')}</p>
        </div>
      </Section>
    </div>
  );
}
