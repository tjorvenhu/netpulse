'use client';

import { useMemo } from 'react';

import type { AchievementDefinition } from '@netpulse/api-client';
import { useSharedT } from '@netpulse/i18n/react';
import { DataTable, Distinction, Tag, useAchievementName, Value, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';

export type CatalogEntry = AchievementDefinition & { holders?: number };

export interface AchievementsViewProps {
  catalog: CatalogEntry[];
  demo?: boolean | undefined;
}

/** The catalog of distinctions with criteria, grades and holders. */
export function AchievementsView({ catalog, demo }: AchievementsViewProps) {
  const t = useT();
  const shared = useSharedT();
  const name = useAchievementName();

  const columns = useMemo<DataTableColumn<CatalogEntry>[]>(
    () => [
      {
        id: 'name',
        header: t('community.achievements.distinction'),
        accessor: (row) => name(row.key, row.name),
        cell: (row) => (
          <Distinction
            name={name(row.key, row.name)}
            category={row.category}
            limited={row.limited}
            size="sm"
          />
        ),
        sortable: true,
        width: 240,
      },
      {
        id: 'category',
        header: t('community.achievements.category'),
        accessor: (row) => shared.dynamic(`state.achievementCategory.${row.category}`, undefined, row.category),
        sortable: true,
        width: 150,
      },
      { id: 'criteria', header: t('community.achievements.criteria'), accessor: (row) => row.criteria, width: 380 },
      { id: 'grades', header: t('community.achievements.grades'), accessor: (row) => row.grades, align: 'end', sortable: true, width: 90 },
      {
        id: 'limited',
        header: t('community.achievements.limited'),
        accessor: (row) => (row.limited ? 1 : 0),
        cell: (row) =>
          row.limited ? (
            <Tag tone="accent">{t('community.achievements.limitedYes')}</Tag>
          ) : (
            <span className={styles.quiet}>{t('community.achievements.limitedNo')}</span>
          ),
        sortable: true,
        width: 110,
      },
      {
        id: 'holders',
        header: t('community.achievements.holders'),
        accessor: (row) => row.holders ?? null,
        cell: (row) => <Value value={row.holders ?? null} unit="integer" />,
        align: 'end',
        sortable: true,
        width: 100,
      },
      {
        id: 'share',
        header: t('community.achievements.share'),
        accessor: (row) => row.held_by_share,
        cell: (row) => <Value value={row.held_by_share} unit="ratio" />,
        align: 'end',
        sortable: true,
        width: 200,
      },
    ],
    [t, shared, name],
  );

  return (
    <DataTable
      columns={columns}
      rows={catalog}
      getRowId={(row) => row.key}
      aria-label={t('community.achievements.tableLabel')}
      storageKey="admin.achievements"
      emptyTitle={t('community.achievements.empty')}
      totalRows={catalog.length}
      demo={demo}
    />
  );
}
