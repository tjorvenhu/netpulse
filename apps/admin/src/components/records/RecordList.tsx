'use client';

import { useMemo, useState } from 'react';

import type { AdminStreamEvent, Envelope } from '@netpulse/api-client';
import { useListTable, useStream } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, FilterBar, PulseMark, type DataTableColumn } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import {
  fieldLabel,
  getPath,
  isMonoField,
  isNumericField,
  labelKey,
  renderField,
  sortValue,
  type FieldContext,
} from './cells';
import styles from './records.module.css';
import { listSource, rowId, type RecordRow } from './sources';

const NO_FILTERS = {};
/** Without typed columns, the first fields are visible and the rest wait in the column picker. */
const VISIBLE_DERIVED = 9;
const LIVE_LIMIT = 200;

export interface RecordListProps {
  /** Translated title of the page, the accessible name of the table. */
  title: string;
  /** Key of LIST_SOURCES. */
  source: string;
  initial: Envelope<RecordRow[]> | undefined;
  /** Field paths. Without them the columns follow the fields of the rows. */
  columns?: readonly string[] | undefined;
  search: boolean;
  /** Prepends measurements from the admin stream. */
  live: boolean;
}

/** Field paths of a row: scalar fields first, objects after them. */
function derivePaths(row: RecordRow | undefined): string[] {
  if (!row) return [];
  const keys = Object.keys(row).filter((key) => key !== 'id');
  const scalar = keys.filter((key) => typeof row[key] !== 'object' || row[key] === null);
  const nested = keys.filter((key) => typeof row[key] === 'object' && row[key] !== null);
  return [...scalar, ...nested];
}

/** A cursor list of the API in a DataTable, with columns from the route table or the rows. */
export function RecordList({ title, source: sourceId, initial, columns, search, live }: RecordListProps) {
  const t = useT();
  const fmt = useFormatters();
  const [q, setQ] = useState('');
  const [arrived, setArrived] = useState<RecordRow[]>([]);
  const source = listSource(sourceId);
  const paged = source.paged ?? true;

  const { table } = useListTable(
    `admin/records/${sourceId}`,
    (api, request, signal) =>
      source.fetch(api, paged ? { ...request, ...(q ? { q } : {}) } : {}, { signal }),
    { initial, params: { q } },
  );

  useStream(
    'admin',
    (event: AdminStreamEvent) => {
      if (event.event !== 'measurement') return;
      const row = event.data as unknown as RecordRow;
      setArrived((previous) => [row, ...previous].slice(0, LIVE_LIMIT));
    },
    { enabled: live },
  );

  const rows = useMemo(() => {
    if (arrived.length === 0) return table.rows;
    const seen = new Set(arrived.map(rowId));
    return [...arrived, ...table.rows.filter((row) => !seen.has(rowId(row)))];
  }, [arrived, table.rows]);

  const sample = table.rows[0];
  const derived = columns === undefined;
  // The column set changes only when the fields of the rows change, not with every page.
  const signature = derived ? derivePaths(sample).join(',') : columns.join(',');
  const sampleTypes = sample
    ? signature
        .split(',')
        .map((path) => typeof getPath(sample, path))
        .join(',')
    : '';

  const tableColumns = useMemo<DataTableColumn<RecordRow>[]>(() => {
    const ctx: FieldContext = { t, fmt };
    const paths = signature === '' ? [] : signature.split(',');
    const types = sampleTypes.split(',');
    return paths.map((path, index) => {
      const key = labelKey(path);
      const numeric = types[index] === 'number' && isNumericField(path.split('.').pop() ?? path, 0);
      return {
        id: path,
        header: fieldLabel(path, t),
        accessor: (row: RecordRow) => sortValue(getPath(row, path)),
        cell: (row: RecordRow) => renderField(path, getPath(row, path), row, ctx),
        ...(numeric ? { align: 'end' as const } : {}),
        ...(isMonoField(key) ? { mono: true } : {}),
        sortable: paged && !path.includes('.'),
        width: numeric ? 130 : 180,
        ...(derived && index >= VISIBLE_DERIVED ? { defaultHidden: true } : {}),
      };
    });
  }, [signature, sampleTypes, t, fmt, paged, derived]);

  return (
    <DataTable
      {...table}
      rows={rows}
      aria-label={t('records.tableLabel', { title })}
      columns={tableColumns}
      getRowId={rowId}
      storageKey={`admin.records.${sourceId}`}
      {...(search
        ? {
            toolbar: (
              <FilterBar
                filters={[]}
                value={NO_FILTERS}
                onChange={() => {}}
                search={q}
                onSearchChange={setQ}
                searchPlaceholder={t('records.search')}
              />
            ),
          }
        : {})}
      {...(live
        ? {
            toolbarEnd: (
              <span className={styles.live} title={t('records.liveHint')}>
                <PulseMark size={14} />
                {t('records.live')}
                <span className="np-visually-hidden">{t('records.liveHint')}</span>
              </span>
            ),
          }
        : {})}
      emptyTitle={t('records.emptyTitle')}
      emptyDescription={q ? t('ui.empty.filtered') : t('records.emptyText')}
      {...(derived ? { footer: <p className={styles.note}>{t('records.generic')}</p> } : {})}
    />
  );
}
