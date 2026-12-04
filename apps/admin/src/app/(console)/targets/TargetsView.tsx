'use client';

import { Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useCallback, useEffect, useMemo, useState } from 'react';

import type { AdminTarget, AdminTargetListParams, Envelope } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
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

import { PAGE_SIZE, toParams, writeFilters, type TargetFilters } from './_parts/filters';
import {
  MEASUREMENT_TYPES,
  TARGET_CATEGORIES,
  TARGET_SCOPES,
  TARGET_STATUSES,
  TargetStatusTag,
  ValidationTag,
} from './_parts/labels';
import { TargetFormDialog } from './_parts/TargetForm';

export interface TargetsViewProps {
  initial: Envelope<AdminTarget[]>;
  initialQ: string;
  initialFilters: TargetFilters;
  /** Options of the provider filter. Empty when the list could not be loaded. */
  providers: { id: string; name: string }[];
}

const DEFAULT_SORT = { id: 'name', desc: false };

export function TargetsView({ initial, initialQ, initialFilters, providers }: TargetsViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const canWrite = useCan('targets.write');

  const [q, setQ] = useState(initialQ);
  const [filters, setFilters] = useState<TargetFilters>(initialFilters);
  const params = useMemo(() => toParams(q, filters), [q, filters]);

  const { table, list } = useListTable(
    'admin/targets',
    (client, request, signal) =>
      client.admin.targets.list(
        { ...params, ...request, sort: request.sort as AdminTargetListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: DEFAULT_SORT, pageSize: PAGE_SIZE },
  );

  useEffect(() => {
    const search = writeFilters(q, filters);
    if (window.location.search === search) return;
    window.history.replaceState(window.history.state, '', `${window.location.pathname}${search}`);
  }, [q, filters]);

  const columns = useMemo<DataTableColumn<AdminTarget>[]>(
    () => [
      {
        id: 'status',
        header: t('opsTargets.list.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <TargetStatusTag status={row.status} />,
        width: 150,
      },
      {
        id: 'name',
        header: t('opsTargets.list.columns.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/targets/${encodeURIComponent(row.id)}`} variant="quiet">
            {row.name}
          </Link>
        ),
        sortable: true,
        hideable: false,
        width: 240,
      },
      {
        id: 'host',
        header: t('opsTargets.list.columns.host'),
        accessor: (row) => row.host,
        mono: true,
        sortable: true,
        width: 240,
      },
      {
        id: 'category',
        header: t('opsTargets.list.columns.category'),
        accessor: (row) => t(`state.targetCategory.${row.category}`),
        width: 160,
      },
      {
        id: 'provider',
        header: t('opsTargets.list.columns.provider'),
        accessor: (row) => row.provider?.name ?? null,
        width: 170,
      },
      {
        id: 'country',
        header: t('opsTargets.list.columns.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 130,
      },
      {
        id: 'scope',
        header: t('opsTargets.list.columns.scope'),
        accessor: (row) => t(`opsTargets.scope.${row.scope}`),
        width: 120,
        defaultHidden: true,
      },
      {
        id: 'protocols',
        header: t('opsTargets.list.columns.protocols'),
        accessor: (row) => row.protocols.map((type) => t(`opsTargets.type.${type}`)).join(', '),
        width: 200,
        defaultHidden: true,
      },
      {
        id: 'enabled',
        header: t('opsTargets.list.columns.enabled'),
        accessor: (row) => (row.enabled ? t('opsTargets.yes') : t('opsTargets.no')),
        width: 100,
      },
      {
        id: 'validation',
        header: t('opsTargets.list.columns.validation'),
        accessor: (row) => row.validation_status,
        cell: (row) => <ValidationTag status={row.validation_status} />,
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'nodes',
        header: t('opsTargets.list.columns.nodes'),
        accessor: (row) => row.live.nodes_assigned,
        cell: (row) => <Value value={row.live.nodes_assigned} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'success',
        header: t('opsTargets.list.columns.success'),
        accessor: (row) => row.live.success_rate_1h,
        cell: (row) => <Value value={row.live.success_rate_1h} unit="ratio" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'latency',
        header: t('opsTargets.list.columns.latency'),
        accessor: (row) => row.live.median_latency_ms,
        cell: (row) => <Value value={row.live.median_latency_ms} unit="ms" />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'priority',
        header: t('opsTargets.list.columns.priority'),
        accessor: (row) => row.priority,
        align: 'end',
        sortable: true,
        width: 100,
        defaultHidden: true,
      },
      {
        id: 'created_at',
        header: t('opsTargets.list.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        sortable: true,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'updated_at',
        header: t('opsTargets.list.columns.updated'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        sortable: true,
        width: 140,
      },
    ],
    [t],
  );

  const filterDefs = useMemo<FilterDefinition[]>(() => {
    const defs: FilterDefinition[] = [
      {
        id: 'status',
        label: t('opsTargets.list.filters.status'),
        options: TARGET_STATUSES.map((status) => ({
          id: status,
          label: t(`state.targetStatus.${status}`),
        })),
      },
      {
        id: 'category',
        label: t('opsTargets.list.filters.category'),
        options: TARGET_CATEGORIES.map((category) => ({
          id: category,
          label: t(`state.targetCategory.${category}`),
        })),
      },
      {
        id: 'scope',
        label: t('opsTargets.list.filters.scope'),
        options: TARGET_SCOPES.map((scope) => ({
          id: scope,
          label: t(`opsTargets.scope.${scope}`),
        })),
      },
      {
        id: 'protocol',
        label: t('opsTargets.list.filters.protocol'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsTargets.type.${type}`),
        })),
      },
      {
        id: 'enabled',
        label: t('opsTargets.list.filters.enabled'),
        multiple: false,
        options: [
          { id: 'true', label: t('opsTargets.yes') },
          { id: 'false', label: t('opsTargets.no') },
        ],
      },
      {
        id: 'anchor',
        label: t('opsTargets.list.filters.anchor'),
        multiple: false,
        options: [
          { id: 'true', label: t('opsTargets.list.filters.anchorYes') },
          { id: 'false', label: t('opsTargets.list.filters.anchorNo') },
        ],
      },
    ];
    const providerIds = new Set(providers.map((provider) => provider.id));
    const extra = (filters.provider ?? [])
      .filter((id) => !providerIds.has(id))
      .map((id) => ({ id, label: id }));
    if (providers.length > 0 || extra.length > 0) {
      defs.push({
        id: 'provider',
        label: t('opsTargets.list.filters.provider'),
        options: [
          ...providers
            .map((provider) => ({ id: provider.id, label: provider.name }))
            .sort((a, b) => a.label.localeCompare(b.label, fmt.locale)),
          ...extra,
        ],
      });
    }
    return defs;
  }, [t, fmt.locale, providers, filters.provider]);

  const filtered = q !== '' || Object.keys(filters).length > 0;
  const clearFilters = useCallback(() => {
    setQ('');
    setFilters({});
  }, []);

  const [creating, setCreating] = useState(false);

  return (
    <>
      <PageHeader
        title={t('routes.targets.title')}
        description={t('routes.targets.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('opsTargets.list.add')}
            </Button>
          ) : undefined
        }
      />
      <DataTable
        {...table}
        aria-label={t('opsTargets.list.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.targets"
        rowHref={(row) => `/targets/${encodeURIComponent(row.id)}`}
        onRowAction={(row) => router.push(`/targets/${encodeURIComponent(row.id)}`)}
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
            searchPlaceholder={t('opsTargets.list.search')}
          />
        }
        emptyTitle={t('opsTargets.list.emptyTitle')}
        emptyDescription={
          filtered ? t('opsTargets.list.emptyFiltered') : t('opsTargets.list.emptyText')
        }
        emptyAction={
          filtered ? (
            <Button size="sm" onPress={clearFilters}>
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
      {canWrite ? (
        <TargetFormDialog
          isOpen={creating}
          onOpenChange={setCreating}
          onSaved={(target) => {
            router.push(`/targets/${encodeURIComponent(target.id)}`);
          }}
        />
      ) : null}
    </>
  );
}
