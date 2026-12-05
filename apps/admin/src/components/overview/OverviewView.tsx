'use client';

import { useMemo } from 'react';
import { Info, OctagonExclamationPoint, TriangleExclamationPoint } from 'lucide-react';

import type { AdminAlert, AdminOverview, Envelope, NodeStatus, ObservedState, Problem, Severity } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  DefinitionList,
  EmptyState,
  ErrorState,
  Freshness,
  Link,
  NodeStatusText,
  PageHeader,
  Panel,
  Section,
  SeverityTag,
  Skeleton,
  StatusMark,
  TimeAgo,
  Value,
} from '@netpulse/ui';
import { BarList, type BarListItem } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import { formatSeconds } from './format';
import { OverviewGlobe } from './OverviewGlobe';
import styles from './Overview.module.css';

export interface OverviewViewProps {
  /** What the server already fetched. undefined when that request failed. */
  initial: Envelope<AdminOverview> | undefined;
  /** Why the server request failed. Shown until the client has an answer of its own. */
  problem: Problem | undefined;
}

type Alert = AdminAlert;

const REFRESH_MS = 30_000;

const NODE_STATUSES: readonly NodeStatus[] = [
  'online',
  'degraded',
  'offline',
  'pending',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];

const SEVERITIES_DESC: readonly Severity[] = ['critical', 'major', 'moderate', 'minor', 'informational'];

/** Feed health is a free string of the API. Known words get the shape of the nearest state. */
const FEED_STATE: Record<string, ObservedState> = {
  ok: 'operational',
  degraded: 'degraded',
  stale: 'degraded',
  failing: 'outage',
  disabled: 'unknown',
  unknown: 'unknown',
};

/**
 * The first page of the operations center. Alerts first, split into "is it us" and "is it the
 * Internet", then the fleet, incidents and coverage around the map slot, then the machinery
 * (measurements, scheduler, pipeline, storage), then feeds and agent versions.
 */
export function OverviewView({ initial, problem }: OverviewViewProps) {
  const t = useT();
  const query = useQuery('admin/overview', (api, signal) => api.admin.overview({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });
  const { data, meta, reload } = query;
  const failure = query.error?.problem ?? (data ? undefined : problem);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.overview.title')}
        description={t('routes.overview.description')}
        demo={meta?.demo}
        meta={meta?.freshness ? <Freshness freshness={meta.freshness} /> : undefined}
      />
      {data ? (
        <OverviewBody data={data} demo={meta?.demo} />
      ) : failure ? (
        <ErrorState problem={failure} onRetry={() => void reload()} />
      ) : (
        <OverviewSkeleton />
      )}
    </div>
  );
}

function OverviewBody({ data, demo }: { data: AdminOverview; demo: boolean | undefined }) {
  const platformAlerts = useMemo(() => data.alerts.filter((alert) => alert.scope === 'platform'), [data.alerts]);
  const internetAlerts = useMemo(() => data.alerts.filter((alert) => alert.scope === 'internet'), [data.alerts]);

  return (
    <>
      <div className={styles.alerts}>
        <AlertColumn scope="platform" alerts={platformAlerts} />
        <AlertColumn scope="internet" alerts={internetAlerts} />
      </div>

      <div className={styles.field}>
        <div className={styles.fleet}>
          <NodesSection nodes={data.nodes} />
        </div>
        <div className={styles.mapColumn}>
          <MapSlot />
        </div>
        <div className={styles.side}>
          <IncidentsSection incidents={data.incidents} />
          <CoverageSection coverage={data.coverage} />
        </div>
      </div>

      <Machinery data={data} />

      <div className={styles.panels}>
        <FeedsPanel feeds={data.feeds} demo={demo} />
        <VersionsPanel versions={data.agent_versions} demo={demo} />
      </div>
    </>
  );
}

