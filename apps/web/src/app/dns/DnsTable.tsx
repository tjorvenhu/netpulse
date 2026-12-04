'use client';

import { useMemo } from 'react';

import type { Envelope, TargetStats } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, NoData, StatusText, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export function DnsTable({ initial }: { initial: Envelope<TargetStats[]> | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const { table } = useListTable(
    'public/dns',
    (api, request, signal) => api.public.dns.list(request, { signal }),
    { initial, defaultSort: { id: 'nodes_reporting', desc: true } },
  );

  const columns = useMemo<DataTableColumn<TargetStats>[]>(
    () => [
      { id: 'name', header: t('dns.columns.name'), accessor: (row) => row.name, sortable: true, width: 220, hideable: false },
      { id: 'host_display', header: t('dns.columns.host'), accessor: (row) => row.host_display, mono: true, width: 190 },
      {
        id: 'category',
        header: t('dns.columns.category'),
        accessor: (row) => t(`state.targetCategory.${row.category}`),
        width: 170,
      },
      {
        id: 'provider',
        header: t('dns.columns.provider'),
        cell: (row) => row.provider ?? <NoData />,
        width: 170,
        defaultHidden: true,
      },
      { id: 'state', header: t('dns.columns.state'), cell: (row) => <StatusText state={row.state} />, width: 170 },
      {
        id: 'median_latency_ms',
        header: t('dns.columns.latency'),
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'p95_latency_ms',
        header: t('dns.columns.p95'),
        cell: (row) => <Value value={row.p95_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'success_rate',
        header: t('dns.columns.success'),
        cell: (row) => <Value value={row.success_rate} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'success_rate_change_24h',
        header: t('dns.columns.change'),
        cell: (row) =>
          row.success_rate_change_24h === null ? <NoData /> : fmt.points(row.success_rate_change_24h),
        align: 'end',
        width: 100,
      },
      {
        id: 'loss_pct',
        header: t('dns.columns.loss'),
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'nodes_reporting',
        header: t('dns.columns.nodes'),
        cell: (row) => <Value value={row.nodes_reporting} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'asns_reporting',
        header: t('dns.columns.networks'),
        cell: (row) => <Value value={row.asns_reporting} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'protocols',
        header: t('dns.columns.protocols'),
        accessor: (row) => row.protocols.join(' '),
        mono: true,
        width: 150,
        defaultHidden: true,
      },
      {
        id: 'ip_versions',
        header: t('dns.columns.ip'),
        accessor: (row) => row.ip_versions.map((version) => `v${version}`).join(' '),
        mono: true,
        width: 90,
      },
    ],
    [t, fmt],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('dns.tableLabel')}
      columns={columns}
      getRowId={(row) => row.target_id}
      storageKey="web.dns"
      emptyTitle={t('dns.emptyTitle')}
      emptyDescription={t('dns.emptyText')}
    />
  );
}
