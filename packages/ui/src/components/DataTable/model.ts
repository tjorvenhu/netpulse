import {
  columnResizingFeature,
  columnSizingFeature,
  columnVisibilityFeature,
  createSortedRowModel,
  rowSelectionFeature,
  rowSortingFeature,
  tableFeatures,
  type ColumnDef,
  type Row,
  type RowData,
} from '@tanstack/react-table';

import type { DataTableColumn, DataTableSort } from './types';

/** Row heights in px. They mirror --np-row-height and --np-row-height-dense: the virtualizer needs numbers. */
export const ROW_HEIGHT = 36;
export const ROW_HEIGHT_DENSE = 30;
export const HEAD_HEIGHT = 32;
export const SELECT_WIDTH = 36;

export const DEFAULT_WIDTH = 160;
export const DEFAULT_MIN_WIDTH = 64;
export const DEFAULT_MAX_WIDTH = 800;

/** Rows in the first paint, before the scroll container has been measured (and on the server). */
export const FIRST_PAINT_ROWS = 30;
export const OVERSCAN = 12;
/** onLoadMore fires when this many rows or fewer remain below the visible window. */
export const LOAD_MORE_THRESHOLD = 20;

export const features = tableFeatures({
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  columnVisibilityFeature,
  columnSizingFeature,
  columnResizingFeature,
  rowSelectionFeature,
});

export type Features = typeof features;
/** TanStack Table wants rows to be objects. The public API does not constrain T, so the table works on this. */
export type AnyRow = RowData;
export type TableRow = Row<Features, AnyRow>;

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

function rank(value: unknown): number {
  if (typeof value === 'number' || typeof value === 'bigint') return 0;
  if (value instanceof Date) return 1;
  if (typeof value === 'boolean') return 2;
  return 3;
}

/** Ascending comparison of two accessor values. "No data" never reaches it (see sortUndefined). */
export function compareValues(a: unknown, b: unknown): number {
  if (a === b) return 0;
  const rankA = rank(a);
  const rankB = rank(b);
  if (rankA !== rankB) return rankA - rankB;
  switch (rankA) {
    case 0:
      return (a as number) < (b as number) ? -1 : (a as number) > (b as number) ? 1 : 0;
    case 1:
      return (a as Date).getTime() - (b as Date).getTime();
    case 2:
      return Number(a) - Number(b);
    default:
      return collator.compare(String(a), String(b));
  }
}

function isMissing(value: unknown): boolean {
  if (value === null || value === undefined) return true;
  if (typeof value === 'number') return Number.isNaN(value);
  if (value instanceof Date) return Number.isNaN(value.getTime());
  return false;
}

function sortRows(rowA: TableRow, rowB: TableRow, columnId: string): number {
  return compareValues(rowA.getValue(columnId), rowB.getValue(columnId));
}

export function toColumnDefs<T>(
  columns: DataTableColumn<T>[],
  manualSorting: boolean,
): ColumnDef<Features, AnyRow>[] {
  return columns.map((column) => {
    const { accessor } = column;
    return {
      id: column.id,
      header: column.header,
      // "No data" becomes undefined, which the sorted row model keeps at the end in both directions.
      accessorFn: (row: AnyRow) => {
        const value = accessor?.(row as T);
        return isMissing(value) ? undefined : value;
      },
      enableSorting: Boolean(column.sortable) && (manualSorting || accessor !== undefined),
      sortFn: sortRows,
      sortUndefined: 'last',
      enableHiding: column.hideable ?? true,
      enableResizing: column.resizable ?? true,
      size: column.width ?? DEFAULT_WIDTH,
      minSize: column.minWidth ?? DEFAULT_MIN_WIDTH,
      maxSize: column.maxWidth ?? DEFAULT_MAX_WIDTH,
    };
  });
}

/** The column a sort refers to: by `sortKey` first, then by id. */
export function findSortColumn<T>(
  columns: DataTableColumn<T>[],
  sort: DataTableSort | null,
): DataTableColumn<T> | undefined {
  if (!sort) return undefined;
  return (
    columns.find((column) => column.sortKey === sort.id) ??
    columns.find((column) => column.id === sort.id)
  );
}

/** Visibility of every column: the defaults of the columns, overlaid with the chosen state. */
export function resolveVisibility<T>(
  columns: DataTableColumn<T>[],
  chosen: Record<string, boolean> | undefined,
): Record<string, boolean> {
  const out: Record<string, boolean> = {};
  for (const column of columns) {
    const hideable = column.hideable ?? true;
    out[column.id] = hideable ? (chosen?.[column.id] ?? !column.defaultHidden) : true;
  }
  return out;
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}
