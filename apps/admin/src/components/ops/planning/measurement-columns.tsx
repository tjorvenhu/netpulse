'use client';

import { useMemo } from 'react';

import type { MeasurementRow } from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import { Link, TimeAgo, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { isMeasurementType } from './constants';
import { OutcomeLabel } from './StateLabel';

/** Columns of a list of single results, shared by the live list and the result search. */
export function useMeasurementColumns(absolute = false): DataTableColumn<MeasurementRow>[] {
  const t = useT();
  const fmt = useFormatters();
  return useMemo<DataTableColumn<MeasurementRow>[]>(
    () => [
      {
        id: 'started',
        header: t('opsPlanning.measurements.columns.started'),
        accessor: (row) => row.started_at,
        cell: (row) =>
          absolute ? fmt.stamp(row.started_at, { seconds: true }) : <TimeAgo at={row.started_at} />,
        mono: absolute,
        width: absolute ? 210 : 130,
      },
      {
        id: 'node',
        header: t('opsPlanning.measurements.columns.node'),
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
        header: t('opsPlanning.measurements.columns.target'),
        accessor: (row) => row.target.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.target.id)}`} variant="quiet">
            {row.target.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'type',
        header: t('opsPlanning.measurements.columns.type'),
        accessor: (row) => row.type,
        cell: (row) => (isMeasurementType(row.type) ? t(`opsPlanning.type.${row.type}`) : row.type),
        width: 100,
      },
      {
        id: 'ip',
        header: t('opsPlanning.measurements.columns.ipVersion'),
        accessor: (row) => row.ip_version,
        cell: (row) =>
          row.ip_version === 6 ? t('opsPlanning.ipVersion.v6') : t('opsPlanning.ipVersion.v4'),
        width: 70,
      },
      {
        id: 'outcome',
        header: t('opsPlanning.measurements.columns.outcome'),
        accessor: (row) => row.success,
        cell: (row) => <OutcomeLabel success={row.success} />,
        width: 140,
      },
      {
        id: 'error',
        header: t('opsPlanning.measurements.columns.errorClass'),
        accessor: (row) => row.error_class,
        cell: (row) => (row.error_class ? row.error_class : <Value value={null} />),
        mono: true,
        width: 140,
      },
      {
        id: 'latency',
        header: t('opsPlanning.measurements.columns.latency'),
        accessor: (row) => row.latency_ms,
        cell: (row) => <Value value={row.latency_ms} unit="ms" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'loss',
        header: t('opsPlanning.measurements.columns.loss'),
        accessor: (row) => row.loss_pct,
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        width: 90,
      },
    ],
    [t, fmt, absolute],
  );
}
