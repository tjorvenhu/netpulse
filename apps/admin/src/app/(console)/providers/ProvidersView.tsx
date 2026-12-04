'use client';

import { Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { Envelope, Provider, ProviderListParams } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  Freshness,
  Link,
  PageHeader,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { isProviderKind, PROVIDER_KINDS, ProviderFormDialog } from './ProviderForm';

export function ProvidersView({ initial }: { initial: Envelope<Provider[]> }) {
  const t = useT();
  const router = useRouter();
  const canWrite = useCan('targets.write');

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ q: q === '' ? undefined : q, kind: filters.kind }), [q, filters]);
  const { table, list } = useListTable(
    'admin/providers',
    (client, request, signal) =>
      client.admin.providers.list(
        {
          ...params,
          cursor: request.cursor ?? undefined,
          limit: request.limit,
          sort: request.sort as ProviderListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'slug', desc: false } },
  );

  const columns = useMemo<DataTableColumn<Provider>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsTargets.providers.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/providers/${encodeURIComponent(row.id)}`} variant="quiet">
            {row.name}
          </Link>
        ),
        hideable: false,
        width: 240,
      },
      {
        id: 'slug',
        sortable: true,
        header: t('opsTargets.providers.slug'),
        accessor: (row) => row.slug,
        mono: true,
        width: 200,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsTargets.providers.kindLabel'),
        accessor: (row) =>
          isProviderKind(row.kind) ? t(`opsTargets.providers.kind.${row.kind}`) : row.kind,
        width: 160,
      },
      {
        id: 'country',
        sortable: true,
        header: t('opsTargets.providers.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 130,
      },
      {
        id: 'targets',
        sortable: true,
        header: t('opsTargets.providers.targets'),
        accessor: (row) => row.targets,
        cell: (row) =>
          row.targets > 0 ? (
            <Link href={`/targets?provider=${encodeURIComponent(row.id)}`} variant="quiet">
              <Value value={row.targets} unit="integer" />
            </Link>
          ) : (
            <Value value={row.targets} unit="integer" />
          ),
        align: 'end',
        width: 100,
      },
      {
        id: 'status_page_url',
        header: t('opsTargets.providers.statusPage'),
        accessor: (row) => row.status_page_url || null,
        cell: (row) =>
          row.status_page_url ? (
            <Link href={row.status_page_url} variant="quiet" mono>
              {row.status_page_url}
            </Link>
          ) : null,
        width: 260,
      },
      {
        id: 'updated_at',
        sortable: true,
        header: t('opsTargets.providers.updatedAt'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ],
    [t],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('opsTargets.providers.filters.kind'),
        options: PROVIDER_KINDS.map((kind) => ({
          id: kind,
          label: t(`opsTargets.providers.kind.${kind}`),
        })),
      },
    ],
    [t],
  );

  const [adding, setAdding] = useState(false);
  const filtered = q !== '' || Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.providers.title')}
        description={t('routes.providers.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setAdding(true)}>
              {t('opsTargets.providers.add')}
            </Button>
          ) : undefined
        }
      />
      <DataTable
        {...table}
        aria-label={t('opsTargets.providers.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.providers"
        onRowAction={(row) => router.push(`/providers/${encodeURIComponent(row.id)}`)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={(next) =>
              setFilters(
                Object.fromEntries(Object.entries(next).filter(([, values]) => values.length > 0)),
              )
            }
            search={q}
            onSearchChange={(next) => setQ(next.trim())}
            searchPlaceholder={t('opsTargets.providers.search')}
          />
        }
        emptyTitle={t('opsTargets.providers.emptyTitle')}
        emptyDescription={
          filtered ? t('opsTargets.providers.emptyFiltered') : t('opsTargets.providers.emptyText')
        }
      />
      {canWrite ? (
        <ProviderFormDialog
          isOpen={adding}
          onOpenChange={setAdding}
          onSaved={(provider) => router.push(`/providers/${encodeURIComponent(provider.id)}`)}
        />
      ) : null}
    </>
  );
}