function LevelIcon({ level }: { level: Alert['level'] }) {
  switch (level) {
    case 'critical':
      return <OctagonExclamationPoint aria-hidden="true" className={styles.levelIcon} />;
    case 'warning':
      return <TriangleExclamationPoint aria-hidden="true" className={styles.levelIcon} />;
    case 'info':
      return <Info aria-hidden="true" className={styles.levelIcon} />;
  }
}

/** The sentence in the language of the page. Codes this build does not know keep the English text of the API. */
function useAlertText(): (alert: Alert) => { title: string; detail: string } {
  const t = useT();
  return (alert) => {
    const base = `overview.alerts.text.${alert.code}`;
    const params: Record<string, string | number> = { ...alert.params };
    if (alert.code === 'incident') {
      params.status = t.dynamic(`state.incident.${String(params.status)}`, undefined, String(params.status));
      params.severity = t.dynamic(`state.severity.${String(params.severity)}`, undefined, String(params.severity));
    }
    if (alert.code === 'update_failed') {
      // The detail of the API is the message of the host updater. The reason code says it in this language.
      const reason = `update.reason.${String(params.reason)}`;
      return {
        title: t.dynamic(`${base}.title`, params, alert.title),
        detail: t.has(reason) ? t.dynamic(reason) : alert.detail,
      };
    }
    return {
      title: t.dynamic(`${base}.title`, params, alert.title),
      detail: t.has(`${base}.detail`) ? t.dynamic(`${base}.detail`, params) : alert.detail,
    };
  };
}

