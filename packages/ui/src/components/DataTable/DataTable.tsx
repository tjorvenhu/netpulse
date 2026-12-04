'use client';

import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import {
  functionalUpdate,
  useTable,
  type RowSelectionState,
  type SortingState,
} from '@tanstack/react-table';
import {
  defaultRangeExtractor,
  observeElementRect,
  useVirtualizer,
  type Range,
  type Rect,
  type Virtualizer,
} from '@tanstack/react-virtual';
import { Columns3, Rows3, Rows4 } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type FocusEvent,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';

import { cx } from '../../utils/cx';
import { Button } from '../Button/Button';
import { Checkbox } from '../Checkbox/Checkbox';
import { DemoTag } from '../Demo/DemoTag';
import { IconButton } from '../IconButton/IconButton';
import { Popover } from '../Popover/Popover';
import { Skeleton } from '../Skeleton/Skeleton';
import { EmptyState } from '../States/EmptyState';
import { ErrorState } from '../States/ErrorState';
import { Tooltip } from '../Tooltip/Tooltip';
import styles from './DataTable.module.css';
import { HeadCell } from './DataTableHead';
import {
  cellClass,
  cellStyle,
  columnWidthVar,
  DataTableRow,
  type VisibleColumn,
} from './DataTableRow';
import {
  clamp,
  DEFAULT_MAX_WIDTH,
  DEFAULT_MIN_WIDTH,
  DEFAULT_WIDTH,
  features,
  findSortColumn,
  FIRST_PAINT_ROWS,
  HEAD_HEIGHT,
  LOAD_MORE_THRESHOLD,
  OVERSCAN,
  resolveVisibility,
  ROW_HEIGHT,
  ROW_HEIGHT_DENSE,
  SELECT_WIDTH,
  toColumnDefs,
  type AnyRow,
  type Features,
} from './model';
import { useStoredTableState } from './storage';
import type { DataTableProps, DataTableSort } from './types';
import { useStableCallback } from './useStableCallback';

const NO_IDS: string[] = [];
const NO_SIZING: Record<string, number> = {};
const SKELETON_ROWS = 10;
const SKELETON_WIDTHS = ['62%', '44%', '78%', '36%', '55%'];
/** Controls inside a row keep their own double click and Enter. */
const INTERACTIVE = 'a, button, input, label, select, textarea, [role="checkbox"], [role="button"]';

const isRangeEvent = (event: unknown): boolean =>
  typeof event === 'object' && event !== null && (event as { shiftKey?: unknown }).shiftKey === true;

/**
 * A container without layout reports a height of 0: jsdom always, a browser while the table sits
 * in a hidden tab or panel. The virtualizer would then render no rows at all. Keeping the last
 * known size (at first the first-paint window) is the better answer in both cases.
 */
function observeRect(
  instance: Virtualizer<HTMLDivElement, HTMLDivElement>,
  callback: (rect: Rect) => void,
): void | (() => void) {
  return observeElementRect(instance, (rect) => {
    if (rect.height > 0) callback(rect);
  });
}

/**
 * The table of the operations center and of the public lists: virtualized rows, sticky head,
 * sorting, selection with bulk actions, column picker, resizable columns, density.
 *
 * It is a grid (`role="grid"`): the rows take the keyboard focus. Arrow keys, Home, End, Page
 * Up and Page Down move it, Space selects, Enter runs the row action or follows the row link.
 */
