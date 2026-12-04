'use client';

import { ArrowLeft, ExternalLink, Globe, Lock, MessageSquarePlus, Pencil, RefreshCw } from 'lucide-react';
import { useState, type ReactNode } from 'react';

import type { AdminIncidentDetail, AdminIncidentEvent, Envelope, Problem } from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { renderText } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  EmptyState,
  Link,
  PageHeader,
  Panel,
  Section,
  Skeleton,
  Tag,
  TimeAgo,
  Value,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useCan } from '@/components/shell/session';
import { ProblemView } from '@/components/work/ProblemView';
import { useAction } from '@/components/work/useAction';
import { useT } from '@/i18n/client';

import { useAnomalyColumns } from './AnomaliesView';
import { EditDialog, NoteDialog, StatusDialog } from './IncidentDialogs';
import styles from './intel.module.css';
import { ClassificationTag, Fact, IncidentStatusText, SeverityLabel, useWord, VisibilityTag } from './shared';

export interface IncidentDetailViewProps {
  /** Public ID or UUID from the address. */
  id: string;
  initial: Envelope<AdminIncidentDetail> | undefined;
  problem: Problem | undefined;
}

type DialogKind = 'status' | 'edit' | 'note';

/**
 * One incident for operators. The server render is the first answer; without one (an incident
 * this browser just created in the demo, for example) the page loads it itself.
 */
export function IncidentDetailView({ id, initial, problem }: IncidentDetailViewProps) {
  const t = useT();
  const query = useQuery(`admin/incidents/${id}`, (api, signal) => api.admin.incidents.get(id, { signal }), {
    fallbackData: initial,
    revalidateOnFocus: false,
  });
  const { data, meta, reload } = query;
  const failure = data ? undefined : (query.error?.problem ?? (query.isLoading ? undefined : problem));

  return (
    <div className="np-page np-stack">
      <Link href="/incidents" variant="quiet" className={styles.back}>
        <ArrowLeft aria-hidden size={14} />
        {t('intel.incident.back')}
      </Link>
      {data ? (
        <IncidentBody incident={data} demo={meta?.demo} reload={reload} />
      ) : failure ? (
        <>
          <PageHeader title={t('routes.incidents.title')} />
          <ProblemView problem={failure} onRetry={() => void reload()} />
        </>
      ) : (
        <div className="np-stack" aria-busy="true">
          <Skeleton variant="block" height={96} />
          <Skeleton variant="block" height={320} />
        </div>
      )}
    </div>
  );
}

