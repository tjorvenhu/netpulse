'use client';

import { useMemo } from 'react';

import { useFormatters } from '@netpulse/i18n/react';
import { DataTable, DefinitionList, Section, type DataTableColumn, type DefinitionItem } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import {
  fieldLabel,
  getPath,
  isMonoField,
  isNumericField,
  renderField,
  sortValue,
  type FieldContext,
} from './cells';
import styles from './records.module.css';
import type { RecordRow } from './sources';

function isRecord(value: unknown): value is RecordRow {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isTable(value: unknown): value is RecordRow[] {
  return Array.isArray(value) && value.length > 0 && value.every(isRecord);
}

function definitionItems(data: RecordRow, prefix: string, ctx: FieldContext): DefinitionItem[] {
  return Object.entries(data)
    .filter(([, value]) => !isTable(value) && !isRecord(value))
    .map(([key, value]) => {
      const path = prefix ? `${prefix}.${key}` : key;
      return { id: path, term: fieldLabel(path, ctx.t), value: renderField(path, value, data, ctx) };
    });
}

/**
 * One object of the API, rendered without a typed view: plain fields as a definition list,
 * nested objects as their own sections, lists of objects as tables.
 */
export function RecordDocument({ data }: { data: RecordRow }) {
  const t = useT();
  const fmt = useFormatters();
  const ctx: FieldContext = { t, fmt };

  const plain = definitionItems(data, '', ctx);
  const groups = Object.entries(data).filter((entry): entry is [string, RecordRow] => isRecord(entry[1]));
  const tables = Object.entries(data).filter((entry): entry is [string, RecordRow[]] => isTable(entry[1]));

  return (
    <div className={styles.document}>
      <div className={styles.columns}>
        {plain.length > 0 ? <DefinitionList variant="rows" items={plain} /> : null}
        {groups.map(([key, value]) => (
          <Section key={key} title={fieldLabel(key, t)} level={2}>
            <DefinitionList variant="rows" items={definitionItems(value, key, ctx)} />
            {Object.entries(value)
              .filter((entry): entry is [string, RecordRow[]] => isTable(entry[1]))
              .map(([inner, rows]) => (
                <DocumentTable key={inner} title={fieldLabel(inner, t)} rows={rows} />
              ))}
          </Section>
        ))}
      </div>
      {tables.map(([key, rows]) => (
        <Section key={key} title={fieldLabel(key, t)} count={rows.length} level={2}>
          <DocumentTable title={fieldLabel(key, t)} rows={rows} />
        </Section>
      ))}
    </div>
  );
}

function DocumentTable({ title, rows }: { title: string; rows: RecordRow[] }) {
  const t = useT();
  const fmt = useFormatters();
  const first = rows[0];

  const columns = useMemo<DataTableColumn<RecordRow>[]>(() => {
    const ctx: FieldContext = { t, fmt };
    if (!first) return [];
    return Object.keys(first).map((path) => {
      const numeric = isNumericField(path, getPath(first, path));
      return {
        id: path,
        header: fieldLabel(path, t),
        accessor: (row: RecordRow) => sortValue(getPath(row, path)),
        cell: (row: RecordRow) => renderField(path, getPath(row, path), row, ctx),
        ...(numeric ? { align: 'end' as const } : {}),
        ...(isMonoField(path) ? { mono: true } : {}),
        sortable: true,
        width: numeric ? 130 : 180,
      };
    });
  }, [first, t, fmt]);

  return (
    <DataTable
      aria-label={title}
      columns={columns}
      rows={rows}
      getRowId={(row) => String(row.id ?? row.key ?? row.name ?? JSON.stringify(row))}
      hideToolbar
    />
  );
}
