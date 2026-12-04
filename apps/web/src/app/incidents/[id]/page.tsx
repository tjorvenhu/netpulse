import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { settle, type IncidentExternalSignal } from '@netpulse/api-client';
import {
  CoverageLine,
  DefinitionList,
  ErrorState,
  Link,
  PageHeader,
  Section,
  SeverityTag,
  Tag,
  TimeAgo,
  Value,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';
import { renderText } from '@netpulse/i18n';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';

import { IncidentReplay } from './IncidentReplay';
import styles from './incident.module.css';

interface Props {
  params: Promise<{ id: string }>;
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { id } = await params;
  return { title: decodeURIComponent(id) };
}

/** The observations and hypotheses in the reader's language, by their English sentence. */
function localizedStatements(
  t: Parameters<typeof renderText>[0],
  english: readonly string[],
  texts: readonly (Parameters<typeof renderText>[1] | null)[] | undefined,
): Map<string, string> {
  return new Map(english.map((text, index) => [text, renderText(t, texts?.[index], text)]));
}

/** The network or country a signal of another observatory names. */
function signalScope(signal: IncidentExternalSignal): string {
  if (signal.asn !== null) return `AS${signal.asn}${signal.scope_name ? ` ${signal.scope_name}` : ''}`;
  return signal.scope_name || signal.country || signal.scope_type;
}

/** One incident: what was measured, what might explain it, and how it developed. */
export default async function IncidentPage({ params }: Props) {
  const { id } = await params;
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.incidents.get(decodeURIComponent(id)));

  if (!result.ok) {
    if (result.problem.status === 404) notFound();
    return (
      <div className="np-page">
        <ErrorState problem={result.problem} />
      </div>
    );
  }

  const incident = result.envelope.data;
  const { analysis } = incident;
  const demo = result.envelope.meta.demo === true;
  // Signals of other observatories are shown only with the attribution their terms require.
  const signals = (incident.external_signals ?? []).filter((signal) => signal.attribution.trim() !== '');
  const title = renderText(t, incident.title_text, incident.title);
  const statements = new Map([
    ...localizedStatements(t, analysis.observations, analysis.observations_text),
    ...localizedStatements(t, analysis.hypotheses, analysis.hypotheses_text),
  ]);
  const annotations = [
    {
      incident_id: incident.id,
      public_id: incident.public_id,
      title,
      severity: incident.severity,
      from: incident.started_at,
      to: incident.resolved_at,
    },
  ];

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={title}
        description={renderText(t, incident.summary_text, incident.summary)}
        demo={result.envelope.meta.demo}
        actions={
          <Link href="/incidents" variant="quiet">
            {t('incidents.detail.back')}
          </Link>
        }
        meta={
          <span className={styles.meta}>
            <span className="np-mono">{incident.public_id}</span>
            <SeverityTag severity={incident.severity} />
            <Tag>{t(`state.incident.${incident.status}`)}</Tag>
            <span>{t(`state.category.${incident.category}`)}</span>
          </span>
        }
      />

      <IncidentReplay incident={incident} demo={demo} />

      <div className={styles.columns}>
        <div className="np-stack">
          <Section title={t('incidents.detail.observations')} description={t('incidents.detail.observationsHint')}>
            {analysis.observations.length > 0 ? (
              <ul className={styles.statements}>
                {analysis.observations.map((text) => (
                  <li key={text}>{statements.get(text) ?? text}</li>
                ))}
              </ul>
            ) : (
              <p className={styles.quiet}>{t('incidents.detail.noObservations')}</p>
            )}
          </Section>

          {analysis.confirmed_cause ? (
            <Section title={t('incidents.detail.cause')}>
              <p>{analysis.confirmed_cause}</p>
            </Section>
          ) : null}

          {analysis.hypotheses.length > 0 ? (
            <Section title={t('incidents.detail.hypotheses')} description={t('incidents.detail.hypothesesHint')}>
              <ul className={styles.statements} data-kind="hypothesis">
                {analysis.hypotheses.map((text) => (
                  <li key={text}>{statements.get(text) ?? text}</li>
                ))}
              </ul>
            </Section>
          ) : null}

          {incident.charts.length > 0 ? (
            <Section title={t('incidents.detail.charts')} description={t('incidents.detail.chartsNote')}>
              <TimeSeriesChart
                series={incident.charts.map((series) => ({
                  ...series,
                  label: t.dynamic(`incidents.detail.series.${series.key}`, undefined, series.label),
                }))}
                annotations={annotations}
                aria-label={t('incidents.detail.chartsLabel')}
                demo={demo}
                showNoDataBand
              />
            </Section>
          ) : null}

          {analysis.explanation.length > 0 ? (
            <Section title={t('incidents.detail.explanation')}>
              <ol className={styles.statements}>
                {analysis.explanation.map((text) => (
                  <li key={text}>{text}</li>
                ))}
              </ol>
            </Section>
          ) : null}

          {incident.evidence.length > 0 ? (
            <Section title={t('incidents.detail.evidence')} count={incident.evidence.length}>
              <ol className={styles.timeline}>
                {incident.evidence.map((item) => (
                  <li key={item.id}>
                    <time dateTime={item.at} className="np-mono">
                      {fmt.stamp(item.at)}
                    </time>
                    <span className={styles.evidence}>
                      <Tag tone={item.classification === 'confirmed' ? 'info' : 'neutral'}>
                        {t(`incidents.detail.classification.${item.classification}`)}
                      </Tag>
                      <span data-kind={item.classification}>{statements.get(item.summary) ?? item.summary}</span>
                    </span>
                  </li>
                ))}
              </ol>
            </Section>
          ) : null}

          <Section title={t('incidents.detail.timeline')}>
            {incident.timeline.length > 0 ? (
              <ol className={styles.timeline}>
                {incident.timeline.map((event) => (
                  <li key={event.id}>
                    <time dateTime={event.at} className="np-mono">
                      {fmt.stamp(event.at)}
                    </time>
                    <span>{event.message}</span>
                  </li>
                ))}
              </ol>
            ) : (
              <p className={styles.quiet}>{t('incidents.detail.noTimeline')}</p>
            )}
          </Section>
        </div>

        <aside className="np-stack">
          <Section title={t('incidents.detail.facts')}>
            <DefinitionList
              variant="rows"
              items={[
                { term: t('incidents.columns.impact'), value: t(`state.impact.${incident.impact}`) },
                { term: t('incidents.columns.started'), value: <TimeAgo at={incident.started_at} /> },
                { term: t('incidents.detail.detected'), value: <TimeAgo at={incident.detected_at} /> },
                {
                  term: t('incidents.detail.confirmed'),
                  value: incident.confirmed_at ? (
                    <TimeAgo at={incident.confirmed_at} />
                  ) : (
                    t('incidents.detail.notConfirmed')
                  ),
                },
                {
                  term: t('incidents.columns.resolved'),
                  value: incident.resolved_at ? <TimeAgo at={incident.resolved_at} /> : t('incidents.open'),
                },
                {
                  term: t('incidents.columns.nodes'),
                  value: t('incidents.nodesOf', {
                    affected: fmt.integer(incident.nodes_affected),
                    observing: fmt.integer(incident.nodes_observing),
                  }),
                },
                { term: t('incidents.columns.networks'), value: fmt.integer(incident.asns_affected) },
                { term: t('incidents.columns.confidence'), value: <Value value={incident.confidence} unit="ratio" /> },
              ]}
            />
            <CoverageLine coverage={result.envelope.meta.coverage} />
          </Section>

          {incident.entities.length > 0 ? (
            <Section title={t('incidents.detail.entities')}>
              <ul className={styles.entities}>
                {incident.entities.map((entity) => (
                  <li key={`${entity.type}-${entity.id}`}>
                    <span>{entity.label}</span>
                    <span className={styles.quiet}>{t(`incidents.detail.role.${entity.role}`)}</span>
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}

          {incident.external_status.length > 0 ? (
            <Section title={t('incidents.detail.external')}>
              <ul className={styles.entities}>
                {incident.external_status.map((entry) => (
                  <li key={entry.url}>
                    <Link href={entry.url}>
                      {entry.provider}: {entry.title}
                    </Link>
                    <span className={styles.quiet}>{entry.status}</span>
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}

          {signals.length > 0 ? (
            <Section title={t('incidents.detail.signals')} description={t('incidents.detail.signalsHint')}>
              <ul className={styles.signals}>
                {signals.map((signal) => {
                  const what = t(
                    signal.signal_type === 'traffic_anomaly'
                      ? 'incidents.detail.signalType.traffic_anomaly'
                      : 'incidents.detail.signalType.outage',
                  );
                  const heading = `${signal.source}: ${what}, ${signalScope(signal)}`;
                  return (
                    <li key={`${signal.source_id}-${signal.started_at}-${signal.scope_type}-${signal.asn ?? signal.country ?? ''}`}>
                      {signal.url ? <Link href={signal.url}>{heading}</Link> : <span>{heading}</span>}
                      <span className={styles.quiet}>
                        {signal.ended_at
                          ? t('incidents.detail.signalRange', {
                              from: fmt.stamp(signal.started_at),
                              to: fmt.stamp(signal.ended_at),
                            })
                          : t('incidents.detail.signalSince', { time: fmt.stamp(signal.started_at) })}
                      </span>
                      <small className={styles.attribution}>
                        {signal.attribution}{' '}
                        {signal.license_url ? (
                          <Link href={signal.license_url} variant="quiet">
                            {t('incidents.detail.signalLicense', { license: signal.license })}
                          </Link>
                        ) : (
                          t('incidents.detail.signalLicense', { license: signal.license })
                        )}
                      </small>
                    </li>
                  );
                })}
              </ul>
            </Section>
          ) : null}
        </aside>
      </div>
    </div>
  );
}
