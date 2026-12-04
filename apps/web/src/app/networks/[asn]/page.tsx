import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import {
  CountryLabel,
  CoverageLine,
  DefinitionList,
  ErrorState,
  Freshness,
  Link,
  NoData,
  PageHeader,
  Section,
  Stat,
  StatusText,
  Tag,
  Value,
} from '@netpulse/ui';

import styles from '@/components/data/data.module.css';
import { IncidentRows } from '@/components/data/IncidentRows';
import { MetricPanel } from '@/components/data/MetricPanel';
import { RoutingRows } from '@/components/data/RoutingRows';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';

interface Props {
  params: Promise<{ asn: string }>;
}

function parseAsn(raw: string): number | null {
  const value = Number(decodeURIComponent(raw).replace(/^AS/i, ''));
  return Number.isInteger(value) && value > 0 && value <= 4294967295 ? value : null;
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { asn } = await params;
  const number = parseAsn(asn);
  return { title: number === null ? decodeURIComponent(asn) : `AS${number}` };
}

/** One network (autonomous system): figures, IP versions, time series, routing events, incidents. */
export default async function NetworkPage({ params }: Props) {
  const { asn: raw } = await params;
  const asn = parseAsn(raw);
  if (asn === null) notFound();
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.networks.get(asn));
  if (!result.ok) {
    if (result.problem.status === 404) notFound();
    return (
      <div className="np-page">
        <ErrorState problem={result.problem} />
      </div>
    );
  }
  const network = result.envelope.data;
  const { meta } = result.envelope;
  const label = `AS${network.asn}`;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={network.name || label}
        description={network.org_name || undefined}
        demo={meta.demo}
        actions={
          <>
            <Link href={`/explore?asn=${network.asn}`} variant="quiet">
              {t('networks.toExplore')}
            </Link>
            <Link href="/networks" variant="quiet">
              {t('networks.back')}
            </Link>
          </>
        }
        meta={
          <span className={styles.headerMeta}>
            <span className="np-mono">{label}</span>
            <StatusText state={network.state} />
            <Tag title={t(`state.networkType.${network.network_type}`)}>
              {t(`state.networkType.${network.network_type}`)}
            </Tag>
            <CountryLabel code={network.country} />
            <Freshness freshness={meta.freshness} />
          </span>
        }
      />

      {network.suppressed ? (
        // A group below the minimum: no figure about its nodes, not even a zero.
        <>
          <p className={styles.prose}>{t('networks.suppressed')}</p>
          <div className={styles.figures}>
            <Stat label={t('networks.columns.v4')} value={network.prefixes_v4} />
            <Stat label={t('networks.columns.v6')} value={network.prefixes_v6} />
          </div>
        </>
      ) : (
        <div>
          <div className={styles.figures}>
            <Stat label={t('networks.columns.nodes')} value={network.nodes_online} />
            <Stat label={t('networks.columns.latency')} value={network.median_latency_ms} unit="ms" />
            <Stat label={t('networks.columns.loss')} value={network.loss_pct} unit="percent" />
            <Stat label={t('networks.columns.v4')} value={network.prefixes_v4} />
            <Stat label={t('networks.columns.v6')} value={network.prefixes_v6} />
          </div>
          <CoverageLine coverage={meta.coverage} className={styles.belowFigures} />
        </div>
      )}

      {network.suppressed ? null : (
        <div className={styles.grid2}>
          <MetricPanel
            metric="availability"
            filters={{ asn: network.asn }}
            title={t('data.charts.availability')}
            description={t('data.charts.availabilityNote')}
            chartLabel={t('data.charts.availabilityLabel', { name: label })}
          />
          <MetricPanel
            metric="latency"
            filters={{ asn: network.asn }}
            title={t('data.charts.latency')}
            chartLabel={t('data.charts.latencyLabel', { name: label })}
          />
        </div>
      )}

      <div className={styles.detail}>
        <div className="np-stack">
          <Section title={t('networks.byIpVersion')}>
            <table className={styles.table}>
              <thead>
                <tr>
                  <th scope="col">{t('data.target.ip')}</th>
                  <th scope="col" className={styles.num}>
                    {t('data.target.latency')}
                  </th>
                  <th scope="col" className={styles.num}>
                    {t('data.target.success')}
                  </th>
                  <th scope="col" className={styles.num}>
                    {t('data.target.nodes')}
                  </th>
                </tr>
              </thead>
              <tbody>
                {network.by_ip_version.map((entry) => (
                  <tr key={entry.ip_version}>
                    <th scope="row" className="np-mono">
                      IPv{entry.ip_version}
                    </th>
                    <td className={styles.num} data-label={t('data.target.latency')}>
                      <Value value={entry.median_latency_ms} unit="ms" />
                    </td>
                    <td className={styles.num} data-label={t('data.target.success')}>
                      <Value value={entry.success_rate} unit="ratio" />
                    </td>
                    <td className={styles.num} data-label={t('data.target.nodes')}>
                      <Value value={entry.nodes} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Section>

          <Section
            title={t('networks.routingEvents')}
            count={network.routing_events.length}
            description={t('networks.routingNote')}
            aside={
              <Link href={`/routing?asn=${network.asn}`} variant="quiet">
                {t('networks.allRouting')}
              </Link>
            }
          >
            <RoutingRows events={network.routing_events} emptyTitle={t('networks.noRouting')} />
          </Section>
        </div>

        <aside className="np-stack">
          <Section title={t('data.facts')}>
            <DefinitionList
              variant="rows"
              items={[
                { id: 'org', term: t('networks.columns.org'), value: network.org_name || <NoData /> },
                { id: 'rir', term: t('networks.rir'), value: network.rir || <NoData /> },
                {
                  id: 'website',
                  term: t('networks.website'),
                  value: network.website ? <Link href={network.website}>{network.website}</Link> : <NoData />,
                },
                {
                  id: 'peeringdb',
                  term: 'PeeringDB',
                  value: network.peeringdb_url ? (
                    <Link href={network.peeringdb_url}>{t('networks.peeringdbEntry')}</Link>
                  ) : (
                    <NoData />
                  ),
                },
              ]}
            />
          </Section>

          <Section title={t('data.incidents')} count={network.incidents.length}>
            <IncidentRows incidents={network.incidents} emptyTitle={t('data.noIncidents')} />
          </Section>

          {network.related_entities.length > 0 ? (
            <Section title={t('networks.related')}>
              <ul className={styles.rows}>
                {network.related_entities.map((entity) => (
                  <li key={`${entity.kind}-${entity.name}`} className={styles.row}>
                    {entity.href ? (
                      <Link href={entity.href} variant="quiet">
                        {entity.name}
                      </Link>
                    ) : (
                      <span>{entity.name}</span>
                    )}
                    <span className={styles.quiet}>{entity.kind}</span>
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}
        </aside>
      </div>
    </div>
  );
}
