'use client';

import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { AdminNode, AdminNodeListParams, Envelope, NodeStatus } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  Link,
  NodeStatusMark,
  NodeStatusText,
  PageHeader,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

const STATUSES: NodeStatus[] = ['online', 'degraded', 'offline', 'maintenance', 'updating', 'quarantined', 'pending', 'revoked', 'retired'];

type Filters = Record<string, string[]>;

export interface AnchorsViewProps {
  initial: Envelope<AdminNode[]>;
  pageSize: number;
}

export function AnchorsView({ initial, pageSize }: AnchorsViewProps) {
  const t = useT();
  const router = useRouter();
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Filters>({});

  const params = useMemo<AdminNodeListParams>(
    () => ({ role: 'anchor', q: q || undefined, status: filters.status as NodeStatus[] | undefined }),
    [q, filters],
  );
  const { table, list } = useListTable(
    'admin/anchors',
    (client, request, signal) => client.admin.nodes.list({ ...params, ...request }, { signal }),
    { initial, params, defaultSort: { id: 'name', desc: false }, pageSize },
  );

  const columns = useMemo<DataTableColumn<AdminNode>[]>(
    () => [
      {
        id: 'status',
        header: t('opsNodes.anchors.status'),
        accessor: (row) => row.status,
        cell: (row) => <NodeStatusText status={row.status} size="sm" />,
        sortable: true,
        width: 140,
      },
      {
        id: 'name',
        header: t('opsNodes.anchors.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        sortable: true,
        hideable: false,
        width: 220,
      },
      {
        id: 'country',
        header: t('opsNodes.anchors.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        sortable: true,
        width: 170,
      },
      { id: 'city', header: t('opsNodes.anchors.city'), accessor: (row) => row.city, width: 140 },
      {
        id: 'asn',
        header: t('opsNodes.anchors.network'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} name={row.as_name} />,
        sortable: true,
        width: 220,
      },
      {
        id: 'agent_version',
        header: t('opsNodes.anchors.version'),
        accessor: (row) => row.agent_version,
        mono: true,
        sortable: true,
        width: 110,
      },
      {
        id: 'trust_level',
        header: t('opsNodes.anchors.trust'),
        accessor: (row) => row.trust_level,
        cell: (row) => t(`state.trust.${row.trust_level}`),
        sortable: true,
        width: 110,
      },
      {
        id: 'last_heartbeat_at',
        header: t('opsNodes.anchors.heartbeat'),
        accessor: (row) => row.last_heartbeat_at,
        cell: (row) => <TimeAgo at={row.last_heartbeat_at} />,
        sortable: true,
        width: 140,
      },
      {
        id: 'measurements_per_min',
        header: t('opsNodes.anchors.rate'),
        accessor: (row) => row.live.measurements_per_min,
        cell: (row) => <Value value={row.live.measurements_per_min} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
    ],
    [t],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('opsNodes.anchors.status'),
        options: STATUSES.map((status) => ({
          id: status,
          label: t(`state.node.${status}`),
          icon: <NodeStatusMark status={status} size="sm" />,
        })),
      },
    ],
    [t],
  );

  const filtered = q !== '' || (filters.status?.length ?? 0) > 0;

  return (
    <>
      <PageHeader title={t('routes.anchors.title')} description={t('routes.anchors.description')} demo={list.meta?.demo} />
      <DataTable
        {...table}
        aria-label={t('opsNodes.anchors.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.anchors"
        onRowAction={(row) => router.push(`/nodes/${encodeURIComponent(row.id)}`)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={(next) => setQ(next.trim())}
            searchPlaceholder={t('opsNodes.anchors.search')}
          />
        }
        emptyTitle={t('opsNodes.anchors.emptyTitle')}
        emptyDescription={filtered ? t('opsNodes.anchors.emptyFiltered') : t('opsNodes.anchors.emptyText')}
        emptyAction={
          filtered ? (
            <Button
              size="sm"
              onPress={() => {
                setQ('');
                setFilters({});
              }}
            >
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
    </>
  );
}
