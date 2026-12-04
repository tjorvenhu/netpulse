'use client';

import { useMemo, type ReactNode } from 'react';

import type { Assignment, AssignmentListParams } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, Link, TimeAgo, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { isMeasurementType, PAGE_SIZE } from './constants';
import styles from './planning.module.css';

export interface AssignmentTableProps {
  params: AssignmentListParams;
  /** Leaves out the plan column, e.g. on the page of a plan. */
  hidePlan?: boolean;
  toolbar?: ReactNode;
  emptyText: string;
  storageKey: string;
}

/** GET /assignments as a table: node, target, plan, why the scheduler chose the pair, last result. */
export function AssignmentTable({
  params,
  hidePlan = false,
  toolbar,
  emptyText,
  storageKey,
}: AssignmentTableProps) {
  const t = useT();
  const fmt = useFormatters();
  const { table } = useListTable(
    'admin/assignments',
    (client, request, signal) =>
      client.admin.assignments(
        { ...params, ...request, sort: request.sort as AssignmentListParams['sort'] },
        { signal },
      ),
    { params, pageSize: PAGE_SIZE },
  );

  const columns = useMemo<DataTableColumn<Assignment>[]>(() => {
    const all: DataTableColumn<Assignment>[] = [
      {
        id: 'node',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.node'),
        accessor: (row) => row.node.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.node.id)}`} variant="quiet" mono>
            {row.node.name}
          </Link>
        ),
        hideable: false,
        width: 190,
      },
      {
        id: 'target',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.target'),
        accessor: (row) => row.target.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.target.id)}`} variant="quiet">
            {row.target.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'plan',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.plan'),
        accessor: (row) => row.plan.name,
        cell: (row) => (
          <Link href={`/plans/${encodeURIComponent(row.plan.id)}`} variant="quiet">
            {row.plan.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'type',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.type'),
        accessor: (row) => row.measurement_type,
        cell: (row) =>
          isMeasurementType(row.measurement_type)
            ? t(`opsPlanning.type.${row.measurement_type}`)
            : row.measurement_type,
        width: 100,
      },
      {
        id: 'bucket',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.bucket'),
        accessor: (row) => row.bucket,
        cell: (row) => t.dynamic(`state.bucket.${row.bucket}`, undefined, row.bucket),
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'interval',
        sortable: true,
        sortKey: 'interval_sec',
        header: t('opsPlanning.scheduler.assignments.interval'),
        accessor: (row) => row.interval_sec,
        cell: (row) => fmt.duration(row.interval_sec),
        align: 'end',
        width: 90,
      },
      {
        id: 'score',
        sortable: true,
        header: t('opsPlanning.scheduler.assignments.score'),
        accessor: (row) => row.score,
        cell: (row) => <Value value={row.score} unit="decimal" />,
        align: 'end',
        width: 80,
      },
      {
        id: 'distance',
        sortable: true,
        sortKey: 'distance_km',
        header: t('opsPlanning.scheduler.assignments.distance'),
        accessor: (row) => row.distance_km,
        cell: (row) =>
          row.distance_km === null ? <Value value={null} /> : `${fmt.integer(row.distance_km)} km`,
        align: 'end',
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'last',
        header: t('opsPlanning.scheduler.assignments.lastResult'),
        accessor: (row) => row.last_result?.at ?? null,
        cell: (row) =>
          row.last_result === null ? (
            <span className={styles.quiet}>{t('opsPlanning.scheduler.assignments.none')}</span>
          ) : (
            <span className={styles.state}>
              {row.last_result.success
                ? t('opsPlanning.scheduler.assignments.ok')
                : t('opsPlanning.scheduler.assignments.failed', {
                    error: row.last_result.error_class || '?',
                  })}
              {' · '}
              <TimeAgo at={row.last_result.at} />
            </span>
          ),
        width: 190,
      },
      {
        id: 'success',
        header: t('opsPlanning.scheduler.assignments.success'),
        accessor: (row) => row.success_rate_1h,
        cell: (row) => <Value value={row.success_rate_1h} unit="ratio" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'reasons',
        header: t('opsPlanning.scheduler.assignments.reasons'),
        accessor: (row) => row.reasons.map((reason) => reason.text).join(' '),
        cell: (row) => (
          <ul className={styles.reasons}>
            {row.reasons.map((reason) => (
              <li key={reason.code}>{reason.text}</li>
            ))}
          </ul>
        ),
        width: 320,
        defaultHidden: true,
      },
    ];
    return hidePlan ? all.filter((column) => column.id !== 'plan') : all;
  }, [t, fmt, hidePlan]);

  return (
    <DataTable
      {...table}
      aria-label={t('opsPlanning.scheduler.assignments.tableLabel')}
      columns={columns}
      getRowId={(row) => row.id}
      storageKey={storageKey}
      toolbar={toolbar}
      hideToolbar={false}
      emptyTitle={t('opsPlanning.scheduler.assignments.empty')}
      emptyDescription={emptyText}
    />
  );
}