function IncidentBody({
  incident,
  demo,
  reload,
}: {
  incident: AdminIncidentDetail;
  demo: boolean | undefined;
  reload: () => Promise<void>;
}) {
  const t = useT();
  const word = useWord();
  const api = useApiClient();
  const act = useAction();
  const canWrite = useCan('incidents.write');
  const [dialog, setDialog] = useState<DialogKind | null>(null);
  const [round, setRound] = useState(0);
  const [toggling, setToggling] = useState(false);

  const open = (kind: DialogKind) => {
    setRound((value) => value + 1);
    setDialog(kind);
  };
  const dialogProps = (kind: DialogKind) => ({
    incident,
    isOpen: dialog === kind,
    onOpenChange: (next: boolean) => setDialog(next ? kind : null),
    onDone: () => void reload(),
  });

  const toggleVisibility = async () => {
    const publish = !incident.public;
    setToggling(true);
    const result = await act(() => api.admin.incidents.update(incident.id, { public: publish }), {
      confirm: {
        title: t(publish ? 'intel.incident.confirmPublishTitle' : 'intel.incident.confirmUnpublishTitle'),
        description: t(publish ? 'intel.incident.confirmPublishText' : 'intel.incident.confirmUnpublishText'),
        confirmLabel: t(publish ? 'intel.incident.actions.publish' : 'intel.incident.actions.unpublish'),
        tone: publish ? 'default' : 'danger',
      },
      success: t(publish ? 'intel.incident.published' : 'intel.incident.unpublished'),
      failure: t('intel.incident.visibilityFailed'),
    });
    setToggling(false);
    if (result.ok) void reload();
  };

  return (
    <>
      <PageHeader
        title={renderText(t, incident.title_text, incident.title)}
        description={
          <span className={styles.inline}>
            <span className={styles.mono}>{incident.public_id}</span>
            <span>{word('state.category', incident.category)}</span>
          </span>
        }
        demo={demo}
        actions={
          canWrite ? (
            <>
              <Button variant="primary" iconStart={<RefreshCw />} onPress={() => open('status')}>
                {t('intel.incident.actions.status')}
              </Button>
              <Button iconStart={<Pencil />} onPress={() => open('edit')}>
                {t('intel.incident.actions.edit')}
              </Button>
              <Button iconStart={<MessageSquarePlus />} onPress={() => open('note')}>
                {t('intel.incident.actions.note')}
              </Button>
              <Button
                variant="ghost"
                iconStart={incident.public ? <Lock /> : <Globe />}
                loading={toggling}
                onPress={() => void toggleVisibility()}
              >
                {t(incident.public ? 'intel.incident.actions.unpublish' : 'intel.incident.actions.publish')}
              </Button>
            </>
          ) : undefined
        }
      />

      <Facts incident={incident} />

      <div className={styles.columns}>
        <Analysis incident={incident} />
        <Timeline events={incident.timeline} />
      </div>

      <Evidence incident={incident} />
      <Charts incident={incident} />
      <Anomalies incident={incident} />

      <div className={styles.columns}>
        <Entities incident={incident} />
        <External incident={incident} />
      </div>

      <Signals incident={incident} />

      {canWrite ? (
        <>
          <StatusDialog key={`status-${round}`} {...dialogProps('status')} />
          <EditDialog key={`edit-${round}`} {...dialogProps('edit')} />
          <NoteDialog key={`note-${round}`} {...dialogProps('note')} />
        </>
      ) : null}
    </>
  );
}

