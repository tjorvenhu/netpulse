'use client';

import { useMemo } from 'react';

import type { Envelope, RegistryEntity } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  NoData,
  StatusText,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';
import { mainObservation, observedState } from '@/lib/observed';

export function IxpTable({ initial }: { initial: Envelope<RegistryEntity[]> | undefined }) {
  const t = useT();
  const { table } = useListTable('public/ixps', (api, request, signal) => api.public.ixps.list(request, { signal }), {
    initial,
    defaultSort: null,
  });

  const columns = useMemo<DataTableColumn<RegistryEntity>[]>(
    () => [
      { id: 'name', header: t('ixps.columns.name'), accessor: (row) => row.name, width: 260, hideable: false },
      { id: 'city', header: t('ixps.columns.city'), accessor: (row) => row.city || null, width: 150 },
      { id: 'country', header: t('ixps.columns.country'), cell: (row) => <CountryLabel code={row.country} />, width: 180 },
      { id: 'state', header: t('ixps.columns.state'), cell: (row) => <StatusText state={observedState(row.state)} />, width: 170 },
      {
        id: 'latency',
        header: t('ixps.columns.latency'),
        cell: (row) => <Value value={mainObservation(row)?.median_latency_ms ?? null} unit="ms" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'success',
        header: t('ixps.columns.success'),
        cell: (row) => <Value value={mainObservation(row)?.success_rate ?? null} unit="ratio" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'nodes',
        header: t('ixps.columns.nodes'),
        cell: (row) => {
          const main = mainObservation(row);
          return main ? <Value value={main.nodes_reporting} /> : <NoData />;
        },
        align: 'end',
        width: 90,
      },
      {
        id: 'targets',
        header: t('ixps.columns.targets'),
        cell: (row) => <Value value={row.observations.length} />,
        align: 'end',
        width: 90,
      },
      {
        id: 'asn',
        header: t('ixps.columns.asn'),
        cell: (row) => (row.asn === null ? <NoData /> : <AsnLabel asn={row.asn} />),
        width: 110,
        defaultHidden: true,
      },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('ixps.tableLabel')}
      columns={columns}
      getRowId={(row) => row.id}
      rowHref={(row) => `/ixps/${encodeURIComponent(row.slug)}`}
      storageKey="web.ixps"
      emptyTitle={t('ixps.emptyTitle')}
      emptyDescription={t('ixps.emptyText')}
    />
  );
}
