'use client';

import { useMemo, useState } from 'react';

import type { Envelope, NetworkSummary } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  FilterBar,
  StatusText,
  Tag,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

const NO_FILTERS = {};

export function NetworksTable({ initial }: { initial: Envelope<NetworkSummary[]> | undefined }) {
  const t = useT();
  const [q, setQ] = useState('');
  const { table } = useListTable(
    'public/networks',
    (api, request, signal) => api.public.networks.list({ ...request, q }, { signal }),
    { initial, params: { q }, defaultSort: { id: 'nodes_online', desc: true } },
  );

  const columns = useMemo<DataTableColumn<NetworkSummary>[]>(
    () => [
      {
        id: 'asn',
        header: t('networks.columns.asn'),
        cell: (row) => <AsnLabel asn={row.asn} />,
        sortable: true,
        width: 110,
        hideable: false,
      },
      { id: 'name', header: t('networks.columns.name'), accessor: (row) => row.name, sortable: true, width: 240 },
      { id: 'org_name', header: t('networks.columns.org'), accessor: (row) => row.org_name, width: 240, defaultHidden: true },
      {
        id: 'country',
        header: t('networks.columns.country'),
        cell: (row) => <CountryLabel code={row.country} />,
        sortable: true,
        width: 180,
      },
      {
        id: 'network_type',
        header: t('networks.columns.type'),
        cell: (row) => (
          <Tag mono title={t(`state.networkType.${row.network_type}`)}>
            {row.network_type}
          </Tag>
        ),
        width: 80,
      },
      { id: 'state', header: t('networks.columns.state'), cell: (row) => <StatusText state={row.state} />, width: 170 },
      {
        id: 'nodes_online',
        header: t('networks.columns.nodes'),
        cell: (row) => <Value value={row.nodes_online} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'median_latency_ms',
        header: t('networks.columns.latency'),
        cell: (row) => <Value value={row.median_latency_ms} unit="ms" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'loss_pct',
        header: t('networks.columns.loss'),
        cell: (row) => <Value value={row.loss_pct} unit="percent" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'prefixes_v4',
        header: t('networks.columns.v4'),
        cell: (row) => <Value value={row.prefixes_v4} unit="integer" />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'prefixes_v6',
        header: t('networks.columns.v6'),
        cell: (row) => <Value value={row.prefixes_v6} unit="integer" />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('networks.tableLabel')}
      columns={columns}
      getRowId={(row) => String(row.asn)}
      rowHref={(row) => `/networks/${row.asn}`}
      storageKey="web.networks"
      toolbar={
        <FilterBar
          filters={[]}
          value={NO_FILTERS}
          onChange={() => {}}
          search={q}
          onSearchChange={setQ}
          searchPlaceholder={t('networks.search')}
        />
      }
      emptyTitle={t('networks.emptyTitle')}
      emptyDescription={q ? t('ui.empty.filtered') : t('networks.emptyText')}
    />
  );
}
