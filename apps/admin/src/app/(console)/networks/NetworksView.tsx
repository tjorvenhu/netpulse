'use client';

import { useMemo, useState } from 'react';

import type { AdminNetworkSummary, Envelope, NetworkListParams } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  DataTable,
  FilterBar,
  Freshness,
  Link,
  PageHeader,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from '../regions/regions.module.css';
import { StatusCounts } from '../regions/StatusCounts';

export interface NetworksViewProps {
  initial: Envelope<AdminNetworkSummary[]> | undefined;
  countries: string[];
}

export function NetworksView({ initial, countries }: NetworksViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ country: filters.country }), [filters]);

  const { table, list } = useListTable(
    'admin/networks',
    (client, request, signal) =>
      client.admin.networks(
        {
          ...params,
          limit: request.limit,
          cursor: request.cursor ?? undefined,
          sort: request.sort as NetworkListParams['sort'],
        },
        { signal },
      ),
    { initial, params, pageSize: 100, defaultSort: { id: 'nodes', desc: true } },
  );

  const columns = useMemo<DataTableColumn<AdminNetworkSummary>[]>(
    () => [
      {
        id: 'asn',
        sortable: true,
        header: t('opsNodes.networks.network'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} name={row.name} />,
        hideable: false,
        width: 300,
      },
      {
        id: 'nodes',
        sortable: true,
        header: t('opsNodes.networks.nodes'),
        accessor: (row) => row.nodes,
        cell: (row) => (
          <Link href={`/nodes?asn=${row.asn}`} variant="quiet">
            {fmt.integer(row.nodes)}
          </Link>
        ),
        align: 'end',
        width: 90,
      },
      {
        id: 'status',
        header: t('opsNodes.networks.status'),
        accessor: (row) => row.status.online ?? 0,
        cell: (row) => <StatusCounts status={row.status} />,
        width: 300,
      },
      {
        id: 'countries',
        sortable: true,
        header: t('opsNodes.networks.countries'),
        accessor: (row) => row.countries,
        cell: (row) => <Value value={row.countries} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'ipv6',
        sortable: true,
        sortKey: 'ipv6_nodes',
        header: t('opsNodes.networks.ipv6'),
        accessor: (row) => row.ipv6_nodes,
        cell: (row) => <Value value={row.ipv6_nodes} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'sample',
        header: t('opsNodes.networks.sample'),
        accessor: (row) => row.node_names.join(' '),
        cell: (row) => <span className={styles.names}>{row.node_names.join(', ')}</span>,
        width: 320,
        defaultHidden: true,
      },
    ],
    [t, fmt],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () =>
      countries.length === 0
        ? []
        : [
            {
              id: 'country',
              label: t('opsNodes.networks.countryFilter'),
              options: countries
                .map((code) => ({ id: code, label: `${code} ${fmt.countryName(code)}` }))
                .sort((a, b) => a.label.localeCompare(b.label, fmt.locale)),
            },
          ],
    [t, fmt, countries],
  );

  return (
    <>
      <PageHeader
        title={t('routes.networks.title')}
        description={t('routes.networks.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
      />
      <DataTable
        {...table}
        aria-label={t('opsNodes.networks.tableLabel')}
        columns={columns}
        getRowId={(row) => String(row.asn)}
        storageKey="admin.networks"
        toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
        emptyTitle={t('opsNodes.networks.emptyTitle')}
        emptyDescription={t('opsNodes.networks.emptyText')}
      />
    </>
  );
}
