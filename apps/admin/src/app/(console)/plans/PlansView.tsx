'use client';

import { Ellipsis, Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useCallback, useMemo, useState } from 'react';

import type {
  AdminPlanListParams,
  Envelope,
  MeasurementPlan,
  MeasurementType,
} from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Button,
  DataTable,
  FilterBar,
  IconButton,
  Link,
  Menu,
  PageHeader,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import {
  BUCKETS,
  MEASUREMENT_TYPES,
  PAGE_SIZE,
  PLAN_STATUSES,
} from '@/components/ops/planning/constants';
import { usePlanActions, type PlanActionKind } from '@/components/ops/planning/PlanActions';
import { PlanForm } from '@/components/ops/planning/PlanForm';
import { PlanStatusLabel } from '@/components/ops/planning/StateLabel';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

type Filters = Record<string, string[]>;

function toParams(q: string, filters: Filters): AdminPlanListParams {
  const origin = filters.origin?.[0];
  return {
    q: q || undefined,
    status: filters.status as MeasurementPlan['status'][] | undefined,
    type: filters.type as MeasurementType[] | undefined,
    bucket: filters.bucket,
    built_in: origin === 'built_in' ? true : origin === 'custom' ? false : undefined,
  };
}

export function PlansView({ initial }: { initial: Envelope<MeasurementPlan[]> }) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Filters>({});
  const params = useMemo(() => toParams(q, filters), [q, filters]);
  const [creating, setCreating] = useState(false);

  const { table, list } = useListTable(
    'admin/plans',
    (client, request, signal) =>
      client.admin.plans.list(
        { ...params, ...request, sort: request.sort as AdminPlanListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'name', desc: false }, pageSize: PAGE_SIZE },
  );
  const { reload } = list;

  const actions = usePlanActions(() => reload());
  const { menu, start, canWrite } = actions;

  const columns = useMemo<DataTableColumn<MeasurementPlan>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsPlanning.plans.columns.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <span className={opsStyles.tags}>
            <Link href={`/plans/${encodeURIComponent(row.id)}`} variant="quiet">
              {row.name}
            </Link>
            {row.built_in ? <Tag size="sm">{t('opsPlanning.plans.builtIn')}</Tag> : null}
          </span>
        ),
        hideable: false,
        width: 280,
      },
      {
        id: 'status',
        sortable: true,
        header: t('opsPlanning.plans.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <PlanStatusLabel status={row.status} />,
        width: 120,
      },
      {
        id: 'measurement_type',
        sortable: true,
        sortKey: 'type',
        header: t('opsPlanning.plans.columns.type'),
        accessor: (row) => row.measurement_type,
        cell: (row) => t(`opsPlanning.type.${row.measurement_type}`),
        width: 110,
      },
      {
        id: 'bucket',
        sortable: true,
        header: t('opsPlanning.plans.columns.bucket'),
        accessor: (row) => row.bucket,
        cell: (row) => t(`state.bucket.${row.bucket}`),
        width: 150,
      },
      {
        id: 'interval_sec',
        sortable: true,
        header: t('opsPlanning.plans.columns.interval'),
        accessor: (row) => row.interval_sec,
        cell: (row) => fmt.duration(row.interval_sec),
        align: 'end',
        width: 100,
      },
      {
        id: 'nodes_per_target',
        header: t('opsPlanning.plans.columns.nodesPerTarget'),
        accessor: (row) => row.nodes_per_target,
        cell: (row) => <Value value={row.nodes_per_target} unit="integer" />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'priority',
        sortable: true,
        header: t('opsPlanning.plans.columns.priority'),
        accessor: (row) => row.priority,
        cell: (row) => <Value value={row.priority} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'targets',
        sortable: true,
        header: t('opsPlanning.plans.columns.targets'),
        accessor: (row) => row.live.targets,
        cell: (row) => <Value value={row.live.targets} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'assignments',
        sortable: true,
        header: t('opsPlanning.plans.columns.assignments'),
        accessor: (row) => row.live.assignments,
        cell: (row) => <Value value={row.live.assignments} unit="integer" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'requests_per_min',
        header: t('opsPlanning.plans.columns.requests'),
        accessor: (row) => row.live.requests_per_min,
        cell: (row) => <Value value={row.live.requests_per_min} unit="integer" />,
        align: 'end',
        width: 150,
      },
      {
        id: 'updated_at',
        sortable: true,
        header: t('opsPlanning.plans.columns.updated'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 130,
        defaultHidden: true,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('opsPlanning.plans.columns.actions'),
              accessor: () => '',
              cell: (row: MeasurementPlan) => (
                <Menu
                  aria-label={t('opsPlanning.plans.actions.menu', { name: row.name })}
                  placement="bottom end"
                  trigger={
                    <IconButton
                      size="sm"
                      label={t('opsPlanning.plans.actions.menu', { name: row.name })}
                    >
                      <Ellipsis />
                    </IconButton>
                  }
                  items={menu(row)}
                  onAction={(id) => start(id as PlanActionKind, row)}
                />
              ),
              align: 'end' as const,
              hideable: false,
              width: 64,
            },
          ]
        : []),
    ],
    [t, fmt, canWrite, menu, start],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('opsPlanning.plans.filters.status'),
        options: PLAN_STATUSES.map((status) => ({
          id: status,
          label: t(`state.planStatus.${status}`),
        })),
      },
      {
        id: 'type',
        label: t('opsPlanning.plans.filters.type'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsPlanning.type.${type}`),
        })),
      },
      {
        id: 'bucket',
        label: t('opsPlanning.plans.filters.bucket'),
        options: BUCKETS.map((bucket) => ({ id: bucket, label: t(`state.bucket.${bucket}`) })),
      },
      {
        id: 'origin',
        label: t('opsPlanning.plans.filters.origin'),
        multiple: false,
        options: [
          { id: 'built_in', label: t('opsPlanning.plans.filters.builtIn') },
          { id: 'custom', label: t('opsPlanning.plans.filters.custom') },
        ],
      },
    ],
    [t],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;
  const clear = useCallback(() => {
    setQ('');
    setFilters({});
  }, []);

  return (
    <>
      <PageHeader
        title={t('routes.plans.title')}
        description={t('routes.plans.description')}
        demo={list.meta?.demo}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('opsPlanning.plans.create')}
            </Button>
          ) : undefined
        }
      />
      <DataTable
        {...table}
        aria-label={t('opsPlanning.plans.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.plans"
        onRowAction={(row) => router.push(`/plans/${encodeURIComponent(row.id)}`)}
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
            searchPlaceholder={t('opsPlanning.plans.search')}
          />
        }
        emptyTitle={t('opsPlanning.plans.emptyTitle')}
        emptyDescription={
          filtered ? t('opsPlanning.plans.emptyFiltered') : t('opsPlanning.plans.emptyText')
        }
        emptyAction={
          filtered ? (
            <Button size="sm" onPress={clear}>
              {t('ui.empty.clearFilters')}
            </Button>
          ) : undefined
        }
      />
      {actions.dialogs}
      {canWrite ? (
        <PlanForm
          isOpen={creating}
          onOpenChange={setCreating}
          plan={null}
          onSaved={(plan) => router.push(`/plans/${encodeURIComponent(plan.id)}`)}
        />
      ) : null}
    </>
  );
}
