'use client';

import { useMemo } from 'react';

import type {
  MeasurementRow,
  NodeAssignment,
  NodeAssignmentListParams,
  NodeCommand,
  NodeEvent,
  NodeEventListParams,
} from '@netpulse/api-client';
import { useListTable, useQuery } from '@netpulse/api-client/react';
import {
  DataTable,
  ErrorState,
  Link,
  Section,
  StatusMark,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import local from './detail.module.css';

function Outcome({ success, ok, failed }: { success: boolean; ok: string; failed: string }) {
  // Shape and word: the mark of an operational or an outage state, with the word next to it.
  return (
    <span className={local.inline}>
      <StatusMark state={success ? 'operational' : 'outage'} size="sm" />
      {success ? ok : failed}
    </span>
  );
}

export function NodeAssignments({ id }: { id: string }) {
  const t = useT();
  const { table } = useListTable(
    `admin/nodes/${id}/assignments`,
    (client, request, signal) =>
      client.admin.nodes.assignments(
        id,
        { ...request, sort: request.sort as NodeAssignmentListParams['sort'] },
        { signal },
      ),
    { defaultSort: { id: 'target', desc: false } },
  );
  const columns = useMemo<DataTableColumn<NodeAssignment>[]>(
    () => [
      {
        id: 'target',
        sortable: true,
        header: t('opsNodes.detail.assignments.target'),
        accessor: (row) => row.target.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.target.id)}`} variant="quiet">
            {row.target.name}
          </Link>
        ),
        width: 220,
      },
      {
        id: 'plan',
        sortable: true,
        header: t('opsNodes.detail.assignments.plan'),
        accessor: (row) => row.plan.name,
        width: 200,
      },
      {
        id: 'type',
        sortable: true,
        header: t('opsNodes.detail.assignments.type'),
        accessor: (row) => row.measurement_type,
        mono: true,
        width: 100,
      },
      {
        id: 'ip',
        header: t('opsNodes.detail.assignments.ipVersion'),
        accessor: (row) => row.ip_version,
        cell: (row) =>
          row.ip_version === 0 ? t('opsNodes.detail.assignments.anyIp') : `IPv${row.ip_version}`,
        width: 80,
      },
      {
        id: 'interval',
        sortable: true,
        sortKey: 'interval_sec',
        header: t('opsNodes.detail.assignments.interval'),
        accessor: (row) => row.interval_sec,
        cell: (row) => <Value value={row.interval_sec} unit="duration" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'bucket',
        header: t('opsNodes.detail.assignments.bucket'),
        accessor: (row) => row.bucket,
        cell: (row) => t(`state.bucket.${row.bucket}`),
        width: 120,
      },
      {
        id: 'priority',
        sortable: true,
        header: t('opsNodes.detail.assignments.priority'),
        accessor: (row) => row.priority,
        cell: (row) => <Value value={row.priority} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'score',
        sortable: true,
        header: t('opsNodes.detail.assignments.score'),
        accessor: (row) => row.score,
        cell: (row) => <Value value={row.score} unit="decimal" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'last',
        header: t('opsNodes.detail.assignments.lastResult'),
        accessor: (row) => row.last_result?.at ?? null,
        cell: (row) =>
          row.last_result ? (
            <span className={styles.actions}>
              <Outcome
                success={row.last_result.success}
                ok={t('opsNodes.detail.assignments.ok')}
                failed={t('opsNodes.detail.assignments.failed')}
              />
              <TimeAgo at={row.last_result.at} />
            </span>
          ) : (
            <Value value={null} />
          ),
        width: 200,
      },
      {
        id: 'success',
        header: t('opsNodes.detail.assignments.successRate'),
        accessor: (row) => row.success_rate_1h,
        cell: (row) => <Value value={row.success_rate_1h} unit="ratio" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'reasons',
        header: t('opsNodes.detail.assignments.reasons'),
        accessor: (row) => row.reasons.map((reason) => reason.text).join(' '),
        cell: (row) => (
          <span className={styles.quiet}>{row.reasons.map((reason) => reason.text).join(' ')}</span>
        ),
        width: 320,
      },
    ],
    [t],
  );
  return (
    <DataTable
      {...table}
      aria-label={t('opsNodes.detail.assignments.label')}
      columns={columns}
      getRowId={(row) => row.id}
      emptyTitle={t('opsNodes.detail.assignments.empty')}
    />
  );
}

export function NodeMeasurements({ id }: { id: string }) {
  const t = useT();
  const { table } = useListTable(`admin/nodes/${id}/measurements`, (client, request, signal) =>
    client.admin.nodes.measurements(id, request, { signal }),
  );
  const columns = useMemo<DataTableColumn<MeasurementRow>[]>(
    () => [
      {
        id: 'started_at',
        header: t('opsNodes.detail.measurements.started'),
        accessor: (row) => row.started_at,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 150,
      },
      {
        id: 'target',
        header: t('opsNodes.detail.measurements.target'),
        accessor: (row) => row.target.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.target.id)}`} variant="quiet">
            {row.target.name}
          </Link>
        ),
        width: 220,
      },
      {
        id: 'type',
        header: t('opsNodes.detail.measurements.type'),
        accessor: (row) => row.type,
        mono: true,
        width: 100,
      },
      {
        id: 'ip',
        header: t('opsNodes.detail.measurements.ipVersion'),
        accessor: (row) => row.ip_version,
        cell: (row) => `IPv${row.ip_version}`,
        width: 80,
      },
      {
        id: 'success',
        header: t('opsNodes.detail.measurements.result'),
        accessor: (row) => (row.success ? 1 : 0),
        cell: (row) => (
          <Outcome
            success={row.success}
            ok={t('opsNodes.detail.measurements.ok')}
            failed={t('opsNodes.detail.measurements.failed')}
          />
        ),
        width: 110,
      },
      {
        id: 'error_class',
        header: t('opsNodes.detail.measurements.errorClass'),
        accessor: (row) => row.error_class,
        cell: (row) =>
          row.error_class ? (
            <Tag size="sm" mono>
              {row.error_class}
            </Tag>
          ) : (
            <span className={styles.quiet}>{t('common.none')}</span>
          ),
        width: 160,
      },
      {
        id: 'latency_ms',
        header: t('opsNodes.detail.measurements.latency'),
        accessor: (row) => row.latency_ms,
        cell: (row) => <Value value={row.latency_ms} unit="ms" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'loss_pct',
        header: t('opsNodes.detail.measurements.loss'),
        accessor: (row) => row.loss_pct,
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        width: 100,
      },
    ],
    [t],
  );
  return (
    <DataTable
      {...table}
      aria-label={t('opsNodes.detail.measurements.label')}
      columns={columns}
      getRowId={(row) => row.result_id}
      emptyTitle={t('opsNodes.detail.measurements.empty')}
    />
  );
}

