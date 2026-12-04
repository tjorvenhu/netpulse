import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './DefinitionList.module.css';

export interface DefinitionItem {
  id?: string;
  term: ReactNode;
  value: ReactNode;
  /** Small line under the value, e.g. the coverage or a 24 h change. */
  note?: ReactNode;
}

export interface DefinitionListProps {
  items: DefinitionItem[];
  /**
   * rows: term left, value right, a hairline between entries. The form of the key figures on
   * the overview. stacked: term above value, for detail pages. columns: stacked entries in an
   * auto-fitting grid.
   */
  variant?: 'rows' | 'stacked' | 'columns';
  dense?: boolean;
  className?: string;
  'aria-label'?: string;
}

/** Terms and their values as a real dl. */
export function DefinitionList({
  items,
  variant = 'rows',
  dense,
  className,
  'aria-label': ariaLabel,
}: DefinitionListProps) {
  return (
    <dl
      className={cx(styles.list, styles[variant], dense && styles.dense, className)}
      aria-label={ariaLabel}
    >
      {items.map((item, index) => (
        <div className={styles.item} key={item.id ?? index}>
          <dt className={styles.term}>{item.term}</dt>
          <dd className={styles.value}>
            {item.value}
            {item.note ? <span className={styles.note}>{item.note}</span> : null}
          </dd>
        </div>
      ))}
    </dl>
  );
}