function Facts({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const word = useWord();
  const fmt = useFormatters();
  const time = (at: string | null) => <TimeAgo at={at} />;
  const none = <span className={styles.quiet}>{t('common.none')}</span>;
  return (
    <Panel title={t('intel.incident.facts')} level={2}>
      <div className="np-stack">
        <div className={styles.facts}>
          <Fact label={t('intel.incident.field.status')}>
            <IncidentStatusText status={incident.status} />
          </Fact>
          <Fact label={t('intel.incident.field.severity')}>
            <SeverityLabel severity={incident.severity} />
          </Fact>
          <Fact label={t('intel.incident.field.impact')}>{word('state.impact', incident.impact)}</Fact>
          <Fact label={t('intel.incident.field.confidence')}>
            <Value value={incident.confidence} unit="ratio" />
          </Fact>
          <Fact label={t('intel.incident.field.visibility')}>
            <VisibilityTag visibility={incident.visibility} />
          </Fact>
          <Fact label={t('intel.incident.field.origin')}>{word('intel.origin', incident.origin)}</Fact>
          <Fact label={t('intel.incident.field.nodes')}>
            {t('intel.incident.field.nodesValue', {
              affected: fmt.integer(incident.nodes_affected),
              observing: fmt.integer(incident.nodes_observing),
            })}
          </Fact>
          <Fact label={t('intel.incident.field.started')}>{time(incident.started_at)}</Fact>
          <Fact label={t('intel.incident.field.detected')}>{time(incident.detected_at)}</Fact>
          <Fact label={t('intel.incident.field.confirmed')}>{time(incident.confirmed_at)}</Fact>
          <Fact label={t('intel.incident.field.recovering')}>{time(incident.recovering_since)}</Fact>
          <Fact label={t('intel.incident.field.resolved')}>{time(incident.resolved_at)}</Fact>
          <Fact label={t('intel.incident.field.updated')}>{time(incident.updated_at)}</Fact>
          {incident.correlation_key ? (
            <Fact label={t('intel.incident.field.correlationKey')}>
              <span className={styles.mono}>{incident.correlation_key}</span>
            </Fact>
          ) : null}
        </div>
        {incident.summary ? (
          <p className={styles.summary}>{renderText(t, incident.summary_text, incident.summary)}</p>
        ) : null}
        <div className={styles.facts}>
          <Fact label={t('intel.incident.field.countries')}>
            {incident.affected_countries.length === 0 ? (
              none
            ) : (
              <span className={styles.chips}>
                {incident.affected_countries.map((code) => (
                  <CountryLabel key={code} code={code} />
                ))}
              </span>
            )}
          </Fact>
          <Fact label={t('intel.incident.field.asns')}>
            {incident.affected_asns.length === 0 ? (
              none
            ) : (
              <span className={styles.chips}>
                {incident.affected_asns.map((asn) => (
                  <AsnLabel key={asn} asn={asn} />
                ))}
              </span>
            )}
          </Fact>
          <Fact label={t('intel.incident.field.providers')}>
            {incident.affected_providers.length === 0 ? none : incident.affected_providers.join(', ')}
          </Fact>
          <Fact label={t('intel.incident.field.targets')}>
            {incident.affected_targets.length === 0 ? (
              none
            ) : (
              <span className={styles.chips}>
                {incident.affected_targets.map((target) => (
                  <span key={target} className={styles.mono} title={target}>
                    {target.slice(0, 8)}
                  </span>
                ))}
              </span>
            )}
          </Fact>
        </div>
      </div>
    </Panel>
  );
}

function Block({ title, note, children }: { title: ReactNode; note?: string; children: ReactNode }) {
  return (
    <div className={styles.block}>
      <h3 className={styles.blockHead}>{title}</h3>
      {note ? <p className={styles.blockNote}>{note}</p> : null}
      {children}
    </div>
  );
}

/** Observations, hypotheses, confirmed cause and the rules: four separate blocks, each labelled. */
function Analysis({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const { analysis } = incident;
  const empty = <p className={styles.blockNote}>{t('intel.incident.noEntries')}</p>;
  return (
    <Section title={t('intel.incident.analysis')} description={t('intel.incident.analysisText')}>
      <div className={styles.analysis}>
        <Block
          title={
            <>
              <ClassificationTag classification="observation" />
              {t('intel.incident.observations')}
            </>
          }
          note={t('intel.incident.observationsText')}
        >
          {analysis.observations.length === 0 ? (
            empty
          ) : (
            <ul className={styles.list}>
              {analysis.observations.map((entry, index) => (
                <li key={index} className={styles.item}>
                  {renderText(t, analysis.observations_text?.[index], entry)}
                </li>
              ))}
            </ul>
          )}
        </Block>
        <Block
          title={
            <>
              <ClassificationTag classification="hypothesis" />
              {t('intel.incident.hypotheses')}
            </>
          }
          note={t('intel.incident.hypothesesText')}
        >
          {analysis.hypotheses.length === 0 ? (
            empty
          ) : (
            <ul className={styles.list}>
              {analysis.hypotheses.map((entry, index) => (
                <li key={index} className={styles.hypothesis}>
                  <span className="np-visually-hidden">{t('intel.incident.hypothesis')}: </span>
                  {renderText(t, analysis.hypotheses_text?.[index], entry)}
                </li>
              ))}
            </ul>
          )}
        </Block>
        <Block
          title={
            <>
              <ClassificationTag classification="confirmed" />
              {t('intel.incident.confirmedCause')}
            </>
          }
        >
          {analysis.confirmed_cause ? (
            <p className={styles.cause}>{analysis.confirmed_cause}</p>
          ) : (
            <p className={styles.blockNote}>{t('intel.incident.noCause')}</p>
          )}
        </Block>
        <Block title={t('intel.incident.explanation')}>
          {analysis.explanation.length === 0 ? (
            empty
          ) : (
            <ul className={styles.list}>
              {analysis.explanation.map((entry, index) => (
                <li key={index} className={styles.item}>
                  {entry}
                </li>
              ))}
            </ul>
          )}
        </Block>
      </div>
    </Section>
  );
}

function Timeline({ events }: { events: AdminIncidentEvent[] }) {
  const t = useT();
  const word = useWord();
  const fmt = useFormatters();
  return (
    <Section title={t('intel.incident.timeline')} count={events.length}>
      {events.length === 0 ? (
        <EmptyState compact title={t('intel.incident.timelineEmpty')} />
      ) : (
        <ol className={styles.timeline}>
          {events.map((event) => {
            const change =
              event.from_value || event.to_value
                ? [event.from_value, event.to_value]
                    .filter(Boolean)
                    .map((value) => word(event.kind === 'severity_change' ? 'state.severity' : 'state.incident', value))
                    .join(' → ')
                : '';
            return (
              <li key={event.id} className={styles.event}>
                <span className={styles.eventWhen}>
                  {fmt.dateTime(event.at)}
                </span>
                <div className={styles.eventBody}>
                  <span className={styles.eventHead}>
                    <span className={styles.eventKind}>{word('intel.incident.eventKind', event.kind)}</span>
                    {change ? <span>{change}</span> : null}
                    <Tag size="sm" tone={event.public ? 'info' : 'neutral'}>
                      <span className={styles.tagInner}>
                        {event.public ? <Globe aria-hidden size={12} /> : <Lock aria-hidden size={12} />}
                        {t(event.public ? 'intel.incident.eventPublic' : 'intel.incident.eventInternal')}
                      </span>
                    </Tag>
                    <span className={styles.quiet}>{event.actor_email ?? t('intel.incident.automatic')}</span>
                  </span>
                  {event.message ? <p className={styles.eventMessage}>{event.message}</p> : null}
                </div>
              </li>
            );
          })}
        </ol>
      )}
    </Section>
  );
}

function Evidence({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const fmt = useFormatters();
  const { evidence } = incident;
  return (
    <Section title={t('intel.incident.evidence')} count={evidence.length}>
      {evidence.length === 0 ? (
        <EmptyState compact title={t('intel.incident.evidenceEmpty')} />
      ) : (
        <Panel>
          {evidence.map((entry) => (
            <div key={entry.id} className={styles.evidence}>
              <span className={styles.evidenceHead}>
                <ClassificationTag classification={entry.classification} />
                <span className={styles.mono}>{entry.kind}</span>
                <span>{t('intel.incident.weight', { weight: fmt.decimal(entry.weight, 2) })}</span>
                <TimeAgo at={entry.at} />
              </span>
              <span>{entry.summary}</span>
            </div>
          ))}
        </Panel>
      )}
    </Section>
  );
}

function Charts({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const charts = incident.charts_available ? incident.charts : [];
  return (
    <Section title={t('intel.incident.charts')}>
      {charts.length === 0 ? (
        <EmptyState compact title={t('intel.incident.chartsUnavailable')} />
      ) : (
        <div className={styles.charts}>
          {charts.map((given) => {
            const label = t.dynamic(`intel.incident.series.${given.key}`, undefined, given.label);
            const series = { ...given, label };
            return (
              <Panel key={series.key} title={label}>
                <TimeSeriesChart series={[series]} aria-label={label} height={200} legend={false} />
              </Panel>
            );
          })}
        </div>
      )}
    </Section>
  );
}

function Anomalies({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const columns = useAnomalyColumns({ withIncident: false });
  return (
    <Section title={t('intel.incident.anomalies')} count={incident.anomalies.length}>
      {incident.anomalies.length === 0 ? (
        <EmptyState compact title={t('intel.incident.anomaliesEmpty')} />
      ) : (
        <DataTable
          aria-label={t('intel.incident.anomalies')}
          columns={columns}
          rows={incident.anomalies}
          getRowId={(row) => row.id}
          hideToolbar
        />
      )}
    </Section>
  );
}

function Entities({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const word = useWord();
  return (
    <Section title={t('intel.incident.entities')} count={incident.entities.length}>
      {incident.entities.length === 0 ? (
        <EmptyState compact title={t('intel.incident.entitiesEmpty')} />
      ) : (
        <ul className={styles.list}>
          {incident.entities.map((entity) => (
            <li key={`${entity.type}:${entity.id}:${entity.role}`} className={styles.item}>
              <Tag size="sm">{word('intel.scope', entity.type)}</Tag>
              <span>{entity.label}</span>
              <span className={styles.quiet}>{word('intel.incident.role', entity.role)}</span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

function External({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const word = useWord();
  return (
    <Section title={t('intel.incident.external')} count={incident.external_status.length}>
      {incident.external_status.length === 0 ? (
        <EmptyState compact title={t('intel.incident.externalEmpty')} />
      ) : (
        <ul className={styles.list}>
          {incident.external_status.map((entry) => (
            <li key={`${entry.provider}:${entry.url}`} className={styles.item}>
              <span className={styles.inline}>
                <strong>{entry.provider}</strong>
                <span>{entry.title}</span>
                <Tag size="sm">{word('intel.sources.status', entry.status)}</Tag>
                <TimeAgo at={entry.updated_at} />
                {entry.url ? (
                  <Link href={entry.url} target="_blank" rel="noreferrer" aria-label={t('intel.sources.open', { provider: entry.provider })}>
                    <ExternalLink aria-hidden size={14} />
                  </Link>
                ) : null}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

/** Signals of other observatories linked as evidence, with the attribution and license of their source. */
function Signals({ incident }: { incident: AdminIncidentDetail }) {
  const t = useT();
  const fmt = useFormatters();
  const signals = incident.external_signals ?? [];
  return (
    <Section title={t('intel.incident.signals')} count={signals.length}>
      {signals.length === 0 ? (
        <EmptyState compact title={t('intel.incident.signalsEmpty')} />
      ) : (
        <ul className={styles.list}>
          {signals.map((signal) => {
            const scope =
              signal.asn !== null
                ? `AS${signal.asn}${signal.scope_name ? ` ${signal.scope_name}` : ''}`
                : signal.scope_name || signal.country || signal.scope_type;
            return (
              <li key={`${signal.source_id}:${signal.started_at}:${scope}`} className={styles.item}>
                <span className={styles.inline}>
                  <strong>{signal.source}</strong>
                  <span>
                    {t(
                      signal.signal_type === 'traffic_anomaly'
                        ? 'intel.incident.signalType.traffic_anomaly'
                        : 'intel.incident.signalType.outage',
                    )}
                    , {scope}
                  </span>
                  {signal.status ? <Tag size="sm">{signal.status}</Tag> : null}
                  {signal.public ? null : <Tag size="sm">{t('intel.incident.signalInternal')}</Tag>}
                  <span className={styles.quiet}>
                    {signal.ended_at
                      ? t('intel.incident.signalRange', { from: fmt.dateTime(signal.started_at), to: fmt.dateTime(signal.ended_at) })
                      : t('intel.incident.signalSince', { time: fmt.dateTime(signal.started_at) })}
                  </span>
                  {signal.url ? (
                    <Link href={signal.url} target="_blank" rel="noreferrer" aria-label={t('intel.incident.signalOpen', { source: signal.source })}>
                      <ExternalLink aria-hidden size={14} />
                    </Link>
                  ) : null}
                </span>
                <span className={styles.quiet}>
                  {signal.attribution}
                  {signal.license ? ` ${t('intel.incident.signalLicense', { license: signal.license })}` : null}
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </Section>
  );
}
