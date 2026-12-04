import type { Problem } from '@netpulse/api-client/types';
import type { Rect, VirtualizerOptions } from '@tanstack/react-virtual';
import type { ReactNode } from 'react';

export interface DataTableColumn<T> {
  id: string;
  /** Translated label of the column head. */
  header: string;
  /**
   * The value of a row in this column. Used for client-side sorting and, without `cell`, as the
   * cell text. `null`, `undefined` and `NaN` count as "no data" and sort last in both directions.
   */
  accessor?: (row: T) => unknown;
  cell?: (row: T) => ReactNode;
  /** `end` for numbers: right aligned, tabular figures. */
  align?: 'start' | 'end';
  /** Technical values (addresses, ASNs, prefixes, hashes, versions). */
  mono?: boolean;
  /** Pixels. Default 160. The last visible column takes the remaining width of the frame. */
  width?: number;
  /** Default 64. */
  minWidth?: number;
  /** Default 800. */
  maxWidth?: number;
  /** Default false. Client-side sorting needs `accessor`. */
  sortable?: boolean;
  /** Field name reported in `DataTableSort.id`. Defaults to `id`. */
  sortKey?: string;
  /** Default true. */
  hideable?: boolean;
  defaultHidden?: boolean;
  /** Default true. */
  resizable?: boolean;
}

export interface DataTableSort {
  /** The `sortKey` of the column, or its `id` when it has none. */
  id: string;
  desc: boolean;
}

/** The part of the virtualizer that a test or an unusual embedding may need to replace. */
export type DataTableVirtualizerOptions = Partial<
  Pick<
    VirtualizerOptions<HTMLDivElement, HTMLDivElement>,
    'observeElementRect' | 'observeElementOffset' | 'overscan' | 'initialOffset'
  >
> & { initialRect?: Rect };

export interface DataTableProps<T> {
  /**
   * Keep this array stable (module constant or useMemo). Rows are memoized on it, and a new
   * array on every render sorts and renders everything again.
   */
  columns: DataTableColumn<T>[];
  /** The loaded rows. Keep the array stable between changes too: no `data ?? []` in the JSX. */
  rows: T[];
  /** A stable id of the record, not its index: selection and focus follow it. */
  getRowId: (row: T) => string;
  'aria-label': string;

  sort?: DataTableSort | null;
  defaultSort?: DataTableSort | null;
  onSortChange?: (sort: DataTableSort | null) => void;
  /** true: the server sorts, the table only reports the change. */
  manualSorting?: boolean;

  selectable?: boolean;
  selectedIds?: string[];
  onSelectionChange?: (ids: string[]) => void;
  bulkActions?: (selectedIds: string[], clear: () => void) => ReactNode;

  columnVisibility?: Record<string, boolean>;
  onColumnVisibilityChange?: (visibility: Record<string, boolean>) => void;
  /** Persists visibility, widths and density in localStorage under this key. */
  storageKey?: string;

  dense?: boolean;
  defaultDense?: boolean;
  onDenseChange?: (dense: boolean) => void;

  /** Left side of the toolbar, usually a FilterBar. */
  toolbar?: ReactNode;
  /** Right side of the toolbar, before the row count. */
  toolbarEnd?: ReactNode;
  hideToolbar?: boolean;

  /** First load: skeleton rows instead of the body. */
  loading?: boolean;
  loadingMore?: boolean;
  error?: Problem | null;
  onRetry?: () => void;
  emptyTitle?: string;
  emptyDescription?: ReactNode;
  emptyAction?: ReactNode;

  /** Infinite loading: `onLoadMore` is called when the end of the loaded rows comes near. */
  hasMore?: boolean;
  onLoadMore?: () => void;
  /** Rows on the server, when known. Shown as "50 of 1,240 rows" and used for aria-rowcount. */
  totalRows?: number | null;

  /** Height of the scroll container. Default: as high as the content, at most 70vh. */
  height?: number | string;
  /** Makes the first visible data cell a link. */
  rowHref?: (row: T) => string | undefined;
  /** Enter on a focused row, double click. */
  onRowAction?: (row: T) => void;
  /** Shows a DemoTag in the toolbar: the rows come from the demo fixture provider. */
  demo?: boolean;
  /** Below the rows, inside the frame. Usually a Pagination. */
  footer?: ReactNode;
  className?: string;

  /**
   * Replaces how the virtualizer learns the size and scroll position of the scroll container.
   * jsdom has no layout: without this the table keeps its first-paint window of 30 rows.
   */
  virtualizerOptions?: DataTableVirtualizerOptions;
}
