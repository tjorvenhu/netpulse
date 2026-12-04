'use client';

import { useMemo } from 'react';

import type { TargetCategory } from '@netpulse/api-client';
import { DataTable, PageHeader, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

/** The categories of the contract (TargetCategory). They are fixed: no request needed. */
const CATEGORIES = [
  'dns_resolver',
  'dns_root',
  'dns_tld',
  'dns_authoritative',
  'cloud',
  'cdn',
  'ixp',
  'isp',
  'service',
  'anchor',
  'ntp',
  'reference',
  'test',
  'throughput',
] as const satisfies readonly TargetCategory[];

type Row = { key: TargetCategory };
const ROWS: Row[] = CATEGORIES.map((key) => ({ key }));

export function CategoriesView({ title, description }: { title: string; description: string }) {
  const t = useT();
  const columns = useMemo<DataTableColumn<Row>[]>(
    () => [
      { id: 'key', header: t('categories.key'), accessor: (row) => row.key, mono: true, sortable: true, width: 220 },
      {
        id: 'name',
        header: t('categories.name'),
        accessor: (row) => t(`state.targetCategory.${row.key}`),
        sortable: true,
      },
    ],
    [t],
  );

  return (
    <div className="np-page np-stack">
      <PageHeader title={title} description={description} />
      <DataTable
        aria-label={t('categories.tableLabel')}
        columns={columns}
        rows={ROWS}
        getRowId={(row) => row.key}
        hideToolbar
      />
    </div>
  );
}
