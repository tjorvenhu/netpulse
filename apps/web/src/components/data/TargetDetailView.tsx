import type { Envelope, TargetDetail } from '@netpulse/api-client';
import {
  AsnLabel,
  CountryLabel,
  CoverageLine,
  DefinitionList,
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
import { BarList } from '@netpulse/ui/charts';

import { getI18n } from '@/i18n/server';

import { continentKey } from './continents';
import styles from './data.module.css';
import { IncidentRows } from './IncidentRows';
import { MetricPanel } from './MetricPanel';

const DNS_CATEGORIES = new Set(['dns_resolver', 'dns_root', 'dns_tld', 'dns_authoritative']);

export interface TargetDetailViewProps {
  envelope: Envelope<TargetDetail>;
  /** Link back to the list the visitor came from. */
  back: { href: string; label: string };
}

/**
 * One measured target: what it is, its values with the coverage behind them, the values by
 * region, IP version and protocol, the error classes and related incidents.
 */
export async function TargetDetailView({ envelope, back }: TargetDetailViewProps) {
  const { t, fmt } = await getI18n();
  const target = envelope.data;
  const { meta } = envelope;
  const dns = DNS_CATEGORIES.has(target.category);
  const totalErrors = target.errors.reduce((sum, entry) => sum + entry.count, 0);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={target.name}
        description={target.description || undefined}
        demo={meta.demo}
        actions={
          <Link href={back.href} variant="quiet">
            {back.label}
          </Link>
        }
        meta={
          <span className={styles.headerMeta}>
            <StatusText state={target.state} />
            <Tag>{t(`state.targetCategory.${target.category}`)}</Tag>
            <span className="np-mono">{target.host_display}</span>
            <Freshness freshness={meta.freshness} />
          </span>
        }
      />

      <div>
        <div className={styles.figures}>
          <Stat label={t('data.target.latency')} value={target.median_latency_ms} unit="ms" />
          <Stat label={t('data.target.p95')} value={target.p95_latency_ms} unit="ms" />
          <Stat
            label={t('data.target.success')}
            value={target.success_rate}
            unit="ratio"
            note={
              target.success_rate_change_24h === null
                ? undefined
                : t('data.target.changeNote', { points: fmt.points(target.success_rate_change_24h) })
            }
          />
          <Stat label={t('data.target.loss')} value={target.loss_pct} unit="percent" />
          <Stat label={t('data.target.nodes')} value={target.nodes_reporting} />
          <Stat label={t('data.target.networks')} value={target.asns_reporting} />
          <Stat label={t('data.target.measurements')} value={target.measurements} unit="compact" />
        </div>
        <CoverageLine coverage={meta.coverage} className={styles.belowFigures} />
      </div>

      <div className={styles.detail}>
        <div className="np-stack">
          <MetricPanel
            metric={dns ? 'dns_latency' : 'latency'}
            filters={{ target: target.slug }}
            title={dns ? t('data.charts.dnsLatency') : t('data.charts.latency')}
            chartLabel={t('data.charts.latencyLabel', { name: target.name })}
          />
          <MetricPanel
            metric="availability"
            filters={{ target: target.slug }}
            title={t('data.charts.availability')}
            description={t('data.charts.availabilityNote')}
            chartLabel={t('data.charts.availabilityLabel', { name: target.name })}
          />

          <Section title={t('data.target.byRegion')} description={t('data.target.byRegionNote')}>
            {target.by_region.length === 0 ? (
              <p className={styles.quiet}>{t('data.noRows')}</p>
            ) : (
              <table className={styles.table}>
                <thead>
                  <tr>
                    <th scope="col">{t('data.region')}</th>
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
                  {target.by_region.map((entry) => (
                    <tr key={`${entry.continent}-${entry.country ?? ''}`}>
                      <th scope="row">
                        {entry.country ? (
                          <CountryLabel code={entry.country} />
                        ) : (
                          t(`data.continents.${continentKey(entry.continent)}`)
                        )}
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
            )}
          </Section>

          <div className={styles.grid2}>
            <Section title={t('data.target.byIpVersion')}>
              {target.by_ip_version.length === 0 ? (
                <p className={styles.quiet}>{t('data.noRows')}</p>
              ) : (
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
                    {target.by_ip_version.map((entry) => (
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
              )}
            </Section>

            <Section title={t('data.target.byProtocol')}>
              {target.by_protocol.length === 0 ? (
                <p className={styles.quiet}>{t('data.noRows')}</p>
              ) : (
                <table className={styles.table}>
                  <thead>
                    <tr>
                      <th scope="col">{t('data.target.protocol')}</th>
                      <th scope="col" className={styles.num}>
                        {t('data.target.latency')}
                      </th>
                      <th scope="col" className={styles.num}>
                        {t('data.target.success')}
                      </th>
                      <th scope="col" className={styles.num}>
                        {t('data.target.measurements')}
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {target.by_protocol.map((entry) => (
                      <tr key={entry.key}>
                        <th scope="row" className="np-mono">
                          {entry.key}
                        </th>
                        <td className={styles.num} data-label={t('data.target.latency')}>
                          <Value value={entry.median_latency_ms} unit="ms" />
                        </td>
                        <td className={styles.num} data-label={t('data.target.success')}>
                          <Value value={entry.success_rate} unit="ratio" />
                        </td>
                        <td className={styles.num} data-label={t('data.target.measurements')}>
                          <Value value={entry.measurements} unit="compact" />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </Section>
          </div>

          <Section
            title={t('data.target.errors')}
            description={
              totalErrors > 0 ? t('data.target.errorsNote', { count: fmt.integer(totalErrors) }) : undefined
            }
          >
            {target.errors.length === 0 ? (
              <p className={styles.quiet}>{t('data.target.noErrors')}</p>
            ) : (
              <BarList
                aria-label={t('data.target.errors')}
                unit="count"
                items={target.errors.map((entry) => ({
                  id: entry.error_class,
                  label: <span className="np-mono">{entry.error_class}</span>,
                  value: entry.count,
                }))}
              />
            )}
          </Section>
        </div>

        <aside className="np-stack">
          <Section title={t('data.facts')}>
            <DefinitionList
              variant="rows"
              items={[
                { id: 'operator', term: t('data.target.operator'), value: target.operator ?? <NoData /> },
                { id: 'provider', term: t('data.target.provider'), value: target.provider ?? <NoData /> },
                {
                  id: 'asn',
                  term: t('data.target.asn'),
                  value:
                    target.asn === null ? (
                      <NoData />
                    ) : (
                      <AsnLabel asn={target.asn} href={`/networks/${target.asn}`} />
                    ),
                },
                { id: 'country', term: t('data.target.country'), value: <CountryLabel code={target.country} /> },
                {
                  id: 'anycast',
                  term: t('data.target.anycast'),
                  value: target.anycast ? t('data.yes') : t('data.no'),
                },
                {
                  id: 'protocols',
                  term: t('data.target.protocols'),
                  value: <span className="np-mono">{target.protocols.join(' ')}</span>,
                },
                {
                  id: 'ip',
                  term: t('data.target.ip'),
                  value: <span className="np-mono">{target.ip_versions.map((v) => `IPv${v}`).join(' ')}</span>,
                },
                {
                  id: 'basis',
                  term: t('data.target.basis'),
                  value: target.approval_basis || <NoData />,
                },
                {
                  id: 'source',
                  term: t('data.target.source'),
                  value: target.source ? (
                    <Link href={target.source.url}>{target.source.name}</Link>
                  ) : (
                    <NoData />
                  ),
                },
              ]}
            />
          </Section>

          <Section title={t('data.incidents')} count={target.incidents.length}>
            <IncidentRows incidents={target.incidents} emptyTitle={t('data.noIncidents')} />
          </Section>
        </aside>
      </div>
    </div>
  );
}
