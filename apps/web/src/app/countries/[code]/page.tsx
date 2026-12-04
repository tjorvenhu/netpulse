import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import {
  AsnLabel,
  CoverageLine,
  ErrorState,
  Freshness,
  Link,
  PageHeader,
  Section,
  Stat,
  StatusText,
  Tag,
  Value,
} from '@netpulse/ui';

import { continentKey } from '@/components/data/continents';
import styles from '@/components/data/data.module.css';
import { IncidentRows } from '@/components/data/IncidentRows';
import { MetricPanel } from '@/components/data/MetricPanel';
import { TargetTable } from '@/components/data/TargetTable';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';

interface Props {
  params: Promise<{ code: string }>;
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { code } = await params;
  const { fmt } = await getI18n();
  return { title: fmt.countryName(code.toUpperCase()) };
}

/** One country: state, figures with coverage, time series, regions, networks, resolvers, incidents. */
export default async function CountryPage({ params }: Props) {
  const { code: raw } = await params;
  const code = decodeURIComponent(raw).toUpperCase();
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.countries.get(code));
  if (!result.ok) {
    if (result.problem.status === 404) notFound();
    return (
      <div className="np-page">
        <ErrorState problem={result.problem} />
      </div>
    );
  }
  const country = result.envelope.data;
  const { meta } = result.envelope;
  const name = fmt.countryName(country.code);
  const withheld = meta.privacy && meta.privacy.suppressed > 0 ? meta.privacy : null;

  const header = (
    <PageHeader
      title={name}
      description={t('countries.detailDescription')}
      demo={meta.demo}
      actions={
        <>
          <Link href={`/explore?country=${country.code}`} variant="quiet">
            {t('countries.toExplore')}
          </Link>
          <Link href="/countries" variant="quiet">
            {t('countries.back')}
          </Link>
        </>
      }
      meta={
        <span className={styles.headerMeta}>
          <span className="np-mono">{country.code}</span>
          <StatusText state={country.state} />
          <Tag>{t(`state.coverage.${country.coverage_level}`)}</Tag>
          <span>{t(`data.continents.${continentKey(country.continent)}`)}</span>
          <Freshness freshness={meta.freshness} />
        </span>
      }
    />
  );
  const incidents = (
    <>
      <Section title={t('countries.openIncidents')} count={country.incidents_open.length}>
        <IncidentRows incidents={country.incidents_open} emptyTitle={t('countries.noOpenIncidents')} />
      </Section>
      <Section title={t('countries.recentIncidents')} count={country.incidents_recent.length}>
        <IncidentRows incidents={country.incidents_recent} emptyTitle={t('countries.noRecentIncidents')} />
      </Section>
    </>
  );

  if (country.suppressed) {
    // A group below the minimum: no figure about its nodes, not even a zero.
    return (
      <div className="np-page np-stack">
        {header}
        <p className={styles.prose}>{t('countries.suppressed')}</p>
        {incidents}
      </div>
    );
  }

  return (
    <div className="np-page np-stack">
      {header}

      {withheld ? (
        <p className={styles.quiet}>{t('data.privacyNote', { count: withheld.suppressed, k: withheld.min_group })}</p>
      ) : null}

      {country.coverage_level === 'insufficient' ? (
        <p className={styles.prose}>{t('countries.insufficient')}</p>
      ) : null}

      <div>
        <div className={styles.figures}>
          <Stat label={t('countries.columns.nodes')} value={country.nodes_online} />
          <Stat label={t('countries.columns.networks')} value={country.asns} note={t('countries.asnsNote')} />
          <Stat label={t('countries.networksKnown')} value={country.networks} />
          <Stat label={t('countries.columns.latency')} value={country.median_latency_ms} unit="ms" />
          <Stat label={t('countries.columns.loss')} value={country.loss_pct} unit="percent" />
          <Stat label={t('countries.columns.ipv6')} value={country.ipv6_node_share} unit="ratio" />
          <Stat label={t('countries.openIncidents')} value={country.incidents_open.length} />
        </div>
        <CoverageLine coverage={meta.coverage} className={styles.belowFigures} />
      </div>

      <div className={styles.grid2}>
        <MetricPanel
          metric="availability"
          filters={{ country: country.code }}
          title={t('data.charts.availability')}
          description={t('data.charts.availabilityNote')}
          chartLabel={t('data.charts.availabilityLabel', { name })}
        />
        <MetricPanel
          metric="latency"
          filters={{ country: country.code }}
          title={t('data.charts.latency')}
          chartLabel={t('data.charts.latencyLabel', { name })}
        />
      </div>

      <div className={styles.detail}>
        <div className="np-stack">
          <Section title={t('countries.providers')} count={country.providers.length} description={t('countries.providersNote')}>
            {country.providers.length === 0 ? (
              <p className={styles.quiet}>{t('countries.noProviders')}</p>
            ) : (
              <table className={styles.table}>
                <thead>
                  <tr>
                    <th scope="col">{t('countries.network')}</th>
                    <th scope="col">{t('countries.type')}</th>
                    <th scope="col" className={styles.num}>
                      {t('countries.columns.nodes')}
                    </th>
                    <th scope="col" className={styles.num}>
                      {t('countries.columns.latency')}
                    </th>
                    <th scope="col" className={styles.num}>
                      {t('countries.columns.loss')}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {country.providers.map((provider) => (
                    <tr key={provider.asn}>
                      <th scope="row">
                        <AsnLabel asn={provider.asn} name={provider.name} href={`/networks/${provider.asn}`} />
                      </th>
                      <td data-label={t('countries.type')}>{t(`state.networkType.${provider.network_type}`)}</td>
                      <td className={styles.num} data-label={t('countries.columns.nodes')}>
                        <Value value={provider.nodes_online} />
                      </td>
                      <td className={styles.num} data-label={t('countries.columns.latency')}>
                        <Value value={provider.median_latency_ms} unit="ms" />
                      </td>
                      <td className={styles.num} data-label={t('countries.columns.loss')}>
                        <Value value={provider.loss_pct} unit="percent" />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Section>

          <Section title={t('countries.resolvers')} description={t('countries.resolversNote')}>
            <TargetTable
              rows={country.dns}
              demo={meta.demo}
              hrefBase="/dns/"
              hideCategory
              aria-label={t('countries.resolvers')}
              emptyTitle={t('countries.noResolvers')}
            />
          </Section>
        </div>

        <aside className="np-stack">
          {incidents}
          <Section title={t('countries.regions')} description={t('countries.regionsNote')}>
            {country.regions.length === 0 ? (
              <p className={styles.quiet}>{t('data.noRows')}</p>
            ) : (
              <table className={styles.table}>
                <thead>
                  <tr>
                    <th scope="col">{t('countries.region')}</th>
                    <th scope="col" className={styles.num}>
                      {t('countries.columns.nodes')}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {country.regions.map((region) => (
                    <tr key={region.code}>
                      <th scope="row">{region.name}</th>
                      <td className={styles.num} data-label={t('countries.columns.nodes')}>
                        <Value value={region.nodes_online} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Section>
        </aside>
      </div>
    </div>
  );
}
