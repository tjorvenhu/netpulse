'use client';

import { Ellipsis, Plus } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { Campaign, CampaignListParams, Envelope, MeasurementType } from '@netpulse/api-client';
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
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import {
  useCampaignActions,
  type CampaignActionKind,
} from '@/components/ops/planning/CampaignActions';
import { CampaignForm } from '@/components/ops/planning/CampaignForm';
import {
  CAMPAIGN_KINDS,
  CAMPAIGN_STATUSES,
  isMeasurementType,
  MEASUREMENT_TYPES,
  PAGE_SIZE,
} from '@/components/ops/planning/constants';
import { CampaignStatusLabel } from '@/components/ops/planning/StateLabel';
import { useT } from '@/i18n/client';

type Filters = Record<string, string[]>;

function kindLabel(t: ReturnType<typeof useT>, kind: string): string {
  return (CAMPAIGN_KINDS as readonly string[]).includes(kind)
    ? t(`opsPlanning.campaigns.kind.${kind as (typeof CAMPAIGN_KINDS)[number]}`)
    : kind;
}

export function CampaignsView({ initial }: { initial: Envelope<Campaign[]> }) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Filters>({});
  const [creating, setCreating] = useState(false);
  const params = useMemo<CampaignListParams>(
    () => ({
      q: q || undefined,
      status: filters.status,
      kind: filters.kind,
      type: filters.type as MeasurementType[] | undefined,
    }),
    [q, filters],
  );

  const { table, list } = useListTable(
    'admin/campaigns',
    (client, request, signal) =>
      client.admin.campaigns.list(
        { ...params, ...request, sort: request.sort as CampaignListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'created_at', desc: true }, pageSize: PAGE_SIZE },
  );
  const { reload } = list;
  const actions = useCampaignActions(() => reload());
  const { menu, start, canWrite } = actions;

  const columns = useMemo<DataTableColumn<Campaign>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsPlanning.campaigns.columns.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/campaigns/${encodeURIComponent(row.id)}`} variant="quiet">
            {row.name}
          </Link>
        ),
        hideable: false,
        width: 260,
      },
      {
        id: 'status',
        sortable: true,
        header: t('opsPlanning.campaigns.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <CampaignStatusLabel status={row.status} />,
        width: 130,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsPlanning.campaigns.columns.kind'),
        accessor: (row) => row.kind,
        cell: (row) => kindLabel(t, row.kind),
        width: 110,
      },
      {
        id: 'type',
        sortable: true,
        header: t('opsPlanning.campaigns.columns.type'),
        accessor: (row) => row.measurement_type,
        cell: (row) =>
          isMeasurementType(row.measurement_type)
            ? t(`opsPlanning.type.${row.measurement_type}`)
            : row.measurement_type,
        width: 100,
      },
      {
        id: 'targets',
        header: t('opsPlanning.campaigns.columns.targets'),
        accessor: (row) => row.targets.length,
        cell: (row) => fmt.integer(row.targets.length),
        align: 'end',
        width: 80,
      },
      {
        id: 'window',
        sortable: true,
        sortKey: 'starts_at',
        header: t('opsPlanning.campaigns.columns.window'),
        accessor: (row) => row.starts_at,
        cell: (row) =>
          t('opsPlanning.campaigns.window', {
            start: fmt.dateTime(row.starts_at),
            end: fmt.dateTime(row.ends_at),
          }),
        width: 340,
      },
      {
        id: 'jobs',
        header: t('opsPlanning.campaigns.columns.jobs'),
        accessor: (row) => row.live.jobs,
        cell: (row) =>
          t('opsPlanning.campaigns.columns.jobsValue', {
            done: (row.live.by_status.completed ?? 0) + (row.live.by_status.failed ?? 0),
            total: row.live.jobs,
          }),
        align: 'end',
        width: 150,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('opsPlanning.campaigns.columns.actions'),
              accessor: () => '',
              cell: (row: Campaign) => (
                <Menu
                  aria-label={t('opsPlanning.campaigns.actions.menu', { name: row.name })}
                  placement="bottom end"
                  trigger={
                    <IconButton
                      size="sm"
                      label={t('opsPlanning.campaigns.actions.menu', { name: row.name })}
                    >
                      <Ellipsis />
                    </IconButton>
                  }
                  items={menu(row)}
                  onAction={(id) => start(id as CampaignActionKind, row)}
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
        label: t('opsPlanning.campaigns.filters.status'),
        options: CAMPAIGN_STATUSES.map((status) => ({
          id: status,
          label: t(`opsPlanning.campaigns.status.${status}`),
        })),
      },
      {
        id: 'kind',
        label: t('opsPlanning.campaigns.filters.kind'),
        options: CAMPAIGN_KINDS.map((kind) => ({
          id: kind,
          label: t(`opsPlanning.campaigns.kind.${kind}`),
        })),
      },
      {
        id: 'type',
        label: t('opsPlanning.campaigns.filters.type'),
        options: MEASUREMENT_TYPES.map((type) => ({
          id: type,
          label: t(`opsPlanning.type.${type}`),
        })),
      },
    ],
    [t],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.campaigns.title')}
        description={t('routes.campaigns.description')}
        demo={list.meta?.demo}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('opsPlanning.campaigns.create')}
            </Button>
          ) : undefined
        }
      />
      <DataTable
        {...table}
        aria-label={t('opsPlanning.campaigns.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.campaigns"
        onRowAction={(row) => router.push(`/campaigns/${encodeURIComponent(row.id)}`)}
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
            searchPlaceholder={t('opsPlanning.campaigns.search')}
          />
        }
        emptyTitle={t('opsPlanning.campaigns.emptyTitle')}
        emptyDescription={
          filtered ? t('opsPlanning.campaigns.emptyFiltered') : t('opsPlanning.campaigns.emptyText')
        }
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
      {actions.dialogs}
      {canWrite ? (
        <CampaignForm
          isOpen={creating}
          onOpenChange={setCreating}
          campaign={null}
          onSaved={(campaign) => router.push(`/campaigns/${encodeURIComponent(campaign.id)}`)}
        />
      ) : null}
    </>
  );
}
