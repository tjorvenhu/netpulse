'use client';

import type { Series } from '@netpulse/api-client/types';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';

import { RouterLink } from '../components/Link/LinkProvider';
import { cx } from '../utils/cx';
import styles from './BarList.module.css';
import { ValueText } from './internal';
import { fraction, valueParts } from './scale';

export interface BarListItem {
  id: string;
  label: ReactNode;
  /** null is "no data": the row shows the hatch and the words, never an empty bar. */
  value: number | null;
  /** Makes the label a link. */
  href?: string;
  /** A short second piece of text after the label, e.g. an ASN. */
  detail?: string;
}

export interface BarListProps {
  /** In the order they are shown. The list does not sort: ranking is a decision of the page. */
  items: BarListItem[];
  unit?: Series['unit'];
  /** Value of a full bar. Default: the largest value in `items`. */
  max?: number;
  /** Replaces the default formatting by unit. */
  formatValue?: (value: number) => string;
  'aria-label': string;
  /** Shows the first n items and says how many more there are. */
  limit?: number;
  className?: string;
}

/**
 * Ranked horizontal bars as a real list: label, value in tabular figures, a thin bar below.
 * All bars share one color. Their length is the only encoding.
 */
export function BarList({
  items,
  unit,
  max,
  formatValue,
  'aria-label': label,
  limit,
  className,
}: BarListProps) {
  const t = useSharedT();
  const formatters = useFormatters();

  const shown = limit !== undefined && limit >= 0 ? items.slice(0, limit) : items;
  const hiddenCount = items.length - shown.length;
  // The scale covers all items, so that cutting the list does not stretch the bars.
  const top = max ?? items.reduce((most, item) => Math.max(most, item.value ?? 0), 0);

  return (
    <div className={cx(styles.root, className)}>
      <ol className={styles.list} aria-label={label}>
        {shown.map((item) => {
          const share = item.value === null ? 0 : fraction(item.value, 0, top);
          return (
            <li key={item.id} className={styles.row} data-nodata={item.value === null || undefined}>
              <span className={styles.label}>
                {item.href !== undefined ? (
                  <RouterLink href={item.href} className={styles.link}>
                    {item.label}
                  </RouterLink>
                ) : (
                  item.label
                )}
                {item.detail ? <span className={styles.detail}>{item.detail}</span> : null}
              </span>
              <span className={styles.value}>
                {item.value === null ? (
                  t('charts.noData')
                ) : formatValue ? (
                  formatValue(item.value)
                ) : (
                  <ValueText parts={valueParts(item.value, unit, formatters)} />
                )}
              </span>
              <span className={styles.track} aria-hidden="true">
                {item.value !== null && item.value > 0 ? (
                  <span className={styles.bar} style={{ width: `${share * 100}%` }} />
                ) : null}
              </span>
            </li>
          );
        })}
      </ol>
      {hiddenCount > 0 ? (
        <p className={styles.more}>{t('charts.more', { count: hiddenCount })}</p>
      ) : null}
    </div>
  );
}
