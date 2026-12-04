'use client';

import { ArrowDown, ArrowUp } from 'lucide-react';
import type { KeyboardEvent } from 'react';

import styles from './DataTable.module.css';
import { cellClass, cellStyle, type VisibleColumn } from './DataTableRow';

const RESIZE_STEP = 8;
const RESIZE_STEP_LARGE = 32;

export interface HeadCellProps<T> {
  column: VisibleColumn<T>;
  sorted: false | 'asc' | 'desc';
  canSort: boolean;
  onSort: () => void;
  sortTitle: string;
  canResize: boolean;
  resizing: boolean;
  size: number;
  minSize: number;
  maxSize: number;
  resizeLabel: string;
  /** Starts a drag. Receives the mouse or touch event. */
  onResizeStart: (event: unknown) => void;
  onResizeTo: (size: number) => void;
  onResizeReset: () => void;
}

export function HeadCell<T>({
  column,
  sorted,
  canSort,
  onSort,
  sortTitle,
  canResize,
  resizing,
  size,
  minSize,
  maxSize,
  resizeLabel,
  onResizeStart,
  onResizeTo,
  onResizeReset,
}: HeadCellProps<T>) {
  const { source } = column;

  const onResizeKey = (event: KeyboardEvent<HTMLDivElement>) => {
    const step = event.shiftKey ? RESIZE_STEP_LARGE : RESIZE_STEP;
    switch (event.key) {
      case 'ArrowLeft':
        onResizeTo(size - step);
        break;
      case 'ArrowRight':
        onResizeTo(size + step);
        break;
      case 'Home':
        onResizeTo(minSize);
        break;
      case 'End':
        onResizeTo(maxSize);
        break;
      case 'Enter':
        onResizeReset();
        break;
      default:
        return;
    }
    event.preventDefault();
    event.stopPropagation();
  };

  return (
    <div
      role="columnheader"
      // The name is set explicitly: without it the label of the resize handle would be read as part of it.
      aria-label={source.header}
      aria-sort={
        canSort ? (sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : 'none') : undefined
      }
      className={cellClass(column, styles.headCell)}
      style={cellStyle(column.index)}
      data-column-id={source.id}
    >
      {canSort ? (
        <button type="button" className={styles.sortButton} onClick={onSort} title={sortTitle}>
          <span className={styles.headLabel}>{source.header}</span>
          <span className={styles.sortIcon} data-hint={sorted ? undefined : ''} aria-hidden="true">
            {sorted === 'desc' ? <ArrowDown /> : <ArrowUp />}
          </span>
        </button>
      ) : (
        <span className={styles.headLabel}>{source.header}</span>
      )}
      {canResize ? (
        // A focusable separator with a value is a widget (the window splitter pattern of the ARIA
        // practices). The lint rules only know the static separator.
        // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label={resizeLabel}
          aria-valuenow={Math.round(size)}
          aria-valuemin={minSize}
          aria-valuemax={maxSize}
          // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
          tabIndex={0}
          className={styles.resizer}
          data-resizing={resizing || undefined}
          onMouseDown={onResizeStart}
          onTouchStart={onResizeStart}
          onDoubleClick={onResizeReset}
          onKeyDown={onResizeKey}
        />
      ) : null}
    </div>
  );
}
