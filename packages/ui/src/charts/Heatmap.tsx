'use client';

import type { Series } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { useRef, useState, type KeyboardEvent } from 'react';

import { cx } from '../utils/cx';
import styles from './Heatmap.module.css';
import { ValueText } from './internal';
import { extent, RAMP_STEPS, rampStep, valueParts, valueText } from './scale';
import shared from './shared.module.css';

export interface HeatmapAxisItem {
  id: string;
  label: string;
}

export interface HeatmapProps {
  rows: HeatmapAxisItem[];
  columns: HeatmapAxisItem[];
  /** Rows by columns. null is "no data": the cell is hatched, never the lowest step. */
  cells: (number | null)[][];
  unit?: Series['unit'];
  /** Ends of the color scale. Default: the extent of the data. */
  min?: number;
  max?: number;
  'aria-label': string;
  /** Replaces the default formatting by unit, in labels, tooltip and legend. */
  formatValue?: (value: number) => string;
  /** Edge of a cell in pixels. Default 24. The grid does not scroll: size it to its place. */
  cellSize?: number;
  /** Prints the value into each cell, where the cell is wide enough for it. */
  showValues?: boolean;
  /** The ramp with its ends and the "no data" swatch. Default true. */
  legend?: boolean;
  className?: string;
}

const GAP = 2;
const CHAR_PX = 6.7;
const STEPS = Array.from({ length: RAMP_STEPS }, (_, i) => i + 1);

function clamp(value: number, last: number): number {
  return Math.min(Math.max(0, last), Math.max(0, value));
}

/**
 * Values on two axes, colored on the sequential ramp in six steps. A grid for the keyboard:
 * one tab stop, the arrow keys move between cells, every cell names its row, column and value.
 */
