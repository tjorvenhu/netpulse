'use client';

import type { Formatters } from '@netpulse/i18n';
import { memo, useRef, type CSSProperties, type ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { Checkbox } from '../Checkbox/Checkbox';
import { RouterLink } from '../Link/LinkProvider';
import styles from './DataTable.module.css';
import type { DataTableColumn } from './types';

/** A visible column with what the renderer needs: its position in `columns` names its width variable. */
export interface VisibleColumn<T> {
  source: DataTableColumn<T>;
  index: number;
  last: boolean;
}

export function columnWidthVar(index: number): string {
  return `--np-dt-c${index}`;
}

export function cellStyle(index: number): CSSProperties {
  return { width: `var(${columnWidthVar(index)})` };
}

export function cellClass<T>(column: VisibleColumn<T>, base: string | undefined): string {
  return cx(
    base,
    column.source.align === 'end' && styles.alignEnd,
    column.last && styles.grow,
  );
}

function defaultText(value: unknown, mono: boolean | undefined, fmt: Formatters): string | null {
  if (value === null || value === undefined) return null;
  if (typeof value === 'number') {
    if (Number.isNaN(value)) return null;
    // Technical numbers (ASN, port) are identifiers: no grouping.
    return mono ? String(value) : fmt.number(value);
  }
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : fmt.stamp(value);
  if (typeof value === 'string') return value === '' ? null : value;
  return String(value);
}

export interface DataTableRowProps<T> {
  row: T;
  rowId: string;
  index: number;
  /** Offset from the top of the body in px. */
  offset: number;
  columns: VisibleColumn<T>[];
  selectable: boolean;
  selected: boolean;
  /** The one row that Tab reaches. */
  tabbable: boolean;
  actionable: boolean;
  href: string | undefined;
  selectLabel: string;
  noDataLabel: string;
  fmt: Formatters;
  onToggle: (rowId: string, selected: boolean, range: boolean) => void;
}

function DataTableRowInner<T>({
  row,
  rowId,
  index,
  offset,
  columns,
  selectable,
  selected,
  tabbable,
  actionable,
  href,
  selectLabel,
  noDataLabel,
  fmt,
  onToggle,
}: DataTableRowProps<T>) {
  // The checkbox reports only the new state. Whether Shift was held is taken from the event
  // that leads to it.
  const shiftHeld = useRef(false);

  return (
    <div
      role="row"
      aria-rowindex={index + 2}
      aria-selected={selectable ? selected : undefined}
      tabIndex={tabbable ? 0 : -1}
      data-index={index}
      data-row-id={rowId}
      data-actionable={actionable || undefined}
      className={styles.row}
      style={{ transform: `translateY(${offset}px)` }}
    >
      {selectable ? (
        <div
          role="gridcell"
          className={styles.selectCell}
          onPointerDownCapture={(event) => {
            shiftHeld.current = event.shiftKey;
          }}
          onClickCapture={(event) => {
            shiftHeld.current = event.shiftKey;
          }}
          onKeyDownCapture={(event) => {
            shiftHeld.current = event.shiftKey;
          }}
        >
          <Checkbox
            size="sm"
            aria-label={selectLabel}
            isSelected={selected}
            onChange={(next) => onToggle(rowId, next, shiftHeld.current)}
          />
        </div>
      ) : null}
      {columns.map((column, position) => {
        const { source } = column;
        let content: ReactNode;
        if (source.cell) {
          content = source.cell(row);
        } else {
          const text = defaultText(source.accessor?.(row), source.mono, fmt);
          content = text ?? <span className={styles.noData}>{noDataLabel}</span>;
        }
        return (
          <div
            key={source.id}
            role="gridcell"
            className={cellClass(column, cx(styles.cell, source.mono && styles.mono))}
            style={cellStyle(column.index)}
          >
            {position === 0 && href !== undefined ? (
              <RouterLink href={href} className={cx(styles.cellInner, styles.rowLink)} data-row-link="">
                {content}
              </RouterLink>
            ) : (
              <div className={styles.cellInner}>{content}</div>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** One body row. Memoized: scrolling and resizing re-render the table, not the rows that stay. */
export const DataTableRow = memo(DataTableRowInner) as typeof DataTableRowInner;
