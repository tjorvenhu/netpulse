'use client';

import { useMemo } from 'react';

import type { Envelope, RoutingEventSummary } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  NoData,
  SeverityTag,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

export function RoutingTable({ initial }: { initial: Envelope<RoutingEventSummary[]> | undefined }) {
  const t = useT();
  const { table } = useListTable(
    'public/routing/events',
    (api, request, signal) => api.public.routing.events(request, { signal }),
    { initial, defaultSort: { id: 'at', desc: true } },
  );

  const columns = useMemo<DataTableColumn<RoutingEventSummary>[]>(
    () => [
      { id: 'at', header: t('routing.columns.time'), cell: (row) => <TimeAgo at={row.at} />, sortable: true, width: 130, hideable: false },
      { id: 'kind', header: t('routing.columns.kind'), accessor: (row) => t(`state.routing.${row.kind}`), width: 180 },
      {
        id: 'suspected',
        header: t('routing.columns.confirmed'),
        cell: (row) =>
          row.suspected ? (
            <Tag tone="warn">{t('routing.suspected')}</Tag>
          ) : (
            <Tag>{t('routing.observed')}</Tag>
          ),
        width: 120,
      },
      { id: 'severity', header: t('routing.columns.severity'), cell: (row) => <SeverityTag severity={row.severity} />, sortable: true, width: 140 },
      { id: 'prefix', header: t('routing.columns.prefix'), cell: (row) => row.prefix ?? <NoData />, mono: true, width: 190 },
      {
        id: 'origin_asn',
        header: t('routing.columns.origin'),
        cell: (row) => <AsnLabel asn={row.origin_asn} name={row.origin_name} />,
        width: 240,
      },
      {
        id: 'previous_origin_asn',
        header: t('routing.columns.previous'),
        cell: (row) => <AsnLabel asn={row.previous_origin_asn} />,
        width: 150,
        defaultHidden: true,
      },
      { id: 'rpki', header: t('routing.columns.rpki'), accessor: (row) => t(`state.rpki.${row.rpki}`), width: 110 },
      { id: 'country', header: t('routing.columns.country'), cell: (row) => <CountryLabel code={row.country} showName={false} />, width: 90 },
      {
        id: 'peers_seen',
        header: t('routing.columns.peers'),
        cell: (row) => <Value value={row.peers_seen} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 90,
      },
      { id: 'summary', header: t('routing.columns.summary'), accessor: (row) => row.summary, width: 420 },
    ],
    [t],
  );

  return (
    <DataTable
      {...table}
      aria-label={t('routing.tableLabel')}
      columns={columns}
      getRowId={(row) => `${row.at}|${row.kind}|${row.prefix ?? ''}|${row.origin_asn ?? ''}`}
      storageKey="web.routing"
      emptyTitle={t('routing.emptyTitle')}
      emptyDescription={t('routing.emptyText')}
    />
  );
}
