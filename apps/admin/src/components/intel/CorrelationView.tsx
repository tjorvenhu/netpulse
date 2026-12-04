'use client';

import { useMemo } from 'react';

import type { AnomalyGroup, Correlation, CorrelationSetting, Envelope, Problem } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import {
  DataTable,
  DefinitionList,
  Link,
  PageHeader,
  Panel,
  Section,
  Skeleton,
  Stat,
  TimeAgo,
  type DataTableColumn,
} from '@netpulse/ui';

import { ProblemView } from '@/components/work/ProblemView';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './intel.module.css';
import { INCIDENT_STATUSES, IncidentStatusText, useWord } from './shared';

export interface CorrelationViewProps {
  initial: Envelope<Correlation> | undefined;
  problem: Problem | undefined;
}

const REFRESH_MS = 30_000;

/** What the correlation engine wrote last, what is open, and the settings it reads. */
export function CorrelationView({ initial, problem }: CorrelationViewProps) {
  const t = useT();
  const query = useQuery('admin/correlation', (api, signal) => api.admin.correlation({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });
  const { data, meta, reload } = query;
  const failure = data ? undefined : (query.error?.problem ?? (query.isLoading ? undefined : problem));

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.correlation.title')}
        description={t('routes.correlation.description')}
        demo={meta?.demo}
      />
      {data ? (
        <CorrelationBody correlation={data} />
      ) : failure ? (
        <ProblemView problem={failure} onRetry={() => void reload()} />
      ) : (
        <div className="np-stack" aria-busy="true">
          <Skeleton variant="block" height={96} />
          <Skeleton variant="block" height={320} />
        </div>
      )}
    </div>
  );
}

function formatValue(value: unknown): string {
  if (typeof value === 'string') return value;
  return JSON.stringify(value, null, 2);
}

function CorrelationBody({ correlation }: { correlation: Correlation }) {
  const t = useT();
  const word = useWord();
  const { activity } = correlation;

  const groupColumns = useMemo<DataTableColumn<AnomalyGroup>[]>(
    () => [
      {
        id: 'kind',
        header: t('intel.anomalies.columns.kind'),
        accessor: (row) => word('intel.anomalyKind', row.kind),
        width: 220,
      },
      {
        id: 'scope',
        header: t('intel.anomalies.columns.scope'),
        accessor: (row) => word('intel.scope', row.scope_type),
        width: 140,
      },
      {
        id: 'count',
        header: t('intel.correlation.count'),
        accessor: (row) => row.count,
        align: 'end',
        width: 90,
      },
      {
        id: 'unattached',
        header: t('intel.correlation.unattached'),
        accessor: (row) => row.unattached,
        align: 'end',
        width: 130,
      },
      {
        id: 'oldest',
        header: t('intel.correlation.oldest'),
        cell: (row) => <TimeAgo at={row.oldest_detected_at} />,
        width: 140,
      },
    ],
    [t, word],
  );

  const settingColumns = useMemo<DataTableColumn<CorrelationSetting>[]>(
    () => [
      {
        id: 'key',
        header: t('intel.correlation.key'),
        accessor: (row) => row.key,
        mono: true,
        width: 240,
      },
      {
        id: 'value',
        header: t('intel.correlation.value'),
        cell: (row) => <pre className={styles.value}>{formatValue(row.value)}</pre>,
        minWidth: 240,
        width: 360,
      },
      {
        id: 'updated_at',
        header: t('intel.correlation.updated'),
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
      {
        id: 'updated_by',
        header: t('intel.correlation.updatedBy'),
        cell: (row) =>
          row.updated_by ? (
            <span className={styles.mono} title={row.updated_by}>
              {row.updated_by.slice(0, 8)}
            </span>
          ) : null,
        width: 120,
      },
    ],
    [t],
  );

  return (
    <>
      <div className={styles.stats}>
        <Stat label={t('intel.correlation.openAnomalies')} value={correlation.open_anomalies_total} unit="integer" />
        <Stat label={t('intel.correlation.unattached')} value={correlation.unattached_anomalies} unit="integer" />
        <Stat label={t('intel.correlation.openIncidents')} value={correlation.open_incidents} unit="integer" />
      </div>

      <div className={styles.columns}>
        <Panel title={t('intel.correlation.activity')} level={2}>
          <p className={workStyles.note}>{t('intel.correlation.activityText')}</p>
          <DefinitionList
            items={[
              { id: 'anomaly', term: t('intel.correlation.lastAnomaly'), value: <TimeAgo at={activity.last_anomaly_detected_at} /> },
              { id: 'closed', term: t('intel.correlation.lastAnomalyClosed'), value: <TimeAgo at={activity.last_anomaly_closed_at} /> },
              { id: 'incident', term: t('intel.correlation.lastIncident'), value: <TimeAgo at={activity.last_incident_detected_at} /> },
              { id: 'event', term: t('intel.correlation.lastEvent'), value: <TimeAgo at={activity.last_automatic_event_at} /> },
              { id: 'evidence', term: t('intel.correlation.lastEvidence'), value: <TimeAgo at={activity.last_evidence_at} /> },
            ]}
          />
        </Panel>
        <Panel title={t('intel.correlation.byStatus')}>
          <DefinitionList
            items={[
              ...INCIDENT_STATUSES,
              ...Object.keys(correlation.incidents_by_status).filter((status) => !(INCIDENT_STATUSES as string[]).includes(status)),
            ].map((status) => ({
              id: status,
              term: <IncidentStatusText status={status} />,
              value: (
                <Link href={`/incidents?status=${encodeURIComponent(status)}`} variant="quiet">
                  {String(correlation.incidents_by_status[status] ?? 0)}
                </Link>
              ),
            }))}
          />
        </Panel>
      </div>

      <Section title={t('intel.correlation.groups')} count={correlation.open_anomalies.length}>
        <DataTable
          aria-label={t('intel.correlation.groupsLabel')}
          columns={groupColumns}
          rows={correlation.open_anomalies}
          getRowId={(row) => `${row.kind}|${row.scope_type}`}
          hideToolbar
          emptyTitle={t('intel.correlation.groupsEmpty')}
        />
      </Section>

      <Section title={t('intel.correlation.settings')} count={correlation.settings.length}>
        <DataTable
          aria-label={t('intel.correlation.settingsLabel')}
          columns={settingColumns}
          rows={correlation.settings}
          getRowId={(row) => row.key}
          hideToolbar
          emptyTitle={t('intel.correlation.settingsEmpty')}
        />
      </Section>

      {correlation.notes.length > 0 ? (
        <Section title={t('work.notes')}>
          <ul className={workStyles.notes}>
            {correlation.notes.map((note) => (
              <li key={note}>{note}</li>
            ))}
          </ul>
        </Section>
      ) : null}
    </>
  );
}
