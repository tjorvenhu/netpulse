'use client';

import { useMemo } from 'react';

import type { TargetStats } from '@netpulse/api-client';
import { DataTable, StatusText, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export interface CloudRegionsTableProps {
  provider: string;
  regions: TargetStats[];
  demo: boolean | undefined;
}

/** The regions of one provider. All rows are loaded, so sorting happens in the browser. */
export function CloudRegionsTable({ provider, regions, demo }: CloudRegionsTableProps) {
  const t = useT();
  const columns = useMemo<DataTableColumn<TargetStats>[]>(
    () => [
      { id: 'name', header: t('cloud.columns.region'), accessor: (row) => row.name, sortable: true, width: 260, hideable: false },
      { id: 'host', header: t('cloud.columns.host'), accessor: (row) => row.host_display, mono: true, width: 300 },
      { id: 'state', header: t('cloud.columns.state'), accessor: (row) => row.state, cell: (row) => <StatusText state={row.state} />, sortable: true, width: 170 },
      {
        id: 'latency',
        header: t('cloud.columns.latency'),
        accessor: (row) => row.median_latency_ms,
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'p95',
        header: t('cloud.columns.p95'),
        accessor: (row) => row.p95_latency_ms,
        cell: (row) => <Value value={row.p95_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'success',
        header: t('cloud.columns.success'),
        accessor: (row) => row.success_rate,
        cell: (row) => <Value value={row.success_rate} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'nodes',
        header: t('cloud.columns.nodes'),
        accessor: (row) => row.nodes_reporting,
        cell: (row) => <Value value={row.nodes_reporting} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
    ],
    [t],
  );

  return (
    <DataTable
      aria-label={t('cloud.tableLabel', { provider })}
      columns={columns}
      rows={regions}
      getRowId={(row) => row.target_id}
      demo={demo}
      hideToolbar
    />
  );
}