function AlertColumn({ scope, alerts }: { scope: Alert['scope']; alerts: Alert[] }) {
  const t = useT();
  const text = useAlertText();
  const fmt = useFormatters();
  return (
    <Section
      title={t(`overview.alerts.${scope}`)}
      count={fmt.integer(alerts.length)}
      description={t(scope === 'platform' ? 'overview.alerts.platformHint' : 'overview.alerts.internetHint')}
      className={styles.alertColumn}
    >
      {alerts.length === 0 ? (
        <p className={styles.none}>
          {t(scope === 'platform' ? 'overview.alerts.nonePlatform' : 'overview.alerts.noneInternet')}
        </p>
      ) : (
        <ul className={styles.alertList}>
          {alerts.map((alert, index) => {
            const { title, detail } = text(alert);
            return (
              <li key={`${alert.code}-${index}`} className={styles.alert} data-level={alert.level}>
                <span className={styles.level}>
                  <LevelIcon level={alert.level} />
                  {t(`overview.alerts.level.${alert.level}`)}
                </span>
                <div className={styles.alertText}>
                  {alert.href ? (
                    <Link href={alert.href} variant="quiet" className={styles.alertTitle}>
                      {title}
                    </Link>
                  ) : (
                    <p className={styles.alertTitle}>{title}</p>
                  )}
                  {detail ? <p className={styles.alertDetail}>{detail}</p> : null}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </Section>
  );
}

function NodesSection({ nodes }: { nodes: AdminOverview['nodes'] }) {
  const t = useT();
  return (
    <Section
      title={t('overview.nodes.title')}
      aside={
        <Link href="/nodes" variant="quiet">
          {t('overview.nodes.all')}
        </Link>
      }
    >
      <DefinitionList
        variant="rows"
        dense
        items={[
          { id: 'total', term: t('overview.nodes.total'), value: <Value value={nodes.total} /> },
          { id: 'platform', term: t('overview.nodes.platform'), value: <Value value={nodes.platform} /> },
          { id: 'community', term: t('overview.nodes.community'), value: <Value value={nodes.community} /> },
          { id: 'anchors', term: t('overview.nodes.anchors'), value: <Value value={nodes.anchors} /> },
        ]}
      />
      <h3 className={styles.subhead}>{t('overview.nodes.byStatus')}</h3>
      <ul className={styles.statusList}>
        {NODE_STATUSES.map((status) => (
          <li key={status} className={styles.statusRow}>
            <Link href={`/nodes?status=${status}`} variant="quiet">
              <NodeStatusText status={status} size="sm" />
            </Link>
            <Value value={nodes[status]} />
          </li>
        ))}
      </ul>
    </Section>
  );
}

function MapSlot() {
  const t = useT();
  const globe = useQuery('public/globe', (api, signal) => api.public.globe(undefined, { signal }), {
    refreshInterval: 60_000,
  });
  return (
    <Section title={t('overview.map.title')} className={styles.mapSection}>
      {globe.error && !globe.data ? (
        <div className={styles.mapSlot}>
          <p className={styles.mapText}>{t('overview.map.unavailable')}</p>
        </div>
      ) : (
        <div className={styles.map}>
          <OverviewGlobe data={globe.data} dataTime={globe.meta?.freshness?.newest_data_at} demo={globe.meta?.demo} />
        </div>
      )}
    </Section>
  );
}

function IncidentsSection({ incidents }: { incidents: AdminOverview['incidents'] }) {
  const t = useT();
  const present = SEVERITIES_DESC.filter((severity) => (incidents.by_severity[severity] ?? 0) > 0);
  return (
    <Section
      title={t('overview.incidents.title')}
      aside={
        <Link href="/incidents" variant="quiet">
          {t('overview.incidents.all')}
        </Link>
      }
    >
      <DefinitionList
        variant="rows"
        dense
        items={[{ id: 'open', term: t('overview.incidents.open'), value: <Value value={incidents.open} /> }]}
      />
      {present.length > 0 ? (
        <ul className={styles.statusList} aria-label={t('overview.incidents.bySeverity')}>
          {present.map((severity) => (
            <li key={severity} className={styles.statusRow}>
              <SeverityTag severity={severity} />
              <Value value={incidents.by_severity[severity]} />
            </li>
          ))}
        </ul>
      ) : null}
    </Section>
  );
}

function CoverageSection({ coverage }: { coverage: AdminOverview['coverage'] }) {
  const t = useT();
  const fmt = useFormatters();
  return (
    <Section title={t('overview.coverage.title')}>
      <DefinitionList
        variant="rows"
        dense
        items={[
          {
            id: 'score',
            term: t('overview.coverage.score'),
            value: <Value value={coverage.score} format={(value) => ({ value: fmt.integer(value), unit: '/ 100' })} />,
          },
          { id: 'countries', term: t('overview.coverage.countries'), value: <Value value={coverage.countries} /> },
          { id: 'networks', term: t('overview.coverage.networks'), value: <Value value={coverage.asns} /> },
        ]}
      />
    </Section>
  );
}

function Machinery({ data }: { data: AdminOverview }) {
  const t = useT();
  const fmt = useFormatters();
  const { measurements, scheduler, pipeline, storage, traffic } = data;
  return (
    <div className={styles.machinery}>
      <Section title={t('overview.measurements.title')}>
        <DefinitionList
          variant="rows"
          dense
          items={[
            { id: 'rate', term: t('overview.measurements.rate'), value: <Value value={measurements.per_sec} unit="per_sec" /> },
            { id: 'today', term: t('overview.measurements.today'), value: <Value value={measurements.today} /> },
            {
              id: 'failed',
              term: t('overview.measurements.failed'),
              value: <Value value={measurements.failed_share_1h} unit="ratio" />,
            },
          ]}
        />
      </Section>

      <Section title={t('overview.scheduler.title')}>
        <DefinitionList
          variant="rows"
          dense
          items={[
            { id: 'last', term: t('overview.scheduler.lastRun'), value: <TimeAgo at={scheduler.last_run_at} /> },
            {
              id: 'status',
              term: t('overview.scheduler.lastStatus'),
              value: t.dynamic(`overview.scheduler.status.${scheduler.last_run_status}`, undefined, scheduler.last_run_status),
            },
            {
              id: 'assignments',
              term: t('overview.scheduler.assignments'),
              value: <Value value={scheduler.assignments_active} />,
            },
            { id: 'jobs', term: t('overview.scheduler.jobs'), value: <Value value={scheduler.jobs_queued} /> },
            { id: 'backlog', term: t('overview.scheduler.backlog'), value: <Value value={scheduler.backlog} /> },
          ]}
        />
      </Section>

      <Section title={t('overview.pipeline.title')}>
        <DefinitionList
          variant="rows"
          dense
          items={[
            { id: 'queue', term: t('overview.pipeline.queue'), value: <Value value={pipeline.queue_depth} /> },
            {
              id: 'lag',
              term: t('overview.pipeline.lag'),
              value: <Value value={pipeline.ingest_lag_sec} format={formatSeconds(fmt)} />,
            },
            { id: 'rejected', term: t('overview.pipeline.rejected'), value: <Value value={pipeline.rejected_1h} /> },
            { id: 'duplicates', term: t('overview.pipeline.duplicates'), value: <Value value={pipeline.duplicates_1h} /> },
          ]}
        />
      </Section>

      <Section title={t('overview.storage.title')}>
        <DefinitionList
          variant="rows"
          dense
          items={[
            { id: 'postgres', term: t('overview.storage.postgres'), value: <Value value={storage.postgres_bytes} unit="bytes" /> },
            {
              id: 'clickhouse',
              term: t('overview.storage.clickhouse'),
              value: <Value value={storage.clickhouse_bytes} unit="bytes" />,
            },
            { id: 'rows', term: t('overview.storage.rows'), value: <Value value={storage.clickhouse_rows} /> },
            {
              id: 'compression',
              term: t('overview.storage.compression'),
              value: <Value value={storage.compression_ratio} format={(value) => `${fmt.decimal(value, 1)}:1`} />,
            },
            {
              id: 'traffic',
              term: t('overview.storage.traffic'),
              value: <Value value={traffic.estimated_bytes_day} unit="bytes" />,
            },
          ]}
        />
      </Section>
    </div>
  );
}

function FeedsPanel({ feeds, demo }: { feeds: AdminOverview['feeds']; demo: boolean | undefined }) {
  const t = useT();
  return (
    <Panel title={t('overview.feeds.title')} demo={demo} padded={false}>
      {feeds.length === 0 ? (
        <EmptyState compact title={t('overview.feeds.empty')} />
      ) : (
        <table className={styles.table}>
          <thead>
            <tr>
              <th scope="col">{t('overview.feeds.name')}</th>
              <th scope="col">{t('overview.feeds.health')}</th>
              <th scope="col" className={styles.end}>
                {t('overview.feeds.lastSuccess')}
              </th>
            </tr>
          </thead>
          <tbody>
            {feeds.map((feed) => (
              <tr key={feed.id}>
                <th scope="row" className={styles.name}>
                  {feed.name}
                </th>
                <td data-label={t('overview.feeds.health')}>
                  <span className={styles.feedState}>
                    <StatusMark state={FEED_STATE[feed.health] ?? 'unknown'} size="sm" />
                    {t.dynamic(`overview.feeds.state.${feed.health}`, undefined, feed.health)}
                  </span>
                </td>
                <td className={styles.end} data-label={t('overview.feeds.lastSuccess')}>
                  <TimeAgo at={feed.last_success_at} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

function VersionsPanel({ versions, demo }: { versions: AdminOverview['agent_versions']; demo: boolean | undefined }) {
  const t = useT();
  const items = useMemo<BarListItem[]>(
    () =>
      [...versions]
        .sort((a, b) => b.nodes - a.nodes)
        .map((entry) => ({
          id: entry.version,
          label: <span className="np-mono">{entry.version}</span>,
          value: entry.nodes,
        })),
    [versions],
  );
  return (
    <Panel title={t('overview.versions.title')} demo={demo}>
      {items.length === 0 ? (
        <EmptyState compact title={t('overview.versions.empty')} />
      ) : (
        <BarList aria-label={t('overview.versions.label')} items={items} unit="count" limit={8} />
      )}
    </Panel>
  );
}

function OverviewSkeleton() {
  return (
    <div className={styles.skeleton} aria-busy="true">
      <Skeleton variant="block" height={120} />
      <Skeleton variant="block" height={280} />
      <Skeleton variant="block" height={160} />
    </div>
  );
}