const COMMAND_TYPES = [
  'pause',
  'resume',
  'emergency_stop',
  'refresh_plan',
  'report_capabilities',
  'revoked',
] as const;

function isKnownCommand(type: string): type is (typeof COMMAND_TYPES)[number] {
  return (COMMAND_TYPES as readonly string[]).includes(type);
}

export function NodeCommands({ id, version }: { id: string; version: number }) {
  const t = useT();
  const { data, error } = useQuery(`admin/nodes/${id}/commands?v=${version}`, (client, signal) =>
    client.admin.nodeCommands(id, { signal }),
  );
  const columns = useMemo<DataTableColumn<NodeCommand>[]>(
    () => [
      {
        id: 'type',
        header: t('opsNodes.detail.commands.type'),
        accessor: (row) => row.type,
        cell: (row) =>
          isKnownCommand(row.type) ? (
            t(`opsNodes.detail.commands.types.${row.type}`)
          ) : (
            <span className="np-mono">{row.type}</span>
          ),
        width: 200,
      },
      {
        id: 'reason',
        header: t('opsNodes.detail.commands.reason'),
        accessor: (row) => row.reason,
        cell: (row) =>
          row.reason ? row.reason : <span className={styles.quiet}>{t('common.none')}</span>,
        width: 360,
      },
      {
        id: 'id',
        header: t('opsNodes.detail.commands.id'),
        accessor: (row) => row.id,
        mono: true,
        width: 320,
      },
    ],
    [t],
  );
  if (error && !data) return <ErrorState problem={error.problem} />;
  return (
    <Section
      title={t('opsNodes.detail.commands.label')}
      description={t('opsNodes.detail.commands.text')}
    >
      <DataTable
        rows={data ?? []}
        loading={data === undefined}
        columns={columns}
        getRowId={(row) => row.id}
        aria-label={t('opsNodes.detail.commands.label')}
        emptyTitle={t('opsNodes.detail.commands.empty')}
        hideToolbar
      />
    </Section>
  );
}

const EVENT_STATE = { info: 'operational', warning: 'degraded', critical: 'outage' } as const;

export function NodeEvents({ id, version }: { id: string; version: number }) {
  const t = useT();
  // The version changes after an action, so the list is fetched again and shows the new event.
  const { table } = useListTable(
    `admin/nodes/${id}/events?v=${version}`,
    (client, request, signal) =>
      client.admin.nodes.events(
        id,
        { ...request, sort: request.sort as NodeEventListParams['sort'] },
        { signal },
      ),
    { defaultSort: { id: 'at', desc: true } },
  );
  const columns = useMemo<DataTableColumn<NodeEvent>[]>(
    () => [
      {
        id: 'at',
        sortable: true,
        header: t('opsNodes.detail.events.at'),
        accessor: (row) => row.at,
        cell: (row) => <TimeAgo at={row.at} />,
        width: 150,
      },
      {
        id: 'severity',
        sortable: true,
        header: t('opsNodes.detail.events.severity'),
        accessor: (row) => row.severity,
        cell: (row) => (
          <span className={local.inline}>
            <StatusMark state={EVENT_STATE[row.severity]} size="sm" />
            {t(`opsNodes.detail.events.levels.${row.severity}`)}
          </span>
        ),
        width: 120,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsNodes.detail.events.kind'),
        accessor: (row) => row.kind,
        mono: true,
        width: 170,
      },
      {
        id: 'message',
        header: t('opsNodes.detail.events.message'),
        accessor: (row) => row.message,
        width: 420,
      },
      {
        id: 'actor',
        header: t('opsNodes.detail.events.actor'),
        accessor: (row) => row.actor,
        cell: (row) =>
          row.actor ?? <span className={styles.quiet}>{t('opsNodes.detail.events.system')}</span>,
        width: 180,
      },
    ],
    [t],
  );
  return (
    <DataTable
      {...table}
      aria-label={t('opsNodes.detail.events.label')}
      columns={columns}
      getRowId={(row) => row.id}
      emptyTitle={t('opsNodes.detail.events.empty')}
    />
  );
}