export function DataTable<T>({
  columns,
  rows,
  getRowId,
  'aria-label': ariaLabel,
  sort: sortProp,
  defaultSort,
  onSortChange,
  manualSorting = false,
  selectable = false,
  selectedIds: selectedProp,
  onSelectionChange,
  bulkActions,
  columnVisibility: visibilityProp,
  onColumnVisibilityChange,
  storageKey,
  dense: denseProp,
  defaultDense,
  onDenseChange,
  toolbar,
  toolbarEnd,
  hideToolbar = false,
  loading = false,
  loadingMore = false,
  error,
  onRetry,
  emptyTitle,
  emptyDescription,
  emptyAction,
  hasMore = false,
  onLoadMore,
  totalRows,
  height,
  rowHref,
  onRowAction,
  demo = false,
  footer,
  className,
  virtualizerOptions,
}: DataTableProps<T>) {
  const t = useSharedT();
  const fmt = useFormatters();

  // View state: density, visibility, widths.

  const [stored, updateStored] = useStoredTableState(storageKey);
  const dense = denseProp ?? stored.dense ?? defaultDense ?? false;
  const rowHeight = dense ? ROW_HEIGHT_DENSE : ROW_HEIGHT;
  const columnSizing = stored.sizing ?? NO_SIZING;
  const visibility = useMemo(
    () => resolveVisibility(columns, visibilityProp ?? stored.visibility),
    [columns, visibilityProp, stored.visibility],
  );

  const setVisibility = (next: Record<string, boolean>) => {
    const resolved = resolveVisibility(columns, next);
    if (visibilityProp === undefined) {
      // Only what differs from the defaults is kept, so a later change of a default still arrives.
      const defaults = resolveVisibility(columns, undefined);
      const chosen: Record<string, boolean> = {};
      for (const [id, visible] of Object.entries(resolved)) {
        if (visible !== defaults[id]) chosen[id] = visible;
      }
      updateStored((previous) => ({ ...previous, visibility: chosen }));
    }
    onColumnVisibilityChange?.(resolved);
  };

  const setDense = (next: boolean) => {
    if (denseProp === undefined) updateStored((previous) => ({ ...previous, dense: next }));
    onDenseChange?.(next);
  };

  const resetColumns = () => {
    // Visibility and widths go back to the defaults of the columns. The density stays.
    updateStored((previous) => (previous.dense === undefined ? {} : { dense: previous.dense }));
    onColumnVisibilityChange?.(resolveVisibility(columns, undefined));
  };

  // Sorting: one column at a time.

  const [innerSort, setInnerSort] = useState<DataTableSort | null>(defaultSort ?? null);
  const sort = sortProp !== undefined ? sortProp : innerSort;
  const sorting = useMemo<SortingState>(() => {
    const column = findSortColumn(columns, sort);
    return column && sort ? [{ id: column.id, desc: sort.desc }] : [];
  }, [columns, sort]);

  // Selection.

  const [innerSelected, setInnerSelected] = useState<string[]>(NO_IDS);
  const selectedIds = selectable ? (selectedProp ?? innerSelected) : NO_IDS;
  const rowSelection = useMemo<RowSelectionState>(() => {
    const out: RowSelectionState = {};
    for (const id of selectedIds) out[id] = true;
    return out;
  }, [selectedIds]);

  const setSelection = (ids: string[]) => {
    if (selectedProp === undefined) setInnerSelected(ids);
    onSelectionChange?.(ids);
  };
  const clearSelection = () => setSelection([]);

  // The table model.

  const columnDefs = useMemo(() => toColumnDefs(columns, manualSorting), [columns, manualSorting]);

  const table = useTable<Features, AnyRow>({
    features,
    columns: columnDefs,
    data: rows as AnyRow[],
    getRowId: (row) => getRowId(row as T),
    state: { sorting, columnVisibility: visibility, columnSizing, rowSelection },
    onSortingChange: (updater) => {
      const next = functionalUpdate(updater, sorting)[0];
      const column = next ? columns.find((candidate) => candidate.id === next.id) : undefined;
      const value = next && column ? { id: column.sortKey ?? column.id, desc: next.desc } : null;
      if (sortProp === undefined) setInnerSort(value);
      onSortChange?.(value);
    },
    onColumnVisibilityChange: (updater) => setVisibility(functionalUpdate(updater, visibility)),
    onColumnSizingChange: (updater) =>
      updateStored((previous) => ({
        ...previous,
        sizing: functionalUpdate(updater, previous.sizing ?? NO_SIZING),
      })),
    onRowSelectionChange: (updater) => setSelection(Object.keys(functionalUpdate(updater, rowSelection))),
    manualSorting,
    enableMultiSort: false,
    enableSortingRemoval: true,
    sortDescFirst: false,
    columnResizeMode: 'onChange',
    enableRowSelection: selectable,
    isRowRangeSelectionEvent: isRangeEvent,
  });

  const tableRows = table.getRowModel().rows;
  const rowCount = loading ? 0 : tableRows.length;
  const resizingColumn = table.state.columnResizing.isResizingColumn;

  const visibleColumns = useMemo(() => {
    const out: VisibleColumn<T>[] = [];
    columns.forEach((source, index) => {
      if (visibility[source.id] !== false) out.push({ source, index, last: false });
    });
    const last = out[out.length - 1];
    if (last) last.last = true;
    return out;
  }, [columns, visibility]);

  const canvasStyle: Record<string, string | number> = {
    minWidth: table.getTotalSize() + (selectable ? SELECT_WIDTH : 0),
  };
  for (const column of visibleColumns) {
    const size = table.getColumn(column.source.id)?.getSize() ?? DEFAULT_WIDTH;
    canvasStyle[columnWidthVar(column.index)] = `${size}px`;
  }

  const allSelected = useMemo(
    () => selectable && tableRows.length > 0 && tableRows.every((row) => rowSelection[row.id] === true),
    [selectable, tableRows, rowSelection],
  );
  const selectedCount = selectedIds.length;

  // Virtual rows.

  const [scrollElement, setScrollElement] = useState<HTMLDivElement | null>(null);
  const [focusedIndex, setFocusedIndex] = useState(0);
  const activeIndex = rowCount === 0 ? -1 : Math.min(focusedIndex, rowCount - 1);
  const focusPending = useRef(false);
  /** True while a Tab key press is being handled, anywhere on the page. */
  const tabbing = useRef(false);
  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Tab') return;
      tabbing.current = true;
      setTimeout(() => {
        tabbing.current = false;
      }, 0);
    };
    document.addEventListener('keydown', onKeyDown, true);
    return () => document.removeEventListener('keydown', onKeyDown, true);
  }, []);

  // The row with the keyboard focus stays mounted when it scrolls out of the window, otherwise
  // the focus would fall back to the page.
  const rangeExtractor = useCallback(
    (range: Range) => {
      const indexes = defaultRangeExtractor(range);
      if (activeIndex < 0 || activeIndex >= range.count) return indexes;
      const first = indexes[0];
      const last = indexes[indexes.length - 1];
      if (first !== undefined && activeIndex < first) return [activeIndex, ...indexes];
      if (last !== undefined && activeIndex > last) return [...indexes, activeIndex];
      return indexes;
    },
    [activeIndex],
  );

  // The rule reports that the React Compiler skips this component. Nothing here depends on it:
  // the rows are memoized by hand (DataTableRow).
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer<HTMLDivElement, HTMLDivElement>({
    count: rowCount,
    getScrollElement: () => scrollElement,
    estimateSize: () => rowHeight,
    overscan: OVERSCAN,
    // The sticky head lies inside the scroll container, above the rows.
    scrollMargin: HEAD_HEIGHT,
    scrollPaddingStart: HEAD_HEIGHT,
    initialRect: { width: 0, height: HEAD_HEIGHT + FIRST_PAINT_ROWS * rowHeight },
    observeElementRect: observeRect,
    rangeExtractor,
    ...virtualizerOptions,
  });

  // The virtualizer caches positions. A new row height needs a new layout.
  const laidOutHeight = useRef(rowHeight);
  useLayoutEffect(() => {
    if (laidOutHeight.current === rowHeight) return;
    laidOutHeight.current = rowHeight;
    virtualizer.measure();
  }, [rowHeight, virtualizer]);

  const virtualItems = virtualizer.getVirtualItems();
  const lastVisibleIndex = virtualizer.range?.endIndex ?? -1;

  // Infinite loading: ask once per loaded length. A failed request is retried with "Load more".
  const requestedAt = useRef(-1);
  const requestMore = useEffectEvent(() => onLoadMore?.());
  useEffect(() => {
    if (!hasMore || loading || loadingMore || error || rowCount === 0) return;
    if (lastVisibleIndex < rowCount - 1 - LOAD_MORE_THRESHOLD) return;
    if (requestedAt.current === rowCount) return;
    requestedAt.current = rowCount;
    requestMore();
  }, [hasMore, loading, loadingMore, error, rowCount, lastVisibleIndex]);

  useEffect(() => {
    if (!focusPending.current) return;
    focusPending.current = false;
    scrollElement
      ?.querySelector<HTMLElement>(`[role="row"][data-index="${activeIndex}"]`)
      ?.focus({ preventScroll: true });
  }, [activeIndex, scrollElement]);

  // Interaction.

  const toggleRow = useStableCallback((rowId: string, selected: boolean, range: boolean) => {
    const row = table.getRowModel().rowsById[rowId];
    row?.getToggleSelectedHandler()({ target: { checked: selected }, shiftKey: range });
  });

  const moveFocus = (index: number) => {
    const next = clamp(index, 0, rowCount - 1);
    if (next !== activeIndex) {
      focusPending.current = true;
      setFocusedIndex(next);
    }
    virtualizer.scrollToIndex(next, { align: 'auto' });
  };

  const runRowAction = (index: number, element: HTMLElement) => {
    const row = tableRows[index];
    if (!row) return;
    if (onRowAction) onRowAction(row.original as T);
    else element.querySelector<HTMLAnchorElement>('a[data-row-link]')?.click();
  };

  const onGridKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const target = event.target as HTMLElement;
    if (event.key === 'Tab') {
      // The rows are one tab stop, as in every grid: Tab leaves the current row for what comes
      // after the table, not for the checkbox of the next row. The other rows are taken out of
      // the tab order for the moment in which the browser picks the next element.
      const grid = event.currentTarget;
      const current =
        target.closest('[role="row"][data-index]') ??
        grid.querySelector(`[role="row"][data-index="${activeIndex}"]`);
      const skipped: HTMLElement[] = [];
      for (const row of grid.querySelectorAll<HTMLElement>('[role="row"][data-index]')) {
        if (row !== current && !row.inert) {
          row.inert = true;
          skipped.push(row);
        }
      }
      // Restored as soon as the focus has moved. The timer covers a Tab that leaves the page.
      const restore = () => {
        document.removeEventListener('focusin', restore, true);
        for (const row of skipped) row.inert = false;
      };
      document.addEventListener('focusin', restore, true);
      setTimeout(restore, 0);
      return;
    }
    // Keys pressed inside a cell (checkbox, link, button) belong to that control.
    if (target.getAttribute('role') !== 'row' || target.dataset.index === undefined) return;
    const index = Number(target.dataset.index);
    const visibleHeight = (virtualizer.scrollRect?.height ?? 0) - HEAD_HEIGHT;
    const page = Math.max(1, Math.floor(visibleHeight / rowHeight) - 1);
    switch (event.key) {
      case 'ArrowDown':
        moveFocus(index + 1);
        break;
      case 'ArrowUp':
        moveFocus(index - 1);
        break;
      case 'Home':
        moveFocus(0);
        break;
      case 'End':
        moveFocus(rowCount - 1);
        break;
      case 'PageDown':
        moveFocus(index + page);
        break;
      case 'PageUp':
        moveFocus(index - page);
        break;
      case ' ': {
        if (!selectable) return;
        const row = tableRows[index];
        if (row) toggleRow(row.id, rowSelection[row.id] !== true, event.shiftKey);
        break;
      }
      case 'Enter':
        runRowAction(index, target);
        break;
      case 'a':
      case 'A':
        if (!selectable || !(event.ctrlKey || event.metaKey)) return;
        table.toggleAllRowsSelected(true);
        break;
      default:
        return;
    }
    event.preventDefault();
  };

  const onGridFocus = (event: FocusEvent<HTMLDivElement>) => {
    const grid = event.currentTarget;
    const row = (event.target as HTMLElement).closest<HTMLElement>('[role="row"][data-index]');
    if (!row) return;
    const index = Number(row.dataset.index);
    // Shift+Tab from below the table reaches the last row in the DOM first. The table has one
    // current row, so the focus goes there. A click, a script or a screen reader may focus any row.
    const from = event.relatedTarget;
    const entered = !(from instanceof Node) || !grid.contains(from);
    if (entered && tabbing.current && index !== activeIndex) {
      const current = grid.querySelector<HTMLElement>(`[role="row"][data-index="${activeIndex}"]`);
      if (current) {
        virtualizer.scrollToIndex(activeIndex, { align: 'auto' });
        current.focus({ preventScroll: true });
        return;
      }
    }
    setFocusedIndex(index);
  };

  const onGridDoubleClick = (event: MouseEvent<HTMLDivElement>) => {
    if (!onRowAction) return;
    const target = event.target as HTMLElement;
    if (target.closest(INTERACTIVE)) return;
    const row = target.closest<HTMLElement>('[role="row"][data-index]');
    if (row) runRowAction(Number(row.dataset.index), row);
  };

  // What to show.

  const showError = !loading && error != null;
  const showEmpty = !loading && !showError && tableRows.length === 0;
  const showRows = rowCount > 0;
  const bulkActive = selectable && selectedCount > 0;

  const countText =
    totalRows != null && totalRows !== tableRows.length
      ? t('table.rowsOfTotal', { shown: fmt.integer(tableRows.length), total: fmt.integer(totalRows) })
      : t('table.rows', { count: tableRows.length });

  const ariaRowCount = totalRows != null ? totalRows + 1 : hasMore ? -1 : rowCount + 1;
  const hideableColumns = columns.filter((column) => column.hideable ?? true);
  const sortedColumnId = sorting[0]?.id;
  const selectLabel = t('table.selectRow');
  const noDataLabel = t('ui.noData');

  const viewportStyle: CSSProperties | undefined = height !== undefined ? { height } : undefined;

  return (
    <div
      className={cx(styles.frame, className)}
      data-dense={dense || undefined}
      data-resizing={resizingColumn ? '' : undefined}
    >
      {bulkActive ? (
        <div className={styles.bulkBar} role="group" aria-label={t('table.bulkActions')}>
          <span className={styles.bulkCount} role="status">
            {t('table.selected', { count: selectedCount })}
          </span>
          <div className={styles.bulkActions}>{bulkActions?.(selectedIds, clearSelection)}</div>
          <Button variant="ghost" size="sm" onPress={clearSelection}>
            {t('table.clearSelection')}
          </Button>
        </div>
      ) : null}
      {hideToolbar ? null : (
        // Hidden, not unmounted, while the bulk bar shows: a FilterBar keeps what was typed.
        <div className={styles.toolbar} hidden={bulkActive}>
          <div className={styles.toolbarStart}>{toolbar}</div>
          <div className={styles.toolbarEnd}>
            {toolbarEnd}
            {demo ? <DemoTag /> : null}
            {loading ? null : <span className={styles.count}>{countText}</span>}
            <Tooltip content={t('table.density')}>
              <IconButton
                label={t('table.denseRows')}
                size="sm"
                aria-pressed={dense}
                active={dense}
                onPress={() => setDense(!dense)}
              >
                {dense ? <Rows4 /> : <Rows3 />}
              </IconButton>
            </Tooltip>
            {hideableColumns.length > 0 ? (
              <Popover
                aria-label={t('table.columnsHint')}
                placement="bottom end"
                trigger={
                  <Button variant="ghost" size="sm" iconStart={<Columns3 />}>
                    {t('table.columns')}
                  </Button>
                }
              >
                <div className={styles.picker}>
                  <p className={styles.pickerTitle}>{t('table.columnsHint')}</p>
                  <div className={styles.pickerList}>
                    {hideableColumns.map((column) => {
                      const visible = visibility[column.id] !== false;
                      return (
                        <Checkbox
                          key={column.id}
                          size="sm"
                          isSelected={visible}
                          // The last visible column stays: a table without columns shows nothing.
                          isDisabled={visible && visibleColumns.length === 1}
                          onChange={(next) => setVisibility({ ...visibility, [column.id]: next })}
                        >
                          {column.header}
                        </Checkbox>
                      );
                    })}
                  </div>
                  <div className={styles.pickerFooter}>
                    <Button variant="ghost" size="sm" onPress={resetColumns}>
                      {t('table.resetColumns')}
                    </Button>
                  </div>
                </div>
              </Popover>
            ) : null}
          </div>
        </div>
      )}

      <div className={styles.viewport} style={viewportStyle} data-sized={height !== undefined ? '' : undefined}>
        <div
          ref={setScrollElement}
          role="grid"
          tabIndex={-1}
          aria-label={ariaLabel}
          aria-rowcount={ariaRowCount}
          aria-colcount={visibleColumns.length + (selectable ? 1 : 0)}
          aria-multiselectable={selectable || undefined}
          aria-busy={loading || loadingMore || undefined}
          className={styles.scroller}
          data-static={showRows ? undefined : ''}
          onKeyDown={onGridKeyDown}
          onFocus={onGridFocus}
          onDoubleClick={onGridDoubleClick}
        >
          <div className={styles.canvas} style={canvasStyle as CSSProperties}>
            <div role="rowgroup" className={styles.head}>
              <div role="row" aria-rowindex={1} className={styles.headRow}>
                {selectable ? (
                  <div role="columnheader" className={styles.selectCell}>
                    <Checkbox
                      size="sm"
                      aria-label={t('table.selectAll')}
                      isSelected={allSelected}
                      isIndeterminate={!allSelected && selectedCount > 0}
                      isDisabled={rowCount === 0}
                      onChange={(next) => {
                        if (next) table.toggleAllRowsSelected(true);
                        else clearSelection();
                      }}
                    />
                  </div>
                ) : null}
                {visibleColumns.map((column) => {
                  const { source } = column;
                  const model = table.getColumn(source.id);
                  const header = table.getFlatHeaders().find((candidate) => candidate.column.id === source.id);
                  const minSize = source.minWidth ?? DEFAULT_MIN_WIDTH;
                  const maxSize = source.maxWidth ?? DEFAULT_MAX_WIDTH;
                  return (
                    <HeadCell
                      key={source.id}
                      column={column}
                      canSort={model?.getCanSort() ?? false}
                      sorted={sortedColumnId === source.id ? (sorting[0]?.desc ? 'desc' : 'asc') : false}
                      onSort={() => model?.toggleSorting()}
                      sortTitle={t('table.sortBy', { column: source.header })}
                      canResize={(model?.getCanResize() ?? false) && header !== undefined}
                      resizing={resizingColumn === source.id}
                      size={model?.getSize() ?? DEFAULT_WIDTH}
                      minSize={minSize}
                      maxSize={maxSize}
                      resizeLabel={t('table.resizeColumn', { column: source.header })}
                      onResizeStart={(event) => header?.getResizeHandler()(event)}
                      onResizeTo={(size) =>
                        table.setColumnSizing((previous) => ({
                          ...previous,
                          [source.id]: clamp(size, minSize, maxSize),
                        }))
                      }
                      onResizeReset={() => model?.resetSize()}
                    />
                  );
                })}
              </div>
            </div>

            {loading ? (
              <div aria-hidden="true">
                {Array.from({ length: SKELETON_ROWS }, (_, rowIndex) => (
                  <div key={rowIndex} className={styles.skeletonRow} data-skeleton-row="">
                    {selectable ? <div className={styles.selectCell} /> : null}
                    {visibleColumns.map((column, columnIndex) => (
                      <div
                        key={column.source.id}
                        className={cellClass(column, styles.cell)}
                        style={cellStyle(column.index)}
                      >
                        <Skeleton
                          variant="block"
                          height={8}
                          width={SKELETON_WIDTHS[(rowIndex + columnIndex) % SKELETON_WIDTHS.length] ?? '50%'}
                        />
                      </div>
                    ))}
                  </div>
                ))}
              </div>
            ) : null}

            {showRows ? (
              <div role="rowgroup" className={styles.body} style={{ height: virtualizer.getTotalSize() }}>
                {virtualItems.map((item) => {
                  const row = tableRows[item.index];
                  if (!row) return null;
                  const original = row.original as T;
                  return (
                    <DataTableRow<T>
                      key={row.id}
                      row={original}
                      rowId={row.id}
                      index={item.index}
                      offset={item.start - HEAD_HEIGHT}
                      columns={visibleColumns}
                      selectable={selectable}
                      selected={rowSelection[row.id] === true}
                      tabbable={item.index === activeIndex}
                      actionable={onRowAction !== undefined}
                      href={rowHref?.(original)}
                      selectLabel={selectLabel}
                      noDataLabel={noDataLabel}
                      fmt={fmt}
                      onToggle={toggleRow}
                    />
                  );
                })}
              </div>
            ) : null}
          </div>
        </div>

        {showError ? (
          <div className={styles.state}>
            <ErrorState problem={error} onRetry={onRetry} />
          </div>
        ) : null}
        {showEmpty ? (
          <div className={styles.state}>
            <EmptyState
              title={emptyTitle ?? t('table.empty')}
              description={emptyDescription}
              action={emptyAction}
            />
          </div>
        ) : null}
        {showRows && !showError && (loadingMore || hasMore) ? (
          <div className={styles.more}>
            {loadingMore ? (
              <span role="status">{t('table.loadingMore')}</span>
            ) : (
              <Button variant="ghost" size="sm" onPress={() => onLoadMore?.()}>
                {t('table.loadMore')}
              </Button>
            )}
          </div>
        ) : null}
      </div>

      {footer ? <div className={styles.footer}>{footer}</div> : null}
    </div>
  );
}
