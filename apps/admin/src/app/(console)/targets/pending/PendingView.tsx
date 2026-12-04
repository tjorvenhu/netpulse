'use client';

import { Check, Ellipsis, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  AdminTarget,
  AdminTargetListParams,
  Envelope,
  TargetCategory,
} from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  Freshness,
  IconButton,
  Link,
  Menu,
  PageHeader,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { PAGE_SIZE } from '../_parts/filters';
import { TARGET_CATEGORIES, type ReviewAction } from '../_parts/labels';
import { BulkApproveDialog } from '../_parts/BulkApproveDialog';
import { ReviewDialog, type ReviewRequest } from '../_parts/ReviewDialog';
import local from '../_parts/targets.module.css';

const DEFAULT_SORT = { id: 'created_at', desc: false };

export function PendingView({ initial }: { initial: Envelope<AdminTarget[]> }) {
  const t = useT();
  const canReview = useCan('targets.review');

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(
    () => ({
      q: q === '' ? undefined : q,
      category: filters.category as TargetCategory[] | undefined,
    }),
    [q, filters],
  );
  const { table, list } = useListTable(
    'admin/targets/pending',
    (client, request, signal) =>
      client.admin.targets.pending(
        { ...params, ...request, sort: request.sort as AdminTargetListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: DEFAULT_SORT, pageSize: PAGE_SIZE },
  );

  const [review, setReview] = useState<ReviewRequest | null>(null);
  const ask = (target: AdminTarget, action: ReviewAction) => setReview({ target, action });
  const [selected, setSelected] = useState<string[]>([]);
  const [bulk, setBulk] = useState<AdminTarget[] | null>(null);

  const columns = useMemo<DataTableColumn<AdminTarget>[]>(() => {
    const out: DataTableColumn<AdminTarget>[] = [
      {
        id: 'created_at',
        header: t('opsTargets.list.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        sortable: true,
        width: 140,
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
        width: 260,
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
        width: 180,
      },
      {
        id: 'country',
        header: t('opsTargets.list.columns.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 120,
      },
      {
        id: 'source',
        header: t('opsTargets.pending.source'),
        accessor: (row) => row.source?.name ?? t('opsTargets.pending.manual'),
        width: 200,
      },
    ];
    if (canReview) {
      out.push({
        id: 'actions',
        header: t('opsTargets.pending.columns.actions'),
        hideable: false,
        resizable: false,
        width: 230,
        cell: (row) => (
          <span className={local.rowActions}>
            <Button
              size="sm"
              variant="secondary"
              iconStart={<Check />}
              onPress={() => ask(row, 'approve')}
            >
              {t('opsTargets.review.approve')}
            </Button>
            <Button size="sm" variant="ghost" iconStart={<X />} onPress={() => ask(row, 'reject')}>
              {t('opsTargets.review.reject')}
            </Button>
            <Menu
              aria-label={t('opsTargets.detail.more')}
              trigger={
                <IconButton size="sm" label={t('opsTargets.detail.more')}>
                  <Ellipsis />
                </IconButton>
              }
              items={[
                { id: 'disable', label: t('opsTargets.review.disable'), danger: true },
                { id: 'opt_out', label: t('opsTargets.review.opt_out'), danger: true },
              ]}
              onAction={(id) => ask(row, id as ReviewAction)}
            />
          </span>
        ),
      });
    }
    return out;
  }, [t, canReview]);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'category',
        label: t('opsTargets.list.filters.category'),
        options: TARGET_CATEGORIES.map((category) => ({
          id: category,
          label: t(`state.targetCategory.${category}`),
        })),
      },
    ],
    [t],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.pending.title')}
        description={`${t('routes.pending.description')} ${t('opsTargets.pending.oldestFirst')}`}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
      />
      {canReview ? null : <Banner tone="info">{t('ops.kit.readOnly')}</Banner>}
      <DataTable
        {...table}
        aria-label={t('opsTargets.pending.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.targets.pending"
        selectable={canReview}
        selectedIds={selected}
        onSelectionChange={setSelected}
        bulkActions={
          canReview
            ? (ids) => (
                <Button
                  size="sm"
                  variant="secondary"
                  iconStart={<Check />}
                  onPress={() => {
                    const rows = list.rows.filter((row) => ids.includes(row.id));
                    if (rows.length > 0) setBulk(rows);
                  }}
                >
                  {t('opsTargets.review.approveSelected', { count: ids.length })}
                </Button>
              )
            : undefined
        }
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
        emptyTitle={t('opsTargets.pending.emptyTitle')}
        emptyDescription={
          filtered ? t('opsTargets.list.emptyFiltered') : t('opsTargets.pending.emptyText')
        }
      />
      <BulkApproveDialog
        targets={bulk}
        onClose={() => setBulk(null)}
        onDone={() => {
          setSelected([]);
          list.reload();
        }}
      />
      <ReviewDialog
        request={review}
        onClose={() => setReview(null)}
        onDone={() => {
          setReview(null);
          list.reload();
        }}
      />
    </>
  );
}
