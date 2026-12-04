import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import {
  AsnLabel,
  CountryLabel,
  CoverageLine,
  DefinitionList,
  ErrorState,
  Freshness,
  Link,
  NoData,
  PageHeader,
  Section,
  StatusText,
} from '@netpulse/ui';

import { continentKey } from '@/components/data/continents';
import styles from '@/components/data/data.module.css';
import { MetricPanel } from '@/components/data/MetricPanel';
import { TargetTable } from '@/components/data/TargetTable';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { mainObservation, observedState } from '@/lib/observed';

interface Props {
  params: Promise<{ slug: string }>;
}

const loadIxp = async (slug: string) => {
  const api = await getApi();
  return settle(api.public.ixps.get(slug));
};

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { slug } = await params;
  const result = await loadIxp(decodeURIComponent(slug));
  return { title: result.ok ? result.envelope.data.name : decodeURIComponent(slug) };
}

/** One Internet exchange point: registry facts and the measured targets that belong to it. */
export default async function IxpPage({ params }: Props) {
  const { slug } = await params;
  const { t } = await getI18n();
  const result = await loadIxp(decodeURIComponent(slug));
  if (!result.ok) {
    if (result.problem.status === 404) notFound();
    return (
      <div className="np-page">
        <ErrorState problem={result.problem} />
      </div>
    );
  }
  const ixp = result.envelope.data;
  const { meta } = result.envelope;
  const main = mainObservation(ixp);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={ixp.name}
        description={t('ixps.detailDescription')}
        demo={meta.demo}
        actions={
          <Link href="/ixps" variant="quiet">
            {t('ixps.back')}
          </Link>
        }
        meta={
          <span className={styles.headerMeta}>
            <StatusText state={observedState(ixp.state)} />
            <CountryLabel code={ixp.country} />
            <Freshness freshness={meta.freshness} />
          </span>
        }
      />

      <div className={styles.detail}>
        <div className="np-stack">
          {main ? (
            <MetricPanel
              metric="latency"
              filters={{ target: main.slug }}
              title={t('ixps.chartTitle', { name: main.name })}
              chartLabel={t('data.charts.latencyLabel', { name: main.name })}
            />
          ) : null}
          <Section title={t('ixps.observations')} count={ixp.observations.length}>
            <TargetTable
              rows={ixp.observations}
              demo={meta.demo}
              aria-label={t('ixps.observations')}
              emptyTitle={t('ixps.noObservations')}
              emptyText={t('ixps.noObservationsText')}
            />
            <CoverageLine coverage={meta.coverage} className={styles.belowFigures} />
          </Section>
        </div>

        <aside className="np-stack">
          <Section title={t('data.facts')}>
            <DefinitionList
              variant="rows"
              items={[
                { id: 'city', term: t('ixps.columns.city'), value: ixp.city || <NoData /> },
                { id: 'country', term: t('ixps.columns.country'), value: <CountryLabel code={ixp.country} /> },
                {
                  id: 'continent',
                  term: t('data.region'),
                  value: ixp.continent ? t(`data.continents.${continentKey(ixp.continent)}`) : <NoData />,
                },
                {
                  id: 'asn',
                  term: t('ixps.columns.asn'),
                  value: ixp.asn === null ? <NoData /> : <AsnLabel asn={ixp.asn} href={`/networks/${ixp.asn}`} />,
                },
                { id: 'operator', term: t('data.target.operator'), value: ixp.provider ?? <NoData /> },
                {
                  id: 'website',
                  term: t('ixps.website'),
                  value: ixp.website ? <Link href={ixp.website}>{ixp.website}</Link> : <NoData />,
                },
                {
                  id: 'source',
                  term: t('data.target.source'),
                  value: ixp.source ? <Link href={ixp.source.url}>{ixp.source.name}</Link> : <NoData />,
                },
              ]}
            />
          </Section>
        </aside>
      </div>
    </div>
  );
}