export function Heatmap({
  rows,
  columns,
  cells,
  unit,
  min,
  max,
  'aria-label': label,
  formatValue,
  cellSize = 24,
  showValues = false,
  legend = true,
  className,
}: HeatmapProps) {
  const t = useSharedT();
  const formatters = useFormatters();
  const [focus, setFocus] = useState<[number, number]>([0, 0]);
  const [active, setActive] = useState<string | null>(null);
  const gridRef = useRef<HTMLDivElement>(null);

  const range = extent(cells.flat());
  const lo = min ?? range?.[0] ?? 0;
  const hi = max ?? range?.[1] ?? 0;
  const hasValues = range !== null;

  const full = (value: number) =>
    formatValue ? formatValue(value) : valueText(valueParts(value, unit, formatters));
  const short = (value: number) =>
    formatValue ? formatValue(value) : valueParts(value, unit, formatters).value;

  const lastRow = rows.length - 1;
  const lastColumn = columns.length - 1;
  const focusRow = clamp(focus[0], lastRow);
  const focusColumn = clamp(focus[1], lastColumn);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    let row = focusRow;
    let column = focusColumn;
    switch (event.key) {
      case 'ArrowUp':
        row -= 1;
        break;
      case 'ArrowDown':
        row += 1;
        break;
      case 'ArrowLeft':
        column -= 1;
        break;
      case 'ArrowRight':
        column += 1;
        break;
      case 'Home':
        column = 0;
        if (event.ctrlKey) row = 0;
        break;
      case 'End':
        column = lastColumn;
        if (event.ctrlKey) row = lastRow;
        break;
      default:
        return;
    }
    event.preventDefault();
    row = clamp(row, lastRow);
    column = clamp(column, lastColumn);
    setFocus([row, column]);
    gridRef.current?.querySelector<HTMLElement>(`[data-cell="${row}:${column}"]`)?.focus();
  };

  // Column labels are wider than a cell. Every n-th one is shown, all of them are read out.
  const longestColumn = columns.reduce((most, column) => Math.max(most, column.label.length), 0);
  const labelEvery = Math.max(1, Math.ceil((longestColumn * CHAR_PX + 8) / (cellSize + GAP)));
  const longestValue = showValues
    ? cells.flat().reduce<number>((most, value) => (value == null ? most : Math.max(most, short(value).length)), 0)
    : 0;
  const printValues = showValues && longestValue * CHAR_PX + 4 <= cellSize;

  return (
    <div className={cx(styles.root, className)}>
      {/* Arrow keys on the grid move the focus between its cells. */}
      {/* eslint-disable-next-line jsx-a11y/interactive-supports-focus */}
      <div
        ref={gridRef}
        className={styles.grid}
        role="grid"
        aria-label={label}
        aria-rowcount={rows.length + 1}
        aria-colcount={columns.length + 1}
        style={{
          gridTemplateColumns: `max-content repeat(${columns.length}, ${cellSize}px)`,
          gridAutoRows: `${cellSize}px`,
        }}
        onKeyDown={onKeyDown}
      >
        <div role="row" className={styles.row}>
          <span role="columnheader" className={styles.corner} />
          {columns.map((column, c) => (
            <span key={column.id} role="columnheader" className={cx(shared.axisText, styles.columnHead)}>
              <span className={c % labelEvery === 0 ? undefined : 'np-visually-hidden'}>{column.label}</span>
            </span>
          ))}
        </div>
        {rows.map((row, r) => (
          <div key={row.id} role="row" className={styles.row}>
            <span role="rowheader" className={styles.rowHead}>
              {row.label}
            </span>
            {columns.map((column, c) => {
              const value = cells[r]?.[c] ?? null;
              const id = `${r}:${c}`;
              return (
                <span
                  key={column.id}
                  role="gridcell"
                  className={styles.cell}
                  data-cell={id}
                  data-step={value === null ? undefined : rampStep(value, lo, hi)}
                  data-nodata={value === null || undefined}
                  tabIndex={r === focusRow && c === focusColumn ? 0 : -1}
                  aria-label={t('charts.cellLabel', {
                    row: row.label,
                    column: column.label,
                    value: value === null ? t('charts.noData') : full(value),
                  })}
                  onMouseEnter={() => setActive(id)}
                  onMouseLeave={() => setActive((current) => (current === id ? null : current))}
                  onFocus={() => {
                    setFocus([r, c]);
                    setActive(id);
                  }}
                  onBlur={() => setActive((current) => (current === id ? null : current))}
                >
                  {printValues && value !== null ? short(value) : null}
                  {active === id ? (
                    <span
                      className={cx(shared.tooltip, styles.tooltip)}
                      data-below={r === 0 || undefined}
                      data-edge={c === 0 ? 'start' : c === lastColumn && c > 0 ? 'end' : undefined}
                    >
                      <span className={cx(shared.tooltipTitle, styles.tooltipLine)}>
                        {row.label}, {column.label}
                      </span>
                      <span className={styles.tooltipValue} data-nodata={value === null || undefined}>
                        {value === null ? (
                          t('charts.noData')
                        ) : formatValue ? (
                          formatValue(value)
                        ) : (
                          <ValueText parts={valueParts(value, unit, formatters)} />
                        )}
                      </span>
                    </span>
                  ) : null}
                </span>
              );
            })}
          </div>
        ))}
      </div>

      {legend ? (
        <div className={styles.legend}>
          {hasValues ? (
            <span className={styles.legendScale}>
              <span className={styles.legendEnd}>
                {formatValue ? formatValue(lo) : <ValueText parts={valueParts(lo, unit, formatters)} />}
              </span>
              <span className={styles.ramp} aria-hidden="true">
                {STEPS.map((step) => (
                  <span key={step} className={styles.swatch} data-step={step} />
                ))}
              </span>
              <span className={styles.legendEnd}>
                {formatValue ? formatValue(hi) : <ValueText parts={valueParts(hi, unit, formatters)} />}
              </span>
            </span>
          ) : null}
          <span className={styles.legendScale}>
            <span className={styles.swatch} data-nodata="true" aria-hidden="true" />
            {t('charts.noData')}
          </span>
        </div>
      ) : null}
    </div>
  );
}
