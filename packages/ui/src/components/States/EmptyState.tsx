'use client';

import { useSharedT } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './States.module.css';

export interface EmptyStateProps {
  /** Defaults to "Nothing to show". Say what is empty: "No open incidents". */
  title?: string;
  /** One sentence on why, or what would make something appear here. */
  description?: ReactNode;
  /** A Button or Link, e.g. "Clear filters". */
  action?: ReactNode;
  /** Less padding, for use inside a column or a table body. */
  compact?: boolean;
  className?: string;
}

/** Shown where a list or panel has loaded and holds nothing. Not an error, not "no data". */
export function EmptyState({ title, description, action, compact, className }: EmptyStateProps) {
  const t = useSharedT();
  return (
    <div className={cx(styles.state, compact && styles.compact, className)} data-kind="empty">
      <span className={styles.emptyMark} aria-hidden="true" />
      <div className={styles.text}>
        <p className={styles.title}>{title ?? t('ui.empty.title')}</p>
        {description ? <p className={styles.description}>{description}</p> : null}
      </div>
      {action ? <div className={styles.action}>{action}</div> : null}
    </div>
  );
}
